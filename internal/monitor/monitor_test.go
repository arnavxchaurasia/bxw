package monitor

import (
	"testing"
)

func TestDiffAndSave(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	name := "wellfound_test_jobs"
	items1 := []Item{
		{ID: "job-1", Title: "AI Engineer", Status: "open", URL: "https://example.com/1"},
		{ID: "job-2", Title: "SWE Intern", Status: "open", URL: "https://example.com/2"},
	}

	r1, err := DiffAndSave(name, items1)
	if err != nil {
		t.Fatalf("first DiffAndSave: %v", err)
	}
	if !r1.FirstRun || !r1.HasChanges || len(r1.Added) != 2 {
		t.Fatalf("unexpected first run diff: %+v", r1)
	}

	// Second run with identical items -> NO_CHANGE
	r2, err := DiffAndSave(name, items1)
	if err != nil {
		t.Fatalf("second DiffAndSave: %v", err)
	}
	if r2.FirstRun || r2.HasChanges || r2.Summary != "NO_CHANGE" {
		t.Fatalf("expected NO_CHANGE on identical run, got %+v", r2)
	}

	// Third run with 1 status change + 1 new item
	items3 := []Item{
		{ID: "job-1", Title: "AI Engineer", Status: "applied", URL: "https://example.com/1"},
		{ID: "job-2", Title: "SWE Intern", Status: "open", URL: "https://example.com/2"},
		{ID: "job-3", Title: "ML Intern", Status: "open", URL: "https://example.com/3"},
	}
	r3, err := DiffAndSave(name, items3)
	if err != nil {
		t.Fatalf("third DiffAndSave: %v", err)
	}
	if !r3.HasChanges || len(r3.Added) != 1 || len(r3.Changed) != 1 {
		t.Fatalf("expected 1 added and 1 changed, got %+v", r3)
	}
	if r3.Changed[0].OldStatus != "open" || r3.Changed[0].NewStatus != "applied" {
		t.Fatalf("unexpected status diff: %+v", r3.Changed[0])
	}

	states, err := List()
	if err != nil || len(states) != 1 || states[0].Name != name {
		t.Fatalf("List() unexpected: err=%v states=%+v", err, states)
	}
	bytesUsed, count, err := DiskUsage()
	if err != nil || count != 1 || bytesUsed <= 0 {
		t.Fatalf("DiskUsage() unexpected: err=%v count=%d bytes=%d", err, count, bytesUsed)
	}
	if err := Reset(name); err != nil {
		t.Fatalf("Reset() failed: %v", err)
	}
	if statesAfter, _ := List(); len(statesAfter) != 0 {
		t.Fatalf("expected 0 monitors after Reset, got %d", len(statesAfter))
	}
}
