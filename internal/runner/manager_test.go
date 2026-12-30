package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

const token = "sk-ant-oat01-test-token-value"

// fake is a provider whose claude process is a Go function.
type fake struct {
	mu      sync.Mutex
	created int
	stopped int
	stdins  []string
	files   map[string]string
	claude  func(f *fake, e sandbox.ExecSpec) (int, error)
	// deferred is whether the conversation holds a paused question. Like the
	// real program, the fake resumes without a prompt only then.
	deferred bool
}

// noMarker is what Claude Code 2.1.358 prints.
const noMarker = "Error: No deferred tool marker found in the resumed session. Either the session was not deferred, " +
	"the marker is stale (tool already ran), it exceeds the tail-scan window, or the conversation was copied in from elsewhere. " +
	"Provide a prompt to continue the conversation.\n"

// transcript notes what the output does to the paused question.
type transcript struct {
	f *fake
	w io.Writer
}

func (s transcript) Write(p []byte) (int, error) {
	s.f.mu.Lock()
	switch out := string(p); {
	case strings.Contains(out, `"tool_deferred"`):
		s.f.deferred = true
	case strings.Contains(out, `"type":"tool_result"`), strings.Contains(out, `"subtype":"success"`):
		s.f.deferred = false
	}
	s.f.mu.Unlock()
	return s.w.Write(p)
}

func (f *fake) Create(context.Context, sandbox.Spec) (sandbox.VM, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created++
	return f, nil
}
func (f *fake) RemoveVolume(context.Context, string) error { return nil }
func (f *fake) Cleanup(context.Context, string) error      { return nil }
func (f *fake) Exec(ctx context.Context, e sandbox.ExecSpec) (int, error) {
	if e.Argv[0] != "claude" {
		return 0, nil
	}
	f.mu.Lock()
	f.stdins = append(f.stdins, string(e.Stdin))
	refused := len(e.Stdin) == 0 && !f.deferred
	f.mu.Unlock()
	if refused {
		io.WriteString(e.Stderr, noMarker)
		return 1, nil
	}
	e.Stdout = transcript{f, e.Stdout}
	return f.claude(f, e)
}
func (f *fake) ReadFile(context.Context, string, int64) ([]byte, error) { return nil, os.ErrNotExist }
func (f *fake) WriteFile(_ context.Context, p string, b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string]string{}
	}
	f.files[p] = string(b)
	return nil
}
func (f *fake) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
	return nil
}

func result(w io.Writer, fields string) {
	fmt.Fprintf(w, `{"type":"result","subtype":"success","session_id":"sess-1",%s}`+"\n", fields)
}

func ok(_ *fake, e sandbox.ExecSpec) (int, error) {
	result(e.Stdout, `"result":"all done, token was `+token+`"`)
	return 0, nil
}

const ask = `"stop_reason":"tool_deferred","deferred_tool_use":{"id":"toolu_1","name":"AskUserQuestion","input":{"questions":[{"question":"Which?","options":[{"label":"a"},{"label":"b"}]}]}}`

func plentyOfDisk() (uint64, error) { return 100 << 10, nil }

func setup(t *testing.T, f *fake, hold time.Duration) *Manager {
	t.Helper()
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	dir.Save(config.Config{Repos: []string{"o/r"}})
	dir.SetSecret(ClaudeToken, token)
	ctx, cancel := context.WithCancel(context.Background())
	m, err := New(ctx, Options{Dir: dir, Provider: f, QuestionHold: hold, ExitGrace: time.Second, CPUs: 10, FreeDisk: plentyOfDisk,
		Memory: func() (uint64, uint64, error) { return 16 << 10, 12 << 10, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); m.Wait() })
	m.Renew(time.Now(), time.Hour) // as if just synced
	return m
}

func start(id string) *protocol.Command {
	return &protocol.Command{Type: protocol.Start, TaskID: id, Repo: "o/r", Branch: "factory/" + id, Prompt: "do " + id}
}

