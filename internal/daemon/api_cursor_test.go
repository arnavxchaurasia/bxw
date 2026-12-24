package daemon

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"

	"bxw/internal/browser"
	"bxw/internal/osport"
	"bxw/internal/perms"
)

func TestAPIRawAndCollections(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"token":"test-token-redacted"}`))
	}))
	defer srv.Close()

	d := &Daemon{}
	resp, err := d.apiRequest("", APIRequestParams{
		Method: "GET",
		URL:    srv.URL + "/api/me",
		Raw:    true,
		SaveAs: "test_smoke",
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("apiRequest GET: %v", err)
	}
	if resp.Status != 200 || strings.Contains(resp.Body, "sk_live_") || !strings.Contains(resp.Body, "[REDACTED]") {
		t.Fatalf("expected 200 with redacted secret, got %+v", resp)
	}

	// Mutating POST without CapApiWrite grant must be blocked.
	if _, err := d.apiRequest("", APIRequestParams{Method: "POST", URL: srv.URL + "/api/items", Raw: true, Body: `{"x":1}`}, 5*time.Second); err == nil {
		t.Fatal("expected mutating POST without api_write grant to be blocked")
	}
	_ = perms.Default().Grant(srv.URL, perms.CapApiWrite, perms.ScopeSession, 0)
	defer func() { _ = perms.Default().Revoke(srv.URL, perms.CapApiWrite) }()
	resp2, err := d.apiRequest("", APIRequestParams{Method: "POST", URL: srv.URL + "/api/items", Raw: true, Body: `{"x":1}`}, 5*time.Second)
	if err != nil || resp2.Status != 200 {
		t.Fatalf("expected granted POST to succeed, got resp=%+v err=%v", resp2, err)
	}

	cols, err := ListAPICollections()
	if err != nil || len(cols) != 1 || cols[0] != "test_smoke" {
		t.Fatalf("expected test_smoke collection, got %+v err=%v", cols, err)
	}
	_ = RemoveAPICollection("test_smoke")
}

func TestLiveCursorAndDevWatch(t *testing.T) {
	t.Setenv("BXW_ALLOW_LOCALHOST", "1")
	t.Setenv("BXW_DEV_MODE", "1")
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><head><title>Cursor Test</title></head><body><button id="go">Go</button></body></html>`))
	}))
	defer srv.Close()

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
	if err := d.launch(true, srv.URL, false); err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer d.teardownBrowser(osport.Current())

	tabs, err := d.listTabs()
	if err != nil || len(tabs) == 0 {
		t.Fatalf("listTabs: %v", err)
	}
	tabID := tabs[0].ID
	if _, err := d.gotoURL(tabID, srv.URL, 10*time.Second); err != nil {
		t.Fatalf("gotoURL: %v", err)
	}

	sess, err := d.tabSession(tabID)
	if err != nil {
		t.Fatalf("tabSession: %v", err)
	}
	SetTabWorkingVisual(t.Context(), sess.conn, true, "working")
	SetTabCursor(t.Context(), sess.conn, 42, 42, "click")

	snap, err := d.snapshot(tabID, true, "", "", 0, 10*time.Second)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	txt := snap.Text()
	if strings.Contains(txt, "bxw:") || strings.Contains(txt, "__bxw_cursor") {
		t.Fatalf("expected bxw chrome/cursor excluded from snapshot, got:\n%s", txt)
	}

	w1, err := d.devWatchPoll(tabID, "errors", false, true, true, "watch_test", 10*time.Second)
	if err != nil {
		t.Fatalf("devWatchPoll 1: %v", err)
	}
	w2, err := d.devWatchPoll(tabID, "errors", false, true, true, "watch_test", 10*time.Second)
	if err != nil {
		t.Fatalf("devWatchPoll 2: %v", err)
	}
	if w1.Changed || w2.Changed {
		t.Fatalf("expected 0 issues/no changes on clean page, got w1=%+v w2=%+v", w1, w2)
	}
}
