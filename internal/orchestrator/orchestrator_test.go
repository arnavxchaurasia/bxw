package orchestrator

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"bxw/internal/osport"
)

func TestGroupWaves(t *testing.T) {
	steps := []Subtask{
		{ID: "1", Worker: WorkerAuthGate, ParallelGroup: 0},
		{ID: "2", Worker: WorkerNavigator, ParallelGroup: 0},
		{ID: "3", Worker: WorkerExtractor, ParallelGroup: 2},
		{ID: "4", Worker: WorkerExtractor, ParallelGroup: 2},
		{ID: "5", Worker: WorkerFormFiller, ParallelGroup: 0},
	}
	waves := GroupWaves(steps)
	if len(waves) != 4 {
		t.Fatalf("expected 4 waves, got %d: %+v", len(waves), waves)
	}
	if len(waves[2].steps) != 2 || waves[2].steps[0] != 2 || waves[2].steps[1] != 3 {
		t.Fatalf("expected wave 2 to contain parallel steps [2,3], got %+v", waves[2].steps)
	}
}

func TestVerifySubtaskRejectsBareHomepage(t *testing.T) {
	sub := Subtask{
		ID:           "2",
		Title:        "Filter software internships",
		Worker:       WorkerNavigator,
		DoneCriteria: "URL contains /internships/ and shows Software Development results",
	}
	ok, reason := VerifySubtask(context.Background(), Hooks{}, sub, "RESULT: Opened internshala", LiveBrowserState{
		ActiveURL: "https://internshala.com/",
	})
	if ok || !strings.Contains(reason, "bare homepage") {
		t.Fatalf("expected bare homepage to fail verification, got ok=%v reason=%q", ok, reason)
	}

	ok2, reason2 := VerifySubtask(context.Background(), Hooks{}, sub, "RESULT: Filtered", LiveBrowserState{
		ActiveURL: "https://internshala.com/internships/software-development-internship/",
	})
	if !ok2 {
		t.Fatalf("expected filtered URL to pass verification, got reason=%q", reason2)
	}
}

func TestAuthGatePauseAndResume(t *testing.T) {
	plan := Plan{
		Steps: []Subtask{
			{ID: "1", Title: "Check Internshala login", Worker: WorkerAuthGate, ParallelGroup: 0, Goal: "Check login", DoneCriteria: "Logged in"},
			{ID: "2", Title: "Filter software internships", Worker: WorkerNavigator, ParallelGroup: 0, Goal: "Filter", DoneCriteria: "URL has /internships/"},
			{ID: "3", Title: "Extract top role A", Worker: WorkerExtractor, ParallelGroup: 2, Goal: "Extract A", DoneCriteria: "Role A extracted"},
			{ID: "4", Title: "Extract top role B", Worker: WorkerExtractor, ParallelGroup: 2, Goal: "Extract B", DoneCriteria: "Role B extracted"},
		},
	}

	var workerCalls atomic.Int32
	hooks := Hooks{
		LiveState: func(ctx context.Context) LiveBrowserState {
			return LiveBrowserState{ActiveURL: "https://internshala.com/internships/software-development-internship/"}
		},
		RunWorker: func(ctx context.Context, sub Subtask, prompt string) (string, error) {
			workerCalls.Add(1)
			if sub.Worker == WorkerAuthGate {
				return `NEEDS_CONTEXT: Please log into Internshala in Chrome (click Show), then reply "logged in" to continue.`, nil
			}
			return "RESULT: Completed " + sub.Title, nil
		},
	}

	res1, paused := ExecutePlan(context.Background(), hooks, "find software internships", plan, 0, nil, nil)
	if res1.Kind != "needs_context" || paused == nil {
		t.Fatalf("expected auth_gate to pause with needs_context, got res=%+v paused=%v", res1, paused)
	}
	if paused.NextWave != 1 {
		t.Fatalf("expected NextWave=1 after auth_gate pause, got %d", paused.NextWave)
	}

	var lastProgress osport.PromptResult
	res2, paused2 := ExecutePlan(context.Background(), hooks, paused.UserGoal, paused.Plan, paused.NextWave, paused.StepState, func(pr osport.PromptResult) {
		lastProgress = pr
	})
	if paused2 != nil || res2.Kind != "done" {
		t.Fatalf("expected resumed execution to finish cleanly, got res=%+v paused=%v", res2, paused2)
	}
	if len(res2.Steps) != 4 || res2.Steps[0].Status != "done" || res2.Steps[3].Status != "done" {
		t.Fatalf("expected all 4 steps done, got %+v (lastProgress=%+v)", res2.Steps, lastProgress)
	}
	if workerCalls.Load() != 4 {
		t.Fatalf("expected 4 total worker calls across pause+resume, got %d", workerCalls.Load())
	}
}

func TestOrchestratorResumeWithUserReply(t *testing.T) {
	plan := Plan{
		Steps: []Subtask{
			{ID: "1", Title: "Filter internships", Worker: WorkerNavigator, ParallelGroup: 0, Goal: "Filter by location", DoneCriteria: "URL has /internships/"},
		},
	}
	hooks := Hooks{
		LiveState: func(ctx context.Context) LiveBrowserState {
			return LiveBrowserState{ActiveURL: "https://internshala.com/internships/software-development-internship-in-bangalore/"}
		},
		RunWorker: func(ctx context.Context, sub Subtask, prompt string) (string, error) {
			if strings.Contains(prompt, "Bangalore") {
				return "RESULT: Filtered internships in Bangalore.", nil
			}
			return "NEEDS_CONTEXT: What is your preferred location?", nil
		},
	}

	res1, paused := ExecutePlan(context.Background(), hooks, "find internships", plan, 0, nil, nil)
	if res1.Kind != "needs_context" || paused == nil {
		t.Fatalf("expected needs_context pause, got res=%+v paused=%v", res1, paused)
	}

	res2, paused2 := ExecutePlan(context.Background(), hooks, paused.UserGoal, paused.Plan, paused.NextWave, paused.StepState, nil, "Bangalore")
	if paused2 != nil || res2.Kind != "done" {
		t.Fatalf("expected resumed execution with user reply to succeed, got res=%+v paused=%v", res2, paused2)
	}
}

func TestVerifySubtaskParallelOpenTabs(t *testing.T) {
	sub := Subtask{
		ID:           "1",
		Title:        "Navigate to results",
		Worker:       WorkerNavigator,
		Goal:         "Open search results",
		DoneCriteria: "URL has /search",
	}
	state := LiveBrowserState{
		ActiveURL: "https://example.com/",
		OpenURLs:  []string{"https://example.com/", "https://example.com/search?q=golang"},
	}
	ok, reason := VerifySubtask(context.Background(), Hooks{}, sub, "RESULT: opened search", state)
	if !ok {
		t.Fatalf("expected VerifySubtask to pass when another open tab matches non-home URL, got reason=%q", reason)
	}
}
