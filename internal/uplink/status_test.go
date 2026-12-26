package uplink

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

func described(t *testing.T, dir config.Dir, running bool, now time.Time) string {
	t.Helper()
	id, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(Describe(dir, id, Runner{Running: running}, now), "\n")
}

func writeStatus(t *testing.T, dir config.Dir, s Status) {
	t.Helper()
	if err := config.WriteJSON(statusPath(dir), s); err != nil {
		t.Fatal(err)
	}
}

func TestDescribe(t *testing.T) {
	_, dir, _ := enrolled(t)
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	since := ago(10 * time.Minute)
	trouble := func(kind troubleKind, text string) *Trouble { return &Trouble{Kind: kind, Text: text, Since: since} }
	refused := func(code, text string) *Trouble {
		return &Trouble{Kind: troubleRefused, Code: code, Text: text, Since: since}
	}
	for name, c := range map[string]struct {
		status  Status
		stopped bool
		want    []string
		not     string
	}{
		"connected": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(12 * time.Second)},
			want: []string{"connected (last contact 12 seconds ago)"}},
		"stale": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(5 * time.Minute)},
			want: []string{"no contact is recorded for 5 minutes by this Mac's clock", "clock was just changed", "slept", "again in 30 seconds", "factory runner logs"}, not: "connected ("},
		"commands refused": {status: Status{RunnerID: "r1", LastContact: ago(20 * time.Second), Trouble: trouble(troubleNotCurrent, "x")},
			want: []string{"connected, but its commands look out of date"}, not: "since"},
		"commands refused, 3 minutes off": {status: Status{RunnerID: "r1", LastContact: ago(20 * time.Second), Trouble: trouble(troubleNotCurrent, "x"),
			Clock: &Clock{Ahead: -200, At: now}},
			want: []string{"clock is 3 minutes behind", "new work has stopped because of the clock"}, not: "5 minutes"},
		// The clock that would date these is the one that is wrong.
		"refused for the clock": {status: Status{RunnerID: "r1", LastContact: ago(7 * time.Minute), Trouble: refused("clock_skew", "x"),
			Clock: &Clock{Ahead: 420, At: now}},
			want: []string{"refused: this Mac's clock is 7 minutes ahead of the control plane", "allowed; " + setClock + ". Its tasks pause"}, not: "since"},
		"refused for the clock, no last contact": {status: Status{RunnerID: "r1", LastContact: ago(7 * time.Minute), Trouble: refused("clock_skew", "x")},
			want: []string{"refused: this Mac's clock is wrong"}, not: "last contact"},
		"not running, clock was refused": {status: Status{RunnerID: "r1", LastContact: ago(7 * time.Minute), Trouble: refused("clock_skew", "x")}, stopped: true,
			want: []string{"not checked, because the runner is not running: run factory runner start"}, not: "last contact"},
		"commands refused, stale": {status: Status{RunnerID: "r1", LastContact: ago(6 * time.Minute), Trouble: trouble(troubleNotCurrent, "x")},
			want: []string{"no contact is recorded for 6 minutes", "again in 30 seconds"}, not: "connected"},
		"commands refused, no contact": {status: Status{RunnerID: "r1", Trouble: trouble(troubleNotCurrent, "x")},
			want: []string{"no contact yet"}, not: "connected"},
		"commands refused, clock set back": {status: Status{RunnerID: "r1", LastContact: ago(-time.Hour), Trouble: trouble(troubleNotCurrent, "x")},
			want: []string{"last contact unknown, because this Mac's clock was changed"}, not: "connected"},
		"not running, clock set back": {status: Status{RunnerID: "r1", LastContact: ago(-time.Hour)}, stopped: true,
			want: []string{"not checked", "last contact unknown, because this Mac's clock was changed"}, not: "ago"},
		"unreachable, clock set back": {status: Status{RunnerID: "r1", LastContact: ago(-time.Hour), Trouble: trouble("", "no network")},
			want: []string{"cannot reach it", "last contact unknown, because this Mac's clock was changed"}, not: "ago"},
		"disconnected, settings not removed": {status: Status{RunnerID: "r1", LastContact: ago(time.Second), Disconnected: &Disconnected{URL: "https://x.example", At: now}},
			want: []string{"https://x.example disconnected this Mac", "can write to " + dir.Path("config"), "factory runner unenroll"}, not: "connecting"},
		"from the future": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(-time.Hour)}, not: "connected ("},
		"not running": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(3 * time.Second)}, stopped: true,
			want: []string{"not checked", "runner is not running", "last contact 3 seconds ago", "factory runner start"}, not: "connected ("},
		"not running, had trouble": {status: Status{RunnerID: "r1", LastContact: ago(3 * time.Hour), Trouble: trouble("", "no network")}, stopped: true,
			want: []string{"not checked", "last contact 3 hours ago"}, not: "cannot"},
		"unreachable": {status: Status{RunnerID: "r1", LastContact: ago(11 * time.Minute), Trouble: trouble("", "connection refused")},
			want: []string{"cannot reach it since " + clockTime(since, now), "connection refused", "pause after 90 seconds", "go on", "this Mac's network", "its operator"}, not: "connected"},
		"unknown runner": {status: Status{RunnerID: "r1", Trouble: refused("unknown_runner", "x")},
			want: []string{"refused", "does not know this Mac", "factory runner unenroll", "enroll", "unenrolling stops them"}, not: "go on"},
		"bad signature": {status: Status{RunnerID: "r1", Trouble: refused("bad_signature", "x")}, want: []string{"refused", "factory runner unenroll", "unenrolling stops them"}, not: "go on"},
		"internal":      {status: Status{RunnerID: "r1", Trouble: refused("internal", "x")}, want: []string{"refused", "operator"}},
		"later code": {status: Status{RunnerID: "r1", Trouble: refused("new_code", "because\x1b[2J\nrunner: fine")},
			want: []string{"refused", "because [2J runner: fine", "new_code"}},
		"on this Mac":     {status: Status{RunnerID: "r1", Trouble: trouble(troubleLocal, "disk full")}, want: []string{"disk full", "factory runner logs"}, not: "cannot reach"},
		"nothing yet":     {status: Status{RunnerID: "r1"}, want: []string{"no contact yet", "up to 30 seconds"}, not: "connected ("},
		"another runner":  {status: Status{RunnerID: "r0", Connected: true, LastContact: now}, want: []string{"no contact yet"}, not: "connected ("},
		"not up any more": {status: Status{RunnerID: "r1", LastContact: ago(time.Second)}, want: []string{"last contact 1 second ago"}, not: "connected ("},
	} {
		t.Run(name, func(t *testing.T) {
			writeStatus(t, dir, c.status)
			got := described(t, dir, !c.stopped, now)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("no %q in %q", w, got)
				}
			}
			if c.not != "" && strings.Contains(got, c.not) || strings.Contains(got, "\x1b") {
				t.Errorf("wrong: %q", got)
			}
		})
	}
	for name, damage := range map[string]func() error{
		"damaged": func() error { return os.WriteFile(statusPath(dir), []byte(`{"connected":tr`), 0o600) },
		"missing": func() error { return os.Remove(statusPath(dir)) },
	} {
		if err := damage(); err != nil {
			t.Fatal(err)
		}
		if got := described(t, dir, true, now); !strings.Contains(got, "no contact yet") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestLinkRecordsItsState(t *testing.T) {
	s, dir, _ := enrolled(t)
	linked(t, quick(dir, &tasks{}, &logs{}))
	is := func(want string) func() bool {
		return func() bool { return strings.Contains(described(t, dir, true, time.Now()), want) }
	}
	eventually(t, "connected", is("connected (last contact"))

	s.answer(func(w http.ResponseWriter, _ string, _ []byte) bool { refuse(w, protocol.CodeInternal); return true })
	eventually(t, "refused", is("refused"))
	first := readStatus(dir)
	time.Sleep(50 * time.Millisecond) // more refusals
	if again := readStatus(dir); !again.Trouble.Since.Equal(first.Trouble.Since) || first.Connected {
		t.Errorf("%+v then %+v", first.Trouble, again.Trouble)
	}
	if first.LastContact.IsZero() {
		t.Error("the last contact is forgotten")
	}

	s.answer(func(w http.ResponseWriter, _ string, _ []byte) bool {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.Close()
		return true
	})
	eventually(t, "unreachable", is("cannot reach it"))
	if text := readStatus(dir).Trouble.Text; text == "" || strings.Contains(text, "http://") {
		t.Errorf("reason %q", text)
	}
	s.answer(func(w http.ResponseWriter, _ string, _ []byte) bool { http.Error(w, "hello", 502); return true })
	eventually(t, "a proxy's answer", is("502"))
	if !is("cannot reach it")() {
		t.Error(described(t, dir, true, time.Now()))
	}
	s.answer(nil)
	eventually(t, "connected again", is("connected (last contact"))
}

// A disk write for every call would be a waste.
func TestStatusIsWrittenSparingly(t *testing.T) {
	s, dir, _ := enrolled(t)
	linked(t, quick(dir, &tasks{}, &logs{}))
	eventually(t, "connected", func() bool { return readStatus(dir).Connected })
	first := readStatus(dir).LastContact
	n := len(s.synced())
	eventually(t, "many more calls", func() bool { return len(s.synced()) > n+20 })
	if got := readStatus(dir).LastContact; !got.Equal(first) {
		t.Error("written although nothing changed")
	}
}

func TestStatusIsRefreshed(t *testing.T) {
	_, dir, _ := enrolled(t)
	o := quick(dir, &tasks{}, &logs{})
	o.statusEvery = 20 * time.Millisecond
	linked(t, o)
	eventually(t, "connected", func() bool { return readStatus(dir).Connected })
	first := readStatus(dir).LastContact
	eventually(t, "a later contact is recorded", func() bool { return readStatus(dir).LastContact.After(first) })
}

// Syncs are held for 25 seconds, so each must count: what the file says would
// else be that much older than the truth.
func TestStatusIsWrittenAfterEverySync(t *testing.T) {
	_, dir, _ := enrolled(t)
	o := quick(dir, &tasks{}, &logs{})
	o.statusEvery = defaultStatusEvery
	r := newRecorder(o, "r1")
	for since, want := range map[time.Duration]bool{4 * time.Second: false, 6 * time.Second: true} {
		contact := time.Now().Add(-since)
		r.written = contact
		r.update(func(s *Status) { s.LastContact = contact })
		if got := readStatus(dir).LastContact.Equal(contact); got != want {
			t.Errorf("%s after the last write: written = %v", since, got)
		}
	}
}

// A changed clock is written at once, and the contact it came with must not wait
// for the write after that.
func TestClockIsWrittenWithItsContact(t *testing.T) {
	s, dir, _ := enrolled(t)
	off := -4 * time.Minute
	s.hook = dated(&off, "")
	o := quick(dir, &tasks{}, &logs{})
	o.statusEvery = time.Hour
	linked(t, o)
	eventually(t, "connected", func() bool { return readStatus(dir).Connected })
	s.mu.Lock()
	off = 4 * time.Minute
	s.mu.Unlock()
	eventually(t, "the change is written", func() bool { return readStatus(dir).Clock.Ahead < 0 })
	if got := readStatus(dir); got.LastContact.Before(got.Clock.At) {
		t.Errorf("last contact %s before the clock was measured", got.Clock.At.Sub(got.LastContact))
	}
}

func TestLinkWorksWithoutItsStatusFile(t *testing.T) {
	s, dir, _ := enrolled(t)
	if err := os.MkdirAll(statusPath(dir)+"/x", 0o700); err != nil { // cannot be read or replaced
		t.Fatal(err)
	}
	out := &logs{}
	o := quick(dir, &tasks{}, out)
	o.statusEvery = time.Nanosecond
	linked(t, o)
	eventually(t, "ten syncs", func() bool { return len(s.synced()) > 10 })
	if n := strings.Count(out.String(), "the status command"); n != 1 {
		t.Errorf("logged %d times: %s", n, out)
	}
}

// What an earlier process saw says nothing about this one.
func TestRestartedLinkIsNotConnectedYet(t *testing.T) {
	s, dir, _ := enrolled(t)
	last := time.Now().Add(-5 * time.Second)
	writeStatus(t, dir, Status{RunnerID: "r1", Connected: true, LastContact: last})
	asked, release := make(chan struct{}, 100), make(chan struct{})
	s.hook = func(w http.ResponseWriter, _ string, _ []byte) bool {
		select {
		case asked <- struct{}{}:
		default:
		}
		<-release
		json.NewEncoder(w).Encode(protocol.SyncResponse{})
		return true
	}
	linked(t, quick(dir, &tasks{}, &logs{}))
	defer close(release)
	<-asked
	got := readStatus(dir)
	if got.Connected || !got.LastContact.Equal(last) {
		t.Errorf("%+v", got)
	}
}

func TestReasonsAreShort(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // or the server does not notice that the caller left
		<-r.Context().Done()
	}))
	defer slow.Close()
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) }))
	defer html.Close()
	for url, want := range map[string]string{
		gone.URL:                 "connection refused",
		slow.URL:                 "no answer in time",
		html.URL:                 "something else answered",
		"http://nowhere.invalid": "address was not found",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		if strings.Contains(url, "nowhere") {
			ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader("{}"))
		var out struct{}
		_, err := do(&http.Client{Transport: &http.Transport{}}, req, &out)
		cancel()
		if err == nil {
			t.Fatal("no error")
		}
		if got := reason(err); !strings.Contains(got, want) || strings.Contains(got, "http:") {
			t.Errorf("%v: %q", err, got)
		}
	}
}

