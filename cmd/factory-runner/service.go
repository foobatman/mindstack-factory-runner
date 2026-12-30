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
	if needs, err := needsRepository(dir); err != nil {
		return nil, err
	} else if needs {
		m = append(m, "approved repository")
	}
	return m, nil
}

// needsRepository says whether the runner has nothing it may work on. A control
// plane approves repositories as tasks need them, so an enrolled Mac may start
// without one.
func needsRepository(dir config.Dir) (bool, error) {
	cfg, err := dir.Load()
	if err != nil || len(cfg.Repos) > 0 {
		return false, err
	}
	id, err := uplink.Load(dir)
	return id == nil, err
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
// run again. With a code it connects this Mac first, because a code does not last
// as long as the rest can take.
func setup(ctx context.Context, dir config.Dir, address, key, code string, yes bool, c console) error {
	if !c.terminal {
		return errors.New("factory runner setup asks questions: run it in a terminal")
	}
	if code != "" {
		if err := connectFirst(ctx, dir, address, key, code, yes, c); err != nil {
			return err
		}
	}
	running, err := setupSteps(ctx, dir)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, "\nSetup is complete.")
	if running {
		fmt.Fprintln(c.out, "The runner is already running; it picks up the changes by itself.")
	} else if err := offerBackground(ctx, dir, c); err != nil {
		return err
	}
	// Again, as the steps in between print a lot: how to get this Mac approved.
	link, err := connection(dir, runnerRunning(dir), time.Now())
	if err != nil {
		return err
	}
	fmt.Fprint(c.out, link)
	return nil
}

// connectFirst enrolls this Mac unless it is connected to that control plane
// already, so that the same command can be run again after its code was used.
func connectFirst(ctx context.Context, dir config.Dir, address, key, code string, yes bool, c console) error {
	base, _, _, err := controlPlane(address, key)
	if err != nil {
		return err
	}
	id, err := uplink.Load(dir)
	if err != nil {
		return err
	}
	if id != nil && id.URL == base && !id.Copied() {
		fmt.Fprintf(c.out, "Already connected to %s.\n", id.URL)
		return nil
	}
	return enroll(ctx, dir, address, key, code, yes, c)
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

	id, err := uplink.Load(dir)
	if err != nil {
		return running, err
	}
	if id != nil {
		// The control plane asks for approval of each repository when a task needs it.
		step("Isolation checks")
		return running, verify(ctx, dir, "", os.Stdout)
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
	return running, verify(ctx, dir, cfg.Repos[0], os.Stdout)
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
