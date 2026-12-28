package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// fakeControlPlane answers enroll and unenroll and counts what it was asked.
type fakeControlPlane struct {
	url     string
	key     *ecdsa.PrivateKey
	control []byte

	mu     sync.Mutex
	calls  []string
	broken bool
	waits  bool // enrolling needs approval
}

func (c *fakeControlPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.URL.Path == protocol.PathHello { // it gives nothing away, so it does not count
		var in protocol.HelloRequest
		json.NewDecoder(r.Body).Decode(&in)
		signature, _ := ecdsa.SignASN1(rand.Reader, c.key, protocol.HelloDigest(c.url, in.Nonce))
		json.NewEncoder(w).Encode(protocol.HelloResponse{ControlKey: c.control, Address: c.url, Signature: signature})
		return
	}
	c.calls = append(c.calls, r.URL.Path)
	if c.broken {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	if r.URL.Path == protocol.PathEnroll {
		json.NewEncoder(w).Encode(protocol.EnrollResponse{RunnerID: "r1", Owner: "Dana", ControlKey: c.control, Replaced: "old-mac", AwaitingApproval: c.waits})
		return
	}
	w.Write([]byte("{}"))
}

func (c *fakeControlPlane) pin() string { return protocol.KeyPin(c.control) }

func (c *fakeControlPlane) called() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.calls, " ")
}

func freshMac(t *testing.T) (config.Dir, *fakeControlPlane) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	control, err := protocol.MarshalPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	cp := &fakeControlPlane{key: key, control: control}
	web := httptest.NewServer(cp)
	t.Cleanup(web.Close)
	cp.url = web.URL
	t.Setenv("FACTORY_HOME", t.TempDir())
	dir, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Save(config.Config{Repos: []string{"o/one", "o/two"}}); err != nil {
		t.Fatal(err)
	}
	return dir, cp
}

// typing is a terminal at which the given text is typed.
func typing(text string) (console, *bytes.Buffer) {
	var out bytes.Buffer
	return console{in: strings.NewReader(text), out: &out, terminal: true}, &out
}

func isEnrolled(t *testing.T, dir config.Dir) bool {
	t.Helper()
	id, err := uplink.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return id != nil
}

func has(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%q is not in:\n%s", w, text)
		}
	}
}

func TestEnrollConfirmsFirst(t *testing.T) {
	for _, typed := range []string{"n\n", "\n", "", "yep\n"} {
		dir, cp := freshMac(t)
		c, out := typing(typed)
		if err := run(context.Background(), []string{"enroll", "-url", cp.url, "-key", cp.pin(), "CODE"}, c); err == nil {
			t.Errorf("%q: no error", typed)
		}
		if cp.called() != "" || isEnrolled(t, dir) {
			t.Errorf("%q: enrolled anyway", typed)
		}
		has(t, out.String(), cp.url, "o/one", "o/two", "Claude sign-in", "GitHub token", "progress, questions and results",
			"The control plane can also approve more repositories", "factory runner repo list", "factory runner repo remove", trustTheMessage, "Connect? [y/N]")
	}
	for _, typed := range []string{"y\n", "Yes\n"} {
		dir, cp := freshMac(t)
		c, out := typing(typed)
		if err := run(context.Background(), []string{"enroll", "-url", cp.url, "-key", cp.pin(), "CODE"}, c); err != nil || !isEnrolled(t, dir) {
			t.Fatalf("%q: %v", typed, err)
		}
		after := out.String()[strings.Index(out.String(), "[y/N]"):]
		has(t, after, cp.url, "Dana", "old-mac")
		if strings.Contains(after, protocol.Fingerprint(cp.control)) { // people would read out the wrong one
			t.Errorf("a second fingerprint: %s", after)
		}
	}
}

