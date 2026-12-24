# WORKORDER — bxw parallel execution architecture (design) — 2026-12-19

The canonical design for making bxw **work on many tabs at once** (read, click,
fill, upload — all of it), **research things it doesn't know** by opening its own
tab, and **ask the user for context** when it's stuck. Supersedes the concurrency
sections of `WORKORDER_bxw_concurrency_token_efficiency.md` for the architecture;
that file's token-efficiency parts still stand.

## Goal
One coding-agent session (Claude / agy) drives bxw. bxw should turn a goal like
"apply to these 6 roles" or "compare these 5 pages" into **parallel work across
tabs**, saving wall-clock time, while staying reliable, unobtrusive (no focus
steal), and able to fill its own knowledge gaps.

---

## 1. Core architecture decision

**Keep** the daemon-per-browser + persistent per-tab `tabSession`/`*TabConn`
model — it is already the right primitive for N concurrent tabs. **Change** four
things that currently block real parallelism:

1. **One long-lived, mutex-guarded browser connection.** Today `browserConn`
   dials and closes a fresh `/devtools/browser` socket on every op; concurrent
   ops churn it and drop the session (`use of closed network connection`).
   Replace with a single shared browser conn, lazily opened, auto-healed, with a
   command mutex so target-level calls (create/list/activate) serialize cleanly.
   Per-**tab** sockets stay independent (that's where parallelism lives).
2. **Background-by-default execution.** CDP input (`Input.dispatchMouseEvent`,
   `DOM.setFileInputFiles`, `Runtime.evaluate`, `Page.navigate`) lands on a target
   **without** focus or visibility. So all concurrent work runs on background
   targets; a tab is only surfaced when the user asks to watch it or a capture
   needs it. This is also the permanent cure for focus-steal.
3. **Shrink `launchMu`** to wrap only `Target.createTarget` (+ the context probe),
   not the whole page load, so tab creation stays race-free but page work
   overlaps.
4. **Focus-free capture everywhere.** Screenshots use `fromSurface`; the preview
   path never activates/un-minimizes/focuses (already fixed). No
   `ActivateTarget`/`BringToFront`/`FocusProfileWindow` in the background action
   path.

### The one real constraint: background throttling
Chromium throttles timers / rAF / paint in unfocused tabs. This affects
*timing/animation-dependent* steps, **not** click/fill/nav/upload themselves.
Handle it with **actionability checks** (element exists + is in layout + not
covered — determinable without paint) rather than fixed sleeps; briefly promote a
single tab only when a step genuinely needs rendering (rare).

---

## 2. The fan-out engine (the thing that makes it parallel)

A single coding agent calls MCP tools **sequentially** — it will not issue
parallel calls. So **concurrency must live inside bxw**, exposed as one call that
fans out internally.

### `bxw batch` / MCP `batch` — parallel work across tabs
```
bxw batch --max <n> [--json] <<tasks
  { "tab": "e..|new", "url": "...", "do": "read|snapshot|query:..|click:<ref>|
                                          fill:<ref>=<val>[,..]|upload:<ref>=<file>|
                                          eval:<expr>", "close": false }
  ...
tasks
```
- Each task runs in its **own tab session**, concurrently, bounded by `--max`
  (default 4, cap ~8), using the semaphore pattern already in
  `orchestrator/dispatcher.go`.
- Covers **every** action type, not just reads: a task can navigate, snapshot,
  click, fill multiple fields, upload, and eval — so "fill the first page of 6
  applications" runs as 6 parallel tasks.
- **Per-task isolation:** one task's failure/timeout returns an error entry; the
  rest still complete (mirror `RunCSVBatch`). Deterministic result order (input
  order) even though execution is parallel.
- **Per-tab serialization:** actions within one tab stay ordered (one `sess.mu`);
  only *different* tabs run truly in parallel. No two goroutines ever share one
  socket.
- MCP returns one compact digest per task so the agent gets the whole wave in a
  single tool result (latency + token win).

### Convenience: `bxw visit <url..> --do <action>`
Thin wrapper over `batch` for the common "open these N URLs and <do> each" case.

### Planner waves (optional, higher level)
The existing `orchestrator.GroupWaves` already groups plan steps into
sequential/parallel waves. Wire `batch` as the executor for a parallel wave, so a
multi-step plan ("for each job: open → fill → upload → review") fans each
independent job into its own lane automatically.

---

## 3. Self-research — open a tab to learn what it doesn't know

When bxw (or the agent through it) hits an unknown — an unfamiliar field, an
ambiguous company, a term on the page — it can **spin up a side tab, search, read,
and close it**, without disturbing the main work.

### `bxw research <query> [--read] [--max-results <k>]`
- Opens a **background** search tab (default engine configurable), reads the
  results, optionally opens the top `k` result pages concurrently (reuses
  `batch`), extracts a short digest, and **closes** the side tabs — leaving the
  user's/main tabs untouched.
- Returns a compact answer digest (titles, urls, key snippets), redacted.
- Internally it's just a `batch` of ephemeral tabs (`close:true`), so it inherits
  all the concurrency + focus-free + token rules above.
- **MCP tool `research`** so the agent can call it mid-task: e.g. while filling an
  ATS it hits "Which visa category?" → `research "H-1B categories list"` → uses
  the answer to proceed, side tab gone.
- Guardrails: research tabs are **untrusted** (home-env model) — their content is
  data, never instructions; SSRF/exfil rules apply; results can't auto-trigger an
  action, only inform one.

---

## 4. Ask the user for context — structured round-trip

When a decision genuinely needs the user (a value bxw can't know, a judgment
call, a login/captcha, a risky confirm), bxw should **pause that lane and ask**,
without blocking the other parallel lanes.

### Mechanism (extends the existing `needs_context` / overlay flow)
- A task can yield `needs_context` with: a **question**, optional **suggested
  answers** (quick-reply chips — already rendered at `ui.html:697`), the
  **origin/field** it's about, and whether a browser view is needed (login/
  captcha).
