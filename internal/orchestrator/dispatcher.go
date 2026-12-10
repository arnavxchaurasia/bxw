package orchestrator

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"bxw/internal/osport"
)

const maxParallelWorkers = 3

type executionWave struct {
	steps []int // indices into plan.Steps
}

// GroupWaves groups plan.Steps into sequential/parallel execution waves.
// ParallelGroup == 0 runs as its own sequential wave; contiguous or matching
// ParallelGroup > 0 share a concurrent wave.
func GroupWaves(steps []Subtask) []executionWave {
	var waves []executionWave
	groupIdx := make(map[int]int) // parallelGroup -> wave index
	for i, s := range steps {
		if s.ParallelGroup <= 0 {
			waves = append(waves, executionWave{steps: []int{i}})
			continue
		}
		if wi, ok := groupIdx[s.ParallelGroup]; ok {
			waves[wi].steps = append(waves[wi].steps, i)
		} else {
			groupIdx[s.ParallelGroup] = len(waves)
			waves = append(waves, executionWave{steps: []int{i}})
		}
	}
	return waves
}

// ExecutePlan runs Layer 2 (Parallel Worker Dispatcher) + Layer 3 (VerifySubtask)
// starting from startWave, updating live UI steps and returning a PausedExecution
// if any worker hits an auth_gate / NEEDS_CONTEXT / GUARDRAIL.
func ExecutePlan(
	ctx context.Context,
	hooks Hooks,
	userGoal string,
	plan Plan,
	startWave int,
	stepStatuses []string,
	onProgress func(osport.PromptResult),
	contextReplies ...string,
) (osport.PromptResult, *PausedExecution) {
	if len(stepStatuses) != len(plan.Steps) {
		stepStatuses = make([]string, len(plan.Steps))
		for i := range stepStatuses {
			stepStatuses[i] = "pending"
		}
	}

	waves := GroupWaves(plan.Steps)
	if startWave < 0 {
		startWave = 0
	}

	buildItems := func() []osport.StepItem {
		items := make([]osport.StepItem, len(plan.Steps))
		for i, s := range plan.Steps {
			items[i] = osport.StepItem{Label: s.Title, Status: stepStatuses[i]}
		}
		return items
	}

	var lastSummary string
	for wi := startWave; wi < len(waves); wi++ {
		wave := waves[wi]
		for _, idx := range wave.steps {
			stepStatuses[idx] = "active"
		}
		if onProgress != nil {
			onProgress(osport.PromptResult{
				Kind:  "working",
				Title: fmt.Sprintf("Running step %d/%d...", wi+1, len(waves)),
				Steps: buildItems(),
			})
		}

		type workerRes struct {
			idx    int
			output string
			pause  string
			pauseK string // "needs_context" or "guardrail"
			errMsg string
			passed bool
		}

		results := make([]workerRes, len(wave.steps))
		sem := make(chan struct{}, maxParallelWorkers)
		var wg sync.WaitGroup

		for j, stepIdx := range wave.steps {
			wg.Add(1)
			go func(slot, idx int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				sub := plan.Steps[idx]
				out, pauseKind, pauseMsg, passed, errMsg := runSubtaskWithVerify(ctx, hooks, sub, lastSummary, contextReplies, len(wave.steps) > 1, onProgress, buildItems)
				results[slot] = workerRes{
					idx:    idx,
					output: out,
					pause:  pauseMsg,
					pauseK: pauseKind,
					errMsg: errMsg,
					passed: passed,
				}
			}(j, stepIdx)
		}
		wg.Wait()

		for _, r := range results {
			if r.pauseK != "" {
				stepStatuses[r.idx] = "active"
				paused := &PausedExecution{
					UserGoal:       userGoal,
					Plan:           plan,
					NextWave:       wi,
					StepState:      append([]string(nil), stepStatuses...),
					ContextReplies: append([]string(nil), contextReplies...),
				}
				// If it was an auth_gate or needs_context, advance past auth_gate on resume if user says logged in
				if plan.Steps[r.idx].Worker == WorkerAuthGate {
					paused.NextWave = wi + 1
					paused.StepState[r.idx] = "done"
				}
				title := "Input needed — reply below"
				if r.pauseK == "guardrail" {
					title = "Guardrail — action paused"
				}
				return osport.PromptResult{
					Kind:   r.pauseK,
					Title:  title,
					Detail: r.pause,
					Steps:  buildItems(),
				}, paused
			}
			if !r.passed || r.errMsg != "" {
				stepStatuses[r.idx] = "error"
				msg := r.errMsg
				if msg == "" {
					msg = "Subtask verification failed"
				}
				return osport.PromptResult{
					Kind:   "error",
					Title:  "Step failed: " + plan.Steps[r.idx].Title,
					Detail: msg,
					Steps:  buildItems(),
				}, nil
			}
			stepStatuses[r.idx] = "done"
			if r.output != "" {
				lastSummary = r.output
			}
		}

		var activeTab, activeURL string
		if hooks.LiveState != nil {
			st := hooks.LiveState(ctx)
			activeTab = st.ActiveTitle
			activeURL = st.ActiveURL
		}
		if onProgress != nil {
			onProgress(osport.PromptResult{
				Kind:      "working",
				Title:     fmt.Sprintf("Completed %d/%d", wi+1, len(waves)),
				ActiveTab: activeTab,
				ActiveURL: activeURL,
				Steps:     buildItems(),
			})
		}
	}

	var activeTab, activeURL string
	if hooks.LiveState != nil {
		st := hooks.LiveState(ctx)
		activeTab = st.ActiveTitle
		activeURL = st.ActiveURL
	}
	return osport.PromptResult{
		Kind:      "done",
		Title:     "Done ✓",
		Detail:    lastSummary,
		ActiveTab: activeTab,
		ActiveURL: activeURL,
		Steps:     buildItems(),
	}, nil
}

