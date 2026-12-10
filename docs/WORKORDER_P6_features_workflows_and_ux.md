# WORKORDER P6 — High-Impact UX Upgrades, Scoped Parallel Tabs & Workflows (`X1` Record/Replay, `X2` Assertions)

**Priority:** P2 (Feature & UX expansion after P5 is green)
**Target repo:** `c:\Users\arnav\Downloads\bxw`

---

## Feature 1: Per-Worker Tab Isolation for Parallel Orchestrator Waves (`internal/orchestrator/`)

Currently parallel `WorkerExtractor` subtasks share one global `contextmgr` `"default"` active tab, causing them to overwrite each other's URLs and steal focus.

### Implementation
1. When a wave has `len(wave.steps) > 1`, instruct each parallel worker in `buildWorkerPrompt` to **open its own new tab (`open`) and pass its `tab` ID explicitly to `snapshot` / `read` / `close_tab`**, and NOT call `goto` on the user's primary tab!
2. In `internal/orchestrator/verifier.go`, extend `VerifySubtask` so `LiveBrowserState` includes `OpenURLs []string` (populated from `d.listTabs()` in `orchestratorHooks`), allowing verification against any matching open tab rather than only a single global `ActiveURL`.

---

## Feature 2: Overlay UX Polish (`ui.html` + `overlay_windows.go`)

1. **Global Hotkey (`Alt+Shift+B`) on Windows (`overlay_windows.go`):**
   - Call `RegisterHotKey(hwnd, 1, MOD_ALT|MOD_SHIFT, 'B')` on startup and `UnregisterHotKey(hwnd, 1)` on `WM_DESTROY`.
   - On `WM_HOTKEY`: toggle show/restore (`SW_RESTORE` + `SetWindowPos`) vs minimize (`SW_MINIMIZE`) so the user can summon or dismiss the `bxw` command bar from anywhere.
2. **Close Tab (`×`) inside Tab Switcher (`ui.html` + `osport.go` + `agy_dispatch.go`):**
   - Add `OnCloseTab func(tabID string) error` to `osport.OverlayPrompt` (calling `d.dispatch` `"close_tab"`).
   - Render a subtle `×` button on each tab row in `#tabDropdown` (using `stopPropagation`) and refresh `listTabs` after closing.
3. **1-Click Copy Result & Pinned Shortcut Chips (`ui.html`):**
   - Add a small `Copy` button to `#detailCard` header that copies `detailText.textContent` via `navigator.clipboard.writeText(...)` (or `post({type:'copy', text})`).
   - Show up to 3 `pinnedShortcuts` as `★ <label>` chips in `#chipsRow` so favorite workflows run in 1 click from idle.

---

## Feature 3: Roadmap `X2` — Web-First Assertions (`bxw assert`)

Per `docs/WORKORDER_roadmap_beyond_bx.md` Phase 4 (`X2`):
1. **Daemon op `"assert"` (`internal/daemon/assert.go` + `server.go`):**
   - Support `--text <t>`, `--selector <s>`, `--url <substr>`, `--count <n>` (with `--selector`), and `--snapshot <golden.txt>` (`--update` writes golden).
   - Return structured `{passed: bool, checks: [...], failure: "..."}`; exit non-zero (`exit.User`) with terse diff/mismatch reason when an assertion fails.
2. **CLI verb `bxw assert <tab> [flags]` (`internal/app/app.go`) & MCP tool `assert` (`internal/app/mcp.go`).**
3. **Tests (`TestX2Assertions`):** Test pass/fail on a local `httptest` / `data:` page + golden snapshot match/mismatch.

---

## Feature 4: Roadmap `X1` — Deterministic Record & Replay (`bxw record` / `bxw replay`)

Per `docs/WORKORDER_roadmap_beyond_bx.md` Phase 4 (`X1`):
1. **Recorder (`internal/daemon/recorder.go`):**
   - When recording is active on a tab (`bxw record <tab> --out flow.json` / `--stop`), append every `actOn` step (`op`, `selector`, `ref_descriptor{role, name}`, `args`, `expected_url`) to `flow.json`.
2. **Deterministic Replay (`bxw replay flow.json`):**
   - Re-execute steps sequentially using `F1` stable ref descriptors (`findRefByDescriptor`) + `R1` smart waits (`waitActionable` / `Load`) between steps—zero LLM tokens!
   - Fail loud on the first diverging step with step index, expected vs actual state.
3. **Tests (`TestX1RecordReplay`):** Record a fill+click sequence on `testdata/form.html`, replay it, assert DOM matches; corrupt one step and assert loud failure at that step.

---

## Feature 5: Expand `bxw mcp install` Targets (`internal/app/mcpinstall.go`)

Add **VS Code** (`%APPDATA%\Code\User\mcp.json` / `~/.config/Code/User/mcp.json`) and **Claude Code** (`~/.claude.json`) to `clientTargets()` alongside Claude Desktop, Cursor, and Antigravity.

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
