# Closing three gaps in how runners connect

Status: proposed, not approved, nothing built. The code waits for runner PR 8 and
control plane PR 1 to merge, because all three gaps change files and the database
schema that those change. This design is written against their branches
(`claude/project-thread-2ty78r`).

## Intent

Make it reasonable to connect a second developer. Today:

- a leaked enrollment code lets a stranger in as that developer, and replaces the
  developer's real Mac at once;
- the runner sends the code before it knows who it is talking to;
- the Mac's signing key is a file that can be copied to another computer.

Also check in a security document that stays true as the code changes.

**Not goals:** moving the control plane's key to KMS, TLS, VPN and limits per
address (gaps 1 and 5, part AWS setup); Slack; an independent security test.

## Threats

| Threat | Today | After |
| --- | --- | --- |
| A code leaks and someone enrolls first | Gets the developer's tasks; the real Mac is cut off | Gets nothing without approval; the real Mac keeps working |
| A developer is sent to a fake control plane | The code and the Mac trust it | Refused before the code is sent, if the key is built in |
| Someone sends a complete fake command (their address and their key) | Looks normal | With a built-in control plane, needs `-url` and `-key` and prints a warning |
| The runner's folder is copied to another computer | The copy can sign; found when both run | The key does not work there |
| Malware runs as the developer on the Mac | Can read and copy every secret | Cannot copy this key, but **can still sign with it there**, and can still read the Claude and GitHub tokens |
| The control plane is taken over | Can give work to every Mac | No change |

## 1. A new Mac waits for approval

**Approaches.** (a) Enroll as before but *pending*, then approve: chosen. It
needs one new state and reuses the signed link. (b) Approve the code before it is
used: nobody has seen the Mac yet, so it proves nothing. (c) Approve inside the
enroll command with a second code: two secrets sent the same way leak together.

**Flow.**

1. `factory runner enroll` succeeds and prints this Mac's key fingerprint
   (`protocol.Fingerprint` of its public key) and "waiting for approval".
2. The operator runs `factory control-plane runner approve <fingerprint>`, typing
   what the developer reads out. It shows owner, Mac name, version and which Mac
   it replaces, and asks y/N. Taking the fingerprint as the argument, not a runner
   ID, means the comparison cannot be skipped.
3. The runner learns it from its next sync, and notifies.

**Rules.**

- Schema 5: `runners.approved_at`. Existing runners count as approved.
- A pending runner gets no task and no command, and its events are refused. Its
  syncs are accepted, answered with `awaiting_approval`, and renew nothing.
- Enrolling revokes nothing. **Approval** revokes the developer's old runner and
  stops its tasks, as enrolling does today.
- At most one approved and one pending runner per developer. A newer pending one
  replaces the older. Pending lapses after 24 hours.
- `runner list` shows pending ones first; the server logs each one. Slack later
  asks the developer directly.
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
passing as a command. The call has its own rate limit, since anyone can make it.

**Where the expected key comes from.**

- Built into the release: `make` variables `CONTROL_PLANE_URL` and
  `CONTROL_PLANE_KEY`, empty by default. Developers then run
  `factory runner enroll <code>`. Another address needs `-url` and `-key`, and
  prints a warning.
- Otherwise `-key <pin>`, which `enroll-code` includes in the command it prints.
  Required for any address but this computer's.
- With neither, on this computer only, behaviour is as today.

The pin is the base64url SHA-256 of the key (43 characters), made to be copied.
The short fingerprint stays for people.

**Changing the control plane's key** (which moving to KMS does) means building a
new release and enrolling again. Doing KMS before adding developers avoids that.
Automatic hand-over to a new key is not built.

## 3. The Mac's key lives in the Secure Enclave

**Approaches.**

| | Apple Developer account | Notes |
| --- | --- | --- |
| (a) CryptoKit, keeping the key's wrapped form in `secrets/`; Swift linked into the runner: **proposed** | Not expected | Documented API. The build needs `swiftc` (in the command line tools) |
| (b) The same in a separate helper program | Not expected | No mixed linking, but a second binary to install and protect |
| (c) Security framework from C, restoring the key from its `toid` attribute | Not expected | No Swift, but `toid` is undocumented |
| (d) A permanent keychain key | **Yes**, with a provisioning profile | Also limits which programs can use the key |

"Not expected" rests on reports from other projects, not on a run of ours:
`spikes/secure-enclave/run.sh` tests it on the Mac (build, ad-hoc signature, an
upgrade keeping the key, a LaunchAgent with the screen locked). If it fails, the
choice is between (d) and staying with the file.

(d) is the only one that also stops other programs on the same Mac from using the
key. It is worth revisiting if the company gets a developer account and
signs releases.

**Design for (a).**

- The key is made with "after first unlock, this device only" and no Touch ID, so
  a background runner can sign while the screen is locked.
- `uplink` signs through an interface with two keys behind it: Enclave (macOS)
  and file (Linux, and tests). `protocol` gets a way to sign a request with it:
  the key hashes the message itself, so `protocol` passes the message and not its
  digest. Nothing changes on the wire.
- The pending-enrollment key is made the same way, so a lost reply still works.
- On a Mac there is no silent fall back to a file: enrolling fails and says why.
- A Mac enrolled with a file key keeps working until it enrolls again, and
  `status` says which kind it has. After this change everyone enrolls again once.
- The control plane cannot check where a key lives (no attestation for a command
  line program), so it does not record or decide anything by it.
- A Swift library is linked only on macOS, so Linux CI does not build it.
  `make check-mac` does, and tests the key.

## 4. The security document

`docs/security.md` in the control plane repository, with a link from the runner's
README and `CLAUDE.md`. It describes the code as it is:

1. What is protected, and from whom.
2. The boundaries: developer's Mac, microVM, control plane, GitHub, Claude.
3. Each protection, where the code enforces it and which test checks it.
4. **Known gaps**, each with its risk and what would close it: the signing key in
   a file, no TLS or per-address limits yet, approval by one operator, takeover
   of the control plane, tokens readable by programs on the Mac, the Claude token
   inside the guest, planted instructions untested, no independent review.
5. What to do when a Mac is lost or a code, key or token leaks.
6. How it is kept true.

Both `CLAUDE.md` files get the rule: a change that affects any of this updates
`docs/security.md` with it, in the same pull request, or in a paired one when the
change is in the runner.

Both repositories are **public**, so the known gaps would be public too. The
alternative is to make the control plane repository private.

## Delivery

Two pull requests after the display ones merge: the runner (with `protocol/`
changes) first, then the control plane, which moves to that version and carries
`docs/security.md`. Tests first. `make check-mac` before the runner's.
