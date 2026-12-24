# WORKORDER — bxw performance / make it fast (design) — 2026-12-23

## THE REAL BOTTLENECK: the agent loop, not bxw (added 2026-12-24)

Measured: a bxw snapshot is ~0.45s, a fill is sub-second. **bxw's own ops are not
the slow part.** The wall-clock is dominated by the **think→act→observe LLM loop**:
`snapshot → send to model → model thinks 2-10s → returns ONE action → bxw does it
(~0.5s) → snapshot → model again`. A 15-step task = **15 model round-trips**;
the model latency is 80-90% of the total. So "make it superfast" = **consult the
model far less often**, not (only) shave bxw ms. Levers, biggest first:

### T1. Multi-action per model turn (collapse round-trips)  ← biggest win
Let the model emit a **sequence** of actions in one turn — "fill name=X,
email=Y, phone=Z, click Next" — and have bxw execute them deterministically,
stopping only if an action fails or the page changes unexpectedly. The `batch`
engine already executes heterogeneous action lists; expose it as the agent's
primary verb so one model turn drives a whole form instead of one field. Turns a
10-field form from ~10 model calls → **1**.

### T2. Deterministic recipes / macros (zero model)  ← eliminates the loop
Known flows (fill this ATS, log in, apply) run as **recorded `record`/`replay`
macros** or **per-site recipes** with **no model in the loop at all**. First run
learns the field→value map; later runs replay it in one pass. bxw already has
record/replay — make recipes first-class and auto-match by origin + form
signature, self-healing when a selector drifts (fall back to label match, re-learn).

### T3. Local autofill from profile (no model for standard fields)
A deterministic `autofill` primitive maps the applicant profile (name, email,
phone, LinkedIn, resume, etc.) to form fields by label / `autocomplete` /
`name`/`type` heuristics and fills them all in **one CDP pass, no model, no
screenshot**. Only genuinely ambiguous fields escalate to the model or the user.
Covers ~80% of job-application fields instantly.

### T4. Small/fast model for mechanical steps
Route "which ref is the Apply button" classification to a **small fast model**
(e.g. Haiku) or a local heuristic, reserving the big model for real reasoning.
Mechanical ref-picking doesn't need a frontier model's latency.

### T5. Richer observations so the model needs fewer looks
Return the post-action delta inline (L2 below) and a compact, high-signal
snapshot (digest, scoped query) so the model gets what it needs in **one**
observation instead of re-snapshotting to confirm. Fewer observe steps = fewer
turns.

### T6. Parallelism hides what's left
`batch`/`visit` run N pages/forms concurrently, so 6 applications cost ~1 form of
wall-clock. This is the headline user-facing "fast" once T1-T3 cut per-form turns.

### T7. Speculative pipelining
While the model is still emitting its next action, prefetch the likely-next
snapshot / warm the next tab, so bxw work overlaps model latency instead of
following it.

**Net target:** a simple "answer one field and submit" goes from
`snapshot+model+fill+settle+snapshot+model` (~10-20s, two model calls) to a single
deterministic `autofill`/recipe pass (**sub-second, zero model calls**) — i.e.
**faster than a human**, because the slow part (the model, and the screenshot) is
removed from the common path entirely. The model is consulted only for novel
decisions, not mechanical filling.

Build order for throughput: **T3 autofill** (immediate, deterministic) →
**T2 recipes** (cache the flow) → **T1 multi-action turns** (general collapse) →
T5/T6/T7. These sit on top of the bxw-side latency fixes below.

---

## What's actually slow (measured, not guessed)

Live timings against a heavy Internshala job page, daemon warm:
- `snapshot --full`: **~0.45s** (338 lines). The snapshot is **not** the
  bottleneck.
- `query --find`: **~0.34s**.

Code comparison with `bx` (the predecessor in `../bx`):
- Both use a **single `Accessibility.GetFullAXTree`** per snapshot — identical
  technique. bxw is not doing extra CDP round-trips here.
- Both settle with the **same** strategy: `100ms sleep → readyState loop →
  MutationObserver quiet-timer`. bxw's quiet cap is **1000ms**; bx's is **3000ms**
  — so bxw is already *tighter* than bx.

**Conclusion:** bxw is not slower than bx; they share one model. The perceived
slowness is inherent to **snapshot-per-step + fixed blind waits + chatty
round-trips**, not to snapshot generation. To be genuinely fast we have to change
*that loop*, which also beats bx.

