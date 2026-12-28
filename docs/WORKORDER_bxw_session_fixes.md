# WORKORDER — bxw Session Friction Fixes (2026-12-28)

Six friction points hit during a live agent session (job-application automation on
Internshala / Naukri / Wellfound), root-caused to exact locations. Two are P0
correctness bugs (a daemon crash and total ref invalidation that break any
multi-step agent run); the rest are reliability/usability.

**Baseline health (verified on the current tree before this workorder):**
`go build ./...` ✅, `go vet ./...` ✅, `gofmt` ✅, pure-logic tests
(`internal/redact`, `internal/perms`, daemon unit subset) ✅. One pre-existing
live-browser failure, `TestP8IframeRadioAndDisabledFastFail` (hidden-radio label
fallback via CSS selector), is unrelated to any item here.

Severity: **P0** = correctness bug an agent/user will hit every run; **P1** =
reliability/UX. Each item lists `file:line`, the problem, the fix, and acceptance
criteria. A verified reference implementation of every item exists; code blocks
below are that implementation, not just direction.

---

## P0 — Correctness

### F1. Unrecovered panic in the daemon's request handler crashes the whole process
- **Where:** `internal/daemon/server.go:211` (`d.handle`)
- **Problem:** `handle` runs in `go d.handle(conn)` with only `defer conn.Close()`.
  Any panic in `d.dispatch` (nil `sess.conn`, a closed CDP socket, a nil map) is
  unrecovered in a goroutine, so Go kills the entire daemon. Symptoms reported:
  - **`bxw: EOF` until `bxw stop`** — the crash skips `Serve`'s cleanup defers
    (`server.go:102-106`), leaving a stale unix socket; every later `net.Dial`
    hits a dead endpoint (`client.go:76` → `io.EOF`, surfaced raw by handlers like
    `runSnapshot`). Next `bxw stop`/start removes the stale sock (`server.go:96`).
  - **`daemon closed connection: … wsarecv: An existing connection was forcibly
    closed`** in rapid `goto`+`eval` loops — the crash RSTs the listening socket,
    so the other concurrently-in-flight `go d.handle` connections surface the reset
    on their response read (`client.go:77`). Intermittency = crash-on-some-requests.
  - The recover pattern already exists in workers (`batch.go:107`, `visit.go:106`)
    but was never applied to the top-level dispatcher.
- **Fix:** Wrap the body of `handle` in a recover that returns a per-request error
  Response, so one bad request fails that caller instead of taking down the daemon
  and resetting every other connection. Add `runtime/debug` to imports.
  ```go
  func (d *Daemon) handle(conn net.Conn) {
      defer conn.Close()
      defer func() {
          if r := recover(); r != nil {
              log.Printf("recovered panic in op handler: %v\n%s", r, debug.Stack())
              _ = json.NewEncoder(conn).Encode(Response{
                  Error: fmt.Sprintf("internal error: %v", r),
                  Code:  int(exit.Internal),
              })
          }
      }()
      // … existing decode / dispatch / maybeRedact / encode …
  }
  ```
- **Accept:** A handler that panics returns an `internal error: …` Response (exit
  `Internal`) and the daemon keeps serving; a follow-up `list_tabs` on the same
  daemon still succeeds. Unit test: register a panicking op, dispatch it over a
  real `net.Pipe`/socket, assert the error Response and that a second request on a
  new connection succeeds.

### F2. One interaction invalidates every snapshot ref ("not in this tab's latest snapshot")
- **Where:** `internal/daemon/actions.go:153` (post-action recapture),
  `internal/daemon/snapshot.go:174` (ref numbering), rejection at
  `internal/daemon/session.go:527-531`
- **Problem:** After every action, when `r.Navigated || changedCount >= 5 ||
  len(sess.refs)==0`, the daemon **wholesale-replaces** `sess.refs`/`sess.refDescs`
  with a freshly built map whose refs are renumbered `e1..` by the new tree's
  traversal order (`snapBuilder.add`, `snapshot.go:174`). So after a checkbox
  toggle / modal open that mutates ≥5 nodes, the agent's still-held `e32` either no
  longer exists (→ rejected at `session.go:529`) or silently points at a different
  element. The descriptor-fallback re-resolver (`session.go:548`) that was built to
  keep `eN` stable never fires, because it needs the **same key** `e32` to still be
  present in `refDescs` — and the renumber drops it. Net effect: on any dynamic page
  the agent must re-snapshot between every single checkbox/input, or fall back to
  `eval`.
