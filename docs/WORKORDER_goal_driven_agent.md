# WORKORDER — Goal-Driven Agent ("bxw like Claude Code")

Status: OPEN · Owner: agy · Target: `bxw do "<goal>"` end-to-end
Audience: the agy agent implementing against the bxw Go codebase.

---

## 0. Intent (read first)

Today bxw is a **tool belt**: the caller must snapshot, read refs, fill, re-snapshot, verify — by hand. We want bxw to be an **agent**: give it a goal, it understands the page *and* the goal, breaks the goal into subgoals, does them, asks when it genuinely can't decide, verifies its own work, and reports. It runs in two modes:

- **interactive** — stops and asks on anything ambiguous or risky (default).
- **auto** — broad rights to act without asking, but **hard guardrails still hold** (never submits/pays/enters credentials/solves captcha without an explicit human OK).

The scaffold already exists in `internal/orchestrator` (Planner → Dispatcher → Verifier → Guardrails) and `internal/perms` (capability tiers). This work order **extends those**, it does not add a parallel stack. Do not build a second planner, a second permission store, or a second form filler.

### Motivating failures (must all pass after this work order)

1. **Ref drift** — filling a Degree field put `2023` into it because positional refs renumbered after a dropdown opened. (`internal/daemon/snapshot.go` assigns `eN` by traversal index; the role+name re-resolution in `session.go:selector` bails on empty-named inputs.)
2. **Phantom diffs** — opening a dropdown reported `~88 elements changed`. (`internal/daemon/diff.go` and `internal/daemon/semantic.go:ComputeDelta` key the delta by positional ref, so one insertion renumbers everything after it.)
3. **Combobox ignored** — `fill` typed into Zoho/Keka `role=combobox` widgets instead of opening and picking an option. (`internal/daemon/actions.go:fieldKindJS` has no combobox case; falls through to `"text"`.)
4. **"All done" over blank/wrong fields** — text `fill` never reads its own write back (picker/select do; text doesn't), so the agent reports success without verifying.
5. **Ignored user input** — the user had typed a **salutation**; the agent overwrote/ignored it. The agent must read existing field state first and **preserve values the human already set**, and capture them into the profile.
6. **Single-layer collapse on long tasks** — "apply to 15 firms" applies to **one**, then stops and asks "should I do the next?", and loops that forever. One flat LLM context tries to hold the whole goal + every page + every field for 15 jobs, drifts by job 2, and hands control back after each item instead of iterating. The fix is **layered agents** (a lead that owns the worklist and spawns a fresh sub-agent per item) plus **long-horizon execution** (a durable ledger, auto-continue, batched questions). See §8 and §9.
7. **Cross-origin iframe forms can't be filled** — Bosch/SmartRecruiters renders the whole application form inside an `about:blank` **cross-origin iframe**. The AX snapshot *sees* the fields (CDP crosses frames), so `fill eN` looks like it should work — but `fillOne` tags the node then runs `document.querySelector('[data-bxw-ref=…]')` in the **top** frame, which never finds an element in the child frame, and the parent can't script a cross-origin child either. Result: "no element matches eN" on fields the snapshot clearly listed. The fix is **frame-aware action execution** (§12): act on the node in the frame that owns it.
8. **Editable/free-text comboboxes and weak label resolution on Zoho** — Zoho City/State are *editable* autocompletes (type-your-own), but `form fill`'s combobox path only selects from a fixed option list, so it returned `mismatch` even though the value was typed into the box. And `form inspect` on Zoho returned internal field IDs (`rec-form_228…`) instead of visible labels, so label-based mapping failed and we had to fall back to positional refs. Both are fixed by a per-ATS playbook + an editable-combobox mode (§11).

---

## 1. Foundation fixes (P-series) — grounding must be trustworthy before autonomy

These are prerequisites. An agent built on drifting refs and lying diffs will fail unpredictably in auto mode. Ship P1–P5 before the agent loop in §2.

### P1 — Stable element refs
**File:** `internal/daemon/snapshot.go`, `internal/daemon/session.go`
**Problem:** refs are positional (`ref := fmt.Sprintf("e%d", refOffset+len(out)+1)`); any DOM insert/remove renumbers all later refs. The descriptor fallback (`findRefByDescriptor`) only matches role+**name** and returns false on empty name — exactly the case for bare form inputs.
**Fix:**
- Give every snapshotted element a **stable identity** independent of position. Compute an identity key = `role + accessibleName + nearestLabeledAncestorName + indexAmongRoleSiblingsUnderThatAncestor`. Store it in `RefDescriptor` alongside role/name.
- In `selector()` descriptor fallback, match on the full identity key, not just role+name, so nameless inputs re-resolve.
- Persist the `data-bxw-ref` tag across snapshots when the identity key is unchanged, so an `eN` keeps pointing at the same logical element even when the tree renumbers.
**Acceptance:** after inserting N nodes above a tracked input, `fill eK "x"` still writes to the original input (test: open a dropdown between two textboxes, then fill the second by its pre-dropdown ref → value lands in the right box).

### P2 — Identity-aligned diff
**File:** `internal/daemon/diff.go` (`DiffSnapshots`), `internal/daemon/semantic.go` (`ComputeDelta`)
**Problem:** both key by `n.Ref`; an insertion cascades into dozens of phantom `~changed` rows → misleading + token-heavy.
**Fix:** align baseline↔current by the P1 identity key (or LCS over `role|name|value|depth`) before computing +/-/~. A single inserted node must read as `+1`, not `~80`.
**Acceptance:** opening a listbox of 60 options on a stable form reports `+60 elements`, zero `~` on the untouched fields. Token budget of a post-fill delta on a 150-field form stays under ~15 lines in the common case.

### P3 — Combobox / listbox / token-input support in `fill`
**File:** `internal/daemon/actions.go` (`fieldKindJS`, `fillOne`)
**Problem:** only `SELECT`, native input pickers, checkbox/radio, else `"text"`. ARIA comboboxes are typed into, not selected.
**Fix:** add field kinds:
- `combobox` — `role=combobox` or `aria-haspopup=listbox` or has a sibling `[role=listbox]`. Behavior: focus → open → find `[role=option]` whose text == value (case-insensitive, trimmed; then prefix; then substring) → click → verify via `aria-activedescendant` / displayed value. Typeahead fallback: type value, wait for filtered options, pick the top exact/prefix match.
- `tokeninput` — multiselect "add skill" style (`role=listbox` with removable chips, or `aria-multiselectable`). Behavior: type → Enter (or click matching option) → verify a chip with that text now exists. Support repeated values.
**Acceptance:** `fill` sets Zoho City/State and Keka country-code and Month/Year in one call each; `fill` on the skills box produces a chip without a manual Enter. Table-driven tests with captured Zoho + Keka DOM fixtures in `testdata/`.

### P4 — Readback verification on every `fill`
**File:** `internal/daemon/actions.go` (`fillOne`)
**Problem:** text branch doesn't verify; agent reports done over blanks.
**Fix:** every `fillOne` returns a structured per-field result: `{ref, label, requested, actual, status}` where status ∈ `filled | noop | mismatch | not_found`. `mismatch`/`not_found` are errors the agent must handle, not swallow. Combobox/token verify by the P3 checks above.
**Acceptance:** filling a `[required]` field that silently rejects the value returns `mismatch`, and the agent does not emit `RESULT`/done until all required fields are `filled`.

### P5 — `bxw form` command (the primitive agy calls)
**File:** new `internal/daemon/form.go`, wire into CLI + MCP.
**Problem:** the agent improvises form-fill with single `fill` calls → "everything in one box."
**Fix:** add two subcommands:
- `bxw form inspect <tab>` → returns a **form model**: every field as `{ref, label, kind, required, current_value, options?}`. `label` resolved from `<label for>` → `aria-label`/`aria-labelledby` → `placeholder` → nearest preceding text. `current_value` captures what's already there (see §3, salutation).
- `bxw form fill <tab> --data <json>` where data is `{ "<label-or-ref>": "<value>" }`. Server-side: fuzzy-map each key to a field, fill each by its **own** selector (handling combobox/token via P3), skip fields the human already filled unless `--overwrite`, and return a **per-field report** (`filled | skipped(user_value) | mismatch | unmapped`). No between-field snapshots, no refs exposed to the caller.
**Acceptance:** one `form fill` call fills the entire Bharat/Keka form (minus captcha/submit) with a per-field report; re-running without `--overwrite` reports every field `skipped(user_value)` and changes nothing.

---

## 2. The agent loop (goal → subgoals → act → verify → report)

Extend `internal/orchestrator`. The types already fit: `Plan{NeedsContext, Steps[]Subtask{Worker, Goal, DoneCriteria}}`, `PausedExecution`, worker roles `navigator|form_filler|extractor|auth_gate`.

### 2.1 Goal intake
**New CLI:** `bxw do "<goal>" [--auto] [--max-steps N]`
Pipeline: `LiveState` → `BuildPlan` (planner.go) → execute waves (dispatcher.go) → verify (verifier.go) → report. Persist `PausedExecution` to disk so a reply resumes exactly where it paused (the struct already supports `NextWave`/`StepState`/`ContextReplies`).

### 2.2 Perception: understand the page AND the goal
Before planning actions on a page, each worker must ground on **both**:
- **Page model** — call `form inspect` (P5) for forms; for non-forms use the salience-ranked snapshot. Know: what kind of page, what fields/actions exist, what's required, what's already filled.
- **Goal model** — decompose the user goal into `Subtask`s with concrete `DoneCriteria` (a URL or DOM condition that is machine-checkable). "Fill the application" → subtasks: `inspect form` → `map profile→fields` → `fill basic info` → `fill education` → `fill experience` → `attach resume` → `verify required complete` → `STOP before submit`.
- **Reconciliation** — the planner must cross-check goal vs page: if the goal asks for a field the page doesn't have, or the page requires a field the goal/profile can't supply, that's a `NEEDS_CONTEXT`, not a guess.

### 2.3 Subgoal execution with per-step verification
`verifier.go` already gates on `NEEDS_CONTEXT`/`GUARDRAIL`. Extend so each subtask's `DoneCriteria` is **checked after the step runs** (DOM/URL assertion via the existing `assert` machinery). A subtask is not `done` until its criteria verify. On failure: retry once with the observed state, then escalate to `NEEDS_CONTEXT` or `GUARDRAIL`. **Never mark done unverified** (this is the "all done over blanks" fix at the loop level, complementing P4).

### 2.4 Clarification — ask like Claude
When info is missing or ambiguous, stop and ask a **specific, answerable** question, then learn the answer:
- Emit `NEEDS_CONTEXT: <question>` (already parsed in `dispatcher.go`/`verifier.go`). Upgrade the payload to structured JSON: `{question, field, options?[], why}` so a UI can render buttons and the answer is unambiguous.
- On reply, `profile_save` the answer (custom_answers/preferences) so the same question is never asked twice — the application prompt in `agy_dispatch.go` already instructs this; enforce it.
- Batch independent questions into one prompt instead of asking serially.
**Examples that must trigger a question, not a guess:** current/expected salary, notice period, which location when resume and job city differ, any custom application question, which of several matching jobs.

---

## 3. Respect and capture human-entered state (the salutation fix)

Hard rule across workers and `form fill`:
1. **Read before write.** `form inspect` captures `current_value` for every field. A field the human already set (non-empty, not a browser-autofill artifact) is **authoritative**.
2. **Never overwrite** a human value unless the user explicitly said to, or passed `--overwrite`. Report it as `skipped(user_value)`.
3. **Capture it.** When a human-set value maps to a known profile key (salutation, phone, location…), write it back to the profile via `profile_save` so future runs reuse it. The salutation the user typed should (a) be left intact and (b) be learned.
4. **Distinguish real input from autofill garbage.** Browser autofill put a LinkedIn URL in a First Name box. Heuristic: a value that fails the field's expected shape (email box without `@`, name box containing a URL, phone box with letters) is suspect → flag/clear, don't treat as authoritative. Don't silently trust; surface `suspect_value` in the report.

---

## 4. Autonomy modes + guardrails (interactive vs auto, with an "Auto" affordance)

Build on `internal/perms` (capabilities `form_submit`, `purchase`, `delete`, `download`, `enter_credentials`, `cross_origin_nav`, `eval`, `raw_cdp`; states `granted|denied|prompt`; scopes `once|session|always`). Do **not** invent a new permission store.

### 4.1 Two tiers of guardrail
- **Soft guardrails (mode-governed).** Things auto mode may do without asking but interactive mode asks about: non-destructive navigation, filling non-sensitive fields, opening tabs, clicking non-risky controls, same-origin actions. In `--auto`, these proceed; in interactive, they prompt (or auto-grant per existing `perms`).
- **Hard guardrails (always, even in auto).** These **always** require an explicit human OK regardless of mode: `form_submit` (final Submit/Apply/Send/Pay/Post), `purchase`, `enter_credentials`, `delete`/destructive, solving a **captcha** (never — bxw must refuse and ask the human), accepting terms/consent, creating accounts, cross-origin navigation to a sensitive origin. Auto mode has **many rights but not these**.

### 4.2 The "Auto" affordance
When execution hits a guardrail:
- **interactive:** pause → `GUARDRAIL: <reason>` + an "Auto" option. Choosing Auto grants a **scoped** elevation (origin + capability + scope `once|session`) via `perms.Grant`, then resumes — but **hard guardrails are never auto-grantable**; for those, "Auto" still routes to a human confirm, it just remembers the choice for the session where policy allows.
- **auto:** soft guardrails are pre-granted by the mode; hard guardrails still pause with `GUARDRAIL:` and wait for the human (the agent fills everything, uploads the resume, then stops before Submit — exactly the existing `FINAL SUBMIT GUARDRAIL` rule in `agy_dispatch.go`, now enforced by `perms`, not just prompt text).
- Every elevation is recorded (origin, capability, scope, ttl) and visible via `bxw perms list`; `--auto` never escalates a capability to `always` on its own.

### 4.3 Policy, concretely
| Action | interactive | auto | hard guardrail? |
|---|---|---|---|
| navigate same-origin | allow | allow | no |
| fill non-sensitive field | allow | allow | no |
| cross-origin nav | ask | ask (scoped Auto ok) | sensitive origins: yes |
| download | ask | scoped Auto ok | no |
| enter credentials / password | **refuse → human** | **refuse → human** | **yes** |
| captcha | **refuse → human** | **refuse → human** | **yes** |
| final submit / apply / send / pay / post | **ask** | **pause → human** | **yes** |
| accept terms / consent | ask | pause → human | yes |
| delete / destructive | ask | pause → human | yes |

---

## 5. Token discipline (keep it cheap)

- Snapshots are already lean (a11y tree, names clipped to 80, `[+N more]` elision, region memoization) — keep that.
- The big wins are **P2** (kill phantom diffs) and **P5** (`form fill` = one call instead of N snapshot/fill/verify round-trips).
- Workers should prefer `query`/`form inspect` (targeted) over full `snapshot` between steps. Only full-snapshot on page replacement or when identity re-resolution fails.
- Per-action output is a **semantic one-liner** (`semantic.go`), not a raw diff, unless `--verbose`. After P2 the one-liner is accurate.

---

## 6. Deliverables & order

1. **P1 stable refs** → `snapshot.go`, `session.go` (+ tests).
2. **P2 identity diff** → `diff.go`, `semantic.go` (+ tests: insertion = `+N`, no phantom `~`).
3. **P3 combobox/token fill** → `actions.go` (+ Zoho/Keka DOM fixtures in `testdata/`).
4. **P4 readback** → `actions.go` structured per-field result.
5. **P5 `bxw form inspect` / `bxw form fill`** → new `form.go`, CLI + MCP wiring.
6. **§3 read-before-write / preserve + capture user values** → in `form.go` + profile save.
7. **§2 agent loop**: `bxw do`, per-subtask `DoneCriteria` verification in `verifier.go`, structured `NEEDS_CONTEXT`.
8. **§4 modes + guardrails**: `--auto`, soft/hard tier in `perms`, "Auto" scoped-elevation affordance, enforce final-submit guardrail via `perms` not prompt text.
9. **§8 layered sub-agents**: extend the `internal/orchestrator` dispatcher with `RunSubAgent` + bounded fan-out; the lead holds only the ledger, each item runs in its own context.
10. **§9 long-horizon execution**: durable batch ledger, auto-continue between items, batched questions, `bxw do --resume`.
11. **§11 ATS playbooks + editable comboboxes**: `data/ats_playbooks.json` + `ats_playbook.go`; editable-combobox mode and label-resolution hardening in `actions.go`/`form.go` (Zoho City/State fix, real Zoho labels).
12. **§12 cross-frame/iframe execution**: frame-aware ref resolution + `Runtime.callFunctionOn` on the node's objectId; per-frame `form inspect`/`form fill` (unblocks SmartRecruiters/Bosch).
13. **§13 semantic caching / token reduction**: already implemented — verify only, nothing to build.

Each item ships with tests and does not regress the existing `internal/daemon` and `internal/orchestrator` suites.

## 7. Acceptance scenario (the whole thing, end to end)

`bxw do "apply to the Blitz SDET-1 job at <url> using my profile" --auto`:
1. Plans: inspect → map → fill basic/edu/exp → attach resume → verify → stop.
2. Fills every field including comboboxes in single `form fill` calls; leaves the salutation the user pre-set and captures it to profile.
3. Stops with `NEEDS_CONTEXT` for current/expected salary and (because resume city ≠ job city) location — one batched question.
4. After the reply, finishes, uploads the resume, verifies all `[required]` fields are `filled`.
5. Hits the **hard guardrail** at Submit + captcha: fills everything, then `GUARDRAIL: Form ready for review at <url>. Captcha + Submit are yours.` — and does **not** submit or attempt the captcha, in auto mode included.

---

## 8. Layered agents (why single-layer fails, and the fix)

**The problem with one layer.** A single LLM context driving the whole goal accumulates every snapshot, every diff, every field for every page. By the second page it has lost the thread, mixes up which firm it's on, and burns the context window. "Apply to 15 firms" is impossible to hold in one head. This is not a prompt-tuning issue — it is a **context architecture** issue.

**The fix: three layers, each with its own context, like Claude Code's main loop + Task subagents.**

- **Layer 0 — Lead (orchestrator).** Owns the top goal and the **worklist/ledger** only. Its context is tiny and durable: the list of items and each item's status + one-line result. It does **not** hold page detail, snapshots, or field values. It decides what to spawn next, batches cross-item questions, enforces guardrail policy, and writes the final report. This is `internal/orchestrator` elevated from "run a plan" to "own a batch."

- **Layer 1 — Item agents (spawned sub-agents).** One **fresh context per item/subgoal**. Each gets a narrow brief ("apply to firm X at `<url>` with profile domain `ai`") and runs the full §2 goal loop for that one item. All its page churn — snapshots, diffs, retries — stays **inside its own context** and never pollutes the lead or its siblings. It returns one **compact structured result**: `{item, status: applied|ready_for_review|blocked|needs_context|failed, question?, reason?, url}`. This is the Claude Code "Task tool" pattern: delegate, get back a summary, not the transcript.

- **Layer 2 — Workers / primitives.** The existing `form_filler | navigator | extractor | auth_gate` workers, now backed by P1–P5 and `bxw form`. Item agents call these; they don't re-implement filling.

**Implementation.** The scaffold is already shaped for this — `Hooks.RunWorker`, `Subtask`, `ParallelGroup`, and the wave dispatcher in `dispatcher.go`. Extend it:
- Add `Hooks.RunSubAgent(ctx, brief) → ItemResult` that runs a **complete sub-loop** (plan→act→verify→report) in an isolated context, not a single worker turn.
- The lead dispatches sub-agents; it never inlines their steps. A sub-agent's internal snapshots/diffs are summarized to its `ItemResult` before returning — the lead sees the summary only.
- **Bounded fan-out.** Independent items (15 firms are independent) run `K` at a time (`--concurrency K`, default small, e.g. 3) via the existing `ParallelGroup` mechanism. A failure or block in one sub-agent **never aborts the batch** — it's recorded and the rest continue.
- **Isolation.** Each sub-agent gets its own tab(s); the lead holds no tab state. One sub-agent crashing or hitting a login wall is a per-item `blocked`, not a batch failure.

**Design principle — externalize state so even a shortcut-taking model succeeds.** A cheaper or "lazy" model (your "hydrogen" point) completes long tasks when the scaffold does the remembering: the **ledger** holds progress (not the model's memory), each sub-agent gets a **narrow brief** (not the whole goal), and every step is **verified by `DoneCriteria`** (not by the model's say-so). The model never has to hold 15 jobs in its head — it holds one item at a time and the scaffold tracks the rest. Build the scaffold so the weakest acceptable model still finishes the batch.

---

## 9. Long-horizon execution (finish the batch, don't stop-and-ask every item)

The "applies to 1, then asks, then loops" bug is the lead returning control to the human after each item instead of iterating. Fix it structurally.

### 9.1 Durable batch ledger
Persist the worklist to disk (sibling of `PausedExecution`): `BatchLedger{ Goal, Items[]{id, url/target, status, result, question?}, Cursor }` with `status ∈ pending | in_progress | done | ready_for_review | blocked | failed`. Survives restarts and crashes. The lead's entire working memory is this file.

### 9.2 Auto-continue (the core fix)
In `--auto` (or an explicit `--batch`), after an item reaches a terminal state the lead **immediately starts the next pending item**. It **never** emits "should I do the next one?" between items. Control returns to the human only:
- at **batch end** (all items terminal), with an aggregate report, or
- for a **batched blocker** (see 9.3), or
- on a **hard guardrail that is genuinely global** (e.g., no profile/resume at all).

A per-item hard guardrail (final Submit, captcha, a login wall on one site) does **not** stop the batch: that item is marked `ready_for_review` / `blocked`, and the loop moves on. Interactive mode may still confirm per item, but even then it asks "continue with the remaining 14?" **once**, not after every single one.

### 9.3 Batch questions once, not per item
Independent items usually share answers (salary, notice period, work-authorization, cover-letter tone). The lead:
1. Has each sub-agent report its `needs_context` questions instead of blocking alone.
2. **Deduplicates** questions across items (same question text/field → ask once).
3. Asks the shared set **up front or in one batched prompt**, saves answers to the profile, then runs all items without re-asking.
Only truly item-specific questions (a firm's custom essay) pause that one item as `needs_context` while the rest proceed.

### 9.4 Checkpoint, resume, report
- **Resume:** `bxw do --resume` (or `--resume <ledger-id>`) picks up all `pending`/`in_progress` items; already-`done` items are skipped.
- **Live progress:** the lead maintains a running tally — `done X / ready-for-review Y / blocked Z / failed W / pending N` — surfaced as a one-line status, not a turn-by-turn prompt.
- **Final report:** a table of every item with status, URL, and for `ready_for_review` the review link, for `blocked`/`failed` the reason. This is the deliverable, not a stream of "done, next?" messages.

### 9.5 Guardrails still hold across the batch
Auto-continue expands *soft* rights only. Every item still stops at its own **hard guardrail** (§4): the batch fills and prepares 15 applications and leaves 15 "ready for review — Submit + captcha are yours" — it does **not** submit 15 forms autonomously. Scoped `perms` elevations from the "Auto" affordance may apply `session`-wide so the human isn't re-prompted for the same soft capability on every firm.

---

## 10. Acceptance scenario — "apply to 15 firms"

`bxw do "apply to these 15 jobs using my profile: <15 urls>" --auto --concurrency 3`:
1. **Lead** builds a `BatchLedger` with 15 pending items. Its context holds the list, nothing else.
2. It up-front detects that salary, notice period, and location are shared `needs_context` across all items and asks **once** (batched); saves answers to profile.
3. It fans out **3 sub-agents at a time**, each a fresh context running the full §2 loop for one firm (inspect → map → fill incl. comboboxes → attach resume → verify required). Sub-agent page churn never reaches the lead.
4. Firm 4 has a login wall → that sub-agent returns `blocked (login required)`; the batch **keeps going**. Firm 9 has a custom essay with no profile answer → `needs_context` for that item only; the rest continue.
5. **No "should I do the next?" ever appears.** The lead loops the ledger to completion on its own.
6. Final report: `12 ready for review, 1 blocked (login), 1 needs_context (essay), 1 failed (page error)`, each with its URL/review link/reason. Every "ready" form is filled with resume attached, **stopped before Submit + captcha** per §4 — zero autonomous submissions.

---

## 11. Per-ATS playbooks + editable comboboxes (so the agent knows how to approach Zoho, Keka, SmartRecruiters…)

A generic filler keeps re-discovering each ATS's quirks and getting them wrong. Give the agent **site playbooks**: small declarative recipes, keyed by host, that encode how each applicant-tracking system behaves. The agent loads the matching playbook before touching a form.

### 11.1 Playbook registry
**New file:** `data/ats_playbooks.json` + `internal/daemon/ats_playbook.go` (loader + host match).
Each entry: `{ host_match, reveal_steps, field_hints, combobox_mode, resume_input, submit_selector, notes }`. Shipped entries (seed with what we learned):

- **Zoho Recruit** (`*.zohorecruit.in`, `*.zohorecruit.com`):
  - `reveal_steps`: click **"I'm interested"** (or "Apply") to expand the Basic Info form; it is not present until then.
  - `field_hints`: labels are **not** on the inputs — `form inspect` falls back to `rec-form_<id>` names. Resolve the human label from the **sibling `<label>`/preceding text node** of the field's row container (§11.3). Field order is stable: Salutation(combobox), First, Last, Email, CountryCode(combobox), Mobile, Street, City(editable combobox), State(editable combobox), Zip(editable combobox), Country, Current Job Title(picklist), Skills(token), LinkedIn, Facebook, X, then tabular **Educational Details** / **Experience Details** behind **"Add"** buttons, then Captcha.
  - `combobox_mode`: City/State/Zip are **editable** (free text) → use editable mode (§11.2). Salutation/Country-code are **select-from-list**.
  - `resume_input`: `input[name$="_file"]` (the second one; the first is Photo).
  - `notes`: Education/Experience rows require either an end date or the **"Currently pursuing" / "I currently work here"** checkbox, else a "To Year cannot be empty" validation blocks submit. Month/Year are custom listbox comboboxes (open → click option).
- **Keka** (`*.keka.com`):
  - `reveal_steps`: click **"Apply for this job"** → navigates to `/careers/applyjob/<id>`.
  - `field_hints`: **real labels present** (`form inspect` works well). Uploading the resume **auto-fills** name/email/phone and injects Experience/Education rows — so **re-inspect after upload**; field indices shift (§3 already says read-before-write, make it reflexive here).
  - `combobox_mode`: country code is a native `<select>` (match by `+91`). Current/Expected Salary + Available-To-Join are required text.
  - `resume_input`: `input[type=file]` (first).
- **SmartRecruiters** (`jobs.smartrecruiters.com`): form is in a **cross-origin iframe** → requires §12. `reveal_steps`: the "Easy Apply" form renders in the frame; drive it frame-aware. Fields: First, Last, Email, Confirm Email, City(combobox), CountryCode(prefilled), Phone, LinkedIn, Resume, Message to Hiring Team.
- Extend with **Greenhouse** (`boards.greenhouse.io`), **Lever** (`jobs.lever.co`), **Workday** as encountered.

The agent matches the host, applies `reveal_steps` before inspecting, uses `field_hints` to map, and respects `submit_selector` only as the **hard-guardrail** target it must stop before (§4). Playbooks are data, not code — adding an ATS is a JSON edit.

### 11.2 Editable-combobox mode (the City/State fix)
**File:** `internal/daemon/actions.go` (combobox branch).
Today the `combobox` kind only *selects an existing option* and returns `mismatch` when none matches — even though the value was typed into the box (confirmed: Zoho City showed `actual:"Kanpur"` yet status `mismatch`). Add an **editable** sub-mode: a combobox is editable when it has an inner text input, `aria-autocomplete` in {`list`,`both`}, or the playbook says so. Behavior: focus → type the value → if a matching suggestion appears within the wait, click it; **otherwise accept the typed value** (blur to commit). Verification **passes** when the committed text equals the requested value — do not require a listbox option. Only truly closed comboboxes (no inner input, `aria-autocomplete=none`) keep the strict option-match + `mismatch`.

### 11.3 Label resolution hardening
**File:** `internal/daemon/form.go` (`formInspectJS` label resolution).
When `<label for>` / `aria-label` / `aria-labelledby` / `placeholder` are all absent, do **not** fall back to the control's `name`/`id` (that yields `rec-form_…`). Instead walk up to the field's row/group container and take the nearest **visible text node / `<label>`** that precedes the control. Only use the raw `name` as a last resort, and mark `label_source` in the model so the agent knows the label is weak and should prefer positional/playbook mapping.

**Acceptance:** `form inspect` on a Zoho form returns human labels ("First Name", "City", "Skills"), not `rec-form_*`; `form fill` sets Zoho City and State to free-text values with status `filled` (not `mismatch`); re-inspecting Keka after a resume upload returns the shifted-but-correct field set.

---

## 12. Cross-frame / iframe execution (the Bosch fix — and yes, snapshot already saw it)

**Why it failed and why snapshot is the clue.** The AX snapshot already enumerated the Bosch fields because `Accessibility.getFullAXTree` crosses frames and every node carries a frame-agnostic `BackendNodeID`. So the information was there — the bug is purely in the **action** path: `fillOne` resolves the ref, tags the node with `data-bxw-ref`, then runs the fill/kind JS as `document.querySelector('[data-bxw-ref=…]')` in the **top frame's** execution context. For a node inside a child frame that `querySelector` returns null → "no element matches". A cross-origin child also can't be reached from the parent via `contentDocument`. The data crossed frames; the action didn't.

**The fix — act in the node's own frame.**
**Files:** `internal/daemon/session.go` (`selector`/`tagBackend`), `internal/daemon/actions.go` (every `sess.eval` that targets an element).
1. When resolving a ref, get the node's **frame** too: `DOM.resolveNode{backendNodeId}` returns a `RemoteObject` bound to its frame's execution context; keep its `objectId` (and the `frameId`).
2. Execute element actions with **`Runtime.callFunctionOn{objectId, functionDeclaration}`** using `this` as the element — not `document.querySelector` in the top frame. `callFunctionOn` runs in whatever frame owns the object, so fill/click/readback work in the child frame transparently. This replaces the "tag + top-frame querySelector" dance for ref-based actions (CSS-selector actions still run in the frame the user names, default top).
3. `form inspect` must enumerate fields **per frame**: iterate `Page.getFrameTree`, run `formInspectJS` in each frame's context (via an isolated world / `Runtime.evaluate` with the frame's `contextId`), and merge, tagging each field with its `frameId`. Then `form fill` dispatches each field to its frame.
4. Guardrails unchanged, but **cross-origin frame navigation/submit** stays a hard guardrail (§4): filling a third-party iframe is fine; submitting it is still the human's click.

**Acceptance:** `form inspect` on the Bosch SmartRecruiters page returns the First/Last/Email/Phone/City/LinkedIn/Message fields (not 0); `form fill` sets them with per-field `filled`; the resume uploads into the iframe's file input; the agent stops before the iframe's **Next/Submit**. A regression test drives a local page with a same-origin and a cross-origin `about:blank` iframe and asserts fields in both are fillable.

---

## 13. Token reduction / semantic caching — STATUS: already implemented (verify, don't rebuild)

This is done in the codebase; this section records it so it isn't re-specced:
- **Semantic plan cache** — `internal/promptcache/cache.go`: `NormalizeGoal`, `Similarity` (word-Jaccard + trigram-cosine, i.e. fuzzy/semantic, not exact), `Lookup(goal, origin)`; a *similar* goal reuses a cached plan instead of re-running the planner. `isMutatingOrLongTask` and `isExpired` gate what's cached.
- **Token-budgeted snapshots** — `internal/daemon/salience.go`: `NodeSalienceTier` + `BudgetSnapshot` elide low-salience nodes under a budget, with `[+N more — snapshot --ref eK]` expansion.
- **Region memoization** — `internal/daemon/region.go`: `MemoizeRegions` replaces unchanged landmark regions with `unchanged (cache …)` placeholders across snapshots.
- **Semantic action deltas** — `internal/daemon/semantic.go`: `ClassifyDelta` emits a one-line summary instead of a full diff (and, post-P2, an accurate one).
- **Episodic recall / close-out distillation** — `internal/daemon/recall.go`.

**Action:** none to build. The only caching-adjacent fix owed is **P2** (identity-aligned diff), so the semantic delta is accurate rather than phantom-inflated — already specified in §1 and now tested (`TestP2InsertionDoesNotCausePhantomDiff`).
7. `bxw do --resume` after the user logs into firm 4 and answers firm 9 picks up exactly those two, leaving the 12 done.
