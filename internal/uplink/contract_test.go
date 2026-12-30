package uplink

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// quick are options that make the link fast enough for tests.
func quick(dir config.Dir, f Tasks, out *logs) Options {
	return Options{Dir: dir, Tasks: f, Log: slog.New(slog.NewTextHandler(out, nil)), poll: time.Millisecond, backoff: 2 * time.Millisecond}
}

func (f *tasks) isStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped
}

func (f *tasks) renewals() []renewal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]renewal(nil), f.renewed...)
}

func (s *server) synced() []protocol.SyncRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]protocol.SyncRequest(nil), s.syncs...)
}

func TestSyncSaysWhoIsAsking(t *testing.T) {
	s, dir, _ := enrolled(t)
	e, err := protocol.Sign(&protocol.Command{ID: "c1", RunnerID: "r1", Seq: 41, Expires: time.Now().Add(time.Minute),
		Type: protocol.Stop, TaskID: "t1"}, s.key)
	if err != nil {
		t.Fatal(err)
	}
	s.commands = []protocol.Envelope{*e}
	var events protocol.EventsRequest
	s.hook = func(_ http.ResponseWriter, path string, body []byte) bool {
		if path == protocol.PathEvents {
			json.Unmarshal(body, &events)
		}
		return false
	}
	run := func() (first, last protocol.SyncRequest) {
		before := len(s.synced())
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(ctx, quick(dir, &tasks{unsent: []protocol.Event{{N: 1}}}, &logs{}))
		}()
		defer func() {
			cancel()
			<-done
			time.Sleep(20 * time.Millisecond) // the server may still be reading a call that was cut off
		}()
		eventually(t, "three syncs", func() bool { return len(s.synced()) >= before+3 })
		all := s.synced()[before:]
		return all[0], all[len(all)-1]
	}
	first, last := run()
	if first.Protocol != protocol.Version || first.LastSeq != 0 || last.LastSeq != 41 {
		t.Errorf("protocol %d, last_seq %d then %d", first.Protocol, first.LastSeq, last.LastSeq)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(first.Instance) || last.Instance != first.Instance {
		t.Errorf("instance %q then %q", first.Instance, last.Instance)
	}
	s.mu.Lock()
	if events.Instance != first.Instance {
		t.Errorf("events came from %q", events.Instance)
	}
	s.mu.Unlock()
	restarted, _ := run()
	if restarted.Instance == first.Instance || restarted.LastSeq != 41 {
		t.Errorf("after a restart: instance %q, last_seq %d", restarted.Instance, restarted.LastSeq)
	}
}

func TestSyncRenewsTheLease(t *testing.T) {
	s, dir, _ := enrolled(t)
	n := 0
	s.hook = func(w http.ResponseWriter, path string, _ []byte) bool {
		if path != protocol.PathSync {
			return false
		}
		n++
		time.Sleep(20 * time.Millisecond) // a held call
		switch n {
		case 1:
			json.NewEncoder(w).Encode(map[string]any{}) // says nothing about the lease
		case 2:
			refuse(w, protocol.CodeInternal)
		case 3:
			json.NewEncoder(w).Encode(protocol.SyncResponse{LeaseSeconds: 75})
		default:
			json.NewEncoder(w).Encode(protocol.SyncResponse{LeaseSeconds: 1 << 60})
		}
		return true
	}
	f := &tasks{}
	linked(t, quick(dir, f, &logs{}))
	eventually(t, "three renewals", func() bool { return len(f.renewals()) >= 3 })
	got := f.renewals()
	if got[0].length != protocol.LeaseLength || got[1].length != 75*time.Second || got[2].length != time.Hour {
		t.Errorf("leases of %v, %v and %v", got[0].length, got[1].length, got[2].length)
	}
	// The control plane counts from the start of the call, so the runner must too.
	if got[0].at.Sub(got[0].sent) < 20*time.Millisecond {
		t.Error("the lease is counted from the reply")
	}
	if syncs := func() int { s.mu.Lock(); defer s.mu.Unlock(); return n }(); syncs < 4 {
		t.Errorf("%d syncs gave %d renewals: a refused one counted", syncs, len(got))
	}
}

// restless is a Mac whose report never stays the same.
type restless struct {
	tasks
	n int
}

