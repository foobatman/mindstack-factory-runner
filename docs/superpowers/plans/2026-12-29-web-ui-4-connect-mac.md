# Web UI 4: Connect a Mac Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A signed-in person connects and approves their own Mac from the page.

**Architecture:** Web calls over the existing `EnrollCode`, `PendingRunner` and `ApproveRunner`.

**Tech Stack:** Go standard library, Postgres (pgx), plain HTML, CSS and JavaScript.

**Spec:** `docs/superpowers/specs/2026-12-29-web-ui-design.md` (runner repository)

## Global Constraints

- Control plane only. The page never shows, sends or logs the fingerprint of a waiting Mac: the owner types it.
- A person approves only a Mac enrolled with their own code. Five wrong fingerprints in 15 minutes stop further tries.
- Needs runner #16 and control plane #7 merged: they add the one line that installs, connects and starts a runner. Use the control plane's own text for it, never a second copy.
- Approving a second Mac replaces the first; the page says so, and how many tasks stop, before the last click.

## Review Focus

- Another person's correct fingerprint is answered exactly like a wrong one.
- A fingerprint typed without spaces or in capitals is accepted.
- The code expires while the page is open: it says so and offers a new one.
- Asking for a new code cancels the earlier one, and the page shows only the new command.
- Runner port on loopback: the page warns that only this Mac can connect.

### Task 1: API

**Files:** Create `internal/web/mac.go`, `mac_test.go`.
**Produces:** `POST /api/mac/code -> {install, command, expires, local_only, replaces:{name,tasks}|null}`; `POST /api/mac/check {fingerprint} -> {name, version, replaces}`; `POST /api/mac/approve {fingerprint}`.

- [ ] Tests: `TestApproveOwnMac`, `TestCannotApproveAnothers`, `TestFingerprintTriesAreLimited`, `TestNoResponseHoldsAFingerprint`.
- [ ] Implement; `install` is the one line for a Mac without the runner, `command` the `factory runner enroll` line for one that has it. Build both with the code and quoting of `enroll-code` (move `installer` and `shellWord` to `internal/store` or a small shared package). `make test`. Commit.

### Task 2: Page and docs

- [ ] Screen 2: the one line with a copy button, "Already have Mindstack on this Mac?" which shows the shorter command, then a field "Type the code your Mac shows" and "Approve this Mac".
- [ ] `docs/enrolling.md`, `docs/security.md` (approval by the signed-in owner, what a stolen password now allows), `CLAUDE.md` unchanged rule. `make test`. Commit.