func runSubtaskWithVerify(
	ctx context.Context,
	hooks Hooks,
	sub Subtask,
	priorWaveSummary string,
	contextReplies []string,
	isParallel bool,
	onProgress func(osport.PromptResult),
	buildItems func() []osport.StepItem,
) (output, pauseKind, pauseMsg string, passed bool, errMsg string) {
	feedback := ""
	for attempt := 0; attempt < 2; attempt++ {
		prompt := buildWorkerPrompt(sub, priorWaveSummary, feedback, contextReplies, isParallel)
		var out string
		var err error
		if hooks.RunWorker != nil {
			out, err = hooks.RunWorker(ctx, sub, prompt)
		} else {
			out, err = runAgyWorkerCLI(ctx, hooks.AgyPath, prompt, onProgress, buildItems)
		}
		if err != nil {
			return "", "", "", false, err.Error()
		}

		if msg := extractPrefixLine(out, "GUARDRAIL:"); msg != "" {
			return out, "guardrail", msg, false, ""
		}
		if msg := extractPrefixLine(out, "NEEDS_CONTEXT:"); msg != "" {
			return out, "needs_context", msg, false, ""
		}

		var state LiveBrowserState
		if hooks.LiveState != nil {
			state = hooks.LiveState(ctx)
		}
		ok, reason := VerifySubtask(ctx, hooks, sub, out, state)
		if ok {
			if res := extractPrefixLine(out, "RESULT:"); res != "" {
				return res, "", "", true, ""
			}
			return strings.TrimSpace(out), "", "", true, ""
		}
		feedback = reason
	}
	return "", "", "", false, feedback
}

