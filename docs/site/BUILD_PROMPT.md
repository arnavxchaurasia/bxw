# Build Prompt — bxw Landing / Showcase Site

> Paste this whole file to your site-building agent (Claude, v0, Cursor, Lovable, etc.).
> **It depends on the design skill at `docs/site/DESIGN_SKILL.md` — load that file FIRST and
> treat it as binding.** This prompt provides the content and spec; the skill provides the look.

---

## ROLE & GOAL

You are a senior front-end engineer **and** a product designer who has shipped developer-tool
marketing sites that developers actually respect (think the quality bar of Vercel, Raycast, Bun,
or Astro's own site — but in bxw's own terminal-native visual language, NOT a copy of theirs).

Build a **single-page (optionally multi-route) landing + showcase + docs-lite site for `bxw`**.

**Mandatory first step:** read `docs/site/DESIGN_SKILL.md` end to end. Everything about color,
type, layout, motion, components, and the banned "generic AI site" patterns is defined there and
is **non-negotiable**. If anything in this prompt conflicts with the skill, the skill wins on
*visual* matters and this prompt wins on *content/facts*.

The bar: **a skeptical staff engineer should look at it and assume a systems programmer hand-built
it** — not that a model generated a template. The whole reason we use the skill file is that
AI-generated sites all look identical; your job is to defeat that.

---

## WHAT bxw IS (source of truth — do not invent features)

`bxw` ("Browser Exec, Windows") is a **clean-room Go, single static binary, zero-telemetry CLI and
Model Context Protocol (MCP) server** that lets AI coding agents (Claude Desktop, Cursor,
Antigravity, Codex, Cline) **drive a real, logged-in Chromium browser** — Microsoft Edge, Brave,
Google Chrome, Vivaldi, Chromium — **by profile, over the Chrome DevTools Protocol (CDP)**.

Instead of slow, token-hungry, drift-prone screenshots, bxw extracts **token-efficient
accessibility-tree (AXTree) snapshots** with sequential element refs (`e1`, `e2`, `e3`) and drives
actions (`click`, `fill`, `type`, `key`, `eval`) against them with **no brittle coordinate
guessing**.

**One-line promise:** *"Let your agent use the browser you already have open."*

### The differentiators (lead with these)
- **Windows-first discovery** — auto-detects Edge, Brave, Chrome, Vivaldi, Chromium via registry
  `App Paths`, and discovers every user profile (`Default`, `Profile 1`, …) from `Local State`.
- **Browser-independent persistent profiles (`bxw login`)** — bypasses Chromium 136's
  default-profile remote-debugging block. Log in once into an isolated, persistent profile dir
  (`%LOCALAPPDATA%\bxw\profiles\<browser>`); cookies/auth persist across runs **without touching
  your personal browser directory**.
- **Token-efficient diff snapshots** — emits compact deltas (`+` / `-` / `~`) against cached
  baselines, or returns `unchanged`. **Cuts agent token usage 10–50× on iterative turns.**
- **Content-addressed blob cache** (`bxw://cache/<hash>`) — big artifacts (screenshots, full HTML)
  saved to disk at SHA-256 addresses and referenced via MCP resource URIs instead of dumping
  megabytes of base64 into the context window.
- **Scoping & filtered queries** — `--ref <ref>` captures a subtree; `--find <query>` locates
  matching nodes and their ancestors; `snapshot --budget <N>` caps tokens with drill-down markers.
- **Risk-gated permissions** (`bxw perms`) — W3C-style per-origin gating of
  `form_submit`, `purchase`, `delete`, `download`, `enter_credentials`, `cross_origin_nav`.
- **28-tool MCP server** — JSON-RPC 2.0 over stdio, full parity with `@facets-cloud/bx` v0.4.1.
- **AF_UNIX singleton daemon** — persistent WebSocket CDP multiplexing behind a lightweight
  background daemon over Windows AF_UNIX domain sockets.
- **Audit logging & context store** — append-only nav log (`history/<browser>.jsonl`) + durable
  session store for cross-turn memory and recovery.

### Safety model (its own section — keep it sober and honest)
- **Zero telemetry** — no outbound requests, no analytics, no phone-home. Talks only to the local
  CDP endpoint of a browser you launched.
