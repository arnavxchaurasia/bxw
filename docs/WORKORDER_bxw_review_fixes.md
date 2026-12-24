# WORKORDER — bxw Review Fixes (2026-12-19)

Consolidated fix list from a full-repo review: three code-review passes (app/MCP,
daemon/CDP, safety/perms/osport) plus live dogfooding of the binary against a
connected Chrome daemon.

**Baseline health (verified before this workorder):** `go build ./...` ✅,
`go vet ./...` ✅, `go test ./...` ✅ (all packages pass, daemon suite ~74s).
These fixes are correctness/safety/UX, not build breakage.

Severity: **P0** = correctness/safety bug an agent or user will hit; **P1** =
reliability/leak; **P2** = polish. Each item lists `file:line`, the problem, the
fix direction, and acceptance criteria.

---

## P0 — Correctness & safety

### F1. Multi-frame element-ref collisions
- **Where:** `internal/daemon/snapshot.go:169,257`, `internal/daemon/actions.go:169`
- **Problem:** Child-frame refs are offset by `len(refs)`, but ref *names* in
  `buildSnapshotOffset` come from `refOffset + len(b.out)`. `refs` only holds
  nodes with a non-zero `BackendDOMNodeID`, so `len(refs) < len(out)` whenever a
  kept node lacks a backend id (StaticText, headings — common). A child frame
  restarts numbering inside the parent's used range → duplicate `eN`. The merge
  loop (`for k,v := range fr { refs[k]=v }`) silently overwrites, so a parent
  `e5` is clobbered and the agent's `click e5` resolves to the wrong element.
- **Fix:** Offset child-frame refs by the running node count (`len(nodes)`), not
  `len(refs)`. Keep a single monotonic ref counter across the whole frame tree.
- **Accept:** On a page with ≥1 iframe, every `eN` in the snapshot is unique and
  resolves to the element shown; add a test with a parent + child frame asserting
  no ref appears twice.

### F2. `default_browser` config is dead; default disagrees with resolver
- **Where:** `internal/app/app.go:3049` (`resolveBrowser`), `internal/config/config.go:29`,
  `internal/app/mcp.go:218`
- **Problem:** `resolveBrowser` never reads `config.DefaultBrowser` — it hardcodes
  a `chrome` preference then first-installed. `config.Default()` ships `"edge"`,
  so the shipped default contradicts the resolver, and `default_browser = edge`
  is ignored on every command that omits `--browser`.
- **Fix:** In `resolveBrowser`, after the explicit-flag branch, consult
  `config.Load().DefaultBrowser` (if installed + running-aware) before the
  chrome/first-installed fallback. Make `mcpInstructions` agree. Pick one shipped
  default and use it everywhere.
- **Accept:** With `default_browser = edge` and no `--browser`, commands target
  Edge; unit test over `resolveBrowser` with a fake config.

### F3. "Approve once" is actually "approve for the whole session"
- **Where:** `internal/perms/perms.go:184-189,142-146`
- **Problem:** `ScopeOnce` grants are stored in the session map identically to
  `ScopeSession` (ExpiresAt zero when ttl==0), and `Check` never deletes them, so
  one-time consent silently becomes session-wide.
- **Fix:** Consume/delete the record on first successful `Check`, or give
  `ScopeOnce` a short TTL (e.g. 60s) and document it.
- **Accept:** Second gated action after an "approve once" re-prompts; test asserts
  the record is gone after one use.

### F4. SSRF — numeric/alternate-form IP bypass
- **Where:** `internal/safety/url.go:66`
- **Problem:** `net.ParseIP("2130706433")`, `0x7f000001`, octal forms return
  `nil`, skip every IP check, fail the literal-name check, and pass. The browser
  then resolves them to loopback/metadata.
- **Fix:** Canonicalize numeric host forms (decimal/hex/octal → dotted quad)
  before the loopback/private checks, or reject non-standard numeric hosts.
- **Accept:** `2130706433`, `0x7f.1`, `017700000001` are all blocked; table test.

### F5. SSRF — DNS names resolving to private/loopback not covered
- **Where:** `internal/safety/url.go:35-88`
- **Problem:** Only IP literals and the literal name `localhost` are blocked; a
  hostname that resolves to `127.0.0.1` / `169.254.169.254` / RFC1918 passes
  (no resolution is done).
- **Fix:** Resolve-and-recheck the host before allowing, or pin via a custom
  dialer that re-validates the resolved IP. At minimum, document the limitation.
