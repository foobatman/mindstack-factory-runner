# Mindstack factory runner

Runs Claude Code on your own Mac inside disposable Linux microVMs
([microsandbox](https://github.com/superradcompany/microsandbox) 0.8.7). This is
the runner and microVM from the V1 spec. You drive it from the terminal, or enroll
it with a control plane. Slack and Linear are not built yet. The task breakdown is in
[docs/tasks.md](docs/tasks.md).

**To install and use it, with the Mac app or in Terminal, follow the
[factory README](https://github.com/foobatman/homebrew-factory#readme).** This one is for working on the runner: building it and running it from source.

> **Status:** microVMs build and boot, `verify` passes all 19 checks on a 24 GB Apple
> silicon Mac, and tasks on public repositories work. GitHub access with your own token is
> not tested yet.

## You need

- An Apple silicon Mac, or Linux with KVM on Intel or ARM
- Go 1.24 or later and a C compiler: `brew install go`, `xcode-select --install`
- At least 20 GB of free disk and a Claude subscription

## Limits that protect your Mac

Each task runs in a microVM with 2 cores, 4 GB of memory and a disk of its own of up to 20 GB.
Running tasks together leave your Mac 8 GB of memory and 2 cores, so a 16 GB Mac runs 2 at
once and a 32 GB Mac at most 6. One task always runs, also on a smaller Mac. No task starts
while less than 20 GB of disk is free. `factory runner doctor` shows the number of task slots
and the free disk.

## Both parts on your own Mac

[docs/local-setup.md](docs/local-setup.md) sets up the runner and the control plane from
`main` in two terminal tabs. You can also open Claude Code in this folder and ask it to
"set up the control plane and the runner in two tabs".

## Releases

[docs/releases.md](docs/releases.md) says how one is made, and what setup and the background
runner do.

## The Mac app

`make pkg` makes `dist/factory-runner-darwin-arm64.pkg`, an installer for people who do not use
Terminal. The app in it sets up the runner in a window and keeps it on; the runner is the same
program. [How it works](docs/architecture.md#the-mac-app)

## Tests

`make test` runs the unit tests. `make integration` boots real microVMs and
checks isolation; see [CLAUDE.md](CLAUDE.md). How it works:
[docs/architecture.md](docs/architecture.md).

## Build

```sh
make build
```

This makes `./factory-runner`. The installed program is the same, started as
`factory runner`.

`make pkg` puts it into the Mac app and its installer, `dist/factory-runner-darwin-arm64.pkg`.
Opening the app turns the background runner on, with the program inside the app.
[More](docs/releases.md#the-mac-installer)

## Set up

`./factory-runner setup` does all of this, skipping what is already done. Step by step:

```sh
./factory-runner image build          # about 4 minutes on a MacBook Air
./factory-runner login                # open the address it prints, paste the code, then paste the token
./factory-runner repo add you/repo
./factory-runner github-token -repo you/repo   # needed for private repos and pull requests
./factory-runner verify -repo you/repo
./factory-runner doctor
```

For the GitHub token, create a
[fine-grained token](https://github.com/settings/personal-access-tokens/new)
limited to the repo, with Contents and Pull requests set to read and write. Give each
repository its own. `github-token` without `-repo` saves one for every repository that
has none, also those approved later; a task in one of them can then reach the others,
and the runner says so.

## Run a task

Keep the runner up with `./factory-runner start` in its own terminal. Then:

```sh
./factory-runner task start -profile node you/repo "Fix the date bug on the invoice page"
./factory-runner task watch t-1a2b3c
./factory-runner task answer t-1a2b3c              # when Claude asks something; 1,3 picks two options, if it allows several
./factory-runner task send t-1a2b3c "Also add a test"
./factory-runner task stop t-1a2b3c
./factory-runner status
./factory-runner logs -f
```

`task watch` prints one event after the other:

```
14:02:11  started
14:02:15  claude           I'll run the tests first.
14:02:16  tool             Bash  go test ./...
14:03:40  warning          [usage_limit] Claude usage limit reached; paused until 4:00PM
```

A result that only repeats Claude's last words is `(the text above)`. A line without a
time says what you can do now. `task watch -json` prints the events for programs, one
JSON object a line. [All events](docs/architecture.md#events)

If something went wrong, `task raw t-1a2b3c` prints everything Claude Code wrote in the last
turn, and `-errors` its error output. It holds your code and stays on this Mac.

`-h` after any command explains it and does nothing else. Options may come before
or after the other arguments. A prompt may begin with a dash: after the
repository, only an argument that is exactly an option (`-profile node`,
`-profile=node`, `-h`) is read as one. Put `--` before a prompt that is just that:
`task start you/repo -- -h`.

Everything is kept in `~/.mindstack-factory`. Each task's conversation and events
are under `traces/<task id>/`. They contain your code, so keep FileVault on.

## Connect to a control plane

The control plane (a separate repository) keeps the tasks and the queue and hands
them to your runner. Its `enroll-code` prints a command that starts with `factory runner
enroll`. Run it with your build:

```sh
./factory-runner enroll -url https://factory.example.com -key KEY XXXX-XXXX-XXXX-XXXX
./factory-runner start
```

`-key` names the control plane's key. The runner sends the code only to a server
that proves it has that key and is meant to be at that address. A build can have both
built in (`make build CONTROL_PLANE_URL=... CONTROL_PLANE_KEY=...`), and then the code
is enough.

`enroll` shows the address and your approved repositories and asks before it sends
the code; `-yes` skips the question, which a script needs. If the reply is lost, run
the same command again.

**Your first Mac is then connected.** If it says that the code was already used, and you did
not use it, tell the operator at once.

**A Mac that replaces another one waits for approval** and gets no tasks. `enroll` and
`factory runner status` then print the fingerprint of this Mac's key. Read it to the
operator in person or on a call, not in the chat or mail that the code came in:
whoever could take the code there could also change the fingerprint. A notification
appears once they have approved it. They have one day.

The runner makes every connection, so no port is opened on your Mac. It accepts
only signed commands, and runs tasks only for approved repositories, or for none. The
control plane receives each task's events (progress, questions and results) and the
names of the approved repositories, so that you can choose one there. Tasks you start
with `factory runner task start` stay on your Mac.

- **Approving a repository from the control plane.** A task for a repository that this
  Mac has not approved waits, and the control plane asks for your approval there. If
  you approve, it adds the repository to this Mac's list. This task and later ones
  may then use it with this Mac's GitHub token, until you run
  `factory runner repo remove you/repo`. Each addition is logged and shows a
  notification; `factory runner repo list` shows the whole list. This Mac cannot check
  who approved: it trusts the control plane that you enrolled it with, which for now
  only checks a name. The GitHub token is the other limit: a private repository that
  it cannot read stays out of reach. A task started on this Mac is still refused at
  once, until you run `factory runner repo add`.
- **A new address.** If your control plane moves, click **Change…** beside its address in the
  Mac app, or run `factory runner move https://new.example.com`. The server there has to
  prove that it is the same control plane. You need no code, and tasks go on. In the app you can also change
  to another control plane, with its key and a code from its Connect page. Unfinished tasks from the old one then stop.
- **Disconnecting.** `factory runner unenroll` names the tasks it will stop, asks,
  tells the control plane to revoke this Mac, and forgets it. If the control
  plane cannot be reached, the Mac is disconnected all the same, and the operator
  has to revoke the runner ID it prints.
- **Is it connected?** `factory runner status` says so, with the time of the last
  contact. Otherwise it says since when the control plane cannot be reached or
  refuses this Mac, why, and what to do. It leaves out times while the trouble is
  this Mac's clock. For up to 30 seconds after the Mac slept
  or its clock was changed it cannot tell, and says so. A runner that is running
  when you enroll connects by itself within a few seconds.
- **Losing the connection.** After about 90 seconds without contact, tasks from
  the control plane pause; they go on by themselves when it is back, where Claude
  left off. `factory runner status` shows them as paused. Your own tasks are not
  affected.
- **Being disconnected.** If the control plane revokes this Mac, its tasks stop
  and a notification appears. `factory runner status` keeps saying so until you
  enroll again, or run `factory runner unenroll` to clear it. A notification also
  appears if a copy of this runner takes over the connection.
- **A new Mac.** Do not carry the enrollment over by copying
  `~/.mindstack-factory`: the copy will not connect, and `factory runner status`
  says so. Run `factory runner unenroll` on the copy, which leaves the first Mac
  connected, then `enroll`. If both belong to the same person, the new Mac replaces
  the old one when the operator approves it: the old one is then disconnected and its
  tasks from the control plane stop.
- **A lost Mac.** Tell the operator at once, so that they revoke it. Do not wait until
  a new one replaces it.
- **The clock.** Keep it set automatically (System Settings > General > Date &
  Time). New work stops when it is about 3 minutes off in either direction, because
  commands then look out of date. At 5 minutes the control plane refuses every
  request, so all its work stops. `factory runner status` shows a difference of 30
  seconds or more, from 2 minutes on to the nearest minute.

## What the microVM can reach

Deny by default, in both directions. No Mac folder is shared and no port is
published.

| Profile | Sites (HTTPS only) |
| --- | --- |
| a task without a repository, which only the control plane starts | Anthropic |
| always, for a repository | Anthropic, GitHub and its download hosts |
| `node` | npm and Yarn registries |
| `python` | PyPI |
| `go` | the Go module proxy |

Claude can also search the web. Anthropic does that, so no site is opened for it, but
what Claude searches for leaves the task.

GitHub and the registries are inspected. Anthropic is not. Your GitHub token stays
on the Mac: the microVM holds a placeholder that the filter replaces on requests
to GitHub.

What the factory protects, how, and which gaps are known is in the
[security document](https://github.com/foobatman/mindstack-factory-control-plane/blob/main/docs/security.md),
in the control plane repository, for both.

## Differences from the spec

- **No auto mode.** Claude Code 2.1.358 forces the default permission mode when
  `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB` is set, which is what keeps the Claude token
  away from the commands Claude runs. The runner keeps the scrub, allows the
  tools by name inside the microVM and refuses every other permission request.
- **The image is built on the Mac**, by setting up an Ubuntu microVM and
  exporting it, so Docker is not needed. Ubuntu packages are not version-pinned.
- **The GitHub token is your own**, until the control plane issues one-hour tokens.
- **The guest helper is a short Python script**, not Go.

## Lost or stolen Mac

Do all three, from another computer:

1. **Revoke the Mac on the control plane**, or ask its operator to. This stops its
   tasks from the control plane and any new ones:

   ```sh
   factory control-plane runner list             # find its ID
   factory control-plane runner revoke <id>
   ```

2. **Sign out of Claude everywhere**: choose "Log out of all devices" in your
   Claude account's settings. The Mac holds a Claude sign-in, which the control
   plane cannot cancel.
3. **Delete the GitHub token** in your
   [GitHub settings](https://github.com/settings/personal-access-tokens).

Tasks started on the Mac itself, and the code in `~/.mindstack-factory`, are not
reached by revoking it. FileVault protects those.

## If your Claude sign-in may have leaked

Stop the runner, choose "Log out of all devices" in your Claude settings, run
`factory runner logout`, delete the task volumes with `factory runner task delete`, and sign in
again.
