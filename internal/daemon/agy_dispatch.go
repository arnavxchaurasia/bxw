package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bxw/internal/applicant"
	"bxw/internal/contextmgr"
	"bxw/internal/history"
	"bxw/internal/orchestrator"
	"bxw/internal/osport"
	"bxw/internal/perms"
	"bxw/internal/promptcache"
	"bxw/internal/safety"
)

type agyPromptPart struct {
	Text string `json:"text"`
}

type agyCreateConvReq struct {
	ProjectID string          `json:"projectId,omitempty"`
	Title     string          `json:"title"`
	Model     string          `json:"model"`
	Tags      []string        `json:"tags"`
	Prompt    []agyPromptPart `json:"prompt"`
}

var (
	findAgyCLIFn  = findAgyCLI
	buildPlanFn   = orchestrator.BuildPlan
	executePlanFn = orchestrator.ExecutePlan

	convMu         sync.Mutex
	activeConvID   string
	pausedPlan     *orchestrator.PausedExecution
	pendingGoal    string
	activeCancel   context.CancelFunc
	dispatchActive bool
	activeDaemon   *Daemon
)

func isDispatchActive() bool {
	convMu.Lock()
	active := dispatchActive
	convMu.Unlock()
	return active
}

func findAgyCLI() string {
	if lp, err := exec.LookPath("agy"); err == nil && lp != "" {
		return lp
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		cand := filepath.Join(local, "agy", "bin", "agy.exe")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func currentActiveOrigin() string {
	if sc, err := contextmgr.LoadSession("default"); err == nil && sc.URL != "" {
		if orig := perms.NormalizeOrigin(sc.URL); orig != "" {
			return orig
		}
	}
	return "none"
}

func isApplicationGoal(prompt string) bool {
	lower := strings.ToLower(prompt)
	for _, kw := range []string{"intern", "apply", "application", "job", "cover letter", "form"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func buildAGYPrompt(prompt, convID, planHint string) string {
	if convID != "" {
		return "User reply: " + prompt
	}
	var b strings.Builder
	b.WriteString("You are driving the user's open browser via bxw MCP tools.\n")
	b.WriteString("Follow this protocol strictly:\n")
	b.WriteString("1. PLAN FIRST: Output a line \"STEPS: step1 | step2 | step3\" (2-5 short concrete steps).\n")
	b.WriteString("2. TRACK PROGRESS: Before each step (or parallel batch of steps), output \"STEP_ACTIVE: 1\" (or \"STEP_ACTIVE: 2,3\" when running steps in parallel, e.g. opening/inspecting multiple tabs). After completing a step, output \"STEP_DONE: 1\".\n")
	b.WriteString("3. PARALLELISM: When searching or checking multiple sites/tabs, open or inspect independent tabs in parallel.\n")
	b.WriteString("4. GROUND EVERY STEP: Use list_tabs/snapshot before clicking or filling. Never guess refs or URLs.\n")
	b.WriteString("5. ASK / GUARDRAIL / VERIFY:\n")
	b.WriteString("   - Missing info: stop and output \"NEEDS_CONTEXT: <question>\".\n")
	b.WriteString("   - Guardrail block: stop and output \"GUARDRAIL: <reason>\".\n")
	b.WriteString("   - Done: verify via snapshot/list_tabs and output \"RESULT: <1-2 line summary>\".\n")
	if isApplicationGoal(prompt) {
		b.WriteString("\nAPPLICATION & WRITING RULES:\n")
		b.WriteString("1. Call profile_get first (with matching domain like \"ai\" if AI/ML role) to get real user details, projects, and resume_path.\n")
		b.WriteString("2. NEVER fabricate experience, metrics, skills, or answers. If any required field or preference (location, stipend, availability, custom question) is missing, stop and output \"NEEDS_CONTEXT: <question>\".\n")
		b.WriteString("3. When the user answers a new question, save it via profile_save (custom_answers or preferences) so you don't ask again.\n")
		b.WriteString("4. HUMAN WRITING STYLE: Write short, direct, natural sentences like a real engineering student.\n")
		b.WriteString("   - NEVER use em-dashes (—), en-dashes (–), excessive underscores, or bullet fluff.\n")
		b.WriteString("   - NEVER use AI clichés: \"delve\", \"leverage\", \"passionate about\", \"testament to\", \"cutting-edge\", \"thrilled to\", \"aligns seamlessly\", \"eager to contribute\", \"foster\".\n")
		b.WriteString("   - For AI roles, highlight only the AI projects/skills from role_pitches.ai and upload the AI resume_path.\n")
		b.WriteString("5. FINAL SUBMIT GUARDRAIL: Fill the form and upload the resume, then STOP before clicking final Submit/Apply and output \"GUARDRAIL: Form ready for your review at <URL>. Reply to confirm or click Show to submit.\"\n")
	}
	if planHint != "" {
		b.WriteString("\nVerified prior plan hint:\n")
		b.WriteString(planHint)
		b.WriteString("\n")
	}
	b.WriteString("\nUser goal: ")
	b.WriteString(prompt)
	return b.String()
}

// dispatchPromptToAGY submits a prompt from the floating command bar:
//  1. Antigravity local ConversationService/CreateConversation when LS env is set.
//  2. Multi-turn `agy -p --output-format stream-json` with semantic cache & live progress.
//  3. Fallback to saving in contextmgr and copying to the host clipboard.
func dispatchPromptToAGY(prompt string, onProgress func(osport.PromptResult)) osport.PromptResult {
	convMu.Lock()
	dispatchActive = true
	convMu.Unlock()
	defer func() {
		convMu.Lock()
		dispatchActive = false
		convMu.Unlock()
	}()

	raw := strings.TrimSpace(prompt)
	if raw == "" {
		return osport.PromptResult{Kind: "error", Title: "Empty prompt"}
	}

	bypassCache := false
	if strings.HasPrefix(raw, "!new ") || raw == "!new" {
		convMu.Lock()
		activeConvID = ""
		pausedPlan = nil
		pendingGoal = ""
		convMu.Unlock()
		raw = strings.TrimSpace(strings.TrimPrefix(raw, "!new"))
		bypassCache = true
	} else if strings.HasPrefix(raw, "!fresh ") || raw == "!fresh" {
		convMu.Lock()
		pendingGoal = ""
		convMu.Unlock()
		raw = strings.TrimSpace(strings.TrimPrefix(raw, "!fresh"))
		bypassCache = true
	}
	if raw == "" {
		return osport.PromptResult{Kind: "done", Title: "New session ready ✓"}
	}

	addr := strings.TrimSpace(os.Getenv("ANTIGRAVITY_LS_ADDRESS"))
	token := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
	projectID := strings.TrimSpace(os.Getenv("ANTIGRAVITY_PROJECT_ID"))

	if addr != "" && token != "" {
		base := addr
		if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
			base = "http://" + base
		}
		base = strings.TrimRight(base, "/")

		titleRunes := []rune(raw)
		if len(titleRunes) > 48 {
			titleRunes = titleRunes[:48]
		}
		payload := agyCreateConvReq{
			ProjectID: projectID,
			Title:     "bxw: " + string(titleRunes),
			Model:     "flash",
			Tags:      []string{"bxw-overlay"},
			Prompt:    []agyPromptPart{{Text: raw}},
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return osport.PromptResult{Kind: "error", Title: "Dispatch error", Detail: err.Error()}
		}

		req, err := http.NewRequest(http.MethodPost, base+"/product.v1.ConversationService/CreateConversation", bytes.NewReader(body))
		if err != nil {
			return osport.PromptResult{Kind: "error", Title: "Dispatch error", Detail: err.Error()}
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
		req.Header.Set("x-antigravity-csrf-token", token)

		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return osport.PromptResult{Kind: "error", Title: "Antigravity dispatch failed", Detail: err.Error()}
		}
		defer resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return osport.PromptResult{Kind: "error", Title: fmt.Sprintf("Antigravity HTTP %d", resp.StatusCode), Detail: strings.TrimSpace(string(errBody))}
		}
		return osport.PromptResult{Kind: "done", Title: "Sent to Antigravity ✓"}
	}

	if agyPath := findAgyCLIFn(); agyPath != "" {
		convMu.Lock()
		convID := activeConvID
		paused := pausedPlan
		convMu.Unlock()

		origin := currentActiveOrigin()
		hooks := orchestratorHooks(agyPath)

		if paused != nil && !bypassCache {
			convMu.Lock()
			pausedPlan = nil
			convMu.Unlock()
			paused.ContextReplies = append(paused.ContextReplies, raw)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			convMu.Lock()
			activeCancel = cancel
			convMu.Unlock()
			defer func() {
				cancel()
				convMu.Lock()
				activeCancel = nil
				convMu.Unlock()
			}()
			res, nextPaused := executePlanFn(ctx, hooks, paused.UserGoal, paused.Plan, paused.NextWave, paused.StepState, onProgress, paused.ContextReplies...)
			if nextPaused != nil {
				convMu.Lock()
				pausedPlan = nextPaused
				convMu.Unlock()
			}
			return res
		}

		convMu.Lock()
		pg := pendingGoal
		pendingGoal = ""
		convMu.Unlock()
		if pg != "" {
			raw = pg + "\nUser clarification: " + raw
			bypassCache = true
		}

		planHint := ""
		if convID == "" && !bypassCache {
			if hit, ok := promptcache.Default().Lookup(raw, origin); ok {
				if hit.Kind == "qa" {
					return osport.PromptResult{Kind: "cached", Title: "Cached ⚡", Detail: hit.Answer}
				}
				if hit.Kind == "plan" {
					planHint = hit.Answer
				}
			}
		}

		if convID == "" {
			if onProgress != nil {
				onProgress(osport.PromptResult{Kind: "working", Title: "Planning steps..."})
			}
			octx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			convMu.Lock()
			activeCancel = cancel
			convMu.Unlock()
			defer func() {
				cancel()
				convMu.Lock()
				activeCancel = nil
				convMu.Unlock()
			}()

			bState := liveBrowserStateSummary()
			domain, cleanGoal := extractDomainTag(raw)
			pSummary := applicantProfileSummary(domain)
			if plan, err := buildPlanFn(octx, hooks, cleanGoal, bState, pSummary, planHint); err != nil {
				log.Printf("[orchestrator] planner fallback: %v", err)
			} else {
				if strings.TrimSpace(plan.NeedsContext) != "" {
					convMu.Lock()
					pendingGoal = raw
					convMu.Unlock()
					return osport.PromptResult{
						Kind:   "needs_context",
						Title:  "Input needed — reply below",
						Detail: plan.NeedsContext,
					}
				}
				if len(plan.Steps) > 0 {
					res, nextPaused := executePlanFn(octx, hooks, raw, plan, 0, nil, onProgress)
					if nextPaused != nil {
						convMu.Lock()
						pausedPlan = nextPaused
						convMu.Unlock()
					} else if res.Kind == "done" {
						var titles []string
						for _, st := range plan.Steps {
							titles = append(titles, st.Title)
						}
						promptcache.Default().Put(raw, origin, "plan", strings.Join(titles, " | "))
					}
					return res
				}
			}
		}

		fullPrompt := buildAGYPrompt(raw, convID, planHint)
		args := []string{
			"--dangerously-skip-permissions",
			"--output-format", "stream-json",
			"--print-timeout", "600s",
		}
		if m := strings.TrimSpace(os.Getenv("BXW_AGY_MODEL")); m != "" {
			args = append([]string{"--model", m}, args...)
		}
		if convID != "" {
			args = append(args, "--resume", convID)
		}
		args = append(args, "-p", fullPrompt)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()

		cmd := exec.CommandContext(ctx, agyPath, args...)
		osport.Current().HideCmdWindow(cmd)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return osport.PromptResult{Kind: "error", Title: "Failed to start agy", Detail: err.Error()}
		}
		var stderrBuf bytes.Buffer
		cmd.Stderr = &stderrBuf

		if err := cmd.Start(); err != nil {
			return osport.PromptResult{Kind: "error", Title: "Failed to start agy", Detail: err.Error()}
		}

		res := consumeAGYStream(stdout, raw, origin, onProgress)
		waitErr := cmd.Wait()
		if waitErr != nil && res.Kind != "needs_context" && res.Kind != "guardrail" {
			detail := strings.TrimSpace(stderrBuf.String())
			if detail == "" {
				detail = waitErr.Error()
			}
			return osport.PromptResult{Kind: "error", Title: "agy failed", Detail: detail}
		}
		return res
	}

	_ = contextmgr.AppendNote("default", contextmgr.NoteEntry{
		Timestamp: time.Now(),
		Author:    "user",
		Action:    "overlay_prompt",
		Summary:   raw,
	})
	_ = osport.Current().CopyText(raw)
	return osport.PromptResult{Kind: "done", Title: "Saved & copied to clipboard ✓"}
}

func consumeAGYStream(r io.Reader, rawGoal, origin string, onProgress func(osport.PromptResult)) osport.PromptResult {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	var convID, planText, needsCtx, guardrail, resultText, lastText string
	var steps []osport.StepItem
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		evConv, text, toolName := parseStreamJSONLine(line)
		if evConv != "" {
			convID = evConv
		}
		if toolName != "" && onProgress != nil {
			onProgress(osport.PromptResult{
				Kind:   "working",
				Title:  "Running " + toolName + "...",
				Detail: planText,
				Steps:  append([]osport.StepItem(nil), steps...),
			})
		}
		if text == "" {
			continue
		}
		lastText = text
		for _, sub := range strings.Split(text, "\n") {
			sub = strings.TrimSpace(sub)
			switch {
			case strings.HasPrefix(sub, "STEPS:"):
				rawSteps := strings.TrimSpace(strings.TrimPrefix(sub, "STEPS:"))
				planText = rawSteps
				steps = nil
				for _, part := range strings.Split(rawSteps, "|") {
					lbl := strings.TrimSpace(part)
					if lbl != "" {
						steps = append(steps, osport.StepItem{Label: lbl, Status: "pending"})
					}
				}
				if onProgress != nil {
					onProgress(osport.PromptResult{Kind: "working", Title: "Executing plan...", Steps: append([]osport.StepItem(nil), steps...)})
				}
			case strings.HasPrefix(sub, "STEP_ACTIVE:"):
				indices := parseStepIndices(strings.TrimPrefix(sub, "STEP_ACTIVE:"))
				for _, idx := range indices {
					if idx >= 1 && idx <= len(steps) {
						steps[idx-1].Status = "active"
					}
				}
				if onProgress != nil {
					onProgress(osport.PromptResult{Kind: "working", Title: "Executing plan...", Steps: append([]osport.StepItem(nil), steps...)})
				}
			case strings.HasPrefix(sub, "STEP_DONE:"):
				indices := parseStepIndices(strings.TrimPrefix(sub, "STEP_DONE:"))
				for _, idx := range indices {
					if idx >= 1 && idx <= len(steps) {
						steps[idx-1].Status = "done"
					}
				}
				if onProgress != nil {
					onProgress(osport.PromptResult{Kind: "working", Title: "Executing plan...", Steps: append([]osport.StepItem(nil), steps...)})
				}
			case strings.HasPrefix(sub, "PLAN:"):
				planText = strings.TrimSpace(strings.TrimPrefix(sub, "PLAN:"))
				if onProgress != nil {
					onProgress(osport.PromptResult{Kind: "working", Title: "Executing plan...", Detail: planText, Steps: append([]osport.StepItem(nil), steps...)})
				}
			case strings.HasPrefix(sub, "NEEDS_CONTEXT:"):
				needsCtx = strings.TrimSpace(strings.TrimPrefix(sub, "NEEDS_CONTEXT:"))
			case strings.HasPrefix(sub, "GUARDRAIL:"):
				guardrail = strings.TrimSpace(strings.TrimPrefix(sub, "GUARDRAIL:"))
			case strings.HasPrefix(sub, "RESULT:"):
				resultText = strings.TrimSpace(strings.TrimPrefix(sub, "RESULT:"))
			}
		}
	}

	if guardrail != "" {
		convMu.Lock()
		activeConvID = convID
		convMu.Unlock()
		return osport.PromptResult{Kind: "guardrail", Title: "Guardrail — action paused", Detail: guardrail, Steps: steps}
	}
	if needsCtx != "" {
		convMu.Lock()
		activeConvID = convID
		convMu.Unlock()
		return osport.PromptResult{Kind: "needs_context", Title: "Input needed — reply below", Detail: needsCtx, Steps: steps}
	}

	convMu.Lock()
	activeConvID = ""
	convMu.Unlock()

	for i := range steps {
		if steps[i].Status == "active" || steps[i].Status == "pending" {
			steps[i].Status = "done"
		}
	}

	finalDetail := resultText
	if finalDetail == "" {
		finalDetail = strings.TrimSpace(lastText)
	}
	if planText != "" {
		promptcache.Default().Put(rawGoal, origin, "plan", planText)
	}
	if finalDetail != "" {
		promptcache.Default().Put(rawGoal, origin, "qa", finalDetail)
	}
	return osport.PromptResult{Kind: "done", Title: "Done ✓", Detail: finalDetail, Steps: steps}
}

