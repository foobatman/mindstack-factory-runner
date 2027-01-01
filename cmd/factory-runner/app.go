// What the Mac app runs. The app only shows what "app setup", "app login" and "app address"
// say, and passes on what is typed, so that everything that matters is decided, and tested, here.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox/msb"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
)

// appMessage is one line of JSON from "app setup", "app login" or "app address". One of the fields
// before State is set. packaging/app/App.swift reads these names.
type appMessage struct {
	Step     string `json:"step,omitempty"`    // connect, image, signin, checks or background
	Ask      string `json:"ask,omitempty"`     // connect, confirm, code or address; answered with one line, connect with readEntered's
	Open     string `json:"open,omitempty"`    // an address for the browser
	Problem  string `json:"problem,omitempty"` // it asks again after this, or ends
	Finished bool   `json:"finished,omitempty"`
	State    string `json:"state,omitempty"` // of Step: running or done
	Text     string `json:"text,omitempty"`  // what a confirm asks, the address until now, why connect asks, or what was done
}

// appState is what "app status" prints.
type appState struct {
	Version    string `json:"version"`
	NeedsSetup bool   `json:"needs_setup"`
	Running    bool   `json:"running"`
	Background bool   `json:"background"` // the background service is on
	TurnOn     bool   `json:"turn_on"`    // the app is to turn the service on when it opens
	Enrolled   bool   `json:"enrolled"`
	// These four are about the enrollment, and empty without one.
	ControlPlane string `json:"control_plane,omitempty"`
	Person       string `json:"person,omitempty"`
	RunnerID     string `json:"runner_id,omitempty"`
	ApprovalCode string `json:"approval_code,omitempty"` // to type on the web page, while this Mac waits for that
	// SignInRefused says that Claude no longer accepts the saved sign-in.
	SignInRefused bool     `json:"signin_refused"`
	Lines         []string `json:"lines"` // how the link to the control plane is doing, for people
}

// appParts are the steps of setup that need a real Mac.
type appParts struct {
	hasImage   func(context.Context) (bool, error)
	buildImage func(context.Context, io.Writer) error
	signIn     func(ctx context.Context, open func(string), code func(context.Context) (string, error)) (string, error)
	verify     func(context.Context, io.Writer) error
	background func(context.Context, io.Writer) error
	// elsewhere says that the background service runs another copy of this program.
	elsewhere func() (bool, error)
}

func realParts(dir config.Dir) appParts {
	return appParts{
		hasImage: func(ctx context.Context) (bool, error) {
			p, err := msb.Setup(ctx, dir)
			return err == nil && p.HasImage(ctx), err
		},
		buildImage: func(ctx context.Context, out io.Writer) error {
			if free, err := dir.FreeDiskMiB(); err != nil {
				return err
			} else if free < config.DiskReserveMiB {
				return fmt.Errorf("this needs %d GB of free disk space, and there are %d GB", config.DiskReserveMiB/1024, free/1024)
			}
			p, err := msb.Setup(ctx, dir)
			if err != nil {
				return err
			}
			return p.BuildImage(ctx, dir, out)
		},
		signIn: func(ctx context.Context, open func(string), code func(context.Context) (string, error)) (string, error) {
			_, vm, err := signInMachine(ctx, dir)
			if err != nil {
				return "", err
			}
			defer vm.Stop(context.Background())
			return claude.SignIn(ctx, vm, open, code)
		},
		verify:     func(ctx context.Context, out io.Writer) error { return verify(ctx, dir, "", out) },
		background: func(ctx context.Context, out io.Writer) error { return backgroundOn(ctx, dir, out) },
		elsewhere: func() (bool, error) {
			exe, err := os.Executable()
			if err != nil {
				return false, err
			}
			exists, ours, err := service(exe)
			return exists && !ours, err
		},
	}
}

// enrollCodeRe is a whole code, so that neither one that was cut short nor a word
// that was copied with the command is taken for one.
var enrollCodeRe = regexp.MustCompile(`\A[A-Za-z0-9]{4}(-[A-Za-z0-9]{4}){3}\z`)

// setupWait is how long to wait for another setup. A window that was just closed may
// still be stopping its microVM.
var setupWait = 45 * time.Second

// readPasted takes the address, the key and the code out of the command that comes
// with a code. The command itself is never run.
func readPasted(text string) (url, key, code string, err error) {
	words := strings.Fields(text)
	for i := range words {
		words[i] = strings.Trim(words[i], `"'`)
	}
	for i := 0; i < len(words); i++ {
		name, value, inline := strings.Cut(words[i], "=")
		into := map[string]*string{"-url": &url, "--url": &url, "-key": &key, "--key": &key}[name]
		if into == nil {
			if enrollCodeRe.MatchString(words[i]) {
				code = words[i]
			}
			continue
		}
		if !inline && i+1 < len(words) {
			i++
			value = words[i]
		}
		*into = strings.Trim(value, `"'`)
	}
	if code == "" {
		return "", "", "", errors.New("that is not the whole command. Copy all of it again, from \"curl\" to the code at the end")
	}
	return url, key, code, nil
}

