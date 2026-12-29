package uplink

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// loseReplies makes the server do its work and then drop the connection.
func loseReplies(w http.ResponseWriter, path string, _ []byte) bool {
	if path != protocol.PathEnroll {
		return false
	}
	c, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		panic(err)
	}
	c.Close()
	return true
}

// answer sets the hook while the server may be running.
func (s *server) answer(hook func(http.ResponseWriter, string, []byte) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hook = hook
}

func (s *server) requests() []protocol.EnrollRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enrolled
}

// unenrolled is a fresh Mac and a control plane that knows nothing of it.
func unenrolled(t *testing.T) (*server, config.Dir, string) {
	t.Helper()
	s, dir, url := enrolled(t)
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	s.enrolled = nil
	return s, dir, url
}

func TestEnrollAsksAndSaves(t *testing.T) {
	s, dir, url := unenrolled(t)
	got, err := Enroll(context.Background(), dir, url, s.pin(), " good-code ", "v9")
	if err != nil {
		t.Fatal(err)
	}
	if got.RunnerID != "r1" || got.Owner != "dev" || got.Replaced != "old-mac" || got.URL != url {
		t.Errorf("%+v", got)
	}
	if in := s.requests()[0]; in.Protocol != protocol.Version || in.Version != "v9" || in.Name == "" || in.Code != "good-code" || in.ControlPin != s.pin() {
		t.Errorf("sent %+v", in)
	}
	id, err := Load(dir)
	if err != nil || id == nil || id.RunnerID != "r1" {
		t.Errorf("saved %+v %v", id, err)
	}
}

func TestLostEnrollmentReply(t *testing.T) {
	s, dir, url := unenrolled(t)
	s.answer(loseReplies)
	if _, err := Enroll(context.Background(), dir, url, s.pin(), "good-code", "test"); err == nil {
		t.Fatal("no error without a reply")
	}
	if id, _ := Load(dir); id != nil {
		t.Fatal("enrolled without a reply")
	}
	st, err := os.Stat(dir.Path("secrets", pendingName))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("pending key: %v %v", st, err)
	}
	if b, _ := os.ReadFile(dir.Path("secrets", pendingName)); bytes.Contains(bytes.ToUpper(b), []byte("GOOD")) {
		t.Error("the code is on disk")
	}
	s.answer(nil)
	if _, err := Enroll(context.Background(), dir, url, s.pin(), "good-code", "test"); err != nil {
		t.Fatal(err)
	}
	if len(s.requests()) != 2 || !bytes.Equal(s.requests()[0].PublicKey, s.requests()[1].PublicKey) {
		t.Error("the second try did not use the same key")
	}
	if _, err := os.Stat(dir.Path("secrets", pendingName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the pending key is still there: %v", err)
	}
	// The key that was kept is the one that signs.
	key, err := deviceKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if public, _ := protocol.MarshalPublicKey(&key.PublicKey); !bytes.Equal(public, s.requests()[1].PublicKey) {
		t.Error("the saved key is not the enrolled one")
	}
}

func TestPendingKeyIsDiscarded(t *testing.T) {
	answer := func(code protocol.ErrorCode) func(http.ResponseWriter, string, []byte) bool {
		return func(w http.ResponseWriter, _ string, _ []byte) bool { refuse(w, code); return true }
	}
	for name, c := range map[string]struct {
		first, second string // codes
		otherServer   bool
		reply         func(http.ResponseWriter, string, []byte) bool
		reused        bool
	}{
		"lost reply":        {first: "good-code", second: "good-code", reply: loseReplies, reused: true},
		"typed another way": {first: "good-code", second: "GOODCODE", reply: loseReplies, reused: true},
		"server trouble":    {first: "good-code", second: "good-code", reply: answer(protocol.CodeInternal), reused: true},
		"refused code":      {first: "good-code", second: "good-code", reply: answer(protocol.CodeBadCode)},
		"other code":        {first: "good-code", second: "new-code", reply: loseReplies},
		"other address":     {first: "good-code", second: "good-code", otherServer: true, reply: loseReplies},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var keys [][]byte
			key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.URL.Path == protocol.PathHello {
					answerHello(w, r, body, key)
					return
				}
				var in protocol.EnrollRequest
				json.Unmarshal(body, &in)
				mu.Lock()
				keys = append(keys, in.PublicKey)
				mu.Unlock()
				c.reply(w, r.URL.Path, nil)
			}))
			defer web.Close()
			t.Setenv("FACTORY_HOME", t.TempDir())
			dir, err := config.Open()
			if err != nil {
				t.Fatal(err)
			}
			second := web.URL
			if c.otherServer {
				second = strings.Replace(web.URL, "127.0.0.1", "localhost", 1)
			}
			Enroll(context.Background(), dir, web.URL, pinOf(key), c.first, "test")
			Enroll(context.Background(), dir, second, pinOf(key), c.second, "test")
			mu.Lock()
			defer mu.Unlock()
			if len(keys) != 2 || bytes.Equal(keys[0], keys[1]) != c.reused {
				t.Errorf("%d calls, same key %v, want %v", len(keys), !c.reused, c.reused)
			}
		})
	}
}

