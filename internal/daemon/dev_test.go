package daemon

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"

	"bxw/internal/browser"
	"bxw/internal/osport"
)

func TestDevReportAndSweep(t *testing.T) {
	t.Setenv("BXW_ALLOW_LOCALHOST", "1")
	t.Setenv("BXW_DEV_MODE", "1")

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Home</title></head><body>
			<a href="/wide">Wide</a>
			<script>localStorage.setItem('bxw_dev_k', 'v1');</script>
		</body></html>`))
	})
	mux.HandleFunc("/wide", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"><title>Wide</title></head><body>
			<div style="width:1200px;height:40px;">Overflow</div>
		</body></html>`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	b, ok := browser.Find("chrome")
	if !ok {
		b, ok = browser.Find("edge")
	}
	if !ok {
		t.Skip("no chrome or edge installed")
	}

	d := &Daemon{
		br:        b,
		stop:      make(chan struct{}),
		since:     time.Now(),
		sessions:  make(map[string]*tabSession),
		profileOf: make(map[cdp.BrowserContextID]string),
	}
	d.teardownBrowser(osport.Current())
	if err := d.launch(true, ts.URL, false); err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer d.teardownBrowser(osport.Current())

	tabs, err := d.listTabs()
	if err != nil || len(tabs) == 0 {
		t.Fatalf("listTabs: %v", err)
	}
	tabID := tabs[0].ID
	if _, err := d.gotoURL(tabID, ts.URL, 10*time.Second); err != nil {
		t.Fatalf("gotoURL: %v", err)
	}

	rep, err := d.devReport(tabID, 10*time.Second)
	if err != nil {
		t.Fatalf("devReport: %v", err)
	}
	if rep.Layout.Title != "Home" || len(rep.Layout.DiscoveredRoutes) == 0 {
		t.Fatalf("expected Home title and discovered routes, got %+v", rep.Layout)
	}

	sweep, err := d.devSweep(tabID, ts.URL, []string{"/", "/wide"}, true, 15*time.Second)
	if err != nil {
		t.Fatalf("devSweep: %v", err)
	}
	if sweep.RoutesAudited != 2 || sweep.OverflowRoutes != 1 {
		t.Fatalf("expected 2 routes audited and 1 overflow route (/wide on 390px), got %+v", sweep)
	}
}