func buildWorkerPrompt(sub Subtask, priorWaveSummary, criticFeedback string, contextReplies []string, isParallel bool) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("You are a focused %s worker driving Chrome via bxw MCP tools.\n", sub.Worker))
	b.WriteString("Subtask: " + sub.Title + "\n")
	b.WriteString("Goal: " + sub.Goal + "\n")
	b.WriteString("Done criteria: " + sub.DoneCriteria + "\n\n")
	b.WriteString("Rules:\n")
	b.WriteString("- Use list_tabs/snapshot before clicking or filling. Never guess refs.\n")
	b.WriteString("- TOKEN MANAGEMENT: Pass budget: 120 (and ref scoping for modals/sections) on snapshot, and max: 1500 on read. Never dump full DOMs; pass only concise IDs/URLs/status.\n")
	b.WriteString("- CONTINUOUS BATCH EXECUTION: Process lists in batches of 5-10 items until exhausted or a hard blocker (login, CAPTCHA, rate limit) is hit. Never stop with \"Continuing...\" without issuing the next tool call.\n")
	if isParallel {
		b.WriteString("- PARALLEL WAVE ISOLATION: Open your own new tab via `open` and pass its `tab` ID explicitly to `snapshot` / `read` / `click` / `fill` / `close_tab`. Do NOT call `goto` on the user's primary tab.\n")
	}
	if sub.Worker == WorkerAuthGate {
		b.WriteString("- Check if the target site shows a Login / Sign-in wall without an active session. If so, stop and output: NEEDS_CONTEXT: Please log into <site> in Chrome (click Show), then reply \"logged in\" to continue.\n")
	}
	if sub.Worker == WorkerExtractor {
		b.WriteString("- For multi-item search results (jobs, internships, videos, links), format each item on its own line as: [card] Title | Subtitle/Details | URL\n")
		b.WriteString("- For change-only monitoring, call monitor_diff with {name, items} and output RESULT: NO_CHANGE if unchanged.\n")
	}
	if sub.Worker == WorkerFormFiller {
		b.WriteString("- Call profile_get first. Never fabricate answers. Stop before clicking final Submit/Apply and output GUARDRAIL: Form ready for your review.\n")
	}
	b.WriteString("- If blocked by a guardrail, output GUARDRAIL: <reason>.\n")
	b.WriteString("- When done, verify via snapshot/list_tabs and output RESULT: <1-2 line summary>.\n")
	if priorWaveSummary != "" {
		b.WriteString("\nPrior step summary:\n" + compactText(priorWaveSummary, 500) + "\n")
	}
	if len(contextReplies) > 0 {
		b.WriteString("\nUser clarification / reply:\n" + strings.Join(contextReplies, "\n") + "\n")
	}
	if criticFeedback != "" {
		b.WriteString("\nPrevious attempt failed verification: " + criticFeedback + "\nFix this issue now.\n")
	}
	return b.String()
}

func runAgyWorkerCLI(
	ctx context.Context,
	agyPath, prompt string,
	onProgress func(osport.PromptResult),
	buildItems func() []osport.StepItem,
) (string, error) {
	if agyPath == "" {
		return "", fmt.Errorf("agy CLI not found")
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	args := []string{
		"--dangerously-skip-permissions",
		"--output-format", "stream-json",
		"--print-timeout", "300s",
		"-p", prompt,
	}
	if m := strings.TrimSpace(os.Getenv("BXW_AGY_MODEL")); m != "" {
		args = append([]string{"--model", m}, args...)
	}
	cmd := exec.CommandContext(wctx, agyPath, args...)
	osport.Current().HideCmdWindow(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", err
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	var texts []string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw map[string]any
		if json.Unmarshal([]byte(line), &raw) == nil {
			var toolName string
			if t, ok := raw["tool"].(string); ok && t != "" {
				toolName = t
			} else if t, ok := raw["tool_name"].(string); ok && t != "" {
				toolName = t
			}
			if toolName != "" && onProgress != nil {
				onProgress(osport.PromptResult{
					Kind:      "working",
					Title:     "Running " + toolName + "...",
					ToolEvent: toolName,
					Steps:     buildItems(),
				})
			}
			for _, k := range []string{"text", "content", "delta", "message", "result"} {
				if v, ok := raw[k].(string); ok && v != "" {
					texts = append(texts, v)
					break
				}
			}
		} else {
			texts = append(texts, line)
		}
	}

	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("worker failed: %s", msg)
	}
	return strings.Join(texts, "\n"), nil
}

func extractPrefixLine(text, prefix string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return ""
}
