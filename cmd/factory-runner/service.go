// What a runner kept running in the background needs: one-step setup, waiting
// until setup is done, and commands to see what it is doing.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox/msb"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// waitRetry is how often "start --wait" looks again.
const waitRetry = 15 * time.Second

var errRunning = errors.New("the runner is already running")

// lockSetup is held while "factory runner setup" runs. A runner that started then
// would remove the microVMs setup is using.
func lockSetup(dir config.Dir) (*os.File, error) {
	return lock(dir.Path("logs", "setup.lock"), errors.New("factory runner setup is running"))
}

// lockRunner makes this process the only runner. Closing the file releases it.
func lockRunner(dir config.Dir) (*os.File, error) {
	return lock(dir.Path("logs", "runner.lock"), errRunning)
}

// lock takes an exclusive lock on a file, returning held if another has it.
func lock(path string, held error) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, held
	}
	return f, nil
}

// runnerRunning reports whether a runner holds the lock.
func runnerRunning(dir config.Dir) bool {
	f, err := os.Open(dir.Path("logs", "runner.lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
}

// missing lists the setup steps still to do.
func missing(ctx context.Context, dir config.Dir, p *msb.Provider) ([]string, error) {
	var m []string
	if !p.HasImage(ctx) {
		m = append(m, "microVM image")
	}
	token, err := dir.Secret(runner.ClaudeToken)
	if err != nil {
		return nil, err
	}
	if token == "" {
		m = append(m, "Claude sign-in")
	}
	cfg, err := dir.Load()
	if err != nil {
		return nil, err
	}
	if len(cfg.Repos) == 0 {
		m = append(m, "approved repository")
	}
	return m, nil
}

// ready takes the runner lock and checks the runner can work. With wait, it
// keeps trying until setup is finished or ctx ends, so a background service
// started too early does not exit and get restarted over and over.
func ready(ctx context.Context, dir config.Dir, wait bool, log *slog.Logger) (*os.File, *msb.Provider, error) {
	last := ""
	for {
		l, p, err := tryReady(ctx, dir, wait)
		if err == nil {
			return l, p, nil
		}
		if !wait {
			return nil, nil, err
		}
		if err.Error() != last {
			last = err.Error()
			log.Info("waiting", "reason", last)
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(waitRetry):
		}
	}
}

// tryReady is one attempt. A runner in a terminal needs only the image, so that
// the rest can be added while it runs; a waiting one needs setup to be over.
func tryReady(ctx context.Context, dir config.Dir, wait bool) (runnerLock *os.File, p *msb.Provider, err error) {
	during, err := lockSetup(dir)
	if err != nil {
		return nil, nil, err
	}
	defer during.Close()
	if p, err = msb.Setup(ctx, dir); err != nil {
		return nil, nil, err
	}
	m, err := missing(ctx, dir, p)
	if err != nil {
		return nil, nil, err
	}
	if len(m) > 0 && (wait || !p.HasImage(ctx)) {
		return nil, nil, fmt.Errorf("missing %s: run factory runner setup", strings.Join(m, ", "))
	}
	// Taken last, so a runner that is only waiting does not look like one.
	if runnerLock, err = lockRunner(dir); err != nil {
		return nil, nil, err
	}
	return runnerLock, p, nil
}

// setup does whatever of the one-time setup is still missing, so it is safe to
// run again.
func setup(ctx context.Context, dir config.Dir) error {
	if st, err := os.Stdin.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return errors.New("factory runner setup asks questions: run it in a terminal")
	}
	running, err := setupSteps(ctx, dir)
	if err != nil {
		return err
	}
	fmt.Println("\nSetup is complete.")
	if running {
		fmt.Println("The runner is already running; it picks up the changes by itself.")
		return nil
	}
	return offerStart(ctx)
}

// setupSteps holds the setup lock while it works and reports whether a runner
// is already up.
func setupSteps(ctx context.Context, dir config.Dir) (running bool, err error) {
	during, err := lockSetup(dir)
	if err != nil {
		return false, err
	}
	defer during.Close()
	running = runnerRunning(dir)
	p, err := msb.Setup(ctx, dir)
	if err != nil {
		return running, err
	}
	step := func(name string) { fmt.Printf("\n== %s\n", name) }

	step("microVM image")
	if p.HasImage(ctx) {
		fmt.Println("already built")
	} else if err := p.BuildImage(ctx, dir, os.Stdout); err != nil {
		return running, err
	}

	step("Claude sign-in")
	token, err := dir.Secret(runner.ClaudeToken)
	if err != nil {
		return running, err
	}
	if token != "" {
		fmt.Println("already signed in (factory runner logout to change)")
	} else if err := login(ctx, dir); err != nil {
		return running, err
	}

	step("Repositories")
	cfg, err := dir.Load()
	if err != nil {
		return running, err
	}
	if len(cfg.Repos) == 0 {
		in := bufio.NewReader(os.Stdin)
		for {
			fmt.Print("Repository the runner may work on (owner/name; Enter when done): ")
			s, err := in.ReadString('\n')
			if err != nil {
				return running, err
			}
			s = strings.TrimSpace(s)
			if s == "" && len(cfg.Repos) > 0 {
				break
			}
			if !protocol.ValidRepo(s) {
				fmt.Println("that is not an owner/name")
				continue
			}
			if _, err := dir.ApproveRepo(s); err != nil {
				return running, err
			}
			cfg.Repos = append(cfg.Repos, s)
		}
	}
	fmt.Println("approved:", strings.Join(cfg.Repos, ", "))

	step("GitHub token")
	github, err := runner.TokenFor(dir, cfg.Repos[0])
	if err != nil {
		return running, err
	}
	if github != "" {
		fmt.Println("already saved")
	} else {
		fmt.Println("Create one at https://github.com/settings/personal-access-tokens/new")
		fmt.Println("limited to your repositories, with Contents and Pull requests set to read and write.")
		err := saveSecret(dir, runner.GitHubToken, "Paste it, or press Enter to skip (public repositories only, no pull requests)")
		if err != nil && !errors.Is(err, errNothingEntered) {
			return running, err
		}
	}

	step("Isolation checks")
	return running, verify(ctx, dir, cfg.Repos[0])
}

var cellarRe = regexp.MustCompile(`/Cellar/(factory-runner(?:-latest)?)/`)

// formula is the Homebrew package this binary was installed by, or "".
func formula(executable string) string {
	if m := cellarRe.FindStringSubmatch(executable); m != nil {
		return m[1]
	}
	return ""
}

// offerStart starts the background service of a Homebrew install if wanted.
func offerStart(ctx context.Context) error {
	name := ""
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			name = formula(resolved)
		}
	}
	if name == "" {
		fmt.Println("Start the runner with: factory runner start")
		return nil
	}
	fmt.Print("Keep the runner running in the background from now on? [Y/n] ")
	s, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return err
	}
	if s = strings.ToLower(strings.TrimSpace(s)); s != "" && s != "y" && s != "yes" {
		fmt.Println("Later: brew services start", name)
		return nil
	}
	cmd := exec.CommandContext(ctx, "brew", "services", "start", name)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// runnerVersion is the version of the runner that started last, or empty if it