- **Accept:** A test host resolving to loopback is blocked (or documented as a
  known gap with a tracking note).

### F6. Redaction misses real secrets and all PII
- **Where:** `internal/redact/redact.go:25,70`
- **Problem:** (a) Stripe `sk_live_`/`sk_test_` (underscore) are not matched —
  `reProviderAPIKey` only matches `sk-` and `rk_live_`. (b) No email/phone/SSN/
  credit-card patterns at all despite being described as the PII layer — SSNs and
  PANs pass verbatim. (c) The entropy pass bails on `=`,`/`,`\`, so padded base64
  and AWS secret keys (may contain `/`,`+`) slip past.
- **Fix:** Add `sk_(live|test)_[A-Za-z0-9]{20,}`; add explicit regexes for email,
  phone, SSN, and credit-card (with Luhn to cut false positives); let the entropy
  pass consider base64 alphabet chars.
- **Accept:** Fixture with a Stripe secret key, an SSN, a PAN, and an AWS secret
  key is fully redacted; test.

### F7. `no_redact` is auto-approvable (soft guardrail)
- **Where:** `internal/perms/perms.go:97-110`
- **Problem:** `AutoModeAllowed("no_redact")` is true, so "trust all" mode can
  silently disable secret redaction with no confirmation.
- **Fix:** Promote `CapNoRedact` to a hard guardrail (add to `IsHardGuardrail`).
  Review `download` and `cross_origin_nav` for the same treatment.
- **Accept:** Auto mode no longer grants `no_redact`; it always prompts.

---

## P1 — Reliability, leaks, reconnect

### F8. Watcher goroutines leak on every reconnect / new session
- **Where:** `internal/daemon/session.go:224-256,428-429`
- **Problem:** `watchDialogs` and `startDebugCapture` run on `context.Background()`
  and are never cancelled. Each `ensureAlive` reconnect and each new `tabSession`
  spawns a fresh pair; old-connection `cdp.Events` goroutines are never torn down.
  Grows unbounded on a long-lived daemon.
- **Fix:** Give each session a cancelable context tied to the connection
  lifecycle; cancel before redialing and on session close.
- **Accept:** Goroutine count is stable across N reconnects (test or manual
  `runtime.NumGoroutine()` probe).

### F9. Reconnect leaks old conn + stale sessions-map entry
- **Where:** `internal/daemon/session.go:422,432-434,385,396`
- **Problem:** On redial `sess.conn` is reassigned without closing the previous
  `*TabConn`; when the tab id changes, `d.sessions` gets the new key while the old
  key still points at the same session.
- **Fix:** `Close()` the old conn and `delete(d.sessions, oldID)` before inserting
  the new id.
- **Accept:** After a reconnect with a changed tab id, `d.sessions` has exactly
  one entry for the session and no leaked conn.

### F10. Read-side actions never auto-reconnect
- **Where:** `internal/daemon/actions.go:218,568,1603,1666,1731`
- **Problem:** snapshot/query/read/extract/screenshot lock `sess.mu` and call
  `cdp.Call` directly with no `ensureAlive`, so a dropped CDP connection fails
  them outright — inconsistent with mutating actions, which reconnect.
- **Fix:** Call `sess.ensureAlive(ctx)` at the top of each read action.
- **Accept:** A snapshot immediately after a transient disconnect succeeds.

### F11. Stale `DevToolsActivePort` trusted without a liveness probe
- **Where:** `internal/browser/browser.go:61-66`
- **Problem:** `Detect` returns "debugging on" when the port file merely exists
  (`os.Stat`), never checking the port is live. A crashed browser leaves the file;
  `WSURL` then builds `ws://127.0.0.1:<stale-port>` and connects to whatever now
  listens there. (`doctor` already flags the stale Brave port file as a symptom.)
- **Fix:** Parse the port and probe `/json/version` (short timeout) before
  trusting; treat unreachable as "off".
- **Accept:** With a stale port file and nothing listening, `doctor` reports
  debugging "off", not "on".

### F12. Non-atomic, unlocked `permissions.json` write
- **Where:** `internal/perms/perms.go:263-291`
- **Problem:** `loadDurable → save/writeDurable` is a cross-process
  read-modify-write race, and `os.WriteFile` is not temp+rename, so a crash
  mid-write corrupts `permissions.json` (fails closed in `Check` but loses all
  grants).
- **Fix:** Use the platform Lock + write-to-temp + atomic rename.
- **Accept:** Concurrent grants don't lose records; interrupted write leaves the
  prior file intact.

---

## P0 — User-reported: new-tab focus pop

