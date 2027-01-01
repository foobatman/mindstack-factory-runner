# Architecture

This describes the code as it is. The control plane is a separate repository.
The product spec also covers Slack and Linear, which are not built yet.

## Parts

```
factory runner task ...  ──files──▶  factory runner start  ──microsandbox──▶  microVM
control plane            ◀──HTTPS──  queue, limits, traces                  Claude Code, repo,
                                                                            database, browser
```

The runner opens no port. Commands arrive as JSON files in
`~/.mindstack-factory/spool`, or from the control plane as the same
`protocol.Command`, signed.

## The Mac app

`packaging/app/App.swift` is a window around the same `factory-runner`, which is inside the app.
It runs `factory-runner app setup` and exchanges lines of JSON with it over standard input and
output, so it opens no port, and it decides nothing itself (`cmd/factory-runner/app.go`).

- To connect, the app asks for the control plane's address, its key and the code, which the web
  page shows. A whole command that is pasted into one of the fields is only read, for the same
  three. The address is shown and confirmed before the code is sent, and the control plane still has to prove its key.
- `claude setup-token` runs in the sign-in microVM with a terminal that the runner makes
  (`claude.SignIn`). The address it prints comes from the guest, so the runner passes on only
  https addresses on claude.ai and claude.com. The token goes from the output to the secrets
  folder; it is in no message to the app, no log and no error.
- While this Mac waits for approval, the app shows its key's fingerprint as the authorisation code,
  for its owner to type on the control plane's web page. `factory runner status` still says to read
  it to the operator, who may approve in a terminal.
- `app address` changes where this Mac reaches its control plane: see "Another address" below. If
  another control plane answers there, the app asks for its key and a code, as for connecting, says
  how many tasks will be stopped, and leaves the old one only once the new one has taken the code.
- `app login` signs in again, with the same microVM and checks, and changes nothing else. The old
  sign-in stays until there is a new one, which a runner that is on uses from its next task.
- When Claude refuses the sign-in during a task, the runner writes the empty file `signin-refused`
  into its folder. It counts until a sign-in is saved that is newer, or a turn succeeds
  (`runner.SignInRefused`). The app then asks the person to sign in again.
- `app update` reads the newest version from GitHub every 6 hours while the app is
  open, or when the person asks. The menu bar icon then gets an arrow. It fetches its installer only
  when the person asks.
- When the window closes, the input ends, and setup stops with its microVM.

## The control plane link

`factory runner enroll` first has the server prove that it is the right control plane,
then makes a device key and exchanges a one-time code for a runner ID. The code and all later traffic need
https, except to a control plane on the same Mac. `internal/uplink` then does
the rest. Every request is signed with the device key (`protocol.SignRequest`),
enrolling too, with an empty runner ID. Request and command signatures each start
from a label of their own, so neither can pass for the other.

The messages, limits and codes are in `protocol/`, which both sides import:
`api.go` for the calls, `errors.go` for the reasons a request (`Error`) or a
command (`Ack`) is refused. Code decides; text is only for people. Commands are
decoded strictly, everything else leniently.

- **The right control plane.** `enroll` sends a random nonce to `/v1/runner/hello`. The
  answer has the server's public key, its own address, and a signature over both the
  address and the nonce. The key must be the one that `-key` names (its whole SHA-256,
  `protocol.KeyPin`) or that is built in, and the address the one that was called, so a
  server elsewhere cannot pass on the real one's answer. Only then is the code sent. The
  key that was proved is the one saved for checking commands, and an enrollment reply
  that names another is refused. The request names the proved key too, under the Mac's
  signature, so a control plane refuses one that a server with another key passed on. There is no default address: any program can listen on
  a port of this Mac.
- **Another address.** `factory runner move` and the app take a new address for the same
  control plane (`uplink.Move`). The server there has to prove the key that this Mac saved when it
  enrolled, and that it is meant to be at that address, with the same call to `hello`. Only the address is then
  changed, so no code or approval is needed. A runner that is on gives up its call, and
  goes on at the new address with the same tasks. What is still said at the old one no longer counts.
