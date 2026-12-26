# Homebrew and the background runner

## For a developer

```sh
brew tap foobatman/mindstack-factory https://github.com/foobatman/mindstack-factory-homebrew-tap
brew trust foobatman/mindstack-factory
brew install foobatman/mindstack-factory/factory-runner   # installs `factory runner`
factory runner setup                                      # image, sign-in, repos, GitHub token, checks
brew services start factory-runner                        # setup offers to do this
factory runner status                                     # running? what is missing? which tasks?
factory runner logs -f
```

The first command gives the address because Homebrew finds a tap by itself only
when its repository name starts with `homebrew-`. The second lets Homebrew load
the packages of this tap, including the shared `factory` package they need.

`factory-runner` is the stable release. To test every build of `main`, install
`factory-runner-latest` instead and use that name in the commands below. Both
install the same program, so Homebrew keeps only one of them at a time. To
switch, stop the service and uninstall one, then install the other; your setup
and tasks stay.

`factory runner setup` does only what is still missing, so run it again after an
interruption. `brew services` runs the runner as a LaunchAgent: it runs as you,
from login, never as root.

- **Before setup is finished** the background runner waits and logs why.
- **When Claude asks a question** a Mac notification appears. Its text is fixed;
  `factory runner task watch <id>` shows the question.
- **Stop, restart, log out:** the runner shuts its microVMs down cleanly and puts
  an interrupted turn back in the queue. The formula gives it 90 seconds.
- **Upgrade:** `brew upgrade` leaves the running runner alone. Apply the new
  version with `brew services restart factory-runner`; `factory runner status` says when this
  is needed. A turn that is running then starts again afterwards.
- **Remove:** `brew services stop factory-runner && brew uninstall factory-runner && brew autoremove`.
  `~/.mindstack-factory` holds your sign-in, image and tasks; delete it yourself.

The log is `~/.mindstack-factory/logs/runner.log`, moved to `runner.log.1` at
10 MB. Crashes also reach `$(brew --prefix)/var/log/factory-runner.log`.

## How the `factory` command is shared

`factory` is a small script (`packaging/factory`) that turns `factory runner ...`
into `factory-runner ...`, the way git runs its subcommands. `factory` alone lists
the installed parts. It is a Homebrew package of its own, `factory`, and Homebrew
installs it with whichever part comes first.

Another part, such as `factory control-plane` from its own repository, needs no
change here. Its package must:

- install one program named `factory-control-plane`, and no `factory`;
- have `depends_on "foobatman/mindstack-factory/factory"`;
- be published to the same tap, under a formula name of its own.

This repository publishes the `factory` package, and only when the script changed.

## For a maintainer

**Merging publishes nothing**, because CI is Linux only. To publish a build, on
an Apple silicon Mac with a clean, up-to-date `main`:

```sh
make release
```

It checks that the Linux tests passed on that commit, runs `make check-mac` (unit
and isolation tests, release archive, Homebrew install), shows the version and
commit and asks. On yes it publishes those files as a GitHub pre-release and
points `factory-runner-latest` at them, using your `gh` sign-in. If the tap update
fails, run it again. Stop your runner first, and if Homebrew has the runner
here, run `brew uninstall` for it and for `factory`, then install it again
afterwards.

A version is `v<VERSION>.<n>`, one above the last one published, such as `v0.1.7`.
Raise `VERSION` (`0.1` to `0.2`) when an upgrade needs something from the user.

**To make a build stable**, open Actions, choose `promote`, press "Run workflow"
on `main` and enter its version, or leave it empty for the newest. The files are
not rebuilt: `packaging/promote.sh` checks that the build came from `main`, is
not older than the stable release and matches its checksums. Then it marks the
release as stable and points `factory-runner` at it.

**If a stable release is bad**, fix it on `main` and promote the new build.
Homebrew does not move people back to a lower version.

`packaging/homebrew/formula.sh` writes a formula from a release's tag and
`SHA256SUMS`; `publish.sh` commits it to the tap; `check.sh`, part of
`make check-mac`, installs both packages on your Mac.

`make release` needs only the tap repository (1) and your `gh` sign-in. The
`promote` workflow also needs 2 and 3, and skips the tap while the secret is
missing. You can run `packaging/promote.sh` by hand instead.

1. A public repository `foobatman/mindstack-factory-homebrew-tap` with at least one commit.
2. A GitHub environment `release` in this repository, limited to the `main`
   branch.
3. In that environment, a secret `HOMEBREW_TAP_TOKEN`: a fine-grained token
   limited to `mindstack-factory-homebrew-tap`, with Contents set to read and write.

The release files must stay public, or `brew` cannot download them.
