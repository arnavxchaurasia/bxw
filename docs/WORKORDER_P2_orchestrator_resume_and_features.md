# WORKORDER P2 — Orchestrator Resume Bug, Live Telemetry, Structured Cards & Roadmap S2/S3

**Priority:** P2 (Functional correctness of multi-turn orchestrator + high-value UX features)
**Target repo:** `c:\Users\arnav\Downloads\bxw`

---

## Issue 1 (CRITICAL BUG): `pausedPlan` Drops the User's Reply on Resume

In `internal/daemon/agy_dispatch.go:199-213`:
When the orchestrator pauses for `NEEDS_CONTEXT` (e.g., `"What location do you prefer?"` or `"Please log into Internshala"`) or `GUARDRAIL`:
```go
res, nextPaused := orchestrator.ExecutePlan(ctx, hooks, paused.UserGoal, paused.Plan, paused.NextWave, paused.StepState, onProgress)
```
1. The user's reply (`raw`) is **completely ignored**! It is never passed to `ExecutePlan` or injected into the resumed worker's prompt!
2. In `internal/orchestrator/dispatcher.go:133`, `paused.NextWave` only advances if `Worker == WorkerAuthGate`. If a `navigator` or `form_filler` worker paused with `NEEDS_CONTEXT: What is your preferred location?`, resuming re-runs the exact same subtask WITHOUT the user's answer `"Bangalore"` — causing an infinite `NEEDS_CONTEXT` loop!

### Fix
1. Add `UserReply string` (or `ContextReplies []string`) to `orchestrator.PausedExecution` in `internal/orchestrator/types.go`.
2. In `agy_dispatch.go:213`, pass `raw` into `paused` (e.g., append `raw` to `paused.ContextReplies`) before calling `ExecutePlan`.
3. In `orchestrator/dispatcher.go`, inject `paused.ContextReplies` into `buildWorkerPrompt(sub, criticFeedback, contextReplies)` so the resumed worker sees:
   `User clarification / reply: <replies>`
4. Add a unit test `TestOrchestratorResumeWithUserReply` in `internal/orchestrator/orchestrator_test.go` proving that a non-`auth_gate` worker that returns `NEEDS_CONTEXT:` receives the user's reply on the resumed run and completes with `Done ✓`.

---

## Issue 2: Orchestrator Never Streams `ToolEvent`, `ActiveTab`, or `ActiveURL` to the UI

`ui.html` has a live 3-line `toolFeed` (`→ goto`, `→ snapshot`), `active_tab` pill, and `active_url`-driven quick chips, and `osport.PromptResult` has `ToolEvent`, `ActiveTab`, `ActiveURL` fields.
However, `internal/orchestrator/dispatcher.go` (`runAgyWorkerCLI`) reads `cmd.Stdout` into `bytes.Buffer` all at once (`cmd.Run()`) instead of streaming `stream-json` lines! As a result:
- While a worker runs (which can take 30–120s), the UI `toolFeed` stays completely blank!
- `ActiveTab` and `ActiveURL` are never populated in `onProgress` updates!

### Fix
1. In `internal/orchestrator/dispatcher.go`:
   - Stream `runAgyWorkerCLI` via `cmd.StdoutPipe()` + `bufio.Scanner` (reusing the `stream-json` parsing pattern from `agy_dispatch.go`) and invoke `onProgress` with `ToolEvent: toolName` whenever a tool call is observed!
   - After each wave/step completes, query `hooks.LiveState(ctx)` and include `ActiveTab: state.ActiveTitle` and `ActiveURL: state.ActiveURL` in `onProgress` and the final `PromptResult`.

---

## Issue 3: Structured Result Cards in `ui.html`

`WORKORDER_modern_webview2_ui.md` Step 4.5 specifies rendering structured result cards (e.g., internship/job listings with Company/Role/Stipend/Location + 1-click **Open** button) when the agent returns structured items, instead of a wall of plain text. Currently `ui.html` only renders plain `detailText.textContent = state.detail`.

### Fix
1. In `ui.html`: if `state.detail` contains a JSON block or lines formatted as `[card] Title | Subtitle | URL` (or `state.cards` array), render clean clickable cards using safe DOM construction (`createElement` + `textContent`, NO `innerHTML`!) with an **Open** button that sends `{ type: 'submit', prompt: 'open ' + url }` (or opens via `openUrl` message).
2. Instruct `orchestrator` extractor workers in `buildWorkerPrompt` to format multi-item search results concisely (or as `[card]` lines) when returning lists of links/jobs/videos.

---

## Issue 4: Roadmap Safety Features `S2` (Read-Only Mode) & `S3` (Dry-Run Preview)

Per `docs/WORKORDER_roadmap_beyond_bx.md`, `S1` (Redaction) is complete, and `S2` (Read-only mode) and `S3` (Dry-run / preview for mutations) are the next Safety milestones (`⬜`).
### Fix (separate commits per `WORKORDER_roadmap_beyond_bx.md` rules)
1. **S2 — Read-Only Mode (`--read-only` / `BXW_READ_ONLY=1`):**
   - Block all mutating daemon ops (`click`, `fill`, `type`, `key`, `drag`, `upload`, `dialog`, `eval`, `cdp`) in `internal/daemon/server.go` when read-only mode is active, returning `exit.Permission` with a clear message.
   - Add `TestS2ReadOnlyMode` in `internal/daemon/`.
2. **S3 — Dry-Run / Preview (`--dry-run` on `click`/`fill`/`upload`):**
   - Resolve target element (`backendNodeId`, bounding box, tag, accessible name, current URL) and return a structured preview `{dry_run: true, action, target, origin}` without dispatching any input event.
   - Add `TestS3DryRunPreview` in `internal/daemon/`.

---

## Verification
```powershell
gofmt -l .
go vet ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
go test -count=1 ./...
bash scripts/verify-roadmap.sh
```