- **Another control plane.** The app can also change to one (`uplink.Switch`): it enrolls there
  first, and then asks the old one to revoke this Mac. If enrolling fails, nothing has changed. In
  a terminal it is `unenroll`, then `enroll`.
- **Approval.** While a reply to a sync says `awaiting_approval`, everything else in it is
  ignored, the lease is not renewed and the runner asks every 5 seconds. The state is
  in the status file, so the owner is told of the approval after a restart too.
- **Enrolling again after a lost reply.** The key, the address and a hash of the
  code are saved as `secrets/pending-enrollment` before the call. The same code
  and address use the same key, and the control plane then gives the same answer.
  A refused code, or another code or address, discards that key.
- **Sync.** A held call reports free slots and the tasks the runner holds, which
  renews their leases. It returns signed commands. The runner checks signature,
  runner ID, expiry and sequence number (`protocol.Verifier`), applies them,
  and acknowledges each, with the reason if it refused. An unacknowledged
  command is sent again, and a repeat is applied once. A reply with no commands
  is not followed by another call for at least a second.
- **Late commands.** A command whose only fault is that it has expired, or is
  valid for too long (`protocol.ErrNotCurrent`), is not acknowledged: late
  delivery and a wrong clock cause that. The rest of its batch is left too, so
  nothing overtakes it, and the runner warns and backs off before asking again.
- **Lease.** The control plane's tasks may run until the lease (90 seconds unless
  the control plane says otherwise) after the last completed sync was *sent*,
  because the server counts from then. After that `Manager.Tick` interrupts their
  turns; the input goes back to the queue without using an attempt, and none of
  them starts before a sync succeeds. That holds after a restart too. Waiting
  questions stay open and local tasks are not touched. The clock is Go's
  monotonic one, which stands still while the Mac sleeps. A paused task's state
  stays "queued"; `paused` in its file is only for `status` and `task list`, which
  ignore it when no runner is up. The runner gives up a
  held sync when its report changes, which does not renew the lease, so once a
  third of the lease has gone by it lets one complete. A call times out after 30
  seconds, so that one lost reply does not cause a pause. A lease under 60 seconds
  is treated as 60.
- **One runner per enrollment.** Each runner process has a random `instance`. The
  newest takes over; one that was superseded is refused with `duplicate_runner`,
  stops its tasks, keeps the identity and stays quiet until it is restarted.
- **Copied folders.** The identity holds a hash of the Mac's hardware ID. If it
  does not match, the runner does not connect, and `unenroll` is local only, so
  that it does not cut off the first Mac. An ID that cannot be read is not a
  mismatch.
- **Events.** A task's `events.jsonl` is its outbox. Events stay there until the
  control plane has saved them, so being offline or restarting loses none. A
  task counts as held until then. Event numbers are never reused, a line cut
  short by a crash is passed over, and a task whose events are not taken is set
  aside for longer each time (up to a minute) while the others go on.
- **Enrollments.** A task remembers the runner ID of the enrollment that sent
  it. Only that enrollment's control plane hears about it or can act on it.
- **Status file.** `factory runner status` is another process, so the link keeps
  `logs/control-plane-status.json` for it: the last accepted call, the current
  trouble and its start, and the clock difference. It is written when one of these
  changes in a way people would notice, and otherwise after each accepted call, but
  at most every 5 seconds.
  Nothing is decided by it, and a missing or damaged one is ignored. A starting
  runner clears what an earlier one saw. "Connected" needs a running runner, a
  sync that succeeded and a contact in the last 90 seconds. The runner's own kinds
  of trouble are kept apart from the control plane's error codes, so no code can
  pass for one. If an older runner is up and there is no file, `status` says that
  the state is not known. It is in `logs/` so that it still works if `config/`
  cannot be written to. If the last contact is old but no trouble was recorded, the
  clock went forward (set, or the Mac slept) or the runner is stuck: `status` cannot
  tell which, so it says that and when to look again.
- **Noticing an enrollment.** A runner without a connection looks every 2 seconds
  whether the identity file has changed, and reads it only then or every 20 seconds.
- **Texts that travel.** Refusals and events are read at the control plane as well
  as here, so they say "the Mac", never "this Mac" or "you".
