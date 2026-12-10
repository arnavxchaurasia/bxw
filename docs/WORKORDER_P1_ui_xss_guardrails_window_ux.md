# WORKORDER P1 — Fix WebView2 XSS, Broken Guardrail/Tab UX, Visual Indicator Leaks & Window Behavior

**Priority:** P1 (Security + Core UX bugs in `ui.html`, `overlay_windows.go`, `actions.go`, `agy_dispatch.go`)
**Target repo:** `c:\Users\arnav\Downloads\bxw`

---

## Issue 1 (CRITICAL SECURITY): Stored XSS in `internal/osport/assets/ui.html`

`ui.html` runs inside WebView2 with `window.__bxwHost` bound directly to Go (`handleUIMessage` → `saveProfile`, `approveOnce`, `submit`, `showBrowser`, etc.).
Currently `ui.html` uses `innerHTML` with unsanitized strings in 3 places:
1. **Line 528 (Tab Switcher):** `b.innerHTML = \`<span>${t.title || t.url}</span><small>${t.url}</small>\`;`
   - Any malicious website can set `<title><img src=x onerror="..."></title>` and execute arbitrary JS inside `bxw`'s privileged WebView2 UI!
2. **Line 495 (Execution Steps):** `el.innerHTML = \`<span class="ico">${ico}</span><span class="lbl">${s.label}</span>\`;`
3. **Line 449 (History/Shortcuts):** `row.innerHTML = \`<span ...>${p}</span>\`;`

### Fix
Replace all three `innerHTML` usages with `document.createElement(...)` and `.textContent = ...` so no untrusted string is ever parsed as HTML.

---

## Issue 2: `Approve Once` Button Never Appears & `OnApproveOnce` Is Dead

In `ui.html:514`:
```js
if (state.origin && state.blocked_cap) {
  // renders "Approve Once" button
}
```
However, in `internal/daemon/actions.go:697` (`Blocked high-risk action`) and `internal/osport/overlay_windows.go:449` (`PromptWindowOverlay`):
- `OverlayPrompt` does NOT have `Origin` or `BlockedCap` fields, so `actions.go` never passes them, and `PromptWindowOverlay` never sends `"origin"` or `"blocked_cap"` to `ui.html`!

### Fix
1. Add `Origin string` and `BlockedCap string` to `osport.OverlayPrompt` in `internal/osport/osport.go`.
2. In `internal/osport/overlay_windows.go` (`PromptWindowOverlay` and initial `pushUIState`), include `"origin": req.Origin` and `"blocked_cap": req.BlockedCap` in the JSON payload.
3. In `internal/daemon/actions.go:697` (when `highRiskClickCapability` blocks a click), set `Origin: perms.NormalizeOrigin(curURL)` and `BlockedCap: capReq` on the `OverlayPrompt` before calling `PromptWindowOverlay`.
4. Also in `ui.html:516`: when `Approve Once` is clicked, it calls `post({ type: 'approveOnce', ... }); sendPrompt('Proceed');`. Ensure `OnApproveOnce` completes synchronously or before `Proceed` runs (or `OnApproveOnce` runs synchronously inside `handleUIMessage` since `perms.Default().Grant` is fast local disk I/O), so the subsequent `Proceed` doesn't race with the permission grant!

---

## Issue 3: `Compact` Mode (`▾`) Leaves Empty Blank Window

In `ui.html:329`, clicking `#btnCompact` only toggles CSS `.compact` (`display: none` on `.body`, `.tab-bar`, `.chips-row`), leaving the Win32 window at its full height (e.g. 460px) with a blank dark void below the header.

### Fix
1. In `ui.html`: when toggling compact mode, also send `post({ type: 'setCompact', compact: isCompact })`.
2. In `internal/osport/overlay_windows.go` (`handleUIMessage`):
   - Handle `case "setCompact":`: if `compact == true`, save current window height (`st.expandedH`) and resize the Win32 window (`SetWindowPos`) to `130px` height (header + composer only, or update `WM_GETMINMAXINFO` min height to `120` when compact). When `compact == false`, restore `st.expandedH` (clamped to `SPI_GETWORKAREA`).

