package orchestrator

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"bxw/internal/perms"
)

func TestBatchLedgerFanOutAutoContinueAndResume(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	items := make([]LedgerItem, 15)
	for i := 0; i < 15; i++ {
		items[i] = LedgerItem{
			ID:     fmt.Sprintf("firm-%02d", i+1),
			URL:    fmt.Sprintf("https://example.com/jobs/%d", i+1),
			Status: "pending",
		}
	}
	ledger := &BatchLedger{
		ID:          "test-15-firms",
		Goal:        "apply to 15 firms",
		AutoMode:    true,
		Concurrency: 3,
		Items:       items,
	}

	var calls int32
	hooks := Hooks{
		RunSubAgent: func(ctx context.Context, brief SubAgentBrief) (ItemResult, error) {
			atomic.AddInt32(&calls, 1)
			switch brief.ItemID {
			case "firm-04":
				return ItemResult{ItemID: brief.ItemID, URL: brief.URL, Status: "blocked", Reason: "login required"}, nil
			case "firm-09":
				return ItemResult{ItemID: brief.ItemID, URL: brief.URL, Status: "needs_context", Question: "Why this firm?"}, nil
			case "firm-12":
				return ItemResult{ItemID: brief.ItemID, URL: brief.URL, Status: "needs_context", Question: "Why this firm?"}, nil // duplicate question
			default:
				return ItemResult{ItemID: brief.ItemID, URL: brief.URL, Status: "ready_for_review", Summary: "Filled; stopped before Submit"}, nil
			}
		},
	}

	rep, err := RunBatchLedger(context.Background(), hooks, ledger, nil)
	if err != nil {
		t.Fatalf("RunBatchLedger: %v", err)
	}
	if calls != 15 {
		t.Fatalf("expected all 15 subagents to run without stopping early, ran %d", calls)
	}
	if rep.ReadyForReview != 12 || rep.Blocked != 1 || rep.NeedsContext != 2 {
		t.Fatalf("unexpected report counts: %+v", rep)
	}
	if len(rep.Questions) != 1 || rep.Questions[0] != "Why this firm?" {
		t.Fatalf("expected deduplicated batched question, got %+v", rep.Questions)
	}

	// Resume should only re-run the 3 non-terminal items (firm-04, firm-09, firm-12).
	loaded, err := LoadLedger("test-15-firms")
	if err != nil {
		t.Fatalf("LoadLedger: %v", err)
	}
	var resumeCalls int32
	hooks.RunSubAgent = func(ctx context.Context, brief SubAgentBrief) (ItemResult, error) {
		atomic.AddInt32(&resumeCalls, 1)
		return ItemResult{ItemID: brief.ItemID, URL: brief.URL, Status: "ready_for_review"}, nil
	}
	rep2, err := RunBatchLedger(context.Background(), hooks, loaded, nil)
	if err != nil {
		t.Fatalf("resume RunBatchLedger: %v", err)
	}
	if resumeCalls != 3 {
		t.Fatalf("expected resume to run only 3 non-terminal items, ran %d", resumeCalls)
	}
	if rep2.ReadyForReview != 15 {
		t.Fatalf("expected all 15 ready_for_review after resume, got %+v", rep2)
	}
}

func TestAutoModeNeverGrantsHardGuardrails(t *testing.T) {
	if !perms.IsHardGuardrail(perms.CapFormSubmit) || !perms.IsHardGuardrail(perms.CapPurchase) || !perms.IsHardGuardrail(perms.CapEnterCredentials) {
		t.Fatal("expected submit/purchase/credentials to be hard guardrails")
	}
	if perms.AutoModeAllowed(perms.CapFormSubmit) || perms.AutoModeAllowed(perms.CapPurchase) || perms.AutoModeAllowed(perms.CapDelete) {
		t.Fatal("hard guardrails must never be allowed in auto mode without human approval")
	}
	if !perms.AutoModeAllowed(perms.CapDownload) || !perms.AutoModeAllowed(perms.CapCrossOriginNav) {
		t.Fatal("soft guardrails should be eligible for scoped auto mode elevation")
	}
}