// did not record one.
func runnerVersion(dir config.Dir) string {
	b, _ := os.ReadFile(dir.Path("logs", "runner.version"))
	return strings.TrimSpace(string(b))
}

// status says whether the runner is up, what is missing and what it is doing.
func status(ctx context.Context, dir config.Dir) error {
	switch running := runnerVersion(dir); {
	case !runnerRunning(dir):
		fmt.Println("runner: not running")
	case running == "": // a runner from before it recorded its version
		fmt.Println("runner: running an older version: restart it")
	case running != version:
		fmt.Printf("runner: running an older or different version (%s, installed %s): restart it\n", running, version)
	default:
		fmt.Println("runner: running", version)
	}

	p, err := msb.Setup(ctx, dir)
	if err != nil {
		return err
	}
	todo, err := missing(ctx, dir, p)
	if err != nil {
		return err
	}
	if len(todo) > 0 {
		fmt.Printf("setup: missing %s: run factory runner setup\n", strings.Join(todo, ", "))
	} else {
		fmt.Println("setup: complete")
	}
	link, err := connection(dir, runnerRunning(dir), time.Now())
	if err != nil {
		return err
	}
	fmt.Print(link)
	fmt.Println("tasks:")
	return listTasks(dir, os.Stdout)
}

// logs prints the end of the runner's log, and follows it with -f.
func logs(ctx context.Context, dir config.Dir, follow bool) error {
	path := dir.Path("logs", "runner.log")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return errors.New("no log yet: the runner has not started")
	}
	argv := []string{"-n", "50", path}
	if follow {
		argv = append([]string{"-F"}, argv...)
	}
	cmd := exec.CommandContext(ctx, "tail", argv...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); ctx.Err() == nil {
		return err
	}
	return nil
}

// maxLog is when the runner's log is moved aside; one old copy is kept.
const maxLog = 10 << 20

// logFile appends to a file that never grows much past max.
type logFile struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func openLog(path string, max int64) (*logFile, error) {
	l := &logFile{path: path, max: max}
	return l, l.open()
}

func (l *logFile) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size+int64(len(p)) > l.max && l.size > 0 {
		l.f.Close()
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return 0, err
		}
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *logFile) Close() error { return l.f.Close() }

// notifyQuestion tells the owner that a task waits for an answer.
func notifyQuestion(log *slog.Logger) func() {
	return func() { notify(log, "Claude needs an answer. Run: factory runner status") }
}

// approvedText does not name the repository, which came from the control plane.
const approvedText = "The control plane approved a repository for this Mac. Run: factory runner repo list"

// notifyApproval tells the owner that the control plane approved a repository.
func notifyApproval(log *slog.Logger) func() {
	return func() { notify(log, approvedText) }
}

// notifyAlert tells the owner that this Mac was approved or is not connected any
// more.
func notifyAlert(log *slog.Logger) func(uplink.Alert) {
	return func(a uplink.Alert) {
		if text := alertText(a); text != "" {
			notify(log, text)
		}
	}
}

func alertText(a uplink.Alert) string {
	switch a {
	case uplink.AlertRevoked:
		return "The control plane disconnected this Mac. Run: factory runner status"
	case uplink.AlertApproved:
		return "This Mac was approved and can now get tasks. To check: factory runner status"
	case uplink.AlertDuplicate:
		return "Another runner took over this Mac's connection. Run: factory runner status"
	}
	return ""
}

// notify shows a Mac notification. The text must be one of the program's own:
// it goes into a script, so nothing from the guest or a server may be in it.
func notify(log *slog.Logger, text string) {
	if runtime.GOOS != "darwin" {
		return
	}
	go func() {
		err := exec.Command("/usr/bin/osascript", "-e", `display notification "`+text+`" with title "factory"`).Run()
		if err != nil {
			log.Warn("could not show a notification", "error", err)
		}
	}()
}