### F13. Opening a tab pops Chrome over the user's active window
- **Where:** `internal/daemon/profile.go:360-365`, `internal/osport/overlay_windows.go:356`
  (`SendProfileWindowToBack`), `internal/osport/platform_windows.go:375-410`
  (`processCommandLine` / `findProfileWindow`)
- **Problem (three compounding causes):**
  1. The lower-to-back is **reactive** — `Target.createTarget` is sent with
     `Focus=false`/`Background=true`, but on Windows Chromium still raises the
     window; the code only pushes it back *after*, causing a visible pop/flash.
  2. profile.go:363-364 passes `profDirOpen = d.profileDir` and guards on
     `profDirOpen != ""`. For the **connected real-profile daemon**, `d.profileDir`
     is empty (set only for launched agent instances, cdp.go:53/114), so
     `SendProfileWindowToBack` is **never called** → Chrome stays foreground on
     every new tab. When it is called it targets the daemon's profile, not the
     opened tab's `prof.Dir`.
  3. `findProfileWindow` matches by command line via `processCommandLine`, whose
     PEB offsets (`0x20/0x70/0x78`) are **64-bit-only**; on WOW64/32-bit it
     returns "" → no window matched → nothing lowered (see F16).
- **Fix:**
  - Pass `prof.Dir` (the actually-opened profile), not `d.profileDir`; drop the
    `!= ""` skip so the connected-profile path also lowers the window.
  - Prefer suppressing activation at creation over reactive lowering: after
    `createTarget`, if not follow mode, immediately `SetWindowPos(HWND_BOTTOM,
    SWP_NOACTIVATE)` on the matched window, and do **not** `ActivateTarget`.
  - Fix `findProfileWindow` for WOW64 (F16) so a match actually exists; if the
    window still can't be found, fall back to matching the Chrome window by
    PID of the browser process this daemon owns.
- **Accept:** With follow off, opening/goto-ing a tab in the user's connected
  Chrome does **not** raise or flash the Chrome window; the user's foreground app
  keeps focus. Verify on both a launched agent instance and the connected real
  profile.

---

## P1 — User-reported: auto mode should upload resume & application docs

### F14. Auto/"trust all" mode cannot auto-grant document uploads
- **Where:** `internal/daemon/actions.go:927-951` (`upload`), `:516` (`isSavedApplicantResume`),
  `internal/perms/perms.go:99,108` (`IsHardGuardrail` / `AutoModeAllowed`),
  `internal/applicant/profile.go:26,49,68`
- **Current behaviour:**
  - A saved applicant **resume** (`p.Links.ResumePath` or any
    `RolePitches[*].ResumePath`) and temp upload paths upload with **no prompt**. ✅
  - Any **other** file — a cover letter, a transcript, a resume *not* registered
    in the applicant store — requires interactive `CapFormSubmit` approval
    (actions.go:935-938).
  - `CapFormSubmit` is a **hard guardrail** (perms.go:99), so
    `AutoModeAllowed(CapFormSubmit)` is **false** → even in auto mode the upload
    blocks on a manual click.
- **Problem:** The "auto" button is meant to let the agent complete job
  applications hands-free, but it can't upload the supporting documents an
  application needs.
- **Fix (recommended):**
  1. Introduce a dedicated **`CapUpload`** capability, gated but a **soft**
     guardrail (so `AutoModeAllowed("upload")` is true), separate from the heavier
     `form_submit`. Route `upload` through `CapUpload` instead of `CapFormSubmit`.
  2. Broaden the auto-allow set to the **applicant document directory**: treat any
     file inside the applicant store's folder (resume, cover letter, portfolio,
     transcripts) as pre-approved, not just the single `ResumePath`. Extend
     `applicant.Profile` with the doc set (or an `AssetsDir`) and have
     `isSavedApplicantResume` → `isSavedApplicantDoc` match the whole set.
  3. Keep the hard gate for files **outside** the applicant/temp dirs so auto
     mode still can't exfiltrate arbitrary disk files.
- **Alternative (smaller):** Keep `CapFormSubmit` but special-case the applicant
  doc directory in `upload` to skip the prompt (extends the existing
  resume-bypass to the whole doc set) — no new capability.
- **Accept:** With auto mode on, uploading a cover letter / resume from the
  applicant doc folder succeeds with no prompt; uploading an arbitrary file
  outside those dirs still prompts (or is blocked in auto). Tests cover both.

---

## P2 — MCP / CLI polish

