package runner

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// play runs one step for each turn, and finishes every turn after them.
func play(steps ...func(sandbox.ExecSpec) (int, error)) *fake {
	return &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		if n := len(f.sent()); n <= len(steps) {
			return steps[n-1](e)
		}
		return finish(e)
	}}
}

func finish(e sandbox.ExecSpec) (int, error) {
	result(e.Stdout, `"result":"finished"`)
	return 0, nil
}

// killed is a turn that ends without a result after it has printed out.
func killed(out string) func(sandbox.ExecSpec) (int, error) {
	return func(e sandbox.ExecSpec) (int, error) {
		io.WriteString(e.Stdout, out)
		return -1, nil
	}
}

// lost is a resume of a conversation that is not there.
func lost(e sandbox.ExecSpec) (int, error) {
	io.WriteString(e.Stdout, cutShort)
	io.WriteString(e.Stderr, noSession)
	return 1, nil
}

func say(t *testing.T, m *Manager, text string) {
	t.Helper()
	if err := m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t1", Prompt: text}); err != nil {
		t.Fatal(err)
	}
}

// startsBlind checks a prompt for a new conversation that lacks what was said
// before: it says so, and where to look, ahead of the owner's text.
func startsBlind(t *testing.T, prompt, text string) {
	t.Helper()
	note, request, found := strings.Cut(prompt, "Repository: o/r\n")
	if !found || !strings.Contains(note, "/task/work/repo") || !strings.Contains(note, "lost") || !strings.Contains(note, "ask") {
		t.Errorf("no note that a conversation was lost: %q", prompt)
	}
	if !strings.HasSuffix(request, "\n\n"+text) {
		t.Errorf("sent %q, want %q at its end", prompt, text)
	}
}

// warned checks which of the two warnings about a lost conversation was given.
func warned(t *testing.T, m *Manager, forgot bool) {
	t.Helper()
	log := events(m, "t1")
	if strings.Contains(log, "no longer remembers") != forgot || strings.Contains(log, "this request starts again") == forgot {
		t.Errorf("wrong warning, want one that earlier words are forgotten: %v: %s", forgot, log)
	}
}

func TestLostConversationWithAFollowUp(t *testing.T) {
	f := play(finish, lost)
	m := setup(t, f, time.Second)
	m.Handle(start("t1"))
	wait(t, m, "t1", Idle)
	say(t, m, "also this")
	wait(t, m, "t1", Idle)
	got := f.sent()
	if len(got) != 3 {
		t.Fatalf("stdins %q", got)
	}
	startsBlind(t, got[2], "also this")
	warned(t, m, true)
}

// The attempts run out, which drops the request. "retry" is then all there is.
func TestRetryAfterTheRequestWasDropped(t *testing.T) {
	for name, c := range map[string]struct {
		third string // what the new conversation printed before it failed too
		then  []func(sandbox.ExecSpec) (int, error)
	}{
		"no conversation":    {"", nil},
		"lost another time":  {initLine, []func(sandbox.ExecSpec) (int, error){lost}},
		"lost after a reply": {initLine + firstStep, []func(sandbox.ExecSpec) (int, error){lost}},
	} {
		t.Run(name, func(t *testing.T) {
			f := play(append([]func(sandbox.ExecSpec) (int, error){killed(initLine + firstStep), lost, killed(c.third)}, c.then...)...)
			m := setup(t, f, time.Second)
			m.Handle(start("t1"))
			wait(t, m, "t1", Failed)
			warned(t, m, false) // up to here the request itself starts again
			say(t, m, "retry")
			wait(t, m, "t1", Idle)
			got := f.sent()
			if len(got) != 4+len(c.then) || got[2] != got[0] {
				t.Fatalf("stdins %q", got)
			}
			startsBlind(t, got[len(got)-1], "retry")
		})
	}
}

func TestGoingOnAfterAStop(t *testing.T) {
	f := play(func(e sandbox.ExecSpec) (int, error) {
		io.WriteString(e.Stdout, initLine+firstStep)
		interrupted(e)
		return 130, nil
	}, lost)
	m := setup(t, f, time.Second)
	m.HandleRemote(remoteStart("t1"))
	f.started(t, 1)
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(events(m, "t1"), "step 1 finished"); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no progress")
		}
	}
	m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t1"})
	wait(t, m, "t1", Stopped)
	say(t, m, "go on")
	wait(t, m, "t1", Idle)
	got := f.sent()
	if len(got) != 3 {
		t.Fatalf("stdins %q", got)
	}
	startsBlind(t, got[2], "go on")
	warned(t, m, true)
}

// An answer is of no use in a new conversation, so it fails and is dropped.
func TestRetryAfterAnAnswerWasDropped(t *testing.T) {
	f := play(func(e sandbox.ExecSpec) (int, error) {
		result(e.Stdout, ask)
		return 0, nil
	}, lost, lost, lost)
	m := setup(t, f, time.Minute)
	m.Handle(start("t1"))
	wait(t, m, "t1", Waiting)
	if err := m.Handle(answer("a")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Failed)
	say(t, m, "retry")
	wait(t, m, "t1", Idle)
	got := f.sent()
	if len(got) != 5 {
		t.Fatalf("stdins %q", got)
	}
	startsBlind(t, got[4], "retry")
	warned(t, m, true)
}

