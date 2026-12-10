# WORKORDER P4 — Concurrency Races, Security Hardening, Live Preview & UX Polish (`bxw`)

**Priority:** P1/P2 (Run after `WORKORDER_P3` is cleanly finished and `go test -count=1 ./...` is green)
**Target repo:** `c:\Users\arnav\Downloads\bxw`

> **Pre-check note (current broken state at 19:37):**
> Before starting P4, ensure P3 is actually complete and compiles on all OSes:
> 1. Remove unused `"bxw/internal/osport"` import in `internal/app/mcp.go:19`.
> 2. Update `SetOverlayActiveTab(profileDir, tabLabel, tabURL string)` in `internal/osport/platform_darwin.go`, `platform_linux.go`, `platform_fallback.go`, and `overlay_windows.go` to match `osport.go`.
> 3. Finish `overlay_windows.go` single-window WebView2 refactor from `WORKORDER_P3` (currently `procCreateWindowExW` white-window code is still present).

---

## Issue 1 (HIGH BUG): Live Mini-Preview Fails Whenever 2+ Tabs Are Open

In `internal/daemon/agy_dispatch.go:591` (`OnRequestPreview`):
```go
raw, err := d.screenshot("", 3*time.Second)
```
In `internal/daemon/server.go:870` (`findTab`):
```go
if tabIDLower == "" && len(tabs) == 1 {
    return tabs[0], nil
}
```
As soon as **2 or more tabs** are open, `d.screenshot("", ...)` fails with `"tab \"\" not found"`, so the overlay's live screenshot preview silently stops working!

### Fix
1. Add `activeTabID string` (protected by `d.mu`) to `Daemon` in `internal/daemon/server.go`.
2. Update `d.activeTabID` whenever `snapshot`, `actOn`, `open`, or `OnSwitchTab` targets a tab.
3. In `OnRequestPreview` (`agy_dispatch.go`), pass `d.getActiveTabID()` (falling back to `tabs[0].ID` if empty) instead of `""`.

---

## Issue 2 (HIGH BUG): `PromptWindowOverlay` Blindly Overwrites All 8 Callbacks

In `internal/osport/overlay_windows.go:450-455`:
```go
if existing != nil {
    existing.key = key
    existing.req = req
```
If any caller invokes `PromptWindowOverlay` with a partial `OverlayPrompt` (missing `OnPrompt`, `OnCancel`, `OnSwitchTab`, `OnListTabs`, etc.), `existing.req = req` **wipes out all callbacks**, breaking prompt submission, Stop, tab switching, and profile editing!

### Fix
Preserve existing non-nil callbacks when updating `existing.req`:
```go
if req.OnPrompt != nil { existing.req.OnPrompt = req.OnPrompt }
if req.OnCancel != nil { existing.req.OnCancel = req.OnCancel }
if req.OnSwitchTab != nil { existing.req.OnSwitchTab = req.OnSwitchTab }
if req.OnApproveOnce != nil { existing.req.OnApproveOnce = req.OnApproveOnce }
if req.OnSaveProfile != nil { existing.req.OnSaveProfile = req.OnSaveProfile }
if req.OnGetProfile != nil { existing.req.OnGetProfile = req.OnGetProfile }
if req.OnRequestPreview != nil { existing.req.OnRequestPreview = req.OnRequestPreview }
if req.OnListTabs != nil { existing.req.OnListTabs = req.OnListTabs }
```
(Also add `OnOpenURL func(url string)` below and preserve it the same way.)

---

## Issue 3 (HIGH BUG): Parallel Orchestrator Workers Race on `contextmgr` `"default"` & `LiveState`

In `internal/orchestrator/dispatcher.go`, up to 3 `agy -p` workers (`ParallelGroup > 0`) run concurrently against the same daemon:
1. `contextmgr.LoadSession("default")` / `SaveSession` (`internal/contextmgr/contextmgr.go:60-112`) has **no mutex**—concurrent snapshots/actions race on `default.json` rename and lose `RegionHashes`/`LastActions`.
2. All parallel workers overwrite the single `sc.ActiveTab` / `sc.URL`, so `hooks.LiveState(ctx)` inside `VerifySubtask` can inspect Worker B's URL while verifying Worker A!
3. `highlightActiveTab` (`actions.go:313`) calls `target.ActivateTarget` on every action, fighting for tab focus across parallel workers.

