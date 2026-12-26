package runner

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

const (
	toolResult = `{"type":"user","session_id":"sess-1","message":{"role":"user","content":[{"type":"tool_result","content":"The user answered","tool_use_id":"toolu_1"}]}}` + "\n"
	cutShort   = `{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"sess-1"}` + "\n"
)

// answeredTurn asks, then runs second for the turn that carries the answer, and
// finishes any turn after that.
func answeredTurn(second func(*fake, sandbox.ExecSpec) (int, error)) *fake {
	return &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		f.mu.Lock()
		n := len(f.stdins)
		f.mu.Unlock()
		switch n {
		case 1:
			result(e.Stdout, ask)
			return 0, nil
		case 2:
			return second(f, e)
		}
		result(e.Stdout, `"result":"finished"`)
		return 0, nil
	}}
}

// resumed checks what the turn after the interrupted one was given.
func resumed(t *testing.T, f *fake, consumed bool) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stdins) != 3 || f.stdins[1] != "" {
		t.Fatalf("stdins %q", f.stdins)
	}
	switch got := f.stdins[2]; {
	case !consumed && got != "":
		t.Errorf("sent %q while the question was open", got)
	case consumed && (!strings.Contains(got, "ontinue") || !strings.Contains(got, "blue-green")):
		t.Errorf("sent %q, want a request to continue that repeats the answer", got)
	}
	if !strings.Contains(f.files["/run/factory/answers/toolu_1.json"], "blue-green") {
		t.Error("the answer file is missing")
	}
}

// A turn that carries an answer is cut short. What comes next depends on
// whether Claude had taken the answer: if so a resume without a prompt is
// refused, and if not a prompt would lose the paused question.
func TestInterruptedAnswer(t *testing.T) {
	for name, consumed := range map[string]bool{"taken": true, "not taken": false} {
		out := ""
		if consumed {
			out = toolResult
		}
		t.Run("pause, "+name, func(t *testing.T) {
			f := answeredTurn(func(_ *fake, e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stdout, out)
				interrupted(e)
				io.WriteString(e.Stdout, cutShort)
				return 0, nil
			})
			m := setup(t, f, time.Minute)
			m.HandleRemote(remoteStart("t1"))
			wait(t, m, "t1", Waiting)
			if err := m.Handle(answer("blue-green")); err != nil {
				t.Fatal(err)
			}
			f.started(t, 2)
			expire(m)
			if task := wait(t, m, "t1", Queued); task.Attempts != 0 {
				t.Errorf("%d attempts used", task.Attempts)
			}
			m.Renew(time.Now(), time.Minute)
			wait(t, m, "t1", Idle)
			resumed(t, f, consumed)
		})
		t.Run("shutdown, "+name, func(t *testing.T) {
			var stop context.CancelFunc
			f := answeredTurn(func(_ *fake, e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stdout, out)
				stop()
				return -1, context.Canceled
			})
			first := setup(t, f, time.Minute)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stop = cancel
			m, err := New(ctx, first.Options)
			if err != nil {
				t.Fatal(err)
			}
			m.Handle(start("t1"))
			wait(t, m, "t1", Waiting)
			if err := m.Handle(answer("blue-green")); err != nil {
				t.Fatal(err)
			}
			<-ctx.Done()
			m.Wait()
			next, err := New(context.Background(), first.Options)
			if err != nil {
				t.Fatal(err)
			}
			next.Tick()
			wait(t, next, "t1", Idle)
			resumed(t, f, consumed)
		})
		t.Run("retry, "+name, func(t *testing.T) {
			f := answeredTurn(func(_ *fake, e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stdout, out)
				return 1, nil
			})
			m := setup(t, f, time.Minute)
			m.Handle(start("t1"))
			wait(t, m, "t1", Waiting)
			if err := m.Handle(answer("blue-green")); err != nil {
				t.Fatal(err)
			}
			wait(t, m, "t1", Idle)
			resumed(t, f, consumed)
		})
	}
}

