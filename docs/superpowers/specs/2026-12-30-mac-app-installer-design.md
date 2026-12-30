# A Mac installer that needs no Terminal

## Why

People who are not developers should install the runner once and forget it. It already stays on
in the background (`factory runner background on`), but installing and setting it up happens in
Terminal.

## What the owner decided

- A `.pkg` for Mac users, **next to** the terminal binary, which stays as it is.
- Mac only. A systemd service and signing in on a remote VM come later.

## Design

- **`factory-runner-darwin-arm64.pkg`** puts `Factory Runner.app` in `/Applications` and opens it.
  macOS asks for an administrator's password for that. The runner itself never runs as root.
- **The app** is one small window in Swift. It has a copy of `factory-runner` in it and holds no
  logic: it runs `factory-runner app setup`, shows what that says and passes on what is typed.
- **Setup:** paste the command from the control plane, confirm its address, wait for the image,
  sign in to Claude, isolation checks, background runner on. Steps that are done are skipped, so
  "Try again" goes on where it stopped.
- **The pasted command is read, never run.** Only `-url`, `-key` and the code are taken from it.
- **Signing in to Claude:** `claude setup-token` runs in the sign-in microVM as before, but with
  a terminal that the runner makes and reads. The address is opened in the browser only if it is
  https on claude.ai or claude.com, as it comes from the guest. The person pastes the code. The
  token is taken from the output, and goes to the secrets folder and nowhere else.
- **Afterwards** the window shows whether the runner is on and connected, with buttons to turn it
  on or off, connect, and get the newest installer. Closing it changes nothing.
- **Update:** opening a newer installer replaces the app, which restarts a background runner that
  still runs the older version. `factory runner update` stays for the terminal binary.
- **Both on one Mac** share `~/.mindstack-factory` and the one background service. The app does not
  take over a service that belongs to the terminal binary, unless the person turns it on there.

## Second request: logo and menu bar

- **The logo** is the web page's M, as the icon of the app and in the installer's window
  (`packaging/app/icon.svg`). A file icon on the `.pkg` itself does not survive a download.
- **"Show in the menu bar"** is a choice in the window, off at first. With it the app stays open
  without its window and opens at login, as an item with: start or stop, update, open the window,
  remove.
- **Always on (third request).** Opening the app turns the background runner on, unless the person
  stopped it. "Stop" ends whichever runner is on, also one from Terminal, and it then stays off
  until "Start".
- **Update** fetches the newest installer, checks it against the release's checksums and opens it.
- **Everything else is for the terminal.** So the installer also makes `factory` work there, with
  links in `/usr/local/bin`, unless something else has those names.

## Approaches

1. A window that drives the existing program (chosen): no Terminal, and one copy of the logic.
2. A `.pkg` that opens Terminal for the questions: much smaller, but not for these people.
3. A page served to the browser: needs an open port on the Mac, which the rules forbid.

## Signing

Without an Apple Developer account the installer is not signed, and macOS blocks a downloaded
copy until the person allows it in System Settings > Privacy & Security. The packaging script
signs and notarizes when it is given the names of the certificates. That part cannot be tried
before there is an account.

## Not now

Linux, remote VMs, updates by themselves, repositories and GitHub tokens in the app.
