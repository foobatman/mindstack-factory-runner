# One format for task events: design

Approved by dhanesh on 29 December 2026 ("Go ahead"), who added: decide which events
matter and make sure they are logged, and give a way to debug Claude's raw output.

## Why
A web UI should later be able to follow a task over a websocket. Today a progress
event is one text in which Claude's words and tool names are mixed, warnings have no
codes, each repository prints events its own way, and what the control plane does to a
task (approval, refusal, stop) is no event at all.

## Goals
- One event format, defined in `protocol/`, for both sides. Stored events are what a
  websocket would send.
- One printer for `factory runner task watch` and `factory control-plane task watch`.
- Every change that matters to a task is an event, recorded with the change itself.
- Claude's raw output can be read with a command, on the Mac only.

Not now: the websocket, a web UI, sending raw output off the Mac, tool output in
events, new metrics.

## Approaches
1. **Structured events, one stream, one printer.** Picked.
2. Shared printer only: small, but a UI would still parse text and miss events.
3. Forward Claude's own stream: ties the UI to its format and sends code off the Mac.

## The event
One JSON object. Fields are left out when empty.

| Field | Meaning |
| --- | --- |
| `v` | 2. Without it, the event is from before this design |
| `seq` | Place in the control plane's stream of the task, from 1. A reader goes on from the last one it saw. Not in a runner's own log |
| `n` | The source's own number |
| `source` | `runner` or `control_plane`. The control plane sets it, never believes it |
| `time`, `task_id`, `attempt` | As before |
| `turn` | Which Claude run on the Mac, and so which raw output file |
| `type`, `code` | What happened, and the machine-readable reason or detail |
| `text` | For people. Untrusted |
| `tool` | `{"name", "detail"}`: detail is the command, path, pattern or address, on one line, redacted, at most 200 bytes |
| `url` | Of a pull request in the task's own repository |
| `question_id`, `questions`, `cost_usd` | As before |

The protocol number stays 1: an old control plane stores types it does not know, and a
new one still takes `progress`, which old runners send.

## The events
| Type | From | When |
| --- | --- | --- |
| `created` | control plane | A task was made. Text: the request |
| `assigned` | control plane | A Mac was given it, each time |
| `approval_needed`, `approved` | control plane | The Mac has not approved the repository; the owner has |
| `message`, `answered` | where the person did it | A follow-up; an answer to a question |
| `stop_requested` | control plane | The Mac is told to stop it |
| `queued` | runner | It waits for a place on the Mac |
| `notice` | runner | `machine_starting`, `machine_ready` |
| `notice` | control plane | `mac_online`: in contact again |
| `started` | runner | A Claude run began: `new`, `message`, `answer` or `resumed` |
| `claude` | runner | Claude wrote something |
| `tool` | runner | Claude used a tool; `failed` if it then failed |
| `pull_request` | runner | `gh pr create` printed an address in the task's repository. Not checked on GitHub |
| `question`, `result` | runner | As before |
| `failed` | both | `sign_in`, `repo_not_approved`, `machine`, `claude`; `refused`, `declined`, `lost` |
| `stopped` | both | It ended because someone stopped it, or its Mac was revoked |
| `warning` | runner | `usage_limit`, `retrying`, `actions_refused`, `conversation_lost`, `lost_contact`, `runner_restarted`, `token_seen`, `progress_cut`, `too_large` |
| `warning` | control plane | `refused` (a follow-up or an answer), `mac_offline` |

A control plane event is saved in the transaction that makes the change. `mac_offline`
is the exception, since nobody acts then: the server looks every 10 seconds.

## Printing
`HH:MM:SS  type  text`, one event after the other. Further lines of a text are indented,
so no text can pass for another event. A line without a time is what the task waits
for now; it is worked out when asked and is no event. `watch -json` prints each event as
one line of JSON and nothing else.

## Raw output
`factory runner task raw [-turn N] [-errors] <id>` prints what Claude Code wrote in a turn,
the last one by default: `traces/<task>/stream-NNN.jsonl`, or its error output, which is
now kept too (`stderr-NNN.log`, the last 1 MiB). Known tokens are masked. It never leaves
the Mac.

## What it costs
Tool details are new data at the control plane. A command may contain a password that
no pattern knows. `docs/security.md` in the control plane says so.
