# Workorder: Live Plan-First Streaming, Multi-Turn Context, Dynamic Resize UI & Semantic Cache (`bxw`)

## Goal
Upgrade `bxw`'s floating command bar and `agy -p` dispatcher for long, multi-step tasks (e.g., *"search the web for internships, ask me for location/pay preferences, and apply"*):
1. **Plan-First & Anti-Hallucination (`--output-format stream-json`):** Agent plans 2–5 concrete steps (`PLAN:`), grounds every step with `list_tabs`/`snapshot`, and streams live progress into the UI.
2. **Multi-Turn Conversation Continuity (`--resume <convID>`):** When the agent outputs `NEEDS_CONTEXT: <question>` or `GUARDRAIL: <reason>`, `bxw` saves the `conversation_id` from `stream-json` so the user's reply in the command bar **resumes the exact same `agy` conversation** with full memory!
3. **Dynamic Auto-Resizing UI (`DT_CALCRECT`):** The overlay dynamically grows (up to `300px` tall) when displaying a multi-line `NEEDS_CONTEXT` question, `GUARDRAIL`, `PLAN`, or error — then **shrinks back** to compact (`132px`) once the user answers and the task completes.
4. **Long-Task Guardrails & Semantic Goal Cache (`internal/promptcache/`):** `10m` timeout for long searches, `CapFormSubmit` / `CapDelete` / `CapPurchase` gating before final submissions, and semantic caching for repeated/paraphrased goals.

---

## Step 1: Semantic Goal & Plan Cache (`internal/promptcache/`)

Create `internal/promptcache/cache.go` + `internal/promptcache/cache_test.go`:
1. **Storage:** `%LOCALAPPDATA%\bxw\prompt_cache.json` (via `osport.Current().DataRoot()`), thread-safe (`sync.Mutex`), max 200 entries (LRU eviction).
2. **Normalization & Similarity (zero external deps):**
   - `NormalizeGoal(s string) string`: lowercase, strip punctuation, collapse whitespace, drop filler words (`please`, `can`, `you`, `just`, `the`, `a`, `an`).
   - `Similarity(a, b string) float64`: combined word-Jaccard + character-trigram cosine similarity (`0.0..1.0`).
3. **Entry schema:**
   ```go
   type Entry struct {
       Key       string    `json:"key"`
       Origin    string    `json:"origin"`
       RawGoal   string    `json:"raw_goal"`
       Kind      string    `json:"kind"`       // "qa" or "plan"
       Answer    string    `json:"answer"`
       CreatedAt time.Time `json:"created_at"`
   }
   ```
4. **Lookup rules (`Lookup(goal, origin string) (Entry, bool)`):**
   - Exact normalized match OR `Similarity >= 0.82` on matching `origin` (or `"*"`).
   - TTL: `"qa"` = `10 * time.Minute`; `"plan"` = `24 * time.Hour`.
   - **Never** return `"qa"` hits for mutating/long-task goals (`open`, `click`, `play`, `fill`, `submit`, `upload`, `delete`, `buy`, `apply`, `search`, `find`, `navigate`, `go to`) — inject `"plan"` hints only so live execution always runs.

---

## Step 2: Multi-Turn `stream-json` Plan-First Dispatcher (`internal/daemon/agy_dispatch.go`)

