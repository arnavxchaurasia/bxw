# WORKORDER — bxw Overlay UI (WebView2 command bar) Fixes (2026-12-19)

Scope: the floating WebView2 command bar — `internal/osport/assets/ui.html`
(markup + JS) and its Windows host handlers in
`internal/osport/overlay_windows.go` (message switch at `:716`, compact resize at
`:739`). Found by reading the UI end-to-end plus the host dispatch.

Severity: **U0** = traps the user / blocks the agent; **U1** = correctness/UX
bug; **U2** = polish. Line numbers are from the current `ui.html`.

Reference: `C:\Users\arnav\Downloads\bx` (facets-cloud/bx, the parity baseline)
has **no overlay** — it prompts for risky actions with a **native OS dialog**.
That pattern is the recommended fallback for the reachability bugs below (U0-2),
because a native dialog can't be hidden by the overlay's own layout state.

---

## U0 — Traps / blockers

### U0-1. Compact mode is a dead end — no way back to expanded
- **Where:** `ui.html:153` (CSS), `ui.html:258,391-394` (button), `overlay_windows.go:739-768`
- **What happens:** `#btnCompact` lives inside `.sub-toolbar`. Compact CSS is
  `.compact .body, .compact .tab-bar, .compact .chips-row, .compact .sub-toolbar
  { display:none }` — so entering compact **hides the sub-toolbar, which is the
  only place the compact toggle exists.** The host also shrinks the window to
  130px (`overlay_windows.go:756`), leaving just the header + composer. Result:
  once compacted there is **no uncompact control anywhere in the UI** — exactly
  the reported bug. Making it worse, the glyph is a static `▾` that never flips,
  so even before it's hidden there's no hint it's a toggle.
- **Fix (do all three):**
  1. Move the compact toggle out of `.sub-toolbar` into the always-visible
     header `.hdr-actions` (next to Minimize), **or** exclude `.sub-toolbar` from
     the compact hide rule so the toggle stays on screen.
  2. Flip the affordance on toggle: `▾`→`▴` and `title`/`aria-label`
     "Compact mode"→"Expand" (update in the `onclick` at `ui.html:391`).
  3. Safety net: double-clicking the header, or the global hotkey, should also
     expand. In `__bxwUpdate` (`ui.html:601`), when a `needs_context`/`guardrail`
     state arrives while compact, auto-expand (see U0-2).
- **Accept:** After compacting, a visible, labelled control (and the hotkey)
  restores the expanded window; the glyph reflects the current state.

### U0-2. Approval / needs-context prompts are invisible while compact
- **Where:** `ui.html:280-293` (`#detailCard` lives inside `.body`), `:665-740`
  (approval buttons rendered into `#quickReplies`), CSS `:153`
- **What happens:** All guardrail/`needs_context` UI — "Proceed / Cancel",
  "Show Browser", "Always Allow (this site)" — is rendered inside `.body`, which
  is `display:none` in compact. If the agent hits a permission gate while the bar
  is compact (the state the user is most likely to leave it in), the prompt is
  **invisible and unanswerable**, so the run silently stalls.
- **Fix:** In `__bxwUpdate`, auto-remove `compact` (and post `setCompact:false`)
  whenever `state.kind` is `needs_context` or `guardrail`, or when `state.detail`
  is present. Belt-and-suspenders: mirror the approval as a **native OS dialog**
  like `bx` does (reuse the existing `waitForInteractiveApproval` path), so
  consent never depends on overlay layout.
- **Accept:** A guardrail hit while compact pops the prompt into view (or a native
  dialog); the agent can be answered without the user hunting for controls.

### U0-3. `isWorking` can latch on forever if the daemon dies mid-run
- **Where:** `ui.html:368,602-603,609-621`
- **What happens:** `btnSend.disabled = isWorking`, and `isWorking` only clears
  when a non-`working` state arrives. If the daemon crashes or the run wedges, no
  terminal state is sent → Send stays disabled and the timer runs forever, with
  only "Stop" (which posts `cancel` to a dead daemon). The user is stuck.
- **Fix:** Add a heartbeat/stale-watchdog: if no state update for N seconds while
  `working`, surface a "seems stuck — reset?" affordance and re-enable Send; have
  the host push an `error` state when the daemon connection drops.
- **Accept:** Killing the daemon mid-run returns the UI to a usable state within
  a few seconds.

---

## U1 — Correctness / UX

### U1-1. Show/Hide label desyncs from real browser visibility
- **Where:** `ui.html:368,376-385,704-706`
- **Problem:** `browserVisible` starts `false` and is only ever flipped locally.
  `Tile` force-sets it `true`; the host never tells the UI the real state. After
  the user focuses/minimizes Chrome themselves, the button lies ("Show" when
  visible, or vice-versa).