func (r *restless) Report(string) (int, int, []protocol.LiveTask) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	return r.n % 7, 8, nil
}

// Giving up a held sync is not a completed one, so while the report keeps
// changing one has to be let through before the lease runs out.
func TestChangingReportDoesNotLoseTheLease(t *testing.T) {
	s, dir, _ := enrolled(t)
	calls := 0
	f := &restless{}
	s.hook = func(w http.ResponseWriter, path string, _ []byte) bool {
		if path != protocol.PathSync {
			return false
		}
		calls++
		if len(f.renewals()) > 0 { // the first must arrive, to make the lease short
			s.mu.Unlock()
			time.Sleep(50 * time.Millisecond) // held
			s.mu.Lock()
		}
		json.NewEncoder(w).Encode(protocol.SyncResponse{LeaseSeconds: 1})
		return true
	}
	o := quick(dir, f, &logs{})
	o.minLease = time.Second
	linked(t, o)
	eventually(t, "four renewals", func() bool { return len(f.renewals()) >= 4 })
	got := f.renewals()
	for i := 1; i < len(got); i++ {
		if gap := got[i].at.Sub(got[i-1].sent); gap > time.Second {
			t.Errorf("the lease ran out for %v while the server was healthy", gap-time.Second)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if calls < 3*len(got) {
		t.Errorf("%d calls for %d renewals: a changed report is not sent at once", calls, len(got))
	}
}

func TestCopiedMacDoesNotConnect(t *testing.T) {
	thisMac(t, "A", nil)
	s, dir, _ := enrolled(t)
	thisMac(t, "B", nil)
	calls := 0
	s.hook = func(http.ResponseWriter, string, []byte) bool { calls++; return false }
	f, out := &tasks{unsent: []protocol.Event{{N: 1}}}, &logs{}
	linked(t, quick(dir, f, out))
	eventually(t, "its tasks are stopped", f.isStopped)
	time.Sleep(50 * time.Millisecond)
	if n := strings.Count(out.String(), "copied from another Mac"); n != 1 {
		t.Errorf("logged %d times: %s", n, out)
	}
	if id, _ := Load(dir); id == nil {
		t.Error("the identity is gone")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if calls != 0 {
		t.Errorf("a copy called the control plane %d times", calls)
	}
}

func TestSupersededRunnerStops(t *testing.T) {
	s, dir, _ := enrolled(t)
	calls := 0
	s.hook = func(w http.ResponseWriter, path string, _ []byte) bool {
		if path == protocol.PathSync {
			calls++
		}
		refuse(w, protocol.CodeDuplicateRunner)
		return true
	}
	f, out := &tasks{unsent: []protocol.Event{{N: 1}}}, &logs{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, quick(dir, f, out))
	}()
	eventually(t, "its tasks are stopped", f.isStopped)
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	if calls != 1 {
		t.Errorf("synced %d times after being told to stop", calls)
	}
	s.mu.Unlock()
	id, err := Load(dir)
	if err != nil || id == nil {
		t.Fatalf("the identity is gone: %v", err)
	}
	if Problem(dir, id) != DuplicateProblem {
		t.Errorf("status would say %q", Problem(dir, id))
	}
	if n := strings.Count(out.String(), "level=ERROR"); n != 1 {
		t.Errorf("logged %d times: %s", n, out)
	}
	cancel()
	<-done

	// Restarted, it takes over again.
	s.mu.Lock()
	s.hook = nil
	s.mu.Unlock()
	linked(t, quick(dir, &tasks{}, &logs{}))
	eventually(t, "a restarted runner syncs", func() bool { return len(s.synced()) > 0 })
	if got := Problem(dir, id); got != "" {
		t.Errorf("status still says %q", got)
	}
}

func TestRefusalsThatAreRetried(t *testing.T) {
	for name, c := range map[string]struct {
		answer func(http.ResponseWriter)
		logged string
	}{
		"wrong clock":       {func(w http.ResponseWriter) { refuse(w, protocol.CodeClockSkew) }, "this Mac's clock is wrong"},
		"too many requests": {func(w http.ResponseWriter) { refuse(w, protocol.CodeRateLimited) }, "rate_limited"},
		// Only the control plane itself can revoke a runner.
		"a proxy's 410": {func(w http.ResponseWriter) { http.Error(w, "<h1>Gone\x1b[2J</h1>", http.StatusGone) }, "410: <h1>Gone"},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir, _ := enrolled(t)
			calls := 0
			s.hook = func(w http.ResponseWriter, _ string, _ []byte) bool { calls++; c.answer(w); return true }
			f, out := &tasks{}, &logs{}
			linked(t, quick(dir, f, out))
			eventually(t, "it is tried again", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return calls >= 3 })
			if id, _ := Load(dir); id == nil || f.isStopped() {
				t.Error("treated as a revocation")
			}
			if !strings.Contains(out.String(), c.logged) || strings.Contains(out.String(), "x1b") {
				t.Errorf("logged: %s", out)
			}
		})
	}
}

