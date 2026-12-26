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
	return strings.Join(Describe(dir, id, running, now), "\n")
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
	trouble := func(code, text string) *Trouble { return &Trouble{Code: code, Text: text, Since: since} }
	for name, c := range map[string]struct {
		status  Status
		stopped bool
		want    []string
		not     string
	}{
		"connected": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(12 * time.Second)},
			want: []string{"connected (last contact 12 seconds ago)"}},
		"stale": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(5 * time.Minute)},
			want: []string{"no contact", "5 minutes", "90 seconds"}, not: "connected ("},
		"from the future": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(-time.Hour)}, not: "connected ("},
		"not running": {status: Status{RunnerID: "r1", Connected: true, LastContact: ago(3 * time.Second)}, stopped: true,
			want: []string{"not checked", "runner is not running", "last contact 3 seconds ago", "factory runner start"}, not: "connected ("},
		"not running, had trouble": {status: Status{RunnerID: "r1", LastContact: ago(3 * time.Hour), Trouble: trouble("", "no network")}, stopped: true,
			want: []string{"not checked", "last contact 3 hours ago"}, not: "cannot"},
		"unreachable": {status: Status{RunnerID: "r1", LastContact: ago(11 * time.Minute), Trouble: trouble("", "connection refused")},
			want: []string{"cannot reach it since " + clockTime(since, now), "connection refused", "pause after 90 seconds", "go on"}, not: "connected"},
		"unknown runner": {status: Status{RunnerID: "r1", Trouble: trouble("unknown_runner", "x")},
			want: []string{"refused", "does not know this Mac", "factory runner unenroll", "enroll"}, not: "cannot reach"},
		"bad signature": {status: Status{RunnerID: "r1", Trouble: trouble("bad_signature", "x")}, want: []string{"refused", "factory runner unenroll"}},
		"internal":      {status: Status{RunnerID: "r1", Trouble: trouble("internal", "x")}, want: []string{"refused", "operator"}},
		"later code": {status: Status{RunnerID: "r1", Trouble: trouble("new_code", "because\x1b[2J\nrunner: fine")},
			want: []string{"refused", "because [2J runner: fine", "new_code"}},
		"on this Mac":     {status: Status{RunnerID: "r1", Trouble: trouble(codeLocal, "disk full")}, want: []string{"disk full"}, not: "cannot reach"},
		"nothing yet":     {status: Status{RunnerID: "r1"}, want: []string{"no contact yet"}, not: "connected ("},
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
