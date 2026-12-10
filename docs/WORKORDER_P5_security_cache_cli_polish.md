# WORKORDER P5 — Fix `--read-only` IPC Propagation, Planner Context Loss, Stale Prompt Cache, Redact Gaps & Shutdown Reconnect Spam

**Priority:** P1 (Correctness + Security + Reliability)
**Target repo:** `c:\Users\arnav\Downloads\bxw`

---

## Issue 1 (BUG): `bxw --read-only` Doesn't Enforce Read-Only on an Already-Running Daemon

In `internal/app/app.go:35-37`, `--read-only` sets `BXW_READ_ONLY=1` in the CLI process's env, which has no effect if `bxw __daemon` is already running without `BXW_READ_ONLY=1`!

### Fix
In `internal/daemon/client.go:63` (`Call`):
```go
if os.Getenv("BXW_READ_ONLY") == "1" || os.Getenv("BXW_READONLY") == "1" {
    if argsMap == nil {
        argsMap = make(map[string]any)
    }
    argsMap["read_only"] = true
}
```
Add a unit test in `internal/daemon/safety_s2_s3_test.go` verifying `read_only: true` in `req.Args` blocks mutations even when env vars are unset.

---

## Issue 2 (BUG): `plan.NeedsContext` Drops the Original User Goal on Reply

In `internal/daemon/agy_dispatch.go:274-280`, when `orchestrator.BuildPlan` returns `plan.NeedsContext != ""`, it returns `needs_context` **without saving the original `raw` goal**. When the user replies (e.g., `"Bangalore"`), `BuildPlan` runs on `"Bangalore"` alone and forgets what the user wanted!

### Fix
1. Add `pendingGoal string` (protected by `convMu`) in `internal/daemon/agy_dispatch.go` (cleared on `!new`, `!fresh`, or after use).
2. When `plan.NeedsContext != ""`, store `pendingGoal = raw`.
3. On the next turn, if `pendingGoal != ""`, combine `raw = pendingGoal + "\nUser clarification: " + raw` and clear `pendingGoal` before calling `BuildPlan`.
4. Add a unit test `TestPlannerNeedsContextPreservesOriginalGoal` in `internal/daemon/agy_dispatch_test.go`.

---

## Issue 3 (BUG): Stale Prompt-Cache `"qa"` Hits Across Pages & Tasks

In `internal/promptcache/cache.go:72-75` and `agy_dispatch.go:237,294`:
1. `mutatingKeywords` omits `"summarize"`, `"what"`, `"check"`, `"list"`, `"filter"`, `"inspect"`, `"scroll"`, `"close"`, `"tabs"`, `"status"`, `"explain"`, `"read"`, `"extract"` — so dynamic page queries return stale `"Cached ⚡"` answers!
2. `agy_dispatch.go:294` caches multi-step orchestrator `Done ✓` results as `"qa"` (`10m` TTL), even though browser state changes constantly!
3. `currentActiveOrigin()` returns raw `sc.URL` (or `"*"`), so `Cache.Lookup` matches `"*"` across unrelated origins (`e.Origin != origin && e.Origin != "*" && origin != "*"`).

### Fix
1. In `internal/daemon/agy_dispatch.go:63`: normalize `currentActiveOrigin()` via `perms.NormalizeOrigin(sc.URL)` (if empty, return `"none"`, NOT `"*"`!).
2. Stop writing orchestrator `Done ✓` results into `"qa"` cache (keep `"plan"` hints only; `"qa"` cache should NEVER return stale dynamic page answers across page changes—or remove `"qa"` auto-hits when `origin` has changed or goal references `"this page"` / `"current"` / `"summarize"` / `"check"` / `"extract"` / `"list"` / `"filter"`).
3. In `internal/promptcache/cache.go:223`: do NOT match `e.Origin != origin` via `"*"` wildcard when `origin != e.Origin`.

---

## Issue 4 (SECURITY): Redaction Gaps (`S1`) + `type`/`key` Credential/Submit Gaps

1. **`internal/redact/redact.go`:**
   - Add regexes for OpenAI/Anthropic/Stripe/npm/HuggingFace keys: `\b(?:sk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_\-]{20,}|rk_live_[A-Za-z0-9]{20,}|npm_[A-Za-z0-9]{30,}|hf_[A-Za-z0-9]{30,})\b`.
   - In `isSensitiveKey(k string)`: also match `"set-cookie"`, `"x-api-key"`, `"x-auth-token"`, `"api-key"`, `"access-token"`, `"refresh-token"`, `"private-key"`, `"client-secret"` (hyphenated header names!).
   - Extend `internal/redact/redact_test.go` with table cases for `Set-Cookie`, `X-Api-Key`, `sk-proj-...`, `sk-ant-...`, `hf_...`.
2. **`internal/daemon/actions.go` (`typeText` / `key`):**
   - In `typeText`: before typing into `document.activeElement`, check if `activeElement` is a password input (`type="password"` or `autocomplete` password); if so, enforce `perms.CapEnterCredentials` just like `fillOne`!

---

## Issue 5 (RELIABILITY & CLEANUP): Shutdown Reconnect Spam, Dynamic SPA Title Restore & `doctor` Checks

1. **Close active `tabSession` WebSockets cleanly in `teardownBrowser` (`internal/daemon/server.go:107`):**
   - Before calling `p.KillByProfileDir(profileDir)`, close each `s.conn.ws` (and mark `s.conn.closeErr = errTeardown` or skip `ensureAlive` reconnect when `d.stop` is closed!) so `bxw stop` doesn't emit `[reconnect] attempt 1/4` log spam.
2. **Preserve SPA title changes (`internal/daemon/visual_indicator.go:22-50`):**
   - When clearing `SetTabWorkingVisual(..., false, "")`, strip the `'● [bxw] '` prefix from `document.title` (e.g. `if (document.title.startsWith('● [bxw] ')) document.title = document.title.slice(8);`) instead of blindly restoring a stale `window.__bxwOrigTitle` if the SPA navigated/updated its title while working.
3. **Enhance `bxw doctor` (`internal/app/setup.go:77`):**
   - Add checks on Windows for: (a) WebView2 Runtime presence (registry `HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}` or `msedgewebview2.exe` check) and (b) `agy` CLI availability (`exec.LookPath("agy")` / `%LOCALAPPDATA%\agy\bin\agy.exe`).

---

## Verification
```powershell
gofmt -l .
go vet ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go test -count=1 ./...
go build -o bxw.exe .
bash scripts/verify-roadmap.sh
```
