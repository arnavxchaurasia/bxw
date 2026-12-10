# Workorder: Native Windows `.exe` Polish — Embedded App Icon, Drag-Anywhere (`WM_NCHITTEST`), DPI Sharpness, Tray Icon & History (`bxw`)

## Goal
Make `bxw.exe` look and feel like a refined, native Windows 11 desktop app:
1. **Proper `bxw` Logo in Task Manager, File Explorer, Taskbar & Alt+Tab:** Embed a crisp multi-res `.ico` + `VERSIONINFO` + Per-Monitor-V2 DPI manifest via `.syso` resource AND set `WM_SETICON` (`ICON_BIG` / `ICON_SMALL`) on the overlay window.
2. **Drag Anywhere on Screen (`WM_NCHITTEST`):** Clicking and dragging anywhere on the header/background (`HTCAPTION`) smoothly moves the floating command bar, and remembers its dragged `(x, y)` position across dynamic resizes (clamped inside `SPI_GETWORKAREA`).
3. **Native Win11 Polish:**
   - **Per-Monitor V2 DPI Awareness** (razor-sharp `Segoe UI` on 125%/150% laptop displays).
   - **Pointer cursors (`WM_SETCURSOR`):** `IDC_HAND` on clickable buttons (`Show`, `–`, `×`, `Mic`, `Send`).
   - **Prompt History (`Up` / `Down` arrows):** Cycle through recent submitted prompts in the input box.
   - **System Tray Icon (`Shell_NotifyIconW`):** Left-click restores/focuses the bar; right-click menu (`Show Browser`, `Toggle Command Bar`, `New Task`, `Stop Daemon`).

---

## Step 1: Generate Crisp `bxw` Icon & Embedded Windows `.syso` Resource

1. **Create `scripts/gen_winres.go` (pure Go, zero external tools):**
   - Programmatically render a crisp, modern `bxw` app icon (rounded dark-indigo `#1E1B4B` → `#2563EB` badge with a clean geometric `B` / browser-cursor glyph) at `16×16`, `32×32`, `48×48`, and `256×256` RGBA PNGs.
   - Write `internal/osport/assets/bxw.ico` (standard ICO header + PNG frames).
   - Also emit a valid COFF `.rsrc` object `bxw_windows_amd64.syso` (and `bxw_windows_arm64.syso` if targeting ARM64) in the repo root containing:
     - `RT_GROUP_ICON` / `RT_ICON` (`IDI_ICON1 = 1`) so **Task Manager, File Explorer, Taskbar, and Alt+Tab** display the `bxw` logo.
     - `RT_MANIFEST` (`CREATEPROCESS_MANIFEST_RESOURCE_ID = 1`) enabling `<dpiAwareness>PerMonitorV2</dpiAwareness>`.
     - `RT_VERSION` (`VS_VERSION_INFO`) with `FileDescription = "bxw — Browser Assistant"`, `ProductName = "bxw"`.
   *(Run `go run ./scripts/gen_winres.go` once so the `.ico` and `.syso` are committed/built into `bxw.exe`.)*

2. **Runtime Window Icon (`internal/osport/overlay_windows.go`):**
   - `//go:embed assets/bxw.ico` into `var bxwIconBytes []byte`.
   - Helper `loadBxwIcons() (bigIcon, smallIcon uintptr)` using `CreateIconFromResourceEx` (or `LookupIconIdFromDirectoryEx` + `CreateIconFromResourceEx` from `user32.dll`).
   - Set `wc.HIcon = bigIcon`, `wc.HIconSm = smallIcon` in `RegisterClassExW`, AND call `SendMessageW(hwnd, 0x0080 /* WM_SETICON */, 1 /* ICON_BIG */, bigIcon)` and `0 /* ICON_SMALL */, smallIcon`.

---

## Step 2: Drag Anywhere + Position Memory (`internal/osport/overlay_windows.go`)

1. **Add `WM_NCHITTEST` (`0x0084`) to `overlayWndProc`:**
   - Extract screen coordinates `x := int32(int16(lParam & 0xFFFF))`, `y := int32(int16((lParam >> 16) & 0xFFFF))`.
   - Call `ScreenToClient(hwnd, &pt)`.
   - If `pt` is inside `showR`, `minR`, `closeR`, `inputBoxR`, `micR`, or `sendR`: return `1` (`HTCLIENT`).
   - Otherwise: return **`2` (`HTCAPTION`)** so Windows natively drags the window smoothly anywhere on the screen!
2. **Remember User-Dragged Position (`WM_EXITSIZEMOVE` / `WM_MOVE`):**
   - Add `userMoved bool`, `posX int32`, `posY int32` to `overlayState`.
   - On `WM_EXITSIZEMOVE` (`0x0232`): call `GetWindowRect(hwnd, &r)`, set `st.userMoved = true`, `st.posX = r.Left`, `st.posY = r.Top`.
   - In `repositionOverlay(hwnd, st)`: if `st.userMoved` is `true`, keep `st.posX` and adjust `posY` only if the bottom would overflow `rc.Bottom - 8` (clamped inside `SPI_GETWORKAREA`), instead of snapping back to bottom-right!

---

## Step 3: DPI Sharpness, Hand Cursors, Prompt History & Tray Icon (`internal/osport/overlay_windows.go`)

1. **Per-Monitor V2 DPI Awareness:**
   - Call `SetProcessDpiAwarenessContext(^uintptr(3))` (`DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2`) once before creating the window (via `user32.NewProc("SetProcessDpiAwarenessContext")`, safe no-op on older Windows).
2. **Hand Cursor on Buttons (`WM_SETCURSOR` `0x0020`):**
   - Load `IDC_HAND` (`32649`) once. When `LOWORD(lParam) == HTCLIENT` and cursor is over `showR`, `minR`, `closeR`, `micR`, or `sendR`, call `SetCursor(handCursor)` and return `1`.
3. **Prompt History (`Up` / `Down` in `editWndProc`):**
   - Store `history []string` (last 20 prompts) and `histIdx int` on `overlayState`.
   - When `VK_UP` (`0x26`) or `VK_DOWN` (`0x28`) is pressed in `editWndProc` (on single-line or when at top/bottom), cycle through `history` and update `editHwnd` text!
4. **System Tray Icon (`shell32.dll` `Shell_NotifyIconW`):**
   - Register a tray icon (`NIF_ICON | NIF_MESSAGE | NIF_TIP`, tooltip `"bxw — Browser Assistant"`, `hIcon = smallIcon`) when the overlay loop starts, and remove (`NIM_DELETE`) on `WM_DESTROY`.
   - On tray left-click (`WM_LBUTTONUP`): restore/show the overlay window (`SW_RESTORE` + `SetWindowPos`).
   - On tray right-click (`WM_RBUTTONUP`): show a native `CreatePopupMenu` + `TrackPopupMenu` with:
     - `Show Browser` (`FocusProfileWindow`)
     - `Show Command Bar` (`SW_RESTORE`)
     - `Quit bxw Overlay` (`DestroyWindow`)

---

## Step 4: Verification
```powershell
go run ./scripts/gen_winres.go
go test -count=1 ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go build -o bxw_new.exe .
```
Confirm in File Explorer / Task Manager that `bxw_new.exe` displays the new `bxw` icon and `"bxw — Browser Assistant"` description.
