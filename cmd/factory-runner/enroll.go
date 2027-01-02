package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
)

// console is where a command shows text and asks questions.
type console struct {
	in       io.Reader
	out      io.Writer
	terminal bool // someone is there to answer
}

func terminal() console {
	st, err := os.Stdin.Stat()
	return console{in: os.Stdin, out: os.Stdout, terminal: err == nil && st.Mode()&os.ModeCharDevice != 0}
}

// confirm asks a question that must be answered with yes. Anything else is an
// error, and so is nobody being there to answer.
func (c console) confirm(ctx context.Context, question string) error {
	nobody := errors.New("nothing was done: this has to be confirmed in a terminal, or with -yes")
	if !c.terminal {
		return nobody
	}
	fmt.Fprint(c.out, question+" [y/N] ")
	typed := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(c.in).ReadString('\n')
		typed <- s
	}()
	select {
	case s := <-typed:
		if s == "" { // the input ended: /dev/null looks like a terminal too
			fmt.Fprintln(c.out)
			return nobody
		}
		if s = strings.ToLower(strings.TrimSpace(s)); s == "y" || s == "yes" {
			return nil
		}
	case <-ctx.Done(): // Ctrl-C does not end the read
		fmt.Fprintln(c.out)
	}
	return errors.New("nothing was done")
}

// enroll connects this Mac to a control plane with a one-time code. The control
// plane can then send tasks for the approved repositories, and approve more.
func enroll(ctx context.Context, dir config.Dir, address, key, code string, yes bool, c console) error {
	base, pin, warning, err := controlPlane(address, key)
	if err != nil {
		return err
	}
	switch old, err := uplink.Load(dir); {
	case err != nil:
		return err
	case old != nil && old.Copied():
		return errors.New(uplink.CopiedProblem)
	case old != nil:
		return fmt.Errorf("already enrolled with %s: run factory runner unenroll first", old.URL)
	}
	cfg, err := dir.Load()
	if err != nil {
		return err
	}
	repos := "none yet; add them with factory runner repo add <owner/name>"
	if len(cfg.Repos) > 0 {
		repos = strings.Join(cfg.Repos, ", ")
	}
	if warning != "" {
		fmt.Fprintln(c.out, warning)
	}
	fmt.Fprintf(c.out, `Control plane: %s
Approved repositories: %s

Once connected, it can have Claude work on the approved repositories, with this
Mac's Claude sign-in and GitHub token. It receives progress, questions and results.
The control plane can also approve more repositories: it asks for your approval there,
not on this Mac. This Mac shows a notification each time. factory runner repo list
shows them, and factory runner repo remove takes one back.
`, base, plain(repos))
	if !yes {
		if err := c.confirm(ctx, "Connect?"); err != nil {
			return err
		}
	}
	e, err := uplink.Enroll(ctx, dir, base, pin, code, version)
	if err != nil {
		return err
	}
	verb := "Connected to"
	if e.Awaiting {
		verb = "Enrolled with"
	}
	fmt.Fprintf(c.out, "\n%s %s for %s, as %s.\n", verb, e.URL, plain(e.Owner), e.RunnerID)
	if e.Awaiting {
		if err := sayApproval(dir, e, c); err != nil {
			return err
		}
	} else if e.Replaced != "" {
		fmt.Fprintf(c.out, "This Mac replaces %s, which is disconnected.\n", plain(e.Replaced))
	}
	if runnerRunning(dir) {
		fmt.Fprintln(c.out, "The runner is running and connects by itself within a few seconds. Check with: factory runner status")
	} else {
		fmt.Fprintln(c.out, "Start the runner with: factory runner start")
	}
	return nil
}

// sayApproval tells the owner how this Mac gets approved. The fingerprint must not
// travel with the code: whoever could take the code could change it there.
func sayApproval(dir config.Dir, e *uplink.Enrollment, c console) error {
	fingerprint, err := uplink.Fingerprint(dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, `
This Mac waits for approval and gets no tasks until then. Read this command to the
operator in person or on a call, not where you got the code. They have one day:

  factory control-plane runner approve %s

`, fingerprint)
	if e.Replaced != "" {
		fmt.Fprintf(c.out, "Once approved, this Mac will replace %s, which is then disconnected.\n", plain(e.Replaced))
	}
	return nil
}

