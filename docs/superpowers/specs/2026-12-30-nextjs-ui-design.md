# The UI in Next.js: design

Asked for by dhanesh on 30 December 2026. It replaces the first row of "Approaches" in
[the first design](2026-12-29-web-ui-design.md); that design's goals, screens and limits
stay. This file moves to `mindstack-factory-ui` with the first change there.

## Intent

The UI becomes a Next.js app in its own public repository, `mindstack-factory-ui`, because
richer screens and live updates are coming. The control plane keeps what it is
responsible for: people, sessions, tasks, Macs and their rules.

## Approaches

| How the browser gets its data | Trade-off |
| --- | --- |
| **Through the Next.js server, which calls the control plane (picked)** | One address for the browser, so the session cookie stays strict and there is no cross-site access to open. Pages can be rendered with their data. Each live stream holds a connection in both servers. |
| From the control plane directly | One hop less. Needs a shared parent domain or a weaker cookie, cross-site rules, and the control plane's web port open to the internet. |
| From the database, by Next.js | Fast to write. The ownership checks would exist twice, and one mistake shows somebody else's tasks. |

## Decisions

- **Next.js decides nothing about access.** It holds no database address and no secret of
  its own. It passes the person's session cookie on, and the control plane checks it on every
  call, as now. SSO is added in the control plane too.
- **The calls of PR 9 are the contract.** `CONTROL_PLANE_URL` (default
  `http://127.0.0.1:8081`) says where they are. Server components read the first view of a page
  with them. A route handler passes on only the calls the UI knows, by name, not any path.
- **Changes are refused from other sites** in Next.js, where the browser's own headers
  arrive. The control plane's check stays.
- **Streaming is Server-Sent Events.** The control plane gets
  `GET /api/tasks/{id}/stream`: the same events as today, each with its number. Next.js passes
  it on unbuffered. After a break the browser reconnects and names the last number it has, so
  nothing is lost or shown twice. A stream ends when the session does. A quiet one sends a
  comment every 15 seconds. The held `events` call goes once nothing uses it.
- **Words as Claude writes them are a later step.** A runner sends whole messages and steps
  today. Sending parts of a message changes the runner and its protocol, and the stream above
  is ready to carry them.
- **Text stays text.** No raw HTML is rendered, and a Content-Security-Policy with a nonce
  replaces today's static one.
- **Stack:** Next.js 16 (App Router), React 19, TypeScript, Tailwind CSS 4 with the tokens of
  `DESIGN-vercel.md`, Geist fonts. No component or state library until something needs one.
- **Tests:** Vitest for logic, Playwright for the screens against a small stand-in control
  plane, and the same Playwright run against the real one before each release of the UI.
- **The repository is public:** no addresses, names or keys of a deployment in it.

## Running it

- **On one Mac:** `factory control-plane serve`, and `npm run dev` in the UI's folder, on
  port 3000. The control plane's ports stay on that Mac.
- **Hosted:** two services and Postgres. The UI is a Node container behind https. The control
  plane needs a second https address for the Macs only; its web port is reached by the UI alone.
  Vercel works for the UI as well: it ends a stream after 5 to 13 minutes, depending on the
  plan, and the browser then reconnects. The web port would have to be reachable from there.
- **Order of releases:** the control plane first, with calls that the released UI still
  understands, and then the UI.

## Delivery

1. **The app, equal to PR 9's page:** sign in, connect a Mac, tasks, questions, repository
   approval, in Next.js.
2. **The stream** in the control plane, and the task page on it.
3. **The plain page leaves the control plane,** with `docs/security.md` updated for the new
   server between browser and control plane. PR 9's page works until then.

Tasks without a repository (plan 2) and files (plan 3) follow, with their screens in the new
repository and everything else as planned.
