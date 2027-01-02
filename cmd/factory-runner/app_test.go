package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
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

func TestReadEntered(t *testing.T) {
	const url, code = "https://f.example.com", "AB12-CD34-EF56-GH78"
	command := "curl -fsSL https://x.example/install.sh | sh -s -- -url " + url + " -key " + aPin + " " + code
	enter := func(address, key, code string) string {
		b, _ := json.Marshal(map[string]string{"address": address, "key": key, "code": code})
		return string(b)
	}
	for text, want := range map[string][3]string{
		enter(url, aPin, code):                   {url, aPin, code},
		enter(" "+url+" ", aPin+"\t", "\n"+code): {url, aPin, code},
		// The whole command, in whichever field.
		enter(command, "", ""):     {url, aPin, code},
		enter("", command, ""):     {url, aPin, code},
		enter(url, "abc", command): {url, aPin, code},
		// A new code goes before that of a command that was left from before.
		enter(command, "", "NEW1-NEW2-NEW3-NEW4"): {url, aPin, "NEW1-NEW2-NEW3-NEW4"},
	} {
		address, key, got, err := readEntered(text)
		if got := [3]string{address, key, got}; err != nil || got != want {
			t.Errorf("%s: %q %v", text, got, err)
		}
	}
	for text, want := range map[string]string{
		"":                                      "all three",
		"nonsense":                              "all three",
		command:                                 "all three", // the app sends fields
		enter("", "", ""):                       "all three",
		enter(url, "", code):                    "all three",
		enter("", aPin, code):                   "all three",
		enter("", "", code):                     "all three", // nothing is built in
		enter(url, aPin[1:], code):              "not the whole key",
		enter(url, aPin, code[1:]):              "not the whole code",
		enter(url, aPin, "1a2b 3c4d 5e6f 7a8b"): "not the whole code",
	} {
		if a, k, c, err := readEntered(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q %q %q %v, want %q", text, a, k, c, err, want)
		}
	}
	builtinURL, builtinPin = url, aPin
	defer func() { builtinURL, builtinPin = "", "" }()
	if a, k, c, err := readEntered(enter("", "", code)); err != nil || a+k != "" || c != code {
		t.Errorf("the code alone, for a control plane that is built in: %q %q %q %v", a, k, c, err)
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

func entered(cp *fakeControlPlane) string {
	return `{"address":"` + cp.url + `","key":"` + cp.pin() + `","code":"AB12-CD34-EF56-GH78"}` + "\n"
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
	if err := appSetup(context.Background(), dir, false, standIns(&done), typedAt(t, entered(cp)+"yes\nthe-code\n"), &out); err != nil {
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
			if want := "Connect this Mac to the Mindstack factory control plane running at " + cp.url + "?\n\n" +
				"This will allow you to run tasks from Mindstack factory on your local machine, with your Claude account. " +
				"Please go on only if you know this address."; m.Text != want {
				t.Errorf("asks %q", m.Text)
			}
		}
	}
	want := "connect... connect confirm connect. image... image. signin... https://claude.ai/sign-in code signin. checks... checks. background... background. finished"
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
	typed := "nonsense\n" + entered(cp) + "no\n" + entered(cp) + "yes\ncode\n"
	if err := appSetup(context.Background(), dir, false, standIns(&done), typedAt(t, typed), &out); err != nil || !isEnrolled(t, dir) {
		t.Fatalf("%v\n%s", err, &out)
	}
	if n := strings.Count(out.String(), `"ask":"connect"`); n != 3 {
		t.Errorf("asked %d times:\n%s", n, &out)
	}
	if n := strings.Count(out.String(), `"problem"`); n != 1 {
		t.Errorf("%d problems:\n%s", n, &out)
	}
}

func TestAppSetupConnectsLaterToo(t *testing.T) {
	dir, cp := freshMac(t) // it has repositories, so it can do without
	var done []string
	if err := appSetup(context.Background(), dir, true, standIns(&done), typedAt(t, entered(cp)+"yes\ncode\n"), io.Discard); err != nil || !isEnrolled(t, dir) {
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
	if err := appSetup(context.Background(), dir, true, standIns(&done), typedAt(t, entered(cp)+"yes\ncode\n"), &out); err != nil {
		t.Fatal(err)
	}
	has(t, out.String(), "o/one, o/two", "GitHub token")
}

func TestAppSetupReadsLongText(t *testing.T) {
	dir, cp := freshMac(t)
	var done []string
	command, _ := json.Marshal(map[string]string{"address": strings.Repeat("x ", 50000) + "-url " + cp.url + " -key " + cp.pin() + " AB12-CD34-EF56-GH78"})
	long := string(command) + "\n"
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
	if s := status(); s.SignInRefused {
		t.Errorf("nobody refused the sign-in: %+v", s)
	}
	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(dir.Path("secrets", runner.ClaudeToken), past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir.Path("signin-refused"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if s := status(); !s.SignInRefused || s.NeedsSetup {
		t.Errorf("Claude refused the sign-in: %+v", s)
	}
	image = false
	if s := status(); !s.NeedsSetup || s.TurnOn {
		t.Errorf("no image: %+v", s)
	}
	image = true
	if s := status(); !s.TurnOn {
		t.Errorf("the runner is on by default: %+v", s)
	}
	if err := setStopped(dir, true); err != nil {
		t.Fatal(err)
	}
	if s := status(); s.TurnOn {
		t.Errorf("it stays off after a stop: %+v", s)
	}
	if err := setStopped(dir, false); err != nil {
		t.Fatal(err)
	}
	connect(t, dir, cp)
	if s := status(); !s.Enrolled || s.ControlPlane != cp.url || s.Person == "" || s.RunnerID == "" || s.ApprovalCode != "" || len(s.Lines) != 1 {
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
	if s := status(); !s.Running || !s.Background || s.TurnOn {
		t.Errorf("the terminal's service is left alone: %+v", s)
	}
	useService("/the/app/factory-runner")
	if s := status(); !s.TurnOn {
		t.Errorf("an update was installed: %+v", s)
	}
	started(version)
	if s := status(); s.TurnOn {
		t.Errorf("up to date: %+v", s)
	}
}

func TestAppStatusHasTheCodeThatApproves(t *testing.T) {
	dir, cp := freshMac(t)
	t.Setenv("HOME", t.TempDir())
	cp.waits = true
	connect(t, dir, cp)
	fingerprint, err := uplink.Fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := appStatus(context.Background(), dir, "/the/app/factory-runner", func(context.Context) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if s.ApprovalCode != fingerprint {
		t.Errorf("the code is %q, want %q", s.ApprovalCode, fingerprint)
	}
	if text := strings.Join(s.Lines, "\n"); strings.Contains(text, fingerprint) || strings.Contains(text, "in person") {
		t.Errorf("the app has its own words for it: %s", text)
	}
}

// A runner that somebody started in Terminal, in a process of its own.
func TestStopRunner(t *testing.T) {
	if os.Getenv("TEST_HOLDS_THE_LOCK") != "" {
		dir, _ := config.Open()
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer stop()
		lock, err := lockRunner(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		fmt.Println("ready")
		<-ctx.Done()
		time.Sleep(200 * time.Millisecond) // microVMs shut down
		return
	}
	dir, _ := freshMac(t)
	other := exec.Command(os.Args[0], "-test.run=^TestStopRunner$")
	other.Env = append(os.Environ(), "TEST_HOLDS_THE_LOCK=1", "FACTORY_HOME="+dir.Path())
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("no lsof, which every Mac has")
	}
	out, err := other.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer other.Process.Kill()
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatal(line, err)
	}
	if err := stopRunner(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if runnerRunning(dir) {
		t.Error("still running")
	}
	if err := stopRunner(t.Context(), dir); err != nil {
		t.Errorf("nothing to stop: %v", err)
	}
}

func TestServiceKnowsTheProgramByItsLink(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir()) // on a Mac it is behind a link itself
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	program, link := filepath.Join(home, "Runner.app", "program"), filepath.Join(home, "link")
	if err := os.Mkdir(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(program, link); err != nil {
		t.Fatal(err)
	}
	path, _ := agentPath()
	os.MkdirAll(filepath.Dir(path), 0o700)
	for _, started := range []string{program, link} { // an earlier release may have written the link
		os.WriteFile(path, []byte(agentPlist(started, "", "/log")), 0o600)
		if _, ours, err := service(link); !ours || err != nil {
			t.Errorf("%s: %v %v", started, ours, err)
		}
	}
}

// Homebrew moves its link to every new version and removes the old one, so what the
// link points to now must not get into the background service.
func TestResolvedFollowsLinksIntoAnAppOnly(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for folder, follows := range map[string]bool{"Runner.app": true, "1.0": false} {
		program, link := filepath.Join(home, folder, "program"), filepath.Join(home, "link-"+folder)
		os.Mkdir(filepath.Dir(program), 0o700)
		os.WriteFile(program, nil, 0o700)
		if err := os.Symlink(program, link); err != nil {
			t.Fatal(err)
		}
		want := link
		if follows {
			want = program
		}
		if got := resolved(link); got != want {
			t.Errorf("%s: %s", folder, got)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		have, latest string
		want         bool
	}{
		{"v0.1.5", "v0.1.6", true}, {"v0.1.9", "v0.1.10", true}, {"v0.9.9", "v1.0.0", true}, {"v0.1.5-dev", "v0.1.6", true},
		{"v0.1.6", "v0.1.6", false}, {"v0.2.0", "v0.1.9", false}, {"v0.1.6-dev", "v0.1.6", false}, {"dev", "v0.1.6", false},
	} {
		if got := newer(c.have, c.latest); got != c.want {
			t.Errorf("%s to %s: %v", c.have, c.latest, got)
		}
	}
}

// releasesAt serves a release the way GitHub does.
func releasesAt(t *testing.T, tag, pkg, sums string) string {
	t.Helper()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			http.Redirect(w, r, "/tag/runner-"+tag, http.StatusFound)
		case "/download/runner-" + tag + "/" + pkgName:
			io.WriteString(w, pkg)
		case "/download/runner-" + tag + "/SHA256SUMS":
			io.WriteString(w, sums)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(web.Close)
	return web.URL
}

func TestAppUpdate(t *testing.T) {
	dir, _ := freshMac(t)
	sum := sha256.Sum256([]byte("package"))
	sums := "0000  other.tar.gz\n" + hex.EncodeToString(sum[:]) + "  " + pkgName + "\n"
	ctx := context.Background()

	at := releasesAt(t, "v0.1.7", "package", sums)
	if latest, err := latestRelease(ctx, at); err != nil || latest != "v0.1.7" {
		t.Errorf("latest: %q %v", latest, err)
	}
	old := dir.Path("update", "factory-runner-v0.1.6.pkg")
	os.MkdirAll(filepath.Dir(old), 0o700)
	os.WriteFile(old, []byte("old"), 0o600)
	path, err := fetchPackage(ctx, dir, at, "v0.1.7")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "package" || filepath.Ext(path) != ".pkg" {
		t.Errorf("%s: %q", path, b)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("kept the installer before it")
	}

	for name, at := range map[string]string{
		"changed":     releasesAt(t, "v0.1.7", "packagE", sums),
		"no checksum": releasesAt(t, "v0.1.7", "package", "0000  other.tar.gz\n"),
		"not there":   releasesAt(t, "v0.1.8", "package", sums),
	} {
		if path, err := fetchPackage(ctx, dir, at, "v0.1.7"); err == nil {
			t.Errorf("%s: %s", name, path)
		}
		if left, _ := filepath.Glob(dir.Path("update", "*.pkg")); len(left) != 0 {
			t.Errorf("%s: left %q", name, left)
		}
	}
	for _, tag := range []string{"..%2Fx", "v0.2.0-control-plane", ""} {
		if latest, err := latestRelease(ctx, releasesAt(t, tag, "", "")); err == nil {
			t.Errorf("accepted %q", latest)
		}
	}
	other := httptest.NewServer(http.RedirectHandler("/tag/control-plane-v0.1.7", http.StatusFound))
	defer other.Close()
	if latest, err := latestRelease(ctx, other.URL); err == nil {
		t.Errorf("took the control plane's release for its own: %q", latest)
	}
}

func TestAppSignIn(t *testing.T) {
	dir, _ := freshMac(t)
	dir.SetSecret(runner.ClaudeToken, "the-old-sign-in")
	var done []string
	var out bytes.Buffer
	if err := appSignIn(context.Background(), dir, standIns(&done), typedAt(t, "the-code\n"), &out); err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if got := strings.Join(done, ","); got != "signin the-code" {
		t.Errorf("did %s", got)
	}
	if token, _ := dir.Secret(runner.ClaudeToken); token != appToken {
		t.Errorf("saved %q", token)
	}
	want := `{"step":"signin","state":"running"}
{"open":"https://claude.ai/sign-in"}
{"ask":"code"}
{"step":"signin","state":"done"}
{"finished":true}
`
	if out.String() != want {
		t.Errorf("said %s", &out)
	}
}

func TestAppSignInKeepsTheOldOneUntilItWorked(t *testing.T) {
	dir, _ := freshMac(t)
	dir.SetSecret(runner.ClaudeToken, "the-old-sign-in")
	var done []string
	parts := standIns(&done)
	parts.signIn = func(context.Context, func(string), func(context.Context) (string, error)) (string, error) {
		return "", errors.New("Claude did not accept that code")
	}
	var out bytes.Buffer
	if err := appSignIn(context.Background(), dir, parts, blocked(t), &out); err == nil {
		t.Error("no error")
	}
	has(t, out.String(), `"problem":"Claude did not accept that code"`)
	// Closing the window.
	if err := appSignIn(context.Background(), dir, standIns(&done), strings.NewReader(""), io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("closed: %v", err)
	}
	if token, _ := dir.Secret(runner.ClaudeToken); token != "the-old-sign-in" {
		t.Errorf("saved %q", token)
	}
}

func TestAppSignInStaysOutOfASetup(t *testing.T) {
	defer func(d time.Duration) { setupWait = d }(setupWait)
	setupWait = 10 * time.Millisecond
	dir, _ := freshMac(t)
	other, err := lockSetup(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var done []string
	if err := appSignIn(context.Background(), dir, standIns(&done), blocked(t), io.Discard); err == nil || len(done) != 0 {
		t.Errorf("%v, did %q", err, done)
	}
}