Update `agy_dispatch.go` with session-scoped `activeConvID` (protected by `sync.Mutex`; cleared when `!new` prefix is used or on `Done` if non-interactive, **preserved** on `NEEDS_CONTEXT` / `GUARDRAIL` so the user's reply continues the same conversation!):

1. **Semantic Cache Check (only when starting a fresh goal, i.e. `activeConvID == ""`):**
   - Unless `prompt` starts with `!fresh` or `!new`:
     - Call `promptcache.Default().Lookup(prompt, activeOrigin)`.
     - `"qa"` hit → return `Kind: "cached"`, `Title: "Cached ⚡"`, `Detail: entry.Answer`.
     - `"plan"` hit → append `"\nVerified prior plan hint:\n" + entry.Answer` to prompt.
2. **Plan-First & Long-Task Protocol Wrapper (when `activeConvID == ""`):**
   ```text
   You are driving the user's open browser via bxw MCP tools.
   Follow this protocol strictly:
   1. PLAN FIRST: Output a brief line starting with "PLAN:" listing 2-5 concrete steps.
   2. GROUND EVERY STEP: Use list_tabs/snapshot before clicking or filling. Never guess element refs, URLs, or page facts.
   3. ASK WHEN MISSING INFO: Before applying or making assumptions (location, pay, preferences, account choice), stop and output "NEEDS_CONTEXT: <concise question(s)>".
   4. RESPECT GUARDRAILS: Never bypass blocked actions. If a bxw guardrail blocks an action (form_submit, delete, purchase, upload), stop and output "GUARDRAIL: <exact reason>".
   5. VERIFY & FINISH: Verify final browser state via snapshot/list_tabs and output "RESULT: <concise 1-2 line summary>".
   User goal: <prompt>
   ```
   *(When resuming with `activeConvID != ""`, pass `"User reply: " + prompt` with `--resume <activeConvID>`!)*
3. **Stream Live Progress (`--output-format stream-json`):**
   - Args: `--model "Gemini 3.8 Flash (Low)" --dangerously-skip-permissions --output-format stream-json --print-timeout 600s` (plus `--resume <activeConvID>` if set), `-p <fullPrompt>`.
   - Context timeout: `10 * time.Minute` for long web tasks.
   - Read `cmd.StdoutPipe()` line-by-line with `bufio.Scanner`:
     - Extract any `conversation_id` / `conversationId` / `session_id` field from JSON events and store as `convID`.
     - Invoke `onProgress(title, detail)` live as `PLAN:`, tool calls (`open`, `goto`, `snapshot`, `click`, `fill`), `GUARDRAIL:`, `NEEDS_CONTEXT:`, or `RESULT:` appear.
   - On completion:
     - If `GUARDRAIL:` or `NEEDS_CONTEXT:` was emitted: **keep `activeConvID = convID`** so the next message in the command bar resumes the conversation! Return `Kind: "guardrail"` or `"needs_context"` with the full question/reason in `Detail`.
     - If `err != nil`: return `Kind: "error"`, `Detail: <concise error>`.
     - On clean completion: clear `activeConvID` (ready for next task), store `"qa"` / `"plan"` in `promptcache`, and return `Kind: "done"`, `Detail: <result>`.

---

## Step 3: Long-Task Submit Guardrail (`internal/daemon/actions.go`)
In `click` ref gating (`internal/daemon/actions.go`):
- In addition to `CapDelete` and `CapPurchase`, check `submit`/`apply` patterns (`submit`, `apply now`, `send application`, `place order`, `confirm`) against `perms.Default().Check(url, perms.CapFormSubmit)` when running in safe MCP/overlay mode, returning a clear `exit.Permission` error explaining the origin + `form_submit` capability so the agent surfaces `GUARDRAIL:` to the user instead of silently submitting an application.

---

## Step 4: Dynamic Auto-Resizing UI (`internal/osport/osport.go` & `overlay_windows.go`)

1. **`osport.go`:**
   ```go
   type PromptResult struct {
       Kind   string // "working", "done", "cached", "needs_context", "guardrail", "error"
       Title  string
       Detail string
   }
   ```
   Update `OverlayPrompt.OnPrompt` to:
   `OnPrompt func(prompt string, onProgress func(res PromptResult)) PromptResult`

2. **`overlay_windows.go` (Dynamic Height Grow/Shrink):**
   - Keep `overlayW = 420`.
   - Helper `desiredOverlayHeight(detail string, kind string) int32`:
     - If `detail == ""` and `kind` is idle/working: return `132` (compact).
     - Measure wrapped height of `detail` using `DrawTextW` with `DT_CALCRECT | DT_WORDBREAK` (`0x0400 | 0x0010`) at width `overlayW - 44`.
     - `newH := 132 + measuredDetailH + 12`, clamped to `[132, 300]`.
   - Helper `resizeOverlay(hwnd uintptr, newH int32)`:
     - Query `SPI_GETWORKAREA` (`rc`), compute `x = rc.Right - overlayW - 16`, `y = rc.Bottom - newH - 16`.
     - Call `SetWindowPos(hwnd, ^uintptr(0), x, y, overlayW, newH, swpNoActivate)`.
     - Move `editHwnd` to `y = newH - 45` (`SetWindowPos(editHwnd, 0, 24, newH-45, 304, 20, swpNoZOrder|swpNoActivate)`), and compute `inputBoxR`, `micR`, `sendR` relative to `newH` (`newH - 56 .. newH - 16`) so the input bar always stays cleanly anchored at the bottom!
   - **Visual states:**
     - `"working"`: pulsing blue dot + live `Title`/`Detail` (shrinks back to compact once user replies and result finishes).
     - `"needs_context"` / `"guardrail"`: amber dot (`#F59E0B`), auto-expanded detail box showing the full wrapped question/guardrail, and highlights input box border so user can answer directly.
     - `"error"`: red dot (`#EF4444`), auto-expanded wrapped error message.
     - `"done"` / `"cached"`: green dot (`#10B981`), `"Done ✓"` or `"Cached ⚡"`, shrinks to compact (`132` or `168` if 1-line result).
   - Preserve `WS_EX_APPWINDOW`, `WS_MINIMIZEBOX`, **`Show`** (non-destroying), **`–`** (minimize), **`×`** (close), and **Mic** (`3.5s` pause auto-send).

---

## Step 5: Tests & Verification
1. `internal/promptcache/cache_test.go`: test `NormalizeGoal`, `Similarity`, TTL expiry, and action-verb `"qa"` bypass.
2. `internal/daemon/agy_dispatch_test.go`: test `stream-json` parsing (`PLAN:`, `NEEDS_CONTEXT:`, `GUARDRAIL:`, `RESULT:`), `conversation_id` capture, and `--resume` on follow-up reply.
3. Run:
   ```powershell
   go test -count=1 ./...
   $env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
   $env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
   go build -o bxw_new.exe .
   ```