- **Clock.** The runner compares the time it receives a reply, refusals included,
  with the reply's `Date` header. The round trip is not halved out: a held call is
  answered long after it was sent, and `Date` is the time of the answer. A call
  during which the Mac slept or its clock was set is not used. The runner only
  shows this (from 30 seconds) and logs it once per change. The control plane
  measures the difference itself, from the time on each request, and decides by it:
  it refuses requests beyond `protocol.MaxClockSkew` (5 minutes), and holds back
  new tasks from 170 seconds either way. Commands would be of no use then: they
  live 3 minutes, and the verifier refuses more than 6. The text uses a constant
  for that (`newWorkStops`), since the protocol does not carry it. While the clock
  is the trouble, `status` gives no times from before, which would be wrong.
- **Approvals.** `approve_repo` adds a repository to `config/config.json`, with the
  code of `repo add` and under the same file lock (`config.Dir.ApproveRepo`), so no
  change made at the same moment is lost. The control plane sends it before a `start`,
  once the owner has approved there. It names that task only for the sender's sake: the
  Mac need not have it, and no task is touched. Applying it again does nothing
  while the repository is on the list. It is
  taken from the link only, where it is signed and numbered like every command, and not
  from the spool. The log names the repository; the notification has fixed text and
  does not. So the control plane decides which repositories tasks may use, within what
  the GitHub token can reach. The runner cannot tell who approved. A runner from
  before this command answers `refused_command`.
- **A task without a repository.** `start` may leave out `repo`, and then also the
  branch, network profile and token. It needs no approval, gets no GitHub token,
  whatever is sent later, and reaches Anthropic only (`sandbox.ChatNetwork`). The
  first prompt tells Claude so (`claude.FirstPrompt`), and not the image, so that no
  image has to be built again for it. A runner from before this answers
  `refused_command`.
- **Repositories.** Each sync names the approved ones (`Repos`, at most 200), so that
  the owner can choose one at the control plane. A change ends the held call.
- **Web search.** Claude may use `WebSearch` in every task. Anthropic does the
  searching, so the microVM reaches no new site, but the words that Claude searches
  for leave the task.
- A command from the control plane cannot touch a task started on this Mac, and
  such tasks are never reported to it. Its `drain` stops its own tasks from starting
  and no others.
- One turn reports at most 2,000 `claude` and `tool` events (`maxProgress`), then a
  warning. The rest is in the trace on the Mac. Questions and results always pass.
- A task gets its repository's own GitHub token (`runner.RepoToken`), or else the
  general one. `repo remove` deletes the repository's own.
  A task checks the approval at each start of its microVM, so it does not then go on
  with the general token.
- A revoked runner stops the control plane's tasks and forgets it. So does
  `factory runner unenroll`, after asking the control plane to revoke it: a running runner stops those tasks, and one that
  was not running stops them when it next starts. After a revocation the status
  file outlives the enrollment, so that `status` keeps saying when and why, until
  the next `enroll` or `unenroll`. The owner gets a notification with fixed text,
  as when another runner takes over. `unenroll` leaves a short-lived note first
  (`config/control-plane-unenrolling.json`), so a runner that hears of the
  revocation before it does not report it as news.
  The status file is written before the identity is removed. If that fails, it is
  logged and tried 4 times, a second apart, and then the identity is removed all
  the same. If the identity cannot be removed, the runner does not connect with it
  again; it alerts once and tries to remove it every 20 seconds. The identity goes
  first: if only the other files cannot be deleted, the log names them and nothing
  tries again, because they are of no use without it.

