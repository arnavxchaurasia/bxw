# WORKORDER P8 — Industry Parity, Bulk Workflows & Agent Reliability

## Context
Competitive benchmark against **Browzey (`browzey.ai`)**, **Bardeen**, **Thunderbit**, **HARPA AI**, **Stagehand**, **Browser Use**, **Skyvern**, **AgentQL**, **Anchor Browser**, and **Claude in Chrome** identified high-leverage capabilities to bring into `bxw`'s local-first CDP + MCP + WebView2 overlay architecture.

---

## P8-1: CSV / Excel Bulk Workflow Runner *(Browzey / Thunderbit parity)*
**Goal:** Allow users and agents to feed a `.csv` file (e.g. job URLs, lead lists, SKU portals) and execute a workflow row-by-row in continuous batches of 5–10 items.
- **Files:** `internal/app/app.go`, `internal/app/mcp.go`, `internal/orchestrator/dispatcher.go`, `internal/osport/assets/ui.html`
- **Scope:**
  - Add `bxw batch <file.csv> --goal "<prompt>" [--batch-size 5] [--monitor <name>] [--out results.csv]`.
  - Add MCP tool `batch_run` and a CSV upload/drop action in the `bxw` overlay.
  - Deduplicate unseen rows against `internal/monitor` (`monitor.DiffAndSave`) so re-runs skip already-processed URLs/IDs.
  - Never stop mid-list unless a hard blocker (login, CAPTCHA, rate limit, unapproved guardrail) is hit.
- **Verification:** Unit test batch chunking + resume/skip of seen rows + CSV output export.

---

## P8-2: Saved Macro Templates & Replay UI *(Browzey / HARPA AI / Axiom parity)*
**Goal:** Turn recorded deterministic flows (`internal/daemon/recorder.go`) into named, parameterized macros runnable from CLI, MCP, and the `bxw` overlay.
- **Files:** `internal/daemon/recorder.go`, `internal/app/app.go`, `internal/app/mcp.go`, `internal/osport/assets/ui.html`
- **Scope:**
  - Persist macros under `<DataRoot>/macros/<name>.json` with optional `{{var}}` placeholders (e.g., `{{url}}`, `{{query}}`).
  - Add `bxw macro save|list|run <name>` and surface saved macros in the overlay's `★` drawer with 1-click **Run**.
  - On selector failure during macro replay, fall back to `:has-text(...)` / `orchestrator` recovery.
- **Verification:** Record-save-replay test with parameter substitution.

---

## P8-3: Structured Data Extraction (`extract`) *(Stagehand `page.extract()` / Thunderbit parity)*
**Goal:** Extract tables, repeating cards, and structured fields directly to JSON/CSV without dumping large raw accessibility trees into LLM context.
- **Files:** `internal/daemon/actions.go`, `internal/daemon/server.go`, `internal/app/mcp.go`, `internal/app/app.go`
- **Scope:**
  - Add `extract` daemon op + MCP tool (`tab`, optional `ref` scope, `mode: "table"|"links"|"cards"`, `limit`).
  - Return compact JSON rows (and optionally write `.csv` via `-o`).
- **Verification:** Live test against an HTML `<table>` and repeating card list in `actions_test.go`.

---

## P8-4: Iframe Piercing, Smart Radio/Checkbox Fallback & Disabled Fast-Fail *(Browser Use / Skyvern parity)*
**Goal:** Eliminate hangs and silent no-ops on embedded iframes, custom React/Tailwind radios, and permanently disabled modal buttons.
- **Files:** `internal/daemon/actions.go`, `internal/daemon/snapshot.go` (or wherever `snapshot` lives)
- **Scope:**
  1. **Iframe support:** Traverse child frames (`page.GetFrameTree` / `DOM.getFlattenedDocument` / frame execution contexts) in `snapshot`, `read`, and `resolveElExpr` so controls inside iframes are addressable by `ref` and `:has-text(...)`.
  2. **Radio/checkbox verification fallback:** In `fillOne` (`actions.go`), after clicking a `radio`/`checkbox`, re-check `checkedJS`; if unchanged, fall back to clicking its associated `<label>` (`label[for=...]`, ancestor `label`) or `el.click()`.
  3. **Fast-fail disabled controls:** In `waitActionable` (`actions.go`), if `el.disabled` remains `true` for >`5s`, fail fast with a clear error (`element is disabled — missing required field or broken modal`) instead of blocking the full `30s` timeout.
- **Verification:** Unit/live tests for iframe input/click, custom hidden radio + `<label>` toggle, and 5s disabled fast-fail.

---

## P8-5: Runtime Prompt-Injection Guardrail Wiring *(Claude in Chrome parity)*
**Goal:** Actively surface prompt-injection attempts in web content before an LLM acts on them.
- **Files:** `internal/daemon/server.go`, `internal/app/mcp.go`, `internal/safety/safety.go`
- **Scope:**
  - Run `safety.DetectInjection` on outbound `snapshot` and `read` payloads.
  - Prepend a high-visibility `[SECURITY WARNING: suspected prompt injection (<labels>)]` banner inside `[UNTRUSTED_WEB_CONTENT]` and log to `history` when matched.
- **Verification:** Test `DetectInjection` integration on mocked malicious DOM text.

---

## P8-6: Monitor CLI Subcommands & Quiet Cron Mode *(HARPA AI parity)*
**Goal:** Make change-only monitoring (`internal/monitor/monitor.go`) first-class in CLI/cron scripts as well as MCP.
- **Files:** `internal/app/app.go`, `internal/monitor/monitor.go`
- **Scope:**
  - Add `bxw monitor list`, `bxw monitor show <name>`, `bxw monitor reset <name>`, and `bxw monitor diff <name> <file.json|-> [--quiet]`.
  - In `--quiet` mode, emit nothing and exit `0` when `NO_CHANGE`, making Windows Task Scheduler / `/schedule` cron jobs silent unless changes occur.
- **Verification:** CLI tests for `monitor list/diff/reset` and `--quiet` `NO_CHANGE` output.

---

## P8-7: Profile Proxy, Viewport & Health Diagnostics *(Anchor Browser / Browserbase parity)*
**Goal:** Improve anti-bot resilience and debuggability for long-running unattended sessions.
- **Files:** `internal/daemon/cdp.go`, `internal/app/app.go`, `internal/config/`
- **Scope:**
  - Support per-browser/per-launch `--proxy-server` and optional viewport preset (`--viewport 1280x800`) in `launch`.
  - Expand `bxw doctor` to check stale `DevToolsActivePort`, locked profile dirs, `permissions.json` validity, and `monitor` disk usage.
- **Verification:** `go test ./internal/app ./internal/config` + `bxw doctor` check.

---

## Suggested Implementation Order
1. **P8-4** (Iframe piercing + radio/checkbox fallback + 5s disabled fast-fail) — fixes real-world site blockers immediately.
2. **P8-5** (Prompt-injection warning wiring) — quick security win using existing `internal/safety`.
3. **P8-6** (Monitor CLI + `--quiet` cron mode) — completes change-only cron automation.
4. **P8-3** (`extract` structured table/card tool) — major token-efficiency upgrade.
5. **P8-1** (CSV bulk runner) & **P8-2** (Saved macro templates) — high-leverage user workflows.
6. **P8-7** (Proxy + `doctor` diagnostics) — unattended reliability.