- **No admin rights** — runs entirely in user space; never edits system/security policy (HKLM).
- **Profile isolation** — agent sessions default to isolated persistent profiles; your everyday
  profile is never driven unless you explicitly attach. Teardown only kills processes bound to
  bxw's own profile dir.
- **Risk-gated actions** — sensitive capabilities are permission-gated per origin.
- **Challenges are detected, never defeated** — bxw will **not** solve CAPTCHAs, bypass
  "I'm not a robot" checks, or spoof fingerprints/stealth. It detects a challenge and hands control
  back to a human. **This is a permanent design line, not a missing feature.** Feature it proudly.

### Tech facts (for the architecture section)
- Clean-room **Go (1.23+)**, single static binary, **zero external DLLs/runtimes**.
- **Hexagonal OS abstraction** (`osport.Platform`): core logic never branches on `runtime.GOOS`;
  all Windows specifics (registry, App Paths, `Local State`, Toolhelp32 snapshots) are sequestered
  in `internal/osport/platform_windows.go`, with a stub for clean cross-compile on Linux/macOS (CI).
- Uses `github.com/coder/websocket` + `github.com/chromedp/cdproto` for typed CDP.
- Platforms: Windows 10 & 11, **x64 and ARM64** (Surface / Snapdragon).
- Siblings: **`bx`** (macOS), **`wx`** (OS-wide Windows exec). Mention them in the footer.
- **MIT License © 2026 Arnav Chaurasia.** Repo: `https://github.com/arnavxchaurasia/bxw`.

---

## REAL CONTENT TO PUT ON THE PAGE (use verbatim where it's code)

### Hero terminal (the quickstart — show this running)
```powershell
PS C:\> bxw launch edge https://news.ycombinator.com
daemon up · edge · tab F0DBC61D

PS C:\> bxw list tabs edge
F0DBC61D  Default  "Hacker News"  https://news.ycombinator.com

PS C:\> bxw snapshot F0DBC61D --budget 400
[e1] link    "Hacker News"
[e2] link    "new"
[e3] link    "past"
[e7] link    "Show HN: bxw – drive your real browser from an AI agent"
...

PS C:\> bxw click F0DBC61D e7
clicked e7 -> 14 nodes changed
```

### Diff-snapshot panel (animate this reveal)
```diff
  [e4] heading "Comments"
~ [e9] button  "reply"            (was "replying…")
+ [e12] textbox "add comment" [focused]
- [e3] link    "loading…"
unchanged: nav, header, footer  (memoized)
```

### Stat strip
`28` MCP tools · `10–50×` fewer tokens · `0` telemetry requests · `1` static binary, `0` runtimes

### Two modes (side by side)
- **Isolated sandbox** — `bxw launch edge https://example.com` — ephemeral, safe, nothing of yours
  touched.
- **Real-profile attach** — `bxw setup edge` → restart → `bxw open edge https://github.com --profile "Default"` — your logged-in session, driven only because you asked. Revert anytime with `bxw setup edge --revert`.

### MCP tool matrix (group exactly like this)
- **Setup:** `doctor`, `list_browsers`, `setup`, `launch`
- **Read:** `list_profiles`, `list_tabs`, `snapshot`, `query`, `read`, `screenshot`, `eval`, `wait`
- **Act:** `open`, `goto`, `click`, `hover`, `drag`, `fill`, `type`, `key`, `upload`, `dialog`, `close_tab`
- **Debug:** `console`, `network`, `storage`, `performance`, `emulate`, `cdp`

### MCP install (show `bxw mcp install` + per-client tabs)
```json
// Claude Desktop — %APPDATA%\Claude\claude_desktop_config.json
{ "mcpServers": { "bxw": { "command": "npx", "args": ["-y", "bxw", "mcp"] } } }
```
```json
// Cursor — .cursor/mcp.json
{ "mcpServers": { "bxw": { "command": "npx", "args": ["-y", "bxw", "mcp"] } } }
```
```json
// Antigravity — %USERPROFILE%\.gemini\antigravity\mcp_config.json
{ "mcpServers": { "bxw": { "command": "npx", "args": ["-y", "bxw", "mcp"] } } }
```
> Note: if bxw is installed and on PATH, use `"command": "bxw", "args": ["mcp"]`.

