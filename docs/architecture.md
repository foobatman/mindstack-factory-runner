# Architecture

This describes the code as it is. The product spec also covers the control plane,
Slack and Linear, which are not built yet.

## Parts

```
factory runner task ...  ──files──▶  factory runner start  ──microsandbox──▶  microVM
(later: control plane)               queue, limits, traces                  Claude Code, repo,
                                                                            database, browser
```

The runner opens no port. Today commands arrive as JSON files in
`~/.mindstack-factory/spool`; the control plane will deliver the same
`protocol.Command` over HTTPS, signed (`protocol.Verifier`).

## A task

```
queued ─▶ running ─▶ done ──follow-up──▶ queued
             │  └──▶ failed (two attempts) / stopped
             └─▶ waiting ──answer──▶ running or queued
```

A task owns a branch, a Claude conversation and a task volume. The microVM is
disposable: its system disk is new every run, and only the volume (clone,
database files, conversation) carries over.

One run, in `internal/runner/execute.go`:

1. Boot a microVM and run `claude.PrepareScript`, which makes a fresh Claude
   settings folder.
2. Run `claude -p` once per input, with the prompt on standard input.
3. Read `stream-json` events. The result event decides what happens next.
4. Copy the conversation out, then destroy the microVM.

## Questions

Claude calls `AskUserQuestion`. The hook in `guest.py` finds no answer and
returns `defer`, so the process ends. The runner keeps the microVM for five
minutes. When the answer comes, the runner writes it to a root-owned folder and
resumes the session with no prompt; the same hook then returns the answer.

The hook is installed with `--settings` (`turnSettings` in `claude.go`), not
managed settings: Claude Code 2.1.358 does not let a managed hook approve
`AskUserQuestion`, and the answer is lost.

Settings that Claude can write must not be able to replace that answer:

- Claude Code reads project settings from the folder it starts in, `/task/work`.
  That folder belongs to root; Claude writes only in `/task/work/repo`.
- User settings are not loaded (`--setting-sources project,local`), because
  Claude owns its settings folder.

The repository's `CLAUDE.md` files still load when Claude reads files there. Its
`.claude/settings.json` is not applied, because Claude Code does not start in
the repository.

## Permissions

Claude runs as an ordinary user with the tools listed in `claude.go` allowed.
Everything else goes to a permission tool that refuses. Auto mode is not used,
because Claude Code forces the default mode when
`CLAUDE_CODE_SUBPROCESS_ENV_SCRUB` is set, and the scrub keeps the Claude token
away from the commands Claude runs. The scrub needs `bubblewrap` in the image.

## What protects the Mac

| Protection | Where | Checked by |
| --- | --- | --- |
| No host folder in the guest | `msb.Create` | `TestChecks` |
| Deny-by-default network | `sandbox/network.go`, `msb.network` | `TestChecks` |
| GitHub token added outside the guest | `msb.Create` | `TestChecks`, `verify -repo` |
| Claude token hidden from commands | `claude.Env`, the scrub | `TestCommandsCannotSeeClaudeToken` |
| Claude cannot change its managed settings or the answer files | Root-owned files | `TestProtectedFiles` |
| Tasks cannot touch each other | One machine and volume each | `TestTasksDoNotShare` |
| Ask and resume across machines | Task volume | `TestAskAndResumeInNewMachine` |

The filter answers a blocked request with `403 network_policy_denied` rather
than closing the connection, which is why checks use `blocked.sh`.

The Claude token is inside the guest, in the environment of the Claude process.
A determined attack could still leak it through an allowed site.

## Files on the Mac

Everything is in `~/.mindstack-factory`, readable only by the developer:
`config/`, `secrets/`, `tasks/`, `spool/`, `traces/<task>/`, `logs/` and `vms/`
(microsandbox's images and volumes).
