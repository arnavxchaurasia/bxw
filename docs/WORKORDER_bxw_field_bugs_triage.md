# WORKORDER — bxw field bug triage (from live agent run) — 2026-12-19

Seven issues reported by an agent driving bxw through real job-application sites
(Internshala, Wellfound, Naukri, Zoho Recruit/cctech, Barclays Workday). Each is
triaged: **real/new**, **covered** (maps to an existing workorder), or **likely
transient** (a side effect, not a standing bug). Verified against the code where
noted.

---

### 1. Fatal MCP server crash — `server name bxw failed to load: exit status 1`
**Likely transient — but harden.** This almost certainly happened because the
bxw processes were force-stopped mid-session (I killed all `bxw.exe` to replace
the locked binary during the focus-steal fix). The MCP server *is* a bxw process,
so killing it makes the client report `failed to load: exit status 1`. Recover by
reloading the MCP server (or the client reconnects on next call).
**Still worth hardening:**
- The MCP stdio loop should not exit non-zero on a dropped CDP connection — it
  should stay up and lazily re-launch/reconnect the daemon on the next tool call
  (pairs with core workorder F8/F9/F10, the reconnect work).
- `bxw` isn't on `PATH` as a CLI, so there's no `bxw doctor` fallback when MCP is
  down — document the full exe path, or install a shim on `PATH` (the npm/`go
  install` packaging does this; a local build does not).

### 2. CDP disconnects under concurrent calls → session torn down
**Real / important. Maps to core F8/F9/F10 + concurrency workorder.** Parallel
`snapshot(full)`, or mixing `click`/`open`/`close_tab`, drops the Chrome session
(`use of closed network connection`), wiping tabs and forcing a `launch`.
**Fix (consolidated):**
- Serialize CDP commands per connection behind a queue/mutex so concurrent tool
  calls don't interleave on one WebSocket (the immediate cause of
  `use of closed network connection`).
- Auto-reconnect cleanly instead of tearing down: read actions must call
  `ensureAlive` (F10); reconnect must not leak/close the live conn out from under
  an in-flight call (F9); watcher goroutines must not leak (F8).
- The concurrency workorder's `visit` fan-out must use **separate tab sessions**
  with per-tab serialization, never parallel writes on one socket.
*This is the highest-impact reliability fix of the set.*

### 3. `getFullAXTree: context deadline exceeded` on heavy SPAs
**Real / new.** `snapshot` (both `full` and `find`) times out at `getFullAXTree`
on Wellfound and Zoho Recruit. Root cause: a single unbounded `getFullAXTree`
over a huge SPA DOM.
**Fix:**
- Prune at the CDP layer: prefer `Accessibility.getFullAXTree` with a depth cap,
  or walk via `DOM.getDocument(depth)` + targeted `getPartialAXTree` on the
  subtree of interest instead of the whole tree.
- When `getFullAXTree` times out, **fall back to a DOM-query snapshot**
  (querySelector-based, which the action layer already uses at
  `actions.go:718`) so the agent still gets refs.
- Let `query --find`/`--role` resolve via a direct DOM query **without** first
  building a full AXTree — a scoped query shouldn't need the whole page.
- Ties to C3 token-budget work; add a **time budget**, not just a node budget.