// readEntered takes the same out of what the app's three fields hold, which it sends as
// one line of JSON. Somebody who has the command may paste all of it into any of them.
func readEntered(line string) (address, key, code string, err error) {
	var in struct{ Address, Key, Code string }
	json.Unmarshal([]byte(line), &in) // without it all fields are empty
	fields := []*string{&in.Address, &in.Key, &in.Code}
	for _, field := range fields {
		*field = strings.TrimSpace(*field)
		if strings.Contains(*field, "-key") && strings.ContainsAny(*field, " \t") {
			if url, key, code, err := readPasted(*field); err == nil {
				if typed := strings.TrimSpace(in.Code); enrollCodeRe.MatchString(typed) {
					code = typed // a new one, for a command that was left from before
				}
				return url, key, code, nil
			}
		}
	}
	builtin := in.Address == "" && in.Key == "" && builtinURL != ""
	switch {
	case in.Code == "" || !builtin && (in.Address == "" || in.Key == ""):
		return "", "", "", errors.New("enter all three: the address, the key and the code. The Connect page shows them")
	case !builtin && !pinRe.MatchString(in.Key):
		return "", "", "", errors.New("that is not the whole key. Copy it again from the Connect page")
	case !enrollCodeRe.MatchString(in.Code):
		return "", "", "", errors.New("that is not the whole code. Copy it again from the Connect page: it looks like XXXX-XXXX-XXXX-XXXX")
	}
	return in.Address, in.Key, in.Code, nil
}

// conversation is the app at the other end of standard input and output.
type conversation struct {
	out   *json.Encoder
	typed <-chan string
	done  string // what to say at the end, if it is not plain
}

func (c *conversation) say(m appMessage) { c.out.Encode(m) }

