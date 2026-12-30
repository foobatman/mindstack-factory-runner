# One-Command Install Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A person runs one line and has a connected runner in the background; each part has one released version.

**Architecture:** A new repository holds the launcher, the installer and the tap. The runner gains setup with enrollment, a LaunchAgent and an update command. The control plane prints the install line.

**Tech Stack:** POSIX sh, Go standard library, launchd, Homebrew.

**Spec:** `docs/superpowers/specs/2026-12-29-one-command-install-design.md`

## Global Constraints
- No administrator password and no Homebrew for the runner.
- Release files: `factory-runner-<os>-<arch>.tar.gz` and `factory-control-plane-<os>-<arch>.tar.gz`, for darwin-arm64, linux-amd64 and linux-arm64, and `SHA256SUMS`. No version in the names, so `releases/latest/download/` works.
- LaunchAgent label `com.mindstack.factory-runner`; 90 seconds to stop.
- Publishing asks the developer first.

## Review Focus
1. `curl | sh`: standard input is the script, so setup must read the terminal. (Task 2)
2. A download that fails or is damaged: nothing installed is changed. (Task 2)
3. `~/.local/bin/factory-runner` is a developer's link to a build: refuse, do not replace. (Task 2)
4. Setup again with a used or expired code on an enrolled Mac: goes on, sends no code. (Task 1)
5. An enrolled Mac without repositories: the background runner starts. (Task 1)

### Task 1: Setup, background and update (runner)
**Files:** `cmd/factory-runner/{service,commands,main,enroll}.go`, new `background.go`, tests beside them

**Produces:** `factory runner setup [-url URL -key KEY] [-yes] [code]`, `background on|off`, `update`; `missing(...)` without the repository step on an enrolled Mac; `connectFirst(ctx, dir, address, key, code, yes, c) error`; `agentPlist(exe, home, log string) string`

- [ ] Tests: `TestSetupSkipsTheCodeOnceEnrolled` (same address: nothing sent; another address: error naming `unenroll`), `TestRepositoriesAreNotMissingOnceEnrolled`, `TestAgentPlist` (escapes `&` and `<`, has `start`, `-wait`, 90)
- [ ] Implement; `make test build`; commit

### Task 2: New repository (`homebrew-factory`)
**Files:** `factory`, `install.sh`, `Formula/factory.rb`, `README.md`, `LICENSE`, `CLAUDE.md`, `Makefile`, `test.sh`, `.github/workflows/test.yml`

**Produces:** `factory version`; `install.sh [setup arguments]`, with `FACTORY_BASE_URL` for tests

- [ ] Tests in `test.sh`, against local files: the launcher's cases from the runner's `TestFactoryCommand` and `version`; install, install again, damaged download, missing file, a link in the way, not a Mac, `PATH` line added once
- [ ] Implement; `make test`; create the public repository and push

### Task 3: One release (runner)
**Files:** `Makefile`, `packaging/`, `docs/homebrew.md` → `docs/releases.md`, `README.md`, `CLAUDE.md`

- [ ] Remove `packaging/{factory,promote.sh,homebrew/}`, `promote.yml`; `release.sh` makes a normal release with the two files
- [ ] `TestRelease` without the tap cases, and `--latest` instead of `--prerelease`; `make check-mac`; pull request

### Task 4: Control plane
**Files:** `cmd/factory-control-plane/main.go` (`enrollCode`), pull request 7, docs

- [ ] `enroll-code` prints the install line, then the `enroll` line for a Mac that has the runner; test both
- [ ] Cut pull request 7 to one package and no promotion; `publish.sh` writes to the new tap; `docs/security.md`

### Task 5: Releases and a full check (asks first)
- [ ] Publish runner and control plane; old tap README points to the new one
- [ ] Install on a fresh account against the local control plane; update; restart; run a task
