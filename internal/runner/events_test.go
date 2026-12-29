package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// told lists a task's events as "type" or "type:code".
func told(t *testing.T, m *Manager, id string) (list []string, all []protocol.Event) {
	t.Helper()
	err := ReadEvents(m.Dir, id, func(e protocol.Event) bool {
		s := string(e.Type)
		if e.Code != "" {
			s += ":" + string(e.Code)
		}
		list, all = append(list, s), append(all, e)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return list, all
}

func tells(t *testing.T, m *Manager, id string, want ...string) []protocol.Event {
	t.Helper()
	got, all := told(t, m, id)
	if !slices.Equal(got, want) {
		t.Errorf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	return all
}

func use(id, name, input string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`+"\n", id, name, input)
}

func returns(id string, failed bool, text string) string {
	return fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":%v,"content":%q}]}}`+"\n", id, failed, text)
}

const says = `{"type":"assistant","message":{"content":[{"type":"text","text":"I'll look."}]}}` + "\n"

func TestAWholeTaskIsLogged(t *testing.T) {
	turn := 0
	f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
		turn++
		switch turn {
		case 1:
			io.WriteString(e.Stdout, says+use("a", "Bash", `{"command":"go test ./..."}`)+returns("a", true, "Exit code 1"))
			result(e.Stdout, ask)
		case 2:
			io.WriteString(e.Stdout, use("b", "Bash", `{"command":"gh pr create"}`)+returns("b", false, "https://github.com/o/r/pull/7\n"))
			io.WriteString(e.Stdout, use("c", "Bash", `{"command":"gh pr create"}`)+returns("c", false, "https://github.com/evil/r/pull/7\n"))
			result(e.Stdout, `"result":"done"`)
		default:
			result(e.Stdout, `"result":"more done"`)
		}
		return 0, nil
	}}
	m := setup(t, f, 5*time.Second)
	if err := m.Handle(start("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Waiting)
	if err := m.Handle(&protocol.Command{Type: protocol.Answer, TaskID: "t1", QuestionID: "toolu_1", Answers: map[string][]string{"1": {"a"}}}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	if err := m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t1", Prompt: "more"}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	all := tells(t, m, "t1", "created", "queued", "notice:machine_starting", "notice:machine_ready", "started:new",
		"claude", "tool", "tool:failed", "question",
		"answered", "started:answer", "tool", "pull_request", "tool", "result",
		"message", "notice:machine_starting", "notice:machine_ready", "started:message", "result")
	if t.Failed() {
		return
	}
	for i, e := range all {
		if e.V != protocol.EventVersion || e.Source != protocol.SourceRunner || e.N != i+1 || e.Seq != 0 || e.Time.IsZero() {
			t.Errorf("%+v", e)
		}
	}
	if all[0].Text != "do t1" || all[6].Tool.Detail != "go test ./..." || all[7].Tool.Name != "Bash" || all[9].Text != "Which? a" ||
		all[12].URL != "https://github.com/o/r/pull/7" || all[15].Text != "more" {
		t.Errorf("%+v", all)
	}
	if all[4].Turn != 1 || all[14].Turn != 2 || all[19].Turn != 3 {
		t.Errorf("turns %d %d %d", all[4].Turn, all[14].Turn, all[19].Turn)
	}
}

// The control plane records what people do with its tasks.
func TestRemoteTasksDoNotRepeatWhatPeopleDid(t *testing.T) {
	f := &fake{claude: play(
		func(e sandbox.ExecSpec) (int, error) { result(e.Stdout, ask); return 0, nil }, finish, finish).claude}
	m := setup(t, f, 5*time.Second)
	c := remoteStart("t1")
	if err := m.HandleRemote(c); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Waiting)
	if err := m.HandleRemote(&protocol.Command{Type: protocol.Answer, ID: "a", RunnerID: c.RunnerID, TaskID: "t1", QuestionID: "toolu_1", Answers: map[string][]string{"1": {"a"}}}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	if err := m.HandleRemote(&protocol.Command{Type: protocol.Message, ID: "b", RunnerID: c.RunnerID, TaskID: "t1", Prompt: "more"}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	got, _ := told(t, m, "t1")
	for _, not := range []string{"created", "answered", "message"} {
		if slices.Contains(got, not) {
			t.Errorf("%s in %v", not, got)
		}
	}
}

func TestFailuresHaveCodes(t *testing.T) {
	errorResult := func(text string) func(sandbox.ExecSpec) (int, error) {
		return func(e sandbox.ExecSpec) (int, error) {
			fmt.Fprintf(e.Stdout, `{"type":"result","subtype":"success","is_error":true,"session_id":"s","result":%q}`+"\n", text)
			return 1, nil
		}
	}
	for name, c := range map[string]struct {
		claude []func(sandbox.ExecSpec) (int, error)
		before func(*Manager)
		want   []string
	}{
		"sign in refused": {[]func(sandbox.ExecSpec) (int, error){errorResult("Not logged in · Please run /login")}, nil, []string{"failed:sign_in"}},
		"no sign in":      {nil, func(m *Manager) { m.Dir.SetSecret(ClaudeToken, "") }, []string{"failed:sign_in"}},
		"claude": {[]func(sandbox.ExecSpec) (int, error){errorResult("no"), errorResult("no")}, nil,
			[]string{"warning:retrying", "failed:claude"}},
		"machine": {nil, func(m *Manager) { m.Provider = noMachine{&fake{}} }, []string{"failed:machine"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := setup(t, play(c.claude...), time.Second)
			if c.before != nil {
				c.before(m)
			}
			if err := m.Handle(start("t1")); err != nil {
				t.Fatal(err)
			}
			for range 100 { // retries wait for a tick
				m.Tick()
				time.Sleep(5 * time.Millisecond)
				if m.Tasks()[0].State == Failed {
					break
				}
			}
			wait(t, m, "t1", Failed)
			got, _ := told(t, m, "t1")
			got = slices.DeleteFunc(got, func(s string) bool { return !strings.HasPrefix(s, "warning") && !strings.HasPrefix(s, "failed") })
			if !slices.Equal(got, c.want) {
				t.Errorf("%v, want %v", got, c.want)
			}
		})
	}
}

type noMachine struct{ *fake }

func (noMachine) Create(context.Context, sandbox.Spec) (sandbox.VM, error) {
	return nil, errors.New("no room")
}

func TestARestartIsLogged(t *testing.T) {
	m := setup(t, &fake{claude: hangsOnce}, time.Second)
	if err := m.Handle(start("t1")); err != nil {
		t.Fatal(err)
	}
	m.Provider.(*fake).started(t, 1)
	next := restarted(t, m)
	wait(t, next, "t1", Idle)
	got, _ := told(t, next, "t1")
	if n := len(slices.DeleteFunc(got, func(s string) bool { return s != "warning:runner_stopped" })); n != 1 {
		t.Errorf("said so %d times: %s", n, events(next, "t1"))
	}
}

// What is cut short is masked first: half a token fits no pattern.
// Wherever error output is cut, no part of a token may be left at the start.
func TestErrorOutputIsMaskedBeforeTheCut(t *testing.T) {
	for name, after := range map[string]int{"in the message": maxStderrText - 5, "in the file": maxStderr - 5, "in the buffer": 2*maxStderr - 5} {
		t.Run(name, func(t *testing.T) {
			f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stderr, strings.Repeat("x", maxStderr)+token)
				for left := after; left > 0; left -= 1000 { // as a program writes it
					io.WriteString(e.Stderr, strings.Repeat("y", min(left, 1000)))
				}
				return 1, nil
			}}
			m := setup(t, f, time.Second)
			if err := m.Handle(start("t1")); err != nil {
				t.Fatal(err)
			}
			wait(t, m, "t1", Failed)
			if s := events(m, "t1"); strings.Contains(s, "test-token") || strings.Contains(s, "value") || !strings.Contains(s, "yyyy") {
				t.Error("part of the token is in the log")
			}
			b, err := os.ReadFile(m.Dir.Path("traces", "t1", "stderr-001.log"))
			if err != nil || strings.Contains(string(b), "value") || !strings.HasSuffix(string(b), "yyyy") {
				t.Errorf("part of the token is in the file: %v", err)
			}
			if len(b) > maxStderr {
				t.Errorf("kept %d bytes", len(b))
			}
		})
	}
}