// What the server says is printed and saved, so it must be plain and short.
func TestEnrollReplyIsChecked(t *testing.T) {
	s, dir, url := unenrolled(t)
	control, _ := protocol.MarshalPublicKey(&s.key.PublicKey)
	another, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	reply := func(r protocol.EnrollResponse) {
		s.answer(func(w http.ResponseWriter, _ string, _ []byte) bool { json.NewEncoder(w).Encode(r); return true })
	}
	for name, r := range map[string]protocol.EnrollResponse{
		"no runner id":  {ControlKey: control},
		"bad runner id": {RunnerID: "r1\nX: y", ControlKey: control},
		"no key":        {RunnerID: "r1"},
		"another key":   {RunnerID: "r1", ControlKey: proof(another, "", "").ControlKey},
	} {
		reply(r)
		if _, err := Enroll(context.Background(), dir, url, s.pin(), "good-code", "test"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	reply(protocol.EnrollResponse{RunnerID: "r1", ControlKey: control, Owner: "a\x1b[2Jb" + strings.Repeat("x", 1000), Replaced: "\x1bmac"})
	got, err := Enroll(context.Background(), dir, url, s.pin(), "good-code", "test")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(got.Owner+got.Replaced, '\x1b') || len(got.Owner) > 200 {
		t.Errorf("owner %q, replaced %q", got.Owner, got.Replaced)
	}
}

// thisMac pretends to be the machine with the given hardware id.
func thisMac(t *testing.T, id string, err error) {
	t.Helper()
	old := hardwareID
	hardwareID = func() (string, error) { return id, err }
	t.Cleanup(func() { hardwareID = old })
}

func TestCopied(t *testing.T) {
	unreadable := errors.New("unreadable")
	for name, c := range map[string]struct {
		then    string
		thenErr error
		now     string
		nowErr  error
		copied  bool
	}{
		"same Mac":           {then: "A", now: "A"},
		"other Mac":          {then: "A", now: "B", copied: true},
		"unknown then":       {thenErr: unreadable, now: "B"},
		"nothing then":       {then: " ", now: "B"},
		"cannot be read now": {then: "A", nowErr: unreadable},
	} {
		t.Run(name, func(t *testing.T) {
			thisMac(t, c.then, c.thenErr)
			_, dir, _ := enrolled(t)
			id, err := Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if known := c.thenErr == nil && strings.TrimSpace(c.then) != ""; (id.Machine != "") != known || known && id.Machine == c.then {
				t.Errorf("saved %q", id.Machine)
			}
			thisMac(t, c.now, c.nowErr)
			if id.Copied() != c.copied {
				t.Errorf("copied = %v", id.Copied())
			}
			if got := Problem(dir, id); (got == CopiedProblem) != c.copied {
				t.Errorf("problem %q", got)
			}
		})
	}
}

// A key saved for a second try belongs to the Mac that made it.
func TestPendingKeyIsNotUsedOnACopy(t *testing.T) {
	thisMac(t, "A", nil)
	s, dir, url := unenrolled(t)
	s.answer(loseReplies)
	Enroll(context.Background(), dir, url, s.pin(), "good-code", "test")
	thisMac(t, "B", nil)
	Enroll(context.Background(), dir, url, s.pin(), "good-code", "test")
	if len(s.requests()) != 2 || bytes.Equal(s.requests()[0].PublicKey, s.requests()[1].PublicKey) {
		t.Error("a copied folder used the other Mac's key")
	}
	// Not being able to tell is not a reason to lose the enrollment.
	thisMac(t, "", errors.New("unreadable"))
	Enroll(context.Background(), dir, url, s.pin(), "good-code", "test")
	if len(s.requests()) != 3 || !bytes.Equal(s.requests()[1].PublicKey, s.requests()[2].PublicKey) {
		t.Error("the key was thrown away because the hardware id could not be read")
	}
}

func TestPlatformUUID(t *testing.T) {
	out := `+-o J314sAP  <class IOPlatformExpertDevice, id 0x100000227, registered, matched, active, busy 0>
    {
      "IOPlatformSerialNumber" = "C02XXXXXXX"
      "IOPlatformUUID" = "5F0E9A1C-0000-1111-2222-333344445555"
    }
`
	if got := platformUUID(out); got != "5F0E9A1C-0000-1111-2222-333344445555" {
		t.Errorf("%q", got)
	}
	if got := platformUUID("nothing"); got != "" {
		t.Errorf("%q", got)
	}
}

func TestUnenrollTellsTheServer(t *testing.T) {
	for name, c := range map[string]struct {
		hook func(http.ResponseWriter, string, []byte) bool
		ok   bool
	}{
		"revoked now": {func(w http.ResponseWriter, _ string, _ []byte) bool { w.Write([]byte("{}")); return true }, true},
		"already":     {func(w http.ResponseWriter, _ string, _ []byte) bool { refuse(w, protocol.CodeRevoked); return true }, true},
		"trouble":     {func(w http.ResponseWriter, _ string, _ []byte) bool { refuse(w, protocol.CodeInternal); return true }, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, dir, _ := enrolled(t)
			var path, body string
			s.hook = func(w http.ResponseWriter, p string, b []byte) bool {
				path, body = p, string(b)
				return c.hook(w, p, b)
			}
			id, _ := Load(dir)
			if err := Revoke(context.Background(), dir, id); (err == nil) != c.ok {
				t.Errorf("%v", err)
			}
			if path != protocol.PathUnenroll || body != "{}" {
				t.Errorf("sent %q to %q", body, path)
			}
		})
	}
}

func TestMayBeCopied(t *testing.T) {
	for _, c := range []struct {
		name, saved, now string
		want             bool
	}{
		{"the same", "a", "a", false}, {"another", "a", "b", false},
		{"unknown when it enrolled", "", "a", true}, {"unknown now", "a", "", true},
	} {
		id := &Identity{}
		if c.saved != "" {
			thisMac(t, c.saved, nil)
			id.Machine = machineHash()
		}
		thisMac(t, c.now, nil)
		if got := id.MayBeCopied(); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
