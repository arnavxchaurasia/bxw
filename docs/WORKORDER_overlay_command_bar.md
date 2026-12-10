# Workorder: Modern Floating Command Bar Overlay (Input Box + Mic + Direct AGY Dispatch) (`bxw`)

## Goal
Upgrade the existing bottom-right `overlay_windows.go` pill in `bxw` into a sleek, modern Windows 11 **floating mini-command bar** so the user can:
1. See browser status (`Ready` / `Needs review`) and click **Show** (pops Chrome to top) or **×** (dismiss).
2. **Type a follow-up prompt** directly into an embedded input box — or click the **Mic** button to dictate via Windows 11 Voice Typing (`Win + H`) — and hit **Enter / Send** without switching back to the Antigravity IDE.
3. Keep `WS_EX_NOACTIVATE` when appearing so it **never** steals focus while the user is working; only activate keyboard focus when the user explicitly clicks the input box or Mic button.

---

## Step 1: Pass Antigravity Env & Dispatch Submitted Prompts (`internal/daemon/` & `internal/osport/`)

### 1.1 `internal/osport/osport.go`
Update `OverlayPrompt` to accept an optional callback when the user submits a prompt from the overlay:
```go
type OverlayPrompt struct {
	ProfileDir string
	Browser    string // e.g. "Google Chrome"
	Title      string // short heading
	Subtitle   string // status line
	Urgent     bool   // false = blue dot, true = amber dot
	OnPrompt   func(prompt string) (statusMsg string, err error)
}
```
*(In `platform_darwin.go`, `platform_linux.go`, `platform_fallback.go`, no signature change is needed since `OverlayPrompt` is already the parameter type.)*

### 1.2 `internal/daemon/agy_dispatch.go` (New File)
Implement `dispatchPromptToAGY(prompt string) (string, error)`:
1. Read `ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN` (plus optional `ANTIGRAVITY_PROJECT_ID`) from `os.Getenv` (forwarded into `__daemon` when spawned by `bxw mcp`, or stored on `Daemon` from RPC env/args).
2. If both `ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN` are non-empty:
   - `POST http://<ANTIGRAVITY_LS_ADDRESS>/product.v1.ConversationService/CreateConversation` with headers:
     - `Content-Type: application/json`
     - `Connect-Protocol-Version: 1`
     - `x-antigravity-csrf-token: <ANTIGRAVITY_CSRF_TOKEN>`
   - Body:
     ```json
     {
       "projectId": "<ANTIGRAVITY_PROJECT_ID if set>",
       "title": "bxw: <first 48 chars of prompt>",
       "model": "flash",
       "tags": ["bxw-overlay"],
       "prompt": [{"text": "<prompt>"}]
     }
     ```
   - Timeout: `10s`. On HTTP 2xx, return `"Sent to Antigravity ✓"`, `nil`.
3. **Fallback** (when `ANTIGRAVITY_LS_ADDRESS` / token are not set, e.g. standalone CLI):
   - Save the prompt into `contextmgr` (`bxw` session context) AND copy it to the Windows clipboard (via a small `osport.CopyText(s string)` helper using `user32.dll` `OpenClipboard`/`SetClipboardData(CF_UNICODETEXT)` on Windows, no-op elsewhere).
   - Return `"Saved & copied to clipboard ✓"`, `nil`.

### 1.3 Wire `OnPrompt` in `internal/daemon/cdp.go`, `server.go`, `actions.go`
Wherever `PromptWindowOverlay` is called, pass:
```go
OnPrompt: dispatchPromptToAGY,
```

---

## Step 2: Upgrade `internal/osport/overlay_windows.go` to Modern Command Bar

Redesign the floating window (`overlayW = 412`, `overlayH = 128`, positioned bottom-right of `SPI_GETWORKAREA` with `16px` margin):

### 2.1 Visual Design (Modern Win11 Dark Card)
- Window attributes:
  - `DWMWA_WINDOW_CORNER_PREFERENCE (33) = DWMWCP_ROUND (2)`
  - `DWMWA_USE_IMMERSIVE_DARK_MODE (20) = 1`
  - `DWMWA_BORDER_COLOR (34) = 0x003F3F46` (crisp 1px slate border)
