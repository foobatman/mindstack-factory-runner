package uplink

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// alerts collects what the owner is told.
type alerts struct {
	mu  sync.Mutex
	all []Alert
}

func (a *alerts) add(x Alert) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.all = append(a.all, x)
}

func (a *alerts) String() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var s []string
	for _, x := range a.all {
		s = append(s, string(x))
	}
	return strings.Join(s, " ")
}

func TestRevocationIsRemembered(t *testing.T) {
	s, dir, url := enrolled(t)
	told := &alerts{}
	o := quick(dir, &tasks{}, &logs{})
	o.Alert = told.add
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, o)
	}()
	eventually(t, "connected", func() bool { return readStatus(dir).Connected })
	s.mu.Lock()
	s.revoked = true
	s.mu.Unlock()
	eventually(t, "the owner is told", func() bool { return told.String() != "" })
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-done
	if told.String() != "revoked" {
		t.Errorf("told %q", told)
	}
	linked(t, o) // a restart
	time.Sleep(30 * time.Millisecond)
	for _, running := range []bool{true, false} {
		got := described(t, dir, running, time.Now())
		for _, want := range []string{"disconnected", clockTime(time.Now(), time.Now())[:2], "revoked", "r1", url, "factory runner enroll -url " + url} {
			if !strings.Contains(got, want) {
				t.Errorf("no %q in %q", want, got)
			}
		}
	}
	if told.String() != "revoked" {
		t.Errorf("told %q after a restart", told)
	}

	s.mu.Lock()
	s.revoked = false
	s.mu.Unlock()
	if _, err := Enroll(context.Background(), dir, url, "good-code", "test"); err != nil {
		t.Fatal(err)
	}
	if got := described(t, dir, true, time.Now()); strings.Contains(got, "disconnected") {
		t.Errorf("after enrolling: %q", got)
	}
}

