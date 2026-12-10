# WORKORDER P7 — Real-World Resilience: Shadow DOM / Iframes, Occlusion, React Inputs, `target=_blank`, Multi-Monitor & Agent Loop Hardening

**Priority:** P1/P2 (Run after P5/P6; eliminates the top real-world site & behavioral failure modes)
**Target repo:** `c:\Users\arnav\Downloads\bxw`

---

## Failure Mode 1: Cross-Boundary Refs (Shadow DOM & Same-Origin/OOPIF `<iframe>`) Fail Completely

### Root Cause
`snapshot.go` captures AX nodes inside Shadow DOM and iframes with `BackendDOMNodeID`, and `tagBackend()` (`session.go:538`) sets `data-bxw-ref="eN"` via `dom.ResolveNode`. However, `center()`, `waitActionable()`, and `fillOne()` (`actions.go`) then call `document.querySelector('[data-bxw-ref="eN"]')` in the top-level `document`, which **cannot cross Shadow DOM or `<iframe>` boundaries**!

### Fix
1. Add helper `sess.resolveElementObject(ctx, el string) (runtime.RemoteObjectID, error)` in `internal/daemon/session.go`:
   - If `el` is a ref (`eN`), use `dom.ResolveNode` on `sess.refs[el]` directly (with the existing `loaderID` guard + `findRefByDescriptor` fallback) to obtain the `RemoteObjectID`.
   - If `el` is a CSS selector, use `runtime.Evaluate` with `document.querySelector(sel)` (`ReturnByValue: false`) to obtain the `RemoteObjectID`.
2. In `center()`, `waitActionable()`, and `fillOne()` (`actions.go`), run the JS via `runtime.CallFunctionOn` on that `ObjectID` (and use `dom.GetBoxModel` / `dom.ScrollIntoViewIfNeeded` for geometry) instead of top-level `document.querySelector`.

---

## Failure Mode 2: Sticky Headers / Cookie Modals Occlude Clicks & `input[type=number/email]` Breaks `el.select()`

1. **Occlusion check (`actions.go:waitActionable`):**
   - After checking `display`/`visibility`/`opacity`/`size`/`disabled`, check `document.elementFromPoint(cx, cy)`: if the hit element is NOT `el` and NOT contained inside `el` (`!el.contains(hit) && !hit.contains(el)`), return `{ok: false, reason: "element is covered by " + hit.tagName + (hit.id ? "#" + hit.id : "")}` so `waitActionable` catches sticky headers/modals instead of clicking the wrong thing!
2. **`el.select()` DOMException + React controlled inputs (`actions.go:fillOne`):**
   - Wrap `el.select()` in `try { ... } catch(_) {}` and fallback to `el.setSelectionRange(0, el.value.length)` or `el.value = ""` + native value setter (`Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set`) + `dispatchEvent(new Event('input', {bubbles: true}))` + `change` event when clearing (`value == ""`) or filling React/Vue controlled inputs.
   - For `contenteditable` elements, use `window.getSelection().selectAllChildren(el)` instead of `document.execCommand("selectAll")` (which selects the entire webpage if focus failed).

---

## Failure Mode 3: `target="_blank"` / Popup Tabs Leave Agent Stuck on Old Tab

When clicking an "Apply" or result link opens a new tab (`target="_blank"`), `actOn` (`actions.go`) only inspects the old tab and reports `"click -> done"`.

### Fix
1. In `actOn` (`actions.go`), record existing `target.ID`s before `fn(ctx, sess)` (fast `d.listTabs()` or `target.TargetCreated` subscription on `browserConn`), and check if a new page target appeared immediately after `settle`.
2. Add `OpenedTab *Tab` (optional) to `ActResult`:
   - Surface `"click -> opened new tab <id> (<url>)"` in `TerseSummary`.
   - Update `d.setActiveTabID(newTab.ID)` and `osport.Current().SetOverlayActiveTab(...)` so the UI and agent immediately know the new tab ID.

---

## Failure Mode 4: Duplicate Role+Name Refs Silently Click Wrong List Item (`snapshot.go:34`)

