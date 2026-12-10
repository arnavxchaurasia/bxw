# Workorder: 4-Layer Orchestrator Architecture (Planner → Parallel Workers → Verifier) & Exact Multi-Line Input (`bxw`)

## Why This Architecture
A single-shot `agy -p` call with `Flash (Low)` fails on real multi-step tasks (e.g., *"find software internships on Internshala, avoid sales"*): it lands on the homepage, doesn't check login, doesn't apply filters, and exits early claiming success.

This workorder upgrades `bxw` to an **industry-standard 4-layer agent runtime** (Planner → Parallel Worker Dispatcher → Verifier/Critic → Guardrails & Responsive UI) AND fixes the Win32 input-box measurement lag.

---

## Step 1: Fix Multi-Line Input Overflow Immediately (`internal/osport/overlay_windows.go`)

**Root cause of overflow:** `DrawTextW(DT_CALCRECT)` measured without `editFont` selected (or lagged behind `EDIT` wrapping).
**Exact Win32 fix:**
1. Query the `EDIT` control's **exact wrapped line count** on `enChange` using `EM_GETLINECOUNT` (`0x00BA`):
   ```go
   lines, _, _ := procSendMessageW.Call(editHwnd, 0x00BA /* EM_GETLINECOUNT */, 0, 0)
   if lines < 1 {
       lines = 1
   }
   if lines > 6 {
       lines = 6
   }
   newBoxH := int32(lines)*18 + 20 // 18px line height + 20px vertical padding
   ```
2. Update `st.inputBoxH` and call `repositionOverlay(hwnd, st)` **synchronously inside `enChange`** (and also after `SetWindowTextW("")` on submit so it shrinks back immediately!), keeping `editHwnd` width at `overlayW - 114` (`x=24`, `w=overlayW-118`) so text never collides with Mic/Send.
3. Also call `SendMessageW(editHwnd, 0x00B7 /* EM_SCROLLCARET */, 0, 0)` after resizing.

---

## Step 2: Create `internal/orchestrator/` (4-Layer Execution Engine)

Create package `internal/orchestrator/` with 4 focused files:

### 2.1 `types.go` — Task Graph & Worker Types
```go
type WorkerType string

const (
	WorkerAuthGate   WorkerType = "auth_gate"
	WorkerNavigator  WorkerType = "navigator"
	WorkerExtractor  WorkerType = "extractor"
	WorkerFormFiller WorkerType = "form_filler"
)

type Subtask struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Worker        WorkerType `json:"worker"`
	ParallelGroup int        `json:"parallel_group"` // subtasks sharing a group > 0 run in parallel
	Goal          string     `json:"goal"`           // narrow, concrete instruction for this worker
	DoneCriteria  string     `json:"done_criteria"`  // verifiable URL/DOM condition
}

type Plan struct {
	NeedsLoginSite string    `json:"needs_login_site,omitempty"`
	NeedsContext   string    `json:"needs_context,omitempty"` // ask user upfront if critical preference is missing
	Steps          []Subtask `json:"steps"`
}
```

### 2.2 `planner.go` — Layer 1: Decision & Decomposition
`BuildPlan(ctx context.Context, userGoal, browserState, profileSummary, cachedPlanHint string) (Plan, error)`:
- Calls `agy -p` with `--model "Gemini 3.8 Flash (High)"` (or `Gemini 4 Hydrogen (Medium)` for planning!) and `--output-format json` + `--json-schema` (strict JSON `Plan` schema!).
- Prompt instructs the Planner:
  1. Inspect `browserState` (`list_tabs` + active tab URL/title) and `profileSummary`.
  2. If key constraints are missing for an action/application task (e.g. location, stipend, or site choice when ambiguous), set `needs_context`.
  3. Otherwise emit 2–5 concrete `steps` (`Subtask`), starting with `auth_gate` when targeting a login-gated portal (e.g. Internshala, LinkedIn, Naukri), then `navigator` (apply domain filters + exclude unwanted categories like `"sales"`), then parallel `extractor` workers (`parallel_group: 2`) to inspect top results, then `form_filler` if applying.
  4. Every subtask MUST specify concrete `done_criteria` (e.g., `"URL contains /internships/ and page shows Software Development internships, no Sales results"`).

