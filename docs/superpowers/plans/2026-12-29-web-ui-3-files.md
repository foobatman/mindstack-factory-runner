# Web UI 3: Files Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Attach files to a task and download the files it makes.

**Architecture:** Files are stored by the control plane and move to and from the runner on two new signed calls. Commands name them; the runner puts them on the task volume and collects results after each turn.

**Tech Stack:** Go standard library, Postgres (pgx), plain HTML, CSS and JavaScript.

**Spec:** `docs/superpowers/specs/2026-12-29-web-ui-design.md` (runner repository)

## Global Constraints

- At most 10 files, 10 MiB each, 25 MiB in total, per message and per turn. At most 1 GiB stored per person.
- A name is one path element: 1 to 120 bytes, valid UTF-8, no `/`, `\` or control characters, not starting with `.` or `-`. `protocol.ValidFileName` is the only check and both sides use it.
- Guest folders: `/task/files` and `/task/files/in` root-owned 755; `/task/files/out` owned by `factory`.
- Everything from the guest is untrusted: results are listed and read as the `factory` user, capped while read, never read as root.
- Downloads are always `Content-Disposition: attachment`, `Content-Type: application/octet-stream`, `X-Content-Type-Options: nosniff`.

## Review Focus

- A link, a FIFO, a folder or a name with a newline in `out/` is skipped with a warning, and the turn still ends.
- Claude rewrites a result in a follow-up: the new version is sent once; an unchanged file is not sent again.
- The Mac goes offline after a turn: files are sent when it is back, before the result shows as done.
- A file holding the Claude or GitHub token is not sent (`token_seen`).
- Two attachments with one name both arrive (`report.csv`, `report (2).csv`).

### Task 1: Protocol

**Files:** Create `protocol/files.go`, `files_test.go`; modify `protocol.go`, `api.go`, `event.go`.
**Produces:**
- `type File struct { ID string; Name string; Size int64; SHA256 string }`; `Command.Files []File` (start and message only).
- `ValidFileName(string) bool`, `ValidFiles([]File) error`; `MaxFiles = 10`, `MaxFileBytes = 10<<20`, `MaxFilesBytes = 25<<20`, `MaxFileRequestBytes = 15<<20`.
- `PathFile = "/v1/runner/file"` (`FileRequest{Instance, TaskID, FileID}`, reply is the raw bytes), `PathFileUpload = "/v1/runner/file-upload"` (`FileUpload{Instance, TaskID, Attempt, File, Data []byte}`, reply `{}`).
- `EventFile EventType = "file"`, recorded by the control plane only (`FromRunner` false); `Event.File *File`; warning code `WarnFileSkipped = "file_skipped"`.

- [ ] Table test of good and bad names (`..`, `a/b`, `-rf`, `.env`, 121 bytes, `"a\nb"`), and limits. Implement. Commit.

### Task 2: Store and runner calls (control plane)

**Files:** Create `internal/store/files.go`, `internal/server/files.go`, tests; modify `schema.sql` (version 10), `queue.go`, `server.go` (`signed` takes the body limit per path).
**Produces:** table `files(id, user_id, task_id, direction, name, size, sha256, data bytea, input_id, created)`; `(*Store) AddUpload(ctx, user, name string, data []byte) (protocol.File, error)`; `Enqueue` and `Send` take `fileIDs []string`; `(*Store) FileFor(ctx, runnerID, instance, taskID, fileID) ([]byte, error)`; `(*Store) SaveResult(ctx, runnerID, instance string, up protocol.FileUpload) error`.

- [ ] Tests: `TestRunnerGetsOnlyItsTasksFiles` (another runner, another task, a revoked and a pending runner are refused), `TestUploadChecksHashAndLimits`, `TestSameFileUploadedTwiceIsOnce`, `TestClaimCarriesFiles`, `TestUsersFileLimit`.
- [ ] Implement. `SaveResult` records the `file` event under the task lock. Commit.

### Task 3: Runner

**Files:** Create `internal/runner/files.go`, `files_test.go`, `internal/uplink/files.go`; modify `claude.go` (`PrepareScript`), `manager.go`, `execute.go`, `remote.go`, `link.go`, `image/instructions.md`, `image/provision.sh`.
**Produces:**
- `runner.FileSource interface { Fetch(ctx context.Context, taskID, fileID string) ([]byte, error) }` in `runner.Options`.
- `Tasks.UnsentFiles(runnerID) (taskID string, up *protocol.FileUpload, err error)`, `Tasks.FileDelivered(taskID, fileID string)`; outbox in `traces/<task>/files/`.
- `runner.Input` gains `Files []protocol.File`, saved with the task.
- Prompt ends with "Attached files are in /task/files/in: <names>. Put files for your owner in /task/files/out."

- [ ] Tests (fake provider): `TestAttachmentIsWrittenBeforeTheTurn` (hash checked; a mismatch fails the attempt), `TestResultsAreQueuedOnce`, `TestSecretFileIsNotSent`, `TestResultLimits`, `TestFilesGoBeforeEvents`.
- [ ] Collect with `find /task/files/out -maxdepth 1 -type f -print0` as `factory`, then `head -c <MaxFileBytes+1> --` each, into a capped writer.
- [ ] Isolation checks: Claude cannot write `/task/files/in`; a link in `out/` to `/proc/1/environ` yields nothing.
- [ ] Image: add `python3-docx python3-openpyxl python3-pptx poppler-utils`.
- [ ] `make test`, `make integration`, image build. Commit.

### Task 4: Web

**Files:** modify `internal/web/*`.
**Produces:** `POST /api/files` (multipart, one file, body limit 11 MiB on this route only) `-> protocol.File`; `files: [id]` in start and send; `GET /api/tasks/{id}/files/{file}`.

- [ ] Tests: `TestDownloadHeaders`, `TestCannotUseAnothersUpload`, `TestTooLargeUpload`.
- [ ] Paperclip, attachment chips, file cards with Download (screens 4 and 6). `make test`.
- [ ] `docs/security.md`: files cross the network, limits, what is checked, stored unencrypted in Postgres. Commit.
