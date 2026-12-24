---
name: bxw-landing-design
description: Opinionated design system for the bxw landing site. Load before writing ANY markup, choosing colors, or laying out a section, so the result reads as a hand-built developer-tool site — not a generic AI-generated SaaS page.
version: 1.0.0
---

# bxw Landing — Design Skill

> **Read this file in full before you write a single line of markup or pick a single color.**
> It exists for one reason: **AI-generated sites all look the same.** This document is the
> set of constraints that make the bxw site look like a tool a systems engineer built, not
> a template a model filled in. When in doubt, obey the **Anti-patterns** list — it is the
> whole point.

---

## 0. What bxw is (so the design has a spine)

`bxw` ("Browser Exec, Windows") is a **clean-room Go, single-binary, zero-telemetry CLI + MCP
server** that lets AI coding agents drive a *real, logged-in* Chromium browser (Edge / Brave /
Chrome / Vivaldi) over the Chrome DevTools Protocol — by profile, with token-efficient
accessibility snapshots instead of screenshots.

The design must express four product truths at all times:

1. **It is a terminal-native tool.** The hero is a terminal, not a dashboard mockup.
2. **It is engineered, not assembled.** Monospace, hairlines, grids, real output — not blobs and glows.
3. **It is frugal.** The headline feature is *token efficiency* (10–50× via diff snapshots). The site itself should feel frugal: dense, fast, no bloat.
4. **It is safe by design.** Zero telemetry, no admin rights, challenges detected-never-defeated. The design should feel trustworthy, restrained, honest.

**The site's one-line promise:** *"Let your agent use the browser you already have open."*

---

## 1. The anti-generic doctrine (NON-NEGOTIABLE)

The following are **banned**. If the output contains any of them, it has failed this skill.

### 1.1 Banned visuals
- ❌ Purple/indigo → pink/blue **gradient hero** (the universal "AI startup" tell).
- ❌ Floating 3D blobs, glass-morphism cards, aurora/mesh gradients, glow orbs.
- ❌ Generic 3-up feature grid of **pastel rounded squares with a Lucide icon on top, a bold title, and two lines of lorem**.
- ❌ "Trusted by" logo bar with greyed fake company logos.
- ❌ Stock illustrations (undraw.co style), 3D isometric cartoons, emoji as primary iconography.
- ❌ Centered everything with huge vertical whitespace and one sentence per viewport.
- ❌ Rounded-2xl drop-shadow cards everywhere (`shadow-lg rounded-2xl` as a reflex).
- ❌ Gradient text on the headline. Buttons with gradient fills and a glow.
- ❌ A fake "dashboard screenshot" tilted in 3D perspective.
- ❌ Framer-default spring bounces on every element entering the viewport.

### 1.2 Banned copy patterns
- ❌ "Supercharge / Unleash / Revolutionize / Elevate your workflow."
- ❌ "The future of X is here." / "X, reimagined."
- ❌ Vague benefit soup ("Boost productivity. Save time. Work smarter.").
- ❌ Exclamation marks. Emoji in headings. Marketing superlatives with no number behind them.

### 1.3 What to do instead (the house style)
- ✅ **Show real terminal output.** Every claim is backed by an actual `bxw` command and its real response. The product demonstrates itself.
- ✅ **Lead with numbers**: "28 MCP tools", "10–50× fewer tokens", "1 static binary, 0 runtimes", "0 telemetry requests".
- ✅ **Monospace as a first-class typeface**, not just for code.
- ✅ **Hairline rules and a visible grid** instead of shadows and cards.
- ✅ **Honest, technical copy** written the way the README is written — precise, a little dry, confident without hype.

---

## 2. Visual identity

### 2.1 Concept: "the console"
The whole site is styled as if it were a well-designed terminal / technical reference — think
the aesthetic of a great man-page, a Go doc site, and a dark IDE, fused. Content is dense and
scannable. The accent color is the color of a successful command.

### 2.2 Color tokens (define as CSS variables; do not freelance colors)

Dark is the default and primary theme. Light theme is optional and secondary.

```css
:root {
  /* Canvas — near-black, slightly warm, NOT pure #000 and NOT slate-900 blue */
  --bg:        #0B0C0A;   /* page */
  --bg-raised: #121410;   /* terminal / panels */
  --bg-inset:  #171A14;   /* code lines, inputs */

  /* Ink */
  --fg:        #E8E6DE;   /* primary text, warm paper-white */
  --fg-muted:  #9A9B90;   /* secondary text */
  --fg-faint:  #5E6057;   /* captions, line numbers, comments */

  /* Structure */
  --line:      #262922;   /* hairline rules, borders */
  --line-strong:#3A3E33;

  /* THE signal accent — "command succeeded" green. Exactly one accent. */
  --accent:    #9EE04A;   /* phosphor/terminal green, slightly acid */
  --accent-dim:#5E8A2E;
  --accent-ink:#0B0C0A;   /* text on accent fills */

  /* Semantic (used ONLY as data in diffs/logs, never as decoration) */
  --add:   #9EE04A;   /* + lines */
  --del:   #E0574A;   /* - lines */
  --warn:  #E0A94A;   /* perms / warnings */
  --info:  #6AB7E0;   /* network / info */
}
```

