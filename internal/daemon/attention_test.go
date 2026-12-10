package daemon

import (
	"encoding/json"
	"testing"
	"time"

	"bxw/internal/browser"
)

func TestAttentionRPCHeadlessAndEmptyArgs(t *testing.T) {
	d := &Daemon{
		br:       browser.Browser{Name: "chrome", Label: "Google Chrome"},
		headless: true,
		stop:     make(chan struct{}),
		since:    time.Now(),
	}

	resp := d.dispatch(Request{Op: "attention"})
	if resp.Error != "" {
		t.Fatalf("unexpected error on empty attention args: %s", resp.Error)
	}
	var out map[string]any
	if err := json.Unmarshal(resp.Data, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if prompted, ok := out["prompted"].(bool); !ok || prompted {
		t.Fatalf("expected prompted=false in headless mode, got %v", out)
	}
}
