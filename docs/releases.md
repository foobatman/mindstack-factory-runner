# Setup, the background runner, and releases

How these parts work, for people who change them. How to install, update and remove the
runner is in the [factory README](https://github.com/foobatman/homebrew-factory#readme), and the installer is in that repository.

## What setup does

The installer puts the programs in `~/.local/bin` and runs `factory runner setup`, which does
only what is missing, so the same command can be run again:

1. **Connect,** if it was given a code: first, because a code lasts 10 minutes and the image
   takes longer than some of them. Once this Mac is connected, the code is not used again.
2. **Build the image,** and sign in to Claude, which happens in a microVM.
3. **Repositories and a GitHub token,** only without a control plane. That one approves
   repositories as tasks need them. For private ones, run `factory runner github-token`.
4. **Check the isolation.**
5. **Offer the background runner.**

## The background runner

`factory runner background on` writes a LaunchAgent, `com.mindstack.factory-runner`, and
starts it. It runs as you, from login, never as root. `background off` stops and removes it.

- **Before setup is finished** it waits and logs why.
- **When Claude asks a question** a Mac notification appears. Its text is fixed;
  `factory runner task watch <id>` shows the question.
- **Stop, restart, log out:** the runner shuts its microVMs down cleanly and puts an
  interrupted turn back in the queue. It has 90 seconds.
- **On Linux** there is no background runner yet: have the system, such as systemd, run
  `factory runner start -wait` as you.
- **Update:** `factory runner update` installs the newest release and restarts the
  background runner. A turn that is running then starts again afterwards.

The log is `~/.mindstack-factory/logs/runner.log`, moved to `runner.log.1` at 10 MB. Crashes
also reach `crash.log` there.

## The Mac installer

A release also has `factory-runner-darwin-arm64.pkg`, which `packaging/pkg.sh` makes. It puts
`Factory Runner.app` in `/Applications` and opens it. The app does the same setup as above in a
window, and turns the background runner on. [How](architecture.md#the-mac-app)

- **It does not replace the terminal programs,** and both can be on one Mac. They share the
  sign-in, the tasks and the one background runner, which belongs to whichever turned it on last.
- **Always on:** opening the app turns the background runner on. "Stop" ends whichever runner is
  on, also one that is open in Terminal, and puts its tasks back in the queue. It then stays off,
  also after a login or an update, until "Start". `factory runner background off` does the same
  for the background runner alone.
- **After the install** the app opens, and shows its window when the installer is closed.
- **In the terminal** `factory runner` works too: the installer puts links to the app's program in
  `/usr/local/bin`, unless something else has those names there.
- **Menu bar:** with "Show in the menu bar" the app stays there, also after the next login, to start,
  stop and update the runner.
- **Update:** press "Update to ...", in the app or its menu, which appears when there is a newer
  release. It fetches the installer, checks its checksum and opens it. Afterwards the app
  restarts its background runner if that is still the older version. `factory runner update`
  updates only the terminal programs.
- **Remove:** press "Stop" in the app and switch the menu bar item off, then move the app to the
  Trash and run `sudo rm /usr/local/bin/factory /usr/local/bin/factory-runner`.
- **It is not signed yet.** Whoever downloads it has to allow it once, in System Settings >
  Privacy & Security. To sign it you need an Apple Developer account, its "Developer ID
  Application" and "Developer ID Installer" certificates in the keychain, and
  `xcrun notarytool store-credentials`. Then set `FACTORY_SIGN_APP`, `FACTORY_SIGN_INSTALLER`
  and `FACTORY_NOTARY_PROFILE` for `make release`. **This part has never been run.**

If setup fails in the app, what the steps printed is in `~/.mindstack-factory/logs/setup.log`.

## Publish a release

**Merging publishes nothing**, because CI is Linux only. On an Apple silicon Mac with a
clean, up-to-date `main`, and with the runner stopped:

```sh
make release
```

It checks that the Linux tests passed on that commit, runs `make check-mac` (unit and
isolation tests, release archive, installation), shows the version and commit, and asks. On
yes it publishes those files twice, using your `gh` sign-in, which needs write access to both: here, and in the
public repository [homebrew-factory](https://github.com/foobatman/homebrew-factory/releases) as
`runner-v0.1.9`, where the installer and the app's update find them. If it fails in between, run it again. The Linux programs, for Intel and ARM,
are built meanwhile by GitHub (`linux.yml`), because the runner uses C code. **There is one kind of release:
everybody who installs or updates from then on gets it.** So try a build from source first
(`make build`, then `./factory-runner start`).

A version is `v<VERSION>.<n>`, one above the last one published, such as `v0.1.7`. Raise
`VERSION` (`0.1` to `0.2`) when an update needs something from the user.

**If a release is bad**, fix it on `main` and publish again. Until that is ready, mark the
one before it as the latest, and new installations and updates get that:
`gh release edit runner-<version> --latest --repo foobatman/homebrew-factory`, and
`gh release edit <version> --latest` here, for apps up to v0.1.8.
Only a release of the runner may be the latest one in `homebrew-factory`: the control plane's are there too.

The files are `factory-runner-darwin-arm64.tar.gz`, `factory-runner-darwin-arm64.pkg`, `factory-runner-linux-amd64.tar.gz`,
`factory-runner-linux-arm64.tar.gz` and `SHA256SUMS`. The installer script and the app's update find them
by these names, so do not change them. They must stay public.

**Apps up to v0.1.8 look for updates in this repository.** Making it private cuts off every Mac that
still has one of them, so wait until all have v0.1.9 or later. The control plane's build also downloads this
repository's `protocol/`, and would need access to it.
