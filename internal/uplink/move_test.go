package uplink

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// at serves h at another address.
func at(t *testing.T, h http.Handler) string {
	t.Helper()
	web := httptest.NewServer(h)
	t.Cleanup(web.Close)
	return web.URL
}

func TestMove(t *testing.T) {
	s, dir, old := enrolled(t)
	before, _ := Load(dir)
	url := at(t, s)
	if err := Move(context.Background(), dir, url+"/"); err != nil {
		t.Fatal(err)
	}
	after, err := Load(dir)
	if err != nil || after.URL != url || after.URL == old {
		t.Fatalf("saved %+v, %v", after, err)
	}
	after.URL = before.URL
	if after.RunnerID != before.RunnerID || string(after.ControlKey) != string(before.ControlKey) || after.Machine != before.Machine || after.Owner != before.Owner {
		t.Errorf("something else changed: %+v, was %+v", after, before)
	}
	if n := len(s.requests()); n != 1 {
		t.Errorf("enrolled %d times", n)
	}
}

// Whoever answers at a mistyped or a false address must not get this Mac's work.
func TestMoveOnlyToTheSameControlPlane(t *testing.T) {
	s, dir, old := enrolled(t)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	relay := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = strings.TrimPrefix(old, "http://") // the real one signs its own address
		s.ServeHTTP(w, r)
	})
	for name, c := range map[string]struct {
		url, want string
		other     bool
	}{
		"another control plane": {at(t, &server{t: t, key: other}), "another control plane", true},
		"one that passes it on": {at(t, relay), "reached at " + old, false},
		"something else":        {at(t, http.NotFoundHandler()), "404", false},
		"nothing":               {"http://127.0.0.1:1", "http://127.0.0.1:1 cannot be reached", false},
		"no https":              {"http://factory.example.com", "https", false},
	} {
		t.Run(name, func(t *testing.T) {
			err := Move(context.Background(), dir, c.url)
			if err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrOtherControlPlane) != c.other {
				t.Errorf("error %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "dial tcp") {
				t.Errorf("not for people: %v", err)
			}
			if id, err := Load(dir); err != nil || id.URL != old {
				t.Errorf("saved %+v, %v", id, err)
			}
		})
	}
}

func TestMoveNeedsAnEnrollmentOfThisMac(t *testing.T) {
	thisMac(t, "one", nil)
	s, dir, _ := enrolled(t)
	url := at(t, s)
	thisMac(t, "another", nil)
	if err := Move(context.Background(), dir, url); err == nil || !strings.Contains(err.Error(), "copied") {
		t.Errorf("a copied folder: %v", err)
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := Move(context.Background(), dir, url); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Errorf("without an enrollment: %v", err)
	}
}

// A runner that is on goes on at the new address, and its tasks are not stopped,
// whatever is still said at the old one.
func TestARunningLinkFollowsAMove(t *testing.T) {
	for _, last := range []protocol.ErrorCode{"", protocol.CodeRevoked, protocol.CodeDuplicateRunner} {
		t.Run("old one says "+string(last), func(t *testing.T) {
			s, dir, _ := enrolled(t)
			told, f := &alerts{}, &tasks{}
			o := quick(dir, f, &logs{})
			o.Alert = told.add
			linked(t, o)
			eventually(t, "connected", func() bool { return readStatus(dir).Connected })

			reached := make(chan struct{}, 1000)
			url := at(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == protocol.PathSync {
					reached <- struct{}{}
					w.Write([]byte("{}"))
					return
				}
				s.ServeHTTP(w, r)
			}))
			if last != "" { // it answers a call that began before the move, after it
				began, moved := make(chan struct{}, 1000), make(chan struct{})
				release := sync.OnceFunc(func() { close(moved) })
				defer release()
				s.answer(func(w http.ResponseWriter, path string, _ []byte) bool {
					if path != protocol.PathSync {
						return false
					}
					began <- struct{}{}
					s.mu.Unlock()
					<-moved
					s.mu.Lock()
					refuse(w, last)
					return true
				})
				<-began
				defer func() { s.answer(nil) }()
				if err := Move(context.Background(), dir, url); err != nil {
					t.Fatal(err)
				}
				release()
			} else if err := Move(context.Background(), dir, url); err != nil {
				t.Fatal(err)
			}
			select {
			case <-reached:
			case <-time.After(5 * time.Second):
				t.Fatal("no call at the new address")
			}
			if f.isStopped() || told.String() != "" {
				t.Errorf("tasks stopped: %v, told %q", f.isStopped(), told)
			}
			if id, _ := Load(dir); id == nil || id.URL != url {
				t.Errorf("saved %+v", id)
			}
		})
	}
}

func TestSwitch(t *testing.T) {
	s, dir, old := enrolled(t)
	revoked := 0
	s.answer(func(w http.ResponseWriter, path string, _ []byte) bool { // its signature was checked before
		if path == protocol.PathUnenroll {
			revoked++
			w.Write([]byte("{}"))
		}
		return path == protocol.PathUnenroll
	})
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	next := &server{t: t, key: key}
	url := at(t, next)

	// What goes wrong leaves the old connection as it was.
	if _, _, err := Switch(context.Background(), dir, url, next.pin(), "bad-code", "test"); err == nil {
		t.Fatal("a wrong code was taken")
	}
	if id, _ := Load(dir); id.URL != old || revoked != 0 {
		t.Fatalf("after a wrong code: %+v, revoked %d times", id, revoked)
	}
	if _, err := deviceKey(dir); err != nil {
		t.Error(err)
	}

	e, untold, err := Switch(context.Background(), dir, url, next.pin(), "good-code", "test")
	if err != nil || untold != nil || e.URL != url {
		t.Fatalf("%+v, %v, %v", e, untold, err)
	}
	if id, _ := Load(dir); id.URL != url || revoked != 1 {
		t.Errorf("%+v, the old one was told %d times", id, revoked)
	}
	if unenrolling(dir, "r1") {
		t.Error("it still counts as disconnecting")
	}
}

func TestSwitchWithoutTheOldOne(t *testing.T) {
	s, dir, _ := enrolled(t)
	s.answer(func(w http.ResponseWriter, path string, _ []byte) bool {
		w.WriteHeader(http.StatusBadGateway)
		return true
	})
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	next := &server{t: t, key: key}
	e, untold, err := Switch(context.Background(), dir, at(t, next), next.pin(), "good-code", "test")
	if err != nil || e == nil || untold == nil {
		t.Errorf("%+v, %v, %v", e, untold, err)
	}
}
