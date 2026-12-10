# Workorder: Non-Blocking Window Overlay Prompt & Topmost Focus (`bxw`)

## Goal
When `bxw` launches a visible (non-headless) Chromium browser from the background daemon (`__daemon`), Windows' Foreground Lock keeps the browser behind the user's active IDE window.

Instead of forcefully stealing focus on every command, `bxw` should:
1. Keep the browser **visible in the taskbar** (never `--headless=new` unless requested) so the user can manually click it anytime while the agent works.
2. Show a **subtle, modern, non-blocking Windows 11 floating pill** in the bottom-right corner (`WS_EX_NOACTIVATE` — never steals keyboard focus or interrupts typing) asking if the user wants to bring the browser to the very top:
   - **At session start** (non-headless `launch`, both fresh launch and attach).
   - **When human review / CAPTCHA is needed** (via a new `attention` daemon RPC / `request_attention` MCP tool, plus lightweight CAPTCHA detection).
3. When the user clicks **Show**, forcefully pop that browser profile's window to the **very top** of the Z-order above all other processes.
4. When the user clicks **Dismiss** (or ignores it while finishing their current work), keep the browser running quietly in the taskbar; the pill stays available until clicked, updated, or the browser stops.

---

## Prerequisite Fix (Broken Test File)
1. **`internal/redact/redact_test.go` (line 1)**:
   Remove the stray text `Windows blocks it from rendering a visible window on your desktop regardless of ShowWindow.` before `package redact` so line 1 is `package redact`.

---

## Step 1: Extend `osport.Platform` Seam
All OS-specific code MUST stay behind `internal/osport`. Do NOT branch on `GOOS` in `internal/daemon` or `internal/app`.

### 1.1 `internal/osport/osport.go`
Add the `OverlayPrompt` struct and three methods to the `Platform` interface:

```go
// OverlayPrompt configures the non-blocking desktop overlay asking the user
// whether to bring a background browser window to the front.
type OverlayPrompt struct {
	ProfileDir string
	Browser    string // e.g. "Google Chrome"
	Title      string // short heading, e.g. "Chrome is ready in background"
	Subtitle   string // e.g. "Click Show to bring to top, or open from taskbar."
	Urgent     bool   // false = subtle accent (launch), true = amber accent (CAPTCHA / review)
}
```

Add to `Platform`:
```go
	// FocusProfileWindow finds the visible top-level browser window for profileDir
	// and brings it to the very top of the Z-order. Returns true if a window was found.
	FocusProfileWindow(profileDir string) bool
	// PromptWindowOverlay displays (or updates in-place) a non-blocking, no-activate
	// floating prompt in the bottom-right work area. Clicking Show calls FocusProfileWindow.
	// Safe no-op if the profile window is already in the foreground.
	PromptWindowOverlay(req OverlayPrompt)
	// DismissOverlay closes any active overlay prompt for profileDir.
	DismissOverlay(profileDir string)
```

### 1.2 `internal/osport/platform_other.go`
Add no-op stubs on `stubPlatform` so Linux/macOS cross-builds stay green:
```go
func (stubPlatform) FocusProfileWindow(profileDir string) bool { return false }
func (stubPlatform) PromptWindowOverlay(req OverlayPrompt)     {}
func (stubPlatform) DismissOverlay(profileDir string)          {}
```

---

## Step 2: Implement Windows Focus & Modern Floating Pill (`internal/osport/platform_windows.go`)

Use pure Win32 (`user32.dll`, `gdi32.dll`, `dwmapi.dll` via `golang.org/x/sys/windows` `NewLazySystemDLL`) — zero external binaries or PowerShell subprocesses.

### 2.1 Finding the Browser `HWND` by `profileDir`
Do **not** rely solely on `d.agentPID` (when `bxw` attaches to an already-running browser, `agentPID` is `0`, and Chrome is multi-process).
Implement `findProfileWindow(profileDir string) windows.HWND`:
1. If `strings.TrimSpace(profileDir) == ""`, return `0`.
2. Normalize `needle := strings.ToLower(profileDir)`.
3. Call `EnumWindows` with a `syscall.NewCallback` that checks each `hwnd`:
   - `IsWindowVisible(hwnd) != 0`
   - `GetWindowTextLengthW(hwnd) > 0` (skips hidden Chrome helper/tool windows)
   - `GetClassNameW(hwnd, ...)` starts with `"Chrome_WidgetWin_"`
   - `GetWindowThreadProcessId(hwnd, &pid)` -> check `processCommandLine(pid)` (already implemented in `platform_windows.go`!) contains `needle` (`strings.Contains(strings.ToLower(cl), needle)`).
   - If matched, store `hwnd` and return `0` to stop enumeration.
