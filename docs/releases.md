# Installing, the background runner, and releases

People install and update the runner with
[`install.sh`](https://github.com/foobatman/homebrew-factory/blob/main/install.sh) of the
`homebrew-factory` repository, whose README says how. That repository also has the `factory`
command, which runs `factory-runner` as `factory runner`.

## What the installation does

`install.sh` puts `factory` and `factory-runner` in `~/.local/bin` and runs `factory runner
setup`. Setup does only what is missing, so the same command can be run again:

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

## Publish a release

**Merging publishes nothing**, because CI is Linux only. On an Apple silicon Mac with a
clean, up-to-date `main`, and with the runner stopped:

```sh
make release
```

It checks that the Linux tests passed on that commit, runs `make check-mac` (unit and
isolation tests, release archive, installation), shows the version and commit, and asks. On
yes it publishes those files, using your `gh` sign-in. The Linux programs, for Intel and ARM,
are built meanwhile by GitHub (`linux.yml`), because the runner uses C code. **There is one kind of release:
everybody who installs or updates from then on gets it.** So try a build from source first
(`make build`, then `./factory-runner start`).

A version is `v<VERSION>.<n>`, one above the last one published, such as `v0.1.7`. Raise
`VERSION` (`0.1` to `0.2`) when an update needs something from the user.

**If a release is bad**, fix it on `main` and publish again. Until that is ready, mark the
one before it as the latest, and new installations and updates get that:
`gh release edit <version> --latest`.

The files are `factory-runner-darwin-arm64.tar.gz`, `factory-runner-linux-amd64.tar.gz`,
`factory-runner-linux-arm64.tar.gz` and `SHA256SUMS`. The installer finds them
by these names, so do not change them. They must stay public.