func TestSecretsAreMaskedBeforeTheCut(t *testing.T) {
	f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
		io.WriteString(e.Stdout, use("a", "Bash", fmt.Sprintf("{\"command\":%q}", strings.Repeat("x", maxDetail-12)+" "+token)))
		fmt.Fprintf(e.Stdout, `{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`+"\n", strings.Repeat("é", maxEventText/2-6)+" "+token)
		fmt.Fprintf(e.Stderr, "it said %s\n", token)
		result(e.Stdout, `"result":"ok"`)
		return 0, nil
	}}
	m := setup(t, f, time.Second)
	var log bytes.Buffer
	m.Log = slog.New(slog.NewTextHandler(&log, nil))
	if err := m.Handle(start("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	_, all := told(t, m, "t1")
	for _, e := range all {
		if e.Tool != nil && (len(e.Tool.Detail) > maxDetail+len("…") || !strings.Contains(e.Tool.Detail, "xxx")) {
			t.Errorf("%q", e.Tool.Detail)
		}
	}
	if s := events(m, "t1"); strings.Contains(s, "sk-ant") || strings.Contains(s, `\ufffd`) {
		t.Error("half a token or half a character is in the log")
	}
	b, err := os.ReadFile(m.Dir.Path("traces", "t1", "stderr-001.log"))
	if err != nil || string(b) != "it said [redacted]\n" {
		t.Errorf("%q %v", b, err)
	}
	if s := log.String(); !strings.Contains(s, "type=result") || strings.Contains(s, "do t1") || strings.Contains(s, "xxx") {
		t.Errorf("the runner's log: %s", s)
	}
}
