# WORKORDER — bxw: UI trim, live cursor, API mode, dev monitor (design) — 2026-12-19

Design + build spec for four asks:
1. **Trim the overlay** to only useful controls.
2. **Live agent cursor** on the page (like Claude's browser control).
3. **API testing mode** — a REST client that reuses the browser's real session.
4. **Dev monitor mode** — live watch of console / network / errors while developing.

Builds on existing code: `internal/daemon/visual_indicator.go` (CDP on-page
overlay), `internal/daemon/dev.go` (`DevReport`/`DevSweepReport`), the
`network`/`console`/`storage`/`performance`/`cdp` actions, and the overlay UI
(`internal/osport/assets/ui.html`). Depends on the overlay-UI fixes workorder
(compact trap) landing first, since new modes add toolbar surface.

---

## 1. UI trim — keep only what earns its place

**Audit of the current overlay (`ui.html:248-336`):**

| Control | Verdict | Why |
|---|---|---|
| Show / Hide | **keep** | core — reveal the driven browser |
| Pin (📌) | **keep** | always-on-top is used constantly |
| Compact (▾) | **keep** (fix per UI workorder) | but make it a real toggle |
| New (reset) | **keep** | ends/clears a run |
| Minimize / Close | **keep** | window chrome |
| Composer + Send + Mic | **keep** | the primary input |
| Profile (⚙) | **keep** (job flows) | but it's niche — move to overflow |
| Tile 72/28 | **demote** | one-off layout; rarely re-run |
| History (★) | **demote/merge** | duplicates ↑↓ history + chips |
| CSV batch | **demote** | power feature, clutters the composer |
| Auto 6s + Mic (two voice buttons) | **merge** | fold "Auto 6s" into a mic long-press / setting |
| Domain seg (General/AI/SWE) | **demote** | only meaningful for applicant pitches |
| Hardcoded quick chips | **replace** | make config-driven or drop |

**Design:** collapse the sub-toolbar to **Pin · Compact · ⋯ (overflow)**. The
overflow `⋯` menu holds Tile, Profile, History, CSV, Domain, and the new **API**
and **Dev** mode switches (below). Primary row stays: `[status pill] … [Show]
[Min] [Close]`. Composer keeps just Mic + Send; CSV/Auto move into a small `＋`
menu on the composer. Net: ~5 always-visible controls instead of ~12.

**Accept:** default overlay shows only the high-use controls; everything else is
one click away in an overflow menu; nothing is removed outright (discoverable,
not deleted).

---

## 2. Live agent cursor (Claude-style pointer)

Show a visible cursor that moves to each element the agent acts on, so the user
can watch what it's doing — the single most-requested "feels alive" cue.

**Where to build:** extend `visual_indicator.go`. It already injects a fixed
overlay (`#__bxw_active_border`) via `Runtime.evaluate`; add a sibling
`#__bxw_cursor` node.

**Mechanics:**
- New `SetTabCursor(ctx, conn, x, y, label, kind)` that injects (once) a
  `pointer-events:none; z-index:2147483647` cursor dot + a small action label
  ("click", "type", "scroll"), then animates `transform: translate(x,y)` to the
  target's center with a CSS transition (~180ms ease-out), and a click ripple on
  action.
- Call it from the action path in `internal/daemon/actions.go` **right before**
  each click/fill/hover/drag, using the element center already computed for the
  real mouse dispatch (the code at `actions.go:169+` already resolves ref →
  coordinates). One call, reusing existing geometry — no extra CDP round-trips
  for position.
- Gate behind a setting `cursor_overlay` (default **on**; off for headless and
  when the driven browser is hidden). Honor a global `BXW_NO_CURSOR=1`.

**Must-fix interaction with F23 (snapshot leak):** the current border/pill
already leaks into accessibility snapshots (`● bxw: working` showed up as a page
node). The cursor node must be excluded from the AX walk — tag all bxw-injected
nodes with `data-bxw-chrome` / `aria-hidden="true"` and have the snapshot walker
(`internal/daemon/snapshot.go`) skip any node with that marker. Fixes both the
new cursor and the existing leak.

**Accept:** during a run the user sees a cursor glide to each target with a click
ripple; the cursor/overlay never appears in `bxw snapshot`/`read` output;
toggling `cursor_overlay` off removes it.

---

## 3. API testing mode (`bxw api` + overlay panel)

A REST client that **reuses the browser's authenticated session** — the killer
difference vs Postman/curl: test logged-in/internal endpoints with the user's
real cookies and origin, no token copying.

### CLI surface
```
bxw api <tab> <METHOD> <url> [flags]
  --header "K: V"   (repeatable)
  --body <json|@file>
  --query k=v       (repeatable)
  --in-page         run via page fetch() so cookies/CORS/origin match the tab (default)
  --raw             run via the daemon's HTTP client (no browser, for public APIs)
  --save <name>     store in the collection
  --timeout <dur>
bxw api replay <tab> <reqID>     re-send a request captured by `bxw network`
bxw api collection [list|run <name>|rm <name>]
```

### Design
- **`--in-page` (default):** execute `fetch(url, {..})` through
  `Runtime.evaluate` in the tab's context, so the request carries the tab's
  cookies, auth headers, and origin — exercises the real authenticated API. Parse
  status, headers, timing, and body; pretty-print JSON; redact secrets through
  the existing `redact` layer before display.
- **`--raw`:** daemon-side `http.Client` for public endpoints where no session is
  needed (faster, no tab required).
- **Replay:** `bxw network` already captures requests; add capture of enough
  (method, url, headers, post-data) to re-issue one by `reqID` — turns "I saw a
  500 in the network tab" into "replay it with a tweaked body."
- **Collections:** persist named requests under `%LOCALAPPDATA%\bxw\api\` as
  JSON; `collection run` executes a sequence (smoke-test an API). Reuse the
  `record`/`replay` flow-file conventions already in the codebase.
- **MCP:** expose `api` and `api_replay` tools so agents can test endpoints as a
  first-class step (great for "reproduce this API bug" tasks).
- **Overlay panel:** an "API" entry in the overflow menu opens a drawer (reuse
  the `.drawer` pattern at `ui.html:200`): method dropdown, URL, headers/body
  fields, Send, and a response viewer with status + timing + collapsible JSON.

**Safety:** mutating methods (POST/PUT/PATCH/DELETE) go through the perms layer
(`CapFormSubmit`/a new `CapApiWrite`) with origin gating, so auto mode can't fire
destructive calls unprompted. GET/HEAD are free.

**Accept:** `bxw api <tab> GET /api/me --in-page` returns the logged-in user's
JSON using the tab's session; a captured failing request can be replayed with an
edited body; collections run as a sequence; agents can call it over MCP.

---

## 4. Dev monitor mode (`bxw dev watch`)

Turn the one-shot `bxw dev` report into a **live monitor** that streams problems
as you code — "monitor all the tools in the dev environment."

### CLI surface
```
bxw dev watch <tab> [flags]
  --console errors|warnings|all   what console levels to surface (default errors+warnings)
  --network failures|all          failed requests (4xx/5xx/blocked) or all
  --layout                        flag horizontal overflow / broken images on each navigation
  --routes /,/app                 re-audit these routes on change (reuses dev sweep)
  --quiet                         change-only output (for cron/CI), reuses the monitor diff engine
  --json                          machine output
```

### Design
- Subscribe to CDP events already available: `Runtime.consoleAPICalled` +
  `Log.entryAdded` (console/errors), `Network.responseReceived` /
  `loadingFailed` (network failures), `Page.frameNavigated` (route changes →
  re-run `devLayoutJS` from `dev.go`). The daemon already holds a live CDP
  connection and a dialog/debug watcher (`session.go`), so this is a new
  subscriber on the same stream, not a new connection.
- Emit a rolling, deduped feed: `[12:04:03] console.error TypeError … (app.js:42)`,
  `[12:04:05] network 500 POST /api/checkout`, `[12:04:06] layout overflow on /cart`.
  Reuse the **monitor diff engine** (`internal/monitor`) for `--quiet` so a cron
  job only prints new problems (fits the existing `bxw monitor` model).
- **Unhandled rejections & uncaught errors:** inject a tiny listener
  (`window.addEventListener('error'|'unhandledrejection')`) via the indicator
  channel, forwarding to the daemon — catches what console scraping misses.
- **Overlay integration:** a "Dev" toggle in the overflow menu turns the overlay
  into a live problem feed (reuse the `.tool-feed` / steps card styling); a red
  badge counts new errors since last look. Clicking an entry can `openUrl` the
  offending route or copy the stack.
- **MCP:** `dev_watch_start` / `dev_watch_poll` tools so an agent fixing a bug
  gets a live error stream to verify its fix against.

**Accept:** editing the running dev app surfaces new console errors, failed
requests, and layout regressions in the feed within ~1s; `--quiet` prints only
new items; the overlay shows a live error count; an agent can poll the stream
over MCP.

---

## Build order
1. **UI trim** + **cursor** (small, high "feel" payoff; cursor shares the F23
   snapshot-filter fix). Ship with the compact-trap fix.
2. **Dev monitor** (`dev watch`) — mostly new subscribers on the existing CDP
   stream + monitor diff engine; strong daily-use value for your own dev loop.
3. **API mode** — the biggest new surface (CLI + collections + overlay panel +
   MCP + perms); do it last and in slices (`api` GET/POST first, then replay,
   then collections, then the overlay drawer).

## Cross-refs
- Depends on overlay-UI workorder (compact trap, approval reachability).
- Cursor depends on core workorder **F23** (filter bxw-injected nodes from
  snapshots) — do them together.
- API-write gating reuses the perms work (core workorder F3/F7, and the new-tab/
  upload workorder's `CapUpload` pattern for a `CapApiWrite`).
