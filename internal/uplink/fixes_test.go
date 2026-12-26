package uplink

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// enrolled starts a control plane and enrolls a fresh Mac with it.
func enrolled(t *testing.T) (*server, config.Dir, string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	s := &server{t: t, key: key}
	web := httptest.NewServer(s)
	t.Cleanup(web.Close)
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Enroll(context.Background(), dir, web.URL, "good-code", "test"); err != nil {
		t.Fatal(err)
	}
	return s, dir, web.URL
}

// logs collects what the link logs.
type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// linked runs the link until the test ends.
func linked(t *testing.T, o Options) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, o)
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func TestCommandThatIsNotCurrentIsLeftForLater(t *testing.T) {
	s, dir, _ := enrolled(t)
	sign := func(seq uint64, id string, expires time.Duration) protocol.Envelope {
		e, err := protocol.Sign(&protocol.Command{ID: id, RunnerID: "r1", Seq: seq, Expires: time.Now().Add(expires),
			Type: protocol.Stop, TaskID: "t1"}, s.key)
		if err != nil {
			t.Fatal(err)
		}
		return *e
	}
	batch := []protocol.Envelope{sign(1, "late", -time.Second), sign(2, "next", time.Minute)}
	syncs := 0
	var acks []protocol.Ack
	s.hook = func(w http.ResponseWriter, path string, body []byte) bool {
		if path != protocol.PathSync {
			return false
		}
		var in protocol.SyncRequest
		json.Unmarshal(body, &in)
		syncs++
		acks = append(acks, in.Acks...)
		json.NewEncoder(w).Encode(protocol.SyncResponse{Commands: batch})
		return true
	}
	f, out := &tasks{}, &logs{}
	linked(t, Options{Dir: dir, Tasks: f, Log: slog.New(slog.NewTextHandler(out, nil)),
		poll: time.Millisecond, backoff: 20 * time.Millisecond})
	time.Sleep(200 * time.Millisecond)

	s.mu.Lock()
	defer s.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(acks) != 0 || len(f.handled) != 0 {
		t.Errorf("acked %+v, applied %v; want neither", acks, f.handled)
	}
	if syncs < 2 || syncs > 6 {
		t.Errorf("%d syncs in 200ms, want a backoff between them", syncs)
	}
	if !strings.Contains(out.String(), "level=WARN") || !strings.Contains(out.String(), "clock") {
		t.Errorf("no warning about the clock: %s", out)
	}
}

func TestEmptyRepliesDoNotSpin(t *testing.T) {
	s, dir, _ := enrolled(t)
	syncs := 0
	s.hook = func(w http.ResponseWriter, path string, _ []byte) bool {
		if path != protocol.PathSync {
			return false
		}
		syncs++
		json.NewEncoder(w).Encode(protocol.SyncResponse{})
		return true
	}
	linked(t, Options{Dir: dir, Tasks: &tasks{}, Log: slog.New(slog.DiscardHandler),
		poll: time.Millisecond, backoff: 50 * time.Millisecond})
	time.Sleep(220 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if syncs < 2 || syncs > 6 {
		t.Errorf("%d syncs in 220ms with a 50ms minimum", syncs)
	}
}

func TestLateRevocationKeepsANewEnrollment(t *testing.T) {
	s, dir, _ := enrolled(t)
	newer := &Identity{URL: "http://127.0.0.1:1", RunnerID: "r2", ControlKey: []byte("x")}
	answered := make(chan struct{})
	var once sync.Once
	s.hook = func(w http.ResponseWriter, path string, _ []byte) bool {
		// Enrolled again while this request was on its way.
		once.Do(func() {
			if err := config.WriteJSON(identityPath(dir), newer); err != nil {
				t.Error(err)
			}
			close(answered)
		})
		http.Error(w, "revoked", http.StatusGone)
		return true
	}
	// A long poll, so that the reply arrives before the change is noticed.
	linked(t, Options{Dir: dir, Tasks: &tasks{}, Log: slog.New(slog.DiscardHandler),
		poll: time.Hour, backoff: time.Millisecond})
	<-answered
	time.Sleep(100 * time.Millisecond)
	id, err := Load(dir)
	if err != nil || id == nil || id.RunnerID != "r2" {
		t.Errorf("the newer enrollment is gone: %+v %v", id, err)
	}
}

// pair is a task manager with events waiting for two tasks.
type pair struct{ tasks }

func (p *pair) Delivered(task string, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unsent = slices.DeleteFunc(p.unsent, func(e protocol.Event) bool { return e.TaskID == task && e.N <= n })
}

func (p *pair) Unsent(_ string, skip map[string]bool) (string, []protocol.Event, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, id := range []string{"t1", "t2"} {
		events := slices.DeleteFunc(slices.Clone(p.unsent), func(e protocol.Event) bool { return e.TaskID != id })
		if !skip[id] && len(events) > 0 {
			return id, events, nil
		}
	}
	return "", nil, nil
}

func TestFailingTaskDoesNotBlockOthers(t *testing.T) {
	s, dir, _ := enrolled(t)
	tries, delivered := 0, false
	s.hook = func(w http.ResponseWriter, path string, body []byte) bool {
		if path != protocol.PathEvents {
			return false
		}
		var in protocol.EventsRequest
		json.Unmarshal(body, &in)
		if in.TaskID == "t1" {
			tries++
			http.Error(w, "broken", http.StatusInternalServerError)
			return true
		}
		delivered = true
		return false
	}
	f := &pair{tasks{unsent: []protocol.Event{{N: 1, TaskID: "t1"}, {N: 2, TaskID: "t2"}}}}
	linked(t, Options{Dir: dir, Tasks: f, Log: slog.New(slog.DiscardHandler),
		poll: time.Millisecond, backoff: 10 * time.Millisecond})
	eventually(t, "the other task's events arrive and the failing one is tried again", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return delivered && tries >= 3
	})
}

func TestUnenrollStopsItsTasks(t *testing.T) {
	_, dir, _ := enrolled(t)
	f := &tasks{}
	linked(t, Options{Dir: dir, Tasks: f, Log: slog.New(slog.DiscardHandler),
		poll: time.Millisecond, backoff: time.Millisecond})
	kept := func(want string) func() bool {
		return func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.current) > 0 && f.current[len(f.current)-1] == want
		}
	}
	eventually(t, "the link knows its enrollment", kept("r1"))
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	eventually(t, "tasks of the removed enrollment are stopped", kept(""))
}