---

## Issue 4: `Show` ↔ `Hide` State Desync + `Stop` Button UI Reset

1. In `ui.html:310`, `browserVisible` starts `false`, and `btnShow` says `Show`. If the user clicks `Tile` or `Show` from the tray menu, `browserVisible` is out of sync.
   - Fix: When `Tile` is clicked, set `browserVisible = true` and `btnShow.textContent = 'Hide'`.
   - When `Stop` (`#btnStop`) is clicked, immediately update the UI status pill to `"Cancelling..."` and disable `#btnStop` until the daemon returns the final state.
2. In `internal/osport/overlay_windows.go:runWebViewOverlayLoop`:
   - On initial load, populate `active_tab`, `active_url`, and `tabs` right away if `st.req.OnListTabs != nil`, so the user immediately sees the active tab and context-aware chips (e.g. Internshala / YouTube / GitHub) without having to run a prompt first!

---

## Issue 5: Blue Tab Visual (`SetTabWorkingVisual`) Leaks After Direct MCP / CLI Calls

In `internal/daemon/actions.go`:
- `actOn` (line 112) and `snapshot` (line 293) call `SetTabWorkingVisual(ctx, sess.conn, true, ...)`, which injects `#__bxw_active_border` and prefixes `document.title` with `● [bxw] `.
- `SetTabWorkingVisual(..., false, "")` is ONLY called in `agy_dispatch.go` (`OnPrompt` finish) and `teardownBrowser`.
- Result: If an agent drives `bxw` via `bxw mcp` or CLI (`bxw snapshot`, `bxw click`), the blue border and `● [bxw] ` title prefix **never clear** until `bxw stop`!

### Fix
1. In `actions.go` (`actOn`), clear the working visual (`defer SetTabWorkingVisual(clearCtx, sess.conn, false, "")`) when the action finishes, OR keep a short-lived idle timer (e.g. 1.5s after the last `actOn`/`snapshot` if no `OnPrompt` task is active) so the user sees the blue flash during MCP tool calls without leaving the tab permanently stuck with `● [bxw] `.
2. Also in `OnSwitchTab` (`agy_dispatch.go:556`): when the user switches tabs from the UI dropdown, update `active_url` as well as `active_tab` so `ui.html` updates the context-aware quick chips for the newly selected tab!

---

## Issue 6: Dead `isSavedApplicantResume` Check in `actions.go`

In `internal/daemon/actions.go:647`:
```go
	for _, p := range paths {
		_ = isSavedApplicantResume(p)
		if err := safety.ValidateUploadPath(p); err != nil {
			return ActResult{}, err
		}
	}
```
`isSavedApplicantResume(p)` is a no-op (`_ = ...`). Per `WORKORDER_modern_webview2_ui.md` Step 2.2, `upload` should either gate non-resume uploads via `perms` (auto-allowing saved `resume_path`) OR remove the dead call if `ValidateUploadPath` is the only check.
### Fix
Wire `isSavedApplicantResume(p)` properly: if `!isSavedApplicantResume(p)` and the file is outside temp/safe dirs, check `perms` (or document/test the exact auto-allow vs prompt behavior). At minimum, never leave `_ = isSavedApplicantResume(p)` dead.

---

## Verification
```powershell
gofmt -l .
go vet ./...
go test -count=1 ./...
go build -o bxw.exe .
```
Manual smoke test on Windows:
1. Launch `bxw.exe launch edge https://example.com` → verify WebView2 UI opens, shows active tab, `Show`/`Hide`/`Tile`/`Compact` work cleanly, and `Compact` actually shrinks the window height.
2. Confirm `<title><img src=x onerror=alert(1)></title>` in a local test tab does NOT execute JS in the WebView2 tab switcher.
