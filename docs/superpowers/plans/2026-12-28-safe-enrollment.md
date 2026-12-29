# Safe Enrollment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Finish the approved security design: a new Mac waits for approval, the runner checks the control plane before it sends the code, and gaps 3d, 3f and 3g close.

**Architecture:** The wire messages live in `protocol/`, so the runner comes first and the control plane then moves to that version. All additions are optional fields or new calls, so `protocol.Version` stays 1.

**Tech Stack:** Go, Postgres 16.

**Spec:** `docs/superpowers/specs/2026-12-26-runner-connection-security-design.md`, parts 1, 2, 3 (d, f, g) and 4

## Global Constraints

- The code is never sent before the control plane has proved the expected key.
- The pin is the base64url SHA-256 of the key's DER, 43 characters. The short fingerprint is for people.
- Existing runners count as approved. An enrolled Mac needs no action after the update.
- Fingerprints, codes and tokens: only the fingerprints may be logged.
- The repository approval change of the other thread lands first if it is ready; its schema version comes before this one's.

## Review Focus

- A fake server that relays the challenge to the real one: refused, because the signed address is not the one contacted. (Tasks 1 and 2)
- An older control plane without the challenge: a message that says to update it, and no code sent. (Task 2)
- A pending runner that revokes itself: the real Mac's code still works. (Task 6)
- Approving while the old Mac is running a task: its tasks stop once, at approval, not at enrollment. (Task 6)
- A turn with more progress than the limit: its question or result still arrives. (Task 4)

## Runner

### Task 1: The challenge, in `protocol/`

**Files:** Create `protocol/hello.go`, `protocol/hello_test.go`; modify `protocol/api.go`, `protocol/errors.go`, `protocol/api_test.go`

**Interfaces, produced:**
- `PathHello = "/v1/runner/hello"`; `HelloRequest{Nonce string}`; `HelloResponse{ControlKey []byte, Address string, Signature []byte}`
- `HelloDigest(address, nonce string) []byte`: SHA-256 of `"factory-identity-v1\n" + address + "\n" + nonce`
- `(*HelloResponse).Verify(pin, address, nonce string) error`; `KeyPin(der []byte) string`; `ValidNonce(string) bool` (32 hex characters)
- `EnrollResponse.AwaitingApproval`, `SyncResponse.AwaitingApproval` (`awaiting_approval`, omitted if false); `CodeAwaitingApproval`, status 403

- [ ] Tests: a good answer passes; another key, another address, another nonce, a changed signature and a command's signature each fail; the pin of a known input is spelled out; the wire names are too.
- [ ] See them fail to compile, implement, `go test ./protocol`, commit.

### Task 2: `enroll` checks the key first

**Files:** Modify `internal/uplink/identity.go`, `cmd/factory-runner/{enroll,commands,main}.go`, `Makefile`; tests beside them

**Interfaces, produced:** `uplink.Enroll(ctx, dir, address, pin, code, version string)`; `controlPlane(url, key string) (address, pin, warning string, err error)` in `cmd/factory-runner`, over `builtinURL` and `builtinPin`

- [ ] Tests: with a wrong key, a wrong address or no challenge call, no enrollment request reaches the server and nothing is saved; an enroll reply that names another key is refused; `controlPlane` without a key fails, with a built-in one needs no options, and warns if they differ from it.
- [ ] Implement; `CONTROL_PLANE_URL` and `CONTROL_PLANE_KEY` in the Makefile; commit.

### Task 3: Waiting for approval

**Files:** Modify `internal/uplink/{link,status,identity}.go`, `cmd/factory-runner/{enroll,main,service}.go`; tests beside them

**Interfaces, produced:** `uplink.Fingerprint(dir) (string, error)`; `Status.Awaiting bool`; `AlertApproved`

- [ ] Tests: `enroll` prints the fingerprint and that approval is needed; `status` says so too while the reply has `awaiting_approval`; commands in such a reply are not applied; the next ordinary reply clears it and alerts once; the runner asks at most every 5 seconds while it waits.
- [ ] Implement, commit.

### Task 4: A limit on progress (3d)

**Files:** Modify `internal/runner/execute.go`; test `internal/runner/limit_test.go`

- [ ] Test: 5,000 lines give 2,000 progress events, one warning and the result. Then implement `maxProgress = 2000` for each turn, commit.

### Task 5: Local tasks and tokens (3g, 3f)

**Files:** Modify `internal/runner/{manager,remote,execute}.go`, `cmd/factory-runner/{commands,main,check,service}.go`; tests beside them

**Interfaces, produced:** `runner.TokenFor(dir config.Dir, repo string) (string, error)`; `runner.RepoToken(repo string) string`, the secret's name

- [ ] Tests: after a remote drain a local start works and runs, a remote one is refused and queued remote tasks stay queued; a repository's own token is used before the general one, whatever the case of its name; `github-token -repo` refuses a repository that is not approved; `repo remove` deletes the token; a general token that serves several repositories gives a warning.
- [ ] Implement, commit.

## Control plane

### Task 6: Pending runners

**Files:** Modify `internal/store/{schema.sql,store,runner}.go`, `internal/server/server.go`, `cmd/factory-control-plane/{main,commands,runners}.go`; tests beside them

**Interfaces, produced:** `Store.Approve(ctx, fingerprint string) (Approval, error)`; `Store.PendingRunner(ctx, fingerprint string)`; `Runner.Pending bool`; state `AwaitingApproval`

- [ ] Tests: enrolling leaves the old runner and its tasks alone; approval revokes it and stops them; every call but sync and unenroll is refused while pending, and sync changes nothing; a second pending runner replaces the first; one older than 24 hours cannot be approved or connect; a pending runner that unenrolls leaves unused codes valid; a partial or unknown fingerprint is refused; an earlier database's runners are approved.
- [ ] Implement, commit.

### Task 7: The challenge, limits and `serve`

**Files:** Modify `internal/server/{server,signer,limit}.go`, `internal/store/queue.go`, `cmd/factory-control-plane/{main,address}.go`; tests beside them

- [ ] Tests: the challenge proves the key and the address, refuses a bad nonce and has its own rate limit; a task keeps at most 20,000 progress events and still takes questions and results; `serve` beyond this computer without an https `-url` fails; `enroll-code` prints `-key` with the pin.
- [ ] Implement, commit.

### Task 8: `docs/security.md`

- [ ] What is protected and from whom, the controls with the test that proves each, the operator's duties, the known gaps. A rule in both `CLAUDE.md` files to update it in the same change, and a link from both READMEs.

## Closing

- [ ] Run the real runner against the real control plane: enroll with a wrong key, enroll, approve, run a task with the stand-in microVM.
- [ ] `make test`, `make build` in both; `make integration` in CI for the runner.
