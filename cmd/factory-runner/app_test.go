package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
)

const (
	appToken = "sk-ant-oat01-made-up-token-0123456789"
	aPin     = "0123456789012345678901234567890123456789012"
)

func TestReadPasted(t *testing.T) {
	for text, want := range map[string][3]string{
		"curl -fsSL https://raw.githubusercontent.com/x/install.sh | sh -s -- -url https://f.example.com -key " + aPin + " AB12-CD34-EF56-GH78": {"https://f.example.com", aPin, "AB12-CD34-EF56-GH78"},
		"  factory runner enroll -url https://f.example.com -key " + aPin + "\n  AB12-CD34-EF56-GH78 ":                                          {"https://f.example.com", aPin, "AB12-CD34-EF56-GH78"},
		"factory runner setup --url='https://f.example.com' --key=\"" + aPin + "\" 'AB12-CD34-EF56-GH78'":                                       {"https://f.example.com", aPin, "AB12-CD34-EF56-GH78"},
		"-key -starts-with-a-dash -url https://f.example.com AB12-CD34-EF56-GH78":                                                               {"https://f.example.com", "-starts-with-a-dash", "AB12-CD34-EF56-GH78"},
		"Hi! -url https://f.example.com -key " + aPin + " AB12-CD34-EF56-GH78 Thanks\nIt works for 10 minutes":                                  {"https://f.example.com", aPin, "AB12-CD34-EF56-GH78"},
		"AB12-CD34-EF56-GH78": {"", "", "AB12-CD34-EF56-GH78"},
	} {
		url, key, code, err := readPasted(text)
		if got := [3]string{url, key, code}; err != nil || got != want {
			t.Errorf("%q: %q %v", text, got, err)
		}
	}
	for _, text := range []string{"", "   ", "hello there", "sh -s -- -url https://f.example.com -key " + aPin, "-url https://f.example.com -key", "-url a -key b $(rm x)", "-url https://f.example.com -key " + aPin + " AB12-CD34-E", "https://f.example.com"} {
		if url, key, code, err := readPasted(text); err == nil {
			t.Errorf("%q: %q %q %q", text, url, key, code)
		}
	}
}

// standIns are the parts of setup that need a Mac. They note what was done.
func standIns(done *[]string) appParts {
	note := func(s string) { *done = append(*done, s) }
	image := false
	return appParts{
		hasImage: func(context.Context) (bool, error) { return image, nil },
		buildImage: func(_ context.Context, out io.Writer) error {
			note("image")
			image = true
			return nil
		},
		signIn: func(ctx context.Context, open func(string), code func(context.Context) (string, error)) (string, error) {
			open("https://claude.ai/sign-in")
			c, err := code(ctx)
			note("signin " + c)
			return appToken, err
		},
		elsewhere:  func() (bool, error) { return false, nil },
		verify:     func(context.Context, io.Writer) error { note("checks"); return nil },
		background: func(context.Context, io.Writer) error { note("background"); return nil },
	}
}

func pasted(cp *fakeControlPlane) string {
	return "sh -s -- -url " + cp.url + " -key " + cp.pin() + " AB12-CD34-EF56-GH78\n"
}

func noRepos(t *testing.T, dir config.Dir) {
	t.Helper()
	if err := dir.Save(config.Config{}); err != nil {
		t.Fatal(err)
	}
}

func TestAppSetup(t *testing.T) {
	dir, cp := freshMac(t)
	noRepos(t, dir)
	var done []string
	var out bytes.Buffer
	if err := appSetup(context.Background(), dir, false, standIns(&done), typedAt(t, pasted(cp)+"yes\nthe-code\n"), &out); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got := strings.Join(done, ","); got != "image,signin the-code,checks,background" || !isEnrolled(t, dir) {
		t.Errorf("did %s", got)
	}
	if token, _ := dir.Secret(runner.ClaudeToken); token != appToken {
		t.Errorf("saved %q", token)
	}
	var shown []string
	for lines := bufio.NewScanner(&out); lines.Scan(); {
		var m appMessage
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			t.Fatalf("%s: %v", lines.Text(), err)
		}
		shown = append(shown, m.Step+m.Ask+m.Open+m.Problem+map[bool]string{true: "finished"}[m.Finished]+map[string]string{"": "", "running": "...", "done": "."}[m.State])
		if m.Ask == "confirm" {
			has(t, m.Text, cp.url, "Claude sign-in", trustTheMessage)
		}
	}
	want := "connect... command confirm connect. image... image. signin... https://claude.ai/sign-in code signin. checks... checks. background... background. finished"
	if got := strings.Join(shown, " "); got != want {
		t.Errorf("showed %s\nwant   %s", got, want)
	}

	// Again: only what is missing.
	done = nil
	parts := standIns(&done)
	parts.hasImage = func(context.Context) (bool, error) { return true, nil }
	if err := appSetup(context.Background(), dir, false, parts, blocked(t), io.Discard); err != nil || strings.Join(done, ",") != "checks,background" {
		t.Errorf("again: %v, did %q", err, done)
	}
}