func parseStepIndices(raw string) []int {
	var out []int
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if n, err := strconv.Atoi(part); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func parseStreamJSONLine(line string) (convID, text, toolName string) {
	var raw map[string]any
	if json.Unmarshal([]byte(line), &raw) != nil {
		return "", line, ""
	}
	for _, k := range []string{"conversation_id", "conversationId", "session_id", "sessionId"} {
		if v, ok := raw[k].(string); ok && v != "" {
			convID = v
			break
		}
	}
	if t, ok := raw["tool"].(string); ok && t != "" {
		toolName = t
	} else if name, ok := raw["tool_name"].(string); ok && name != "" {
		toolName = name
	}
	for _, k := range []string{"text", "content", "delta", "message", "result"} {
		if v, ok := raw[k].(string); ok && v != "" {
			text = v
			break
		}
	}
	return convID, text, toolName
}

// FindAgyCLI locates the agy CLI (PATH, then %LOCALAPPDATA%\agy\bin).
// Exported so the `bxw do` CLI entrypoint can discover the backend and wire hooks.
func FindAgyCLI() string { return findAgyCLI() }

// OrchestratorHooks builds orchestrator Hooks wired to the agy CLI at agyPath.
// Exported for the `bxw do` CLI entrypoint; LiveState degrades gracefully when no daemon is active.
func OrchestratorHooks(agyPath string) orchestrator.Hooks { return orchestratorHooks(agyPath) }

func orchestratorHooks(agyPath string) orchestrator.Hooks {
	return orchestrator.Hooks{
		AgyPath: agyPath,
		LiveState: func(ctx context.Context) orchestrator.LiveBrowserState {
			var st orchestrator.LiveBrowserState
			if sc, err := contextmgr.LoadSession("default"); err == nil {
				st.ActiveURL = sc.URL
				st.ActiveTitle = sc.Title
				st.Summary = sc.Summary()
			}
			convMu.Lock()
			d := activeDaemon
			convMu.Unlock()
			if d != nil {
				if tabs, err := d.listTabs(); err == nil && len(tabs) > 0 {
					var b strings.Builder
					for _, t := range tabs {
						st.OpenURLs = append(st.OpenURLs, t.URL)
						fmt.Fprintf(&b, "- [%s] %s (%s)\n", shortTabID(t.ID), t.Title, t.URL)
					}
					if st.Summary != "" {
						st.Summary += "\n"
					}
					st.Summary += "Open tabs:\n" + b.String()
				}
			}
			return st
		},
	}
}

func liveBrowserStateSummary() string {
	if sc, err := contextmgr.LoadSession("default"); err == nil {
		return sc.Summary()
	}
	return ""
}

func extractDomainTag(raw string) (domain, clean string) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "[domain:") {
		if idx := strings.Index(s, "]"); idx > len("[domain:") {
			domain = strings.TrimSpace(s[len("[domain:"):idx])
			clean = strings.TrimSpace(s[idx+1:])
			return domain, clean
		}
	}
	return "", s
}

