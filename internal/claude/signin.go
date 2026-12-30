package claude

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
)

// ErrCodeRefused means that Claude did not take the code that was pasted.
var ErrCodeRefused = errors.New("Claude did not accept that code. Codes work once and not for long: sign in again to get a new one")

const (
	// addressWait is how long Claude Code may take to print the address, and later to
	// take the code.
	addressWait = 2 * time.Minute
	// enterAfter separates the code from the Enter key. In one piece, Claude Code
	// takes both for pasted text and does not go on.
	enterAfter = 500 * time.Millisecond
	// screenKept is how much of the output is looked at. It must hold one screen.
	screenKept = 64 << 10
)

var (
	// The character after it shows that the address is whole.
	addressRe = regexp.MustCompile(`([a-z]+://[^\s\x07\x1b]+)[\s\x07\x1b]`)
	tokenRe   = regexp.MustCompile(`sk-ant-oat01-[A-Za-z0-9_-]{20,}`)
	escapeRe  = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\s+`)
)

// screen is the end of what a process printed.
type screen struct {
	mu      sync.Mutex
	b       []byte
	changed chan struct{}
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b = append(s.b, p...)
	s.b = s.b[max(0, len(s.b)-screenKept):]
	select {
	case s.changed <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (s *screen) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.b)
}

func (s *screen) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b = nil
}

// SignIn runs Claude Code's own setup-token in a microVM made for that, without a
// terminal on this side. It calls open with the address to sign in at, then code
// for what the person got there, and returns the token.
//
// Errors never quote the output, which may hold the token.
func SignIn(ctx context.Context, vm sandbox.VM, open func(address string), code func(context.Context) (string, error)) (string, error) {
	if err := PrepareSignIn(ctx, vm); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &screen{changed: make(chan struct{}, 1)}
	typed := make(chan []byte)
	type result struct {
		code int
		err  error
	}
	ended := make(chan result, 1)
	go func() {
		// A wide terminal, so that neither the address nor the token is broken into lines.
		c, err := vm.Exec(ctx, sandbox.ExecSpec{User: User, Env: SignInEnv(), Stdout: out, Typed: typed,
			Argv: []string{"/bin/bash", "-c", "stty rows 50 cols 4000 && exec claude setup-token"}})
		ended <- result{c, err}
	}()
	failed := func(r result) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("claude setup-token failed: exit %d %v", r.code, r.err)
	}

	late := time.After(addressWait)
	for address := ""; address == ""; {
		select {
		case <-out.changed:
			if m := addressRe.FindStringSubmatch(out.text()); m != nil {
				if address = m[1]; !signInAddress(address) {
					return "", errors.New("Claude Code printed an address that is not Claude's, so it was not opened")
				}
				open(address)
			}
		case r := <-ended:
			return "", failed(r)
		case <-late:
			return "", errors.New("Claude Code did not say where to sign in. Check the internet connection and try again")
		}
	}

	pasted, err := code(ctx)
	if err != nil {
		return "", err
	}
	out.clear()
	for _, keys := range []string{strings.TrimSpace(pasted), "\r"} {
		select {
		case typed <- []byte(keys):
		case r := <-ended:
			return "", failed(r)
		}
		time.Sleep(enterAfter)
	}
	late = time.After(addressWait)
	for {
		select {
		case <-late:
			return "", errors.New("Claude did not answer after the code. Check the internet connection and try again")
		case <-out.changed:
			if strings.Contains(escapeRe.ReplaceAllString(out.text(), " "), "OAuth error") {
				return "", ErrCodeRefused
			}
		case r := <-ended:
			if r.err != nil || r.code != 0 {
				return "", failed(r)
			}
			token := tokenRe.FindString(out.text())
			if token == "" {
				return "", errors.New("Claude Code signed in but printed no token")
			}
			return token, nil
		}
	}
}

// signInAddress says whether an address may be opened on the Mac.
func signInAddress(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.User == nil && (u.Host == "claude.ai" || u.Host == "claude.com")
}

// PrepareSignIn makes the settings folder that setup-token needs.
func PrepareSignIn(ctx context.Context, vm sandbox.VM) error {
	code, err := vm.Exec(ctx, sandbox.ExecSpec{User: "root", Argv: []string{"/bin/bash", "-c",
		"mkdir -p " + ConfigDir + " && chown factory:factory " + ConfigDir}})
	if err != nil || code != 0 {
		return fmt.Errorf("prepare: exit %d %v", code, err)
	}
	return nil
}

// SignInEnv is the environment of setup-token.
func SignInEnv() map[string]string {
	env := Env("")
	delete(env, "CLAUDE_CODE_OAUTH_TOKEN")
	env["TERM"] = "xterm-256color"
	return env
}
