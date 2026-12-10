package orchestrator

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
)

// ParseNeedsContext parses either a structured JSON NeedsContextPrompt or plain text.
func ParseNeedsContext(raw string) NeedsContextPrompt {
	trim := strings.TrimSpace(raw)
	if strings.HasPrefix(trim, "{") {
		var p NeedsContextPrompt
		if err := json.Unmarshal([]byte(trim), &p); err == nil && p.Question != "" {
			return p
		}
	}
	return NeedsContextPrompt{Question: trim}
}

// VerifySubtask implements Layer 3 (Anti-Hallucination Critic).
// It runs zero-token deterministic checks first, then optionally consults a
// lightweight critic when deterministic checks are inconclusive.
func VerifySubtask(ctx context.Context, hooks Hooks, sub Subtask, workerOutput string, state LiveBrowserState) (bool, string) {
	if msg := extractPrefixLine(workerOutput, "GUARDRAIL:"); msg != "" {
		return false, "guardrail: " + msg
	}
	if msg := extractPrefixLine(workerOutput, "NEEDS_CONTEXT:"); msg != "" {
		return false, "needs_context: " + msg
	}

	// Deterministic check: Navigator must not stop on a bare homepage ("/")
	// when DoneCriteria expects a search, filter, or specific path.
	if sub.Worker == WorkerNavigator && state.ActiveURL != "" {
		isBareHomeURL := func(raw string) bool {
			u, err := url.Parse(raw)
			if err != nil {
				return false
			}
			return (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
		}
		dcLower := strings.ToLower(sub.DoneCriteria)
		expectsNonHome := strings.Contains(dcLower, "/") ||
			strings.Contains(dcLower, "filter") ||
			strings.Contains(dcLower, "search") ||
			strings.Contains(dcLower, "results")
		if expectsNonHome && isBareHomeURL(state.ActiveURL) {
			anyNonHome := false
			for _, u := range state.OpenURLs {
				if u != "" && !isBareHomeURL(u) {
					anyNonHome = true
					break
				}
			}
			if !anyNonHome {
				return false, "browser is still on bare homepage " + state.ActiveURL + "; expected: " + sub.DoneCriteria
			}
		}
	}

	if hooks.AssertCheck != nil && strings.TrimSpace(sub.DoneCriteria) != "" {
		if ok, reason := hooks.AssertCheck(ctx, sub.DoneCriteria); !ok {
			if reason == "" {
				reason = "done criteria not satisfied: " + sub.DoneCriteria
			}
			return false, reason
		}
	}

	if hooks.RunCritic != nil && state.Summary != "" {
		prompt := "Subtask: " + sub.Title + "\nDone criteria: " + sub.DoneCriteria +
			"\nWorker output: " + workerOutput + "\nLive browser state:\n" + state.Summary +
			"\nReply PASS or FAIL: <reason>."
		resp, err := hooks.RunCritic(ctx, prompt)
		if err == nil {
			trim := strings.TrimSpace(resp)
			if strings.HasPrefix(strings.ToUpper(trim), "FAIL") {
				return false, strings.TrimSpace(strings.TrimPrefix(trim, "FAIL:"))
			}
		}
	}

	return true, ""
}
