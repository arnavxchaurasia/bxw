package app

import (
	"strings"
	"testing"

	"bxw/internal/perms"
)

func TestEvalAndCDPBlockedByDefaultInMCP(t *testing.T) {
	t.Setenv("BXW_ALLOW_UNSAFE_EVAL", "")

	tools := mcpTools()
	byName := make(map[string]mcpTool, len(tools))
	for _, tl := range tools {
		byName[tl.Name] = tl
	}

	for _, name := range []string{"eval", "cdp"} {
		tl, ok := byName[name]
		if !ok {
			t.Fatalf("missing MCP tool %q", name)
		}
		_, err := tl.run(map[string]any{
			"browser": "chrome",
			"tab":     "dummy",
			"script":  "1+1",
			"method":  "Runtime.evaluate",
		})
		if err == nil || !strings.Contains(err.Error(), "eval/cdp disabled in safe MCP mode") {
			t.Fatalf("expected %q to be blocked by default, got err=%v", name, err)
		}
	}

	if err := checkUnsafeEvalOrCDP("", "", perms.CapEval); err == nil {
		t.Fatal("expected checkUnsafeEvalOrCDP to block without env/grant")
	}
	t.Setenv("BXW_ALLOW_UNSAFE_EVAL", "1")
	if err := checkUnsafeEvalOrCDP("", "", perms.CapEval); err != nil {
		t.Fatalf("expected BXW_ALLOW_UNSAFE_EVAL=1 to allow eval, got %v", err)
	}
}