func applicantProfileSummary(domain string) string {
	p, err := applicant.Load()
	if err != nil || p == nil {
		return ""
	}
	out := map[string]any{"profile": p}
	if domain != "" {
		rv := p.ResolveForDomain(domain)
		out["active_domain"] = domain
		out["resolved_resume_path"] = rv.ResumePath
		out["resolved_pitch"] = rv.RolePitch
		if rv.ResumeValidErr != "" {
			out["resume_validation_error"] = rv.ResumeValidErr
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (d *Daemon) setAllTabsWorkingVisual(active bool, label string) {
	d.mu.Lock()
	hl := d.headless
	sessions := make([]*tabSession, 0, len(d.sessions))
	for _, s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.mu.Unlock()
	if hl {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, s := range sessions {
		if s != nil && s.conn != nil {
			SetTabWorkingVisual(ctx, s.conn, active, label)
		}
	}
}

func (d *Daemon) buildOverlayPrompt(profileDir, title, subtitle string, urgent bool) osport.OverlayPrompt {
	convMu.Lock()
	activeDaemon = d
	convMu.Unlock()
	return osport.OverlayPrompt{
		ProfileDir: profileDir,
		Browser:    d.br.Label,
		Mode:       string(d.currentMode()),
		OnSetMode: func(raw string) string {
			m, ok := perms.ParseMode(raw)
			if !ok {
				return string(d.currentMode())
			}
			d.setMode(m)
			_ = history.Log(d.br.Name, "", "", "", "operating mode set to "+string(m)+" (overlay)", "audit")
			return string(m)
		},
		OnSiteBadge: func(tabID string) string {
			var tabURL string
			if tabID != "" {
				if t, err := d.findTab(tabID); err == nil {
					tabURL = t.URL
				}
			}
			if tabURL == "" {
				if tabs, err := d.listTabs(); err == nil && len(tabs) > 0 {
					tabURL = tabs[0].URL
				}
			}
			if tabURL == "" {
				return ""
			}
			prof, _ := perms.ObserveSite(tabURL)
			return perms.FormatSiteBadge(prof)
		},
		Title:      title,
		Subtitle:   subtitle,
		Urgent:     urgent,
		OnPrompt: func(prompt string, onProgress func(osport.PromptResult)) osport.PromptResult {
			d.setAllTabsWorkingVisual(true, "working")
			res := dispatchPromptToAGY(prompt, onProgress)
			// Clear blue tab border and [bxw] badge when task finishes cleanly
			if res.Kind == "done" || res.Kind == "cached" || res.Kind == "error" {
				d.setAllTabsWorkingVisual(false, "")
			}
			return res
		},
		OnCancel: func() {
			convMu.Lock()
			c := activeCancel
			activeCancel = nil
			convMu.Unlock()
			if c != nil {
				c()
			}
			d.setAllTabsWorkingVisual(false, "")
		},
		OnReset: func() {
			convMu.Lock()
			c := activeCancel
			activeCancel = nil
			activeConvID = ""
			pausedPlan = nil
			pendingGoal = ""
			convMu.Unlock()
			if c != nil {
				c()
			}
			d.setAllTabsWorkingVisual(false, "")
		},
		OnSwitchTab: func(tabID string) {
			if tabs, err := d.listTabs(); err == nil {
				for _, t := range tabs {
					if t.ID == tabID {
						d.switchToTab(t.ID, t.Title, t.URL)
						return
					}
				}
			}
			d.switchToTab(tabID, "", "")
		},
		OnOpenURL: func(rawURL string) {
			if err := safety.ValidateNavigationURL(rawURL, allowLocalhostNav()); err != nil {
				return
			}
			if tab, err := d.open("", rawURL, 10*time.Second); err == nil {
				d.switchToTab(tab.ID, tab.Title, tab.URL)
			}
		},
		OnCloseTab: func(tabID string) error {
			resp := d.dispatch(Request{Op: "close_tab", Args: map[string]any{"tab": tabID}})
			if resp.Error != "" {
				return fmt.Errorf("%s", resp.Error)
			}
			return nil
		},
		OnListMacros: func() []string {
			names, _ := ListMacros()
			return names
		},
		OnRunMacro: func(name string, onProgress func(osport.PromptResult)) osport.PromptResult {
			flow, err := LoadMacro(name)
			if err != nil {
				return osport.PromptResult{Kind: "error", Title: "Macro load failed", Detail: err.Error()}
			}
			res, err := d.replayFlow("", flow)
			if err != nil {
				return osport.PromptResult{Kind: "error", Title: "Macro failed", Detail: err.Error()}
			}
			return osport.PromptResult{Kind: "done", Title: "Macro complete ✓", Detail: fmt.Sprintf("Ran %d steps (URL: %s)", res.StepsExecuted, res.FinalURL)}
		},
		OnBatchCSV: func(name, content, goal string, onProgress func(osport.PromptResult)) osport.PromptResult {
			if strings.TrimSpace(goal) == "" {
				goal = "Process each row in the browser"
			}
			monName := strings.TrimSuffix(name, filepath.Ext(name))
			summary, err := orchestrator.RunCSVBatch(context.Background(), orchestrator.BatchConfig{
				CSVContent:  content,
				Goal:        goal,
				BatchSize:   5,
				MonitorName: monName,
				ExecuteBatch: func(_ context.Context, g string, rows []map[string]string) ([]orchestrator.BatchRowResult, string, error) {
					var out []orchestrator.BatchRowResult
					for _, r := range rows {
						rowJSON, _ := json.Marshal(r)
						pr := dispatchPromptToAGY(g+"\nRow: "+string(rowJSON), onProgress)
						if pr.Kind == "guardrail" || pr.Kind == "needs_context" {
							out = append(out, orchestrator.BatchRowResult{Row: r, Status: "blocked", Detail: pr.Detail})
							return out, pr.Detail, nil
						}
						st := "done"
						if pr.Kind == "error" {
							st = "error"
						}
						out = append(out, orchestrator.BatchRowResult{Row: r, Status: st, Detail: pr.Detail})
					}
					return out, "", nil
				},
			})
			if err != nil {
				return osport.PromptResult{Kind: "error", Title: "CSV batch failed", Detail: err.Error()}
			}
			if summary.Blocked {
				return osport.PromptResult{Kind: "guardrail", Title: "Batch paused at blocker", Detail: summary.BlockerReason}
			}
			return osport.PromptResult{Kind: "done", Title: "Batch complete ✓", Detail: fmt.Sprintf("Processed %d/%d rows (%d skipped) in %d batch(es)", summary.ProcessedRows, summary.TotalRows, summary.SkippedRows, summary.BatchesRun)}
		},
		OnApproveOnce: func(origin, capName string) {
			if origin != "" && capName != "" {
				_ = perms.Default().Grant(origin, capName, perms.ScopeOnce, 5*time.Minute)
			}
		},
		OnApproveSession: func(origin, capName string) {
			if origin != "" && capName != "" {
				_ = perms.Default().Grant(origin, capName, perms.ScopeSession, 0)
			}
		},
		OnApproveAlways: func(origin, capName string) {
			if origin != "" && capName != "" {
				_ = perms.Default().Grant(origin, capName, perms.ScopeAlways, 0)
			}
		},
		OnSaveProfile: func(jsonStr string) error {
			_, err := applicant.MergePatch([]byte(jsonStr))
			return err
		},
		OnGetProfile: func() string {
			return applicantProfileSummary("")
		},
		OnDevWatch: func() string {
			tabID := d.getActiveTabID()
			if tabID == "" {
				if tabs, err := d.listTabs(); err == nil && len(tabs) > 0 {
					tabID = tabs[0].ID
				}
			}
			if tabID == "" {
				return ""
			}
			rep, err := d.devReport(tabID, 8*time.Second)
			if err != nil {
				return ""
			}
			raw, _ := json.Marshal(rep)
			return string(raw)
		},
		OnAPIRequest: func(method, reqURL, headers, body string) string {
			tabID := d.getActiveTabID()
			if tabID == "" {
				if tabs, err := d.listTabs(); err == nil && len(tabs) > 0 {
					tabID = tabs[0].ID
				}
			}
			resp, err := d.apiRequest(tabID, APIRequestParams{
				Method:  method,
				URL:     reqURL,
				Headers: parseHeaderInput(headers),
				Body:    body,
				InPage:  true,
			}, 15*time.Second)
			if err != nil {
				raw, _ := json.Marshal(map[string]any{"error": err.Error()})
				return string(raw)
			}
			raw, _ := json.Marshal(resp)
			return string(raw)
		},
		OnRequestPreview: func() string {
			tabID := d.getActiveTabID()
			if tabID == "" {
				if tabs, err := d.listTabs(); err == nil && len(tabs) > 0 {
					tabID = tabs[0].ID
				}
			}
			// Background preview: never activate/focus the browser window.
			raw, err := d.screenshotOpts(tabID, 3*time.Second, false)
			if err != nil || len(raw) == 0 {
				return ""
			}
			return "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
		},
		OnListTabs: func() []osport.TabSummary {
			tabs, err := d.listTabs()
			if err != nil {
				return nil
			}
			out := make([]osport.TabSummary, 0, len(tabs))
			for _, t := range tabs {
				out = append(out, osport.TabSummary{
					ID:    t.ID,
					Title: t.Title,
					URL:   t.URL,
				})
			}
			return out
		},
	}
}
