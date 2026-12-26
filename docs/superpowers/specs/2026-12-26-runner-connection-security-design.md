# Closing gaps in how runners connect

Status: approved on 26 December 2026. Built: 3a, 3b, 3c and 3e. Reviewed a second time on 26
December 2026 against the code of runner PR 8 and control plane PR 1
(`claude/project-thread-2ty78r`), which added part 3 and changed parts 1 and 2.
Parts 1 and 2 wait for those pull requests to merge, because they change the same
files and the database schema.

## Intent

Make it reasonable to connect a second developer. Today:

- a leaked enrollment code lets a stranger in as that developer, and replaces the
  developer's real Mac at once;
- the runner sends the code before it knows who it is talking to;
- a task that has been taken over by planted instructions can do more than the
  documents say (part 3).

Also check in a security document that stays true as the code changes.

**Deferred by the owner (26 December 2026):** protecting the Mac's signing key,
such as in the Secure Enclave. A compromised laptop is compromised anyway. The
key stays a file, listed as a known gap.

**Not in this work, but required before the control plane leaves this Mac:** its
signing key in KMS, TLS, a VPN and limits per address (gaps 1 and 5). They need
AWS. Until then `serve` will refuse to listen beyond this computer unless `-url`
gives an https address; today it only warns.

**Not goals:** Slack; an independent security test, which is still needed.

## Threats

| Threat | Today | After |
| --- | --- | --- |
| A code leaks and someone enrolls first | Gets the developer's tasks; the real Mac is cut off | Gets nothing without approval; the real Mac keeps working |
| A developer is sent to a fake control plane | The code and the Mac trust it | Refused before the code is sent, if the key is built in |
| Someone sends a complete fake command (their address and their key) | Looks normal | With a built-in control plane, needs `-url` and `-key` and prints a warning |
| The runner's folder is copied to another computer | The copy can sign; found when both run | No change |
| Malware runs as the developer on the Mac | Can read and copy every secret | No change |
| The control plane, or its database, is taken over | Can give work to every Mac | No change. KMS does not help here: the server signs whatever commands the database holds |
| Planted instructions take over a task | See part 3 | Smaller, not gone |

## 1. A new Mac waits for approval

**Approaches.** (a) Enroll as before but *pending*, then approve: chosen. It
needs one new state and reuses the signed link. (b) Approve the code before it is
used: nobody has seen the Mac yet, so it proves nothing. (c) Approve inside the
enroll command with a second code: two secrets sent the same way leak together.

**Flow.**

1. `factory runner enroll` succeeds and prints this Mac's key fingerprint
   (`protocol.Fingerprint` of its public key) and "waiting for approval".
2. The operator runs `factory control-plane runner approve <fingerprint>`, typing
   what the developer reads out, in person or on a call. It must not come by the
   channel that carried the code: whoever reads that channel could send their own. It shows owner, Mac name, version and which Mac
   it replaces, and asks y/N. Taking the fingerprint as the argument, not a runner
   ID, means the comparison cannot be skipped. Only a full, exact match counts.
3. The runner learns it from its next sync, and notifies.

**Rules.**

- Schema 5: `runners.approved_at`. Existing runners count as approved.
- The check is in one place, before any call is handled (`Server.signed`), so a
  call added later is refused by default. A pending runner may only sync, which
  answers `awaiting_approval` and changes nothing else, and unenroll. Its
  requests are limited to 8 KiB.
- Enrolling revokes nothing. **Approval** revokes the developer's old runner and
  stops its tasks, as enrolling does today.
- At most one approved and one pending runner per developer. A newer pending one
  replaces the older. Pending lapses after 24 hours.
- `runner list` shows pending ones first; the server logs each one. Slack later
  asks the developer directly.
- A pending runner that unenrolls cannot cancel the developer's unused codes, as
  revoking a runner does today. A stranger could otherwise keep the real Mac out.
- A lost or stolen Mac must be revoked at once, not left until the next approval.
- `runner revoke` rejects a pending runner. `enroll-code` says the old Mac is
  replaced *at approval*.
- `factory runner status` says "waiting for approval" with the fingerprint.
- An older runner would show "connected" and get no work. With one developer,
  upgrading both sides together is enough.

Until Slack exists, approval is by whoever has the control plane's terminal.

## 2. The runner checks the control plane before sending the code

**Approaches.** (a) A challenge before enrolling: chosen. (b) Compare the key in
the enroll reply with a pinned one: simpler, but the code has already been sent.
(c) Rely on TLS alone: does not help a developer given the wrong address.

**Flow.** New unsigned call `/v1/runner/hello` with a random nonce. The server
returns its public key, its own address (`-url`, else the one it saved) and a
signature over `factory-identity-v1`, the address and the nonce. The runner checks
that the key's full SHA-256 is the expected one, that the signature is good and
that the address is the one it contacted. Signing the address stops a fake server
from passing the challenge on to the real one. The label keeps the signature from
passing as a command. The runner saves the key it has just checked, and refuses an
enroll reply that names another. The call has its own rate limit, since anyone can make it.

**Where the expected key comes from.**

