package runner

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

func lowDiskWarnings(t *testing.T, m *Manager, id string) (n int) {
	t.Helper()
	if err := ReadEvents(m.Dir, id, func(e protocol.Event) bool {
		if e.Code == protocol.WarnLowDisk {
			n++
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// Even the first task waits, says so once, and starts when there is room.
func TestLowDiskHoldsTasks(t *testing.T) {
	var free atomic.Uint64
	m := setup(t, &fake{claude: ok}, time.Millisecond)
	m.FreeDisk = func() (uint64, error) { return free.Load(), nil }
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	m.Tick()
	m.Tick()
	wait(t, m, "t1", Queued)
	if n := lowDiskWarnings(t, m, "t1"); n != 1 {
		t.Errorf("warnings: %d", n)
	}
	if room, _, _ := m.Report("r1"); room != 0 {
		t.Errorf("reported %d free slots on a full disk", room)
	}
	free.Store(100 << 10)
	m.Tick()
	wait(t, m, "t1", Idle)
}

func TestUnreadableDiskHoldsTasks(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Millisecond)
	m.FreeDisk = func() (uint64, error) { return 0, errors.New("no such folder") }
	if err := m.Handle(start("t1")); err != nil {
		t.Fatal(err)
	}
	m.Tick()
	wait(t, m, "t1", Queued)
}

// 16 GiB takes two 4 GiB tasks, however much memory looks free when they start.
func TestRunningTasksStayWithinTheMac(t *testing.T) {
	release := make(chan struct{})
	m := setup(t, &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		<-release
		return ok(f, e)
	}}, time.Millisecond)
	for _, id := range []string{"t1", "t2", "t3"} {
		if err := m.Handle(start(id)); err != nil {
			t.Fatal(err)
		}
	}
	wait(t, m, "t1", Running)
	wait(t, m, "t2", Running)
	wait(t, m, "t3", Queued)
	close(release)
	wait(t, m, "t3", Idle)
}

// Space that hovers around the floor must not repeat the warning, and a task that
// was stopped and is sent a message again is told again.
func TestLowDiskWarningIsOncePerWait(t *testing.T) {
	var free atomic.Uint64
	release := make(chan struct{})
	defer close(release)
	m := setup(t, &fake{claude: func(f *fake, e sandbox.ExecSpec) (int, error) {
		<-release
		return ok(f, e)
	}}, time.Millisecond)
	m.FreeDisk = func() (uint64, error) { return free.Load(), nil }
	m.CPUs = 4 // one slot
	free.Store(100 << 10)
	for _, id := range []string{"t1", "t2"} {
		if err := m.Handle(start(id)); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		free.Store(0)
		m.Tick()
		free.Store(100 << 10)
		m.Tick()
	}
	if n := lowDiskWarnings(t, m, "t2"); n != 1 {
		t.Errorf("warnings while waiting: %d", n)
	}
	free.Store(0)
	if err := m.Handle(&protocol.Command{Type: protocol.Stop, TaskID: "t2"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Handle(&protocol.Command{Type: protocol.Message, TaskID: "t2", Prompt: "again"}); err != nil {
		t.Fatal(err)
	}
	m.Tick()
	if n := lowDiskWarnings(t, m, "t2"); n != 2 {
		t.Errorf("warnings after stop and retry: %d", n)
	}
}
