# Workorder: Domain-Aware Applicant Profile, Human-Written Answers & Smart Context Learning (`bxw`)

## Goal
Make `bxw` capable of searching and filling internship/job applications end-to-end using tiny local storage (`%LOCALAPPDATA%\bxw\`), while:
1. Using **domain-specific resumes, projects, and highlights** (e.g. `"ai"` vs `"swe"` vs `"backend"`).
2. Writing **natural, human-sounding answers** (no em-dashes `—`, no AI clichés, grounded strictly in real saved projects).
3. **Asking the user via `NEEDS_CONTEXT:`** when a question/field is unknown, and **saving the answer locally** so `bxw` remembers it for future applications.
4. **Never auto-submitting** without user approval (`CapFormSubmit` guardrail).

---

## Step 1: Local Domain-Aware Profile Store (`internal/applicant/`)

Create `internal/applicant/profile.go` + `internal/applicant/profile_test.go`:
1. **Storage:** `%LOCALAPPDATA%\bxw\applicant_profile.json` (via `osport.Current().DataRoot()`).
   - **Auto-import:** On `Load()`, if `bxw`'s `applicant_profile.json` doesn't exist yet, check if `../apply-karo/applicant_profile.json` (sibling under `LocalAppData`) exists and import it seamlessly so the user doesn't re-enter their details!
2. **Schema (compatible with `apply-karo`):**
   ```go
   type RolePitch struct {
       ResumePath string            `json:"resume_path,omitempty"`
       Skills     string            `json:"skills,omitempty"`
       Projects   []string          `json:"projects,omitempty"`
       Summary    string            `json:"summary,omitempty"`
       Custom     map[string]string `json:"custom_answers,omitempty"`
   }
   ```
   Include `Personal` (name, email, phone, city, country, location), `Links` (`resume_path`, `linkedin`, `github`, `portfolio`, `leetcode`), `Education` (university, degree, branch, grad_year, cgpa), `Preferences` (locations, min_stipend, availability, work_auth), `Custom map[string]string`, and `RolePitches map[string]RolePitch` (e.g. `"ai"`, `"swe"`, `"backend"`).
3. **Resume & Domain Resolution (`ResolveForDomain(domain string)`):**
   - If `RolePitches[domain]` has a non-empty `ResumePath`, prefer it; otherwise fall back to `Links.ResumePath`.
   - Validate any `resume_path` with `safety.ValidateUploadPath` before saving or uploading.

---

## Step 2: MCP Tools (`internal/app/mcp.go`)
Add two lightweight MCP tools to `bxw`:
1. `profile_get` (optional `domain` string, e.g. `"ai"`): returns the stored local profile (and resolved domain pitch/resume).
2. `profile_save` (partial JSON update for `personal`, `links`, `education`, `preferences`, `custom_answers`, or `role_pitches[domain]`): validates any `resume_path` via `safety.ValidateUploadPath` and persists to `applicant_profile.json`.

---

## Step 3: Human-Written Text & Application Protocol (`internal/daemon/agy_dispatch.go`)

When the user's goal involves applying / internships / jobs / forms / cover letters (e.g. keywords `intern`, `apply`, `application`, `job`, `cover letter`, `form`):
Append these rules to the `agy -p` prompt wrapper:
```text
APPLICATION & WRITING RULES:
1. Call profile_get first (with matching domain like "ai" if AI/ML role) to get real user details, projects, and resume_path.
2. NEVER fabricate experience, metrics, skills, or answers. If any required field or preference (location, stipend, availability, custom question) is missing, stop and output "NEEDS_CONTEXT: <question>".
3. When the user answers a new question, save it via profile_save (custom_answers or preferences) so you don't ask again.
4. HUMAN WRITING STYLE: Write short, direct, natural sentences like a real engineering student.
   - NEVER use em-dashes (—), en-dashes (–), excessive underscores, or bullet fluff.
   - NEVER use AI clichés: "delve", "leverage", "passionate about", "testament to", "cutting-edge", "thrilled to", "aligns seamlessly", "eager to contribute", "foster".
   - For AI roles, highlight only the AI projects/skills from role_pitches.ai and upload the AI resume_path.
5. FINAL SUBMIT GUARDRAIL: Fill the form and upload the resume, then STOP before clicking final Submit/Apply and output "GUARDRAIL: Form ready for your review at <URL>. Reply to confirm or click Show to submit."
```

---

## Step 4: Tests & Verification
1. `internal/applicant/profile_test.go`:
   - Save/load round-trip in temp `LOCALAPPDATA`.
   - `ResolveForDomain("ai")` returns AI-specific `resume_path` and projects, falling back to default `Links.ResumePath` when unset.
   - `profile_save` rejects sensitive `resume_path` (e.g. `.ssh/id_rsa`, `.env`) via `safety.ValidateUploadPath`.
2. Run:
   ```powershell
   go test -count=1 ./...
   $env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
   $env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
   go build -o bxw_new.exe .
   ```
