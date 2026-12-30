package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/image"
	"github.com/foobatman/mindstack-factory-runner/internal/isolation"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox"
	"github.com/foobatman/mindstack-factory-runner/internal/sandbox/msb"
)

// signInMachine boots the microVM in which people sign in to Claude.
func signInMachine(ctx context.Context, dir config.Dir) (*msb.Provider, sandbox.VM, error) {
	p, err := msb.Setup(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	if !p.HasImage(ctx) {
		return nil, nil, errors.New("build the image first: factory runner image build")
	}
	network, err := sandbox.NetworkFor("login")
	if err != nil {
		return nil, nil, err
	}
	vm, err := p.Create(ctx, sandbox.Spec{Name: "mf-login", CPUs: 2, MemoryMiB: 2048, Network: network})
	return p, vm, err
}

// login runs Claude Code's own setup-token command inside a microVM, then
// stores the token the developer pastes back. It stays on this Mac.
func login(ctx context.Context, dir config.Dir) error {
	p, vm, err := signInMachine(ctx, dir)
	if err != nil {
		return err
	}
	defer vm.Stop(context.Background())
	if err := claude.PrepareSignIn(ctx, vm); err != nil {
		return err
	}
	fmt.Println("Open the address it prints in your browser, then paste the code back.")
	code, err := p.Attach(ctx, vm, claude.User, claude.SignInEnv(), "claude", "setup-token")
	if err != nil || code != 0 {
		return fmt.Errorf("claude setup-token failed: exit %d %v", code, err)
	}
	return saveSecret(dir, runner.ClaudeToken, "\nPaste the token it printed")
}

// verify runs the isolation checks in a microVM configured like a task's.
// private is a repository that only its saved GitHub token can read, or empty.
func verify(ctx context.Context, dir config.Dir, private string, out io.Writer) error {
	p, err := msb.Setup(ctx, dir)
	if err != nil {
		return err
	}
	if !p.HasImage(ctx) {
		return errors.New("build the image first: factory runner image build")
	}
	github, err := runner.TokenFor(dir, private)
	if err != nil {
		return err
	}
	if github == "" {
		private = ""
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
	failed := 0
	for _, c := range isolation.Checks(canary, github != "", private) {
		if err := isolation.Run(ctx, vm, c); err != nil {
			failed++
			fmt.Fprintf(out, "FAIL %s\n%s\n", c.Name, plain(err.Error()))
			continue
		}
		fmt.Fprintln(out, "PASS", c.Name)
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed: do not give tasks to this Mac until they pass", failed)
	}
	fmt.Fprintln(out, "all checks passed")
	return nil
}

// doctor reports what this Mac still needs before it can run tasks. It boots nothing.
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
	disk, err := dir.FreeDiskMiB()
	say(err == nil && disk >= config.DiskReserveMiB, "disk", fmt.Sprintf("%d MiB free, tasks need %d", disk, config.DiskReserveMiB))
	cfg, err := dir.Load()
	say(err == nil, "task slots", fmt.Sprint(cfg.Slots(total, runtime.NumCPU())))
	say(len(cfg.Repos) > 0, "approved repos", strings.Join(cfg.Repos, ", "))
	token, _ := dir.Secret(runner.ClaudeToken)
	say(token != "", "Claude sign-in", "")
	if err := warnShared(dir, os.Stdout); err != nil {
		say(false, "GitHub tokens", err.Error())
	}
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
