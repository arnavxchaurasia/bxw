package daemon

import (
	"testing"
)

func TestP4ReadOnlyAliasAndActiveTabID(t *testing.T) {
	t.Setenv("BXW_READ_ONLY", "")
	t.Setenv("BXW_READONLY", "1")
	if !isReadOnlyBlocked(Request{Op: "click"}) {
		t.Fatal("expected BXW_READONLY=1 to block mutating click op")
	}
	if isReadOnlyBlocked(Request{Op: "snapshot"}) {
		t.Fatal("expected BXW_READONLY=1 to allow read-only snapshot op")
	}

	d := &Daemon{}
	if got := d.getActiveTabID(); got != "" {
		t.Fatalf("expected empty initial activeTabID, got %q", got)
	}
	d.setActiveTabID("tab-123")
	if got := d.getActiveTabID(); got != "tab-123" {
		t.Fatalf("expected activeTabID=tab-123, got %q", got)
	}
}
