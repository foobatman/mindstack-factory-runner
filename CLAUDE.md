# CLAUDE.md

The main guide for coding sessions in this repository.

This is the Mindstack factory runner, written in Go. It runs Claude Code on a
developer's Mac inside disposable microVMs
([microsandbox](https://github.com/superradcompany/microsandbox)). The control
plane is a separate repository that imports `protocol/`; Slack and Linear are not
built yet.

Read [docs/architecture.md](docs/architecture.md) before changing how tasks run,
and [docs/tasks.md](docs/tasks.md) for what is done and what comes next.

**Asked to set up, update or start the runner and the control plane on the developer's
own Mac?** Follow [docs/local-setup.md](docs/local-setup.md), and keep to what it leaves to
the developer. The rest of this file is about changing the code.

## 1. Find out what this machine can do

```sh
uname -sm; go version; cc --version; test -w /dev/kvm && echo KVM
```

| Machine | `make test` | `make build` | microVMs and `make integration` |
| --- | --- | --- | --- |
| Mac with Apple silicon | yes | yes | yes |
| Linux with a writable `/dev/kvm` | yes | yes | yes |
| Linux without KVM (most cloud sessions and containers) | yes | yes | **no** |
| Intel Mac | not supported | | |

If microVMs cannot run here, you can still write code and run unit tests. Say
plainly that nothing was verified in a microVM, and name the command that would
verify it.

## 2. Set up the environment

**You need** Go 1.24 or later and a C compiler, because the microsandbox SDK
uses cgo (`CGO_ENABLED=1`).

Mac:

```sh
xcode-select --install     # C compiler; skip if already installed
brew install go
```

Ubuntu:

```sh
sudo apt-get install -y build-essential
# Go: use https://go.dev/dl/ if the distribution's version is older than 1.24
sudo usermod -aG kvm "$USER"   # then sign in again; only for microVMs
```

Then check the setup:

```sh
go mod download
make test
make build
```

**Only for microVM work** (about 10 GB of free disk, and network access to
GitHub releases, Docker Hub, Ubuntu, nodejs.org, npm and Playwright's download
host):

```sh
./factory-runner image build      # downloads the microsandbox runtime, then builds the guest image
./factory-runner verify           # isolation checks, by hand
make integration           # the same checks and more, as tests
```

The image took about 4 minutes to build on a MacBook Air. No Docker is needed,
and `make integration` needs no Claude account or GitHub token.

**Only for running real tasks:** `factory runner login`, `factory runner repo add` and
`factory runner github-token`, as in the [README](README.md). These are the developer's
own credentials. Never ask for them, type them or read them for the developer.

## 3. Commands

| Command | What it does | When |
| --- | --- | --- |
| `make test` | Vet (including integration test files) and unit tests with the race detector | Every change |
| `make build` | Builds `./factory-runner` | Every change to `cmd/` or `internal/` |
| `make pkg` | Packs the Mac app and its installer, on a Mac | Any change to `packaging/app/` or `cmd/factory-runner/app.go` |
| `make check-mac` | What pull request CI cannot test, on a Mac | Once, before opening a pull request |
| `make release` | Publishes `main` to everybody, here and in `homebrew-factory`, from a Mac ([docs/releases.md](docs/releases.md)) | Only when the developer asks |
| `make integration` | Boots real microVMs and checks isolation | Any change to the sandbox, network, image, harness or a pinned version |
| `./factory-runner image build` | Rebuilds the guest image | After anything in `internal/image` changes |
| `go test -run TestName ./internal/runner` | One test | While working |
| `./factory-runner status`, `./factory-runner logs` | Whether a runner is up, and what it did | Before stopping one |

Stop the runner before `make integration`: a starting runner removes every
`mf-` microVM. It may be running in the background (`factory runner status`), and opening the Factory
Runner app turns it on, unless it was stopped there. Never
stop a runner the developer is using without asking.

GitHub Actions:

- `test.yml`, on pull requests and pushes to `main`: `make test` and, on Linux
  with KVM, `make integration`. **CI is Linux only; there is no Mac runner, so do
  not add one.** Merging publishes nothing.

- `linux.yml`: builds the runner for Linux on Intel and ARM. Pull requests check that it
  builds; `make release` starts it for the files of a release.

### Test on a Mac before opening a pull request

Run this once, on a Mac with Apple silicon, when the change is ready and before you
open the pull request:

```sh
make check-mac
```

Do not run it for every commit or later push: it takes minutes, and `make test` is
enough while working. `make release` runs it again before anything is published.

It runs the unit and isolation tests, packs the release archive and installs it
into a temporary folder, and packs and checks the Mac installer. It needs a built image and no runner running (ask before stopping
a developer's). If your
session has no Mac, say plainly in the pull request that it was not run and that
`make check-mac` must be.

`make release` publishes `main` from a Mac. Publishing is the developer's
decision: run it only when asked, never for a commit or a pull request.

## 4. Layout

| Path | Holds |
| --- | --- |
| `protocol/` | Messages shared with the control plane, signing and replay checks |
| `cmd/factory-runner/` | The command line (`commands.go` lists every command): setup, the runner process, task commands |
| `internal/runner/` | Task states, queue, slots, turns, traces |
| `internal/uplink/` | The link to the control plane: enrollment, sync, events and what `status` shows of them |
| `internal/claude/` | How Claude Code is launched and its output read |
| `internal/sandbox/` | The microVM interface and network allowlist; `msb/` is the only code that imports microsandbox |
| `internal/image/` | Files baked into the guest image |
| `internal/isolation/` | Isolation checks, used by `factory runner verify` and the integration tests |
| `internal/config/` | The runner's folder, release limits, memory |
| `packaging/` | The release script and its check, and in `app/` the Mac app (Swift) and its installer. The `factory` command and the installer are in the `homebrew-factory` repository |

At run time everything lives in `~/.mindstack-factory`. `FACTORY_HOME` moves it;
unit tests use that, and integration tests use whichever folder holds the image.

## 5. Rules that must not be broken

- No host folder is shared with a microVM, and no port is opened on the host or
  published from the guest.
- The network is deny by default in both directions. Never add a site to make a
  test pass.
- Never weaken or skip an isolation check. If one fails, fix the cause or report it.
- Stop a microVM cleanly (`msb.shutdownWait`). Killing it loses files the guest
  has not yet written to the task volume.
- A command carries no shell command, file path, program flag or Claude setting.
- Everything from the guest is untrusted: validate it, cap its size, redact it,
  and never use it as a file path or an instruction.
- The enrollment code goes only to a server that has proved the expected key, and
  nothing in a reply counts while this Mac waits for approval.
- Tokens are never written to a guest disk or a log. The GitHub token never
  enters the guest at all.
- `--bare` stays off: it ignores subscription sign-ins.
- While a question is open, send Claude nothing but the answer. A prompt on
  resume drops the paused tool call.

## 6. Conventions

- Go, standard library first. Add a dependency only when it earns its place.
- `gofmt` everything. Table-driven tests where there are several cases.
- Runner behaviour is tested with the fake provider in
  `internal/runner/manager_test.go`, so it needs no microVM.
- Keep microsandbox types inside `internal/sandbox/msb`.
- New exported names get a doc comment. Comments say why, not what.
- A new isolation property gets a check in `internal/isolation`.
- Pinned versions: microsandbox in `go.mod` and `msb.Version`, with its hashes in
  `internal/sandbox/msb/runtime.go`; Claude Code, Playwright and the Ubuntu digest
  in `internal/image/image.go`; Node and its hashes in `provision.sh`. After
  changing one, rebuild the image and run `make integration`.
- Work on a branch. Update `docs/` in the same change as the behaviour.
- A change to how people install, set up, update or remove the runner also updates the
  [factory README](https://github.com/foobatman/homebrew-factory#readme), in a pull request there
  that is merged after the release.
- A change to a protection, a secret, what crosses the network or what a task can
  reach also updates [`docs/security.md`](https://github.com/foobatman/mindstack-factory-control-plane/blob/main/docs/security.md)
  in the control plane repository, in a paired pull request. That includes closing
  or finding a gap, and renaming a test that it names.

## 7. When something fails

| Symptom | Cause and fix |
| --- | --- |
| Build errors such as `undefined: MountSpec` in microsandbox | cgo is off. Install a C compiler; set `CGO_ENABLED=1` |
| `no microVM image` | Run `./factory-runner image build` |
| `an image build is already running` | Wait for the other build, or stop it |
| A microVM will not start on Linux | No KVM, or your user cannot write `/dev/kvm` |
| `failed to store secret` with a DBus error | Linux with no desktop keyring. For tests, `MSB_SECRET_STORE=file make integration` keeps the made-up token in a private file |
| A blocked site answers with `403 network_policy_denied` | Expected: the filter replies instead of closing the connection |
| Claude cannot run any command | The tool list in `internal/claude` or the permission flags changed |
| Claude Code will not start: `bubblewrap is required` | The image is missing `bubblewrap`; rebuild it |
| `the runner did not respond` | `factory runner start` is not open |