// typedAt is input that stays open after the text.
func typedAt(t *testing.T, text string) io.Reader {
	return io.MultiReader(strings.NewReader(text), blocked(t))
}

// blocked is input that has not ended, and at which nothing is typed.
func blocked(t *testing.T) io.Reader {
	r, w := io.Pipe()
	t.Cleanup(func() { w.Close() })
	return r
}

func TestAppSetupKeepsTheTokenToItself(t *testing.T) {
	dir, _ := freshMac(t)
	var done []string
	var out bytes.Buffer
	if err := appSetup(context.Background(), dir, false, standIns(&done), typedAt(t, "the-code\n"), &out); err != nil {
		t.Fatal(err)
	}
	filepath.WalkDir(dir.Path("logs"), func(path string, e os.DirEntry, err error) error {
		if b, err := os.ReadFile(path); err == nil {
			out.Write(b)
		}
		return nil
	})
	if strings.Contains(out.String(), appToken) || strings.Contains(out.String(), "the-code") {
		t.Errorf("shown or logged: %s", &out)
	}
}

func TestAppSetupAsksAgain(t *testing.T) {
	dir, cp := freshMac(t)
	noRepos(t, dir)
	var done []string
	var out bytes.Buffer
	typed := "nonsense\n" + pasted(cp) + "no\n" + pasted(cp) + "yes\ncode\n"
	if err := appSetup(context.Background(), dir, false, standIns(&done), typedAt(t, typed), &out); err != nil || !isEnrolled(t, dir) {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := strings.Count(out.String(), `"ask":"command"`); n != 3 {
		t.Errorf("asked %d times:\n%s", n, &out)
	}
	if n := strings.Count(out.String(), `"problem"`); n != 1 {
		t.Errorf("%d problems:\n%s", n, &out)
	}
}

func TestAppSetupConnectsLaterToo(t *testing.T) {
	dir, cp := freshMac(t) // it has repositories, so it can do without
	var done []string
	if err := appSetup(context.Background(), dir, true, standIns(&done), typedAt(t, pasted(cp)+"yes\ncode\n"), io.Discard); err != nil || !isEnrolled(t, dir) {
		t.Errorf("%v", err)
	}
}

func TestAppSetupSaysWhatWentWrong(t *testing.T) {
	dir, _ := freshMac(t)
	var done []string
	parts := standIns(&done)
	parts.buildImage = func(context.Context, io.Writer) error { return errors.New("no internet") }
	var out bytes.Buffer
	if err := appSetup(context.Background(), dir, false, parts, blocked(t), &out); err == nil {
		t.Error("no error")
	}
	has(t, out.String(), `"problem":"no internet`)
	if len(done) != 0 || strings.Contains(out.String(), "finished") {
		t.Errorf("went on: %q\n%s", done, &out)
	}
}

// Closing the window ends the input, and must end the microVM too.
func TestAppSetupEndsWithItsInput(t *testing.T) {
	dir, _ := freshMac(t)
	var done []string
	parts := standIns(&done)
	r, w := io.Pipe()
	parts.buildImage = func(ctx context.Context, _ io.Writer) error {
		w.Close()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return errors.New("still building")
		}
	}
	if err := appSetup(context.Background(), dir, false, parts, r, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

func TestAppSetupStaysOutOfAnother(t *testing.T) {
	defer func(d time.Duration) { setupWait = d }(setupWait)
	setupWait = 10 * time.Millisecond
	dir, _ := freshMac(t)
	other, err := lockSetup(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var done []string
	var out bytes.Buffer
	if err := appSetup(context.Background(), dir, false, standIns(&done), blocked(t), &out); err == nil || len(done) != 0 {
		t.Errorf("%v, did %q", err, done)
	}
}

// A window that was just closed may still be stopping its microVM.
func TestAppSetupWaitsForTheOneBefore(t *testing.T) {
	dir, _ := freshMac(t)
	other, err := lockSetup(dir)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { other.Close() })
	var done []string
	if err := appSetup(context.Background(), dir, false, standIns(&done), typedAt(t, "code\n"), io.Discard); err != nil {
		t.Error(err)
	}
}

func TestAppSetupLeavesTheTerminalsServiceAlone(t *testing.T) {
	dir, _ := freshMac(t)
	var done []string
	parts := standIns(&done)
	parts.elsewhere = func() (bool, error) { return true, nil }
	if err := appSetup(context.Background(), dir, false, parts, typedAt(t, "code\n"), io.Discard); err != nil || strings.Join(done, ",") != "image,signin code,checks" {
		t.Errorf("%v, did %q", err, done)
	}
}

func TestAppSaysWhatConnectingGives(t *testing.T) {
	dir, cp := freshMac(t)
	var done []string
	var out bytes.Buffer
	if err := appSetup(context.Background(), dir, true, standIns(&done), typedAt(t, pasted(cp)+"yes\ncode\n"), &out); err != nil {
		t.Fatal(err)
	}
	has(t, out.String(), "o/one, o/two", "GitHub token")
}

func TestAppSetupReadsLongText(t *testing.T) {
	dir, cp := freshMac(t)
	var done []string
	long := strings.Repeat("x ", 50000) + pasted(cp)
	if err := appSetup(context.Background(), dir, true, standIns(&done), typedAt(t, long+"yes\ncode\n"), io.Discard); err != nil || !isEnrolled(t, dir) {
		t.Error(err)
	}
}

func TestServiceProgram(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if exists, ours, err := service("/a&b/factory-runner"); exists || ours || err != nil {
		t.Errorf("none: %v %v %v", exists, ours, err)
	}
	path, _ := agentPath()
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(agentPlist("/a&b/factory-runner", "", "/log")), 0o600)
	if exists, ours, err := service("/a&b/factory-runner"); !exists || !ours || err != nil {
		t.Errorf("ours: %v %v %v", exists, ours, err)
	}
	if exists, ours, _ := service("/b/factory-runner"); !exists || ours {
		t.Errorf("another's: %v %v", exists, ours)
	}
}

func TestAppStatus(t *testing.T) {
	dir, cp := freshMac(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	image := true
	status := func() appState {
		t.Helper()
		s, err := appStatus(context.Background(), dir, "/the/app/factory-runner", func(context.Context) (bool, error) { return image, nil })
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	useService := func(exe string) {
		t.Helper()
		path, _ := agentPath()
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(agentPlist(exe, "", "/log")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if s := status(); !s.NeedsSetup || s.Running || s.Background || s.Enrolled {
		t.Errorf("not signed in: %+v", s)
	}
	dir.SetSecret(runner.ClaudeToken, appToken)
	if s := status(); s.NeedsSetup {
		t.Errorf("complete: %+v", s)
	}
	image = false
	if s := status(); !s.NeedsSetup {
		t.Errorf("no image: %+v", s)
	}
	image = true
	connect(t, dir, cp)
	if s := status(); !s.Enrolled || len(s.Lines) == 0 || !strings.Contains(s.Lines[0], cp.url) {
		t.Errorf("enrolled: %+v", s)
	}

	lock, err := lockRunner(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	started := func(v string) { os.WriteFile(dir.Path("logs", "runner.version"), []byte(v+"\n"), 0o600) }
	started("v0.0.1")
	useService("/another/factory-runner")
	if s := status(); !s.Running || !s.Background || s.Restart {
		t.Errorf("the terminal's service is left alone: %+v", s)
	}
	useService("/the/app/factory-runner")
	if s := status(); !s.Restart {
		t.Errorf("an update was installed: %+v", s)
	}
	started(version)
	if s := status(); s.Restart {
		t.Errorf("up to date: %+v", s)
	}
}
