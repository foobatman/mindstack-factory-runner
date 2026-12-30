package claude

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
)

const madeUpToken = "sk-ant-oat01-Made_Up-0123456789abcdefghijklmnopqrstuvwxyz"

// terminalVM stands in for "claude setup-token": it prints, waits for a code and
// Enter, and prints again, a few bytes at a time.
type terminalVM struct {
	sandbox.VM
	before, after string
	exit          int
	typed         string
	argv          string
}

func (v *terminalVM) Exec(ctx context.Context, e sandbox.ExecSpec) (int, error) {
	if e.Typed == nil {
		return 0, nil // preparing the machine
	}
	v.argv = strings.Join(e.Argv, " ")
	print := func(s string) {
		for len(s) > 0 {
			n := min(3, len(s))
			e.Stdout.Write([]byte(s[:n]))
			s = s[n:]
		}
	}
	print(v.before)
	for !strings.HasSuffix(v.typed, "\r") {
		select {
		case b := <-e.Typed:
			v.typed += string(b)
		case <-ctx.Done():
			return -1, ctx.Err()
		}
	}
	print(v.after)
	if v.exit < 0 { // it offers to try again, and waits
		<-ctx.Done()
		return -1, ctx.Err()
	}
	return v.exit, nil
}

func asked(address string) string {
	return "\x1b[2GPaste\r\n\x1b]8;id=1;" + address + "\x07\x1b[38;5;248m" + address + "\x1b[39m\x1b]8;;\x07\r\n\x1b[2GPaste\x1b[8Gcode\r\n"
}

func signIn(t *testing.T, vm *terminalVM) (token string, opened []string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	token, err = SignIn(ctx, vm, func(a string) { opened = append(opened, a) },
		func(context.Context) (string, error) { return " code#state\n", nil })
	return token, opened, err
}

func TestSignIn(t *testing.T) {
	const address = "https://claude.ai/oauth/authorize?code=true&client_id=a-b&state=x_y"
	vm := &terminalVM{before: asked(address), after: "\x1b[2GYour token:\r\n\x1b[33m" + madeUpToken + "\x1b[39m\r\n"}
	token, opened, err := signIn(t, vm)
	if err != nil || token != madeUpToken {
		t.Errorf("%q %v", token, err)
	}
	if len(opened) != 1 || opened[0] != address {
		t.Errorf("opened %q", opened)
	}
	if vm.typed != "code#state\r" {
		t.Errorf("typed %q", vm.typed)
	}
	if !strings.Contains(vm.argv, "claude setup-token") {
		t.Errorf("ran %s", vm.argv)
	}
}

func TestSignInRefused(t *testing.T) {
	vm := &terminalVM{before: asked("https://claude.ai/x"), after: "\x1b[4GOAuth\x1b[10Gerror: That code wasn't accepted.", exit: -1}
	start := time.Now()
	if token, _, err := signIn(t, vm); !errors.Is(err, ErrCodeRefused) || token != "" {
		t.Errorf("%q %v", token, err)
	}
	if time.Since(start) > 4*time.Second {
		t.Error("waited for more after the refusal")
	}
}

// What the guest prints is untrusted, and the address is opened on the Mac.
func TestSignInOpensOnlyClaude(t *testing.T) {
	for _, address := range []string{"https://evil.example/claude.ai", "http://claude.ai/x", "https://claude.ai.evil.example/x",
		"https://claude.ai@evil.example/x", "https://claude.ai:8443/x", "file:///etc/passwd"} {
		_, opened, err := signIn(t, &terminalVM{before: asked(address), after: "bye", exit: 1})
		if len(opened) != 0 || err == nil {
			t.Errorf("%s: opened %q, %v", address, opened, err)
		}
	}
}

func TestSignInNeverRepeatsWhatItRead(t *testing.T) {
	for name, vm := range map[string]*terminalVM{
		"no token":  {before: asked("https://claude.ai/x"), after: "something else"},
		"it failed": {before: asked("https://claude.ai/x"), after: madeUpToken + "\r\n", exit: 1},
	} {
		token, _, err := signIn(t, vm)
		if err == nil || token != "" || strings.Contains(err.Error(), "something") || strings.Contains(err.Error(), "sk-ant") {
			t.Errorf("%s: %q %v", name, token, err)
		}
	}
}
