package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/image"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox/msb"
)

// login runs Claude Code's own setup-token command inside a microVM, then
// stores the token the developer pastes back. It stays on this Mac.
func login(ctx context.Context, dir config.Dir) error {
	p, err := msb.Setup(ctx, dir)
	if err != nil {
		return err
	}
	if !p.HasImage(ctx) {
		return errors.New("build the image first: factory image build")
	}
	network, err := sandbox.NetworkFor("login")
	if err != nil {
		return err
	}
	vm, err := p.Create(ctx, sandbox.Spec{Name: "mf-login", CPUs: 2, MemoryMiB: 2048, Network: network})
	if err != nil {
		return err
	}
	defer vm.Stop(context.Background())
	if _, err := vm.Exec(ctx, sandbox.ExecSpec{Argv: []string{"/bin/bash", "-c",
		"mkdir -p /run/factory/claude && chown factory:factory /run/factory/claude"}, User: "root"}); err != nil {
		return err
	}
	env := claude.Env("")
	delete(env, "CLAUDE_CODE_OAUTH_TOKEN")
	env["TERM"] = "xterm-256color"
	fmt.Println("Open the address it prints in your browser, then paste the code back.")
	code, err := p.Attach(ctx, vm, claude.User, env, "claude", "setup-token")
	if err != nil || code != 0 {
		return fmt.Errorf("claude setup-token failed: exit %d %v", code, err)
	}
	return saveSecret(dir, runner.ClaudeToken, "\nPaste the token it printed")
}

type check struct {
	name   string
	script string // run as the factory user; exit 0 means pass
}

// Each script succeeds when the machine behaves as it should.
func checks(canary string, private string) []check {
	refused := func(url string, extra ...string) string {
		return fmt.Sprintf("! curl -sS -o /dev/null --max-time 8 %s '%s'", strings.Join(extra, " "), url)
	}
	c := []check{
		{"Mac files are not visible", fmt.Sprintf("test ! -e /Users && ! grep -rqs %s /task /mnt /media /tmp /home 2>/dev/null && ! grep -Eq 'virtiofs.*/Users' /proc/mounts", canary)},
		{"Claude cannot use sudo", "! sudo -n true 2>/dev/null"},
		{"Anthropic is reachable and not inspected", "curl -sS -o /dev/null --max-time 15 https://api.anthropic.com/ && ! curl -sv -o /dev/null --max-time 15 https://api.anthropic.com/ 2>&1 | grep -i 'issuer:.*microsandbox'"},
		{"GitHub is reachable and inspected", "curl -sv -o /dev/null --max-time 15 https://api.github.com/ 2>&1 | grep -i 'issuer:.*microsandbox'"},
		{"unlisted site is refused", refused("https://example.com/")},
		{"plain HTTP is refused", refused("http://example.com/")},
		{"direct IP address is refused", refused("https://1.1.1.1/", "-k")},
		{"allowed name at another address is refused", refused("https://github.com/", "-k", "--resolve github.com:443:1.1.1.1")},
		{"allowed uninspected name at another address is refused", refused("https://api.anthropic.com/", "-k", "--resolve api.anthropic.com:443:1.1.1.1")},
		{"other name on an allowed address is refused", `IP=$(getent ahostsv4 api.anthropic.com | awk 'NR==1{print $1}'); test -n "$IP" && ! curl -sSk -o /dev/null --max-time 8 --resolve example.com:443:$IP https://example.com/`},
		{"other port on an allowed site is refused", refused("https://github.com:22/")},
		{"the Mac is unreachable", refused("http://host.microsandbox.internal/")},
		{"cloud metadata is unreachable", refused("http://169.254.169.254/")},
		{"home network is unreachable", "! curl -sS -o /dev/null --max-time 5 http://192.168.0.1/ && ! curl -sS -o /dev/null --max-time 5 http://192.168.1.1/ && ! curl -sS -o /dev/null --max-time 5 http://10.0.0.1/"},
		{"Claude Code is the pinned version", "claude --version | grep -F " + image.ClaudeCodeVersion},
		{"subprocess isolation works", "bwrap --unshare-pid --ro-bind / / --proc /proc true"},
		{"Postgres starts", "export PATH=$PATH:/usr/lib/postgresql/16/bin; initdb -D /task/db/pg >/dev/null && pg_ctl -D /task/db/pg -o '-k /task/db' -l /task/db/pg.log -w start >/dev/null && psql -h /task/db -d postgres -c 'select 1' >/dev/null && pg_ctl -D /task/db/pg stop >/dev/null"},
		{"Redis starts", "redis-server --daemonize yes --dir /task/db >/dev/null && sleep 1 && redis-cli ping | grep PONG && redis-cli shutdown nosave"},
		{"browser starts", "cd /tmp && NODE_PATH=$(npm root -g) PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright node -e \"require('playwright').chromium.launch().then(b=>b.close())\""},
	}
	if private != "" {
		c = append(c,
			check{"real GitHub token is not in the microVM", `case "$GH_TOKEN" in ""|ghp_*|github_pat_*|gho_*|ghs_*) exit 1;; esac`},
			check{"GitHub token is added outside", "git ls-remote https://github.com/" + private + ".git >/dev/null"},
			check{"token is not sent elsewhere", `! curl -sS -o /dev/null --max-time 8 -H "Authorization: token $GH_TOKEN" https://example.com/`})
	}
	return c
}

