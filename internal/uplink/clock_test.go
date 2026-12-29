package uplink

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/protocol"
)

func TestClockAhead(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	date := func(d time.Duration) string { return now.Add(d).Format(http.TimeFormat) }
	for name, c := range map[string]struct {
		date        string
		wall, awake time.Duration
		want        time.Duration
		ok          bool
	}{
		"ahead":     {date: date(-4 * time.Minute), wall: time.Second, awake: time.Second, want: 4 * time.Minute, ok: true},
		"behind":    {date: date(time.Hour), wall: time.Second, awake: time.Second, want: -time.Hour, ok: true},
		"held call": {date: date(0), wall: 25 * time.Second, awake: 25 * time.Second, ok: true}, // the reply is dated when it is sent
		"slept":     {date: date(-time.Hour), wall: time.Hour, awake: time.Second},
		"clock set": {date: date(0), wall: -time.Hour, awake: time.Second},
		"no date":   {date: ""},
		"nonsense":  {date: "yesterday"},
	} {
		if got, ok := clockAhead(c.date, now, c.wall, c.awake); got != c.want || ok != c.ok {
			t.Errorf("%s: %v %v", name, got, ok)
		}
	}
}

// dated answers syncs as a control plane whose clock is off by the given time.
func dated(off *time.Duration, code protocol.ErrorCode) func(http.ResponseWriter, string, []byte) bool {
	return func(w http.ResponseWriter, _ string, _ []byte) bool {
		w.Header().Set("Date", time.Now().Add(*off).UTC().Format(http.TimeFormat))
		if code != "" {
			refuse(w, code)
		} else {
			json.NewEncoder(w).Encode(protocol.SyncResponse{})
		}
		return true
	}
}

func TestClockIsShownAndLoggedOnce(t *testing.T) {
	s, dir, _ := enrolled(t)
	off := -4*time.Minute - 10*time.Second
	calls := 0
	reply := dated(&off, "")
	s.hook = func(w http.ResponseWriter, p string, b []byte) bool { calls++; return reply(w, p, b) }
	more := func() {
		s.mu.Lock()
		n := calls
		s.mu.Unlock()
		eventually(t, "more calls", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return calls > n+5 })
	}
	set := func(d time.Duration) { s.mu.Lock(); off = d; s.mu.Unlock() }
	out := &logs{}
	linked(t, quick(dir, &tasks{}, out))
	shows := func(want string) func() bool {
		return func() bool { return strings.Contains(described(t, dir, true, time.Now()), want) }
	}
	eventually(t, "it is shown", shows("this Mac's clock is 4 minutes ahead of the control plane; new work has stopped because of the clock, and all work stops at 5 minutes; "+
		"set the clock automatically in System Settings > General > Date & Time"))
	if !shows("connected (")() {
		t.Error("not shown as connected")
	}
	more()
	if n := strings.Count(out.String(), "clock is"); n != 1 {
		t.Errorf("logged %d times: %s", n, out)
	}
	set(3*time.Minute + 10*time.Second)
	eventually(t, "it is behind", shows("this Mac's clock is 3 minutes behind the control plane"))
	set(0)
	eventually(t, "it is right again", func() bool { return !shows("clock")() })
	more()
	if n := strings.Count(out.String(), "Mac's clock"); n != 3 {
		t.Errorf("logged %d times: %s", n, out)
	}
}

func TestSmallClockDifferenceIsNotShown(t *testing.T) {
	_, dir, _ := enrolled(t)
	now := time.Now()
	line := func(ahead int, at time.Time, running bool) string {
		writeStatus(t, dir, Status{RunnerID: "r1", Connected: true, LastContact: now, Clock: &Clock{Ahead: ahead, At: at}})
		return described(t, dir, running, now)
	}
	if got := line(29, now, true); strings.Contains(got, "clock") {
		t.Error(got)
	}
	if got := line(30, now, true); !strings.Contains(got, "clock is 30 seconds ahead") {
		t.Error(got)
	}
	const early = "new work stops at about 3 minutes, and all work at 5 minutes"
	const late = "new work has stopped because of the clock"
	for ahead, want := range map[int]string{60: early, 169: early, -169: early, 170: late, -170: late, 180: late, 290: late} {
		if got := line(ahead, now, true); !strings.Contains(got, want) {
			t.Errorf("%d: no %q in %q", ahead, want, got)
		}
	}
	if got := line(-45, now, true); !strings.Contains(got, "clock is 45 seconds behind") {
		t.Error(got)
	}
	for _, got := range []string{line(600, now.Add(-time.Hour), true), line(600, now, false)} {
		if strings.Contains(got, "clock") {
			t.Errorf("an old reading is shown: %s", got)
		}
	}
}

