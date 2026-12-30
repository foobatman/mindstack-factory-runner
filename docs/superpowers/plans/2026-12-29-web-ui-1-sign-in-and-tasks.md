# Web UI 1: Sign In, Run and Watch Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A person signs in and runs tasks on their own Mac from the browser.

**Architecture:** `internal/web` serves embedded pages and a JSON API on a second listener, over the existing store. No runner change.

**Tech Stack:** Go standard library, Postgres (pgx), plain HTML, CSS and JavaScript.

**Spec:** `docs/superpowers/specs/2026-12-29-web-ui-design.md` (runner repository)

## Global Constraints

- Repository: `mindstack-factory-control-plane`. `make test` after every task (Postgres at `TEST_DATABASE_URL`).
- No new Go dependency, no Node, no build step for pages.
- Web listener default `127.0.0.1:8081`; not loopback only behind https (`-web-url https://...`).
- Passwords: PBKDF2-SHA256, 600,000 rounds, 16-byte salt. Sessions: 32 random bytes, SHA-256 stored, 12 h idle, 7 days absolute.
- Every task call is checked against the signed-in owner; another person's task answers 404.
- Untrusted text reaches the page only through `textContent`. Header on every page: `Content-Security-Policy: default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`.
- Passwords, prompts and session tokens are never logged.
- Design tokens: canvas `#fafafa`, surface `#ffffff`, ink `#171717`, body `#4d4d4d` (also small grey text), hairline `#ebebeb`, link `#0070f3`/`#0761d1`, warning `#f5a623`/`#ffefcf`/`#ab570a`; Geist and Geist Mono (font files served by us, from the OFL release, not from Google); controls 6px, cards 12px, chips 64px; the mesh gradient only on sign-in and New task.

## Review Focus

- A task ID of another person in any URL or body answers 404, never 403 or data.
- A prompt or Claude reply holding `<script>` or a `javascript:` link shows as text.
- A session ends at once when the password is reset.
- Restarting the server keeps people signed in and the chat resumes from the last `seq` without repeats.
- Two tabs answering one question: the second is told it was already answered.

### Task 1: Passwords and sessions

