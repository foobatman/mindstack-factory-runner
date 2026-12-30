# Web UI 2: No Code Project and Web Search Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A task needs no repository, Claude can search the web, and the page lists the Mac's repositories.

**Architecture:** `start` may leave `repo` and `branch` empty; the runner then adds no token and no GitHub hosts. Sync reports the approved repositories.

**Tech Stack:** Go standard library, Postgres (pgx), plain HTML, CSS and JavaScript.

**Spec:** `docs/superpowers/specs/2026-12-29-web-ui-design.md` (runner repository)

## Global Constraints

- Runner repository first (`make test`; `make integration` and `factory runner image build` on a Mac or KVM Linux, as `internal/claude`, `sandbox` and `image` change), then the control plane moves to that runner version.
- `repo` and `branch` are both set or both empty. With none: `network_profile` empty, no GitHub token, hosts `api.anthropic.com` and `platform.claude.com` only.
- A runner from before this change refuses such a task with `refused_command`; the person is told to update the Mac.
- `SyncRequest.Repos`: at most 200, each `ValidRepo`; the control plane drops the rest.

**Changed while building (30 December):** the database is at version 9 already, so this is
version 10. The words for Claude are in the first prompt and not in `instructions.md`, so no
Mac has to build its image again. The page is the Next.js UI (`mindstack-factory-ui`) now.

## Review Focus

- A follow-up that names a project inside a task without one: Claude says it cannot reach it; nothing gets a token.
- `repo` set with `branch` empty, or the reverse, is refused on both sides.
- Removing a repository on the Mac takes it off the page's list by the next sync.
- A retry of a no-project task after a lost conversation still has no repository lines in its prompt.
- An old task row and an old Mac keep working after the upgrade.

### Task 1: Protocol

**Files:** Modify `protocol/protocol.go`, `protocol/api.go`, tests.
**Produces:** `Command.Validate` accepts `start` with `Repo == "" && Branch == "" && Profile == ""`; `SyncRequest.Repos []string` (`json:"repos,omitempty"`).

- [ ] Tests in `protocol_test.go`: "start with no repo" valid; "repo without branch", "branch without repo", "profile without repo" invalid.
- [ ] `go test ./protocol` fails, implement, passes. Commit.

### Task 2: Runner without a repository

**Files:** Modify `internal/sandbox/network.go`, `internal/runner/manager.go` (`startLocked`), `execute.go`, `internal/claude/claude.go`, `internal/image/instructions.md`, `internal/uplink/link.go`, `cmd/factory-runner` (task list shows "no project").
**Produces:** `sandbox.ChatNetwork() sandbox.Network`; `claude.FirstPrompt("", "", text, ctx)` returns `Prompt(text, ctx)`; `Tasks.Report` also returns the approved repositories.

- [ ] Tests: `TestNoRepoTaskGetsNoToken` (fake provider records `Spec`: empty `GitHubToken`, two hosts), `TestNoRepoNeedsNoApproval`, `TestFirstPromptWithoutRepo`, `TestSyncReportsRepos`.
- [ ] Implement. `instructions.md`: "If the request names no repository there is none: work in /task/work/repo, do not clone or push."
- [ ] New isolation check in `internal/isolation`: a machine with `ChatNetwork` gets `403 network_policy_denied` from `github.com`.
- [ ] `make test`, `make integration`. Commit.

### Task 3: Web search

**Files:** Modify `internal/claude/claude.go`, `claude_test.go`.

- [ ] Test: `allowedTools` holds `WebSearch`; a `WebSearch` call's event detail is its `query`.
- [ ] Add it to `allowedTools` and `detailField["WebSearch"] = "query"`.
- [ ] By hand on a Mac: a task "What is the latest Go release? Search the web." uses WebSearch and answers. If Claude Code cannot search with the subscription sign-in in `-p` mode, stop and tell the owner.
- [ ] Commit.

### Task 4: Control plane

**Files:** Modify `schema.sql` (`runners.repos text[] NOT NULL DEFAULT '{}'`, version 9, `testdata/schema-v8.sql`), `store/tasks.go` (`Enqueue` with empty repo: no branch), `store/queue.go`, `internal/web`, `cmd/.../tasks.go`, `go.mod`.
**Produces:** `GET /api/me` gains `mac.repos`; `task start -user <name> "<what to do>"` without a repository.

- [ ] Tests: `TestTaskWithoutRepo` (claim sends a valid `start` with no repo or branch), `TestSyncRepos` (kept, capped at 200, invalid dropped), `TestOldMacRefusesNoRepo` (ack `refused_command` fails the task with a note that says to update the Mac).
- [ ] Implement; the page's project picker lists `mac.repos` with "No code project" first and remembers the last choice in `localStorage`.
- [ ] `make test`; `docs/security.md` (both cases of network and token, web search and what it can carry out, the repository list leaving the Mac). Commit.
