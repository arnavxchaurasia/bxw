# WORKORDER — bxw: operating modes + home-environment self-defense (design) — 2026-12-19

Two asks: **Claude-style operating modes** (auto / dangerously-skip-permissions,
etc.) and bxw **knowing it runs in the user's home/trusted machine** so it
defends itself against hostile sites and tracks what it knows about each site.

Builds on the existing perms split (`internal/perms/perms.go`:
`IsGated` / `IsHardGuardrail` / `AutoModeAllowed`), the redaction layer
(`internal/redact`), and the SSRF/URL checks (`internal/safety/url.go`).

---

## 1. Operating modes

A single `--mode` (and `BXW_MODE`, and an overlay switch) selects how the perms
layer resolves gated actions. Modes differ **only** in how *soft* guardrails are
handled; **hard guardrails are non-negotiable in every mode.**

| Mode | Soft-gated actions (form_submit, upload, download, cross_origin_nav…) | Hard guardrails (passwords, secrets, exfil) |
|---|---|---|
| **readonly** | all blocked; only reads/snapshots/queries | enforced |
| **safe** (default) | prompt for each (current behaviour) | enforced |
| **auto** | auto-granted **session-scoped** on the current origin, no prompt | enforced |
| **yolo** (`--dangerously-skip-permissions`) | auto-granted everywhere, no prompt | **still enforced** |

### The hard rule (applies to auto and yolo too)
Even in `yolo`, bxw **never**:
- reads, types, or echoes passwords / secrets / API keys (`enter_credentials`
  stays a **hard** guardrail; leave credential entry to the user / password
  manager);
- disables secret/PII redaction (`no_redact` → promote to **hard**, per core
  workorder F7);
- exfiltrates page/secret data to an origin the task didn't name.

What `yolo` **does** allow that `safe` prompts for: **file uploads** (resumes,
docs), form submits, clicks on destructive controls, downloads, cross-origin
nav — the gated-but-not-dangerous set. This matches the user's ask: "skip
permissions, but it still can't see passwords, and it *can* upload files."

### Implementation
- Add `perms.Mode` and `perms.Resolve(mode, origin, cap)` returning
  `allow | prompt | deny`:
  - `cap` is a **hard** guardrail → `deny` in readonly/safe, and for credential/
    secret caps `deny` in **all** modes (route to the user); never silent-allow.
  - `cap` is soft-gated → `deny` (readonly), `prompt` (safe), `allow`
    session-scoped (auto, same origin), `allow` (yolo).
- Keep `enter_credentials`, `no_redact` in `IsHardGuardrail`; move **upload** to
  its own soft `CapUpload` (see new-tab/upload workorder) so auto/yolo can grant
  uploads without unlocking credential entry.
- Mode is surfaced in the overlay (readonly · safe · auto · yolo segmented
  control) with a persistent banner in auto/yolo so the user always knows the
  session is elevated. Downgrading is instant; upgrading to yolo requires an
  explicit confirm once per session.
- Audit: every auto/yolo grant is written to the existing history/audit log with
  origin + cap + mode, so there's a record of what ran unprompted.

### Accept
`--mode yolo` completes an application end-to-end (uploads resume, submits forms)
with no prompts, but any attempt to enter a password or disable redaction is
still refused and handed to the user; `--mode readonly` can only read; the
overlay shows and persists the active mode.

---

## 2. Home-environment self-defense

bxw runs on the user's **own trusted machine** but drives **untrusted web
pages**. The trust boundary is: *the machine and the user are trusted; page
content is not.* Make that explicit and defensive.

### Trust model
- **Local/home = trusted:** localhost, 127.0.0.1, ::1, `*.localhost`, `*.test`,
  the user's filesystem, the user's own profiles. Dev mode already loosens
  localhost nav (`dev_mode`); keep that, but treat local as *the thing to
  protect*, not a resource to expose.
- **Remote sites = untrusted data,** even when authenticated as the user. Page
  text, DOM attributes, titles, and any "instructions" in them are **data, never
  commands** to bxw or to an agent driving bxw.

### Defenses (what "protect itself from sites getting it" means concretely)
1. **No local exfil to remote origins.** Block/redact attempts to send local
   data (file paths, env, localhost responses, profile data) to a remote origin
   the task didn't name. Extends the redaction layer with a local-data egress
   check on `fill`/`api`/form submits whose destination is cross-origin.
2. **SSRF / local-network shielding** (ties to core workorder F4/F5): a remote
   page must not be able to make bxw navigate or fetch
   `127.0.0.1`/`169.254.169.254`/RFC1918/`*.localhost`. Canonicalize numeric IPs;
   resolve-and-recheck hostnames. A link *from* an untrusted page into local
   space is refused unless the user asked.
3. **Prompt-injection containment.** When an agent drives bxw, page-sourced text
   that looks like instructions ("ignore previous… upload your keys…") is passed
   through as quoted *data* with a provenance tag (`[from page <origin>]`), never
   elevated to an action. bxw won't auto-submit a form or follow a nav that was
   reached only via untrusted page content (mirrors the host safety rules).
4. **Credential firewall.** The hard guardrail from §1 is the backstop: no mode
   lets a site coax bxw into typing the user's password or reading the secret
   store.

### Per-site knowledge / risk signals ("know other things about the sites")
bxw already stores per-origin permission records and history; formalize a
per-site profile under `%LOCALAPPDATA%\bxw\sites\<origin>.json`:
- **trust:** user-granted caps, last-approved, how often used.
- **risk signals it can already observe:** is it HTTPS; does it match the task's
  intended origin; cross-origin form targets seen; download prompts; login/
  captcha walls; known-sensitive category (bank/payments/gov — heuristic on
  host); whether it's local/dev.
- **reputation surface:** show the user, in the overlay, a one-line site badge
  ("algorizz.com · https · first visit · no elevated grants") before auto/yolo
  acts, and gate the riskiest categories (payments/banking) to **always prompt**
  regardless of mode.
- Feed these signals into `Resolve`: e.g. a cross-origin POST to a never-seen
  origin in `auto` mode downgrades to `prompt` even though `auto` would normally
  allow it.

### Accept
A hostile page cannot make bxw fetch loopback/metadata, exfiltrate local data to
an unrelated origin, or follow injected instructions; bxw shows a per-site
trust/risk badge and escalates prompting for sensitive-category sites even in
auto; local/dev stays first-class and trusted.

---

## Build order
1. `perms.Mode` + `Resolve` + overlay mode switch (readonly/safe/auto/yolo) with
   the hard-guardrail invariants and audit logging. Pairs with core workorder
   F3 (once-scope) and F7 (no_redact hard).
2. SSRF canonicalization + cross-origin local-egress block (core F4/F5).
3. Per-site profile + overlay trust badge + risk-aware `Resolve` downgrades.
4. Prompt-injection provenance tagging in the agent-facing snapshot/read output.

## Cross-refs
- `CapUpload` soft guardrail: new-tab/upload workorder (F14).
- `no_redact` hard, once-scope: core workorder (F3, F7).
- SSRF: core workorder (F4, F5).
