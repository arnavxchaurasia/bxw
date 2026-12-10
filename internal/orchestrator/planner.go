package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"bxw/internal/osport"
)

const planJSONSchema = `{
  "type": "object",
  "properties": {
    "needs_login_site": {"type": "string"},
    "needs_context": {"type": "string"},
    "steps": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "id": {"type": "string"},
          "title": {"type": "string"},
          "worker": {"type": "string", "enum": ["auth_gate", "navigator", "extractor", "form_filler"]},
          "parallel_group": {"type": "integer"},
          "goal": {"type": "string"},
          "done_criteria": {"type": "string"}
        },
        "required": ["id", "title", "worker", "parallel_group", "goal", "done_criteria"]
      }
    }
  },
  "required": ["steps"]
}`

// BuildPlan runs Layer 1 (Planner) to decompose userGoal into a structured Plan
// of 2-5 concrete Subtasks with verifiable done_criteria.
func BuildPlan(ctx context.Context, hooks Hooks, userGoal, browserState, profileSummary, cachedPlanHint string) (Plan, error) {
	prompt := buildPlannerPrompt(userGoal, browserState, profileSummary, cachedPlanHint)

	var raw string
	var err error
	if hooks.RunPlanner != nil {
		raw, err = hooks.RunPlanner(ctx, prompt)
	} else {
		raw, err = runAgyPlannerCLI(ctx, hooks.AgyPath, prompt)
	}
	if err != nil {
		return Plan{}, err
	}

	plan, err := parsePlanJSON(raw)
	if err != nil {
		return Plan{}, fmt.Errorf("parse planner output: %w", err)
	}
	return plan, nil
}

func compactText(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if maxChars <= 0 || len(s) <= maxChars {
		return s
	}
	return strings.TrimSpace(s[:maxChars]) + "\n...[truncated]"
}

func buildPlannerPrompt(userGoal, browserState, profileSummary, cachedPlanHint string) string {
	var b strings.Builder
	b.WriteString("You are the Layer-1 Planner for bxw, a browser automation runtime.\n")
	b.WriteString("Analyze the user's goal, current browser state, and applicant profile, then output ONLY a valid JSON object matching the Plan schema.\n\n")
	b.WriteString("Rules:\n")
	b.WriteString("1. If key constraints are missing for an action/application task (e.g. location, stipend, or ambiguous site choice), set \"needs_context\" to a concise question and leave \"steps\" empty.\n")
	b.WriteString("2. Otherwise emit 2-6 concrete \"steps\" (Subtask):\n")
	b.WriteString("   - Start with worker=\"auth_gate\" (parallel_group: 0) when targeting a login-gated portal (e.g. Internshala, LinkedIn, Naukri, Wellfound).\n")
	b.WriteString("   - Use worker=\"navigator\" (parallel_group: 0) to navigate and apply domain filters + exclude unwanted categories.\n")
	b.WriteString("   - Use parallel worker=\"extractor\" subtasks sharing parallel_group: 2 to inspect results in batches of 5-10 items.\n")
	b.WriteString("   - For long lists, chain batch steps until the full list is exhausted or a hard blocker (login, CAPTCHA, rate limit) is hit — never stop prematurely.\n")
	b.WriteString("   - Use worker=\"form_filler\" only if the user asked to apply/fill forms.\n")
	b.WriteString("3. Every subtask MUST specify concrete, verifiable \"done_criteria\" (e.g. \"URL contains /internships/ and page shows Software Development internships, no Sales results\").\n\n")
	if browserState != "" {
		b.WriteString("Current browser state:\n")
		b.WriteString(compactText(browserState, 1200))
		b.WriteString("\n\n")
	}
	if profileSummary != "" {
		b.WriteString("Applicant profile summary:\n")
		b.WriteString(compactText(profileSummary, 1200))
		b.WriteString("\n\n")
	}
	if cachedPlanHint != "" {
		b.WriteString("Verified prior plan hint:\n")
		b.WriteString(compactText(cachedPlanHint, 600))
		b.WriteString("\n\n")
	}
	b.WriteString("User goal: ")
	b.WriteString(userGoal)
	return b.String()
}

func runAgyPlannerCLI(ctx context.Context, agyPath, prompt string) (string, error) {
	if agyPath == "" {
		return "", fmt.Errorf("agy CLI not found")
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	args := []string{
		"--output-format", "json",
		"--json-schema", planJSONSchema,
		"--print-timeout", "120s",
		"-p", prompt,
	}
	if m := strings.TrimSpace(os.Getenv("BXW_AGY_PLANNER_MODEL")); m != "" {
		args = append([]string{"--model", m}, args...)
	} else if m := strings.TrimSpace(os.Getenv("BXW_AGY_MODEL")); m != "" {
		args = append([]string{"--model", m}, args...)
	}
	cmd := exec.CommandContext(pctx, agyPath, args...)
	osport.Current().HideCmdWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("planner agy failed: %s", msg)
	}
	return stdout.String(), nil
}

func parsePlanJSON(raw string) (Plan, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Plan{}, fmt.Errorf("empty planner response")
	}

	// Unwrap outer agy --output-format json envelope if present
	var env map[string]any
	if json.Unmarshal([]byte(trimmed), &env) == nil {
		for _, k := range []string{"result", "text", "content", "response"} {
			if inner, ok := env[k].(string); ok && strings.TrimSpace(inner) != "" {
				trimmed = strings.TrimSpace(inner)
				break
			}
		}
	}

	// Strip markdown fences if present
	if idx := strings.Index(trimmed, "{"); idx >= 0 {
		if end := strings.LastIndex(trimmed, "}"); end > idx {
			trimmed = trimmed[idx : end+1]
		}
	}

	var plan Plan
	if err := json.Unmarshal([]byte(trimmed), &plan); err != nil {
		return Plan{}, err
	}
	return plan, nil
}