// crashed is a runner that died after Claude took the answer: only the saved
// input is left, and it still says to send the answer.
func crashed(t *testing.T, f *fake) *Manager {
	t.Helper()
	m := setup(t, f, time.Second)
	m.mu.Lock()
	task := &Task{ID: "t1", Repo: "o/r", Branch: "b", State: Running, SessionID: "sess-1", Attempt: 2,
		Current: &Input{QuestionID: "toolu_1", Answers: map[string]string{"Which?": "blue-green"}}}
	m.tasks["t1"] = task
	m.saveLocked(task)
	m.mu.Unlock()
	next, err := New(context.Background(), m.Options)
	if err != nil {
		t.Fatal(err)
	}
	next.Tick()
	return next
}

func TestCrashAfterTheAnswerWasTaken(t *testing.T) {
	// One failure after the refusal: with the refusal counted, that would be the
	// last attempt.
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		f.mu.Lock()
		n := len(f.stdins)
		f.mu.Unlock()
		if n == 2 {
			return 1, nil
		}
		return ok(f, e)
	}}
	wait(t, crashed(t, f), "t1", Idle)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stdins) != 3 || f.stdins[0] != "" || !strings.Contains(f.stdins[1], "blue-green") || f.stdins[2] != f.stdins[1] {
		t.Errorf("stdins %q", f.stdins)
	}
}

// Claude refusing everything must end, not go round for ever.
func TestRefusedResumeDoesNotLoop(t *testing.T) {
	f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
		io.WriteString(e.Stderr, noMarker)
		return 1, nil
	}}
	wait(t, crashed(t, f), "t1", Failed)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stdins) != 3 { // the answer, then two attempts to continue
		t.Errorf("Claude ran %d times: %q", len(f.stdins), f.stdins)
	}
}

const askAgain = `"stop_reason":"tool_deferred","deferred_tool_use":{"id":"toolu_2","name":"AskUserQuestion","input":{"questions":[{"question":"And when?","options":[{"label":"now"},{"label":"later"}]}]}}`

// The runner stops just after the turn that carried an answer got to its
// result. The result counts: nothing is run again, and nothing new starts.
func TestResultAtShutdown(t *testing.T) {
	for name, c := range map[string]struct {
		result  string
		message bool // a follow-up is waiting
		state   State
		event   string
	}{
		"asked again":              {askAgain, false, Waiting, "And when?"},
		"asked again, a follow-up": {askAgain, true, Waiting, "And when?"},
		"done":                     {`"result":"it is finished"`, false, Idle, "it is finished"},
		"done, a follow-up":        {`"result":"it is finished"`, true, Queued, "it is finished"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var m *Manager
			f := answeredTurn(func(_ *fake, e sandbox.ExecSpec) (int, error) {
				if c.message {
					m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t1", Prompt: "also this"})
				}
				io.WriteString(e.Stdout, toolResult)
				result(e.Stdout, c.result)
				cancel()
				return -1, context.Canceled
			})
			options := setup(t, f, time.Minute).Options
			var err error
			if m, err = New(ctx, options); err != nil {
				t.Fatal(err)
			}
			m.Handle(start("t1"))
			wait(t, m, "t1", Waiting)
			if err := m.Handle(answer("blue-green")); err != nil {
				t.Fatal(err)
			}
			<-ctx.Done()
			m.Wait()

			next, err := New(context.Background(), options)
			if err != nil {
				t.Fatal(err)
			}
			task := next.Tasks()[0]
			if task.State != c.state || task.Attempts != 0 || (len(task.Pending) == 1) != c.message {
				t.Fatalf("after restart: %s, %d attempts, pending %+v", task.State, task.Attempts, task.Pending)
			}
			if n := strings.Count(events(next, "t1"), c.event); n != 1 {
				t.Errorf("%q is in the event log %d times", c.event, n)
			}
			next.Tick()
			want := []string{}
			if c.state == Waiting {
				if task.Question == nil || task.Question.ID != "toolu_2" {
					t.Fatalf("open question: %+v", task.Question)
				}
				a := answer("later")
				a.QuestionID = "toolu_2"
				if err := next.Handle(a); err != nil {
					t.Fatal(err)
				}
				want = append(want, "") // the answer, with no prompt
			}
			if c.message {
				want = append(want, "also this")
			}
			wait(t, next, "t1", Idle)
			f.mu.Lock()
			defer f.mu.Unlock()
			if got := f.stdins[2:]; !slices.Equal(got, want) {
				t.Errorf("Claude was then sent %q, want %q", got, want)
			}
		})
	}
}
