# Task Events Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One structured event stream per task, shared by runner, control plane and both `watch` commands.

**Architecture:** `protocol.Event` gains fields and types; `protocol/eventlog` prints it. The runner emits finer events. The control plane numbers every event of a task in one stream and adds its own in the transaction that makes the change.

**Tech Stack:** Go standard library, Postgres 16 (pgx).

**Spec:** `docs/superpowers/specs/2026-12-29-task-events-design.md`

## Global Constraints
- Event format version `v` = 2; protocol number stays 1; `progress` from old runners is still accepted.
- Tool detail: one line, redacted before it is cut, at most 200 bytes. Tool output is never sent.
- A turn reports at most 2,000 events of what Claude does (`maxProgress`).
- Everything from the guest is untrusted. The control plane never believes `source` or `seq`.
- Raw output stays on the Mac.
- Both `docs/` and the control plane's `docs/security.md` change with the behaviour.

## Review Focus
1. A secret across the 200 byte or 8,000 byte cut: masked before cutting.
2. A runner that sends `approved` or another control plane type: must not show as one.
3. Text with line breaks that imitate an event line: indented.
4. A database from schema 5 or 6 with events: order kept, new events come after.
5. Two events of one task saved at once (operator and runner): distinct `seq`, none skipped by a reader.

---

### Task 1: Format and printer (runner repository)
**Files:** Modify `protocol/event.go`; create `protocol/event_test.go`, `protocol/eventlog/eventlog.go`, `protocol/eventlog/eventlog_test.go`

**Produces:** `protocol.EventVersion`, `Source`, `Code`, `Tool{Name, Detail}`, `ValidPullRequest(url, repo string) bool`, `(EventType).FromRunner() bool`; `eventlog.Printer{Out io.Writer, JSON bool, FromRunner func(string) string}` with `Print(protocol.Event) error` and `Status(string) error`; `eventlog.Plain(string) string`

- [ ] Tests: addresses of another repository, host or with a query are refused; every type prints as in the spec; later lines are indented; control characters are stripped in both forms; a result equal to the last `claude` text is `(the text above)`; `Status` prints nothing with JSON; an old `progress` prints as `claude`
- [ ] Run, see them fail; implement; run, see them pass; commit

### Task 2: Read more from Claude's output (runner)
**Files:** Modify `internal/claude/claude.go`, `claude_test.go`

**Produces:** `(*Turn).Parse(raw []byte) []Step`; `Step{Text string, Tool *protocol.Tool, Failed bool, PullRequest string}`

- [ ] Tests: text and tools are separate steps in order; detail for Bash, Read, Grep, WebFetch, Task and an unknown tool; a failed `tool_result` gives the tool again with `Failed`; an address from `gh pr create` is found in both content forms, and not from another command or a failed one
- [ ] Red, green, commit

### Task 3: Runner events (runner)
**Files:** Modify `internal/runner/{execute,manager,remote,eventlog}.go`; tests in `internal/runner/events_test.go`

- [ ] Tests: the full sequence of a task; codes of each warning and failure; `message` and `answered` only for local tasks; `runner_restarted`; a token across a cut is masked; pull request of another repository is ignored; stderr is saved and masked
- [ ] Red, green, commit

### Task 4: `watch`, `watch -json` and `task raw` (runner)
**Files:** Modify `cmd/factory-runner/{main,commands}.go`; tests in `cmd/factory-runner/raw_test.go`; docs, README

**Consumes:** `runner.ReadEvents(dir config.Dir, id string, next func(protocol.Event) bool) error`

- [ ] Tests: `raw` prints the last turn, `-turn 1`, `-errors`; an unknown task or turn says so; `-json` prints one object a line
- [ ] Red, green, docs, commit

### Task 5: One stream in the store (control plane)
**Files:** Modify `internal/store/{schema.sql,store,tasks,queue,approve}.go`; create `internal/store/events.go`, `testdata/schema-v6.sql`; tests in `internal/server/events_test.go`, `upgrade_test.go`

**Produces:** `(*Store).Events(ctx, task string, after int64)` by `seq`; `record(ctx, tx, protocol.Event) error`; `(*Store).MarkOffline(ctx) error`

- [ ] Tests: the events of each change in the spec; forged source and types; concurrent writers; upgrade from 5 and 6; offline then online, once each, and not when the server itself was down
- [ ] Red, green, commit

### Task 6: `watch` in the control plane
**Files:** Modify `cmd/factory-control-plane/{tasks,commands,main}.go`, tests, docs including `docs/security.md`, `go.mod`

- [ ] Tests: `watch` shows both sources in order; states are lines without a time; `-json` prints only events
- [ ] Red, green, docs, commit

### Task 7: Both together, and review
- [ ] Run the real programs against each other with a stand-in for the microVM
- [ ] Fresh reviewer over both branches; fix; pull requests