func (c *conversation) ask(ctx context.Context, m appMessage) (string, error) {
	c.say(m)
	select {
	case s := <-c.typed:
		return strings.TrimSpace(s), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// step runs one step and says when it starts and ends.
func (c *conversation) step(name string, do func() error) error {
	c.say(appMessage{Step: name, State: "running"})
	if err := do(); err != nil {
		return err
	}
	c.say(appMessage{Step: name, State: "done"})
	return nil
}

// appSetup does what is missing of the setup, like setup, but for the app. With
// connect it also connects a Mac that could do without a control plane.
func appSetup(ctx context.Context, dir config.Dir, connect bool, parts appParts, in io.Reader, out io.Writer) error {
	return converse(ctx, in, out, func(ctx context.Context, c *conversation) error {
		return appSteps(ctx, dir, connect, parts, c)
	})
}

// appSignIn signs in to Claude again, for when a sign-in has expired. The old one stays
// until the new one is there. A runner that is on uses the new one from its next task.
func appSignIn(ctx context.Context, dir config.Dir, parts appParts, in io.Reader, out io.Writer) error {
	return converse(ctx, in, out, func(ctx context.Context, c *conversation) error {
		during, err := waitForSetup(ctx, dir)
		if err != nil {
			return err
		}
		defer during.Close()
		return c.step("signin", func() error { return newSignIn(ctx, dir, parts, c) })
	})
}

// newSignIn has the person sign in, and saves that.
func newSignIn(ctx context.Context, dir config.Dir, parts appParts, c *conversation) error {
	token, err := parts.signIn(ctx, func(address string) { c.say(appMessage{Open: address}) },
		func(ctx context.Context) (string, error) { return c.ask(ctx, appMessage{Ask: "code"}) })
	if err != nil {
		return err
	}
	return dir.SetSecret(runner.ClaudeToken, token)
}

// converse does something with the app at the other end, and says how it ended. It
// stops when its input ends, because then the window was closed.
func converse(ctx context.Context, in io.Reader, out io.Writer, do func(context.Context, *conversation) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	typed := make(chan string)
	go func() {
		defer cancel()
		lines := bufio.NewScanner(in)
		lines.Buffer(nil, 1<<20) // people paste more than the command
		for lines.Scan() {
			select {
			case typed <- lines.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	c := &conversation{out: json.NewEncoder(out), typed: typed}
	err := do(ctx, c)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		c.say(appMessage{Problem: err.Error()})
		return err
	}
	c.say(appMessage{Finished: true, Text: c.done})
	return nil
}

func appSteps(ctx context.Context, dir config.Dir, connect bool, parts appParts, c *conversation) error {
	// What the steps print is only for looking into a fault. It has no secrets.
	log, err := openLog(dir.Path("logs", "setup.log"), maxLog)
	if err != nil {
		return err
	}
	defer log.Close()

	err = c.step("connect", func() error { return appConnect(ctx, dir, connect, c, log) })
	if err != nil {
		return err
	}
	if err := appMachine(ctx, dir, parts, c, log); err != nil {
		return err
	}
	return c.step("background", func() error {
		// The terminal's service goes on by itself now that setup is complete.
		if elsewhere, err := parts.elsewhere(); elsewhere || err != nil {
			return err
		}
		return parts.background(ctx, log)
	})
}

// waitForSetup takes the setup lock, once another setup has ended.
func waitForSetup(ctx context.Context, dir config.Dir) (io.Closer, error) {
	during, err := lockSetup(dir)
	for late := time.Now().Add(setupWait); err != nil; during, err = lockSetup(dir) {
		if time.Now().After(late) {
			return nil, errors.New("another setup is running on this Mac, maybe in Terminal. Wait for it, then try again")
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return during, nil
}

// appMachine does the steps that use microVMs, with the setup lock held.
func appMachine(ctx context.Context, dir config.Dir, parts appParts, c *conversation, log io.Writer) error {
	during, err := waitForSetup(ctx, dir)
	if err != nil {
		return err
	}
	defer during.Close()
	if err := c.step("image", func() error {
		if ok, err := parts.hasImage(ctx); ok || err != nil {
			return err
		}
		return parts.buildImage(ctx, log)
	}); err != nil {
		return err
	}
	if err := c.step("signin", func() error {
		token, err := dir.Secret(runner.ClaudeToken)
		if token != "" || err != nil {
			return err
		}
		return newSignIn(ctx, dir, parts, c)
	}); err != nil {
		return err
	}
	return c.step("checks", func() error { return parts.verify(ctx, log) })
}

// appConnect enrolls this Mac if it needs that, and asks until it worked.
func appConnect(ctx context.Context, dir config.Dir, wanted bool, c *conversation, log io.Writer) error {
	id, err := uplink.Load(dir)
	if err != nil || id != nil {
		return err
	}
	if needs, err := needsRepository(dir); err != nil || !needs && !wanted {
		return err
	}
	for {
		text, err := c.ask(ctx, appMessage{Ask: "connect"})
		if err != nil {
			return err
		}
		done, err := appEnroll(ctx, dir, nil, text, c, log)
		if done || ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			c.say(appMessage{Problem: err.Error()})
		}
	}
}

// appEnroll reports whether this Mac is enrolled now. Without an error, the person
// said no. If it is enrolled already, as old, it leaves that control plane for the new one.
func appEnroll(ctx context.Context, dir config.Dir, old *uplink.Identity, entered string, c *conversation, log io.Writer) (bool, error) {
	url, key, code, err := readEntered(entered)
	if err != nil {
		return false, err
	}
	base, _, warning, err := controlPlane(url, key)
	if err != nil {
		return false, err
	}
	if warning == trustTheMessage {
		warning = "Please go on only if you know this address."
	}
	cfg, err := dir.Load()
	if err != nil {
		return false, err
	}
	allows := "your Claude account. "
	if len(cfg.Repos) > 0 { // allowed on this Mac before, so tasks can use them at once
		allows = "your Claude account, and to work on " + plain(strings.Join(cfg.Repos, ", ")) + " with your GitHub token. "
	}
	leaves := ""
	if old != nil {
		tasks, err := remoteTasks(dir, old.RunnerID)
		if err != nil {
			return false, err
		}
		leaves = "This Mac then leaves " + old.URL + ". "
		if n := len(tasks); n == 1 {
			leaves += "1 task from there that is not finished will be stopped. "
		} else if n > 1 {
			leaves += fmt.Sprintf("%d tasks from there that are not finished will be stopped. ", n)
		}
	}
	// The command line says more. This is for people who want one thing to decide.
	answer, err := c.ask(ctx, appMessage{Ask: "confirm", Text: strings.TrimSpace(
		"Connect this Mac to the Mindstack factory control plane running at " + base + "?\n\n" +
			"This will allow you to run tasks from Mindstack factory on your local machine, with " + allows + leaves + warning)})
	if err != nil || answer != "yes" {
		return false, err
	}
	if old == nil {
		err = enroll(ctx, dir, url, key, code, true, console{out: log})
		return err == nil, err
	}
	_, pin, _, err := controlPlane(url, key)
	if err != nil {
		return false, err
	}
	e, untold, err := uplink.Switch(ctx, dir, base, pin, code, version)
	if err != nil {
		return false, err
	}
	c.done = "This Mac is connected to " + e.URL + " now."
	if e.Awaiting {
		c.done = "This Mac joined " + e.URL + "."
	}
	if untold != nil {
		fmt.Fprintf(log, "%s could not be told that runner %s left: %v\n", old.URL, plain(old.RunnerID), untold)
		c.done += " " + old.URL + " could not be told, so it may still list this Mac."
	}
	return true, nil
}

// appAddress changes where this Mac reaches its control plane. If another control plane
// answers there, that one's key and a code are needed too, as for connecting.
func appAddress(ctx context.Context, dir config.Dir, in io.Reader, out io.Writer) error {
	return converse(ctx, in, out, func(ctx context.Context, c *conversation) error {
		log, err := openLog(dir.Path("logs", "setup.log"), maxLog)
		if err != nil {
			return err
		}
		defer log.Close()
		return c.step("connect", func() error { return changeAddress(ctx, dir, c, log) })
	})
}

func changeAddress(ctx context.Context, dir config.Dir, c *conversation, log io.Writer) error {
	id, err := uplink.Load(dir)
	if err != nil {
		return err
	}
	if id == nil {
		return errors.New("this Mac is not connected yet")
	}
	ask, why := "address", id.URL
	for {
		text, err := c.ask(ctx, appMessage{Ask: ask, Text: why})
		if err != nil {
			return err
		}
		done := false
		if ask == "connect" {
			done, err = appEnroll(ctx, dir, id, text, c, log)
		} else if err = move(ctx, dir, id, text); err == nil {
			moved, err := uplink.Load(dir)
			if err != nil {
				return err
			}
			c.done, done = "This Mac uses "+moved.URL+" now.", true
		} else if errors.Is(err, uplink.ErrOtherControlPlane) {
			ask, err = "connect", nil
			why = "This is another control plane than the one that this Mac is connected to: " + withScheme(text) + ". To change to it, copy its key and a new code from its Connect page."
		}
		if done || ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			c.say(appMessage{Problem: err.Error()})
		}
	}
}

// withScheme completes an address that was typed as people say it.
func withScheme(address string) string {
	if address = strings.TrimSpace(address); !strings.Contains(address, "://") {
		return "https://" + address
	}
	return address
}

// move has this Mac reach its control plane, which id says, at another address.
func move(ctx context.Context, dir config.Dir, id *uplink.Identity, address string) error {
	address = withScheme(address)
	if base, err := uplink.CheckURL(address); err == nil && base == id.URL {
		return errors.New("that is the address that this Mac uses already")
	}
	return uplink.Move(ctx, dir, address)
}

// appStatus says what the app shows when it is opened. exe is the program inside it.
// It looks for the image last, as that installs microsandbox if it is missing.
func appStatus(ctx context.Context, dir config.Dir, exe string, hasImage func(context.Context) (bool, error)) (appState, error) {
	s := appState{Version: version, Running: runnerRunning(dir), Lines: []string{}}
	id, err := uplink.Load(dir)
	if err != nil {
		return s, err
	}
	if s.Enrolled = id != nil; s.Enrolled {
		s.ControlPlane, s.Person, s.RunnerID = id.URL, plain(id.Owner), plain(id.RunnerID)
		s.ApprovalCode = uplink.AwaitingApproval(dir, id)
	}
	token, err := dir.Secret(runner.ClaudeToken)
	if err != nil {
		return s, err
	}
	if s.SignInRefused, err = runner.SignInRefused(dir); err != nil {
		return s, err
	}
	if s.NeedsSetup, err = needsRepository(dir); err != nil {
		return s, err
	}
	if s.NeedsSetup = s.NeedsSetup || token == ""; !s.NeedsSetup {
		image, err := hasImage(ctx)
		if err != nil {
			return s, err
		}
		s.NeedsSetup = !image
	}
	exists, ours, err := service(exe)
	if err != nil {
		return s, err
	}
	s.Background = exists
	if exists {
		s.TurnOn = ours && s.Running && runnerVersion(dir) != version // an update was installed
	} else if _, err := os.Stat(dir.Path("stopped")); errors.Is(err, os.ErrNotExist) {
		s.TurnOn = !s.NeedsSetup // it is on unless the person stopped it
	}
	state, err := runnerState(dir, id, s.Running)
	if err != nil {
		return s, err
	}
	for _, line := range uplink.DescribeLink(dir, id, state, time.Now()) {
		s.Lines = append(s.Lines, plain(line))
	}
	return s, nil
}
