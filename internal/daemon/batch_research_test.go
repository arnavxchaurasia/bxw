package daemon

import (
	"fmt"
	"strings"
	"testing"

	"bxw/internal/exit"
)

func TestParseBatchFillPairs(t *testing.T) {
	pairs := parseBatchFillPairs("e1=Alice, e2=alice@example.com")
	if len(pairs) != 2 {
		t.Fatalf("expected 2 pairs, got %d", len(pairs))
	}
	if pairs[0].Ref != "e1" || pairs[0].Val != "Alice" {
		t.Fatalf("unexpected pair[0]: %+v", pairs[0])
	}
	if pairs[1].Ref != "e2" || pairs[1].Val != "alice@example.com" {
		t.Fatalf("unexpected pair[1]: %+v", pairs[1])
	}
}

func TestFailOrParkBatchTask(t *testing.T) {
	base := BatchTaskResult{Index: 0, URL: "https://wellfound.com/jobs", Do: "click:e9"}
	parked := failOrParkBatchTask(base, exit.New(exit.Permission, "blocked form_submit"))
	if parked.Status != "waiting_user" || parked.Origin != "https://wellfound.com" {
		t.Fatalf("expected waiting_user with normalized origin, got %+v", parked)
	}

	failed := failOrParkBatchTask(base, fmt.Errorf("selector timeout"))
	if failed.Status != "error" || failed.Error == "" {
		t.Fatalf("expected error status, got %+v", failed)
	}
}

func TestBuildSearchURL(t *testing.T) {
	u, eng := buildSearchURL("golang cdp")
	if eng != "duckduckgo" || !strings.Contains(u, "golang+cdp") {
		t.Fatalf("unexpected default search url: %s (%s)", u, eng)
	}
	t.Setenv("BXW_SEARCH_URL", "https://search.local/?q=%s")
	u2, eng2 := buildSearchURL("test query")
	if eng2 != "custom" || u2 != "https://search.local/?q=test+query" {
		t.Fatalf("unexpected custom search url: %s (%s)", u2, eng2)
	}
}

func TestSnapshotLinkHrefFormatting(t *testing.T) {
	s := Snapshot{
		URL:   "https://example.com",
		Title: "Jobs",
		Nodes: []SnapNode{
			{Ref: "e1", Depth: 0, Role: "link", Name: "Apply Now", Href: "/jobs/123"},
		},
	}
	txt := s.Text()
	if !strings.Contains(txt, `e1 link "Apply Now" [href=/jobs/123]`) {
		t.Fatalf("expected [href=/jobs/123] in snapshot output, got:\n%s", txt)
	}
}
