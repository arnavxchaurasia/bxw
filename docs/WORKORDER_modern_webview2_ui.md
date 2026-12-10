# Workorder: Flagship Resizable WebView2 UI, Blue Tab Visuals & AI-Dynamic UX (`bxw`)

## Goal
Replace the Win32 GDI overlay in `overlay_windows.go` with a **sleek, modern HTML5/CSS3 floating command center** powered by Windows 11's built-in **WebView2** (`github.com/jchv/go-webview2`, pure Go, **zero CGO**, `//go:build windows` only), plus **live blue browser-tab visuals over CDP** and **AI-enabled dynamic UI features**.

---

## Step 1: Browser Visuals (`Blue Tab Outline + Element Spotlight + Tab-Bar Badge`)

Add `internal/daemon/visual_indicator.go` (pure CDP `Runtime.evaluate`, works on Chrome/Edge/Brave/Vivaldi with zero extensions):
1. **`SetTabWorkingVisual(ctx, conn, active bool, actionLabel string)`:**
   - When `active == true`:
     - Injects a non-blocking `pointer-events: none; position: fixed; inset: 0; z-index: 2147483647; border: 3px solid #3B82F6; box-shadow: inset 0 0 18px rgba(59,130,246,0.35); border-radius: 4px;` overlay (`id="__bxw_active_border"`) + a subtle top-right pill (`"● bxw: " + actionLabel`).
     - Saves `window.__bxwOrigTitle` and prefixes `document.title = "● [bxw] " + origTitle` so the user can spot the active tab right in Chrome's top tab strip even with 15 tabs open.
   - When `active == false`:
     - Removes `#__bxw_active_border` and restores `document.title = window.__bxwOrigTitle`.
2. **`PulseElementSpotlight(ctx, conn, x, y float64)`:**
   - Before `click` / `fill` at `(x, y)`, briefly renders a `600ms` pulsing `#3B82F6` ring around the target coordinates so the user sees every action in real time.
3. Wire into `actions.go`, `nav.go`, and `server.go` when `!d.headless` (and clear on task completion / `Stop` / `teardownBrowser`).

---

## Step 2: `Show` ↔ `Hide`, `Tile` Snap, Cancel & Balanced Guardrails (`osport` + `actions.go`)

1. **`internal/osport/osport.go`:**
   Add to `Platform`:
   - `SendProfileWindowToBack(profileDir string) bool` — pushes Chrome behind IDE (`HWND_BOTTOM` with `SWP_NOACTIVATE`, keeping it live).
   - `TileProfileAndOverlay(profileDir string) bool` — snaps Chrome to the left `72%` of `SPI_GETWORKAREA` and `bxw` to the right `28%` side-by-side.
   - `SetOverlayAlwaysOnTop(profileDir string, onTop bool)`
   Add `OnCancel func()`, `OnSwitchTab func(tabID string)`, `OnApproveOnce func(origin, cap string)`, `OnSaveProfile func(json string) error`, and `OnRequestPreview func() string` to `OverlayPrompt`.
2. **Balanced Guardrail (`internal/daemon/actions.go`):**
   - Auto-allow `upload` when the file matches the user's saved `resume_path` (or `role_pitches[*].resume_path`) in `applicant_profile.json` (still validated by `safety.ValidateUploadPath`).
   - Keep strict gating on `CapFormSubmit`, `CapDelete`, `CapPurchase`, `CapEval`, and sensitive local paths.

---

## Step 3: Resizable, Draggable Win32 Host + Embedded WebView2 (`internal/osport/overlay_windows.go`)

