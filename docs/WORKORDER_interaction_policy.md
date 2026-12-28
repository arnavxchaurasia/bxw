# WORKORDER — Shared interaction policy for click/select paths — 2026-12-26

## Goal

Stop patching mouse behaviour widget-by-widget. Every path that "clicks
something" should route through **one context-aware primitive** that senses the
page state and adapts, so new cascading-menu / virtualized-dropdown cases work
with no new code.

## The policy (what every click now senses and does)

All click-like paths go through `pointerClick` / `pointerClickAt`
(`internal/daemon/actions.go`). In order:

1. **Resolve to the right node — auto-waited, innermost, popup-scoped,
   visibility-independent.**
   - **Auto-wait** (`waitResolve`): poll until the target lays out or the timeout
     elapses — menus/options often render a beat after the action that opened them
     (e.g. the second-operand dropdown after an operator). Present targets return
     immediately.
   - **Innermost** (`innermost`): when a wrapper and the real leaf both carry the
     text, pick the smallest matching element — a wrapper's centre is often empty,
     so clicking it hits nothing (the bug behind a resolved `center_x` landing far
     from the option).
   - **Popup-scoped, visibility-independent:** `resolveElementJS` detects the
     active floating popup (ARIA `listbox`/`menu`/`dialog`, or any visible
     absolute/fixed overlay with `z-index >= 100`) and, when one is open, prefers
     a match **inside it — even when that match is currently scrolled out of the
     popup's own view** (step 2 scrolls it in). So a text match like
     `"Result of step 1"` / `"This Book"` lands on the freshly opened option, not
     an identical label elsewhere — including when the menu opened already scrolled
     past the wanted option (the `royalty_pending` miss).
2. **Scroll only the target's own container — never the outer panel.**
   `revealInContainer` finds the nearest scrollable ancestor and brings the
   target in by writing **only that container's `scrollTop`**, whenever the
   target is outside the container's visible band — above **or** below it. A CDP
   synthetic `mouseWheel` was tried first and rejected: when aimed at a popup it
   scrolls `window.scrollY`, not the element under the cursor (measured
   `popScroll=0, winScroll=200`), which shifts the whole panel and closes
   popovers that dismiss on outer-panel scroll. A targeted `scrollTop` moves only
   that container, so the page never moves. `center` likewise only scrolls when
   off-screen and uses `block:nearest`.
3. **Settle, then click like a human.** Move the pointer to the final
   coordinates, dwell (`hoverSettleDelay`) so hover-activated handlers commit,
   press, hold (`clickHoldDelay`), release.

## Callers routed through the policy

- `click` (single + double) — primary path for `bxw click`.
- `fillOne` checkbox/radio toggle.
- `fillOne` text/contenteditable focus-click fallback.

Native `<select>`, combobox, token-input and picker kinds still use their
dedicated JS fill helpers, but any **custom** dropdown an agent drives by
`bxw click <option>` now gets the full policy for free.

## Extending it

Add new sensing to `resolveElementJS` (how to find the node) or `revealInContainer`
(how to reveal it) rather than adding another bespoke press/release block. If a
widget needs different timing, thread it through `pointerClickAt`, not a copy.

## Known limitation (honest)

Some editors — notably Bubble's expression popover — select an option on a
**trusted** event and/or close on the focused field's **blur**. A synthetic
press on the option can blur the expression input (committing/closing the editor)
before the option's own handler runs, so the option is dismissed without being
picked. This is an event-trust/ordering issue that coordinate-based CDP input
cannot reliably reorder; such a pick is faster done by hand. The policy above
maximizes success on the general class (menus that open on hover, virtualized
lists, popovers that close on outer-panel scroll) without widget-specific code.
