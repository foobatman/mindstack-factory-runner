package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

func remoteStart(id string) *protocol.Command {
	c := start(id)
	c.ID, c.RunnerID, c.Lease, c.Attempt = "cmd-"+id, "r1", "lease-1", 3
	return c
}

func TestRemoteTaskIsReported(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "t1", Idle)

	free, limit, live := m.Report("r1")
	if free != 3 || limit != 4 {
		t.Errorf("free %d, limit %d; want 3 and 4 on a Mac with 12 GB available", free, limit)
	}
	// Finished, but still live until its events are saved.
	want := protocol.LiveTask{TaskID: "t1", Attempt: 3, Lease: "lease-1"}
	if len(live) != 1 || live[0] != want {
		t.Fatalf("live = %+v", live)
	}

	id, got, err := m.Unsent("r1", nil)
	if err != nil || id != "t1" || len(got) < 3 {
		t.Fatalf("unsent %q %d %v", id, len(got), err)
	}
	for _, e := range got {
		if e.Attempt != 3 {
			t.Errorf("event %d has attempt %d, want the control plane's 3", e.N, e.Attempt)
		}
	}
	m.Delivered("t1", got[0].N)
	if _, rest, _ := m.Unsent("r1", nil); len(rest) != len(got)-1 {
		t.Errorf("after one delivery %d left, want %d", len(rest), len(got)-1)
	}
	m.Delivered("t1", got[len(got)-1].N)
	if id, _, _ := m.Unsent("r1", nil); id != "" {
		t.Errorf("still unsent: %q", id)
	}
	if _, _, live := m.Report("r1"); len(live) != 0 {
		t.Errorf("still live: %+v", live)
	}
}

func TestCommandIsAppliedOnce(t *testing.T) {
	f := &fake{claude: ok}
	m := setup(t, f, time.Second)
	for range 2 {
		if err := m.HandleRemote(remoteStart("t1")); err != nil {
			t.Fatal(err)
		}
		wait(t, m, "t1", Idle)
	}
	msg := &protocol.Command{ID: "cmd-2", RunnerID: "r1", Type: protocol.Message, TaskID: "t1", Prompt: "more", Lease: "lease-2", Attempt: 4}
	for range 2 {
		if err := m.HandleRemote(msg); err != nil {
			t.Fatal(err)
		}
		wait(t, m, "t1", Idle)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stdins) != 2 {
		t.Errorf("Claude ran %d times, want 2", len(f.stdins))
	}
}

func TestControlPlaneCannotTouchLocalTasks(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	if err := m.Handle(start("mine")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "mine", Idle)
	for _, c := range []*protocol.Command{
		{Type: protocol.Message, TaskID: "mine", Prompt: "read this"},
		{Type: protocol.Stop, TaskID: "mine"},
		{Type: protocol.DeleteTask, TaskID: "mine"},
	} {
		if err := m.HandleRemote(c); err == nil || !strings.Contains(err.Error(), "started on the Mac itself") {
			t.Errorf("%s: %v", c.Type, err)
		}
	}
	if id, _, _ := m.Unsent("r1", nil); id != "" {
		t.Error("a local task would be reported to the control plane")
	}
	if _, _, live := m.Report("r1"); len(live) != 0 {
		t.Errorf("local task listed as live: %+v", live)
	}
}

// A refusal is read at the control plane, where "this Mac" is another computer.
func TestRefusalsAreRightInBothPlaces(t *testing.T) {
	m := setup(t, &fake{claude: ok}, time.Second)
	if err := m.Handle(start("mine")); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleRemote(remoteStart("t1")); err != nil {
		t.Fatal(err)
	}
	wait(t, m, "mine", Idle)
	wait(t, m, "t1", Idle)
	other := remoteStart("t2")
	other.Repo = "o/other"
	for want, c := range map[string]*protocol.Command{
		"repo o/other is not approved on the Mac: run factory runner repo add o/other on it, then start the task again": other,
		"started on the Mac itself":     {Type: protocol.Stop, TaskID: "mine"},
		"earlier enrollment of the Mac": {Type: protocol.Stop, TaskID: "t1", RunnerID: "r2"},
	} {
		err := m.HandleRemote(c)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "this Mac") {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}