- Surface palette:
  - Card background: `#18181B` (`RGB(24, 24, 27)`)
  - Input bar container: `#27272A` (`RGB(39, 39, 42)`), rounded `8px`, `1px` border `#3F3F46` (turns `#3B82F6` when focused).
  - Status dot (`8×8` ellipse): `#3B82F6` (ready), `#F59E0B` (urgent/review), `#10B981` (sent!).
  - Typography: `Segoe UI` (`13px` semibold `#FAFAFA` title, `11px` `#A1A1AA` subtitle, `12px` `#FAFAFA` input).
- Layout:
  - **Top row (`y = 12..54`):** Status dot + Title + Subtitle on left; compact **`Show`** pill (`#2563EB`) and **`×`** icon button (`#27272A`) on right.
  - **Bottom row (`y = 66..112`):** Rounded input container (`x = 14..398`):
    - Embedded Win32 **`EDIT`** child control (`WS_CHILD | WS_VISIBLE | ES_AUTOHSCROLL`) with `EM_SETCUEBANNER` placeholder `"Ask next browser task..."`.
    - Handle `WM_CTLCOLOREDIT` so the `EDIT` control has `#27272A` background and `#FAFAFA` text (zero ugly white box!).
    - Subclass `editHwnd` (`SetWindowLongPtrW` `GWLP_WNDPROC`) so pressing **`Enter`** (`WM_KEYDOWN` `VK_RETURN`) triggers prompt submission instead of beeping.
    - **Mic button** (`28×28` rounded icon button inside the right side of the input bar): draws a clean vector microphone icon (GDI ellipse + stem + arc) and tooltip/hover highlight (`#3F3F46`).
    - **Send button** (`32×28` rounded accent button `#2563EB`, hover `#3B82F6`): draws a crisp `➤` / arrow icon.

### 2.2 Non-Stealing Focus + Click-to-Type + Mic (`Win + H`)
1. **Default state (`WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE`):**
   - When the overlay appears or updates, it **never** steals focus from the user's IDE or browser.
   - In `WM_MOUSEACTIVATE`:
     - If cursor is over **`Show`** or **`×`**, return `MA_NOACTIVATE` (`3`) so clicking `Dismiss` never steals focus.
     - If cursor is over the **input box** or **Mic** or **Send**, return `MA_ACTIVATE` (`1`) and `SetFocus(editHwnd)`!
2. **Mic button click (`triggerVoiceTyping`):**
   - `SetForegroundWindow(overlayHwnd)`
   - `SetFocus(editHwnd)`
   - Send `Win + H` via `user32.dll` `SendInput` (`VK_LWIN` down, `'H'` down, `'H'` up, `VK_LWIN` up) to launch Windows 11's native Voice Typing directly into the input box!
3. **Send / Enter click (`submitOverlayPrompt`):**
   - Read text from `editHwnd` via `GetWindowTextW`; if empty/whitespace, ignore.
   - Clear `editHwnd`, set subtitle to `"Sending..."`, and run `req.OnPrompt(text)` in a background goroutine (never block the Win32 message loop!).
   - On completion, `PostMessageW(hwnd, wmOverlayStatus, ...)` to update subtitle to `"Sent to Antigravity ✓"` (with green dot) or error message, then repaint.

---

## Step 3: Tests & Verification
1. `internal/daemon/agy_dispatch_test.go`:
   - Test `dispatchPromptToAGY` against a mock `httptest.Server` (`ANTIGRAVITY_LS_ADDRESS` + `ANTIGRAVITY_CSRF_TOKEN`) verifying the `CreateConversation` JSON payload and headers.
   - Test fallback path when env vars are unset (returns `"Saved & copied to clipboard ✓"` without error).
2. Run full verification:
   ```powershell
   go test -count=1 ./...
   $env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
   $env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
   go build -o bxw.exe .
   ```
