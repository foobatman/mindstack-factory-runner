# Mac app and installer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `.pkg` that installs an app which sets up the runner and keeps it on, without Terminal.

**Architecture:** The app starts `factory-runner app setup` and exchanges lines of JSON with it. All decisions are in Go and tested on Linux; the Swift code only shows and passes on.

**Tech Stack:** Go standard library; SwiftUI in one file, built with `swiftc`; `pkgbuild` and `productbuild`.

**Spec:** docs/superpowers/specs/2026-12-30-mac-app-installer-design.md

## Global Constraints

- No new Go dependency. No port on the host. CI stays Linux only.
- The Claude token is never in a message, a log or an error.
- Text from the guest is untrusted: only an https address on claude.ai or claude.com is opened.
- The terminal binary, its archive name and `install.sh` do not change.
- Apple silicon, macOS 14 or later. App: `/Applications/Factory Runner.app`, `com.mindstack.factory-runner.app`.

## Review Focus

- The pasted text is damaged, has quotes around it, or is only a code: a clear problem, and the question again (Task 2).
- The code for Claude is wrong or old: said so, and "Try again" gives a new address (Task 1).
- The window is closed halfway: the program and its microVM end (Task 2: input ends, context ends).
- The Mac has a runner from the terminal binary already: it is not replaced without a click (Task 2).
- The sign-in output is split anywhere: address and token are still whole (Task 1).

### Task 1: Sign in without a terminal

**Files:** Create `internal/claude/signin.go`, `internal/claude/signin_test.go`; modify `internal/sandbox/sandbox.go`, `internal/sandbox/msb/msb.go`, `internal/isolation/integration_test.go`.

**Interfaces:** Produces `sandbox.ExecSpec.Typed <-chan []byte` (a terminal for the process, and what is typed at it) and
`claude.SignIn(ctx context.Context, vm sandbox.VM, open func(address string), code func(context.Context) (string, error)) (token string, err error)`.

- [ ] Tests with a fake VM that writes in small pieces: `TestSignIn` (address opened once and whole, code typed and then Enter, token returned), `TestSignInRefused` (`OAuth error` gives `ErrCodeRefused`), `TestSignInOpensOnlyClaude` (another host is not opened)
- [ ] Implement, `go test ./internal/claude`, commit
- [ ] Integration test `TestSignInWithoutATerminal`: real Claude Code in the sign-in network gives an address, and a made-up code gives `ErrCodeRefused`

### Task 2: `app setup` and `app status`

**Files:** Create `cmd/factory-runner/app.go`, `cmd/factory-runner/app_test.go`; modify `commands.go`, `main.go` (usage), `check.go` (`verify` writes to an `io.Writer`; sign-in machine shared with `login`), `commands_test.go`.

**Interfaces:** Produces, one JSON object a line on stdout: `{"step":"connect|image|signin|checks|background","state":"running|done"}`, `{"ask":"command|confirm|code","text":"..."}`, `{"open":"https://..."}`, `{"problem":"..."}`, `{"finished":true}`. Each `ask` takes one line on stdin; `confirm` takes `yes` or anything else. `app setup -connect` asks for a command also where one is not needed. `app status` prints one object: `version, running, background, ours, enrolled, restart, missing[], lines[]`.

- [ ] Tests: `TestReadPasted`, `TestAppSetup` (order of steps with stand-ins, enrolled, nothing secret printed), `TestAppSetupAsksAgain`, `TestAppSetupDeclined`, `TestAppSetupEndsWithItsInput`, `TestAppStatus`
- [ ] Implement, `make test`, commit

### Task 3: The app and the package

**Files:** Create `packaging/app/main.swift`, `packaging/app/Info.plist`, `packaging/app/distribution.xml`, `packaging/app/postinstall`, `packaging/app/entitlements.plist`, `packaging/pkg.sh`; modify `Makefile` (`pkg`, and in `check-mac`), `packaging/check.sh`.

- [ ] `make pkg VERSION=...` makes `dist/factory-runner-darwin-arm64.pkg`; `check.sh` expands it and checks the program inside, its version and its signature
- [ ] Build it on a Mac and open it

### Task 4: Release and documents

**Files:** Modify `packaging/release.sh`, `packaging/release_test.go`, `README.md`, `CLAUDE.md`, `docs/releases.md`, `docs/architecture.md`, `docs/tasks.md`.

- [ ] Test first: the release has the `.pkg` and its checksum; then the script, the documents, `make test`, commit
