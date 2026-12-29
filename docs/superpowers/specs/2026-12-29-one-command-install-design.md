# One command to install, one version to release

**Problem.** People who are not developers will run the runner. Today they need Homebrew, a
tap, a trust step, a setup that asks for repositories, and a separate enrollment. Each part
also has two packages and a promotion step.

## Decisions

- **`foobatman/homebrew-factory`** (public, Apache-2.0) holds the `factory` launcher, `install.sh`,
  the Homebrew formulas `factory` and `factory-control-plane`, and the README for both parts. It
  is the tap. The old tap stays, and points to it.
- **Three versions.** The launcher's is in the script (`factory version`). The runner and the
  control plane keep theirs.
- **One released version of each part.** `make release` checks, asks and publishes a stable
  release. No `-latest`, no promotion.
- **The runner has no Homebrew package.** The operator sends one line, which `enroll-code` prints:
  `curl -fsSL https://raw.githubusercontent.com/foobatman/homebrew-factory/main/install.sh | sh -s -- -url URL -key KEY CODE`
- **The installer** needs no administrator. It checks for an Apple silicon Mac and 20 GB free,
  downloads the launcher and the runner, checks their SHA-256, puts them in `~/.local/bin`, adds
  that to `PATH` in `~/.zprofile` if it is missing, and runs `factory runner setup` with its
  arguments and the terminal as input. Running it again updates and goes on.
- **Setup** enrolls first, since a code lasts 10 minutes. Then image, sign-in (it runs in a microVM, so after the image), isolation checks,
  background start. It asks for repositories and a GitHub token only on a Mac without a control
  plane. It ends with the approval command, if the Mac still waits.
- **Background:** `factory runner background on|off`, a LaunchAgent of the user.
  `factory runner update` runs the installer again and restarts the background runner.

- **Linux,** Intel and ARM: both parts are published, and the installer works there. The runner
  needs KVM, and has no background service there yet.

## Security

- The installer trusts GitHub and HTTPS. `SHA256SUMS` comes from the same release, so it catches
  damage and not a taken-over account. This is a known gap until releases are signed.
- The command names the control plane, as before. `enroll` still shows the address and asks.
- Nothing changes in approval: a new Mac gets nothing until its fingerprint is read out.

## Not now

GitHub access for people who are not developers (a GitHub App), hosting, Apple signing.