func wait(t *testing.T, m *Manager, id string, want State) Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, task := range m.Tasks() {
			m.mu.Lock()
			busy := m.active[id] != nil
			m.mu.Unlock()
			if task.ID == id && task.State == want && (!busy || want == Waiting || want == Running) {
				return task
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s never became %s: %+v", id, want, m.Tasks())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func events(m *Manager, id string) string {
	b, _ := os.ReadFile(m.Dir.Path("traces", id, "events.jsonl"))
	return string(b)
}

func TestRunsAndFollowsUp(t *testing.T) {
	f := &fake{claude: ok}
	m := setup(t, f, time.Second)
	if err := m.Handle(start("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	if strings.Contains(events(m, "t1"), token) {
		t.Error("token reached the event log")
	}
	if !strings.Contains(events(m, "t1"), "sign-in token appeared") {
		t.Error("leak was not flagged")
	}
	if err := m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t1", Prompt: "also this"}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	if f.created != 2 || f.stopped != 2 || f.stdins[1] != "also this" {
		t.Errorf("created=%d stopped=%d stdins=%q", f.created, f.stopped, f.stdins)
	}
}

func TestRejects(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	other := start("t1")
	other.Repo = "o/other"
	login := start("t2")
	login.Profile = "login"
	for _, c := range []*protocol.Command{other, login, {Type: protocol.Stop, TaskID: "nope"}} {
		if m.Handle(c) == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func asksOnce(f *fake, e sandbox.ExecSpec) (int, error) {
	f.mu.Lock()
	_, answered := f.files["/run/factory/answers/toolu_1.json"]
	f.mu.Unlock()
	if answered {
		result(e.Stdout, `"result":"thanks"`)
	} else {
		result(e.Stdout, ask)
	}
	return 0, nil
}

func answer(a string) *protocol.Command {
	return &protocol.Command{Type: protocol.Answer, TaskID: "t1", QuestionID: "toolu_1", Answers: map[string][]string{"1": {a}}}
}

// Both a quick answer (same microVM) and a late one (new microVM) resume.
func TestQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		hold     time.Duration
		machines int
	}{"quick": {time.Minute, 1}, "late": {10 * time.Millisecond, 2}} {
		t.Run(name, func(t *testing.T) {
			f := &fake{claude: asksOnce}
			m := setup(t, f, c.hold)
			var asked atomic.Int32
			m.Asked = func() { asked.Add(1) }
			defer func() {
				if asked.Load() != 1 {
					t.Errorf("owner told %d times", asked.Load())
				}
			}()
			m.Handle(start("t1"))
			if name == "late" {
				wait(t, m, "t1", Waiting)
				deadline := time.Now().Add(2 * time.Second)
				for {
					m.mu.Lock()
					n := len(m.active)
					m.mu.Unlock()
					if n == 0 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("slot not freed")
					}
					time.Sleep(5 * time.Millisecond)
				}
			} else {
				wait(t, m, "t1", Waiting)
			}
			if m.Handle(answer("sk-ant-oat01-aaaaaaaaaaaa")) == nil {
				t.Error("accepted a secret as an answer")
			}
			if err := m.Handle(answer("a")); err != nil {
				t.Fatal(err)
			}
			if m.Handle(answer("b")) == nil {
				t.Error("accepted a second answer")
			}
			wait(t, m, "t1", Idle)
			if f.created != c.machines || f.stdins[1] != "" {
				t.Errorf("machines=%d stdins=%q", f.created, f.stdins)
			}
			var got map[string]string
			json.Unmarshal([]byte(f.files["/run/factory/answers/toolu_1.json"]), &got)
			if got["Which?"] != "a" {
				t.Error("wrong answer written", got)
			}
		})
	}
}

func hang(_ *fake, e sandbox.ExecSpec) (int, error) {
	<-e.Interrupt
	return 130, nil
}

func TestStopAndSlotLimit(t *testing.T) {
	m := setup(t, &fake{claude: hang}, time.Second)
	dir := m.Dir
	dir.Save(config.Config{Repos: []string{"o/r"}, TaskLimit: 1})
	m.Handle(start("t1"))
	m.Handle(start("t2"))
	wait(t, m, "t1", Running)
	wait(t, m, "t2", Queued)
	if err := m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Stopped)
	wait(t, m, "t2", Running)
	m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t2"})
	wait(t, m, "t2", Stopped)
}

func TestFailsAfterTwoAttempts(t *testing.T) {
	f := &fake{claude: func(*fake, sandbox.ExecSpec) (int, error) { return 1, nil }}
	m := setup(t, f, time.Second)
	m.Handle(start("t1"))
	wait(t, m, "t1", Failed)
	if len(f.stdins) != 2 {
		t.Errorf("attempts=%d", len(f.stdins))
	}
}

func TestUsageLimitPausesWithoutUsingAnAttempt(t *testing.T) {
	f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
		result(e.Stdout, `"is_error":true,"result":"Claude usage limit reached|4000000000"`)
		return 1, nil
	}}
	m := setup(t, f, time.Second)
	m.Handle(start("t1"))
	task := wait(t, m, "t1", Queued)
	if task.Attempts != 0 || len(task.Pending) != 1 || len(f.stdins) != 1 {
		t.Errorf("%+v calls=%d", task, len(f.stdins))
	}
}