- **Fix:** Have the host include browser visibility in state updates and sync the
  label in `__bxwUpdate`.

### U1-2. Compact & pin state not persisted across reloads
- **Where:** `ui.html:368,386-394`
- **Problem:** `pinned`/compact are in-memory only; a WebView reload (or overlay
  recreate) resets pin to on and compact to off, and can desync from the host's
  actual topmost state. Other prefs already use `safeSet`/`safeGet`.
- **Fix:** Persist compact + pin via `localStorage` and restore on load; have the
  host re-assert the matching window state.

### U1-3. Mic "listening" state can get stuck
- **Where:** `ui.html:501-506,540`
- **Problem:** `btnMic.listening` is added on mic start and only removed inside
  `sendPrompt`. If the user starts voice typing then doesn't send (clicks away),
  the red "listening" style sticks and the hint stays wrong.
- **Fix:** Clear listening on blur/escape and on any host "mic ended" signal; add
  a timeout.

### U1-4. `New`/reset leaves stale UI bits
- **Where:** `ui.html:395-407`
- **Problem:** Reset hides cards but doesn't clear `detailCard`'s `warn`/`err`
  class, doesn't reset `browserVisible`/Show label, and doesn't clear a stuck mic
  state. Next render can inherit the old styling.
- **Fix:** Fully reset: strip card modifier classes, reset Show label + flags,
  clear mic/voice timers.

### U1-5. `window.onerror` hijacks the status pill permanently
- **Where:** `ui.html:366`
- **Problem:** Any JS error overwrites `statusTitle` with `UI err: …` and it never
  clears, masking real status for the rest of the session.
- **Fix:** Log to a transient toast / console channel, auto-restore the pill, and
  don't let a non-fatal error blank out status.

### U1-6. Approval "Always Allow" only; no "once"/"session" scope in the UI
- **Where:** `ui.html:724-739`
- **Problem:** The only elevation button is "Always Allow (this site)" → durable
  grant. There's no one-time/approve-once affordance, and (per the core review,
  perms.go) "once" is broken anyway. Users over-grant because it's the only
  option offered.
- **Fix:** Offer "Allow once" and "Allow this session" alongside "Always", wired
  to the matching perms scopes (and fix the perms "once" bug — see the core
  workorder F3).

---

## U2 — Polish

- **U2-1. Icon buttons are emoji/glyph-only, no `aria-label`** (`ui.html:250-260,
  328-329`) — add `aria-label`s and a visible focus ring for keyboard/AT users.
- **U2-2. Quick chips are hardcoded per site** (`ui.html:556-561`,
  internshala/youtube/github) — move to a config/registry so new sites don't need
  a code edit.
- **U2-3. Close button has no confirm** (`ui.html:409`) — an accidental `×` kills
  the session. Add a confirm or an undo/reopen path (there is already
  `bxw ui` to reopen, but the user doesn't know that mid-task).
- **U2-4. Preview polling every 1s while hidden+working** (`ui.html:615`) — posts
  `requestPreview` each tick; throttle or make it event-driven to cut churn.
- **U2-5. `__bxwUpdate` rebuilds `app.className` every tick** (`ui.html:604`) —
  works, but is fragile (it manually re-appends `compact`; any future app-level
  class must be re-added here). Prefer `classList` add/remove of just the
  `state-*` class.
- **U2-6. Profile save: domain skills/projects only write the active pitch**
  (`ui.html:421-451`) — switching domain without saving silently drops edits, and
  top-level `links.resume_path` vs `role_pitches.*.resume_path` duplicate the
  resume path with no single source of truth. Consolidate.
- **U2-7. `@media (max-width:390px)` is the only responsive breakpoint** — the
  sub-toolbar wraps awkwardly between ~340-390px; verify at the default width.

---

## Suggested order
1. **U0-1** (the reported trap) and **U0-2** (hidden approvals) — ship together;
   both are "controls unreachable in compact".
2. **U0-3** (stuck working) and **U1-5** (status hijack) — unstick the UI.
3. **U1-1 / U1-2 / U1-4** state-sync + persistence.
4. **U1-6** approval scopes (pairs with core workorder F3).
5. U2 polish.

## From `bx` worth adopting
- **Native OS approval dialog** as the canonical consent surface (fallback for
  U0-2), so approvals never depend on overlay visibility.
- bx's leaner "one line per action" feed style is already mirrored; no UI port
  needed beyond the dialog.
