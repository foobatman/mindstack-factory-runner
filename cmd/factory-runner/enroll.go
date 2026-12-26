package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// defaultControlPlane is a control plane running on this Mac.
const defaultControlPlane = "http://127.0.0.1:8080"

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

// parse reads flags wherever they are among the arguments and returns the rest.
// done means help was asked for and shown.
func (c console) parse(flags *flag.FlagSet, usage string, args []string) (rest []string, done bool, err error) {
	flags.SetOutput(c.out)
	flags.Usage = func() {
		fmt.Fprintln(c.out, "usage: "+usage)
		flags.PrintDefaults()
	}
	for {
		err := flags.Parse(args)
		if errors.Is(err, flag.ErrHelp) {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, err
		}
		if flags.NArg() == 0 {
			return rest, false, nil
		}
		rest, args = append(rest, flags.Arg(0)), flags.Args()[1:]
	}
}

// enroll connects this Mac to a control plane with a one-time code. The control
// plane can then send tasks, but only for the repositories approved here.
func enroll(ctx context.Context, dir config.Dir, args []string, c console) error {
	const usage = "factory runner enroll [-url URL] [-yes] <code>"
	flags := flag.NewFlagSet("enroll", flag.ContinueOnError)
	address := flags.String("url", defaultControlPlane, "control plane address")
	yes := flags.Bool("yes", false, "connect without asking")
	codes, done, err := c.parse(flags, usage, args)
	if err != nil || done {
		return err
	}
	if len(codes) != 1 {
		return errors.New("usage: " + usage)
	}
	base, err := uplink.CheckURL(*address)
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
	repos := "none yet; approve them with factory runner repo add <owner/name>"
	if len(cfg.Repos) > 0 {
		repos = strings.Join(cfg.Repos, ", ")
	}
	fmt.Fprintf(c.out, `Control plane: %s
Approved repositories: %s

Once connected, it can have Claude work on the approved repositories, with this
Mac's Claude sign-in and GitHub token. It receives progress, questions and results.
`, base, plain(repos))
	if !*yes {
		if err := c.confirm(ctx, "Connect?"); err != nil {
			return err
		}
	}
	e, err := uplink.Enroll(ctx, dir, base, codes[0], version)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "\nConnected to %s for %s, as %s.\n", e.URL, plain(e.Owner), e.RunnerID)
	if e.Replaced != "" {
		fmt.Fprintf(c.out, "This Mac replaces %s, which is disconnected.\n", plain(e.Replaced))
	}
	fmt.Fprintln(c.out, "Control key fingerprint:", protocol.Fingerprint(e.ControlKey))
	if !runnerRunning(dir) {
		fmt.Fprintln(c.out, "Start the runner with: factory runner start")
	}
	return nil
}

// unenroll disconnects this Mac and has the control plane stop trusting it.
func unenroll(ctx context.Context, dir config.Dir, args []string, c console) error {
	const usage = "factory runner unenroll [-yes]"
	flags := flag.NewFlagSet("unenroll", flag.ContinueOnError)
	yes := flags.Bool("yes", false, "disconnect without asking")
	rest, done, err := c.parse(flags, usage, args)
	if err != nil || done {
		return err
	}
	if len(rest) > 0 {
		return errors.New("usage: " + usage)
	}
	id, loadErr := uplink.Load(dir)
	if id == nil && loadErr == nil {
		if len(uplink.Describe(dir, nil, false, time.Now())) > 0 {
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
	if !*yes {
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
	for _, line := range uplink.Describe(dir, id, running, now) {
		s += "control plane: " + plain(line) + "\n"
	}
	return s, nil
}
