package runner

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

const (
	initLine  = `{"type":"system","subtype":"init","session_id":"sess-1"}` + "\n"
	firstStep = `{"type":"assistant","session_id":"sess-1","message":{"model":"claude-x","content":[{"type":"text","text":"step 1 finished"}]}}` + "\n"
	synthetic = `{"type":"assistant","session_id":"sess-1","message":{"model":"<synthetic>","content":[{"type":"text","text":"API Error"}]}}` + "\n"
	// noSession is what Claude Code 2.1.358 prints.
	noSession = "No conversation found with session ID: sess-1\n"
)

// cutOnce runs first for the first turn, and finishes every turn after it.
func cutOnce(first func(sandbox.ExecSpec) (int, error)) *fake {
	return &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		f.mu.Lock()
		n := len(f.stdins)
		f.mu.Unlock()
		if n == 1 {
			return first(e)
		}
		result(e.Stdout, `"result":"finished"`)
		return 0, nil
	}}
}

func (f *fake) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.stdins...)
}

func continues(s string) bool {
	return strings.Contains(s, "Continue where you left off") && strings.Contains(s, "do not repeat")
}

// restarted is the runner that comes after m, with what m saved.
func restarted(t *testing.T, m *Manager) *Manager {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	next, err := New(ctx, m.Options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); next.Wait() })
	next.Renew(time.Now(), time.Hour)
	next.Tick()
	return next
}

// A turn with a prompt is cut short. Sending the prompt again would make Claude
// start over, so it is only sent if Claude had not begun on it.
func TestInterruptedPrompt(t *testing.T) {
	for name, c := range map[string]struct {
		out   string
		begun bool
	}{
		"begun":                     {initLine + firstStep, true},
		"nothing from Claude":       {initLine, false},
		"only Claude Code's words":  {initLine + synthetic, false},
		"not even a session":        {"", false},
		"begun, seen from its tool": {initLine + toolResult, true},
	} {
		// check looks at what the turn after the interrupted one was sent. A
		// killed Claude Code may not have saved the request, so it is quoted.
		check := func(t *testing.T, f *fake, killed bool) {
			t.Helper()
			got := f.sent()
			if len(got) != 2 {
				t.Fatalf("stdins %q", got)
			}
			if continues(got[1]) != c.begun {
				t.Errorf("sent %q", got[1])
			}
			if want := !c.begun || killed; strings.Contains(got[1], "do t1") != want {
				t.Errorf("the request is in it: %v, want %v: %q", !want, want, got[1])
			}
		}
		t.Run("pause, "+name, func(t *testing.T) {
			f := cutOnce(func(e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stdout, c.out)
				interrupted(e)
				io.WriteString(e.Stdout, cutShort)
				return 0, nil
			})
			m := setup(t, f, time.Second)
			m.HandleRemote(remoteStart("t1"))
			f.started(t, 1)
			expire(m)
			wait(t, m, "t1", Queued)
			m.Renew(time.Now(), time.Minute)
			wait(t, m, "t1", Idle)
			check(t, f, false)
		})
		t.Run("retry, "+name, func(t *testing.T) {
			f := cutOnce(func(e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stdout, c.out)
				return 1, nil
			})
			m := setup(t, f, time.Second)
			m.Handle(start("t1"))
			wait(t, m, "t1", Idle)
			check(t, f, true)
		})
		t.Run("shutdown, "+name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f := cutOnce(func(e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stdout, c.out)
				cancel()
				return -1, context.Canceled
			})
			m, err := New(ctx, setup(t, f, time.Second).Options)
			if err != nil {
				t.Fatal(err)
			}
			m.Handle(start("t1"))
			<-ctx.Done()
			m.Wait()
			wait(t, restarted(t, m), "t1", Idle)
			check(t, f, true)
		})
	}
}