`findRefByDescriptor` returns the first match for `(Role, Name)`, so on lists with 10 `"Apply"` / `"Delete"` buttons, a benign DOM re-render can silently shift `e47` to `e12`!

### Fix
1. Add `Nth int` (0-based occurrence index of `(Role, Name)` in snapshot order) to `RefDescriptor` in `internal/daemon/snapshot.go`.
2. Update `findRefByDescriptor` to match the `Nth` occurrence (falling back to unique match only when total count of `(Role, Name)` is 1). Add unit tests in `snapshot_test.go`.

---

## Failure Mode 5: Legacy `profiles` vs `-agent` Path Mismatch & `discoverPort` Real-Browser Hijack

1. **`internal/daemon/profile.go:125` (`launchInProfile`):**
   - Uses legacy `filepath.Join(p.LocalAppData(), "bxw", d.br.Name+"-agent")` instead of `p.ProfileDir(d.br.Name)`! Fix to `p.ProfileDir(d.br.Name)`.
2. **`internal/daemon/cdp.go:187` (`discoverPort`):**
   - Checks `d.br.DataDir/DevToolsActivePort` (everyday real browser) **before** `portFile(p, d.br.Name)` (agent instance)! If the user has everyday Brave open with debugging enabled and launches an isolated `bxw launch brave`, `discoverPort` can attach to the real browser instead of the agent!
   - Fix: Check `portFile(p, d.br.Name)` (or `cdpFromProfile(p.ProfileDir(d.br.Name))`) **first**, and only fall back to everyday `d.br.DataDir/DevToolsActivePort` if no agent instance is running.

---

## Failure Mode 6: Concurrent Overlay Prompt / `!new` Race & Bypassed `VerifySubtask` Critic

1. **Single-flight prompt execution & `!new` cancellation (`internal/daemon/agy_dispatch.go`):**
   - Submitting a new prompt or clicking `New` (`!new`) while `dispatchActive == true` currently runs two goroutines mutating `activeConvID`, `pausedPlan`, `activeCancel`, and `dispatchActive` simultaneously.
   - Add a `dispatchMu` (or cancel `activeCancel()` and wait/guard with an atomic generation token) so `!new` / `OnCancel` cancels the active run cleanly and stale goroutines never overwrite `dispatchActive` or `pausedPlan`.
2. **Wire `RunCritic` + `BuildPlan` Error Visibility (`internal/daemon/agy_dispatch.go`):**
   - Currently `orchestratorHooks` leaves `RunCritic: nil`, so `VerifySubtask` passes `extractor`/`form_filler`/`auth_gate` unconditionally, and `BuildPlan` errors are silently swallowed!
   - Wire a lightweight `RunCritic` in `orchestratorHooks` (checking `LiveBrowserState` against `sub.DoneCriteria` when deterministic checks pass), and surface `BuildPlan` failure in `onProgress` (`"Planner fallback..."`) instead of silent failure.
3. **Auto-verify `bxw` MCP config before spawning `agy` (`internal/daemon/agy_dispatch.go`):**
   - Check if `bxw` is present in Antigravity's `mcp_config.json`; if missing, emit a clear actionable error (`"bxw MCP not configured for Antigravity — run: bxw mcp install Antigravity"`).

---

## Failure Mode 7: Multi-Monitor `Tile` / Off-Screen Clamp & Dead Browser Recovery (`overlay_windows.go`)

1. Use `MonitorFromWindow` + `GetMonitorInfoW` (instead of `SPI_GETWORKAREA` primary-only) in `TileProfileAndOverlay` and `setCompact` so tiling and resizing work on Monitor 2+ and never restore off-screen if a monitor is unplugged.
2. When `OnListTabs()` or `OnPrompt` sees `CDP not reachable` because the user closed Chrome/Edge manually, push a clear `"Browser closed — run bxw launch or click Relaunch"` state with a 1-click **Relaunch** button instead of failing silently or staying stuck.

---

## Verification
```powershell
gofmt -l .
go vet ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go test -count=1 ./...
go build -o bxw.exe .
```
