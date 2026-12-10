# Workorder: Responsive Voice Auto-Send, Persistent Minimizable Taskbar Window, Live Working State & `agy -p` Execution (`bxw`)

## Goal
Upgrade `bxw`'s floating command bar (`overlay_windows.go` + `agy_dispatch.go`) so that:
1. **Submitted prompts actually execute:** When `ANTIGRAVITY_LS_ADDRESS` / `ANTIGRAVITY_CSRF_TOKEN` are absent (e.g., inside `bxw mcp`), `dispatchPromptToAGY` invokes `agy.exe -p` (`C:\Users\arnav\AppData\Local\agy\bin\agy.exe` or `PATH`) with `CREATE_NO_WINDOW`, running the full Antigravity agent with `bxw` MCP tools.
2. **ChatGPT-style Voice Auto-Send:** Clicking **Mic** activates `voiceActive`; any `EN_CHANGE` from `Win + H` dictation resets a **3.5-second** `SetTimer`. After 3.5s of pause, the prompt auto-submits!
3. **Persistent on Taskbar & Minimizable:** Replace `WS_EX_TOOLWINDOW` with `WS_EX_APPWINDOW` (`0x00040000`) + `WS_MINIMIZEBOX` (`0x00020000`), set window title `"bxw — Browser Assistant"`, and add a **`–` (Minimize)** button in the top-right header (`ShowWindow(hwnd, SW_MINIMIZE)`).
4. **Live `"Working..."` Animation:** While `OnPrompt` (`agy -p`) is running, animate a pulsing status dot + `"Working."` / `"Working.."` / `"Working..."` via a 350ms Win32 timer, then switch to `"Done ✓"` (green dot) on completion.

---

## Step 1: `agy.exe -p` Execution (`internal/daemon/agy_dispatch.go`)

Update `dispatchPromptToAGY(prompt string) (string, error)`:
1. Keep Priority 1: if `ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN` are both set, `POST /product.v1.ConversationService/CreateConversation` as before.
2. **Add Priority 2 (`agy` CLI):**
   - Helper `findAgyCLI() string`: check `exec.LookPath("agy")`; if not found on Windows, check `filepath.Join(os.Getenv("LOCALAPPDATA"), "agy", "bin", "agy.exe")`.
   - If found:
     - Build instruction:
       `"Use the bxw MCP tools (already connected) to execute this browser task on the currently open browser: " + prompt`
     - Run `exec.CommandContext(ctx, agyPath, "-p", fullPrompt)` with a `3 * time.Minute` timeout.
     - On Windows (`osport` or a tiny `hideWindowCmd(cmd)` helper), set `CREATE_NO_WINDOW` (`0x08000000`) so no console window flashes on screen!
     - Wait for `cmd.CombinedOutput()`; if `err != nil`, return `"", fmt.Errorf("agy failed: %v", err)`.
     - Return `"Done ✓"`, `nil`.
3. Keep Priority 3 (fallback when neither LS env nor `agy` CLI exists): `contextmgr.AppendNote` + `osport.Current().CopyText(prompt)`, returning `"Saved & copied to clipboard ✓"`.

*(Note: in `agy_dispatch_test.go`, ensure `TestDispatchPromptToAGYFallback` isolates `PATH`/`LOCALAPPDATA` or uses a testable `findAgyCLIFn` variable so it doesn't accidentally invoke the real `agy.exe` during unit tests!)*

---

## Step 2: Persistent Taskbar, Minimize Button, 3.5s Voice Auto-Send & Working Animation (`internal/osport/overlay_windows.go`)

### 2.1 Window Styles & Taskbar Persistence
In `runOverlayLoop`:
- `dwExStyle = wsExTopMost | wsExNoActivate | wsExAppWindow` (`wsExAppWindow = 0x00040000`, **remove** `wsExToolWindow`!).
- `dwStyle = wsPopup | wsVisible | wsMinimizeBox` (`wsMinimizeBox = 0x00020000`).
- Window title in `CreateWindowExW`: `"bxw — Browser Assistant"`.

### 2.2 Minimize (`–`) Button in Top-Right Header
- Add `minRect winRect` and `hoverMin` to `overlayState`.
- Position buttons in the top-right header (`y = 12..34`):
  - **`Show`** (`w = 52`)
  - **`–`** (`w = 24`, draws crisp horizontal minus line)
  - **`×`** (`w = 24`, draws crisp `×`)
- In `WM_MOUSEACTIVATE`: return `MA_NOACTIVATE` for **`Show`**, **`–`**, and **`×`** so minimizing/dismissing never steals focus.
- In `WM_LBUTTONUP`: clicking **`–`** calls `ShowWindow(hwnd, 6 /* SW_MINIMIZE */)`.

### 2.3 ChatGPT-Style 3.5s Voice Auto-Send
Add timers:
- `timerVoiceAutoSend = 1` (`3500` ms)
- `timerWorkingAnim = 2` (`350` ms)
Add Win32 procs: `procSetTimer = user32.NewProc("SetTimer")`, `procKillTimer = user32.NewProc("KillTimer")`.
Add `voiceActive bool` to `overlayState`:
1. On **Mic** click:
   - `st.voiceActive = true`
   - `st.subtitle = "Listening... (auto-sends after 3.5s pause)"`
   - `InvalidateRect`, focus `editHwnd`, send `Win + H`.
2. In `wndProc` `WM_COMMAND` (`0x0111`):
   - Check `HIWORD(wParam) == 0x0300` (`EN_CHANGE`) and `lParam == st.editHwnd`.
   - If `st.voiceActive`: call `SetTimer(hwnd, timerVoiceAutoSend, 3500, 0)` (resets the 3.5s countdown on every dictated word!).
3. In `wndProc` `WM_TIMER` (`0x0113`):
   - If `wParam == timerVoiceAutoSend`:
     - `KillTimer(hwnd, timerVoiceAutoSend)`
     - `st.voiceActive = false`
     - Call `submitOverlayPrompt(st)` (which reads `editHwnd` and submits if non-empty).
4. In `submitOverlayPrompt(st)`:
   - Always `KillTimer(hwnd, timerVoiceAutoSend)` and `st.voiceActive = false`.

### 2.4 Live `"Working..."` Animation
1. In `submitOverlayPrompt(st)` before launching the goroutine:
   - Set `st.working = true`, `st.sent = false`, `st.animTick = 0`, `st.subtitle = "Working..."`.
   - Start `SetTimer(hwnd, timerWorkingAnim, 350, 0)`.
2. In `WM_TIMER` for `timerWorkingAnim`:
   - If `!st.working`: `KillTimer(hwnd, timerWorkingAnim)`.
   - Else: `st.animTick = (st.animTick + 1) % 4`, `InvalidateRect(hwnd, 0, 0)`.
3. In `WM_PAINT`:
   - When `st.working`: pulse the status dot between `#3B82F6` and `#60A5FA` (or `#93C5FD`) based on `st.animTick % 2`, and render `"Working" + strings.Repeat(".", st.animTick%4)` in the subtitle!
   - When `OnPrompt` finishes (`wmOverlayStatus`): set `st.working = false`, `KillTimer(hwnd, timerWorkingAnim)`, `st.sent = (err == nil)`, and show `"Done ✓"` (green dot `#10B981`) or the error message.

---

## Step 3: Verification
```powershell
go test -count=1 ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go build -o bxw.exe .
```