### Install tabs
```bash
# npm / npx (recommended for agents)
npx bxw doctor
npm install -g bxw
```
```text
# Prebuilt Windows binary — from GitHub Releases
bxw_windows_amd64.zip   (Intel/AMD)
bxw_windows_arm64.zip   (Surface / Snapdragon)
# extract bxw.exe to a folder on your PATH
```
```powershell
# from source
git clone https://github.com/arnavxchaurasia/bxw.git
cd bxw
go build -o bxw.exe .
```
Then verify: `bxw doctor` (inspects browsers, profiles, running instances, daemons).

### CLI reference (render the full table — collapsible groups)
Include every command: `doctor`, `list browsers`, `list profiles`, `launch`, `login`, `list tabs`,
`open`, `close-tab`, `goto`, `wait`, `read`, `dialog`, `console`, `network`, `storage`,
`performance`, `emulate`, `snapshot`, `query`, `screenshot`, `click`, `hover`, `drag`, `upload`,
`fill`, `type`, `key`, `eval`, `cdp`, `perms` (+ `trust-all`/`untrust-all`), `history`, `context`,
`clean`, `setup` (+ `--revert`), `stop`, `mcp`, `mcp install`. Descriptions are in the repo README —
pull them from `README.md` so they stay accurate.

### Architecture diagram
Reuse the README's boxed data-flow (Agent → bxw CLI/MCP → bxw daemon [AF_UNIX RPC] → CDP/WebSocket
→ Chromium) and the hexagonal `osport.Platform` note. Typeset it cleanly in mono on the grid
(do not ship it as a raw `<pre>` if you can render it as styled boxes; keep the ASCII as fallback).

### Contribute section
Pull live from the GitHub API (`arnavxchaurasia/bxw`): star/fork/watch counts and open issues
labeled `good first issue` / `help wanted` (fallback to 3 curated starter tasks if none). Dev
quickstart terminal: `git clone` → `go build` → `go test ./...` → `bxw doctor`. Link
`CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `CHANGELOG.md`, `SECURITY.md`. Restate the ethos
(zero telemetry; challenges never defeated) so contributors know the lines.

---

## PAGE STRUCTURE (follow the skill's §3 IA exactly)

Nav → Hero (promise + live terminal) → Why/problem (+ diff panel) → Stat strip → What it does
(grouped terminal transcripts) → Two modes → Token-efficiency deep-dive → MCP integration (tool
matrix + configs) → CLI reference → Safe by design → Architecture → Install → Contribute → Footer.

---

## TECH & QUALITY REQUIREMENTS

- **Stack:** Astro (preferred) or Vite + React + TypeScript. Tailwind only if driven from the
  skill's CSS variables — **no default Tailwind palette classes**.
- Self-hosted woff2 fonts; all code blocks have working copy-to-clipboard (copied text has no
  leading prompt chars); tabs are keyboard-navigable; live GitHub data cached with static fallback.
- **Lighthouse ≥ 95 all categories; < 100KB first-load JS; LCP < 1.5s.** Honor
  `prefers-reduced-motion` and `prefers-color-scheme`. AA contrast. Proper meta + OG image in the
  house style (terminal on dark canvas, never a gradient card).
- Deploy target: Vercel (static). Provide a `README` in the site folder with run/build/deploy steps.

---

## DELIVERABLES

1. Complete, runnable site source (components, styles, assets, fonts).
2. All design tokens wired from `DESIGN_SKILL.md` (don't hardcode hexes inline — use the vars).
3. A short `SITE_README.md`: how to run, build, deploy, and where to swap the GitHub repo/handle.
4. An OG image generator or a static OG image in the house style.

## FINAL GATE — before you call it done, verify the skill's §6 acceptance checklist

Re-read `DESIGN_SKILL.md` §1 (banned patterns) and §6 (acceptance checklist). If **any** banned
pattern is present or any checklist item is unmet, fix it before finishing. The single most
important test: *does it look hand-built by a systems engineer, or does it look AI-generated?*
If the latter, it has failed.
