// The runner as a background service of the Mac's user, and its updates.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
)

const (
	agentLabel = "com.mindstack.factory-runner"
	// stopSeconds is the time to shut microVMs down cleanly; killing them loses
	// files that the guest has not written yet.
	stopSeconds = 90
	installer   = "https://raw.githubusercontent.com/foobatman/homebrew-factory/main/install.sh"
)

func agentPath() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", agentLabel+".plist"), err
}

func escaped(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// agentPlist describes the service to launchd. It runs as the user, from login.
// The runner keeps its own capped log; errorLog only catches crashes.
func agentPlist(exe, factoryHome, errorLog string) string {
	env := ""
	if factoryHome != "" {
		env = "\t<key>EnvironmentVariables</key>\n\t<dict><key>FACTORY_HOME</key><string>" + escaped(factoryHome) + "</string></dict>\n"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + agentLabel + `</string>
	<key>ProgramArguments</key>
	<array><string>` + escaped(exe) + `</string><string>start</string><string>-wait</string></array>
` + env + `	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ExitTimeOut</key><integer>` + strconv.Itoa(stopSeconds) + `</integer>
	<key>ProcessType</key><string>Interactive</string>
	<key>StandardErrorPath</key><string>` + escaped(errorLog) + `</string>
</dict>
</plist>
`
}

// service says whether there is a background service, and whether it runs exe. The
// Mac app and the terminal programs share one, which belongs to who turned it on last.
func service(exe string) (exists, ours bool, err error) {
	path, err := agentPath()
	if err != nil {
		return false, false, err
	}
	plist, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	ours = bytes.Contains(plist, []byte("<string>"+escaped(exe)+"</string>")) ||
		bytes.Contains(plist, []byte("<string>"+escaped(resolved(exe))+"</string>"))
	return err == nil, ours, err
}

// resolved is the program itself where exe is a link into the Mac app. Its installer
// puts such links where a terminal finds them, and both are the same program. Another
// link stays, because what it points to may be gone after an update.
func resolved(exe string) string {
	if p, err := filepath.EvalSymlinks(exe); err == nil && strings.Contains(p, ".app/") {
		return p
	}
	return exe
}

func launchctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// stopAgent ends the service and waits until it is gone, which takes as long as
// its microVMs need to shut down.
func stopAgent(ctx context.Context) error {
	service := domain() + "/" + agentLabel
	if launchctl(ctx, "print", service) != nil {
		return nil // not loaded
	}
	stopped := launchctl(ctx, "bootout", service)
	for deadline := time.Now().Add((stopSeconds + 10) * time.Second); time.Now().Before(deadline); {
		if launchctl(ctx, "print", service) != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return errors.Join(errors.New("the background runner did not stop"), stopped)
}

// backgroundOn starts the service, or restarts it with the program as it is now.
func backgroundOn(ctx context.Context, dir config.Dir, out io.Writer) error {
	if err := onlyMac(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := agentPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := stopAgent(ctx); err != nil {
		return err
	}
	if runnerRunning(dir) {
		fmt.Fprintln(out, "A runner is open in a terminal. The background one takes over when you close that.")
	}
	plist := agentPlist(resolved(exe), os.Getenv("FACTORY_HOME"), dir.Path("logs", "crash.log"))
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		return err
	}
	if err := launchctl(ctx, "bootstrap", domain(), path); err != nil {
		return err
	}
	if err := setStopped(dir, false); err != nil {
		return err
	}
	fmt.Fprintln(out, "The runner runs in the background, from login. factory runner background off stops it.")
	return nil
}

// onlyMac refuses where there is no launchd.
func onlyMac() error {
	if runtime.GOOS == "darwin" {
		return nil
	}
	return errors.New("this works only on a Mac. On Linux, have your system run: factory runner start -wait")
}

// setStopped remembers that the person turned the background runner off, so that the
// Mac app does not turn it on again by itself.
func setStopped(dir config.Dir, stopped bool) error {
	if stopped {
		return os.WriteFile(dir.Path("stopped"), nil, 0o600)
	}
	if err := os.Remove(dir.Path("stopped")); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// stopRunner ends a runner that somebody started in Terminal, and waits for it to
// shut its microVMs down. The background service must be off, or it takes over.
func stopRunner(ctx context.Context, dir config.Dir) error {
	if !runnerRunning(dir) {
		return nil
	}
	pids, err := lockHolders(ctx, dir.Path("logs", "runner.lock"))
	if err != nil {
		return err
	}
	for _, pid := range pids {
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
	}
	for deadline := time.Now().Add((stopSeconds + 10) * time.Second); runnerRunning(dir); {
		if time.Now().After(deadline) {
			return errors.New("the runner did not stop")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil
}

// lockHolders finds this user's runners that have the lock file open. lsof finds those
// of earlier versions too, which a process id written to a file would not. Another
// short command may be looking at the lock just then: ending that does no harm.
func lockHolders(ctx context.Context, path string) ([]int, error) {
	out, err := exec.CommandContext(ctx, "lsof", "-t", "-a", "-c", "factory-runner", "-u", strconv.Itoa(os.Getuid()), path).Output()
	var pids []int
	for _, s := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(s); err == nil && pid > 1 && pid != os.Getpid() {
			pids = append(pids, pid)
		}
	}
	if len(pids) == 0 {
		return nil, errors.Join(errors.New("the running runner was not found"), err)
	}
	return pids, nil
}

func backgroundOff(ctx context.Context, dir config.Dir, out io.Writer) error {
	if err := onlyMac(); err != nil {
		return err
	}
	path, err := agentPath()
	if err != nil {
		return err
	}
	if err := stopAgent(ctx); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := setStopped(dir, true); err != nil {
		return err
	}
	fmt.Fprintln(out, "The background runner is off. Start one with: factory runner background on, or factory runner start")
	return nil
}

// offerBackground starts the background service unless the person says no.
func offerBackground(ctx context.Context, dir config.Dir, c console) error {
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(c.out, "Start the runner with: factory runner start")
		return nil
	}
	fmt.Fprint(c.out, "Keep the runner running in the background from now on? [Y/n] ")
	s, err := bufio.NewReader(c.in).ReadString('\n')
	if err != nil {
		return err
	}
	if s = strings.ToLower(strings.TrimSpace(s)); s != "" && s != "y" && s != "yes" {
		fmt.Fprintln(c.out, "Start it with: factory runner start, or later: factory runner background on")
		return nil
	}
	return backgroundOn(ctx, dir, c.out)
}

// installed is where the installer puts this program.
func installed() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "factory-runner"), err
}

// update runs the installer again, which checks what it downloads and replaces the
// program, then restarts the background runner if there is one.
func update(ctx context.Context, dir config.Dir, out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.Contains(resolved(exe), ".app/") {
		return errors.New("this one belongs to the Factory Runner app: update it there")
	}
	want, err := installed()
	if err != nil {
		return err
	}
	if st, err := os.Lstat(want); exe != want || err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("this copy, %s, was not put there by the installer: update it the way you got it", exe)
	}
	script, err := fetchInstaller(ctx, installer)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-s")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(script), out, os.Stderr
	cmd.Env = append(os.Environ(), "FACTORY_INSTALL_ONLY=1")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("the update failed: %w", err)
	}
	if _, ours, err := service(exe); err != nil {
		return err
	} else if ours {
		return backgroundOn(ctx, dir, out)
	}
	if runnerRunning(dir) {
		fmt.Fprintln(out, "Restart the runner to use the new version.")
	}
	return nil
}

// fetchInstaller reads the whole script before any of it runs.
func fetchInstaller(ctx context.Context, address string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the installer could not be downloaded: %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 1<<20))
}