### 2.3 `dispatcher.go` — Layer 2: Parallel Worker Execution
`ExecutePlan(ctx context.Context, plan Plan, onProgress func(osport.PromptResult)) osport.PromptResult`:
1. Group `plan.Steps` by execution wave (`ParallelGroup == 0` runs sequentially; same `ParallelGroup > 0` runs concurrently with bounded goroutines, max 3 parallel workers).
2. Update live UI checklist (`osport.StepItem`) before each wave (`"active"` for all steps in the wave, `"done"` when verified, `"error"` if failed).
3. Each worker runs a focused `agy -p` (`--model "Gemini 3.8 Flash (Low)" --dangerously-skip-permissions --output-format stream-json`):
   - **AuthGate worker:** Opens/checks target site; if login wall / `"Login"` / `"Sign in"` is present without an authenticated session, returns `NEEDS_CONTEXT: Please log into <site> in Chrome (click Show), then reply "logged in" to continue.` — pausing the orchestrator and saving state so the user's reply resumes at Step 2!
   - **Navigator / Extractor / FormFiller workers:** Receive ONLY their narrow `Subtask.Goal`, `Subtask.DoneCriteria`, and relevant `profile_get` slice.

### 2.4 `verifier.go` — Layer 3: Anti-Hallucination Critic
`VerifySubtask(ctx context.Context, sub Subtask, workerOutput string, liveState string) (passed bool, reason string)`:
- Deterministic checks first (zero tokens!):
  - If `workerOutput` contains `GUARDRAIL:` or `NEEDS_CONTEXT:`, return immediately without marking done.
  - If `sub.Worker == WorkerNavigator` and the active tab URL is still the bare homepage (`/` with no search/filter path or query) when `sub.DoneCriteria` expects filtered results, **fail verification**!
- Lightweight critic check (if deterministic check is inconclusive): verify `liveState` (post-step `list_tabs` + `snapshot` summary) actually satisfies `sub.DoneCriteria`.
- If verification fails, retry the subtask once with the critic's `reason` as feedback; if it fails twice, surface the exact blocker to the user (`Kind: "needs_context"` or `"error"`) instead of falsely claiming `Done ✓`!

---

## Step 3: Wire Orchestrator into `internal/daemon/agy_dispatch.go`

1. When `dispatchPromptToAGY` receives a goal:
   - Check `promptcache` (`"qa"` immediate hit, `"plan"` hint).
   - Fetch live `browserState` (`list_tabs` + active tab `snapshot` summary) and `profileSummary` (`applicant.Load()`).
   - **If resuming from a paused wave** (`pausedPlan != nil` and user replied `"logged in"` or answered `NEEDS_CONTEXT`): resume `ExecutePlan` from the paused step!
   - Otherwise run `BuildPlan` → stream live `STEPS` to UI → `ExecutePlan` (with `VerifySubtask` after each step) → store verified plan in `promptcache` → return `Done ✓` with verified summary!

---

## Step 4: Tests & Verification
1. `internal/orchestrator/orchestrator_test.go`:
   - Test wave grouping (sequential `ParallelGroup=0` vs concurrent `ParallelGroup=2`).
   - Test `VerifySubtask` rejects bare homepage `/` when `DoneCriteria` requires filtered `/internships/` results.
   - Test `auth_gate` pause/resume flow (`NEEDS_CONTEXT` on login wall → resume after user replies `"logged in"`).
2. Run:
   ```powershell
   go test -count=1 ./...
   $env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
   $env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
   go build -o bxw_new.exe .
   ```