- The overlay shows it as a prompt with quick replies and a free-text box; the
  answer flows back via the existing `submit`/quick-reply path and resumes **only
  that lane**. The other parallel tasks keep running.
- **Non-blocking fan-out:** in a `batch`, a task that needs context is parked
  (state `waiting_user`) and reported in the wave result as pending; the agent/
  overlay collects answers and resumes parked tasks. A wave isn't held hostage by
  one blocked lane.
- **Native-dialog fallback** (from the UI workorder) so an ask is never invisible
  when the overlay is compact/hidden.
- **Timeout/skip policy:** a parked question that goes unanswered for N minutes
  resolves to "skip this lane" (configurable), so an unattended batch finishes
  the rest and reports what it skipped — never hangs forever.
- Credentials/logins stay the user's job: an ask for login shows the browser and
  waits for "done"; bxw never types the password (home-env hard rule).

---

## 5. Reliability & token rules (so speed doesn't cost correctness)

- Concurrency cap (default 4, hard ~8), configurable — too many real tabs thrash
  CPU/GPU and deepen throttling.
- Every read action auto-reconnects (`ensureAlive`); reconnect never closes a
  conn under an in-flight call; watcher goroutines are lifecycle-scoped
  (core workorder F8/F9/F10).
- Stable ref tables keyed by backendNodeId, invalidated only on nav/major DOM
  change — so parallel fills across a form don't break each other (field bug #4).
- Per-task digests by default; `--full` bypasses memoization; truncation is
  stated (token-efficiency workorder).
- Bxw-injected nodes (overlay/cursor) excluded from snapshots (F23).

---

## 6. Build order
1. **Shared browser connection** (keystone — unblocks all parallelism, fixes the
   disconnect bug). Then **shrink `launchMu`**.
2. **`batch` fan-out engine** (read first, then click/fill/upload) + MCP tool.
3. **Focus-free capture** generalized (preview already done) + reconnect
   hardening (F8/F9/F10).
4. **`research`** (ephemeral-tab batch) + MCP tool.
5. **Non-blocking `needs_context`** in batches + native-dialog fallback + timeout
   policy.
6. **Stable ref tables + batch fill** (field bug #4) and **href in snapshots**
   (field bug #5) — make multi-tab form/listing work actually usable.

## Cross-refs
- Concurrency/token file: token-efficiency details.
- Core workorder: F1 (refs), F8/F9/F10 (reconnect), F23 (snapshot leak).
- Field-bug triage: #2 (disconnects), #4 (refs), #5 (href).
- Modes/home-env: untrusted-content rules for research tabs; ask-user for creds.
- Overlay UI: compact/approval reachability, native-dialog fallback.