func TestEnrollSaysThatApprovalIsNeeded(t *testing.T) {
	dir, cp := freshMac(t)
	cp.waits = true
	c, out := typing("y\n")
	if err := run(context.Background(), []string{"enroll", "-url", cp.url, "-key", cp.pin(), "CODE"}, c); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := uplink.Fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	has(t, out.String(), "waits for approval", "factory control-plane runner approve "+fingerprint, "in person or on a call", "will replace old-mac")
	if strings.Contains(out.String(), "is disconnected.") {
		t.Errorf("the old Mac is still connected:\n%s", out)
	}
	s, err := connection(dir, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	has(t, s, "waiting for approval", fingerprint)
}

func TestEnrollFlags(t *testing.T) {
	for name, args := range map[string]func(url, key string) []string{
		"flags first": func(u, k string) []string { return []string{"-yes", "-url", u, "-key", k, "CODE"} },
		"code first":  func(u, k string) []string { return []string{"CODE", "-url", u, "-key", k, "-yes"} },
		"in between":  func(u, k string) []string { return []string{"-url=" + u, "CODE", "-key=" + k, "--yes"} },
	} {
		dir, cp := freshMac(t)
		var out bytes.Buffer
		if err := run(context.Background(), append([]string{"enroll"}, args(cp.url, cp.pin())...), console{in: strings.NewReader(""), out: &out}); err != nil || !isEnrolled(t, dir) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWithoutATerminalNothingIsSent(t *testing.T) {
	dir, cp := freshMac(t)
	nobody := console{in: strings.NewReader("y\n"), out: &bytes.Buffer{}}
	if err := run(context.Background(), []string{"enroll", "-url", cp.url, "-key", cp.pin(), "CODE"}, nobody); err == nil || !strings.Contains(err.Error(), "-yes") {
		t.Errorf("enroll: %v", err)
	}
	if cp.called() != "" {
		t.Errorf("sent %s", cp.called())
	}
	connect(t, dir, cp)
	if err := run(context.Background(), []string{"unenroll"}, nobody); err == nil || !strings.Contains(err.Error(), "-yes") {
		t.Errorf("unenroll: %v", err)
	}
	if cp.called() != protocol.PathEnroll || !isEnrolled(t, dir) {
		t.Errorf("sent %s", cp.called())
	}
}

func connect(t *testing.T, dir config.Dir, cp *fakeControlPlane) {
	t.Helper()
	if _, err := uplink.Enroll(context.Background(), dir, cp.url, cp.pin(), "CODE", "test"); err != nil {
		t.Fatal(err)
	}
}

func TestHelpDoesNothingElse(t *testing.T) {
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	for _, name := range []string{"enroll", "unenroll"} {
		for _, args := range [][]string{{"-h"}, {"--help"}, {"-yes", "-h"}} {
			c, out := typing("y\n")
			if err := run(context.Background(), append([]string{name}, args...), c); err != nil {
				t.Errorf("%s %v: %v", name, args, err)
			}
			has(t, out.String(), "usage: factory runner "+name, "-yes")
		}
	}
	if cp.called() != protocol.PathEnroll || !isEnrolled(t, dir) {
		t.Errorf("help did something: %s", cp.called())
	}
}

func saveTask(t *testing.T, dir config.Dir, task runner.Task) {
	t.Helper()
	if err := config.WriteJSON(dir.Path("tasks", task.ID+".json"), task); err != nil {
		t.Fatal(err)
	}
}

func TestUnenroll(t *testing.T) {
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	for _, task := range []runner.Task{
		{ID: "is-running", State: runner.Running, Remote: true, RunnerID: "r1"},
		{ID: "is-queued", State: runner.Queued, Remote: true, RunnerID: "r1"},
		{ID: "is-waiting", State: runner.Waiting, Remote: true, RunnerID: "r1"},
		{ID: "is-done", State: runner.Idle, Remote: true, RunnerID: "r1"},
		{ID: "is-local", State: runner.Running},
	} {
		saveTask(t, dir, task)
	}
	c, out := typing("n\n")
	if err := run(context.Background(), []string{"unenroll"}, c); err == nil || !isEnrolled(t, dir) {
		t.Fatalf("said no: %v", err)
	}
	has(t, out.String(), cp.url, "is-running", "is-queued", "is-waiting", "[y/N]")
	if strings.Contains(out.String(), "is-done") || strings.Contains(out.String(), "is-local") {
		t.Errorf("names tasks it will not stop:\n%s", out)
	}
	c, _ = typing("y\n")
	if err := run(context.Background(), []string{"unenroll"}, c); err != nil || isEnrolled(t, dir) {
		t.Fatalf("said yes: %v", err)
	}
	if cp.called() != protocol.PathEnroll+" "+protocol.PathUnenroll {
		t.Errorf("calls: %s", cp.called())
	}
	c, out = typing("")
	if err := run(context.Background(), []string{"unenroll"}, c); err != nil {
		t.Error(err)
	}
	has(t, out.String(), "not enrolled")
}

func TestUnenrollWithoutTheServer(t *testing.T) {
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	cp.broken = true
	c, out := typing("")
	if err := run(context.Background(), []string{"unenroll", "-yes"}, c); err != nil || isEnrolled(t, dir) {
		t.Fatalf("still enrolled: %v", err)
	}
	has(t, out.String(), "revoke", "r1", "502")
}

func TestUnenrollOnACopiedMac(t *testing.T) {
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	copyFromAnotherMac(t, dir)
	c, out := typing("")
	if err := run(context.Background(), []string{"unenroll", "-yes"}, c); err != nil || isEnrolled(t, dir) {
		t.Fatalf("still enrolled: %v", err)
	}
	if cp.called() != protocol.PathEnroll {
		t.Errorf("the original Mac was cut off: %s", cp.called())
	}
	has(t, out.String(), "copied from another Mac")
}

// copyFromAnotherMac makes the folder look as if another Mac had enrolled.
func copyFromAnotherMac(t *testing.T, dir config.Dir) {
	t.Helper()
	path := dir.Path("config", "control-plane.json")
	id := map[string]any{}
	if err := config.ReadJSON(path, &id); err != nil {
		t.Fatal(err)
	}
	if id["machine"] == nil {
		t.Skip("this computer has no readable hardware id")
	}
	id["machine"] = strings.Repeat("0", 64)
	if err := config.WriteJSON(path, id); err != nil {
		t.Fatal(err)
	}
}

func TestStatusShowsWhyItDoesNotConnect(t *testing.T) {
	dir, cp := freshMac(t)
	line := func() string {
		s, err := connection(dir, false, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := line(); got != "" {
		t.Errorf("not enrolled: %q", got)
	}
	connect(t, dir, cp)
	has(t, line(), cp.url, "Dana", "r1")
	copyFromAnotherMac(t, dir)
	has(t, line(), "this folder was copied from another Mac: run factory runner unenroll, then enroll")
}

func TestUnenrollWhenACopyCannotBeRuledOut(t *testing.T) {
	const warning = "the other Mac is disconnected too"
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	path := dir.Path("config", "control-plane.json")
	id := map[string]any{}
	if err := config.ReadJSON(path, &id); err != nil {
		t.Fatal(err)
	}
	if id["machine"] != nil {
		c, out := typing("n\n")
		run(context.Background(), []string{"unenroll"}, c)
		if strings.Contains(out.String(), warning) {
			t.Errorf("warned on a Mac that is known:\n%s", out)
		}
	}
	delete(id, "machine") // its hardware id could not be read when it enrolled
	if err := config.WriteJSON(path, id); err != nil {
		t.Fatal(err)
	}
	c, out := typing("n\n")
	run(context.Background(), []string{"unenroll"}, c)
	before, _, asked := strings.Cut(out.String(), "Disconnect?")
	if !asked {
		t.Fatalf("did not ask:\n%s", out)
	}
	has(t, before, warning)
}

// /dev/null looks like a terminal, but nobody answers there.
func TestEndOfInputSuggestsYes(t *testing.T) {
	_, cp := freshMac(t)
	c, _ := typing("")
	if err := run(context.Background(), []string{"enroll", "-url", cp.url, "-key", cp.pin(), "CODE"}, c); err == nil || !strings.Contains(err.Error(), "-yes") {
		t.Errorf("%v", err)
	}
	c, _ = typing("n\n")
	if err := run(context.Background(), []string{"enroll", "-url", cp.url, "-key", cp.pin(), "CODE"}, c); err == nil || strings.Contains(err.Error(), "-yes") {
		t.Errorf("after a no: %v", err)
	}
}

func TestStatusAfterTheControlPlaneDisconnects(t *testing.T) {
	dir, cp := freshMac(t)
	record := map[string]any{"runner_id": "r1", "disconnected": map[string]any{"url": cp.url, "at": time.Now()}}
	if err := config.WriteJSON(dir.Path("logs", "control-plane-status.json"), record); err != nil {
		t.Fatal(err)
	}
	line := func() string {
		s, err := connection(dir, true, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	got := line()
	has(t, got, "control plane: ", cp.url, "disconnected this Mac", "factory runner enroll")
	if !strings.HasSuffix(got, "\n") || strings.Count(got, "\n") != 1 {
		t.Errorf("%q", got)
	}
	c, out := typing("")
	if err := run(context.Background(), []string{"unenroll"}, c); err != nil {
		t.Fatal(err)
	}
	has(t, out.String(), "already disconnected")
	if got := line(); got != "" {
		t.Errorf("still says %q", got)
	}
}

func TestAlertsHaveFixedText(t *testing.T) {
	for _, a := range []uplink.Alert{uplink.AlertRevoked, uplink.AlertDuplicate, uplink.AlertApproved} {
		text := alertText(a)
		has(t, text, "factory runner status")
		if strings.ContainsAny(text, "\"\\\n") {
			t.Errorf("not safe in a script: %q", text)
		}
	}
	if alertText(uplink.AlertRevoked) == alertText(uplink.AlertDuplicate) || alertText("other") != "" {
		t.Error("alerts are not told apart")
	}
}

func TestTheNoticeOfAnApprovalHasFixedText(t *testing.T) {
	has(t, approvedText, "The control plane approved a repository", "factory runner repo list")
	if strings.ContainsAny(approvedText, "\"\\\n") {
		t.Errorf("not safe in a script: %q", approvedText)
	}
}

func TestStatusOfAnOutdatedRunner(t *testing.T) {
	dir, cp := freshMac(t)
	connect(t, dir, cp)
	path := dir.Path("logs", "runner.version")
	for running, want := range map[string]string{"": "not known: restart the runner", "0.0.1\n": "not known: restart the runner", version + "\n": "no contact yet"} {
		if err := os.WriteFile(path, []byte(running), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := connection(dir, true, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		has(t, got, want)
	}
}

func TestEnrollSaysWhatHappensNext(t *testing.T) {
	for name, running := range map[string]bool{"stopped": false, "running": true} {
		dir, cp := freshMac(t)
		want, not := "Start the runner with: factory runner start", "within a few seconds"
		if running {
			l, err := lockRunner(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			want, not = "The runner is running and connects by itself within a few seconds. Check with: factory runner status", want
		}
		c, out := typing("")
		if err := run(context.Background(), []string{"enroll", "-yes", "-url", cp.url, "-key", cp.pin(), "CODE"}, c); err != nil {
			t.Fatal(err)
		}
		if has(t, out.String(), want); strings.Contains(out.String(), not) {
			t.Errorf("%s: %s", name, out)
		}
	}
}

func TestWaitingTaskSaysHowToAnswer(t *testing.T) {
	dir, _ := freshMac(t)
	saveTask(t, dir, runner.Task{ID: "t-asks", State: runner.Waiting, Repo: "o/r", Note: "an earlier failure"})
	saveTask(t, dir, runner.Task{ID: "t-runs", State: runner.Running, Repo: "o/r"})
	var out bytes.Buffer
	if err := listTasks(dir, &out); err != nil {
		t.Fatal(err)
	}
	has(t, out.String(), "t-asks  waiting  o/r  Claude needs an answer: run factory runner task answer t-asks\n")
	if strings.Contains(out.String(), "answer t-runs") || strings.Count(out.String(), "\n") != 2 {
		t.Errorf("%s", &out)
	}
}

// The reason is also read at the control plane, by someone else.
func TestStopReasonIsRightElsewhere(t *testing.T) {
	dir, _ := freshMac(t)
	done := make(chan error, 1)
	c, _ := typing("")
	go func() { done <- run(context.Background(), []string{"task", "stop", "t1"}, c) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		files, _ := filepath.Glob(dir.Path("spool", "*.cmd"))
		if len(files) == 0 {
			continue
		}
		var got protocol.Command
		if err := config.ReadJSON(files[0], &got); err != nil {
			t.Fatal(err)
		}
		if got.Reason != "stopped on the Mac" {
			t.Errorf("%q", got.Reason)
		}
		config.WriteJSON(strings.TrimSuffix(files[0], ".cmd")+".reply", reply{})
		if err := <-done; err != nil {
			t.Error(err)
		}
		return
	}
	t.Fatal("no command")
}

func TestPausedTaskSaysWhy(t *testing.T) {
	dir, _ := freshMac(t)
	saveTask(t, dir, runner.Task{ID: "t-1", State: runner.Queued, Paused: true, Remote: true, Repo: "o/r"})
	saveTask(t, dir, runner.Task{ID: "t-2", State: runner.Queued, Repo: "o/r"})
	saveTask(t, dir, runner.Task{ID: "t-3", State: runner.Stopped, Paused: true, Remote: true, Repo: "o/r"})
	list := func() string {
		var out bytes.Buffer
		if err := listTasks(dir, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	// What a stopped runner left behind says nothing about now.
	if got := list(); strings.Contains(got, "paused") {
		t.Errorf("without a runner: %s", got)
	}
	l, err := lockRunner(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := list()
	has(t, got, "t-1  paused   o/r  no contact with the control plane; it goes on by itself once they are connected again\n")
	has(t, got, "t-2  queued   o/r  \n")
	has(t, got, "t-3  stopped  o/r  \n")
}

// The status line speaks of the pause as something to come only until it is here.
func TestStatusSaysTasksArePaused(t *testing.T) {
	dir, cp := freshMac(t)
	c, _ := typing("")
	if err := run(context.Background(), []string{"enroll", "-yes", "-url", cp.url, "-key", cp.pin(), "CODE"}, c); err != nil {
		t.Fatal(err)
	}
	id, err := uplink.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteJSON(dir.Path("logs", "control-plane-status.json"), map[string]any{"runner_id": id.RunnerID,
		"last_contact": time.Now().Add(-2 * time.Minute),
		"trouble":      map[string]any{"text": "connection refused", "since": time.Now().Add(-2 * time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	says := func() string {
		s, err := connection(dir, true, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	saveTask(t, dir, runner.Task{ID: "t-1", State: runner.Queued, Paused: true, Remote: true, RunnerID: "r-older", Repo: "o/r"})
	has(t, says(), "Its tasks pause after 90 seconds without contact")
	saveTask(t, dir, runner.Task{ID: "t-2", State: runner.Queued, Paused: true, Remote: true, RunnerID: id.RunnerID, Repo: "o/r"})
	has(t, says(), "Its tasks are paused now and go on by themselves when it is back")
	if strings.Contains(says(), "90 seconds") {
		t.Error(says())
	}
}

func TestWatchDoesNotRepeatItself(t *testing.T) {
	var out bytes.Buffer
	w := watcher{id: "t-1", out: &out}
	for i, e := range []protocol.Event{
		{Type: protocol.EventQueued},
		{Type: protocol.EventStarted},
		{Type: protocol.EventProgress, Text: "working"},
		{Type: protocol.EventWarning, Text: "paused"},
		{Type: protocol.EventStarted},
		{Type: protocol.EventProgress, Text: "It is\ndone."},
		{Type: protocol.EventWarning, Text: "2 actions were refused"},
		{Type: protocol.EventResult, Text: "It is\ndone."},
		{Type: protocol.EventStarted},
		{Type: protocol.EventResult, Text: "It is\ndone."}, // nothing just above it
		{Type: protocol.EventStarted},
		{Type: protocol.EventProgress, Text: "nearly"},
		{Type: protocol.EventResult, Text: "other"},
		{Type: protocol.EventStarted},
		{Type: protocol.EventResult},
	} {
		e.N = i + 1
		w.show(e)
		w.show(e) // the log is read from its start each time
	}
	var got []string
	stamp := len(time.TimeOnly) + 1
	for _, l := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if len(l) > stamp && l[2] == ':' {
			l = l[stamp:]
		}
		got = append(got, strings.TrimRight(l, " "))
	}
	want := []string{"queued", "started", "progress  working", "warning   paused", "continued", "progress  It is", "done.",
		"warning   2 actions were refused", "result    (the text above)", "continued", "result    It is", "done.",
		"continued", "progress  nearly", "result    other", "continued", "result"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
