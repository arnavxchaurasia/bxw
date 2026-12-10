# WORKORDER P3 — Fix Duplicate White Window, Failing Edge Test, UI/UX Bugs & S2/S3 CLI/MCP Wiring

**Priority:** P0/P1 Critical Fixes
**Target repo:** `c:\Users\arnav\Downloads\bxw`
**Rules:**
- Read every section carefully; do not skip or approximate.
- After completing all steps, run the exact Verification commands and paste raw output.

---

## Issue 1 (CRITICAL): Two `bxw` Windows (One Totally White, One Normal)

### Root Cause (verified in `go-webview2/webview.go` & `internal/osport/overlay_windows.go`)
1. `github.com/jchv/go-webview2`'s `webview2.NewWithOptions(options)` **ignores `options.Window` completely** and ALWAYS creates its own `WS_OVERLAPPEDWINDOW` window (`w.hwnd`) via `CreateWithOptions`.
2. Meanwhile, `internal/osport/overlay_windows.go` lines 568–575 ALSO calls `procCreateWindowExW` to create `hwnd` (`bxw — Browser Assistant`) and never embeds WebView2 into it.
3. Result: **two windows open every time** — `overlay_windows.go`'s `hwnd` (totally white/blank) and `go-webview2`'s window (the normal one). Worse, `st.hwnd` points to the white ghost window, so `drag`, `minimize`, `close`, `setCompact`, `TileProfileAndOverlay`, `SetOverlayAlwaysOnTop`, `WM_NCHITTEST`, `WM_GETMINMAXINFO`, `WM_EXITSIZEMOVE`, `DwmSetWindowAttribute`, `WM_SETICON`, `registerTrayIcon`, and `DismissOverlay` all operate on the **wrong (white) window**!
4. Additionally, `internal/app/mcp.go:227` (`wrapMCPWebOutput`) calls `osport.Current().PromptWindowOverlay(...)` directly inside the `bxw mcp` process instead of sending `"attention"` to the daemon, spawning a second WebView2 instance sharing the same `DataRoot()/webview2` folder.

