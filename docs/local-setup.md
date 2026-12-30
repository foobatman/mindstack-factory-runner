# Set up both parts on one Mac

For a Claude Code session on the developer's own Mac that is asked to set up, update or
start the control plane and the runner, and for anyone who does it by hand. The result is
two terminal tabs that stay open: `control-plane` and `runner`.

This is for working on them. To only use them, follow the
[factory README](https://github.com/foobatman/homebrew-factory#readme).

Both are built from `main`, and may be newer than the releases. So run them as
`./factory-control-plane` and `./factory-runner` from their folders: a plain `factory` runs
the released versions, if they are installed. Do not open the Factory Runner app meanwhile:
it turns on its own runner, and only one can run.

## What only the developer does

Prepare everything else, then ask for these and wait. Do not type them, do not answer
their questions with `-yes` or a pipe, and do not read the tab while a secret is in it.

- Sign in to Claude, and paste the GitHub token.
- Choose which repositories the runner may work on.
- Say yes to connecting the Mac (`runner enroll`).
- If the Mac waits for approval: compare the fingerprint and approve it (`runner approve`).

Never open or print anything in `~/.mindstack-factory/secrets` or
`~/.mindstack-factory-control-plane`. Ask before you stop a runner or a control plane
that is running, and before `runner unenroll` or `runner revoke`: they stop tasks.

## 1. Look at what is there

The two repositories are expected next to each other. If one is missing, clone it there:

```sh
git clone https://github.com/foobatman/mindstack-factory-runner.git
git clone https://github.com/foobatman/mindstack-factory-control-plane.git
```

```sh
uname -sm                                   # must be: Darwin arm64
go version; cc --version; psql --version    # what is missing is installed in step 2
git -C mindstack-factory-runner status -sb
git -C mindstack-factory-control-plane status -sb
pgrep -fl 'factory-runner|factory-control-plane'
brew services list | grep -E 'factory|postgres'
```

If a repository has changes or is on another branch, ask before you switch it. If
something is running, ask, then stop it: Ctrl-C in its tab, "Stop" in the
Factory Runner app, `factory runner background off`, or `brew services stop factory-control-plane`.

## 2. Build

```sh
xcode-select -p || xcode-select --install   # C compiler; opens a window
brew install go postgresql@16               # only what is missing
brew services start postgresql@16

for r in mindstack-factory-runner mindstack-factory-control-plane; do
  (cd "$r" && git checkout main && git pull --ff-only && make build) || break
done
```

The first time, make the database. If it exists, keep a copy, because a newer control
plane upgrades it and an older one cannot use it afterwards:

```sh
bin="$(brew --prefix postgresql@16)/bin"
if "$bin/psql" -d factory_control -c '' 2>/dev/null; then
  "$bin/pg_dump" factory_control > ~/factory_control-$(date +%Y%m%d-%H%M%S).sql
else
  "$bin/createdb" factory_control
fi
```

The copy holds the tasks' prompts and results, so it stays on this Mac.

## 3. Open the two tabs

| Tab | Folder | Command |
| --- | --- | --- |
| `control-plane` | `mindstack-factory-control-plane` | `./factory-control-plane serve` |
| `runner` | `mindstack-factory-runner` | `./factory-runner setup`, then see step 4 |

`serve` is ready when it logs `control plane ready`. `setup` skips what is done already;
the first time it builds the microVM image, which takes about 4 minutes, and asks the
developer to sign in.

Use the terminal's own way to open a tab, so that the developer sees it. Do not start
either one hidden in the background of a Claude Code session: it would end with the
session, and `setup` needs somebody to type.

**In [Rex](https://www.superlogical.com/rex/download),** which sets `REX_BLOCK` in its terminals, run in the folder above both:

```sh
(cd mindstack-factory-control-plane && rex run --label control-plane --keep-open --focus=false -- ./factory-control-plane serve)
(cd mindstack-factory-runner && rex run --label runner -- "$SHELL" -ic './factory-runner setup; exec "$SHELL"')
```

The second leaves a shell in the tab, for the commands of steps 4 and 5.

Rex changes often: if an option is refused, read `rex run --help`. `rex capture -b
control-plane --trim` shows what a tab says. Do not use it on `runner` while the
developer signs in or pastes a token.

**Anywhere else,** if you have no tool that opens a tab, give the developer the two
commands to paste into tabs of their own.

## 4. Connect them

`./factory-runner status` in the runner's folder says whether this Mac is connected. If it
has a control plane already, go to step 5. Otherwise, in the control plane's folder,
with the developer's name:

```sh
./factory-control-plane user add <name>     # the first time
./factory-control-plane enroll-code <name>  # works for 10 minutes
```

It prints a command for a Mac that has the runner, `factory runner enroll -url ... -key ... CODE`.
The developer runs that in the `runner` tab, **starting with `./factory-runner enroll`**, and
answers its question.

If the name has a connected Mac already, the new one waits and prints a `runner approve` command
with this Mac's fingerprint. The developer runs that in the control plane's folder, starting with
`./factory-control-plane`, and answers too. Control planes up to v0.1.1 ask this of every Mac.

## 5. Start the runner and check

In the `runner` tab, and leave it open:

```sh
./factory-runner start
```

In another one:

```sh
./factory-runner status                     # in the runner's folder: "connected"
./factory-control-plane runner list         # in the control plane's folder: "connected"
```

If both say so, it is set up. Then give it a task, with the developer's agreement, as it
uses their Claude subscription:

```sh
./factory-control-plane task start -user <name> <owner/repo> "Say what this repository does. Change nothing."
./factory-control-plane task watch <the id it printed>
```

The web page is the other way: `./factory-control-plane user password <name>` prints a password
once, for the developer only. They sign in with it at http://127.0.0.1:8081.

## If it does not work

| What you see | Do |
| --- | --- |
| `address already in use` | Another `serve` has port 8080. Find it with `lsof -nP -iTCP:8080 -sTCP:LISTEN`, and ask before you stop it |
| `already enrolled with ...` | The Mac has a control plane. Ask before `./factory-runner unenroll` |
| `update the control plane first`, or `update it` about the runner | One of the two is older. Do step 2 again, and check that you use `./factory-runner` |
| The code has expired | `enroll-code` again: a new code cancels the old one |
| `connect: connection refused` from Postgres | `brew services start postgresql@16` |
| `the runner is already running` | It runs in another tab or in the background: see step 1 |

More is in the README of [the runner](../README.md) and of
[the control plane](https://github.com/foobatman/mindstack-factory-control-plane#readme).