- Built into the release: `make` variables `CONTROL_PLANE_URL` and
  `CONTROL_PLANE_KEY`, empty by default. Developers then run
  `factory runner enroll <code>`. Another address needs `-url` and `-key`, and
  prints a warning.
- Otherwise `-key <pin>`, which `enroll-code` includes in the command it prints.
- With neither, `enroll` refuses, on this computer too: another program can
  listen on the port while the control plane is down. `enroll-code` prints the
  whole command, so nobody has to type the pin.

The pin is the base64url SHA-256 of the key (43 characters), made to be copied.
The short fingerprint stays for people.

**Changing the control plane's key** (which moving to KMS does) means building a
new release and enrolling again. Doing KMS before adding developers avoids that.
Automatic hand-over to a new key is not built.

## 3. What a taken-over task can do

The microVM boundary and the site list held up in the review. These did not. "Seen"
means it was reproduced; "read" means it follows from the code and has not been
run in a microVM. 3a, 3b and 3c were then seen in one, in CI.

| # | Gap | How sure | Fix |
| --- | --- | --- | --- |
| a | **DNS is a way out.** The network allows DNS lookups of any name, so a task can send data to anyone as `<data>.attacker.example`, past the site list | Seen, in a microVM: `example.com` resolved | Built first, with the owner's go-ahead. Drop `AllowDNS()`: a site's own rule already allows looking up its name. New isolation check: an unlisted name does not resolve |
| b | **A task can take over its own next run.** `PrepareScript` runs as root and changes the owner of `/task/claude/projects`, which Claude can replace with a link to `/opt/factory` or `/etc`. It could then forge the owner's answers | Seen, in a microVM | Make `/task/claude` root's, refuse links there, `chown -h`. New case in `TestProtectedFiles` |
| c | **The Mac can be made to run out of memory.** The conversation file's size is checked and then it is read without a limit, and some files report no size | Seen, in a microVM: 2,466 bytes read past a limit of 64 | Read at most the limit, and only a regular file |
| d | **Progress events have no limit.** 5,000 lines gave 5,003 events and 35 MB, on the Mac's disk and then in the control plane's database | Seen, with the fake provider | At most 2,000 progress events a turn, then one warning; results and questions always pass. The control plane has its own limit for each task |
| e | **The microsandbox runtime is not checked** when it is downloaded, and it runs on the Mac itself, outside any microVM. The image's Node checksum comes from the same server as Node | Read | Pin the SHA-256 of both in the repository |
| f | **One GitHub token serves every approved repository.** A task on one can change the others, push to `main`, merge, and approve other people's pull requests. "Work only on your own branch" is an instruction, not a limit | Read | A token for each repository (`github-token -repo owner/name`), and a warning when one token serves several. Later, the GitHub App's one-hour tokens |
| g | **The control plane can stop tasks started on the Mac.** Its `drain` command also refuses local ones, against what the documents say | Seen | A remote drain applies to the control plane's tasks only |

**Settings only the owner can change.** `main` is not protected in either
repository, so any token that can write to them, a task's included, can push to it.
Require a pull request for `main` in both, and in every repository given to the
factory. Turn on immutable releases for the runner, because its release files can
be replaced today, and secret scanning for the control plane.

**What stays open**, and goes into the security document:

- A task can send what it knows to an allowed site under someone else's account,
  such as a GitHub gist. The site list cannot tell accounts apart.
- What a task pushes may run in GitHub Actions at once, with that repository's
  secrets and no site list. Such secrets belong in environments that need approval.
- The Claude sign-in is inside the microVM. Commands could not read it in the
  routes tried here (environment, `/proc`, links to it, the Read and Grep tools),
  which is not proof.
- Whoever can write to the control plane's database can do everything its operator
  can. Nothing records which operator did what until the audit log exists.
- Releases are built on one person's Mac and are not signed by Apple.

## 4. The security document

`docs/security.md` in the control plane repository, with a link from the runner's
README and `CLAUDE.md`. It describes the code as it is:

1. What is protected, and from whom.
2. The boundaries: developer's Mac, microVM, control plane, GitHub, Claude.
3. Each protection, where the code enforces it and which test checks it.
4. **Known gaps**, each with its risk and what would close it: those left open in
   part 3, the Mac's signing key in a file (deferred), the control plane's key in a
   file, no TLS or per-address limits yet, approval by one operator, takeover of the
   control plane, tokens readable by programs on the Mac, planted instructions
   untested, no independent review.
5. What to do when a Mac is lost or a code, key or token leaks.
6. How it is kept true.

Both `CLAUDE.md` files get the rule: a change that affects any of this updates
`docs/security.md` with it, in the same pull request, or in a paired one when the
change is in the runner.

Both repositories are public, so the known gaps are too. The owner accepted that.

## Delivery

Each with tests first, and `make check-mac` before a runner pull request.

1. **Runner, now:** 3a, 3b, 3c and 3e. They touch no file that the display pull
   requests change. 3a and 3b must be proven in a real microVM, by `make integration`.
2. **Runner, after the display pull requests merge:** parts 1 and 2, 3d, 3f and 3g.
3. **Control plane, after that:** parts 1 and 2, its limit for 3d, the `serve`
   refusal and `docs/security.md`.