### Exact Fix
1. **In `internal/osport/overlay_windows.go` (`runWebViewOverlayLoop`):**
   - **Remove** the `overlayClassOnce.Do(...)` and `procCreateWindowExW.Call(...)` block completely! Do NOT create a second Win32 window.
   - Instead, create WebView2 first:
     ```go
     wv := webview2.NewWithOptions(webview2.WebViewOptions{
         AutoFocus: false,
         DataPath:  filepath.Join(winPlatform{}.DataRoot(), "webview2"),
         WindowOptions: webview2.WindowOptions{
             Title:  "bxw — Browser Assistant",
             Width:  uint(defaultOverlayW),
             Height: uint(defaultOverlayH),
         },
     })
     if wv == nil {
         overlayMu.Lock()
         delete(overlays, st.key)
         overlayMu.Unlock()
         return
     }
     hwnd := uintptr(wv.Window())
     ```
   - Convert `hwnd` (WebView2's single real window) into our sleek borderless topmost floating panel BEFORE `wv.Run()`:
     - Set `GWL_STYLE` (`^uintptr(15)`, i.e. `-16`) to `wsPopup | wsVisible | wsMinimizeBox | wsThickFrame` via `SetWindowLongPtrW`.
     - Set `GWL_EXSTYLE` (`^uintptr(19)`, i.e. `-20`) to `wsExTopmost | wsExAppWindow | wsExNoActivate` via `SetWindowLongPtrW`.
     - Position in the bottom-right work area (`rc.Right - defaultOverlayW - 16`, `rc.Bottom - defaultOverlayH - 16`, `defaultOverlayW`, `defaultOverlayH`) with `SetWindowPos(hwnd, ^uintptr(0), x, y, defaultOverlayW, defaultOverlayH, swpNoActivate | 0x0020 /* SWP_FRAMECHANGED */)`.
     - Call `DwmSetWindowAttribute` (`dwmwaDarkMode`, `dwmwaCornerPref`), `WM_SETICON` (`bigIcon`, `smallIcon`), and `registerTrayIcon(hwnd, smallIcon)` on this `hwnd`.
     - Subclass `hwnd` via `SetWindowLongPtrW(hwnd, ^uintptr(3) /* GWL_WNDPROC */, overlaySubProc)` and store `st.origWP = origWP` so `hostWndProc` forwards unhandled messages (including `WM_SIZE`, `WM_MOVE`, `WM_DESTROY`) to `origWP` (which lets `go-webview2` resize its WebView2 controller properly!).
     - In `hostWndProc` `case wmNcHitTest:`, ONLY return `htTopLeft..htBottomRight` for the 6px outer resize border; otherwise fall through to `origWP`!
     - In `hostWndProc` `case wmDestroy:`, do `unregisterTrayIcon(hwnd)`, clean up `overlayByHwnd`/`overlays`, and **do NOT call `cur.wv.Terminate()` separately before `origWP`** — let `origWP` (`go-webview2`'s `wndproc`) handle `WM_DESTROY` -> `w.Terminate()` cleanly.
2. **In `internal/app/mcp.go:227` (`wrapMCPWebOutput`):**
   - Replace `osport.Current().PromptWindowOverlay(...)` with a non-blocking daemon call:
     ```go
     go func() {
         _, _ = daemon.Call(bName, "attention", map[string]any{
             "title":  "Suspicious page content detected",
             "reason": "Possible prompt injection on " + origin,
             "urgent": true,
         })
     }()
     ```
     Never call `PromptWindowOverlay` directly from `bxw mcp`.

---

## Issue 2: `TestActionsLiveEndToEnd/edge` Fails Deterministically (`e9 is from a previous page (it navigated)`)

`go test -v ./internal/daemon -run TestActionsLiveEndToEnd/edge -count=1` currently fails at `actions_test.go:148`:
`click e9: e9 is from a previous page (it navigated): run bxw snapshot ... again`

### Root Cause
1. In `internal/daemon/session.go:502`:
   ```go
   if sess.refLoader != "" && sess.loaderID(ctx) != sess.refLoader {
       return "", exit.New(exit.User, "%s is from a previous page (it navigated)...", el, sess.id)
   }
   ```
   If `sess.loaderID(ctx)` returns `""` (e.g. `page.GetFrameTree` returns a transient error or empty frame), `"" != sess.refLoader` falsely triggers `"it navigated"`.
2. In `internal/daemon/actions.go:141-157` (`actOn`):
   After `fill` completes, `actOn` refreshes `sess.refs` and `sess.refDescs` from `GetFullAXTree`, **but does NOT update `sess.refLoader = sess.loaderID(actx)`**.
3. In `internal/daemon/actions_test.go:108-115`:
   In `runLiveActionsOnBrowser`, `d.launch(true, ts.URL, false)` opens a tab at `ts.URL` AND line 108 immediately calls `d.gotoURL(tabID, ts.URL, ...)` on that same loading tab. In Edge headless, the first navigation's `LoaderID` can settle just after `wait(Selector)` if `gotoURL` raced with initial launch load.

### Exact Fix
1. In `internal/daemon/session.go:501-504`:
   ```go
   if sess.refLoader != "" {
       if cur := sess.loaderID(ctx); cur != "" && cur != sess.refLoader {
           return "", exit.New(exit.User, "%s is from a previous page (it navigated): run bxw snapshot %s again", el, sess.id)
       }
   }
   ```
   (And apply the same `cur != ""` guard in `actions.go:732`!)
2. In `internal/daemon/actions.go:146` (inside `actOn` when refreshing `sess.refs` and `sess.refDescs`):
   Also refresh `if cur := sess.loaderID(actx); cur != "" { sess.refLoader = cur }` when `r.Navigated` is false or after rebuilding `sess.refs`.
3. In `internal/daemon/actions_test.go:111`:
   Wait for `waitCond{Load: true}` before `waitCond{Selector: "input#username"}` so Edge finishes initial `ts.URL` navigation before `snapshot()` captures `refLoader`.

---

## Issue 3: Remaining UI / UX Bugs in `internal/osport/assets/ui.html` & `overlay_windows.go`

1. **Header cramping (`defaultOverlayW = 430` with 9 header buttons):**
   - Increase `defaultOverlayW` in `internal/osport/overlay_windows.go` from `430` to `470` (and `defaultOverlayH` from `340` to `380`) so all header controls (`Show`, `Tile`, `📌`, `▾`, `★`, `⚙`, `New`, `–`, `×`) and the status pill + timer fit cleanly without squishing at 125%/150% DPI.
2. **Auto-voice interval leak (`ui.html:398`):**
   - Line 398 calls `clearTimeout(voiceTimer)` instead of `clearInterval(voiceTimer)`! Multiple `input` events stack multiple intervals and auto-send prematurely. Fix to `clearInterval(voiceTimer)`.
3. **`New` button doesn't clear old `toolLog` / `previewImg` / `detailCard` (`ui.html:337`):**
   - When `#btnNew` (`!new`) is clicked, reset `toolLog = []`, `toolFeed.style.display = 'none'`, `toolFeed.textContent = ''`, `stepsCard.style.display = 'none'`, `detailCard.style.display = 'none'`, and `previewImg.style.display = 'none'`.
4. **`SetOverlayActiveTab` doesn't pass `active_url` (`overlay_windows.go:500` + `actions.go:319`):**
   - When switching tabs or running `snapshot`/`actOn`, `SetOverlayActiveTab` only passes `active_tab`, so `updateChips(url)` in `ui.html` never updates chips when the user switches tabs externally.
   - Update `SetOverlayActiveTab(profileDir, tabLabel, tabURL string)` (or add `active_url`) across `osport.go`, `overlay_windows.go`, `platform_linux.go`, `platform_darwin.go`, `platform_fallback.go`, and pass `rawURL` from `actions.go:319` (`highlightActiveTab`).
5. **Expand Profile Drawer (`ui.html:262-268`):**
   - Add `Phone`, `City/Location`, `GitHub`, `LinkedIn`, and `Preferred Locations` fields to `#profileDrawer` (wired into `getProfile` / `saveProfile`) so users can configure all essential applicant fields directly from the UI without editing JSON by hand.

---

## Issue 4: Expose `S2` (`--read-only`) and `S3` (`--dry-run`) on CLI & MCP

Currently `S2` (`BXW_READ_ONLY` / `req.Args["read_only"]`) and `S3` (`req.Args["dry_run"]`) only exist in `daemon/server.go`, with **no CLI flags or MCP tool arguments** in `internal/app/app.go` or `internal/app/mcp.go`!
### Fix
1. In `internal/app/app.go`:
   - Support `--read-only` globally (e.g. if `--read-only` is passed to `bxw`, set `BXW_READ_ONLY=1` or pass `"read_only": true` to daemon calls) and document it in `usage()`.
   - Support `--dry-run` on `runClick`, `runFill`, and `runUpload` (`args["dry_run"] = true`).
2. In `internal/app/mcp.go`:
   - Add optional `"dry_run"` boolean property to `click`, `fill`, and `upload` MCP tool schemas and forward `argBool(args, "dry_run")` to `daemon.Call(...)`.
   - Document `BXW_READ_ONLY=1` in `bxw mcp --help` / `usage()`.
3. Update `docs/WORKORDER_roadmap_beyond_bx.md` dashboard rows `R1`, `R2`, `S2`, `S3` ONLY after verifying their tests & commits match `scripts/verify-roadmap.sh`.

---

## Verification (run ALL and paste complete raw output)
```powershell
gofmt -l .
go vet ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go test -count=1 ./...
go build -o bxw.exe .
bash scripts/verify-roadmap.sh
```
Plus live Windows overlay smoke check:
1. Run `.\bxw.exe stop edge` (if running), then `.\bxw.exe launch edge https://example.com`.
2. Confirm via `Get-Process` / `EnumWindows` (or visually) that **only ONE** `bxw — Browser Assistant` window exists (dark-glass WebView2 UI, **zero white ghost window**), and `Show`/`Hide`/`Tile`/`Compact`/`Pin`/`Minimize`/`Close` all act on that single window.
3. Run `.\bxw.exe stop edge` when done.
