package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"

	"bxw/internal/browser"
	"bxw/internal/osport"
	"bxw/internal/perms"
)

func TestX1RecordReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live browser record/replay test in short mode")
	}
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)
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

	formHTML, err := os.ReadFile(filepath.Join("..", "..", "testdata", "form.html"))
	if err != nil {
		t.Fatalf("read testdata/form.html: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(formHTML)
	}))
	defer srv.Close()
	if err := perms.Default().Grant(srv.URL, perms.CapFormSubmit, perms.ScopeSession, 2*time.Minute); err != nil {
		t.Fatalf("grant form_submit: %v", err)
	}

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

	flowPath := filepath.Join(t.TempDir(), "flow.json")
	if resp := d.dispatch(Request{Op: "record", Args: map[string]any{"tab": tabID, "out": flowPath}}); resp.Error != "" {
		t.Fatalf("start record: %s", resp.Error)
	}

	// Snapshot so refs e1.. are populated with RefDescriptors
	if resp := d.dispatch(Request{Op: "snapshot", Args: map[string]any{"tab": tabID, "full": true}}); resp.Error != "" {
		t.Fatalf("snapshot: %s", resp.Error)
	}

	if resp := d.dispatch(Request{Op: "fill", Args: map[string]any{"tab": tabID, "selector": "input#username", "value": "alice-replay", "wait": true}}); resp.Error != "" {
		t.Fatalf("fill: %s", resp.Error)
	}
	if resp := d.dispatch(Request{Op: "click", Args: map[string]any{"tab": tabID, "selector": "button#submit", "wait": true}}); resp.Error != "" {
		t.Fatalf("click: %s", resp.Error)
	}

	if resp := d.dispatch(Request{Op: "record", Args: map[string]any{"stop": true}}); resp.Error != "" {
		t.Fatalf("stop record: %s", resp.Error)
	}

	// Replay in a fresh navigation on the same tab
	repResp := d.dispatch(Request{Op: "replay", Args: map[string]any{"tab": tabID, "path": flowPath}})
	if repResp.Error != "" {
		t.Fatalf("replay failed: %s", repResp.Error)
	}
	var rep ReplayResult
	if err := json.Unmarshal(repResp.Data, &rep); err != nil || rep.StepsExecuted != 2 {
		t.Fatalf("unexpected replay result: err=%v res=%+v", err, rep)
	}

	// Verify DOM matches expected result after replay
	sess, err := d.tabSession(tabID)
	if err != nil {
		t.Fatalf("tabSession: %v", err)
	}
	var resultText string
	if err := sess.eval(context.Background(), `document.getElementById("result").textContent`, &resultText); err != nil {
		t.Fatalf("eval result: %v", err)
	}
	if resultText != "Submitted: alice-replay" {
		t.Fatalf("expected DOM result 'Submitted: alice-replay', got %q", resultText)
	}

	// Corrupt one step and assert loud failure at step 1
	flow, err := loadRecordedFlow(flowPath)
	if err != nil {
		t.Fatalf("loadRecordedFlow: %v", err)
	}
	flow.Steps[1].Selector = "#does-not-exist"
	flow.Steps[1].Descriptor = RefDescriptor{Role: "button", Name: "MissingButton"}
	badBytes, _ := json.Marshal(flow)
	badPath := filepath.Join(t.TempDir(), "bad_flow.json")
	_ = os.WriteFile(badPath, badBytes, 0o644)

	badResp := d.dispatch(Request{Op: "replay", Args: map[string]any{"tab": tabID, "path": badPath}})
	if badResp.Error == "" || !strings.Contains(badResp.Error, "replay step 1") {
		t.Fatalf("expected loud failure at step 1, got %q", badResp.Error)
	}
}

func TestP8MacroSaveListSubstituteAndRun(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	flow := RecordedFlow{
		StartURL: "{{base_url}}/search",
		Steps: []RecordedStep{
			{Op: "fill", Selector: "#q", Value: "{{query}}"},
			{Op: "click", Selector: "#go", ExpectedURL: "{{base_url}}/results"},
		},
	}
	if _, err := SaveMacro("search_jobs", flow); err != nil {
		t.Fatalf("SaveMacro: %v", err)
	}
	names, err := ListMacros()
	if err != nil || len(names) != 1 || names[0] != "search_jobs" {
		t.Fatalf("ListMacros unexpected: err=%v names=%v", err, names)
	}
	loaded, err := LoadMacro("search_jobs")
	if err != nil {
		t.Fatalf("LoadMacro: %v", err)
	}
	sub := SubstituteMacroVars(loaded, map[string]string{
		"base_url": "https://example.com",
		"query":    "golang",
	})
	if sub.StartURL != "https://example.com/search" || sub.Steps[0].Value != "golang" || sub.Steps[1].ExpectedURL != "https://example.com/results" {
		t.Fatalf("SubstituteMacroVars unexpected: %+v", sub)
	}
}
