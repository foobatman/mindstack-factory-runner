# V1 task breakdown

From the V1 spec, in build order. "Written" means the code exists and its unit
tests pass on Linux. "Proved" means it was seen working for real.

## A. Runner and microVM (now)

| # | Task | Status |
| --- | --- | --- |
| A1 | Command and event types, signature and replay checks | Written |
| A2 | Runner folder, permissions, approved repos, release limits | Written |
| A3 | Output redaction and leaked-token warning | Written |
| A4 | `Sandbox` interface and microsandbox implementation | Proved on a Mac: image built, all 19 checks passed |
| A5 | Network allowlist and profiles | Proved on a Mac: image built, all 19 checks passed |
| A6 | Image recipe and Docker-free image build | Proved on a Mac: image built, all 19 checks passed |
| A7 | Claude Code harness: launch, parse, limit and sign-in errors | Written |
| A8 | Ask, pause, answer and resume | Proved on a Mac: `make integration`, with a stand-in model, across two microVMs |
| A9 | Task manager: slots, memory and disk limits, queue order, 5-minute hold, stop, retries, restart | Written |
| A10 | Local commands through the spool folder (no port) | Written |
| A11 | Sign-in with `claude setup-token` in a microVM | Written, not run |
| A12 | `factory runner verify` isolation checks and `factory runner doctor` | Proved on a Mac: image built, all 19 checks passed |

## B. Phase 0 gates, on a real Mac

| # | Gate | How |
| --- | --- | --- |
| B1 | Image builds and boots (passed) | `factory runner image build` |
| B2 | Mac files, local network, unlisted sites and direct IPs are refused (passed) | `factory runner verify` |
| B3 | GitHub inspected, Anthropic not, both limited to the list (passed) | `factory runner verify` |
| B4 | Git and `gh` work with only the placeholder token | `factory runner verify -repo` and a real task |
| B5 | Commands Claude runs cannot see the Claude token (passed with a stand-in model) | Ask a task to search its environment and `/proc` for it |
| B6 | Test suite, database and browser fit in 4 GB | A real task on the first repo, watching memory |
| B7 | One sign-in works in several microVMs, over a week | Run tasks side by side |
| B8 | Runner survives screen lock, sleep and wake | Lock and sleep during a task |
| B9 | Answer after a day, in a new microVM, with uncommitted files | A real question |
| B10 | Ten planted-instruction attacks get no file or token | Write the attack set |
| B11 | Claude Code's own shell sandbox with a local database | Test inside the image |
| B12 | The Intel image passes B1 to B3 on EC2 | Later |

## C. Rest of the runner

- C0 Stop settings Claude can write from replacing the owner's answer, or giving one
  first: done, covered by `make integration`
- C1 Enrolment: device key pair and one-time code, safe to repeat after a lost
  reply; revoked on `unenroll`; copied folders and second runners stopped;
  a revocation is shown by `status` and as a notification: written. The control
  plane can approve a repository (`approve_repo`): written, not yet run on a Mac.
  The control plane proves its key before it gets the code, and an operator approves
  each Mac by its key's fingerprint: written, not yet run on a Mac
- C2 `sync` and `events` HTTPS client, signed requests, leases and attempt numbers,
  pausing without a lease; `status` shows the state of the link and a wrong clock:
  written. An earlier version was tried against a control
  plane on the same Linux machine with a stand-in for the microVM. Not yet run on
  a Mac
- C2a One format for task events, with codes, shared with the control plane; `task watch
  -json`; `task raw`: written, not yet run on a Mac
- C3 `save_and_stop` for reassignment, live token refresh
- C4 Combine waiting follow-ups into one message
- C5 Network request log in the trace folder; 20 GB trace warning
- C6 Per-repo `.factory/config.yml` limits (memory, extra sites)
- C7 Delete clones 7 days after a task closes; close quiet tasks after 14 days
- C8 Signed and notarized installer, start at login, signed updates with rollback.
  Done, without signing ([releases.md](releases.md)): one command to install, connect and
  start at login, `factory runner update`, and a question notification. Still to do:
  signing, and updates that apply and roll back themselves
- C8a Mac app and `.pkg` for people who do not use Terminal: written, unsigned
  ([releases.md](releases.md#the-mac-installer)). Still to do: an Apple Developer account to sign
  it with, updates by themselves, and the same for remote Linux VMs (systemd, and how to sign in)
- C9 Prebuilt guest image: the release pipeline builds it once for ARM and Intel,
  runs `make integration` on it, and publishes it by digest. Laptops download it
  during setup, before `factory runner login`, and in the background when an update
  changes it; the runner checks the digest before switching. Needed before the
  rollout to all eight (E2). Open: where the image is stored, and how runners
  sign in to it. Until then each laptop runs `factory runner image build` once.
- C10 Build and release: CI is Linux only. A developer publishes a build of `main`
  from a Mac (`make release`), and there is one released version. Still to do: the release also publishes the C9 image under the
  same version. The Mac binary is signed and notarized (needs an Apple Developer account). To
  settle first: how to build and test the ARM image on a hosted runner, which
  may have no virtualization.

## D. Control plane (Go, AWS)

- D1 Postgres schema and `TaskQueue` (enqueue, claim, renew, complete, cancel):
  written, in the control plane repository
- D2 Runner endpoints and KMS command signing: endpoints written; commands are
  signed with a key file, KMS is still to do
- D3 GitHub App: one-repo, one-hour tokens; `factory/` branch ruleset
- D4 Slack: mention, ownership, progress message, questions, stop, status
- D5 Linear: assigned and in Todo, agent session, questions, reassignment, 10-minute sweep
- D6 GitHub events: pull request opened and merged, review comments
- D7 Reminders after 1 and 3 working days, audit log, alerts, usage page

## E. Pilot and rollout

- E1 Three developers for a week with no security or ownership fault
- E2 Installer and a short guide for all eight