// moveTo is for the command line. It changes only the address.
func moveTo(ctx context.Context, dir config.Dir, address string, c console) error {
	id, err := uplink.Load(dir)
	if err != nil {
		return err
	}
	if id == nil {
		return errors.New("this Mac is not enrolled with a control plane")
	}
	err = move(ctx, dir, id, address)
	if errors.Is(err, uplink.ErrOtherControlPlane) {
		return fmt.Errorf("%w. To change to another control plane, run factory runner unenroll, then the command that comes with its code", err)
	}
	if err != nil {
		return err
	}
	if id, err = uplink.Load(dir); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "This Mac uses %s now. A runner that is on goes on there by itself, and its tasks too.\n", id.URL)
	return nil
}

// unenroll disconnects this Mac and has the control plane stop trusting it.
func unenroll(ctx context.Context, dir config.Dir, yes bool, c console) error {
	id, loadErr := uplink.Load(dir)
	if id == nil && loadErr == nil {
		if len(uplink.Describe(dir, nil, uplink.Runner{}, time.Now())) > 0 {
			fmt.Fprintln(c.out, "The control plane has already disconnected this Mac. factory runner status no longer says so.")
			return uplink.Remove(dir)
		}
		fmt.Fprintln(c.out, "This Mac is not enrolled with a control plane.")
		return nil
	}
	copied := false
	if loadErr != nil {
		// Unreadable settings must not keep the Mac enrolled for ever.
		fmt.Fprintln(c.out, "The control plane settings cannot be read, so they can only be removed:", loadErr)
	} else {
		copied = id.Copied()
		fmt.Fprintf(c.out, "Control plane: %s, as %s\n", id.URL, id.RunnerID)
		switch {
		case copied:
			fmt.Fprintln(c.out, "This folder was copied from another Mac. That Mac stays connected; only this copy is disconnected.")
		case id.MayBeCopied():
			fmt.Fprintln(c.out, "This Mac cannot be told apart from a copy. If this folder was copied from or to another Mac, the other Mac is disconnected too.")
		}
		tasks, err := remoteTasks(dir, id.RunnerID)
		if err != nil {
			return err
		}
		if len(tasks) > 0 {
			fmt.Fprintln(c.out, "These tasks from it will be stopped:")
			for _, t := range tasks {
				fmt.Fprintln(c.out, "  "+taskLine(t))
			}
		}
	}
	if !yes {
		if err := c.confirm(ctx, "Disconnect?"); err != nil {
			return err
		}
	}
	var untold error
	if loadErr == nil && !copied {
		untold = uplink.Revoke(ctx, dir, id)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if err := uplink.Remove(dir); err != nil {
		return err
	}
	fmt.Fprintln(c.out, "Disconnected.")
	if untold != nil {
		fmt.Fprintf(c.out, "The control plane could not be told: %v\nAsk its operator to revoke runner %s.\n", untold, id.RunnerID)
	}
	return nil
}

// remoteTasks lists the unfinished tasks an enrollment sent.
func remoteTasks(dir config.Dir, runnerID string) ([]runner.Task, error) {
	entries, err := os.ReadDir(dir.Path("tasks"))
	if err != nil {
		return nil, err
	}
	var tasks []runner.Task
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		t, err := loadTask(dir, id)
		if err != nil || !t.Remote || t.RunnerID != runnerID {
			continue
		}
		switch t.State {
		case runner.Running, runner.Queued, runner.Waiting:
			tasks = append(tasks, t)
		}
	}
	return tasks, nil
}

// runnerState is what has to be known about the runner to describe its link.
func runnerState(dir config.Dir, id *uplink.Identity, running bool) (uplink.Runner, error) {
	state := uplink.Runner{Running: running, Outdated: runnerVersion(dir) != version}
	if id != nil && running {
		tasks, err := remoteTasks(dir, id.RunnerID)
		if err != nil {
			return state, err
		}
		state.Paused = slices.ContainsFunc(tasks, paused)
	}
	return state, nil
}

// connection describes the enrollment for "status": how the link is doing, or
// that the control plane ended it. It is empty if this Mac is not enrolled.
func connection(dir config.Dir, running bool, now time.Time) (string, error) {
	id, err := uplink.Load(dir)
	if err != nil {
		return "", err
	}
	s := ""
	if id != nil {
		s = fmt.Sprintf("control plane: %s as %s (%s)\n", id.URL, plain(id.Owner), plain(id.RunnerID))
	}
	state, err := runnerState(dir, id, running)
	if err != nil {
		return "", err
	}
	for _, line := range uplink.Describe(dir, id, state, now) {
		s += "control plane: " + plain(line) + "\n"
	}
	return s, nil
}