**Files:** Create `internal/store/people.go`, `internal/store/people_test.go`, `internal/store/testdata/schema-v7.sql` (copy of today's `schema.sql`). Modify `schema.sql`, `store.go` (`schemaVersion = 8`), `cmd/factory-control-plane/commands.go`, `main.go` (usage).

**Interfaces (Produces):**
- `(*Store) SetPassword(ctx, user string) (password string, err error)`: 20 characters from `rand.Text()`; deletes the user's sessions.
- `(*Store) SignIn(ctx, user, password string) (token string, err error)`; `ErrBadSignIn` for a wrong name or password alike.
- `(*Store) Session(ctx, token string) (user string, err error)`; `(*Store) SignOut(ctx, token string) error`.
- Tables `passwords(user_id PK, salt bytea, hash bytea)`, `sessions(token_hash bytea PK, user_id, created, seen)`.

- [ ] Write tests: `TestSignIn` (right, wrong password, unknown user both give `ErrBadSignIn`; user without password too), `TestSessionExpires` (set `seen` 13 h back, and `created` 8 days back), `TestNewPasswordEndsSessions`; add v7 to the upgrade test.
- [ ] Run: `make test`. Expect: FAIL, undefined `SetPassword`.
- [ ] Implement. An unknown user still costs one PBKDF2, so timing does not name users.
- [ ] Add command `user password <name>` with a test in `commands_test.go` that the printed password signs in.
- [ ] `make test` passes. Commit "Add passwords and sessions".

### Task 2: The web listener, sign-in page and protections

**Files:** Create `internal/web/web.go`, `web_test.go`, `static/{index.html,app.js,app.css,fonts/}`. Modify `cmd/factory-control-plane/main.go` (`serve`: `-web`, `-web-url`).

**Interfaces (Produces):**
- `web.Server{Store *store.Store; Secure bool; Log *slog.Logger}`, `(*Server) Handler() http.Handler`.
- `(*Server) signedIn(func(w, r, user string)) http.HandlerFunc`: 401 JSON `{"error":"..."}` without a session.
- `POST /api/sign-in {user,password}`, `POST /api/sign-out`, `GET /api/me -> {user, mac:{name,state}}` where state is `none|pending|offline|ready`.
- Cookie `factory_session`: HttpOnly, SameSite=Strict, Path=/, Secure when `Secure`.

- [ ] Tests: `TestSignInSetsCookie`, `TestSignInIsLimited` (6th failure in 15 minutes for one name is 429, the right password too), `TestCrossSitePostRefused` (`Sec-Fetch-Site: cross-site` gives 403), `TestPagesCarryPolicy`, `TestWebNeedsTLSBeyondLoopback`.
- [ ] Run `go test ./internal/web ./cmd/...`. Expect FAIL.
- [ ] Implement with `http.ServeMux`, `http.CrossOriginProtection`, `embed`. Limit bodies to 1 MiB. Server timeouts as in `server.HTTP`, without the runner's connection limiter (use 200 connections).
- [ ] Sign-in page as screen 1. `make test`. Commit "Serve a sign-in page".

### Task 3: Task API for the owner

**Files:** Create `internal/web/tasks.go`, `tasks_test.go`, `internal/store/own.go`, `own_test.go`.

**Interfaces:**
- Produces `(*Store) TasksOf(ctx, user) ([]Task, error)` (newest 100), `(*Store) Own(ctx, user, id) (Task, error)` returning `ErrNotFound` otherwise; `Task` gains `Title` (first line of the prompt, 80 runes).
- `GET /api/tasks`, `POST /api/tasks {prompt, repo}`, `GET /api/tasks/{id}`, `GET /api/tasks/{id}/events?after=N` (held up to 25 s, 500 events at most), `POST /api/tasks/{id}/send {text}`, `/answer {question_id, answers}`, `/stop`, `/approve`, `/decline`.
- Consumes `Enqueue`, `Send`, `Answer`, `Cancel`, `Approve`, `Decline`, `Events`, `Waits` as they are.
- A task's JSON: `{id,title,repo,state,note,waiting_why,question,needs_approval,created}`; `waiting_why` from `Waits`.

- [ ] Tests: `TestOnlyOwnTasks` (every route, with a second user: 404 and nothing changed), `TestStartAndWatch` (create, record events through `SaveEvents`, read them with `after`), `TestEventsHoldThenAnswer`, `TestAnswerTwice` (second is 409), `TestQueueFullSaysSo`.
- [ ] `go test ./internal/web`. Expect FAIL.
- [ ] Implement. Poll the database every 500 ms while held, and return when the request ends or the server stops.
- [ ] `make test`. Commit "Add the task API".

### Task 4: The pages

**Files:** Modify `internal/web/static/*`. Test: `internal/web/pages_test.go`.

Screens 3 to 7: task list with states `Working`, `Needs you`, `Done`, `Waiting`, `Failed`, `Stopped`; New task with an optional `owner/name` field that offers repositories of earlier tasks; chat with person bubbles, Claude text, tool events folded as "Show the N steps"; question card with options and a free-text box; approval card (repository, Mac, "Allow" / "Don't allow", and what allowing means, in the words of `task approve`); offline notice from `waiting_why`; Mac state at the bottom. Keyboard: Enter sends, Shift+Enter is a new line. A 401 returns to sign-in.

- [ ] Test `TestStaticHasNoInnerHTML`: `app.js` contains none of `innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write`, `eval(`.
- [ ] Build the pages. `make test`.
- [ ] By hand with Playwright against a seeded database: sign in, start, see seeded events, answer, stop; a prompt `<img src=x onerror=alert(1)>` shows as text. Save screenshots in the pull request.
- [ ] Commit "Add the task pages".

### Task 5: Docs

- [ ] `docs/architecture.md`: the web listener and its API. `docs/security.md`: passwords, sessions, the new listener, the owner check (name the tests), and the gaps: no SSO, no second factor, approval of a repository is now proved by sign-in on the web but not on the command line. `CLAUDE.md`: reword the "no admin HTTP API" rule as in the spec. `README.md`: `user password`, `-web`.
- [ ] Commit "Document the web UI".