- **F15. MCP `wait` skips the "exactly one condition" check** the CLI enforces
  (`internal/app/mcp.go:530-576` vs `app.go:1570-1594`) → undefined/hang on bad
  input. Mirror the `count != 1` validation.
- **F16. WOW64/32-bit PEB offsets** (`internal/osport/platform_windows.go:375-410`)
  — `KillByProfileDir` and `findProfileWindow` silently fail to match 32-bit
  processes. Branch on process bitness (or match by window title/class/PID).
  (Prerequisite for F13.)
- **F17. MCP `launch` drops guards/args** (`internal/app/app.go:336-398` vs
  `mcp.go:1385-1417`) — skips the Chromium-136 `real_profile` guard and omits
  `proxy_server`/`viewport` the CLI supports.
- **F18. MCP `open` auto-launch fallback drops `profile`** (`mcp.go:433-443`) →
  tab opens in the wrong profile on the recovery path. Pass `profile` through.
- **F19. `bxw help` omits real commands** `do`, `dev`, `cron`, `form`
  (`app.go:166-226` vs dispatch at `:99-106`). Add to `usage()`.
- **F20. Bad numeric/duration flags silently become 0** (`app.go:1602-1606` and
  others) — `fmt.Sscanf`/`ParseDuration` errors ignored. Surface a usage error.
- **F21. `runClean` deletes any `test-`-prefixed DataRoot dir** (`app.go:2516-2533`)
  — tighten to `test-agent-`.
- **F22. `--full` snapshot returns region-memoized placeholders** (runtime) —
  `bxw snapshot <tab> --full` still prints `… unchanged (cache …)` for whole
  regions instead of the full tree. `--full` should bypass region memoization.
- **F23. bxw's own overlay leaks into page snapshots** (runtime) — a snapshot
  surfaced `● bxw: working` (the WebView2 status pill / injected alert node) as a
  page element. Filter the tool's own injected nodes out of the AX walk.
- **F24. Phantom "Chromium" discovery** (`internal/browser/browser.go:35-52` +
  `platform_windows.go:93-107`) — the `chromium` def resolves onto Chrome's
  `chrome.exe` via the shared `App Paths\chrome.exe` key, so `doctor` lists a
  Chromium that isn't installed. Only accept the registry hit when the resolved
  path matches the def's expected install dir.
- **F25. `parsePort` doesn't validate numeric** (`browser.go:137-143`) — a corrupt
  first field yields a malformed `ws://` URL instead of a clear error.
- **F26. `eval` reconnect re-runs non-idempotent scripts** (`session.go:459-465`)
  — retry after reconnect can double-apply a `.click()` eval. Only retry pure
  reads.
- **F27. `dialTab` dialed with `context.Background()`** (`server.go:1136`,
  `cdp.go:71`) — no dial timeout; a hung endpoint blocks indefinitely.
- **F28. Lossy CDP event delivery** (`cdp.go:110-119`) — `select{case ch<-…:default:}`
  can drop `JavascriptDialogOpening` under a burst. Use a larger/dedicated buffer
  for the dialog subscription.
- **F29. Reconnect URL fallback can rebind to the wrong tab** (`session.go:379-397`)
  — step 3 grabs `tabs[0]` when nothing matches. Require a stronger URL match or
  fail closed.
- **F30. Overlay reuse cross-wires profiles** (`overlay_windows.go:452-461`) —
  when no overlay exists for a key it grabs an arbitrary existing overlay and
  rewrites its `ProfileDir`, routing profile B's prompt to profile A's window.
  Match strictly by key or create a new overlay.
- **F31. `config.Save` claims TOML but writes hand-rolled INI** (`config.go:109-131`)
  — values with `=`/brackets misparse. Fix the comment and/or use a real encoder.
- **F32. Per-user Chrome installs missed** (`platform_windows.go:118-131`) —
  `appPathsLookup` only reads HKLM; add HKCU `App Paths`.
- **F33. Daemon socket / state files have no explicit ACL hardening**
  (`platform_windows.go:224-275`, `perms.go` `0o644`) — defense-in-depth only;
  rely on LOCALAPPDATA being user-scoped today.

---

## Suggested order

1. **F1, F13, F14** — the bugs with direct agent/user impact (ref correctness,
   focus pop, hands-free uploads).
2. **F3, F4, F5, F6, F7** — the consent/SSRF/redaction safety holes.
3. **F8, F9, F10, F11, F12** — daemon reliability & leaks.
4. **F16** early if tackling F13 (shared Windows window-matching code).
5. P2 polish as capacity allows.
