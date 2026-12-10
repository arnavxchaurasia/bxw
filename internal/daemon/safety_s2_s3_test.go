package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"

	"bxw/internal/browser"
	"bxw/internal/osport"
)

func TestS2ReadOnlyMode(t *testing.T) {
	t.Setenv("BXW_READ_ONLY", "1")
	d := &Daemon{
		br:    browser.Browser{Name: "chrome", Label: "Google Chrome"},
		stop:  make(chan struct{}),
		since: time.Now(),
	}

	mutatingOps := []string{"click", "fill", "type", "key", "drag", "upload", "dialog", "eval", "cdp"}
	for _, op := range mutatingOps {
		resp := d.dispatch(Request{Op: op, Args: map[string]any{"tab": "dummy", "selector": "e1"}})
		if resp.Error == "" || !strings.Contains(resp.Error, "read-only mode active") {
			t.Errorf("expected op %q to be blocked in read-only mode, got err=%q", op, resp.Error)
		}
	}

	// Non-mutating ops (e.g. status, attention) remain allowed
	stResp := d.dispatch(Request{Op: "status"})
	if stResp.Error != "" {
		t.Fatalf("expected status to remain allowed in read-only mode, got %q", stResp.Error)
	}
}

func TestReadOnlyIPCArgs(t *testing.T) {
	t.Setenv("BXW_READ_ONLY", "")
	t.Setenv("BXW_READONLY", "")
	d := &Daemon{
		br:    browser.Browser{Name: "chrome", Label: "Google Chrome"},
		stop:  make(chan struct{}),
		since: time.Now(),
	}
	resp := d.dispatch(Request{Op: "click", Args: map[string]any{"tab": "dummy", "selector": "e1", "read_only": true}})
	if resp.Error == "" || !strings.Contains(resp.Error, "read-only mode active") {
		t.Fatalf("expected read_only:true in req.Args to block mutating op even when env vars are unset, got err=%q", resp.Error)
	}
}

func TestS3DryRunPreview(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live browser dry-run test in short mode")
	}
	t.Setenv("BXW_ALLOW_LOCALHOST", "1")

	bs := browser.Installed()
	if len(bs) == 0 {
		t.Skip("no supported Chromium browser found on this machine")
	}
	targetBrowser := bs[0]
	for _, b := range bs {
		if b.Name == "chrome" || b.Name == "edge" {
			targetBrowser = b
			break
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>DryRun</title></head><body><button id="go" onclick="window.__clicked=true">Go</button></body></html>`))
	}))
	defer srv.Close()

	d := &Daemon{
		br:        targetBrowser,
		stop:      make(chan struct{}),
		since:     time.Now(),
		sessions:  make(map[string]*tabSession),
		profileOf: make(map[cdp.BrowserContextID]string),
	}
	d.teardownBrowser(osport.Current())
	if err := d.launch(true, srv.URL, false); err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer d.teardownBrowser(osport.Current())

	var tabID string
	for i := 0; i < 40; i++ {
		if tabs, err := d.listTabs(); err == nil {
			for _, tb := range tabs {
				if strings.HasPrefix(tb.URL, srv.URL) {
					tabID = tb.ID
					break
				}
			}
		}
		if tabID != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if tabID == "" {
		t.Fatal("no tab found for test server")
	}

	resp := d.dispatch(Request{
		Op: "click",
		Args: map[string]any{
			"tab":      tabID,
			"selector": "#go",
			"dry_run":  true,
		},
	})
	if resp.Error != "" {
		t.Fatalf("dry_run click failed: %s", resp.Error)
	}
	var out map[string]any
	if err := json.Unmarshal(resp.Data, &out); err != nil {
		t.Fatalf("unmarshal dry_run: %v", err)
	}
	if dry, _ := out["dry_run"].(bool); !dry || out["action"] != "click" {
		t.Fatalf("unexpected dry_run output: %+v", out)
	}

	// Verify no click was actually dispatched
	sess, err := d.tabSession(tabID)
	if err != nil {
		t.Fatal(err)
	}
	var clicked bool
	if err := sess.eval(context.Background(), `Boolean(window.__clicked)`, &clicked); err != nil {
		t.Fatalf("eval __clicked: %v", err)
	}
	if clicked {
		t.Fatal("dry_run click should not have dispatched an actual click")
	}
}