### Fix
1. Add a package-level `sync.Mutex` in `internal/contextmgr/contextmgr.go` guarding `LoadSession`, `SaveSession`, `AppendNote`, and `CloseoutSession` (and add a concurrent stress test `TestContextMgrConcurrentAccess`).
2. In `internal/daemon/actions.go` (`highlightActiveTab`), avoid activating a background worker tab if `dispatchActive` is true and another tab is already focused, OR only call `ActivateTarget` on explicit `OnSwitchTab` / `--follow`.
3. In `internal/orchestrator/dispatcher.go`, include open-tabs summary in `LiveBrowserState` (or match against `sub.DoneCriteria` across open tabs) so parallel extractors don't fail verification due to another worker's active tab.

---

## Issue 4 (SECURITY): High-Risk Click & Password Field Guardrail Gaps

1. **CSS selector bypasses `highRiskClickCapability` (`internal/daemon/actions.go:764`):**
   - `highRiskClickCapability` only checks `if refPattern.MatchString(el)`. Calling `click "#submit-order"` or `click "button[type=submit]"` completely bypasses `CapDelete` / `CapPurchase` / `CapFormSubmit` gating!
   - **Fix:** When `el` is a CSS selector, evaluate `el.innerText || el.value || el.getAttribute('aria-label') || ''` on the matched element and run the same `highRiskClickCapability` check before clicking!
2. **`CapEnterCredentials` is never enforced (`internal/daemon/actions.go:fillOne`):**
   - `perms.CapEnterCredentials` exists in `internal/perms/perms.go` and is gated, but `fillOne` never checks if the target element is `<input type="password">`!
   - **Fix:** In `fillOne`, check if `el.type === "password"` (or `autocomplete="current-password"`/`"new-password"`). If so, check `perms.Default().Check(curURL, perms.CapEnterCredentials)` and block with a clear `exit.Permission` error + overlay guardrail prompt unless granted!
3. **Read-only env var alias (`internal/daemon/server.go:951`):**
   - Roadmap docs specify `BXW_READONLY=1`, while `server.go` only checks `BXW_READ_ONLY=1`. Accept **both** `BXW_READ_ONLY == "1" || BXW_READONLY == "1"`.

---

## Issue 5 (UX & PERFORMANCE): Overlay Responsiveness, Zero-Token Card Open, Smart Quick Replies & `bxw ui`

1. **Non-blocking initial tab fetch (`overlay_windows.go:634`):**
   - Calling `st.req.OnListTabs()` synchronously before `wv.Run()` stalls the UI message pump if CDP is slow. Run `OnListTabs()` in a `go func()` and push `tabs`/`active_tab`/`active_url` via `pushUIState`.
2. **Destroy GDI `HICON` handles on `WM_DESTROY` (`overlay_windows.go`):**
   - Call `DestroyIcon` on `bigIcon` / `smallIcon` when the overlay closes to prevent handle leaks.
3. **Instant 0-token "Open" on Result Cards (`ui.html` + `osport.go` + `overlay_windows.go` + `agy_dispatch.go`):**
   - Currently clicking `Open` on a `[card]` runs `sendPrompt('open ' + url)` through the full `agy` LLM planner!
   - Add `OnOpenURL func(rawURL string)` to `osport.OverlayPrompt`, validate URL with `safety.ValidateNavigationURL`, call `d.open("", rawURL, 10*time.Second)` + `d.highlightActiveTab(...)`, and wire `[card]`'s `Open` button to `post({ type: 'openUrl', url: parts[2] })`.
4. **Context-appropriate Quick Replies (`ui.html:556`):**
   - Only include `'Logged in ✓'` quick reply when `state.detail` mentions login/sign-in/auth/captcha; otherwise show `['Proceed', 'Cancel']` (plus `'Approve Once'` when `state.origin && state.blocked_cap` are set).
5. **Add `bxw ui [browser]` CLI command (`internal/app/app.go`):**
   - Reopens/restores the floating WebView2 command bar via `daemon.Call(bName, "attention", ...)` if the user closed it while the browser daemon is still running.
6. **Reconcile `WORKORDER_roadmap_beyond_bx.md` dashboard:**
   - Once `R1`, `R2`, `S2`, `S3` pass `go test -count=1 ./...` and are committed with their feature IDs, update their status rows in `docs/WORKORDER_roadmap_beyond_bx.md` and confirm `bash scripts/verify-roadmap.sh` passes.

---

## Verification (run ALL and paste raw output)
```powershell
gofmt -l .
go vet ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go test -count=1 ./...
go build -o bxw.exe .
bash scripts/verify-roadmap.sh
```
