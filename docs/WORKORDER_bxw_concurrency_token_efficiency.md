# WORKORDER — bxw: concurrency + token efficiency (design) — 2026-12-19

Two asks: **visit pages concurrently** (not one at a time) and be **more token
efficient without losing reliability/robustness**. Plus the now-fixed focus
steal (recorded below).

Builds on what already exists: `internal/orchestrator/dispatcher.go`
(`GroupWaves`, a `maxParallelWorkers` semaphore + `sync.WaitGroup`),
`internal/orchestrator/batch.go` (`RunCSVBatch` chunked concurrency), and the
snapshot token machinery (diff snapshots, region memoization, `--budget`).

---

## 0. DONE — new-tab focus steal (was F13)

**Fixed in this change.** Added `CaptureForeground`/`RestoreForeground` to the
osport `Platform` (`overlay_windows.go`, with no-op stubs on darwin/linux/
fallback). `open` now records the user's foreground window before creating the
background tab and re-asserts it afterward (`internal/daemon/profile.go`), and
sends the opened **tab's own** profile window to the back (not just the daemon's).
Net: opening a tab no longer raises Chrome over whatever you're typing in. Builds
+ vets clean; binary rebuilt and daemon restarted.
*Remaining (optional):* fix `findProfileWindow` WOW64 PEB offsets (core workorder
F16) so `SendProfileWindowToBack` matches 32-bit windows too.

---

## 1. Concurrency — visit many pages at once

### Problem
`open`/`goto` drive one tab at a time, and `open` serializes **all** tab creation
behind `launchMu` (`profile.go:254`), so even an agent that wants 5 pages gets
them sequentially. The orchestrator can already run parallel *plan steps*, but
there is no agent/CLI primitive for "fetch these N URLs concurrently."

### Design — a fan-out primitive
```
bxw visit <url1> <url2> ...            open each in its own tab, concurrently
  --max <n>          max concurrent tabs (default 4; cap ~8)
  --do <action>      per-tab action: read | snapshot | query:<...> | eval:<expr>
  --budget <N>       per-tab token budget for the returned digest
  --close            close each tab after capturing (ephemeral crawl)
  --timeout <dur>    per-tab deadline
  --json             structured array out
bxw visit --file urls.txt            one URL per line
```
Returns one compact digest per URL (title, final URL, status, and the `--do`
result), aggregated.

### Mechanics (reuse, don't reinvent)
- Drive the fan-out with the **existing semaphore pattern** from
  `dispatcher.go:102-109` (`sem := make(chan struct{}, max)` + `WaitGroup`).
  Default `max=4`.
- **Shrink the `launchMu` critical section.** Today it wraps the whole open
  (context probe → createTarget → fallback → title query). Hold it only around
  the actual `Target.createTarget` call (and the probe), then release before the
  page loads/settles. Tab *creation* stays serialized (cheap, avoids the
  single-instance lock race), but page work runs in parallel. This is the key
  unlock.
- Each tab gets its own `tabSession` (already per-tab, `session.go`), so parallel
  sessions don't share mutable CDP state. Verify `d.sessions` writes are under
  `d.mu` (they are, `session.go:443-447`).
- Per-tab panics/timeouts are isolated: a failed URL returns an error digest, the
  rest still complete (mirror `RunCSVBatch`'s per-row error capture).
- **MCP:** expose a `visit` tool (array in, array out) so agents fetch a working
  set in one call instead of N round-trips — big latency and token win on
  multi-page research/compare tasks.

### Reliability guardrails (so speed doesn't cost robustness)
- Cap concurrency (default 4, hard cap ~8): too many real tabs thrash the GPU/CPU
  and trip Chromium throttling of background tabs. Make the cap configurable.
- Background tabs are throttled by Chromium (timers/rAF). For actions needing
  layout/paint (screenshot, visual snapshot), briefly foreground-activate the tab
  for just that capture, then re-background — never steal OS focus (reuse the
  `RestoreForeground` guard from §0).
- Keep per-tab `ensureAlive` reconnect (pairs with core workorder F10, which adds
  reconnect to read actions) so one flaky socket doesn't fail the batch.
- Deterministic aggregation order (input order), even though execution is
  parallel.

### Accept
`bxw visit a b c --do read --max 3` returns three digests in roughly the time of
the slowest page, not the sum; a failing URL yields an error entry without
sinking the others; focus is never stolen; agents can call `visit` over MCP.

---

## 2. Token efficiency — smaller payloads, same reliability

bxw already has diff snapshots, region memoization, and `--budget`. Build on them
without trading away correctness.

### A. Make `visit`/read return a *digest*, not a dump
- Default `--do read` returns a **structured digest**: title, final URL, HTTP
  status, headline/h1s, primary links, and the first ~N tokens of main content —
  not the whole DOM text. Full text only on `--full`. Most multi-page tasks need
  the gist of each page, which is 5-20× smaller.

### B. Cross-tab baseline dedup (shared chrome elision)
- When visiting many pages of the **same site**, nav/header/footer regions repeat.
  Hash per-region subtrees (region memoization already hashes them) across the
  batch and emit shared regions **once** as a named baseline, then per-page emit
  only the diff vs that baseline. Turns N nearly-identical layouts into 1 + N
  small deltas.

### C. Token accounting is honest
- Every capped/budgeted result already should say so; make `--budget` responses
  include a one-line `truncated: k of m nodes (use --full / --ref to drill in)`
  so the agent knows what it didn't see and can fetch precisely rather than
  re-pulling the whole page. Prevents the silent-truncation failure mode that
  *hurts* reliability.

### D. Fix the two correctness bugs that currently *waste* tokens or mislead
- **F23 (snapshot leak):** bxw's own overlay/cursor nodes (`● bxw: working`) show
  up in snapshots — pure wasted tokens and confusing refs. Tag injected nodes
  `aria-hidden`/`data-bxw-chrome` and skip them in the walker. (Shared with the
  cursor workorder.)
- **F1 (ref collisions on iframes):** duplicate `eN` refs make agents re-snapshot
  to recover — a reliability *and* token cost. Fix the ref offset. (Core
  workorder.)
- **`--full` vs region memoization:** `--full` currently still returns
  `… unchanged (cache …)` placeholders (UI/runtime finding). `--full` must mean
  full — bypass memoization — so an agent that deliberately asks for everything
  isn't silently handed stale placeholders.

### E. Opt-in aggressive modes (never the default)
- `--digest` (headline + links + short summary only) for crawl/triage.
- Keep the **full, robust** path as default; token modes are explicit, so we
  never trade reliability for size unless the caller asks.

### Accept
A same-site multi-page `visit` returns shared chrome once + per-page deltas;
budgeted results state what was truncated; `--full` returns the complete tree;
no bxw-injected nodes or duplicate refs appear. Default behavior is unchanged in
fidelity — only opt-in flags shrink output.

---

## Build order
1. **§1 fan-out `visit`** reusing the dispatcher semaphore + shrinking `launchMu`
   — the headline speed win.
2. **§2 D** correctness-that-saves-tokens (F23, F1, `--full`) — small, high value,
   shared with other workorders.
3. **§2 A/C** digest default + honest truncation.
4. **§2 B** cross-tab baseline dedup — the biggest token win, most work.

## Cross-refs
- Focus guard (§0) is the shared primitive for §1's foreground-for-capture.
- F10 (reconnect on reads), F1 (ref collisions), F23 (snapshot leak) are in the
  core workorder; do F1/F23 alongside §2 D.