func TestUnenrollClearsTheNotice(t *testing.T) {
	_, dir, url := enrolled(t)
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	writeStatus(t, dir, Status{RunnerID: "r1", Disconnected: &Disconnected{URL: url, At: time.Now()}})
	if described(t, dir, false, time.Now()) == "" {
		t.Error("nothing to clear")
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if got := described(t, dir, false, time.Now()); got != "" {
		t.Errorf("%q", got)
	}
}

// The runner hears that this Mac was revoked before unenroll has its answer.
// That is what the owner asked for, not news.
func TestOwnUnenrollIsNoAlert(t *testing.T) {
	s, dir, _ := enrolled(t)
	id, _ := Load(dir)
	told, f := &alerts{}, &tasks{}
	o := quick(dir, f, &logs{})
	o.Alert = told.add
	linked(t, o)
	eventually(t, "connected", func() bool { return readStatus(dir).Connected })
	s.answer(func(w http.ResponseWriter, path string, _ []byte) bool {
		if path != protocol.PathUnenroll {
			return false
		}
		s.revoked = true
		s.mu.Unlock()
		eventually(t, "the runner notices first", f.isStopped)
		time.Sleep(20 * time.Millisecond)
		s.mu.Lock()
		w.Write([]byte("{}"))
		return true
	})
	if err := Revoke(context.Background(), dir, id); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if got := described(t, dir, true, time.Now()); told.String() != "" || got != "" {
		t.Errorf("told %q, status %q", told, got)
	}
}

// A cancelled unenroll must not hide a real revocation later.
func TestCancelledUnenrollLeavesNoTrace(t *testing.T) {
	s, dir, _ := enrolled(t)
	id, _ := Load(dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Revoke(ctx, dir, id); err == nil {
		t.Fatal("no error")
	}
	told := &alerts{}
	o := quick(dir, &tasks{}, &logs{})
	o.Alert = told.add
	s.revoked = true
	linked(t, o)
	eventually(t, "the owner is told", func() bool { return told.String() == "revoked" })
}

func TestDuplicateAlertsOnce(t *testing.T) {
	s, dir, _ := enrolled(t)
	s.hook = func(w http.ResponseWriter, _ string, _ []byte) bool {
		refuse(w, protocol.CodeDuplicateRunner)
		return true
	}
	told := &alerts{}
	o := quick(dir, &tasks{}, &logs{})
	o.Alert = told.add
	linked(t, o)
	eventually(t, "the owner is told", func() bool { return told.String() != "" })
	time.Sleep(60 * time.Millisecond)
	if told.String() != "duplicate" {
		t.Errorf("told %q", told)
	}
	if got := described(t, dir, true, time.Now()); !strings.Contains(got, DuplicateProblem) {
		t.Errorf("%q", got)
	}
}

// If the identity cannot be deleted, the link must neither ask nor alert in a loop.
func TestRevocationWhenTheIdentityStays(t *testing.T) {
	s, dir, _ := enrolled(t)
	var mu sync.Mutex
	tries, stuck, calls := 0, true, 0
	s.hook = func(w http.ResponseWriter, _ string, _ []byte) bool {
		calls++
		refuse(w, protocol.CodeRevoked)
		return true
	}
	told, out := &alerts{}, &logs{}
	o := quick(dir, &tasks{}, out)
	o.Alert = told.add
	o.forget = func(d config.Dir) error {
		mu.Lock()
		defer mu.Unlock()
		tries++
		if stuck {
			return errors.New("read-only folder")
		}
		return forget(d)
	}
	linked(t, o)
	eventually(t, "the owner is told", func() bool { return told.String() != "" })
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	n := tries
	stuck = false
	mu.Unlock()
	if limit := int(200*time.Millisecond/(10*o.poll)) + 3; n < 3 || n > limit {
		t.Errorf("%d tries, want 3 to %d", n, limit)
	}
	if got := described(t, dir, true, time.Now()); !strings.Contains(got, "disconnected this Mac") {
		t.Errorf("%q", got)
	}
	eventually(t, "the identity is removed in the end", func() bool { id, err := Load(dir); return id == nil && err == nil })
	if told.String() != "revoked" {
		t.Errorf("told %q", told)
	}
	if n := strings.Count(out.String(), "read-only folder"); n != 1 {
		t.Errorf("logged %d times", n)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if calls > 3 { // the sync, and perhaps an event
		t.Errorf("asked %d times", calls)
	}
}

// blockStatus makes writing the status file fail until it is undone.
func blockStatus(t *testing.T, dir config.Dir) (undo func()) {
	t.Helper()
	os.Remove(statusPath(dir))
	if err := os.MkdirAll(statusPath(dir)+"/x", 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(statusPath(dir)); err != nil {
			t.Error(err)
		}
	}
}

const notRecorded = "recording that the control plane disconnected this Mac"

func TestDisconnectionIsRecordedAfterARetry(t *testing.T) {
	s, dir, _ := enrolled(t)
	undo := blockStatus(t, dir)
	out := &logs{}
	o := quick(dir, &tasks{}, out)
	o.backoff = 50 * time.Millisecond
	s.revoked = true
	linked(t, o)
	eventually(t, "the failure is logged", func() bool { return strings.Contains(out.String(), notRecorded) })
	if id, _ := Load(dir); id == nil {
		t.Error("forgotten before it was recorded")
	}
	undo()
	eventually(t, "the identity is removed", func() bool { id, err := Load(dir); return id == nil && err == nil })
	if got := described(t, dir, true, time.Now()); !strings.Contains(got, "disconnected this Mac") {
		t.Errorf("%q", got)
	}
}

func TestIdentityIsRemovedAlthoughNothingCanBeRecorded(t *testing.T) {
	s, dir, _ := enrolled(t)
	blockStatus(t, dir)
	told, out := &alerts{}, &logs{}
	o := quick(dir, &tasks{}, out)
	o.Alert = told.add
	o.statusEvery = time.Nanosecond
	linked(t, o)
	// The first failed write is logged; that must not hide this one.
	eventually(t, "an earlier failure is logged", func() bool { return strings.Contains(out.String(), "the status command") })
	s.mu.Lock()
	s.revoked = true
	s.mu.Unlock()
	eventually(t, "the owner is told", func() bool { return told.String() == "revoked" })
	if id, err := Load(dir); id != nil || err != nil {
		t.Errorf("still enrolled: %v %v", id, err)
	}
	if !strings.Contains(out.String(), notRecorded) {
		t.Errorf("not logged: %s", out)
	}
}