The control plane gets what is in the [events](#events): Claude's words, the tools it
used with a short detail, questions and results. What the tools returned, the
conversations and the raw output stay on the Mac.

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

The input of a turn is saved with the task until the turn's result is recorded,
so a runner that dies mid-turn runs it again. A turn that finishes or asks a
question just as the runner shuts down is recorded as usual and not run again.

### Going on after an interruption

A turn can be cut short by a pause, a shutdown, a crash or a failed attempt. Its
input goes back to the front of the queue, and follow-ups stay separate behind it.
What Claude is then sent depends on how far it had got (`Input.resume`). Answers
have rules of their own: see Questions.

- **Claude had begun** (a reply or a tool result was seen; Claude Code's own
  messages do not count): a prompt to continue (`claude.ResumePrompt`). The
  conversation holds the request already, and sent again it reads as a new one, so
  Claude would start over. That it had begun, and the session ID, are saved the
  moment they are known, so this holds after a crash.
- **It had not:** the request as it was.
- **It had begun but was killed** before a result: Claude Code saves the
  conversation a moment after its output, so the prompt to continue also quotes the
  request, in case it is missing. If the whole conversation is missing ("No
  conversation found"), the request starts again in a new one, with a warning and
  without using an attempt.

When interrupted, Claude Code 2.1.358 keeps the turn so far, but records the step
that was running as refused by the user, with an order to stop and wait. So the
prompt says that this was only the interruption, that the step may have taken
effect in part and its state must be checked, and that what was installed or
started is gone, because the microVM is new.

A new conversation is given the input at hand only. That is enough while it is the
task's first request. Once a turn has finished or an input was dropped (by a stop,
or because the attempts ran out), it may be just "retry". Then the prompt starts
with a note (`claude.LostPrompt`): an earlier conversation was lost, work may exist
in `/task/work/repo`, and Claude should ask if the request is not clear. The warning
to the owner says that Claude no longer remembers what was said earlier. The task
file records which it is (`first`); a file from an older version does not, and
counts as the second case if a turn has run. The task's cost goes on from what the
lost conversation cost.

## Questions

Claude calls `AskUserQuestion`. The hook in `guest.py` finds no answer and
returns `defer`, so the process ends. The runner keeps the microVM for five
minutes. When the answer comes, the runner writes it to a root-owned folder and
resumes the session with no prompt; the same hook then returns the answer.

Claude Code takes an answer once. When a turn that carries one is cut short (a
pause, a shutdown, a failed attempt), what goes back in the queue depends on
whether Claude had taken it (`Input.resume`):

- **Not yet:** the answer again, with no prompt, because a prompt drops the
  paused question.
- **Taken** (a tool result or a reply was seen): a prompt to continue, because
  Claude Code now refuses to resume without one. It repeats the answer, since an
  interruption while the question tool runs is recorded as the user refusing it.
  It also says that any other question has not been answered, since Claude may
  have started to ask one.
  The answer file is written too, in case a killed Claude Code had not saved that
  it took the answer.
- **Unknown,** after the runner itself died: the answer. If Claude Code says that
  no question is paused, the prompt to continue follows without using an attempt.

The hook is installed with `--settings` (`turnSettings` in `claude.go`), not
managed settings: Claude Code 2.1.358 does not let a managed hook approve
`AskUserQuestion`, and the answer is lost.

While a question is open, only an answer reaches Claude. On this Mac
`factory runner task send` counts as the answer; a message from the control
plane waits and is sent after it, and only its `answer` command answers.

The runner numbers the questions of a round, and answers are keyed by that ID: a
list, because a question may allow several choices. Claude's tool wants one string
for each question text, so `claude.Answers` joins them; that format is used nowhere
else. Task files from v0.1.2, which have no IDs, get them when they are loaded.

Every string in a question is redacted. A round too large for one event
(`protocol.MaxEventBytes`) is shortened field by field for sending, with the
same number of questions and options. The runner keeps the full text and
matches the answer to it.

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
| A task cannot use more than 2 cores and 4 GiB | `msb.Create` | Not checked |
| Running tasks leave the Mac 8 GiB and 2 cores (one task may always run) | `config.MaxTasks` | `TestLimits`, `TestRunningTasksStayWithinTheMac` |
| No task starts on a disk with less than 20 GiB free. A running one can still fill its 20 GiB (one made by an earlier release, 40 GiB) | `runner.scheduleLocked` | `TestLowDiskHoldsTasks` |
| Deny-by-default network | `sandbox/network.go`, `msb.network` | `TestChecks` |
| A task without a repository reaches no GitHub and has no token | `sandbox.ChatNetwork`, `runner.execute` | `TestWithoutARepositoryGitHubIsBlocked`, `TestATaskWithoutARepository` |
| Only listed names can be looked up, so DNS carries nothing out | `msb.network` | `TestChecks` |
| GitHub token added outside the guest | `msb.Create` | `TestChecks`, `verify -repo` |
| Claude token hidden from commands | `claude.Env`, the scrub | `TestCommandsCannotSeeClaudeToken` |
| Claude cannot change its managed settings or the answer files | Root-owned files | `TestProtectedFiles` |
| What a run leaves on the task volume cannot redirect the next run's setup | `claude.PrepareScript` | `TestPlantedLinkGivesNothing`, `TestPlantedWorkFolderGivesNothing` |
| A guest file cannot fill the Mac's memory | `vm.ReadFile` stops at a limit | `TestReadFileLimit` |
| The microVM runtime is the file this release was tested with | Hashes in `msb/runtime.go`, checked when it is downloaded. A copy installed earlier is not checked again | `TestRuntimeOptions` |
| Tasks cannot touch each other | One machine and volume each | `TestTasksDoNotShare` |
| Ask and resume across machines | Task volume | `TestAskAndResumeInNewMachine` |

The filter answers a blocked request with `403 network_policy_denied` rather
than closing the connection, which is why checks use `blocked.sh`.

The Claude token is inside the guest, in the environment of the Claude process.
A determined attack could still leak it through an allowed site.

## Events

An event is one thing that happened to a task, in one form for the runner, the
control plane and whatever shows tasks later: `protocol.Event`. The runner writes its
events to `traces/<task>/events.jsonl` and sends those of the control plane's tasks.
The control plane puts them and its own in one stream for each task and numbers that
(`seq`). `protocol/eventlog` prints them for `task watch` on both sides.

| Type | Codes | When the runner logs it |
| --- | --- | --- |
| `created`, `message`, `answered` | | Someone at this Mac started a task, followed up or answered. For its own tasks the control plane does |
| `queued` | | The task waits for a place |
| `notice` | `machine_starting`, `machine_ready` | Around the start of a microVM |
| `started` | `new`, `message`, `answer`, `resumed` | A Claude run began, and why |
| `claude` | | Claude wrote something |
| `tool` | none, `failed` | Claude used a tool; again if it failed |
| `pull_request` | | `gh pr create` printed the address of one in the task's repository |
| `question`, `result` | | |
| `warning` | `usage_limit`, `retrying`, `actions_refused`, `conversation_lost`, `lost_contact`, `runner_stopped`, `token_seen`, `progress_cut`, `too_large`, `low_disk` | The task goes on, now or later |
| `failed` | `sign_in`, `repo_not_approved`, `machine`, `claude` | |
| `stopped` | | |

- Something new that people should learn about a task becomes an event with a code. The
  types and codes are in `protocol/event.go`. Programs go by those, never by the text.
- A tool's detail is its command, path, pattern or address: one line, redacted and then
  cut to 200 bytes. A command can still hold a password that no pattern knows. What a
  tool returned is never in an event.
- A pull request is what the guest says. Nothing has asked GitHub, and nothing may be
  decided by it. One that was not made with `gh pr create` is not noticed.
- `turn` is which run of Claude an event is from, and so which raw output.
- The runner's own log has a line for each event but `claude` and `tool`, without the
  text.
- In `task watch` only an event begins with a time, and further lines of a text are
  indented, so nothing Claude writes can pass for an event.

To look for a fault, `factory runner task raw <id>` prints what Claude Code wrote in the
last turn (`stream-<turn>.jsonl`), `-turn 2` in another one, and `-errors` its error output
(`stderr-<turn>.log`, the last 1 MiB). The sign-in and known kinds of keys are masked. The
raw output of a turn is kept up to 200 MB. `conversation.jsonl` is Claude's own record.

## Files on the Mac

Everything is in `~/.mindstack-factory`, readable only by the developer:
`config/`, `secrets/`, `tasks/`, `spool/`, `traces/<task>/`, `logs/` and `vms/`
(microsandbox's images and volumes).