4. Helper `isProfileForeground(profileDir string) bool`:
   - `fg := GetForegroundWindow()`
   - If `fg == 0`, return `false`.
   - Check `GetWindowThreadProcessId(fg, &pid)` -> `strings.Contains(strings.ToLower(processCommandLine(pid)), strings.ToLower(profileDir))`.

### 2.2 `FocusProfileWindow(profileDir string) bool`
1. `hwnd := findProfileWindow(profileDir)` — if `hwnd == 0`, return `false`.
2. Restore/show **without** un-maximizing an already-maximized window:
   - If `IsIconic(hwnd) != 0`: `ShowWindow(hwnd, SW_RESTORE)` (`9`)
   - Else: `ShowWindow(hwnd, SW_SHOW)` (`5`)
3. Force Z-order to the very top, bypassing Windows' Foreground Lock:
   - `fg := GetForegroundWindow()`
   - `curTid := GetCurrentThreadId()`
   - `targetTid := GetWindowThreadProcessId(hwnd, nil)`
   - `fgTid := uint32(0)` (if `fg != 0`, `GetWindowThreadProcessId(fg, &fgTid)`)
   - Attach thread input if `fgTid != 0 && fgTid != curTid`: `AttachThreadInput(curTid, fgTid, 1)` (defer detach). Also attach `curTid` to `targetTid` if `targetTid != 0 && targetTid != curTid` (defer detach).
   - Pop Z-order:
     - `SetWindowPos(hwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_SHOWWINDOW)` (`HWND_TOPMOST = ^uintptr(0)`, `HWND_NOTOPMOST = ^uintptr(1)`)
     - `SetWindowPos(hwnd, HWND_NOTOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_SHOWWINDOW)`
   - `SetForegroundWindow(hwnd)`
   - `BringWindowToTop(hwnd)`
4. Return `true`.

