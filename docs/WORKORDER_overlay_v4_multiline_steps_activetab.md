# Workorder: Multi-Line Auto-Growing Input, Manual/Safe Voice, Live Step Checklist & Active Tab Tracking (`bxw`)

## Goal
Fix 5 real-world UX issues discovered during live testing of `bxw`'s floating command bar:
1. **No premature voice auto-send:** Removing the aggressive 3.5s `timerVoiceAutoSend` — Mic (`Win + H`) stays open and keeps transcribing into the input box until the user explicitly presses **`Enter`** or clicks **`Send`**.
2. **Multi-line auto-expanding input box:** Switch `editHwnd` to `ES_MULTILINE` (word-wrapped, no horizontal scroll) so long prompts wrap onto new lines and dynamically grow the input box + overlay height (`28px` → `110px` input height), with **`Enter`** to submit and **`Shift+Enter`** for a newline.
3. **Claude/AGY-style Live Step Checklist + Parallel Steps:** `agy -p` emits `STEPS: ...`, `STEP_ACTIVE: ...`, `STEP_DONE: ...` (supporting parallel active steps like `STEP_ACTIVE: 2,3`), rendered as a live `✓` / `●` / `○` checklist inside the dynamic card.
4. **Active Tab Indicator + Chrome Tab Highlighting:**
   - Show the active tab's short title + domain in the command bar (`Active: youtube.com — techno gamerz`).
   - When `!d.headless`, activate the target tab (`target.ActivateTarget`) during `open`, `goto`, `click`, `fill`, and `snapshot` so Chrome's tab strip visually switches to the tab the agent is working on.

---

## Step 1: Multi-Line Auto-Growing Input & Safe Voice (`internal/osport/overlay_windows.go`)

1. **Remove `timerVoiceAutoSend` auto-submit:**
   - On **Mic** click: focus `editHwnd`, trigger `Win + H`, and set subtitle/status to `"Listening — press Enter or Send when done"` (do NOT start a 3.5s auto-submit timer on `EN_CHANGE`).
2. **Multi-line `EDIT` control (`editHwnd`):**
   - Replace `esAutoHScroll` with `esMultiline` (`0x0004`) | `esAutoVScroll` (`0x0040`) — **no** `esAutoHScroll`, so text wraps automatically at the right edge!
   - In `editWndProc`:
     - On `wmKeyDown` with `VK_RETURN` (`0x0D`):
       - Check `GetKeyState(VK_SHIFT) & 0x8000`:
         - If `Shift` is **not** held: call `submitOverlayPrompt(parent)` and return `0`.
         - If `Shift` **is** held: pass through to `origEditWP` so it inserts a newline (`\r\n`).
3. **Dynamic Input Height on `EN_CHANGE`:**
   - Whenever `wmCommand` receives `enChange` for `editHwnd`:
     - Read text from `editHwnd`, measure wrapped height using `DrawTextW(..., DT_CALCRECT | DT_WORDBREAK)` at width `inputTextW = overlayW - 114` (leaving room for Mic + Send on the right).
     - Clamp `inputBoxH` between `40px` (1 line) and `112px` (~5 lines).
     - Store `st.inputBoxH = inputBoxH`, recompute total window height `desiredHeight(st)` (header + active tab line + checklist/detail + `inputBoxH` + padding, clamped `[136, 420]`), and call `repositionOverlay(hwnd, st)` (`SetWindowPos` anchored bottom-right, resizing `editHwnd` inside `inputBoxR`).

---

## Step 2: Live Step Checklist & Active Tab Display (`internal/osport/osport.go` & `overlay_windows.go`)

1. **`internal/osport/osport.go`:**
   Add step & active-tab types:
   ```go
   type StepItem struct {
       Label  string
       Status string // "pending", "active", "done", "error"
   }
   ```
   Extend `PromptResult`:
   ```go
   type PromptResult struct {
       Kind      string // "working", "done", "cached", "needs_context", "guardrail", "error"
       Title     string
       Detail    string
       ActiveTab string
       Steps     []StepItem
   }
   ```
   Add `SetOverlayActiveTab(profileDir, tabLabel string)` on `Platform` (no-op on `posixBase`, updates `st.activeTab` + invalidates on Windows).
2. **`overlay_windows.go` Rendering:**
   - **Active Tab Pill:** Render a subtle 1-line pill below the title (`"Tab: " + st.activeTab`, `#A1A1AA` on `#222226`) whenever `st.activeTab != ""`.
   - **Live Step Checklist (`st.steps`):**
     - Each step renders on its own line (max 6 visible lines):
       - `"done"`: green `✓` (`#10B981`) + `#A1A1AA` label
       - `"active"`: pulsing blue `●` (`#3B82F6`) + `#FAFAFA` label (supports multiple parallel active steps!)
       - `"pending"`: dim `○` (`#52525B`) + `#71717A` label
       - `"error"`: red `✕` (`#EF4444`) + `#FCA5A5` label
     - Dynamically include `len(st.steps) * 20` in `desiredHeight(st)` when steps are present!

---

## Step 3: Step-Structured Protocol & Parallelism (`internal/daemon/agy_dispatch.go`)

1. Update the `agy -p` protocol wrapper in `agy_dispatch.go`:
   ```text
   You are driving the user's open browser via bxw MCP tools.
   Follow this protocol strictly:
   1. PLAN FIRST: Output a line "STEPS: step1 | step2 | step3" (2-5 short concrete steps).
   2. TRACK PROGRESS: Before each step (or parallel batch of steps), output "STEP_ACTIVE: 1" (or "STEP_ACTIVE: 2,3" when running steps in parallel, e.g. opening/inspecting multiple tabs). After completing a step, output "STEP_DONE: 1".
   3. PARALLELISM: When searching or checking multiple sites/tabs, open or inspect independent tabs in parallel.
   4. GROUND EVERY STEP: Use list_tabs/snapshot before clicking or filling. Never guess refs or URLs.
   5. ASK / GUARDRAIL / VERIFY:
      - Missing info: stop and output "NEEDS_CONTEXT: <question>".
      - Guardrail block: stop and output "GUARDRAIL: <reason>".
      - Done: verify via snapshot/list_tabs and output "RESULT: <1-2 line summary>".
   ```
2. Parse `STEPS:`, `STEP_ACTIVE:`, `STEP_DONE:` from the `stream-json` text stream in real time and emit updated `PromptResult{Kind: "working", Steps: ...}` via `onProgress`.

---

## Step 4: Visual Active-Tab Highlighting in Chrome (`internal/daemon/actions.go`, `nav.go`, `server.go`)

When `!d.headless`:
- On `open`, `goto`, `snapshot`, `click`, `fill`, `type`:
  - Call `target.ActivateTarget` on that `tabID` (via `d.browserConn`) so Chrome's tab strip visually switches to the tab the agent is currently driving!
  - Call `osport.Current().SetOverlayActiveTab(d.profileDir, shortTabLabel(title, url))` so the `bxw` command bar always displays which tab is active (`"youtube.com — techno gamerz"`).

---

## Step 5: Tests & Verification
1. `internal/daemon/agy_dispatch_test.go`: add unit tests for `STEPS:` / `STEP_ACTIVE: 2,3` / `STEP_DONE:` parsing in `stream-json`.
2. `internal/osport/platform_test.go`: verify `SetOverlayActiveTab("", "")` is a safe no-op.
3. Run:
   ```powershell
   go test -count=1 ./...
   $env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
   $env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
   go build -o bxw_new.exe .
   ```
