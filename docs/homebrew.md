# Homebrew and the background runner

## For a developer

```sh
brew install foobatman/tap/factory-runner   # installs the command `factory`
factory setup                               # image, sign-in, repos, GitHub token, checks
brew services start factory-runner          # setup offers to do this
factory status                              # running? what is missing? which tasks?
factory logs -f
```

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

`packaging/homebrew/formula.sh` writes a formula from a release's tag and
`SHA256SUMS`; `publish.sh` commits it to the tap. There is one
package, `factory-runner`, and it always points at the last release published:
`build.yml` updates it on every push to `main` with a release candidate, and
`release.yml`, started by hand, with `v<VERSION>`. Raise `VERSION` right after a
release, or later release candidates sort before it.

Until these three things exist, releases are published and the tap step is
skipped:

1. A public repository `foobatman/homebrew-tap` with at least one commit.
2. A GitHub environment `release` in this repository, limited to the `main`
   branch.
3. In that environment, a secret `HOMEBREW_TAP_TOKEN`: a fine-grained token
   limited to `homebrew-tap`, with Contents set to read and write.

The release files must stay public, or `brew` cannot download them.