### 2.3 `PromptWindowOverlay(req OverlayPrompt)` & `DismissOverlay(profileDir string)`
Design a clean, subtle, modern Windows 11 dark-mode pill that **never steals focus**:
1. **Guard:** If `req.ProfileDir == ""` or `isProfileForeground(req.ProfileDir)` is `true`, return immediately (don't prompt if the user is already looking at that browser).
2. **Per-profile singleton state:** Maintain a package-level map `overlays map[string]*overlayState` protected by `sync.Mutex` (`key = strings.ToLower(req.ProfileDir)`).
   - If an overlay is already open for `req.ProfileDir`, update its `Title`, `Subtitle`, `Urgent` fields under mutex and `PostMessageW(hwnd, wmOverlayUpdate, 0, 0)` so it updates in-place instead of stacking windows.
   - Otherwise, spawn a goroutine that calls `runtime.LockOSThread()` and runs the Win32 window + message loop.
3. **Window creation:**
   - Register a window class (`bxwOverlayClass`) once via `sync.Once`.
   - `SPI_GETWORKAREA` (`SystemParametersInfoW(0x0030, 0, &rc, 0)`) to get the desktop work area excluding the taskbar.
   - Size: `w = 356`, `h = 84`, positioned at `x = rc.Right - w - 16`, `y = rc.Bottom - h - 16`.
   - `CreateWindowExW`:
     - `dwExStyle = WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE`
     - `dwStyle = WS_POPUP | WS_VISIBLE`
   - Windows 11 rounded corners & dark frame via `dwmapi.dll` `DwmSetWindowAttribute`:
     - `DWMWA_WINDOW_CORNER_PREFERENCE (33) = DWMWCP_ROUND (2)`
     - `DWMWA_BORDER_COLOR (34) = 0x00342E2E` (subtle dark border, BGR format)
4. **Window procedure (`wndProc`):**
   - `WM_MOUSEACTIVATE`: return `MA_NOACTIVATE` (`3`) so clicking or hovering **never** steals focus from the user's IDE.
   - `WM_PAINT`: double-buffered (`CreateCompatibleDC` + `CreateCompatibleBitmap` + `BitBlt`) GDI render:
     - Background: `#18181B` (`RGB(24, 24, 27)`), 1px border `#2E2E36`.
     - Status dot (8×8 ellipse on left): `#3B82F6` (blue) when `!Urgent`, `#F59E0B` (amber) when `Urgent`.
     - Title: `Segoe UI`, 13px semibold, `#FAFAFA`, single-line ellipsis (`DT_END_ELLIPSIS`).
     - Subtitle: `Segoe UI`, 11px regular, `#A1A1AA`, single-line ellipsis.
     - Two right-aligned pill buttons (hit-tested rects stored on state):
       - **`Show`**: `#2563EB` (hover `#3B82F6`), white text.
       - **`Dismiss`**: `#27272A` (hover `#3F3F46`), `#D4D4D8` text.
   - `WM_MOUSEMOVE`: track hover state (`TrackMouseEvent` with `TME_LEAVE`) and invalidate only if hover target changed.
   - `WM_LBUTTONUP`:
     - If inside **`Show`** rect: destroy overlay window (`DestroyWindow(hwnd)`) and call `winPlatform{}.FocusProfileWindow(profileDir)`.
     - If inside **`Dismiss`** rect: `DestroyWindow(hwnd)`.
   - `WM_DESTROY`: remove entry from `overlays` map and call `PostQuitMessage(0)`.
5. **`DismissOverlay(profileDir string)`:**
   - Look up `hwnd` in `overlays` under mutex; if present, `PostMessageW(hwnd, WM_CLOSE, 0, 0)`.

---

## Step 3: Wire into Daemon & MCP

### 3.1 `internal/daemon/server.go`
1. Add `profileDir string` and `lastPromptAt time.Time` / `lastPromptURL string` to `Daemon` struct.
2. In `teardownBrowser()` (or `"stop"` handler before exiting), call `osport.Current().DismissOverlay(d.profileDir)`.
3. Add a new RPC case `"attention"`:
   - Args: `reason` (string, optional), `title` (string, optional), `urgent` (bool, default `true`).
   - If `!d.headless && d.profileDir != ""`:
     Call `osport.Current().PromptWindowOverlay(osport.OverlayPrompt{...})` with `Urgent: urgent`, `Title: title` (default `"Needs your review in " + d.br.Label`), `Subtitle: reason` (default `"Click Show to bring browser to top, or open from taskbar."`).
   - Return `{"prompted": !d.headless}`.

### 3.2 `internal/daemon/cdp.go`
In `(d *Daemon) launch(headless bool, targetURL string, realProfile bool) error`:
1. Store `d.mu.Lock(); d.profileDir = profileDir; d.headless = headless; d.mu.Unlock()` on **both** the attach branch (`cdpFromProfile`) and the fresh launch branch.
2. When `!headless` (on **both** attach and fresh launch):
   Call `p.PromptWindowOverlay(osport.OverlayPrompt{...})` with:
   - `ProfileDir: profileDir`
   - `Browser: d.br.Label`
   - `Title: d.br.Label + " is running in background"`
   - `Subtitle: "Click Show to bring to top, or open from taskbar."`
   - `Urgent: false`
   *(Do NOT block `launch` waiting for the user.)*

### 3.3 `internal/daemon/actions.go` & `internal/daemon/snapshot.go` (Lightweight CAPTCHA Detection)
In `snapshot` (or after `buildSnapshot` when `!d.headless`), scan the page URL/title (and/or top-level AX node names) for obvious human-verification challenges (`"verify you are human"`, `"recaptcha"`, `"hcaptcha"`, `"cloudflare"`, `"turnstile"`, `"captcha"`):
- Debounce using `d.lastPromptURL` + `d.lastPromptAt` (only re-prompt if URL changed or >60s elapsed).
- Call `osport.Current().PromptWindowOverlay` with `Urgent: true`, `Title: "CAPTCHA / review needed"`, `Subtitle: "Click Show to solve it in " + d.br.Label`.

### 3.4 `internal/app/mcp.go`
Register a new MCP tool `request_attention` in the tool list and handler:
- Parameters: `browser` (optional string), `reason` (string, description: `"Why human review is needed (e.g. Solve CAPTCHA, 2FA, or confirm checkout)"`), `title` (optional string).
- Calls `daemon.Call(bName, "attention", map[string]any{"title": title, "reason": reason, "urgent": true})`.

---

## Step 4: Tests & Verification
1. Add unit tests in `internal/osport/platform_test.go` (or `platform_windows_test.go` + `daemon_test.go`):
   - `FocusProfileWindow("")` returns `false` without panicking.
   - `DismissOverlay("")` and `DismissOverlay("nonexistent")` are safe no-ops.
   - Daemon `"attention"` RPC returns `{"prompted": false}` in headless mode and handles missing args gracefully.
2. Run and confirm all pass:
   ```powershell
   go test ./...
   $env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
   go build -o bxw.exe .
   ```
3. Manual smoke test on Windows:
   - Maximize IDE, run `.\bxw.exe launch chrome https://youtube.com`.
   - Confirm Chrome opens in the taskbar **without** stealing focus from the IDE.
   - Confirm the subtle dark pill appears in the bottom-right corner without interrupting typing.
   - Click **Show** → Chrome pops to the very top above the IDE.
   - Run `.\bxw.exe stop chrome` → pill (if open) dismisses cleanly.