// The words this program uses for its own trouble mean nothing from a server.
func TestServerCannotPoseAsLocalTrouble(t *testing.T) {
	for _, code := range []protocol.ErrorCode{"not_current", "local", "unreachable", "refused"} {
		s, dir, _ := enrolled(t)
		s.hook = func(w http.ResponseWriter, _ string, _ []byte) bool { refuse(w, code); return true }
		linked(t, quick(dir, &tasks{}, &logs{}))
		eventually(t, "a refusal", func() bool { return readStatus(dir).Trouble != nil })
		if got := described(t, dir, true, time.Now()); !strings.HasPrefix(got, "refused since") || !strings.Contains(got, "("+string(code)+")") {
			t.Errorf("%s: %q", code, got)
		}
	}
}

// A runner from before the status file cannot say how it is doing.
func TestOutdatedRunnerWithoutAStatusFile(t *testing.T) {
	_, dir, _ := enrolled(t)
	id, _ := Load(dir)
	now := time.Now()
	line := func(running, outdated bool) string {
		return strings.Join(Describe(dir, id, Runner{Running: running, Outdated: outdated}, now), "\n")
	}
	if got := line(true, true); got != "not known: restart the runner" {
		t.Errorf("%q", got)
	}
	if got := line(true, false); !strings.Contains(got, "no contact yet") {
		t.Errorf("same version: %q", got)
	}
	writeStatus(t, dir, Status{RunnerID: "r1", Connected: true, LastContact: now})
	if got := line(true, true); !strings.HasPrefix(got, "connected (") {
		t.Errorf("with a file: %q", got)
	}
}

// A pause that has begun is not announced as something to come. A refusal that
// only a new enrollment ends does not promise that the tasks go on.
func TestDescribePausedTasks(t *testing.T) {
	_, dir, _ := enrolled(t)
	id, _ := Load(dir)
	now := time.Now()
	for code, want := range map[string]string{"internal": "Its tasks are paused now and go on by themselves", "clock_skew": "Its tasks are paused now and go on by themselves",
		"unknown_runner": "Its tasks are paused now, and unenrolling stops them"} {
		writeStatus(t, dir, Status{RunnerID: "r1", Trouble: &Trouble{Kind: troubleRefused, Code: code, Since: now}})
		got := strings.Join(Describe(dir, id, Runner{Running: true, Paused: true}, now), "\n")
		if !strings.Contains(got, want) || strings.Contains(got, "90 seconds") {
			t.Errorf("%s: %q", code, got)
		}
	}
}