// After a crash there is only what was saved during the turn.
func TestCrashedPrompt(t *testing.T) {
	for name, begun := range map[string]bool{"begun": true, "not begun": false} {
		t.Run(name, func(t *testing.T) {
			ready := make(chan struct{})
			f := cutOnce(func(e sandbox.ExecSpec) (int, error) {
				io.WriteString(e.Stdout, initLine)
				if begun {
					io.WriteString(e.Stdout, firstStep)
				}
				close(ready)
				<-e.Interrupt
				return 130, nil
			})
			m := setup(t, f, time.Second)
			m.Handle(start("t1"))
			<-ready
			for deadline := time.Now().Add(5 * time.Second); begun && !strings.Contains(events(m, "t1"), "step 1 finished"); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no progress")
				}
			}
			file := m.Dir.Path("tasks", "t1.json")
			saved, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t1"})
			wait(t, m, "t1", Stopped)
			if err := os.WriteFile(file, saved, 0o600); err != nil {
				t.Fatal(err)
			}
			wait(t, restarted(t, m), "t1", Idle)
			got := f.sent()
			if len(got) != 2 || continues(got[1]) != begun || !strings.Contains(got[1], "do t1") {
				t.Errorf("stdins %q", got)
			}
		})
	}
}

// What is sent when a turn is cut short again before Claude says anything.
func TestInterruptedTwiceStillContinues(t *testing.T) {
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		switch len(f.sent()) {
		case 1:
			io.WriteString(e.Stdout, initLine+firstStep)
		case 2:
			io.WriteString(e.Stdout, initLine)
		default:
			return ok(f, e)
		}
		interrupted(e)
		io.WriteString(e.Stdout, cutShort)
		return 0, nil
	}}
	m := setup(t, f, time.Second)
	m.HandleRemote(remoteStart("t1"))
	for n := 1; n <= 2; n++ {
		f.started(t, n)
		expire(m)
		wait(t, m, "t1", Queued)
		m.Renew(time.Now(), time.Minute)
	}
	wait(t, m, "t1", Idle)
	if got := f.sent(); len(got) != 3 || !continues(got[1]) || got[2] != got[1] {
		t.Errorf("stdins %q", got)
	}
}

func TestFollowUpStaysSeparateFromContinuing(t *testing.T) {
	var m *Manager
	f := cutOnce(func(e sandbox.ExecSpec) (int, error) {
		io.WriteString(e.Stdout, initLine+firstStep)
		m.HandleRemote(&protocol.Command{Type: protocol.Message, TaskID: "t1", RunnerID: "r1", Prompt: "also this"})
		interrupted(e)
		io.WriteString(e.Stdout, cutShort)
		return 0, nil
	})
	m = setup(t, f, time.Second)
	m.HandleRemote(remoteStart("t1"))
	f.started(t, 1)
	expire(m)
	wait(t, m, "t1", Queued)
	m.Renew(time.Now(), time.Minute)
	wait(t, m, "t1", Idle)
	if got := f.sent(); len(got) != 3 || !continues(got[1]) || strings.Contains(got[1], "also this") || got[2] != "also this" {
		t.Errorf("stdins %q", got)
	}
}

// Claude Code saves a conversation a moment after it reports it. If it was
// killed in between there is nothing to resume, and the request starts afresh.
func TestLostConversationStartsAgain(t *testing.T) {
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		resuming := strings.Contains(strings.Join(e.Argv, " "), "--resume")
		switch {
		case resuming:
			io.WriteString(e.Stdout, cutShort)
			io.WriteString(e.Stderr, noSession)
			return 1, nil
		case len(f.sent()) == 1:
			io.WriteString(e.Stdout, initLine+firstStep)
			return -1, nil
		}
		return 1, nil // with the lost conversation counted, there would be no third attempt
	}}
	m := setup(t, f, time.Second)
	m.Handle(start("t1"))
	wait(t, m, "t1", Failed)
	got := f.sent()
	if len(got) != 3 || !continues(got[1]) || got[2] != got[0] {
		t.Errorf("stdins %q", got)
	}
	if !strings.Contains(events(m, "t1"), "conversation was not saved") {
		t.Error("the owner is not told")
	}
}