// A follow-up sent during a run must not reach Claude before the answer.
func TestFollowUpWaitsForAnswer(t *testing.T) {
	release := make(chan struct{})
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		f.mu.Lock()
		first := len(f.stdins) == 1
		f.mu.Unlock()
		if first {
			<-release
		}
		return asksOnce(f, e)
	}}
	m := setup(t, f, 10*time.Millisecond)
	m.Handle(start("t1"))
	wait(t, m, "t1", Running)
	// The start prompt has been taken, so this queues behind it.
	for len(m.Tasks()[0].Pending) != 0 {
		time.Sleep(time.Millisecond)
	}
	m.mu.Lock()
	m.tasks["t1"].Pending = append(m.tasks["t1"].Pending, Input{Text: "and also this"})
	m.mu.Unlock()
	close(release)
	wait(t, m, "t1", Waiting)
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	calls := len(f.stdins)
	f.mu.Unlock()
	if calls != 1 {
		t.Fatalf("claude ran %d times while a question was open", calls)
	}
	if err := m.Handle(answer("a")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
	if len(f.stdins) != 3 || f.stdins[1] != "" || f.stdins[2] != "and also this" {
		t.Errorf("stdins=%q", f.stdins)
	}
}

// Stopping the runner, as launchd does on stop or restart, keeps the input of
// the interrupted turn so the next runner carries on with it.
func TestShutdownRequeues(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	dir.Save(config.Config{Repos: []string{"o/r"}})
	dir.SetSecret(ClaudeToken, token)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Like the real microVM, the command dies when the runner is stopping.
	f := &fake{claude: func(*fake, sandbox.ExecSpec) (int, error) {
		<-ctx.Done()
		return -1, ctx.Err()
	}}
	options := Options{Dir: dir, Provider: f, CPUs: 10, FreeDisk: plentyOfDisk, Memory: func() (uint64, uint64, error) { return 65536, 65536, nil }}
	m, err := New(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Handle(start("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Running)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		f.mu.Lock()
		started := len(f.stdins) == 1
		f.mu.Unlock()
		if started {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the turn did not start")
		}
	}
	cancel()
	m.Wait()
	if f.stopped != 1 {
		t.Errorf("microVMs stopped: %d", f.stopped)
	}
	next, err := New(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	task := next.Tasks()[0]
	if task.State != Queued || len(task.Pending) != 1 || task.Attempts != 0 {
		t.Errorf("after restart: state %s, %d pending, %d attempts", task.State, len(task.Pending), task.Attempts)
	}
}

// The app shows this, so that people learn why every task fails.
func TestRefusedSignInIsRemembered(t *testing.T) {
	refuse, during := true, func() {}
	f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
		during()
		if refuse {
			result(e.Stdout, `"is_error":true,"result":"Not logged in · Please run /login"`)
			return 1, nil
		}
		result(e.Stdout, `"result":"ok"`)
		return 0, nil
	}}
	m := setup(t, f, time.Second)
	refused := func(want bool, when string) {
		t.Helper()
		if got, err := SignInRefused(m.Dir); got != want || err != nil {
			t.Errorf("%s: %v %v", when, got, err)
		}
	}
	// Files that are written right after each other can have the same time.
	savedEarlier := func() {
		past := time.Now().Add(-time.Minute)
		if err := os.Chtimes(m.Dir.Path("secrets", ClaudeToken), past, past); err != nil {
			t.Fatal(err)
		}
	}
	refused(false, "at first")
	savedEarlier()
	m.Handle(start("t1"))
	if task := wait(t, m, "t1", Failed); !strings.Contains(task.Note, "Factory Runner app") {
		t.Errorf("says %q", task.Note)
	}
	refused(true, "after a refusal")
	m.Dir.SetSecret(ClaudeToken, "a-new-sign-in")
	refused(false, "with a new sign-in")

	during = func() { m.Dir.SetSecret(ClaudeToken, "a-newer-sign-in") }
	m.Handle(start("t2"))
	wait(t, m, "t2", Failed)
	refused(false, "when an old sign-in is refused late")

	during = savedEarlier
	m.Handle(start("t3"))
	wait(t, m, "t3", Failed)
	refused(true, "after another refusal")
	refuse = false
	m.Handle(start("t4"))
	wait(t, m, "t4", Idle)
	refused(false, "once it was accepted after all")
}
