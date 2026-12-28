package uplink

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// waiting enrolls with a control plane that has not approved this Mac yet. It
// also sends a command, which it must not. approve makes it an ordinary one.
func waiting(t *testing.T) (s *server, dir config.Dir, approve func()) {
	t.Helper()
	s, dir, url := unenrolled(t)
	early, err := protocol.Sign(&protocol.Command{ID: "early", RunnerID: "r1", Seq: 1, Expires: time.Now().Add(time.Minute),
		Type: protocol.Stop, TaskID: "t1"}, s.key)
	if err != nil {
		t.Fatal(err)
	}
	s.answer(func(w http.ResponseWriter, path string, body []byte) bool {
		switch path {
		case protocol.PathEnroll:
			var in protocol.EnrollRequest
			json.Unmarshal(body, &in)
			s.device, _ = protocol.ParsePublicKey(in.PublicKey)
			json.NewEncoder(w).Encode(protocol.EnrollResponse{RunnerID: "r1", Owner: "dev", ControlKey: proof(s.key, "", "").ControlKey, AwaitingApproval: true})
		case protocol.PathSync:
			s.syncs = append(s.syncs, protocol.SyncRequest{})
			json.NewEncoder(w).Encode(protocol.SyncResponse{AwaitingApproval: true, Commands: []protocol.Envelope{*early}})
		default:
			return false
		}
		return true
	})
	got, err := Enroll(context.Background(), dir, url, s.pin(), "good-code", "test")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Awaiting {
		t.Error("enroll does not say that approval is needed")
	}
	return s, dir, func() { s.answer(nil) }
}

func TestStatusWhileWaitingForApproval(t *testing.T) {
	s, dir, approve := waiting(t)
	fingerprint, err := Fingerprint(dir)
	if err != nil || fingerprint != protocol.Fingerprint(s.requests()[0].PublicKey) {
		t.Fatalf("fingerprint %q, %v", fingerprint, err)
	}
	says := func(running bool) bool {
		got := described(t, dir, running, time.Now())
		return strings.Contains(got, "waiting for approval") && strings.Contains(got, fingerprint)
	}
	if !says(false) || !says(true) {
		t.Errorf("before the first contact: %q", described(t, dir, true, time.Now()))
	}
	o := quick(dir, &tasks{}, &logs{})
	o.waitEvery = time.Millisecond
	linked(t, o)
	eventually(t, "connected", func() bool { return readStatus(dir).Connected })
	if !says(true) {
		t.Errorf("while waiting: %q", described(t, dir, true, time.Now()))
	}
	approve()
	eventually(t, "approved", func() bool {
		return !strings.Contains(described(t, dir, true, time.Now()), "approval")
	})
}

func TestNothingIsAppliedBeforeApproval(t *testing.T) {
	_, dir, approve := waiting(t)
	f, told := &tasks{}, make(chan Alert, 10)
	o := quick(dir, f, &logs{})
	o.waitEvery = time.Millisecond
	o.Alert = func(a Alert) { told <- a }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); Run(ctx, o) }()
	eventually(t, "connected", func() bool { return readStatus(dir).Connected })
	time.Sleep(20 * time.Millisecond)
	cancel()
	<-done
	if len(f.handled) != 0 || len(f.renewed) != 0 || len(told) != 0 {
		t.Errorf("applied %v, renewed %v, %d alerts", f.handled, f.renewed, len(told))
	}

	approve() // while the runner is not running: the owner is told all the same
	linked(t, o)
	eventually(t, "the owner is told", func() bool { return len(told) > 0 })
	time.Sleep(20 * time.Millisecond)
	if a := <-told; a != AlertApproved || len(told) != 0 {
		t.Errorf("told %q and %d more", a, len(told))
	}
}

func TestWaitingAsksSeldom(t *testing.T) {
	s, dir, _ := waiting(t)
	o := quick(dir, &tasks{}, &logs{})
	o.waitEvery = 100 * time.Millisecond
	linked(t, o)
	time.Sleep(250 * time.Millisecond)
	if n := len(s.synced()); n < 1 || n > 3 {
		t.Errorf("asked %d times in 250 ms", n)
	}
	if defaultWaitEvery != 5*time.Second {
		t.Error(defaultWaitEvery)
	}
}

func TestNotApprovedInTime(t *testing.T) {
	s, dir, _ := waiting(t)
	s.answer(func(w http.ResponseWriter, _ string, _ []byte) bool { refuse(w, protocol.CodeRevoked); return true })
	linked(t, quick(dir, &tasks{}, &logs{}))
	eventually(t, "it is told", func() bool { return strings.Contains(described(t, dir, true, time.Now()), "was not approved") })
	if got := described(t, dir, true, time.Now()); strings.Contains(got, "waiting for approval") || strings.Contains(got, "stopped its tasks") {
		t.Error(got)
	}
}
