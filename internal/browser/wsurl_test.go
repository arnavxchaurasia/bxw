package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestWSURLSkipsStalePort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1/devtools/browser/ok"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	dataDir := filepath.Join(tmp, "daily")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Dead port in everyday DataDir must be skipped.
	if err := os.WriteFile(filepath.Join(dataDir, "DevToolsActivePort"), []byte("59998\n/devtools/browser/dead\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	b := Browser{Name: "chrome", Label: "Chrome", DataDir: dataDir}
	agentDir := b.AgentDataDir()
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "DevToolsActivePort"), []byte(fmt.Sprintf("%s\n/devtools/browser/live\n", u.Port())), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := b.WSURL()
	if err != nil {
		t.Fatalf("WSURL failed: %v", err)
	}
	want := fmt.Sprintf("ws://127.0.0.1:%s/devtools/browser/live", u.Port())
	if ws != want {
		t.Fatalf("WSURL = %q, want %q", ws, want)
	}
}