Per-action cost today (`session.go:577` settle):
- 100ms fixed sleep **every** action
- up to **3s** readyState loop on navigation
- `stableDOMJS`: resolves 100ms after mutations stop, **hard floor/cap 1000ms**
So a plain click pays ~**1.1s**, a navigation up to ~**4s** — *before* the agent
even thinks about the next step. Over a 20-step flow that's 20-60s of pure
waiting.

---

## The levers (biggest first)

### L1. Event-driven waiting instead of fixed timers  ← biggest win
Replace the blanket `stableDOMJS` quiet-timer + readyState poll with waiting on
the **specific signal** the action needs:
- Navigation: wait on `Page.frameStoppedLoading` / `Page.loadEventFired` for the
  committed frame, not a 3s poll.
- Click/fill with no nav: wait only until the **target element is actionable**
  (present, visible in layout, not covered, enabled) — which CDP can determine
  without paint — then return. Most clicks need **~0ms** of global DOM-quiet.
- Network-driven updates: optional `--network-idle` (already exists for `wait`)
  wired into the action settle when the caller asks.
- Keep a **low adaptive floor** (~150ms) and only extend while mutations are
  actively firing; drop the fixed 1000ms cap to "resolve as soon as quiet."
Expected: typical action settle from ~1.1s → ~0.2-0.4s.

### L2. Return the post-action delta inline  ← biggest round-trip cut
After `click`/`fill`/`goto`, include **what changed** (the AX diff + new refs) in
the **same** response. The agent then doesn't issue a separate `snapshot` call per
step — halving round-trips on the hottest path. bxw already computes a post-action
AX diff (`actions.go` baseline compare at ~148); surface it in the result instead
of discarding it.

### L3. Scoped / partial reads instead of full tree
- `query --find/--role` should resolve via a **direct `Runtime.evaluate`
  querySelector** returning only matches + refs — no full AXTree at all. (Fixes
  field-bug #3 timeouts on Wellfound/Zoho too.)
- For subtree work, `Accessibility.getPartialAXTree` scoped to a node, not the
  whole document.
- Fast DOM-query **fallback** when `getFullAXTree` exceeds a time budget
  (currently a 12s timeout at `actions.go:618` → make it ~2s then fall back).

### L4. Keep the AX tree warm / incremental refs
Maintain the ref table **incrementally** from `DOM`/AX mutation events on the
active tab, so a snapshot is a cheap delta read rather than a full rebuild — and
refs survive minor DOM changes (fixes field-bug #4 ref invalidation; cheaper
re-snapshots).

### L5. Kill per-op connection churn
`browserConn` dials and closes a fresh `/devtools/browser` socket per op. One
**shared, long-lived** browser conn removes connect/handshake latency on every
activate/list and prevents the concurrent-disconnect bug (parallel-architecture
workorder, the keystone).

### L6. Parallelism hides the rest
Even a fast per-page cost multiplies over many pages. The `batch`/`visit` fan-out
(parallel-architecture workorder) runs N pages at once, so 6 applications cost ~1
page of wall-clock, not 6. This is the headline user-facing "fast."

### L7. Stay warm
Keep the daemon + browser instance alive between tasks (cold `launch` is seconds).
Pre-open a small idle tab pool so a new lane doesn't pay tab-creation each time.

---

## What NOT to do
- Don't rewrite the snapshot (it's 0.45s and fine). Don't drop the AXTree model
  for a worse DOM-text scrape by default. Don't remove settle entirely — replace
  blind waits with *targeted* waits so reliability holds (the whole point of R1's
  actionability work, taken further).

## Priority / build order
1. **L1 event-driven waits** + **L2 inline post-action delta** — the two biggest
   latency cuts, both in the action hot path, no architecture change.
2. **L3 scoped query / DOM-query fallback** — unblocks heavy SPAs, cuts tokens.
3. **L5 shared browser conn** (keystone, shared with parallel work).
4. **L6 batch fan-out** — the multi-page speedup.
5. **L4 incremental refs**, **L7 warm pool** — polish/compounding wins.

## Cross-refs
- Parallel-architecture workorder: L5 (shared conn), L6 (batch), warm pool.
- Field-bug triage: #3 (AXTree timeout → L3), #4 (ref invalidation → L4).
- Token-efficiency workorder: scoped reads + digests overlap L2/L3.