// That the request at hand is still the first one must outlive the runner.
func TestLostFirstRequestAfterARestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := play(func(e sandbox.ExecSpec) (int, error) {
		io.WriteString(e.Stdout, initLine+firstStep)
		cancel()
		return -1, context.Canceled
	}, lost)
	m, err := New(ctx, setup(t, f, time.Second).Options)
	if err != nil {
		t.Fatal(err)
	}
	m.Handle(start("t1"))
	<-ctx.Done()
	m.Wait()
	next := restarted(t, m)
	wait(t, next, "t1", Idle)
	if got := f.sent(); len(got) != 3 || got[2] != got[0] {
		t.Errorf("stdins %q", got)
	}
	warned(t, next, false)
}

// Older versions did not save whether the request at hand is the first one. If
// a turn has run it may not be, so Claude is told that something may be missing.
func TestLostConversationOfAnOlderVersion(t *testing.T) {
	for name, c := range map[string]struct {
		saved string
		steps []func(sandbox.ExecSpec) (int, error)
		blind bool
	}{
		"with a conversation": {`"session_id":"sess-1","attempt":3`, []func(sandbox.ExecSpec) (int, error){lost}, true},
		"without one":         {`"attempt":3`, nil, true},
		"never run":           {`"attempt":0`, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := play(c.steps...)
			m := setup(t, f, time.Second)
			old := `{"id":"t1","repo":"o/r","branch":"b","state":"queued","attempts":0,"events":0,"pending":[{"text":"also this"}],` + c.saved + `}`
			if err := os.WriteFile(m.Dir.Path("tasks", "t1.json"), []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
			next := restarted(t, m)
			wait(t, next, "t1", Idle)
			got := f.sent()
			if len(got) != len(c.steps)+1 {
				t.Fatalf("stdins %q", got)
			}
			if last := got[len(got)-1]; c.blind {
				startsBlind(t, last, "also this")
			} else if last != "Repository: o/r\nBranch: b\n\nalso this" {
				t.Errorf("sent %q", last)
			}
		})
	}
}

// A killed Claude Code may not have saved the request. That stays so while the
// turns after it end before Claude has said anything.
func TestRequestIsQuotedUntilClaudeReplies(t *testing.T) {
	pause := func(out string) func(sandbox.ExecSpec) (int, error) {
		return func(e sandbox.ExecSpec) (int, error) {
			io.WriteString(e.Stdout, out)
			interrupted(e)
			io.WriteString(e.Stdout, cutShort)
			return 0, nil
		}
	}
	f := play(killed(initLine+firstStep), pause(initLine), pause(initLine+firstStep))
	m := setup(t, f, time.Second)
	m.HandleRemote(remoteStart("t1"))
	for n := 2; n <= 3; n++ {
		f.started(t, n)
		expire(m)
		wait(t, m, "t1", Queued)
		m.Renew(time.Now(), time.Minute)
	}
	wait(t, m, "t1", Idle)
	got := f.sent()
	if len(got) != 4 {
		t.Fatalf("stdins %q", got)
	}
	for i, quoted := range []bool{true, true, false} { // the third had a reply, so the conversation holds it
		if s := got[i+1]; !continues(s) || strings.Contains(s, "do t1") != quoted {
			t.Errorf("turn %d was sent %q, want the request in it: %v", i+2, s, quoted)
		}
	}
}

// Claude Code reports the cost of a conversation so far, and a new conversation
// counts from nothing.
func TestCostGoesOnInANewConversation(t *testing.T) {
	costs := func(usd string) func(sandbox.ExecSpec) (int, error) {
		return func(e sandbox.ExecSpec) (int, error) {
			result(e.Stdout, `"result":"finished","total_cost_usd":`+usd)
			return 0, nil
		}
	}
	f := play(costs("2"), costs("3"), lost, costs("0.5"), costs("0.75"))
	m := setup(t, f, time.Second)
	m.Handle(start("t1"))
	task := wait(t, m, "t1", Idle)
	for _, text := range []string{"b", "c", "d"} {
		say(t, m, text)
		task = wait(t, m, "t1", Idle)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if !near(task.CostUSD, 3.75) {
		t.Errorf("the task cost %v, want 3.75", task.CostUSD)
	}
	var got []float64
	for _, l := range strings.Split(strings.TrimSpace(events(m, "t1")), "\n") {
		var e protocol.Event
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatal(err)
		}
		if e.Type == protocol.EventResult {
			got = append(got, e.CostUSD)
		}
	}
	want := []float64{2, 1, 0.5, 0.25}
	if len(got) != len(want) {
		t.Fatalf("costs %v, want %v", got, want)
	}
	for i := range want {
		if !near(got[i], want[i]) {
			t.Errorf("costs %v, want %v", got, want)
		}
	}
}