**Rules:**
- **One accent only** (`--accent`). No secondary brand color. Chromium browser brand colors
  (Edge blue, Brave orange, Chrome's four) may appear **only** as tiny data markers next to a
  browser name in a list — never as section backgrounds or gradients.
- Semantic colors appear **only inside terminal/diff/log content**, as meaning, never as UI chrome.
- Never use a gradient as a fill. A single 1px top border in `--accent-dim` is the most
  "decorative" an element is allowed to be.

### 2.3 Typography
- **Mono (primary structural + all code/terminal):** `"Berkeley Mono"` → fallback
  `"JetBrains Mono", "IBM Plex Mono", ui-monospace, "SF Mono", Menlo, monospace`.
  Used for: the logo/wordmark, section labels, nav, command names, all code, and data tables.
- **Sans (prose / long-form body only):** `"Inter Tight"` → fallback
  `Inter, system-ui, sans-serif`. Used for paragraph copy and feature descriptions only.
- **No serif. No display/handwritten/rounded font.**
- Headline scale is restrained: the hero headline is **~clamp(2rem, 5vw, 3.75rem)**, not a
  giant 8rem hero. This is a tool, not a billboard.
- **Tabular numbers everywhere** (`font-variant-numeric: tabular-nums`) — stats must align.
- Set generous `line-height` on prose (1.6) and tight on mono UI (1.3).

### 2.4 Layout & space
- **12-column grid, max content width 1200px, 24px gutters.** Content sits on the grid; let
  hairlines reveal the columns in at least one section.
- **Left-aligned.** The site has a strong left margin / optional sticky left rail with section
  anchors (like API docs). Avoid center-stage hero layouts.
- Vertical rhythm on an **8px baseline**. Sections separated by a full-width **1px `--line`
  rule**, not by 200px of empty space.
- Density is a feature. A viewport should carry real information, not one sentence.

### 2.5 Components (build these, in this style)

- **Terminal block** (the signature component): a titled window with a thin header bar showing
  `bxw` and the three faux traffic-light dots rendered as **hollow hairline circles**, not glossy
  colored ones. Body is `--bg-raised`, mono, with a blinking block caret. Prompt is
  `PS C:\>` (PowerShell, because bxw is Windows-first) in `--fg-faint`, command in `--fg`,
  output below in appropriate semantic colors. **This is where the product is demonstrated.**
- **Diff snapshot panel** (the brand's "money" visual): render an AXTree snapshot with `e1 e2 e3`
  refs and animate a `~`/`+`/`-` delta reveal on scroll — this literally visualizes bxw's headline
  feature. Mechanical, not bouncy.
- **Stat strip:** a row of 3–4 big tabular-num figures with a mono caption under a hairline.
  (`28` tools · `10–50×` fewer tokens · `0` telemetry · `1` binary).
- **Command table:** the CLI reference as a real, tight, monospace table with hairline rows —
  not cards.
- **Tool matrix:** the 28 MCP tools grouped (Setup / Read / Act / Debug) as a dense chip/tag grid.
- **Install tabs:** a tabbed code block (npm/npx · prebuilt binary · from source) with a real
  copy-to-clipboard button (and it must actually work).
- **Config block:** copy-pasteable JSON for Claude Desktop / Cursor / Antigravity with per-client tabs.

### 2.6 Motion (restrained + mechanical)
- Easing is **linear or `cubic-bezier(.2,0,0,1)` (quick-out)** — never springy bounce.
- Only two signature motions allowed:
  1. **Caret blink** in terminals (step timing).
  2. **Diff reveal**: added lines type/slide in by one line-height; the delta markers (`+ ~ -`) count up. On scroll-into-view, once.
- Everything else: a 120–180ms opacity+2px translate fade-in, staggered by at most 40ms. No parallax, no scroll-jacking.
- Respect `prefers-reduced-motion`: disable all of the above, show final state.

---

## 3. Information architecture (the sections, in order)

Build these sections. Content specifics live in the build prompt; this is the skeleton + intent.

1. **Nav** — sticky, hairline-bottom. Left: `bxw` mono wordmark + version pill. Right: `Docs` ·
   `Install` · `MCP` · `Security` · GitHub (star count, real), `⌘K`-style search optional. No CTA button with a gradient.
2. **Hero** — left column: the promise, a one-sentence subhead, two plain buttons
   (`Install` solid `--accent`, `View on GitHub` ghost with hairline). Right column (or below on
   mobile): a **live-feeling terminal** that runs the real quickstart (`bxw launch` → `list tabs`
   → `snapshot` → `click`). No gradient, no 3D, no illustration.
3. **The problem / why** — short, honest: screenshots are slow, token-hungry, and drift. bxw uses
   the accessibility tree + diffs. Pair with the **diff snapshot panel**.
4. **Stat strip** — the four numbers.
5. **What it does** — the capability story told as **grouped terminal transcripts**, not icon
   cards: *Discover & launch*, *See the page (snapshot/query/read)*, *Act (click/fill/type)*,
   *Debug (console/network/perf)*. Each group = one real terminal block + 1–2 lines of prose.
6. **Two modes** — Isolated sandbox vs Real-profile attach, side by side, with the security
   framing (your everyday profile is never driven unless you attach).
7. **Token efficiency deep-dive** — the diff-snapshot mechanism, the blob cache, the budget flag.
   This is the headline differentiator; give it room.
8. **MCP integration** — "28 tools, drop-in for Claude Desktop / Cursor / Antigravity." The tool
   matrix + the per-client config blocks + `bxw mcp install`.
9. **CLI reference** — the full command table (collapsible groups), searchable.
10. **Safe by design** — the five safety guarantees as a hairline list, including the permanent
    "challenges detected, never defeated" line. This section builds trust; keep it sober.
11. **Architecture** — the ASCII/boxed data-flow diagram (Agent → CLI/MCP → daemon → CDP →
    Chromium) rendered cleanly (reuse the README diagram, typeset in mono on the grid).
12. **Install** — the three install options as tabs, plus `bxw doctor` as the "did it work?" step.
13. **Contributing** — see §4 below; make this genuinely inviting and concrete.
14. **Footer** — mono, dense: MIT © 2026 Arnav Chaurasia, links (GitHub, Releases, Changelog,
    Security, Code of Conduct, the macOS sibling `bx` and the OS-wide sibling `wx`), built-with note.

---

## 4. The "Contribute" section (make it real, not a token line)

Recruiters and contributors both read this. It must feel like a maintained OSS project:

- **One-paragraph invitation** in the house voice: what kind of help is wanted (new CDP
  capabilities, cross-browser edge cases on Windows, MCP client integrations, docs).
- **"Good first issues" rail** — if the repo has labeled issues, pull and link them live via the
  GitHub API at build time or client-side; otherwise show 3 curated starter tasks.
- **Dev quickstart** as a terminal block: `git clone` → `go build` → `go test ./...` →
  `bxw doctor`. Mention the hexagonal `osport.Platform` boundary (CI cross-compiles on Linux/macOS).
- **Contribution flow**: link `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `CHANGELOG.md`.
- **Project ethos line**: reinforce the permanent design lines (zero telemetry; challenges never
  defeated) so contributors know the boundaries up front.
- A clear **"Star / Watch / Fork"** row with live counts from the GitHub API.

---

## 5. Technical constraints for the build

- **Stack:** Astro (preferred, ships ~zero JS) **or** Vite + React + TypeScript if interactivity
  (tabs, copy, live GitHub stats, diff animation) is easier there. **Tailwind** is fine *only if*
  you drive it from the tokens above via `@theme`/CSS vars — do **not** use default Tailwind
  palette classes (`bg-slate-900`, `text-indigo-500`); that is how it ends up generic.
- **Fonts self-hosted** (woff2), `font-display: swap`. No render-blocking Google Fonts if avoidable.
- **Accessibility:** semantic HTML, keyboard-navigable tabs, visible focus rings in `--accent`,
  AA contrast (the palette above passes), `prefers-reduced-motion` honored, `prefers-color-scheme`
  respected if light theme is built.
- **Performance budget:** Lighthouse ≥ 95 all categories; < 100KB JS on first load; LCP < 1.5s.
  (The site must practice bxw's own frugality.)
- **SEO/meta:** real title/description, OpenGraph image rendered in the house style (terminal on
  `--bg`, not a gradient card), canonical URL, `favicon` as a mono `>` or `bxw` glyph.
- **Copy-to-clipboard** must actually work on every code block. Install commands must be correct
  and copy clean (no leading `$`/`PS>` in the copied text).
- **Live data:** GitHub stars/issues via the public API, cached, with a static fallback so the
  site never shows a broken `NaN`.
- **Responsive:** terminal blocks reflow (horizontal scroll inside the window chrome, never break
  the layout). Mobile keeps the density; it does not become a different, dumber site.

---

## 6. Acceptance checklist (the build is done when ALL are true)

- [ ] Zero items from the §1 banned list appear anywhere.
- [ ] The hero centerpiece is a terminal showing **real** bxw commands + output.
- [ ] Exactly one accent color is used; no gradients as fills; no shadow-heavy cards.
- [ ] Every feature claim is backed by a real command/output or a concrete number.
- [ ] Monospace is used structurally (wordmark, labels, tables), not only for code.
- [ ] The diff-snapshot animation exists and visualizes token-efficient deltas.
- [ ] Install, MCP config (3 clients), and CLI reference are complete and copy-correct.
- [ ] The Contribute section links CONTRIBUTING/CoC/Changelog and shows live GitHub data.
- [ ] Safety section includes the permanent "challenges detected, never defeated" line.
- [ ] Lighthouse ≥ 95, reduced-motion honored, keyboard-navigable, AA contrast.
- [ ] A skeptical engineer reading it thinks "a person who ships systems software built this,"
      not "a model generated this."
