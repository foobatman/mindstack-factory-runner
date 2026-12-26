package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// asks returns a claude that asks the given questions once.
func asks(t *testing.T, q []protocol.Question) func(*fake, sandbox.ExecSpec) (int, error) {
	t.Helper()
	b, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.ReplaceAll(b, []byte(`"multi_select"`), []byte(`"multiSelect"`)) // as Claude writes it
	return func(f *fake, e sandbox.ExecSpec) (int, error) {
		f.mu.Lock()
		_, answered := f.files["/run/factory/answers/toolu_1.json"]
		f.mu.Unlock()
		if answered {
			result(e.Stdout, `"result":"thanks"`)
		} else {
			result(e.Stdout, `"stop_reason":"tool_deferred","deferred_tool_use":{"id":"toolu_1","name":"AskUserQuestion","input":{"questions":`+string(b)+`}}`)
		}
		return 0, nil
	}
}

func logged(t *testing.T, m *Manager, id string, kind protocol.EventType) protocol.Event {
	t.Helper()
	for _, line := range strings.Split(events(m, id), "\n") {
		var e protocol.Event
		if json.Unmarshal([]byte(line), &e) == nil && e.Type == kind {
			return e
		}
	}
	t.Fatalf("no %s event", kind)
	return protocol.Event{}
}

func TestEveryQuestionStringIsRedacted(t *testing.T) {
	// A token the patterns do not know, so only the exact-value check finds it.
	const secret = "plain-secret-value-123"
	for name, q := range map[string]protocol.Question{
		"header":      {Question: "Which?", Header: secret},
		"label":       {Question: "Which?", Options: []protocol.Option{{Label: secret}}},
		"description": {Question: "Which?", Options: []protocol.Option{{Label: "a", Description: secret}}},
	} {
		t.Run(name, func(t *testing.T) {
			// Escaped in the output, so only the decoded string shows it.
			escaped := func(f *fake, e sandbox.ExecSpec) (int, error) {
				var b strings.Builder
				code, err := asks(t, []protocol.Question{q})(f, sandbox.ExecSpec{Stdout: &b})
				e.Stdout.Write([]byte(strings.ReplaceAll(b.String(), "plain-", `plain\u002d`)))
				return code, err
			}
			m := setup(t, &fake{claude: escaped}, time.Minute)
			m.Dir.SetSecret(ClaudeToken, secret)
			m.Handle(start("t1"))
			wait(t, m, "t1", Waiting)
			if strings.Contains(events(m, "t1"), secret) {
				t.Error("secret reached the event log")
			}
			if !strings.Contains(events(m, "t1"), "sign-in token appeared") {
				t.Error("leak was not flagged")
			}
		})
	}
}

func TestQuestionHeaderIsCapped(t *testing.T) {
	q := protocol.Question{Question: "Which?", Header: strings.Repeat("é", 500)}
	m := setup(t, &fake{claude: asks(t, []protocol.Question{q})}, time.Minute)
	m.Handle(start("t1"))
	task := wait(t, m, "t1", Waiting)
	if h := task.Question.Questions[0].Header; len(h) > 200 || h == "" || strings.ContainsRune(h, '\uFFFD') {
		t.Errorf("header is %d bytes: %q", len(h), h)
	}
}

