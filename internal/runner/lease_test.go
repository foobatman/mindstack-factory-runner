package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// expire makes the lease run out now.
func expire(m *Manager) {
	m.Renew(time.Now().Add(-time.Minute), time.Second)
	m.Tick()
}

// started waits until Claude has been run n times.
func (f *fake) started(t *testing.T, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		f.mu.Lock()
		got := len(f.stdins)
		f.mu.Unlock()
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Claude ran %d times, want %d", got, n)
		}
	}
}

// interrupted waits for the interrupt, but not for ever, so that a failed check
// does not hang the test.
func interrupted(e sandbox.ExecSpec) {
	select {
	case <-e.Interrupt:
	case <-time.After(8 * time.Second):
	}
}

// hangsOnce is interrupted the first time and finishes after that. It ends as
// Claude does when interrupted: with a failed result.
func hangsOnce(f *fake, e sandbox.ExecSpec) (int, error) {
	f.mu.Lock()
	first := len(f.stdins) == 1
	f.mu.Unlock()
	if !first {
		return ok(f, e)
	}
	interrupted(e)
	e.Stdout.Write([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"sess-1"}` + "\n"))
	return 130, nil
}

func TestLostLeasePausesARunningTask(t *testing.T) {
	f := &fake{claude: hangsOnce}
	m := setup(t, f, time.Second)
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	f.started(t, 1)
	expire(m)
	m.Tick()
	task := wait(t, m, "t1", Queued)
	if task.Attempts != 0 || len(task.Pending) != 1 || task.Pending[0].Text != "do t1" {
		t.Errorf("paused with %d attempts used and %+v pending", task.Attempts, task.Pending)
	}
	if n := strings.Count(events(m, "t1"), `"type":"warning"`); n != 1 {
		t.Errorf("%d warnings, want 1: %s", n, events(m, "t1"))
	}
	if _, _, live := m.Report("r1"); len(live) != 1 {
		t.Error("a paused task is not reported as live")
	}
	// Still paused, however often it is looked at.
	m.Tick()
	if s := m.Tasks()[0].State; s != Queued {
		t.Fatalf("a paused task is %s", s)
	}
	m.Renew(time.Now(), time.Minute)
	wait(t, m, "t1", Idle)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped != 2 || len(f.stdins) != 2 || !strings.Contains(f.stdins[1], "do t1") {
		t.Errorf("%d machines stopped, stdins %q", f.stopped, f.stdins)
	}
}

func TestLostLeaseLeavesLocalTasksAlone(t *testing.T) {
	f := &fake{claude: func(_ *fake, e sandbox.ExecSpec) (int, error) {
		interrupted(e)
		return 130, nil
	}}
	m := setup(t, f, time.Second)
	m.Handle(start("t1"))
	f.started(t, 1)
	expire(m)
	m.Handle(start("t2"))
	f.started(t, 2)
	for _, task := range m.Tasks() {
		if task.State != Running {
			t.Errorf("local task %s is %s", task.ID, task.State)
		}
		m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: task.ID})
	}
}

// Paused tasks wait in the queue; they must not hold up the ones behind them.
func TestPausedTasksDoNotBlockTheQueue(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	m.Dir.Save(config.Config{Repos: []string{"o/r"}, TaskLimit: 1})
	expire(m)
	m.HandleRemote(remoteStart("remote"))
	m.Handle(start("local"))
	wait(t, m, "local", Idle)
	if task := wait(t, m, "remote", Queued); task.Attempt != 0 {
		t.Error("a remote task ran without a lease")
	}
}

func TestQuestionStaysOpenWithoutALease(t *testing.T) {
	for name, hold := range map[string]time.Duration{"holding a machine": time.Minute, "slot freed": 10 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			f := &fake{claude: asksOnce}
			m := setup(t, f, hold)
			m.HandleRemote(remoteStart("t1"))
			wait(t, m, "t1", Waiting)
			expire(m)
			if task := m.Tasks()[0]; task.State != Waiting || task.Question == nil {
				t.Fatalf("%s, question %+v", task.State, task.Question)
			}
			if strings.Contains(events(m, "t1"), `"warning"`) {
				t.Error("warned about a task that was only waiting")
			}
			// The owner answers on this Mac. The task still may not go on.
			if err := m.Handle(answer("a")); err != nil {
				t.Fatal(err)
			}
			wait(t, m, "t1", Queued)
			m.Renew(time.Now(), time.Minute)
			wait(t, m, "t1", Idle)
			if f.written(t)["Which?"] != "a" {
				t.Error("the answer was lost")
			}
		})
	}
}

// A turn that ends by itself while it is being interrupted has done its work.
func TestResultDuringAPauseCounts(t *testing.T) {
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		interrupted(e)
		return ok(f, e)
	}}
	m := setup(t, f, time.Second)
	m.HandleRemote(remoteStart("t1"))
	f.started(t, 1)
	expire(m)
	wait(t, m, "t1", Idle)
	m.Renew(time.Now(), time.Minute)
	time.Sleep(50 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stdins) != 1 {
		t.Errorf("Claude ran %d times", len(f.stdins))
	}
}

func TestQuestionDuringAPauseFreesTheSlot(t *testing.T) {
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		f.mu.Lock()
		first := len(f.stdins) == 1
		f.mu.Unlock()
		if first {
			interrupted(e)
		}
		return asksOnce(f, e)
	}}
	m := setup(t, f, time.Minute)
	m.HandleRemote(remoteStart("t1"))
	f.started(t, 1)
	expire(m)
	wait(t, m, "t1", Waiting)
	idle(t, m)
	m.Renew(time.Now(), time.Minute)
	if err := m.Handle(answer("a")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)
}

func TestStopDuringAPause(t *testing.T) {
	release := make(chan struct{})
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		interrupted(e)
		<-release
		return 130, nil
	}}
	m := setup(t, f, time.Second)
	m.HandleRemote(remoteStart("t1"))
	f.started(t, 1)
	expire(m)
	if err := m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t1"}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if task := wait(t, m, "t1", Stopped); len(task.Pending) != 0 {
		t.Errorf("stopped with %+v pending", task.Pending)
	}
}

func TestPauseWhileBooting(t *testing.T) {
	f := &slowBoot{fake: fake{claude: ok}, booting: make(chan struct{})}
	m := setup(t, &f.fake, time.Second)
	m.Provider = f
	m.HandleRemote(remoteStart("t1"))
	<-f.booting
	expire(m)
	if task := wait(t, m, "t1", Queued); task.Attempts != 0 || len(task.Pending) != 1 {
		t.Errorf("%+v", task)
	}
	m.Renew(time.Now(), time.Minute)
	wait(t, m, "t1", Idle)
}

// slowBoot is a provider whose first machine never comes up.
type slowBoot struct {
	fake
	booting chan struct{}
	tried   bool
}

func (s *slowBoot) Create(ctx context.Context, spec sandbox.Spec) (sandbox.VM, error) {
	if s.tried {
		return s.fake.Create(ctx, spec)
	}
	s.tried = true
	close(s.booting)
	<-ctx.Done()
	return nil, ctx.Err()
}

// After a restart the control plane may have given the task to someone else, so
// nothing of its runs before it has been heard from.
func TestRestartedRunnerWaitsForASync(t *testing.T) {
	f := &fake{claude: ok}
	m := setup(t, f, time.Second)
	expire(m)
	m.HandleRemote(remoteStart("t1"))
	next, err := New(context.Background(), m.Options)
	if err != nil {
		t.Fatal(err)
	}
	next.Tick()
	next.Handle(start("local"))
	wait(t, next, "local", Idle)
	wait(t, next, "t1", Queued)
	next.Renew(time.Now(), time.Minute)
	wait(t, next, "t1", Idle)
}

// Other processes read the task files, so those must say that a task is paused.
func TestPauseIsSaved(t *testing.T) {
	f := &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		interrupted(e)
		return 130, nil
	}}
	m := setup(t, f, time.Second)
	m.Dir.Save(config.Config{Repos: []string{"o/r"}, TaskLimit: 1})
	saved := func(id string, state State, paused bool) {
		t.Helper()
		var task Task
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			err := config.ReadJSON(m.Dir.Path("tasks", id+".json"), &task)
			if err == nil && task.State == state && task.Paused == paused {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s is saved as %s, paused %v; want %s, %v (%v)", id, task.State, task.Paused, state, paused, err)
			}
		}
	}
	m.HandleRemote(remoteStart("t1"))
	f.started(t, 1)
	m.HandleRemote(remoteStart("t2")) // waits for the slot
	saved("t2", Queued, false)
	expire(m)
	saved("t1", Queued, true)
	saved("t2", Queued, true)
	m.Handle(start("local"))
	f.started(t, 2)
	m.Handle(start("local2"))
	saved("local2", Queued, false)
	m.Tick()
	saved("local2", Queued, false)

	m.Renew(time.Now(), time.Minute) // the slot is still taken
	saved("t1", Queued, false)
	saved("t2", Queued, false)
	for _, task := range m.Tasks() {
		m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: task.ID})
	}
}
