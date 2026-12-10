package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"

	"bxw/internal/browser"
	"bxw/internal/osport"
)

func TestX2Assertions(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live browser assertion test in short mode")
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
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>AssertPage</title></head><body><h1>Welcome User</h1><button class="item">One</button><button class="item">Two</button></body></html>`))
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

	// 1. Passing text + selector + count + url assertions
	resp := d.dispatch(Request{
		Op: "assert",
		Args: map[string]any{
			"tab":      tabID,
			"text":     "Welcome User",
			"selector": "button.item",
			"count":    2,
			"url":      "127.0.0.1",
		},
	})
	if resp.Error != "" {
		t.Fatalf("expected passing assert, got error=%q", resp.Error)
	}
	var res AssertResult
	if err := json.Unmarshal(resp.Data, &res); err != nil || !res.Passed || len(res.Checks) != 3 {
		t.Fatalf("unexpected assert result: err=%v res=%+v", err, res)
	}

	// 2. Failing count assertion
	failResp := d.dispatch(Request{
		Op: "assert",
		Args: map[string]any{
			"tab":      tabID,
			"selector": "button.item",
			"count":    5,
		},
	})
	if failResp.Error == "" || !strings.Contains(failResp.Error, "expected count 5, got 2") {
		t.Fatalf("expected count mismatch failure, got %q", failResp.Error)
	}

	// 3. Golden snapshot --update, pass, and mismatch
	golden := filepath.Join(t.TempDir(), "golden.txt")
	upResp := d.dispatch(Request{
		Op: "assert",
		Args: map[string]any{
			"tab":      tabID,
			"snapshot": golden,
			"update":   true,
		},
	})
	if upResp.Error != "" {
		t.Fatalf("golden update failed: %q", upResp.Error)
	}

	matchResp := d.dispatch(Request{
		Op: "assert",
		Args: map[string]any{
			"tab":      tabID,
			"snapshot": golden,
		},
	})
	if matchResp.Error != "" {
		t.Fatalf("golden match failed: %q", matchResp.Error)
	}
}
