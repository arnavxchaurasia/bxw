package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"bxw/internal/orchestrator"
	"bxw/internal/osport"
)

func TestDispatchPromptToAGY(t *testing.T) {
	var gotPath string
	var gotCT string
	var gotProto string
	var gotToken string
	var gotBody agyCreateConvReq

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		gotProto = r.Header.Get("Connect-Protocol-Version")
		gotToken = r.Header.Get("x-antigravity-csrf-token")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"conversationId":"conv-123"}`))
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", addr)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "secret-csrf-token")
	t.Setenv("ANTIGRAVITY_PROJECT_ID", "proj-42")

	res := dispatchPromptToAGY("open techno gamerz latest video", nil)
	if res.Kind != "done" || res.Title != "Sent to Antigravity ✓" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if gotPath != "/product.v1.ConversationService/CreateConversation" {
		t.Fatalf("unexpected path: %q", gotPath)
	}
	if gotCT != "application/json" || gotProto != "1" || gotToken != "secret-csrf-token" {
		t.Fatalf("unexpected headers: ct=%q proto=%q token=%q", gotCT, gotProto, gotToken)
	}
	if gotBody.ProjectID != "proj-42" || gotBody.Model != "flash" {
		t.Fatalf("unexpected payload: %+v", gotBody)
	}
	if len(gotBody.Prompt) != 1 || gotBody.Prompt[0].Text != "open techno gamerz latest video" {
		t.Fatalf("unexpected prompt parts: %+v", gotBody.Prompt)
	}
}

func TestDispatchPromptToAGYFallback(t *testing.T) {
	origFind := findAgyCLIFn
	findAgyCLIFn = func() string { return "" }
	defer func() { findAgyCLIFn = origFind }()

	t.Setenv("ANTIGRAVITY_LS_ADDRESS", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	t.Setenv("ANTIGRAVITY_PROJECT_ID", "")

	res := dispatchPromptToAGY("standalone fallback prompt", nil)
	if res.Kind != "done" || res.Title != "Saved & copied to clipboard ✓" {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
}

func TestConsumeAGYStreamMultiTurn(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)

	convMu.Lock()
	activeConvID = ""
	convMu.Unlock()

	streamNeedsCtx := strings.Join([]string{
		`{"conversation_id":"conv-999","tool":"snapshot"}`,
		`{"conversation_id":"conv-999","text":"PLAN: 1. Search internships 2. Ask preferences"}`,
		`{"conversation_id":"conv-999","text":"NEEDS_CONTEXT: Preferred location and minimum stipend?"}`,
	}, "\n")

	var progress []osport.PromptResult
	res1 := consumeAGYStream(strings.NewReader(streamNeedsCtx), "apply for ai internships", "*", func(pr osport.PromptResult) {
		progress = append(progress, pr)
	})
	if res1.Kind != "needs_context" || !strings.Contains(res1.Detail, "Preferred location") {
		t.Fatalf("expected needs_context, got %+v", res1)
	}
	if len(progress) < 2 {
		t.Fatalf("expected live progress events, got %d", len(progress))
	}

	convMu.Lock()
	gotConv := activeConvID
	convMu.Unlock()
	if gotConv != "conv-999" {
		t.Fatalf("expected activeConvID=conv-999, got %q", gotConv)
	}

	// Resume prompt format check
	resumedPrompt := buildAGYPrompt("Bangalore, 20k", gotConv, "")
	if resumedPrompt != "User reply: Bangalore, 20k" {
		t.Fatalf("unexpected resumed prompt: %q", resumedPrompt)
	}

	// Guardrail also preserves activeConvID
	streamGuardrail := `{"conversation_id":"conv-999","text":"GUARDRAIL: form_submit blocked on internshala.com"}`
	res2 := consumeAGYStream(strings.NewReader(streamGuardrail), "Bangalore, 20k", "https://internshala.com", nil)
	if res2.Kind != "guardrail" || !strings.Contains(res2.Detail, "form_submit") {
		t.Fatalf("expected guardrail, got %+v", res2)
	}

	// Clean RESULT clears activeConvID
	streamDone := `{"conversation_id":"conv-999","text":"RESULT: Form filled and verified."}`
	res3 := consumeAGYStream(strings.NewReader(streamDone), "done", "https://internshala.com", nil)
	if res3.Kind != "done" || res3.Detail != "Form filled and verified." {
		t.Fatalf("expected done, got %+v", res3)
	}
	convMu.Lock()
	cleared := activeConvID
	convMu.Unlock()
	if cleared != "" {
		t.Fatalf("expected activeConvID cleared on done, got %q", cleared)
	}
}

func TestConsumeAGYStreamStepsAndParallel(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)

	stream := strings.Join([]string{
		`{"conversation_id":"conv-steps","text":"STEPS: Open sites | Search Internshala | Search LinkedIn | Summarize"}`,
		`{"conversation_id":"conv-steps","text":"STEP_ACTIVE: 1"}`,
		`{"conversation_id":"conv-steps","text":"STEP_DONE: 1"}`,
		`{"conversation_id":"conv-steps","text":"STEP_ACTIVE: 2,3"}`,
	}, "\n")

	var lastSteps []osport.StepItem
	res := consumeAGYStream(strings.NewReader(stream), "search internships", "*", func(pr osport.PromptResult) {
		if len(pr.Steps) > 0 {
			lastSteps = pr.Steps
		}
	})
	if res.Kind != "done" || len(lastSteps) != 4 {
		t.Fatalf("expected 4 steps, got kind=%q len=%d", res.Kind, len(lastSteps))
	}
	if lastSteps[0].Status != "done" || lastSteps[1].Status != "active" || lastSteps[2].Status != "active" || lastSteps[3].Status != "pending" {
		t.Fatalf("unexpected step statuses during parallel batch: %+v", lastSteps)
	}
}

func TestPlannerNeedsContextPreservesOriginalGoal(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_LS_ADDRESS", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")

	origFind := findAgyCLIFn
	origBuild := buildPlanFn
	origExec := executePlanFn
	defer func() {
		findAgyCLIFn = origFind
		buildPlanFn = origBuild
		executePlanFn = origExec
	}()

	findAgyCLIFn = func() string { return "mock-agy" }
	convMu.Lock()
	activeConvID = ""
	pausedPlan = nil
	pendingGoal = ""
	convMu.Unlock()

	var seenGoals []string
	buildPlanFn = func(_ context.Context, _ orchestrator.Hooks, goal, _, _, _ string) (orchestrator.Plan, error) {
		seenGoals = append(seenGoals, goal)
		if len(seenGoals) == 1 {
			return orchestrator.Plan{NeedsContext: "Which city?"}, nil
		}
		return orchestrator.Plan{
			Steps: []orchestrator.Subtask{{ID: "1", Title: "Search", Worker: orchestrator.WorkerNavigator, Goal: goal}},
		}, nil
	}
	executePlanFn = func(_ context.Context, _ orchestrator.Hooks, goal string, _ orchestrator.Plan, _ int, _ []string, _ func(osport.PromptResult), _ ...string) (osport.PromptResult, *orchestrator.PausedExecution) {
		return osport.PromptResult{Kind: "done", Title: "Done ✓", Detail: goal}, nil
	}

	res1 := dispatchPromptToAGY("find software internships", nil)
	if res1.Kind != "needs_context" || res1.Detail != "Which city?" {
		t.Fatalf("expected needs_context on turn 1, got %+v", res1)
	}

	res2 := dispatchPromptToAGY("Bangalore", nil)
	if res2.Kind != "done" || len(seenGoals) != 2 {
		t.Fatalf("expected done on turn 2 with 2 BuildPlan calls, got res=%+v seen=%v", res2, seenGoals)
	}
	if !strings.Contains(seenGoals[1], "find software internships") || !strings.Contains(seenGoals[1], "User clarification: Bangalore") {
		t.Fatalf("expected combined goal on turn 2, got %q", seenGoals[1])
	}
}