### 4. Ref invalidation — `eXX is not in this tab's latest snapshot`; find/full mismatch
**Real / important. Extends core F1.** Two distinct problems:
(a) `find` refs can fail on `click` until a `full` snapshot is taken — the find
    and full passes number refs differently (same family as F1's ref-offset bug).
(b) **Any** `fill`/`click` replaces the tab's ref table, so you can't fill
    multiple fields or click several links from one listing snapshot.
**Fix:**
- Make the ref table **stable across minor DOM mutations** — key refs by a
  durable node identity (backendNodeId), and only invalidate on navigation or a
  major DOM replacement, not after every action.
- Support **batch fills** (`fill` accepting multiple ref/value pairs in one call)
  and multi-click from one snapshot, so a form or listing is handled from a
  single ref table.
- Unify find vs full numbering (fold into F1).

### 5. `link` nodes missing `href` in snapshot
**Real / new. Verified:** `snapshot.go` has no per-node attribute extraction —
links come through as `e408 link "Full Stack Development"` with no URL, forcing
click-to-discover navigation.
**Fix:** include `href` on `link` nodes (and `src` where useful) in snapshot
output when present — pull the attribute via `DOM.getAttributes` /
`DOM.resolveNode` for anchor nodes during the walk, emit as
`e408 link "…" [href=/internship/detail/…]`. Lets an agent read N job URLs from
one snapshot and `open`/`visit` them directly (big synergy with the concurrent
`visit` primitive).

### 6. `form_fill` / `upload` friction
**Real / new (3 parts). Verified** `formFill` returns `status:"unmapped"` for
non-`f` refs (`form.go:228`), and `upload` calls `SetFileInputFiles` with no
descendant-input resolution.
- **(a)** `form_fill` only accepts `f1`/`f2` (from `form_inspect`) or exact
  labels, not `eXX` snapshot refs → `unmapped`. **Fix:** accept `eXX` refs in
  `form_fill` (resolve them through the same ref table), unifying the mental
  model so an agent never has to switch ref namespaces.
- **(b)** Custom upload buttons wrapping a hidden `<input type=file>` fail with
  `Node is not a file input element`. **Fix:** on `upload`, if the target isn't
  itself a file input, auto-resolve a descendant or nearby
  `input[type="file"]` (common ATS pattern) before falling back to a manual
  selector.
- **(c)** The resume-filename heuristic false-positives on real resume PDFs
  (`upload of non-resume file … requires form_submit`). **Fix:** fold into the
  new-tab/upload workorder (F14) — match the whole applicant **doc directory**,
  not a single `ResumePath`, and gate via the soft `CapUpload` instead of the
  hard `form_submit`.

### 7. Stale tab IDs from `list_tabs`
**Real / new.** `list_tabs` sometimes returns a tab ID whose `snapshot`
immediately fails with `tab not found` — the listing is read from a cache/stale
target set after a close or crash.
**Fix:** have `list_tabs` reconcile against live `Target.getTargets` (drop
targets that no longer exist), and make `snapshot`/action on a vanished tab
return a clear "tab closed, re-list" error rather than a generic not-found.
Relates to F11 (stale port) and F29 (reconnect rebind).

---

## Priority
1. **#2** CDP serialization + clean reconnect (core F8/F9/F10) — the reliability
   root cause behind #1, #2, and #7.
2. **#3** AXTree time-budget + DOM-query fallback — unblocks heavy SPAs.
3. **#4** stable ref table + batch fill (with F1) — unblocks multi-field/multi-link.
4. **#5** href in snapshot and **#6a/b** upload/form_fill ref unification — small,
   high-leverage for the job-application use case.
5. **#6c** upload heuristic (F14), **#7** list_tabs reconcile, **#1** MCP stay-up.

---

## Agy field feedback (2026-12-24) — second live run

Agy drove the post-Antigravity build through real ATS/job sites. Triaged + verified:

- **A-2 [P1] Ref invalidation on `fill`/`click` → 8 turns instead of 2.**
  **VERIFIED real.** `actions.go:153`: after an action, if `changedCount >= 5`
  (or navigated), `sess.refs` is **wholesale-replaced** with fresh refs — so
  filling one field in a React modal (which re-renders ≥5 nodes) invalidates
  every other `eXX` (`e208 is not in this tab's latest snapshot`). This is the
  **direct cause of the slow fill loop** (fill→snapshot→fill→snapshot…). It is
  the same as field-bug #4 and now the top latency item.
  **Fix:** stop wholesale-replacing. **Merge** the ref table keyed by
  `BackendNodeId` — keep refs whose nodes still exist, only drop/add the deltas,
  invalidate fully only on navigation or explicit `snapshot`. Pair with **batch
  fill** (multiple `eXX=value` in one call) so a 4-field modal is 1 turn. (Note:
  Antigravity made `form_fill` accept `eXX`, but the agent uses `fill`; the
  invalidation is the real blocker.)

- **A-3 [P1] `getFullAXTree` timeouts + `find` refs not registered.**
  Partially addressed — the snapshot/query path got a bounded AX + DOM fallback
  (`captureAXSnapshotNodes`), but the **post-action delta path still uses raw
  `getFullAXTree`** (review A1), and `snapshot(find=...)` refs aren't always
  registered in the active ref map before `click`. **Fix:** add an explicit
  **`snapshot --interactive`** (DOM-query, clickable/typable elements only, never
  `getFullAXTree`) for heavy SPAs (Wellfound, Zoho); ensure `find` registers its
  returned refs; route the delta path through the bounded capture.

- **A-4a [P2] `form_inspect` misclassifies `<input type=file>` as `text`.**
  **VERIFIED real.** `form.go:72 kindOf` has no `file` branch → file inputs fall
  through to `"text"`. **Fix:** in the INPUT branch add
  `if (t === "file") return "file";`.

- **A-4b [P2] `upload` on a button wrapping a hidden `input[type=file]`.**
  Antigravity added `resolveNearbyFileInputNodeID` (review confirmed #6b) — agy
  may have tested an older build. **Action:** re-verify on Workday/Ashby/custom
  career sites; keep the nearby/descendant resolution.

- **A-4c [positive] `[href=...]` on link nodes works** — agy extracted all job
  URLs from a listing in one pass. (Antigravity's #5 fix, confirmed in the field.)

- **A-5 [P2] Ambiguous `text=` selectors ignore the active modal.** On Naukri,
  `click(text=Save)` hit the background bookmark button, not the Save inside the
  open chatbot `alert` modal — despite the "prefers open modals" claim. **Fix:**
  when a visible `[role=dialog|alertdialog]`, `dialog[open]`, or
  `[aria-modal=true]` is present, **resolve `text=`/`:has-text` inside the topmost
  modal first**, only falling back to the page when there's no match. (Scope the
  existing querySelector resolver at `actions.go:718` to the modal subtree first.)

## Quick wins I can do now
- **#5** href on link nodes (snapshot walk).
- **#6a** accept `eXX` refs in `form_fill`.
- **#6b** auto-resolve descendant `input[type=file]` on upload.
These three are self-contained and directly help the application flow.
