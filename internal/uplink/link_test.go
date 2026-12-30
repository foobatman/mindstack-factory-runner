package uplink

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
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

// server is a control plane that hands out fixed commands.
type server struct {
	t   *testing.T
	key *ecdsa.PrivateKey

	mu       sync.Mutex
	device   *ecdsa.PublicKey
	commands []protocol.Envelope
	acks     []protocol.Ack
	events   []protocol.Event
	revoked  bool
	enrolled []protocol.EnrollRequest
	syncs    []protocol.SyncRequest
	// hook, if set, answers a signed request itself and reports that it did.
	hook func(w http.ResponseWriter, path string, body []byte) bool
	// hello, if set, answers the challenge instead.
	hello http.HandlerFunc
}

// proof is what the control plane with this key answers to a challenge.
func proof(key *ecdsa.PrivateKey, address, nonce string) protocol.HelloResponse {
	public, err := protocol.MarshalPublicKey(&key.PublicKey)
	if err != nil {
		panic(err)
	}
	signature, err := ecdsa.SignASN1(rand.Reader, key, protocol.HelloDigest(address, nonce))
	if err != nil {
		panic(err)
	}
	return protocol.HelloResponse{ControlKey: public, Address: address, Signature: signature}
}

// answerHello proves that a control plane has the key, at whichever address it
// was called.
func answerHello(w http.ResponseWriter, r *http.Request, body []byte, key *ecdsa.PrivateKey) {
	var in protocol.HelloRequest
	json.Unmarshal(body, &in)
	json.NewEncoder(w).Encode(proof(key, "http://"+r.Host, in.Nonce))
}

func pinOf(key *ecdsa.PrivateKey) string { return protocol.KeyPin(proof(key, "", "").ControlKey) }

func (s *server) pin() string { return pinOf(s.key) }

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.URL.Path == protocol.PathHello {
		if s.hello != nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			s.hello(w, r)
			return
		}
		answerHello(w, r, body, s.key)
		return
	}
	if r.URL.Path == protocol.PathEnroll {
		var in protocol.EnrollRequest
		json.Unmarshal(body, &in)
		if in.Code != "good-code" {
			refuse(w, protocol.CodeBadCode)
			return
		}
		device, err := protocol.ParsePublicKey(in.PublicKey)
		if err != nil {
			s.t.Error(err)
			return
		}
		if _, err := protocol.VerifyRequest(r, body, device, time.Now()); err != nil || r.Header.Get(protocol.HeaderRunner) != "" {
			s.t.Errorf("enrollment signature: %v, runner %q", err, r.Header.Get(protocol.HeaderRunner))
		}
		s.enrolled = append(s.enrolled, in)
		if s.hook != nil && s.hook(w, r.URL.Path, body) {
			return
		}
		s.device = device
		control, _ := protocol.MarshalPublicKey(&s.key.PublicKey)
		json.NewEncoder(w).Encode(protocol.EnrollResponse{RunnerID: "r1", Owner: "dev", ControlKey: control, Replaced: "old-mac"})
		return
	}
	if _, err := protocol.VerifyRequest(r, body, s.device, time.Now()); err != nil {
		s.t.Errorf("%s: %v", r.URL.Path, err)
	}
	if s.hook != nil && s.hook(w, r.URL.Path, body) {
		return
	}
	if s.revoked {
		refuse(w, protocol.CodeRevoked)
		return
	}
	switch r.URL.Path {
	case protocol.PathSync:
		var in protocol.SyncRequest
		json.Unmarshal(body, &in)
		s.acks = append(s.acks, in.Acks...)
		s.syncs = append(s.syncs, in)
		out := protocol.SyncResponse{}
		if len(s.acks) == 0 {
			out.Commands = s.commands
		}
		json.NewEncoder(w).Encode(out)
	case protocol.PathEvents:
		var in protocol.EventsRequest
		json.Unmarshal(body, &in)
		s.events = append(s.events, in.Events...)
		json.NewEncoder(w).Encode(protocol.EventsResponse{Saved: in.Events[len(in.Events)-1].N})
	}
}

// refuse answers as the control plane does when it does not do what was asked.
func refuse(w http.ResponseWriter, code protocol.ErrorCode) {
	w.WriteHeader(code.Status())
	json.NewEncoder(w).Encode(protocol.Error{Code: code, Message: "refused: " + string(code)})
}

