package daemon

import (
	"strings"
	"testing"
)

func TestBudgetSnapshotHonestTruncation(t *testing.T) {
	nodes := []SnapNode{
		{Ref: "e1", Depth: 0, Role: "main", Name: "Content"},
		{Ref: "e2", Depth: 1, Role: "button", Name: "Save"},
		{Ref: "e3", Depth: 1, Role: "StaticText", Name: "Long description text that exceeds a tiny token budget"},
		{Ref: "e4", Depth: 1, Role: "StaticText", Name: "More secondary text that should be pruned"},
	}
	kept, elided := BudgetSnapshot(nodes, 10)
	if len(kept) >= len(nodes) {
		t.Fatalf("expected BudgetSnapshot to prune nodes, got %d of %d", len(kept), len(nodes))
	}
	snap := Snapshot{
		URL:        "https://example.com",
		Title:      "Example",
		Nodes:      kept,
		Elided:     elided,
		TotalNodes: len(nodes),
		Truncated:  true,
	}
	txt := snap.Text()
	wantSub := "truncated: "
	if !strings.Contains(txt, wantSub) || !strings.Contains(txt, "(use --full / --ref to drill in)") {
		t.Fatalf("expected honest truncation line in Snapshot.Text(), got:\n%s", txt)
	}
}

func TestDeduplicateVisitSnapshots(t *testing.T) {
	sharedNav := []SnapNode{
		{Ref: "e1", Depth: 0, Role: "navigation", Name: "Site Nav"},
		{Ref: "e2", Depth: 1, Role: "link", Name: "Home"},
		{Ref: "e3", Depth: 1, Role: "link", Name: "Pricing"},
	}
	page1 := append(append([]SnapNode(nil), sharedNav...),
		SnapNode{Ref: "e4", Depth: 0, Role: "main", Name: "Page One"},
		SnapNode{Ref: "e5", Depth: 1, Role: "heading", Name: "Welcome"},
	)
	page2 := append(append([]SnapNode(nil), sharedNav...),
		SnapNode{Ref: "e4", Depth: 0, Role: "main", Name: "Page Two"},
		SnapNode{Ref: "e5", Depth: 1, Role: "heading", Name: "Docs"},
	)

	entries := []VisitEntry{
		{URL: "https://example.com/1", Snapshot: &Snapshot{URL: "https://example.com/1", Nodes: page1}},
		{URL: "https://example.com/2", Snapshot: &Snapshot{URL: "https://example.com/2", Nodes: page2}},
	}

	baseline := DeduplicateVisitSnapshots(entries)
	if len(baseline) != 1 {
		t.Fatalf("expected 1 shared baseline region, got %d", len(baseline))
	}
	if baseline[0].Role != "navigation" || baseline[0].Count != 2 {
		t.Fatalf("unexpected baseline region: %+v", baseline[0])
	}
	if !strings.Contains(baseline[0].Text, `link "Pricing"`) {
		t.Fatalf("expected baseline text to contain nav children, got:\n%s", baseline[0].Text)
	}

	for i, e := range entries {
		if len(e.SharedRegions) != 1 {
			t.Fatalf("entry %d expected 1 shared region ref, got %v", i, e.SharedRegions)
		}
		txt := e.Snapshot.Text()
		if !strings.Contains(txt, "unchanged (cache ") {
			t.Fatalf("entry %d snapshot should reference cached baseline:\n%s", i, txt)
		}
		if strings.Contains(txt, `link "Pricing"`) {
			t.Fatalf("entry %d snapshot should have elided repeated nav children:\n%s", i, txt)
		}
	}
}

func TestClampVisitMaxAndParseQuery(t *testing.T) {
	if got := clampVisitMax(0); got != 4 {
		t.Fatalf("clampVisitMax(0) = %d, want 4", got)
	}
	if got := clampVisitMax(20); got != 8 {
		t.Fatalf("clampVisitMax(20) = %d, want 8", got)
	}
	qp := parseVisitQuery("role=button name=Submit")
	if qp.Role != "button" || qp.Name != "Submit" {
		t.Fatalf("parseVisitQuery got %+v", qp)
	}
}