func appendLog(t *testing.T, m *Manager, id, text string) {
	t.Helper()
	f, err := m.openTrace(id, "events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(text)
}

func TestEventNumbersSurviveACrash(t *testing.T) {
	f := &fake{claude: ok}
	m := setup(t, f, time.Second)
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	task := wait(t, m, "t1", Idle)
	// Events written after the last save of the task, then a torn line.
	appendLog(t, m, "t1", `{"n":50,"task_id":"t1","type":"progress"}`+"\n"+`{"n":51,"ta`)
	next, err := New(context.Background(), m.Options)
	if err != nil {
		t.Fatal(err)
	}
	if got := next.Tasks()[0].Events; got != 50 {
		t.Fatalf("events = %d after loading, want 50 (saved %d)", got, task.Events)
	}
}

func TestBadEventLineDoesNotHideLaterOnes(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	task := wait(t, m, "t1", Idle)
	m.Delivered("t1", task.Events)
	appendLog(t, m, "t1", "garbage\n"+`{"n":99,"ta`)
	m.mu.Lock()
	m.emitLocked(m.tasks["t1"], protocol.Event{Type: protocol.EventWarning, Text: "after the damage"})
	m.mu.Unlock()
	_, got, err := m.Unsent("r1", nil)
	if err != nil || len(got) != 1 || got[0].Text != "after the damage" {
		t.Fatalf("unsent = %+v %v", got, err)
	}
}

// A task ID used again must not send what an earlier task left in its log.
func TestNewTaskDoesNotReuseAnOldLog(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	appendLog(t, m, "t1", `{"n":7,"task_id":"t1","type":"result","text":"old"}`+"\n")
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	_, got, err := m.Unsent("r1", nil)
	if err != nil || len(got) == 0 || got[0].N != 8 {
		t.Fatalf("unsent = %+v %v", got, err)
	}
}

func TestRemoteMessageWaitsForTheAnswer(t *testing.T) {
	for name, hold := range map[string]time.Duration{"holding a machine": time.Minute, "slot freed": 10 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			f := &fake{claude: asksOnce}
			m := setup(t, f, hold)
			m.HandleRemote(remoteStart("t1"))
			wait(t, m, "t1", Waiting)
			if hold < time.Second {
				idle(t, m)
			}
			msg := &protocol.Command{ID: "cmd-2", RunnerID: "r1", Type: protocol.Message, TaskID: "t1", Prompt: "also this"}
			if err := m.HandleRemote(msg); err != nil {
				t.Fatal(err)
			}
			task := m.Tasks()[0]
			if task.State != Waiting || task.Question == nil || len(task.Pending) != 1 || task.Pending[0].Text != "also this" {
				t.Fatalf("after a message: %+v", task)
			}
			c := answer("a")
			c.ID, c.RunnerID = "cmd-3", "r1"
			if err := m.HandleRemote(c); err != nil {
				t.Fatal(err)
			}
			wait(t, m, "t1", Idle)
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.stdins) != 3 || f.stdins[1] != "" || f.stdins[2] != "also this" {
				t.Errorf("stdins=%q", f.stdins)
			}
		})
	}
}

// idle waits until no task holds a slot.
func idle(t *testing.T, m *Manager) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		m.mu.Lock()
		n := len(m.active)
		m.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("slot not freed")
		}
	}
}

// A runner that dies mid-turn, without any shutdown, keeps the input.
func TestCrashMidTurnKeepsTheInput(t *testing.T) {
	entered := make(chan struct{})
	f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
		close(entered)
		return hang(nil, e)
	}}
	m := setup(t, f, time.Second)
	m.Handle(start("t1"))
	<-entered
	defer m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t1"})

	second := &fake{claude: ok}
	options := m.Options
	options.Provider = second
	next, err := New(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	next.Tick()
	wait(t, next, "t1", Idle)
	second.mu.Lock()
	defer second.mu.Unlock()
	if len(second.stdins) != 1 || !strings.Contains(second.stdins[0], "do t1") {
		t.Fatalf("after restart, stdins=%q", second.stdins)
	}
	b, _ := os.ReadFile(m.Dir.Path("tasks", "t1.json"))
	if strings.Contains(string(b), "do t1") {
		t.Errorf("input kept after its result: %s", b)
	}
}

func TestLargeQuestionStillArrives(t *testing.T) {
	long := strings.Repeat("<", 1990) // six bytes each once encoded
	var qs []protocol.Question
	for _, n := range []string{"1", "2", "3", "4"} {
		q := protocol.Question{Question: long + n, Header: "h"}
		for _, o := range []string{"a", "b", "c", "d"} {
			q.Options = append(q.Options, protocol.Option{Label: strings.Repeat("l", 20000) + o, Description: strings.Repeat("d", 30000)})
		}
		qs = append(qs, q)
	}
	f := &fake{claude: asks(t, qs)}
	m := setup(t, f, time.Minute)
	m.HandleRemote(remoteStart("t1"))
	wait(t, m, "t1", Waiting)

	_, got, err := m.Unsent("r1", nil)
	if err != nil {
		t.Fatal(err)
	}
	var e protocol.Event
	for _, x := range got {
		if x.Type == protocol.EventQuestion {
			e = x
		}
	}
	if e.QuestionID != "toolu_1" || len(e.Questions) != 4 {
		t.Fatalf("question event missing or wrong: %+v", got)
	}
	if b, _ := json.Marshal(e); len(b) > protocol.MaxEventBytes {
		t.Fatalf("event is %d bytes", len(b))
	}
	// Answer as the control plane would, from what it was sent.
	answers := map[string][]string{}
	for _, q := range e.Questions {
		if len(q.Options) != 4 {
			t.Fatalf("%d options", len(q.Options))
		}
		answers[q.ID] = []string{q.Options[1].Label}
	}
	if len(answers) != 4 {
		t.Fatalf("questions without an id of their own: %d", len(answers))
	}
	err = m.HandleRemote(&protocol.Command{ID: "cmd-2", RunnerID: "r1", Type: protocol.Answer, TaskID: "t1", QuestionID: "toolu_1", Answers: answers})
	if err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	f.mu.Lock()
	defer f.mu.Unlock()
	var written map[string]string
	json.Unmarshal([]byte(f.files["/run/factory/answers/toolu_1.json"]), &written)
	for _, q := range qs {
		if written[q.Question] != q.Options[1].Label {
			t.Fatalf("the answer Claude gets does not match its question")
		}
	}
}