// tasks records what the link does to the task manager.
type tasks struct {
	mu      sync.Mutex
	handled []string
	unsent  []protocol.Event
	stopped bool
	renewed []renewal
	current []string // the enrollments StopOthers was told to keep
	repos   []string
}

type renewal struct {
	sent, at time.Time
	length   time.Duration
}

func (f *tasks) Renew(sent time.Time, length time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renewed = append(f.renewed, renewal{sent, time.Now(), length})
}

func (f *tasks) Repos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.repos
}
func (f *tasks) Report(string) (int, int, []protocol.LiveTask) { return 4, 4, nil }
func (f *tasks) HandleRemote(c *protocol.Command) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handled = append(f.handled, c.ID)
	return nil
}
func (f *tasks) Unsent(_ string, _ map[string]bool) (string, []protocol.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.unsent) == 0 {
		return "", nil, nil
	}
	return "t1", slices.Clone(f.unsent), nil
}
func (f *tasks) Delivered(_ string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unsent = slices.DeleteFunc(f.unsent, func(e protocol.Event) bool { return e.N <= n })
}
func (f *tasks) StopOthers(current, _ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = append(f.current, current)
}
func (f *tasks) StopRemote(string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = true
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never happened: " + what)
		}
	}
}

func TestLink(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	s := &server{t: t, key: key}
	sign := func(seq uint64, id string, k *ecdsa.PrivateKey) protocol.Envelope {
		e, err := protocol.Sign(&protocol.Command{ID: id, RunnerID: "r1", Seq: seq, Expires: time.Now().Add(time.Minute),
			Type: protocol.Stop, TaskID: "t1"}, k)
		if err != nil {
			t.Fatal(err)
		}
		return *e
	}
	s.commands = []protocol.Envelope{sign(1, "good", key), sign(2, "forged", other)}
	web := httptest.NewServer(s)
	defer web.Close()

	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := Enroll(ctx, dir, web.URL, s.pin(), "wrong", "test"); err == nil {
		t.Fatal("a wrong code enrolled")
	}
	if _, err := Enroll(ctx, dir, web.URL, s.pin(), "good-code", "test"); err != nil {
		t.Fatal(err)
	}

	f := &tasks{unsent: []protocol.Event{{N: 1}, {N: 2}}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, Options{Dir: dir, Tasks: f, Log: slog.New(slog.DiscardHandler),
			poll: time.Millisecond, backoff: time.Millisecond})
	}()
	defer func() { cancel(); <-done }()

	eventually(t, "both commands acknowledged and events delivered", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.acks) >= 2 && len(s.events) >= 2
	})
	s.mu.Lock()
	if s.acks[0] != (protocol.Ack{ID: "good"}) || s.acks[1].ID != "forged" || s.acks[1].Code != protocol.AckRefusedCommand || s.acks[1].Error == "" {
		t.Errorf("acks = %+v", s.acks)
	}
	s.mu.Unlock()
	f.mu.Lock()
	if !slices.Equal(f.handled, []string{"good"}) {
		t.Errorf("applied %v, want only the properly signed command", f.handled)
	}
	f.mu.Unlock()

	s.mu.Lock()
	s.revoked = true
	s.mu.Unlock()
	eventually(t, "revocation", func() bool {
		id, err := Load(dir)
		return err == nil && id == nil
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.stopped {
		t.Error("tasks were not stopped")
	}
}

func TestCheckURL(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://factory.example.com":      true,
		"https://factory.example.com/":     true,
		"http://127.0.0.1:8080":            true,
		"http://localhost:8080":            true,
		"http://[::1]:8080":                true,
		"http://factory.example.com":       false,
		"http://192.168.1.4:8080":          false,
		"ftp://localhost":                  false,
		"https://user:pw@factory.example":  false,
		"https://factory.example.com/path": false,
		"factory.example.com":              false,
	} {
		if _, err := CheckURL(address); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
	const pasted = "Address https://factory.example.com" // Go's own words for it help nobody
	if _, err := CheckURL(pasted); err == nil || !strings.Contains(err.Error(), "is not a control plane address such as") {
		t.Errorf("%s: %v", pasted, err)
	}
}
