# Task Containment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Close gaps 3b, 3c and 3e of the design: a task cannot tamper with its next run, a guest file cannot exhaust the Mac's memory, and downloaded software is checked against hashes kept in this repository.

**Architecture:** Three independent fixes in `internal/claude`, `internal/sandbox/msb` and `internal/image`. The first two are proven by integration tests in real microVMs, in CI.

**Tech Stack:** Go, bash, microsandbox 0.8.7.

**Spec:** `docs/superpowers/specs/2026-12-26-runner-connection-security-design.md`, part 3

## Global Constraints

- Never weaken or skip an isolation check. No new site on the list.
- Task volumes made by earlier releases must keep working, conversation included.
- Touch no file that runner PR 8 changes, except `docs/`.
- `make test` and `make build` for every change; `make integration` runs in CI.

## Review Focus

- A volume from an earlier release, with an ordinary `projects` folder: the conversation still resumes. (Task 1)
- A volume where the link was planted before the update: the link does nothing. (Task 1)
- A conversation file of exactly the limit is still copied. (Task 2)
- A fresh install on each supported machine: the pinned hash is that machine's. (Task 3)
- microsandbox is upgraded but its hashes are not: installing fails, with a message that says why. (Task 3)

### Task 1: A task cannot redirect root's folder changes

**Files:** Modify `internal/claude/claude.go` (`PrepareScript`); test `internal/isolation/integration_test.go`

- [ ] **Step 1:** Add to `TestProtectedFiles` the script `mv /task/claude/projects /task/claude/other`, which the factory user must not be able to run. Add `TestPlantedLinkGivesNothing`: root gives `/task/claude` to `factory`, as earlier releases did; `factory` replaces `projects` with a link to `/opt/factory`; `PrepareScript` runs again; then `factory` cannot append to `/opt/factory/guest.py`, `projects` is a folder that `factory` can write, and `/opt/factory` belongs to root.
- [ ] **Step 2:** Run in CI. Expected: both fail because the factory user can do it.
- [ ] **Step 3:** In `PrepareScript`: `/task/claude` belongs to root with mode 755, a `projects` that is a link is removed before `mkdir`, and `chown` becomes `chown -h`.
- [ ] **Step 4:** Run in CI. Expected: both pass, and so does `TestAskAndResumeInNewMachine`.

### Task 2: Reading a guest file stops at the limit

**Files:** Modify `internal/sandbox/msb/msb.go` (`(*vm).ReadFile`, signature unchanged); test `internal/isolation/integration_test.go`

- [ ] **Step 1:** Add `TestReadFileLimit`: a 2 MiB file reads back whole with a limit of exactly its size; one byte less is refused; a link to `/proc/cpuinfo`, whose size is reported as 0, is refused with a limit of 64; a link to `/dev/zero` is refused.
- [ ] **Step 2:** Run in CI. Expected: the `/proc/cpuinfo` case fails, "read N bytes past a limit of 64". The test stops there, so that `/dev/zero` is never read without a limit.
- [ ] **Step 3:** Refuse anything but a regular file, then read with `FS().ReadStream` and stop once more than `max` bytes have come.
- [ ] **Step 4:** Run in CI. Expected: pass.

### Task 3: Downloads are checked against hashes in the repository

**Files:** Create `internal/sandbox/msb/runtime.go`, `internal/sandbox/msb/runtime_test.go`; modify `msb.go` (`Setup`), `internal/image/provision.sh`, `CLAUDE.md`

**Interfaces:** Produces `func runtimeOptions(goos, goarch string) (m.InstallOptions, error)`

- [ ] **Step 1:** Add `TestRuntimeOptions`: `darwin/arm64`, `linux/arm64` and `linux/amd64` each give `Version` and their own SHA-256 below; `darwin/amd64` gives an error.
- [ ] **Step 2:** `go test ./internal/sandbox/msb`. Expected: FAIL, `undefined: runtimeOptions`.
- [ ] **Step 3:** Implement it and use it in `Setup`. Hashes of the 0.8.7 archives, computed from the downloads and equal to the release's own checksum file:
  - `darwin/arm64` `1956b5435c507b37953a03042d4ef9b82a9874a7016432a893552cd927f8a37f`
  - `linux/arm64` `32df073f60645ba4be28b10beac30b47b6ea2d1511d42064efc9a49cdf7ead6d`
  - `linux/amd64` `7a7b6914f58bc0806585b128ce99b26088b2572a42be87531ef4424281b42572`
- [ ] **Step 4:** In `provision.sh`, check Node against its hash in the script instead of the server's checksum file:
  - `arm64` `1bf1eb9ee63ffc4e5d324c0b9b62cf4a289f44332dfef9607cea1a0d9596ba6f`
  - `x64` `9aa8e9d2298ab68c600bd6fb86a6c13bce11a4eca1ba9b39d79fa021755d7c37`
- [ ] **Step 5:** `make test build`. Expected: pass. CI then installs the runtime and builds the image from nothing, with the hashes.

## Closing

- [ ] Update `docs/architecture.md`, `CLAUDE.md` (pinned versions) and the design's status.
