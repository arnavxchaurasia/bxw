# WORKORDER — MASTER (all fixes & improvements) — 2026-12-24

Single tracking list across every review and design. Status reflects
Antigravity's changeset (build ✅ / vet ✅ / full test ✅). Detailed specs live in
the linked per-topic workorders; this file is the priority-ordered source of
truth.

Status key: **DONE** (verified in code) · **TODO** · **PARTIAL**.

---

## ✅ DONE (verified in Antigravity's changeset)
- Shared long-lived browser connection (fixes concurrent-disconnect root cause).
- Event-driven settle (nav events + short mutation quiesce); inline post-action deltas.
- Field bugs: link `href` in snapshot (#5), `form_fill` accepts `eXX` (#6a),
  upload resolves hidden `input[type=file]` (#6b).
- Cursor/overlay injected nodes excluded from snapshots (old F23).
- `ScopeOnce` single-use (old F3).
- Operating modes (readonly/safe/auto/yolo); API write gating via `CapApiWrite`.
- SSRF canonicalization logic in `safety/url.go` (numeric/hex/octal + DNS).
- `batch` parallel fan-out; `cron`; API mode; cursor overlay.

---

## P0 — Security invariant breaks (fix first)
`→ docs/REVIEW_antigravity_changes.md`

- **S1. `no_redact` not truly hard** — enforcement uses bare `Check` (server.go:1304,
  mcp.go ~332) bypassing `Resolve`; `Grant` + `perms grant … no_redact --always`
  store it durably → secret redaction can be permanently disabled, in every mode.
  **Fix:** `Grant`/grant-CLI reject `IsAbsoluteHardGuardrail` caps; route no_redact
  enforcement through `Resolve`; `Check` never returns granted for absolute
  guardrails.
- **S2. `bxw api --raw` bypasses SSRF** (api.go:121) — no `ValidateNavigationURL`,
  no `CheckRedirect`; can reach `169.254.169.254`/loopback/RFC1918 directly or via
  redirect. **Fix:** validate the URL on both branches; re-validate every redirect
  hop.

## P1 — Concurrency & action correctness (the parallel/heavy-SPA path)
`→ REVIEW_antigravity_changes.md, WORKORDER_bxw_parallel_architecture.md`

- **C1. `listTabsFiltered` reaps live sessions** on a racy `getTargets` sample
  (cdp.go:186) → duplicate `TabConn`/refs. Evict only truly-dead conns, or move
  reconciliation off the hot path.
- **C2. Same-tab batch tasks clobber refs** — enforce one task per tab id per wave
  (or snapshot+act as one task).
- **C3. `open()` holds `launchMu` across the fallback poll** (profile.go:404, ~20s)
  → stalls the fan-out. Release before the wait.
- **A1. Post-action delta uses raw `GetFullAXTree`** (actions.go:149) — no 2.5s
  bound / DOM fallback → heavy-SPA timeouts on every click. Route through
  `captureAXSnapshotNodes`.
- **A2. Working-title `● [bxw]` prefix leaks** into reported title/history/context
  (actions.go:120,139). Read title before injecting, or strip in `location()`.

## P2 — Pre-existing core bugs still open (from the original review)
`→ docs/WORKORDER_bxw_review_fixes.md`

- **F1. Multi-frame ref collisions** — duplicate `eN` across iframes (snapshot.go
  offset by `len(refs)` not node count). *Verify Antigravity's ref changes didn't
  already cover this; if not, fix.*
- **F2. `default_browser` config ignored** by `resolveBrowser` (app.go:3049);
  shipped default (`edge`) disagrees with the hardcoded `chrome` preference.
- **F4/F5. SSRF logic exists but confirm all callers use it** (api.go was the gap,
  S2). DNS-rebind/redirect coverage.
- **F8/F9/F10. Reconnect hygiene** — watcher-goroutine lifecycle, close old conn +
  delete stale session id on reconnect, `ensureAlive` on read actions. *Shared-conn
  work may have changed this surface — re-verify.*
- **F11. Stale `DevToolsActivePort` trusted without liveness probe** (browser.go:61).
- **F12. `permissions.json` write non-atomic/unlocked** (perms.go) — temp+rename+lock.
- **F16. `findProfileWindow` 64-bit-only PEB offsets** — fails on WOW64 (also blocks
  reliable window send-to-back).
- **F19. `bxw help` omits `do`/`dev`/`cron`/`form`.** F20. bad numeric/duration flags
  silently become 0. F21. `runClean` deletes any `test-`-prefixed dir.

## P1.5 — Top latency fix (agy's 2nd run, verified)
`→ docs/WORKORDER_bxw_field_bugs_triage.md` (Agy feedback section)

- **A-2. `fill`/`click` wholesale-replaces the ref table** (actions.go:153, when
  `changedCount>=5`) → every other `eXX` invalidates → fill→snapshot→fill loop
  (8 turns for a 4-field modal). **The #1 cause of slow form filling.** Fix: merge
  the ref table by `BackendNodeId` (keep surviving refs, delta only); invalidate
  fully only on nav/explicit snapshot. Add **batch fill** (many `eXX=val` in one
  call). Also: **`snapshot --interactive`** (DOM-only, no `getFullAXTree`) for
  heavy SPAs; **`form_inspect` file-input kind** (form.go:72, add `file` case);
  **modal-scoped `text=` resolution** (A-5).

## P3 — Field bugs not yet addressed
`→ docs/WORKORDER_bxw_field_bugs_triage.md`

- **#1. MCP server stay-up** — don't exit non-zero on a dropped CDP connection;
  lazily reconnect. Put a `bxw` shim on PATH for `doctor` when MCP is down.
- **#3. AXTree time-budget + DOM-query fallback** — confirm wired on the delta path
  too (A1). `query --find` without a full tree.
- **#4. Stable ref tables across minor DOM mutations** (backendNodeId keys) +
  **batch fill** of multiple fields in one call.
- **#7. `list_tabs` reconcile vs live targets** (overlaps C1) + clear "tab closed"
  error.

## P4 — Overlay UI
`→ docs/WORKORDER_bxw_overlay_ui_fixes.md` (verify against Antigravity's ui.html edits)

- **U0-1. Compact trap** — toggle lives in the hidden sub-toolbar; move to header,
  flip glyph, add hotkey/double-click escape.
- **U0-2. Approvals invisible while compact** — auto-expand on needs_context, and/or
  native-dialog fallback.
- **U0-3. `isWorking` latches if daemon dies** — stale watchdog.
- **U1 trim**: demote Tile/History/CSV/Auto/Domain into a `⋯` overflow; keep ~5
  core controls. U1-1 Show/Hide sync, U1-5 status-pill hijack, U1-6 once/session
  approval scopes.

## P5 — Reliability/robustness leftovers from the review
- Tab-close leaks `TabConn`/readLoop + stale sessions (server.go:311, batch.go:145).
- `teardownBrowser` unsynchronized `s.conn` read (server.go:148).
- `fastDOMQuery` ref bookkeeping (writes refDescs not refs; ancestor-less identity).
- SSN regex hyphen-only; AWS secret keys entropy-only; credit-card regex fragile
  (redact.go:29-31) — add tests.
- In-page `fetch` sends `credentials:"include"` cross-origin (api.go:211) — strip
  creds when target origin ≠ tab origin.

## P6 — Performance improvements
`→ docs/WORKORDER_bxw_performance.md`

- Finish A1 (bounded AX + DOM fallback on delta path).
- href enrichment: one `Runtime.evaluate` instead of up to 80 `DescribeNode`
  round-trips (actions.go:758).
- Incremental/warm ref table (L4); idle tab pool to avoid cold tab creation (L7).
- Scoped `getPartialAXTree` for subtree work (L3).

## P7 — New capabilities (designed, not built)
- **`research`** — ephemeral background side-tabs that search/read/close
  (`→ WORKORDER_bxw_parallel_architecture.md §3`).
- **Non-blocking `needs_context`** — park one lane, keep others running; native
  dialog fallback; timeout→skip (§4).
- **Dev monitor** (`bxw dev watch`) — live console/network/layout feed
  (`→ WORKORDER_bxw_cursor_apimode_devmonitor.md §4`).
- **Home-environment self-defense** — local=trusted/remote=untrusted, local-exfil
  block, prompt-injection provenance tags, per-site trust/risk badge
  (`→ WORKORDER_bxw_modes_and_home_env.md §2`).
- **New-tab/upload**: `CapUpload` soft guardrail + applicant-doc-dir auto-allow
  (`→ WORKORDER_bxw_new_tab_upload` / review F14).

---

## Recommended execution order
1. **P0** (S1, S2) — security promises.
2. **P1** (C1, C3, A1, then C2, A2) — make the parallel/heavy-SPA path solid.
3. **P2** residual core bugs (F2, F11, F12, F16, F19/20/21), re-verifying F1/F8-10.
4. **P4** overlay (compact trap + approval reachability) — user-facing.
5. **P3/P5/P6** field bugs, leftovers, perf.
6. **P7** new capabilities.

## Linked workorders
- `REVIEW_antigravity_changes.md` — P0/P1 detail.
- `WORKORDER_bxw_review_fixes.md` — F1–F33 core review.
- `WORKORDER_bxw_field_bugs_triage.md` — live-run field bugs.
- `WORKORDER_bxw_parallel_architecture.md` — parallel + research + ask-context.
- `WORKORDER_bxw_performance.md` — speed.
- `WORKORDER_bxw_overlay_ui_fixes.md` — overlay.
- `WORKORDER_bxw_modes_and_home_env.md` — modes + self-defense.
- `WORKORDER_bxw_cursor_apimode_devmonitor.md` — cursor/API/dev-monitor.
- `WORKORDER_bxw_concurrency_token_efficiency.md` — token efficiency.
