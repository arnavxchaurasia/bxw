# Review — Antigravity's changeset (~3,560 insertions, 26 files + api.go/batch.go/cron) — 2026-12-24

Build ✅, `go vet` ✅, full `go test ./...` ✅ (incl. new cron + api_cursor tests).
Three focused reviews: concurrency, security, action/snapshot. Verdict:
**a strong, faithful implementation of the designs — ship after fixing 2 security
invariant breaks and 3 concurrency/action correctness bugs below.**

## What it got right (verified)
- **Shared browser connection** (the keystone): `browserConn` → one long-lived,
  mutex-guarded `d.sharedBConn` with auto-reheal; `Close()` is a no-op. The
  per-op dial/close disconnect bug (field #2) is **fixed**.
- **Event-driven settle** (session.go:578): subscribes to
  `Page.loadEventFired`/`frameStoppedLoading`, 350ms mutation quiesce cap — no
  more blind 1s wait.
- **Inline post-action deltas** (actions.go:180): click/fill return the diff +
  changed refs inline.
- **Field bugs fixed:** #5 link `href` in snapshot, #6a `form_fill` accepts `eXX`,
  #6b upload resolves a nearby hidden `input[type=file]`.
- **Cursor/overlay excluded from snapshots** (F23): injected chrome is
  `aria-hidden`, dropped in the AX walk and DOM queries.
- **ScopeOnce single-use** (F3): `Check` deletes the once-grant under lock.
- **API write gating:** POST/PUT/PATCH/DELETE go through `CapApiWrite` approval;
  GET/HEAD ungated.
- **SSRF logic in url.go** is correct (decimal/hex/octal canonicalization +
  loopback/RFC1918/link-local/metadata + DNS LookupIP).
- **`trust-all` CLI** uses `SoftCapabilities()` — can't blanket-grant hard
  guardrails.

---

## MUST FIX before shipping

### Security

**S1 — `no_redact` is not actually a hard guardrail; redaction can be disabled permanently.**
`Resolve` correctly denies `no_redact` in every mode, but the two enforcement
sites bypass `Resolve` and call `perms.Default().Check(origin, CapNoRedact)`
directly (`internal/daemon/server.go:1304`, `internal/app/mcp.go:~332`). `Check`
honors any grant, and `Grant` / `bxw perms grant <origin> no_redact --always`
(app.go:2689) stores it unconditionally. So one grant durably disables secret
redaction — **breaking the core "even in yolo it can't see secrets" invariant.**
(`enter_credentials` is safe only because its enforcement calls `Resolve` first.)
*Fix:* make `Grant` + the grant CLI reject any `IsAbsoluteHardGuardrail` cap;
route the no_redact enforcement through `Resolve(...)` not bare `Check`; and have
`Check` refuse to return granted for absolute guardrails (belt-and-suspenders).

**S2 — `bxw api --raw` bypasses all SSRF validation.**
`apiRequest` (internal/daemon/api.go:121) never calls `ValidateNavigationURL`.
The raw-HTTP branch only inspects the request *body* for local paths, not the
destination host — so `bxw api --raw GET http://169.254.169.254/...` (or
`http://2130706433/`, loopback, RFC1918) reaches the target. The url.go hardening
only runs on browser-nav paths, not the API tool. Also no `CheckRedirect`, so a
public URL 302-redirecting to metadata/loopback is followed.
*Fix:* call `safety.ValidateNavigationURL(url, allowLocalhostNav())` at the top of
`apiRequest` (both branches); set `http.Client.CheckRedirect` to re-validate each
hop.

### Concurrency

**C1 — `listTabsFiltered` reaps live sessions on a racy `getTargets` snapshot**
(cdp.go:186). It deletes any `d.sessions` entry absent from a point-in-time
`getTargets`; if that sample races a tab being created/activated elsewhere, a live
session is deleted → next `tabSession(id)` re-dials a **second** `TabConn` (dup
`page.Enable`/readLoops, divergent refs). *Fix:* only evict sessions whose conn is
actually dead (`closeErr != nil`), or move reconciliation off the hot `listTabs`
path.

**C2 — two batch tasks on the same tab clobber ref state** (batch.go). Per-op
`sess.mu` prevents a data race, but a snapshot→act sequence across two lanes
sharing one tab isn't atomic — task B's fill invalidates task A's refs between A's
snapshot and A's click (field #4). *Fix:* enforce one task per tab id per wave
(reject/serialize duplicates), or treat snapshot+act as one task.

**C3 — `open()` holds `launchMu` across the fallback poll loop** (profile.go:404,
up to `timeout`≈20s). One slow/fallback open blocks every other concurrent
new-tab task → stalls the whole fan-out. *Fix:* release `launchMu` before the
fallback wait; hold it only around create/launch.

### Action correctness

**A1 — post-action delta path skips the AX-timeout hardening** (actions.go:149).
`actOn` reimplements AX capture with a raw `GetFullAXTree` — no 2.5s bounded
sub-timeout, no DOM-query fallback — so on heavy SPAs (Wellfound/Zoho) every
click/fill hits the action timeout and burns the budget, reintroducing field #3
on the hot path. *Fix:* route it through `captureAXSnapshotNodes`.

**A2 — working-visual title prefix contaminates reported state** (actions.go:120,
139). `SetTabWorkingVisual` prepends `● [bxw] ` to `document.title`; `actOn` reads
`r.Title` *after* injection, so the polluted title flows into the delta, history,
context store, and saved tab state. *Fix:* read title before injecting, or strip
the prefix in `location()`.

---

## NITS (fix opportunistically)
- Tab-close paths leak `TabConn`/readLoop + leave stale sessions (server.go:311,
  batch.go:145) — close the conn and delete the session on close.
- `teardownBrowser` reads `s.conn` without `sess.mu` (server.go:148) — daemon-stop
  only, low risk.
- `fastDOMQuery` writes `sess.refDescs` but not `sess.refs`, so refs re-mint and
  can collide; identity string lacks ancestor (actions.go:673).
- href enrichment does up to 80 sequential `DescribeNode` round-trips per snapshot
  (actions.go:758) — worsens latency on listing pages; batch via one
  `Runtime.evaluate`.
- SSN regex only matches hyphenated form; AWS *secret* keys rely on entropy only;
  credit-card regex fragile on grouped PANs (redact.go:29-31).
- In-page fetch sends `credentials:"include"` cross-origin (api.go:211) — CSRF-ish
  write vector; consider stripping creds when target origin ≠ tab origin.
- Silent ref-table replacement after an action gives diff text but not the new ref
  listing (actions.go:182) — signal "refs refreshed".

## Priority
1. **S1, S2** — they defeat stated security invariants.
2. **C1, C3, A1** — reliability/perf under the parallel + heavy-SPA cases this was
   built for.
3. **C2, A2** — correctness of multi-lane and reported state.
4. Nits.