// One reply that never comes must not lead to a pause: the next sync has to
// complete before the lease that the one before it renewed has run out. The
// times are the real ones, scaled down.
func TestOneLostReplyDoesNotPause(t *testing.T) {
	const scale = 30
	s, dir, _ := enrolled(t)
	calls := 0
	s.hook = func(w http.ResponseWriter, path string, _ []byte) bool {
		if path != protocol.PathSync {
			return false
		}
		calls++
		wait := serverHold / scale
		if calls == 2 { // the reply is lost
			wait = 2 * defaultTimeout / scale
		}
		s.mu.Unlock()
		time.Sleep(wait)
		s.mu.Lock()
		json.NewEncoder(w).Encode(protocol.SyncResponse{})
		return true
	}
	f := &tasks{}
	o := quick(dir, f, &logs{})
	o.timeout, o.backoff = defaultTimeout/scale, defaultBackoff/scale
	linked(t, o)
	eventually(t, "two renewals", func() bool { return len(f.renewals()) >= 2 })
	got := f.renewals()
	if gap, lease := got[1].at.Sub(got[0].sent), protocol.LeaseLength/scale; gap >= lease {
		t.Errorf("renewed after %v, but the lease is %v", gap*scale, protocol.LeaseLength)
	}
}

// A lease too short to be renewed in time would pause everything, all the time.
func TestShortLeaseIsRaised(t *testing.T) {
	s, dir, _ := enrolled(t)
	s.hook = func(w http.ResponseWriter, path string, _ []byte) bool {
		if path != protocol.PathSync {
			return false
		}
		json.NewEncoder(w).Encode(protocol.SyncResponse{LeaseSeconds: 5})
		return true
	}
	f, out := &tasks{}, &logs{}
	linked(t, quick(dir, f, out))
	eventually(t, "three renewals", func() bool { return len(f.renewals()) >= 3 })
	for _, r := range f.renewals() {
		if r.length != time.Minute {
			t.Errorf("a lease of %v", r.length)
		}
	}
	if n := strings.Count(out.String(), "lease"); n != 1 {
		t.Errorf("logged %d times: %s", n, out)
	}
}

// The control plane offers these to the Mac's owner, so it hears of a change at once
// and not only when a held call ends.
func TestRepositoriesAreReported(t *testing.T) {
	s, dir, _ := enrolled(t)
	last := func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.syncs) == 0 {
			return nil
		}
		return s.syncs[len(s.syncs)-1].Repos
	}
	f := &tasks{repos: []string{"o/r", "o/s"}}
	s.hook = func(w http.ResponseWriter, path string, body []byte) bool {
		if path != protocol.PathSync {
			return false
		}
		var in protocol.SyncRequest
		json.Unmarshal(body, &in)
		s.syncs = append(s.syncs, in)
		if len(s.syncs) == 2 { // the first is not held
			s.mu.Unlock()
			time.Sleep(3 * time.Second)
			s.mu.Lock()
		}
		json.NewEncoder(w).Encode(protocol.SyncResponse{LeaseSeconds: 60})
		return true
	}
	linked(t, quick(dir, f, &logs{}))
	eventually(t, "both are reported", func() bool { return slices.Equal(last(), []string{"o/r", "o/s"}) })
	eventually(t, "a held call", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.syncs) >= 2 })
	f.mu.Lock()
	f.repos = []string{"o/s"}
	f.mu.Unlock()
	began := time.Now()
	eventually(t, "the removal is reported", func() bool { return slices.Equal(last(), []string{"o/s"}) })
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("after %s", took)
	}
}
