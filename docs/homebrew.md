# Homebrew and the background runner

## For a developer

```sh
brew tap foobatman/mindstack-factory https://github.com/foobatman/mindstack-factory-homebrew-tap
brew install foobatman/mindstack-factory/factory-runner   # installs the command `factory`
factory setup                               # image, sign-in, repos, GitHub token, checks
brew services start factory-runner          # setup offers to do this
factory status                              # running? what is missing? which tasks?
factory logs -f
```

The first command gives the address because Homebrew finds a tap by itself only
when its repository name starts with `homebrew-`.

`factory-runner` is the stable release. To test every build of `main`, install
`factory-runner-latest` instead and use that name in the commands below. Both
install the same command, so Homebrew keeps only one of them at a time. To
switch, stop the service and uninstall one, then install the other; your setup
and tasks stay.

`factory setup` does only what is still missing, so run it again after an
interruption. `brew services` runs the runner as a LaunchAgent: it runs as you,
from login, never as root.

- **Before setup is finished** the background runner waits and logs why.
- **When Claude asks a question** a Mac notification appears. Its text is fixed;
  `factory task watch <id>` shows the question.
- **Stop, restart, log out:** the runner shuts its microVMs down cleanly and puts
  an interrupted turn back in the queue. The formula gives it 90 seconds.
- **Upgrade:** `brew upgrade` leaves the running runner alone. Apply the new
  version with `brew services restart factory-runner`; `factory status` says when this
  is needed. A turn that is running then starts again afterwards.
- **Remove:** `brew services stop factory-runner && brew uninstall factory-runner`.
  `~/.mindstack-factory` holds your sign-in, image and tasks; delete it yourself.

The log is `~/.mindstack-factory/logs/runner.log`, moved to `runner.log.1` at
10 MB. Crashes also reach `$(brew --prefix)/var/log/factory-runner.log`.

## For a maintainer

**Every push to `main`** (`build.yml`) runs the Linux tests, publishes the build as a
GitHub pre-release and points `factory-runner-latest` at it. Its version is
`v<VERSION>.<run number>`, such as `v0.1.42`. Numbers can skip, because builds of
other branches count too. Raise `VERSION` (`0.1` to `0.2`) when an upgrade needs
something from the user.

**To make a build stable**, open Actions, choose `promote`, press "Run workflow"
on `main` and enter its version, or leave it empty for the newest. The files are
not rebuilt: `packaging/promote.sh` checks that the build came from `main`, is
not older than the stable release and matches its checksums. Then it marks the
release as stable and points `factory-runner` at it.

**If a stable release is bad**, fix it on `main` and promote the new build.
Homebrew does not move people back to a lower version.

`packaging/homebrew/formula.sh` writes a formula from a release's tag and
`SHA256SUMS`; `publish.sh` commits it to the tap; `check.sh`, part of
`make check-mac`, installs both packages on a developer's Mac.

Until these three things exist, releases are published and the tap step is
skipped:

1. A public repository `foobatman/mindstack-factory-homebrew-tap` with at least one commit.
2. A GitHub environment `release` in this repository, limited to the `main`
   branch.
3. In that environment, a secret `HOMEBREW_TAP_TOKEN`: a fine-grained token
   limited to `mindstack-factory-homebrew-tap`, with Contents set to read and write.

The release files must stay public, or `brew` cannot download them.