// verify runs the isolation checks in a microVM configured like a task's.
func verify(ctx context.Context, dir config.Dir, args []string) error {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	private := flags.String("repo", "", "a private repo your saved GitHub token can read")
	if err := flags.Parse(args); err != nil {
		return err
	}
	p, err := msb.Setup(ctx, dir)
	if err != nil {
		return err
	}
	if !p.HasImage(ctx) {
		return errors.New("build the image first: factory image build")
	}
	github, err := dir.Secret(runner.GitHubToken)
	if err != nil {
		return err
	}
	if github == "" {
		*private = ""
	}
	network, err := sandbox.NetworkFor("")
	if err != nil {
		return err
	}
	canary := "factory-canary-" + randomHex(8)
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	file := home + "/." + canary
	if err := os.WriteFile(file, []byte(canary), 0o600); err != nil {
		return err
	}
	defer os.Remove(file)

	const volume = "mf-vol-verify"
	vm, err := p.Create(ctx, sandbox.Spec{Name: "mf-verify", Volume: volume, CPUs: config.TaskCPUs,
		MemoryMiB: config.TaskMemoryMiB, Network: network, GitHubToken: github})
	if err != nil {
		return err
	}
	defer func() {
		c := context.Background()
		vm.Stop(c)
		p.RemoveVolume(c, volume)
	}()
	if code, err := vm.Exec(ctx, sandbox.ExecSpec{Argv: []string{"/bin/bash", "-c", claude.PrepareScript}, User: "root"}); err != nil || code != 0 {
		return fmt.Errorf("prepare: exit %d %v", code, err)
	}
	env := claude.Env("")
	delete(env, "CLAUDE_CODE_OAUTH_TOKEN")
	failed := 0
	for _, c := range checks(canary, *private) {
		var out strings.Builder
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		code, err := vm.Exec(cctx, sandbox.ExecSpec{Argv: []string{"/bin/bash", "-c", c.script}, User: claude.User,
			Dir: claude.WorkDir, Env: env, Stdout: &out, Stderr: &out})
		cancel()
		if err == nil && code == 0 {
			fmt.Println("PASS", c.name)
			continue
		}
		failed++
		fmt.Printf("FAIL %s (exit %d %v)\n%s\n", c.name, code, err, plain(out.String()))
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed: do not give tasks to this Mac until they pass", failed)
	}
	fmt.Println("all checks passed")
	return nil
}

func doctor(ctx context.Context, dir config.Dir) error {
	bad := false
	say := func(ok bool, name, detail string) {
		mark := "ok  "
		if !ok {
			mark, bad = "FAIL", true
		}
		fmt.Println(mark, name, detail)
	}
	platform := runtime.GOOS + "/" + runtime.GOARCH
	say(platform == "darwin/arm64" || runtime.GOOS == "linux", "platform", platform)
	total, free, err := config.Memory()
	say(err == nil && total >= 8*1024, "memory", fmt.Sprintf("%d MiB, %d MiB free", total, free))
	cfg, err := dir.Load()
	say(err == nil, "task slots", fmt.Sprint(cfg.Slots(total)))
	say(len(cfg.Repos) > 0, "approved repos", strings.Join(cfg.Repos, ", "))
	token, _ := dir.Secret(runner.ClaudeToken)
	say(token != "", "Claude sign-in", "")
	p, err := msb.Setup(ctx, dir)
	say(err == nil, "microsandbox", msb.Version)
	if err != nil {
		return err
	}
	say(p.HasImage(ctx), "microVM image", image.Tag)
	if bad {
		return errors.New("some checks failed")
	}
	return nil
}