- **Fix:** On a **same-page** recapture, preserve ref numbers by stable `Identity`
  (both `SnapNode` and `RefDescriptor` already carry `Identity`): a node whose
  identity survived keeps its old `eN` (only its backend id is refreshed), vanished
  nodes are dropped, genuinely new nodes get fresh numbers past the current max.
  Keep the wholesale adopt only for navigation / first snapshot.
  ```go
  // snapshot.go — new helpers
  func refNum(ref string) int { /* parse N from "eN", else 0 */ }
  func reconcileRefsByIdentity(oldDescs map[string]RefDescriptor,
      newRefs map[string]cdp.BackendNodeID, newDescs map[string]RefDescriptor,
  ) (map[string]cdp.BackendNodeID, map[string]RefDescriptor) {
      // index old by Identity; reuse old eN for identity-matched new nodes;
      // mint fresh numbers (> max old) for the rest. (see reference impl)
  }
  ```
  ```go
  // actions.go — replace the wholesale assignment
  if r.Navigated || len(sess.refDescs) == 0 {
      sess.refs, sess.refDescs = refs, descs            // new page / first snapshot
  } else {
      sess.refs, sess.refDescs = reconcileRefsByIdentity(sess.refDescs, refs, descs)
  }
  ```
- **Accept:** On a page with several checkboxes, snapshot once, toggle one ref,
  then act on a *different* ref from the original snapshot without re-snapshotting —
  it resolves to the correct element. Unit test over `reconcileRefsByIdentity`:
  identity-matched nodes keep their number, removed nodes drop, new nodes get
  non-colliding numbers.

---

## P1 — Reliability & usability

### F3. `launch` right after `login` → "DevToolsActivePort not created within 15s"
- **Where:** `internal/daemon/cdp.go` `launchWithOptions` (after the
  `cdpFromProfile` false branch, before spawn ~`cdp.go:72-105`); shared dir at
  `cdp.go:41` and `internal/app/app.go:501-511`
- **Problem:** `login` spawns Chrome on the persistent profile dir with **no**
  `--remote-debugging-port` (so no DevToolsActivePort is written) and holds
  Chromium's SingletonLock. `launch` resolves the **same** dir; `cdpFromProfile`
  returns false (no CDP up), so it spawns a second process with
  `--remote-debugging-port=0 --user-data-dir=<same>` — which Chromium routes to the
  lock-holding login instance and ignores the port, so DevToolsActivePort never
  appears → `pollDevToolsActivePort(…,15s)` times out.
- **Fix:** When `cdpFromProfile` returns false, evict any process holding this
  bxw-managed profile dir before spawning — exactly what `login` already does
  (`app.go:503`): `_, _ = p.KillByProfileDir(profileDir)` (impl at
  `platform_windows.go:337`). Safe because the dir is bxw-managed only.