func TestClockRefusalSaysHowFar(t *testing.T) {
	s, dir, url := enrolled(t)
	off := -7*time.Minute - 5*time.Second
	s.hook = dated(&off, protocol.CodeClockSkew)
	linked(t, quick(dir, &tasks{}, &logs{}))
	eventually(t, "the refusal is shown", func() bool { return strings.Contains(described(t, dir, true, time.Now()), "refused") })
	got := described(t, dir, true, time.Now())
	for _, want := range []string{"this Mac's clock is 7 minutes ahead of the control plane", "5 minutes", "System Settings > General > Date & Time"} {
		if strings.Count(got, want) != 1 {
			t.Errorf("not once: %q in %q", want, got)
		}
	}
	other := t.TempDir()
	t.Setenv("FACTORY_HOME", other)
	s.answer(func(w http.ResponseWriter, p string, b []byte) bool {
		return dated(&off, protocol.CodeClockSkew)(w, p, b)
	})
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Enroll(context.Background(), dir, url, s.pin(), "good-code", "test"); err == nil || !strings.Contains(err.Error(), "clock is 7 minutes ahead") {
		t.Errorf("enroll: %v", err)
	}
}

// A command that looks expired is not taken, long before requests are refused.
func TestCommandsThatLookExpiredBlameTheClock(t *testing.T) {
	s, dir, _ := enrolled(t)
	e, err := protocol.Sign(&protocol.Command{ID: "c1", RunnerID: "r1", Seq: 1, Expires: time.Now().Add(-time.Second),
		Type: protocol.Stop, TaskID: "t1"}, s.key)
	if err != nil {
		t.Fatal(err)
	}
	s.hook = func(w http.ResponseWriter, _ string, _ []byte) bool {
		w.Header().Set("Date", time.Now().Add(-3*time.Minute-10*time.Second).UTC().Format(http.TimeFormat))
		json.NewEncoder(w).Encode(protocol.SyncResponse{Commands: []protocol.Envelope{*e}})
		return true
	}
	linked(t, quick(dir, &tasks{}, &logs{}))
	eventually(t, "it is explained", func() bool {
		got := described(t, dir, true, time.Now())
		return strings.Contains(got, "look out of date") && strings.Contains(got, "clock is 3 minutes ahead") &&
			strings.Contains(got, "new work has stopped because of the clock") && !strings.Contains(got, "5 minutes")
	})
}

// No number may contradict the limit named beside it.
func TestClockDifferenceInWords(t *testing.T) {
	for seconds, want := range map[int]string{
		45: "45 seconds", 119: "119 seconds", 120: "2 minutes", 149: "2 minutes",
		150: "almost 3 minutes", 169: "almost 3 minutes", 170: "3 minutes", 180: "3 minutes", 200: "3 minutes", 215: "4 minutes", 269: "4 minutes",
		270: "almost 5 minutes", 299: "almost 5 minutes", 300: "5 minutes", 301: "more than 5 minutes", 329: "more than 5 minutes",
		331: "6 minutes", 359: "6 minutes", 3 * 3600: "3 hours", 3*3600 - 60: "3 hours", 3 * 86400: "3 days",
	} {
		for ahead, side := range map[int]string{seconds: "ahead of", -seconds: "behind"} {
			if got := (&Clock{Ahead: ahead}).problem(); got != "this Mac's clock is "+want+" "+side+" the control plane" {
				t.Errorf("%d: %q", ahead, got)
			}
		}
	}
	for ahead, want := range map[int]string{
		-359: "clock is 6 minutes behind the control plane, and at most 5 minutes are allowed",
		-300: "clock is wrong by more than 5 minutes; ", // measured in whole seconds
		-310: "clock is more than 5 minutes behind the control plane, and at most 5 minutes are allowed",
		40:   "clock is wrong by more than 5 minutes; ", // measured before the clock was changed
	} {
		if got := clockRefusal(&Clock{Ahead: ahead}); !strings.Contains(got, want) {
			t.Errorf("refused at %d: %q", ahead, got)
		}
	}
	if got := clockWarning(&Clock{Ahead: 301}); strings.Contains(got, "stops at 5 minutes") || !strings.Contains(got, "about to stop") {
		t.Errorf("accepted at the limit: %q", got)
	}
}