func TestStartIsSavedWithItsCommandID(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	m.mu.Lock()
	defer m.mu.Unlock()
	// Without scheduling or anything after it, as if the runner died here.
	if err := m.startLocked(remoteStart("t1"), nil, true); err != nil {
		t.Fatal(err)
	}
	var saved Task
	if err := config.ReadJSON(m.Dir.Path("tasks", "t1.json"), &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Applied) != 1 || saved.Applied[0] != "cmd-t1" {
		t.Errorf("applied = %v", saved.Applied)
	}
}

func TestTasksBelongToTheirEnrollment(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)

	// Enrolled again, as r2.
	if _, _, live := m.Report("r2"); len(live) != 0 {
		t.Errorf("an old control plane's task is reported to the new one: %+v", live)
	}
	if id, got, _ := m.Unsent("r2", nil); id != "" || len(got) != 0 {
		t.Errorf("an old control plane's events would be sent: %s %+v", id, got)
	}
	for _, c := range []*protocol.Command{
		{Type: protocol.Message, Prompt: "read this"},
		{Type: protocol.Stop},
		{Type: protocol.DeleteTask},
	} {
		c.ID, c.RunnerID, c.TaskID = "new-"+string(c.Type), "r2", "t1"
		if err := m.HandleRemote(c); err == nil {
			t.Errorf("the new control plane could %s an old task", c.Type)
		}
	}
}

func TestStoppingAnEnrollment(t *testing.T) {
	for name, stop := range map[string]func(*Manager){
		"revoked":      func(m *Manager) { m.StopRemote("r1", "revoked") },
		"another kept": func(m *Manager) { m.StopOthers("r2", "enrolled again") },
		"unenrolled":   func(m *Manager) { m.StopOthers("", "unenrolled") },
	} {
		t.Run(name, func(t *testing.T) {
			// Ends with the manager too, so a failed check does not hang the test.
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			m := setup(t, &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
				select {
				case <-e.Interrupt:
				case <-ctx.Done():
				}
				return 130, nil
			}}, time.Second)
			t.Cleanup(cancel) // runs before the one that waits for the tasks
			m.Dir.Save(config.Config{Repos: []string{"o/r"}, TaskLimit: 2})
			m.HandleRemote(remoteStart("running"))
			newer := remoteStart("newer")
			newer.RunnerID = "r2"
			m.HandleRemote(newer)
			m.HandleRemote(remoteStart("queued"))
			m.Handle(start("local"))
			stop(m)
			wait(t, m, "running", Stopped)
			wait(t, m, "queued", Stopped)
			for _, task := range m.Tasks() {
				kept := task.ID == "local" || task.ID == "newer" && name != "unenrolled"
				if kept == (task.State == Stopped) {
					t.Errorf("%s is %s", task.ID, task.State)
				}
			}
			for _, id := range []string{"newer", "local"} {
				m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: id})
			}
		})
	}
}

// A runner that dies just after a stop must not bring the stopped input back.
func TestStoppedInputDoesNotComeBack(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	m := setup(t, &fake{claude: func(*fake, sandbox.ExecSpec) (int, error) {
		close(entered)
		<-release
		return 130, nil
	}}, time.Second)
	t.Cleanup(func() { close(release) })
	m.Handle(start("t1"))
	<-entered
	if err := m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	// The turn has not ended yet.
	next, err := New(context.Background(), m.Options)
	if err != nil {
		t.Fatal(err)
	}
	if task := next.Tasks()[0]; task.State != Stopped || len(task.Pending) != 0 {
		t.Errorf("after restart: %s with %+v pending", task.State, task.Pending)
	}
}