- **Accept:** `bxw login <b>` (don't close it) then `bxw launch <b>` succeeds
  without the 15s timeout; the login window is replaced by the CDP instance.

### F4. `list tabs` hangs ~10–13s when no CDP browser is running
- **Where:** `internal/daemon/cdp.go` `discoverPortWithRetry` (~`cdp.go:369`)
- **Problem:** Called with `(4, 250ms)`; it sleeps `250+500+1000+2000 ≈ 3.75s`
  **and** sleeps after the final attempt, with `waitCDP` probes on any stale port
  files on top — a multi-second hang when nothing is running and nothing can come
  up.
- **Fix:** Fast-fail when no port source exists on disk, and skip the post-final
  sleep.
  ```go
  func (d *Daemon) portSourcesExist() bool {
      if _, err := os.Stat(filepath.Join(d.br.DataDir, "DevToolsActivePort")); err == nil { return true }
      if _, err := os.Stat(portFile(osport.Current(), d.br.Name)); err == nil { return true }
      return false
  }
  // in the retry loop, after a failed discoverPort():
  if !d.portSourcesExist() { return 0, lastErr }     // nothing to wait for
  if i < attempts-1 { time.Sleep(delay); delay *= 2 } // no sleep after last attempt
  ```
- **Accept:** With no browser running, `bxw list tabs` returns the "not running"
  error in well under 1s (not 10–13s); when a browser is starting (port file
  present) the retry still waits.

### F5. `bxw eval` corrupts structured JSON with `[REDACTED]` mid-string
- **Where:** redaction op list `internal/daemon/server.go:1380`; over-broad key
  match `internal/redact/redact.go:253`
- **Problem:** `eval` is force-redacted, and the generic high-entropy pass
  (`redact.go:146-161`) masks long IDs / URL slugs inside legitimate strings; the
  `isSensitiveKey` substring fallback matches bare `"auth"`, so a JSON key like
  `"author"` has its value replaced. `no_redact` is a hard guardrail (cannot be
  granted — `server.go:1371-1385`, `redact_test.go:161-170`), so there is no opt-out.
- **Fix:** (a) Remove `"eval"` from the `maybeRedact` op list — `eval` returns the
  result of operator-authored JS, same category as `extract`, which is already not
  redacted. Known-format page secrets are still caught when surfaced via the
  redacted ops (`snapshot`/`read`/`network`/…). (b) Drop the bare `"auth"` substring
  from `isSensitiveKey` (keep `"authorization"`/`"x-auth-token"` etc. in the exact
  list; `"token"`/`"secret"`/`"cookie"` substrings stay).
- **Accept:** `eval` returning `{author:"…", url:"https://…/<long-slug>"}` round-trips
  verbatim; redaction tests for genuine secrets (API keys, JWTs, passwords via
  `snapshot`/`network`) still pass; a JSON key `"author"` is no longer masked.
- **Note (security):** this widens what `eval` can surface (e.g. `document.cookie`).
  Acceptable given `extract` already does and the operator authors the JS — but call
  it out in the eval help text.

### F6. `extract --mode links` (and omitted mode) silently returns an empty table
- **Where:** `internal/daemon/actions.go:2354-2356` (empty→"table" coercion),
  `:2382-2385` (table returns `[]` with no `<table>`); MCP passthrough
  `internal/app/mcp.go:1723`
- **Problem:** An omitted/empty `mode` is coerced to `"table"`, and table mode
  hard-returns `[]` when the page has no `<table>` — which is every div/card job
  board. Reported result `{"mode":"table","count":0,"rows":[]}` is exactly this
  (empty mode via the MCP `argString` default, then dead table fallback). The
  `links` branch itself is correct.
- **Fix:** Default empty mode to `"auto"`: in the extract JS, resolve `"auto"` to
  `"table"` when a `<table>` exists else `"cards"`, then fall through.
  ```go
  if mode == "" { mode = "auto" }   // was "table"
  ```
  ```js
  if (mode === "auto") {
      mode = (scope.tagName === "TABLE" || scope.querySelector("table")) ? "table" : "cards";
  }
  ```
- **Accept:** `bxw extract <tab>` (no `--mode`) on a card/div page returns card
  rows, not an empty table; `--mode links` returns `a[href]` rows (unchanged);
  `--mode table` on a real table is unchanged.

### F7. `bxw perms grant` doesn't reach the daemon in `mode auto`
- **Where:** `internal/app/app.go:2923-2933` (`runPerms` grant), store at
  `internal/perms/perms.go:296-305`; enforcement `actions.go:1552`,
  `perms.go:263-271` (`Check` → `loadDurable`)
- **Problem:** Not a capability mismatch (`Apply now` correctly needs
  `CapFormSubmit`; host match is fine). `bxw perms grant` defaults to
  `ScopeSession`, which writes **only** to the short-lived CLI process's in-memory
  map — `runPerms` makes no `daemon.Call`. The separate long-running daemon that
  performs the click checks its own empty session + `loadDurable` (disk), never sees
  the CLI grant, so `mode auto` keeps prompting/blocking. `yolo` "works" only because
  `Resolve` returns `DecisionAllow` outright and skips `Check`. Forwarding to "the"
  daemon is ambiguous (daemon is per-browser, grant is per-origin), so persist.
- **Fix:** Persist the grant so any daemon picks it up via the existing
  `Check → loadDurable` path (which already honors `ExpiresAt`). Add a store method
  and use it for the default (non-`--always`) grant; keep `--always` permanent.
  ```go
  // perms.go
  func (s *Store) GrantDurableTTL(rawURL, capability string, ttl time.Duration) error {
      if IsAbsoluteHardGuardrail(capability) { return fmt.Errorf(...) }
      // saveDurable a StateGranted record, Scope ScopeSession, ExpiresAt now+ttl
  }
  ```
  ```go
  // app.go runPerms grant
  if scope == perms.ScopeAlways {
      grantErr = perms.Default().Grant(origin, capName, perms.ScopeAlways, 0)
  } else {
      grantErr = perms.Default().GrantDurableTTL(origin, capName, 24*time.Hour)
  }
  ```
- **Accept:** `bxw mode auto` + `bxw perms grant https://internshala.com form_submit`
  then an `Apply now` click proceeds without switching to `yolo`; the grant shows in
  `bxw perms list` with a 24h expiry and is gone after it expires. Absolute hard
  guardrails (`no_redact`) still refuse the grant.

---

## Rollout order (lowest-risk first)
1. **F1** daemon recover — tiny, fixes two reported bugs.
2. **F4** fast-fail discovery + **F3** evict login lock — lifecycle.
3. **F5** eval redaction + **F6** extract auto — usability quick wins.
4. **F7** durable perms grant.
5. **F2** ref reconciliation — largest; add the unit test first.

All seven are already implemented and verified (`build`/`vet`/`gofmt` clean,
pure-logic tests pass) in a scratch copy; exact diffs available on request.