1. **Dependency (`//go:build windows` only):** `go get github.com/jchv/go-webview2@latest`.
2. **Win32 Host Window:**
   - `WS_POPUP | WS_VISIBLE | WS_MINIMIZEBOX | WS_THICKFRAME` + `WS_EX_TOPMOST | WS_EX_APPWINDOW | WS_EX_NOACTIVATE`.
   - `DWMWA_WINDOW_CORNER_PREFERENCE = DWMWCP_ROUND`, `DWMWA_USE_IMMERSIVE_DARK_MODE = 1`, `bxw` `HICON`/`HICONSm` + System Tray Icon (`Shell_NotifyIconW`).
   - **8-Edge & Corner Resizing (`WM_NCHITTEST`):** `6px` border hit-testing returning `HTLEFT`/`HTRIGHT`/`HTTOP`/`HTBOTTOM` and corners (`10..17`).
   - **`WM_GETMINMAXINFO`:** `min = {340, 156}`, `max = {780, 760}`.
   - **`WM_SIZE`:** Resize WebView2 bounds to `GetClientRect`.
   - **`WM_EXITSIZEMOVE`:** Persist user's dragged `(x, y)` and `(w, h)`.
   - **Auto-restore on `NEEDS_CONTEXT` / `GUARDRAIL`:** If `bxw` was minimized when `needs_context` or `guardrail` fires, restore it (`SW_SHOWNOACTIVATE`) with an amber attention pulse.
   - **Header Drag:** `postMessage({type:"drag"})` → `ReleaseCapture()` + `SendMessageW(hwnd, WM_NCLBUTTONDOWN, HTCAPTION, 0)`.

---

## Step 4: AI-Enabled Modern HTML/CSS/JS UI (`internal/osport/assets/ui.html`, `//go:embed`)

Build a **dark-glass (`#0B0D14` / `#131722`) Arc/Raycast-grade UI** with `Segoe UI Variable` typography, `tabular-nums`, and state-reactive ambient header glow:

1. **Top Header (Draggable):**
   - `bxw` SVG logo + live status pill + elapsed timer (`00:14`) while working.
   - **`Show` ↔ `Hide`** toggle (pops Chrome to top → `Hide`; pushes Chrome behind IDE → `Show`).
   - **`Tile`** button (1-click 72%/28% side-by-side snap with Chrome).
   - **`📌 Pin`** (`Always on Top` toggle), **`▾` Compact** (slim pill toggle), **`⚙` Profile** (inline drawer), **`New`** (reset conversation), **`–`** (Minimize), **`×`** (Close).
2. **Active Tab Bar & Multi-Tab Switcher:**
   - Clickable `Active Tab: <domain> — <title>` pill → opens dropdown listing all open Chrome tabs with 1-click **Focus Tab**.
3. **Context-Aware Dynamic Quick Chips & Domain Selector:**
   - Domain pill (`General` | `AI` | `SWE`) showing active resume/project pitch.
   - Dynamic chips generated from active page URL/title (e.g. Internshala: *Filter Software / No Sales*, *Check Login*, *Fill Form*; YouTube: *Play Top Video*, *Summarize*; GitHub: *Summarize Repo*; Generic: *Summarize Page*, *Inspect Form*).
4. **Live Step Checklist, Tool Feed & `Stop` Button:**
   - Animated checklist (`✓` / spinner / `○` / `✕`, supports parallel steps), collapsible 3-line live tool feed (`→ goto`, `→ snapshot`), and red **`Stop`** button (`OnCancel`).
5. **Interactive Result Cards & Live Mini-Preview:**
   - Renders structured results (e.g. internship cards with Company/Stipend/Location + 1-click **Open** / **Apply** buttons) instead of flat text.
   - When Chrome is in `Hide` mode and `working == true`, displays a compact live screenshot thumbnail (`OnRequestPreview`) so you can watch progress without switching windows.
6. **Guardrail (`🛡️`) & Context Card + 1-Click Approval:**
   - Highlighted amber/red card for `NEEDS_CONTEXT` / `GUARDRAIL` / `error` with quick-reply chips (`"Logged in ✓"`, `"Proceed"`, `"Cancel"`) and an **"Approve Once"** button for `perms` blocks.
7. **History & Saved Shortcuts Drawer:**
   - View recent tasks, click **Re-run**, or **Pin as Shortcut** (`★`).
8. **Auto-Growing `<textarea>` + Safe Voice Mic:**
   - Smoothly grows `1`–`6` lines, `Enter` sends, `Shift+Enter` newline, `Up`/`Down` history.
   - **Mic (`Win + H`):** Manual send by default, with an opt-in **`Auto 6s`** toggle pill (shows live 6s countdown + Cancel when enabled).

---

## Step 5: Verification
```powershell
go test -count=1 ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go build -o bxw_new.exe .
```
