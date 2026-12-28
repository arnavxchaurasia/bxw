package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"bxw/internal/applicant"
	"bxw/internal/browser"
	"bxw/internal/cache"
	"bxw/internal/config"
	"bxw/internal/cron"
	"bxw/internal/daemon"
	"bxw/internal/exit"
	"bxw/internal/history"
	"bxw/internal/monitor"
	"bxw/internal/orchestrator"
	"bxw/internal/perms"
	"bxw/internal/redact"
	"bxw/internal/safety"
)

const mcpProtocol = "2024-11-05"

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(args map[string]any) (string, error)
}

var (
	mcpExePath      string
	mcpStartModTime time.Time
)

func initMCPExeTracking() {
	if p, err := os.Executable(); err == nil {
		mcpExePath = p
		if info, err := os.Stat(p); err == nil {
			mcpStartModTime = info.ModTime()
		}
	}
}

func mcpExeIsNewer() bool {
	if mcpExePath == "" || mcpStartModTime.IsZero() {
		return false
	}
	info, err := os.Stat(mcpExePath)
	return err == nil && info.ModTime().After(mcpStartModTime)
}

func runMCPToolsProxy() (any, error) {
	out, err := exec.Command(mcpExePath, "__mcp-tools").Output()
	if err != nil {
		return nil, err
	}
	var tools []any
	if err := json.Unmarshal(out, &tools); err != nil {
		return nil, err
	}
	return tools, nil
}

func runMCPCallProxy(params json.RawMessage) (map[string]any, error) {
	cmd := exec.Command(mcpExePath, "__mcp-call")
	cmd.Stdin = strings.NewReader(string(params))
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var res map[string]any
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func runMCP(args []string) error {
	if len(args) > 0 && args[0] == "install" {
		return runMCPInstall(args[1:])
	}
	initMCPExeTracking()
	return serveMCP(os.Stdin, os.Stdout)
}

func serveMCP(in io.Reader, out io.Writer) error {
	tools := mcpTools()
	byName := make(map[string]mcpTool, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}

	var mu sync.Mutex
	enc := json.NewEncoder(out)
	send := func(m rpcMsg) {
		m.JSONRPC = "2.0"
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(m)
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)

	var wg sync.WaitGroup
	for sc.Scan() {
		var m rpcMsg
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			send(rpcMsg{Error: &rpcError{-32700, "parse error"}})
			continue
		}
		if len(m.ID) == 0 {
			continue // notification
		}
		wg.Add(1)
		go func(msg rpcMsg) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					send(rpcMsg{ID: msg.ID, Error: &rpcError{-32603, fmt.Sprintf("internal error: %v", r)}})
				}
			}()
			send(handleMCP(msg, tools, byName))
		}(m)
	}
	wg.Wait()
	return sc.Err()
}

func handleMCP(m rpcMsg, tools []mcpTool, byName map[string]mcpTool) rpcMsg {
	reply := rpcMsg{ID: m.ID}
	switch m.Method {
	case "initialize":
		reply.Result = map[string]any{
			"protocolVersion": mcpProtocol,
			"capabilities": map[string]any{
				"tools":     map[string]any{},
				"resources": map[string]any{},
			},
			"serverInfo":   map[string]any{"name": "bxw", "version": Version},
			"instructions": mcpInstructions,
		}
	case "ping":
		reply.Result = map[string]any{}
	case "resources/list":
		reply.Result = map[string]any{"resources": []any{}}
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if strings.HasPrefix(p.URI, "bxw://cache/") {
			data, err := cache.Get(p.URI)
			if err != nil {
				reply.Error = &rpcError{-32602, fmt.Sprintf("resource not found: %v", err)}
			} else {
				mime := "application/octet-stream"
				if strings.HasSuffix(p.URI, ".png") {
					mime = "image/png"
				} else if strings.HasSuffix(p.URI, ".html") {
					mime = "text/html"
				}
				reply.Result = map[string]any{
					"contents": []any{
						map[string]any{
							"uri":      p.URI,
							"mimeType": mime,
							"blob":     string(data),
						},
					},
				}
			}
		} else {
			reply.Error = &rpcError{-32602, fmt.Sprintf("unsupported URI scheme: %s", p.URI)}
		}
	case "tools/list":
		if mcpExeIsNewer() {
			if fresh, err := runMCPToolsProxy(); err == nil {
				reply.Result = map[string]any{"tools": fresh}
				break
			}
		}
		reply.Result = map[string]any{"tools": tools}
	case "tools/call":
		if mcpExeIsNewer() {
			if fresh, err := runMCPCallProxy(m.Params); err == nil {
				reply.Result = fresh
				break
			}
		}
		reply.Result = callTool(m.Params, byName)
	default:
		reply.Error = &rpcError{-32601, "method not found: " + m.Method}
	}
	return reply
}

const mcpInstructions = `bxw launches and drives an isolated Windows Chromium browser (Chrome/Edge/Brave) over CDP with its own persistent profile and overlay UI — it does NOT require DevToolsActivePort on the user's main Chrome profile, and you should NOT delegate to a separate browser subagent. ` +
	`Start with list_tabs, launch ({"browser":"chrome","headless":false,"url":"..."}), or open ({"url":"..."}, which auto-launches Chrome if needed). ` +
	`Then snapshot a tab: each element gets a ref like e12 that click, fill, type, hover, drag, and upload accept. ` +
	`Inspect pages with read, console, network, storage, and performance; emulate mobile or network with emulate. ` +
	`screenshot captures the viewport (no fullPage param), saves <sha256>.png into the OS Pictures/Screenshots/bxw folder, and returns both the file path and bxw://cache/<hash>.png URI. ` +
	`For login/CAPTCHA, use request_attention or ask the user to sign in inside the opened bxw Chrome window.`

func callTool(params json.RawMessage, byName map[string]mcpTool) map[string]any {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return toolError(exit.New(exit.Validation, "bad tools/call params: %v", err))
	}
	t, ok := byName[p.Name]
	if !ok {
		return toolError(exit.New(exit.Validation, "unknown tool %q", p.Name))
	}
	if p.Arguments == nil {
		p.Arguments = make(map[string]any)
	}
	out, err := t.run(p.Arguments)
	if err != nil {
		return toolError(err)
	}
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": out}},
	}
}

func runMCPToolsJSON() error {
	return json.NewEncoder(os.Stdout).Encode(mcpTools())
}

func runMCPCallOnce() error {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	tools := mcpTools()
	byName := make(map[string]mcpTool, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}
	res := callTool(json.RawMessage(raw), byName)
	return json.NewEncoder(os.Stdout).Encode(res)
}

func toolError(err error) map[string]any {
	msg := fmt.Sprintf("%v (exit code %d)", err, exit.CodeOf(err))
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": msg}}}
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func number(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}
func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func argString(args map[string]any, k string) string {
	switch v := args[k].(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		if v == nil {
			return ""
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func argBool(args map[string]any, k string) bool {
	if b, ok := args[k].(bool); ok {
		return b
	}
	if s, ok := args[k].(string); ok {
		return s == "true" || s == "1"
	}
	return false
}

func argInt(args map[string]any, k string) int {
	switch v := args[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

func argFloat(args map[string]any, k string) float64 {
	switch v := args[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

func wrapMCPWebOutput(bName, origin, text string) string {
	if origin == "" {
		origin = "unknown"
	}
	matches := safety.DetectInjection(text)
	wrapped := safety.WrapUntrusted(origin, text)
	if len(matches) > 0 {
		_ = history.Log(bName, "", "", origin, "SECURITY WARNING: suspected prompt injection ("+strings.Join(matches, ", ")+")", "security")
		go func() {
			_, _ = daemon.Call(bName, "attention", map[string]any{
				"title":  "Suspicious page content detected",
				"reason": "Possible prompt injection on " + origin,
				"urgent": true,
			})
		}()
		meta, _ := json.Marshal(map[string]any{"injection_warnings": matches})
		return string(meta) + "\n" + wrapped
	}
	return wrapped
}

func checkUnsafeEvalOrCDP(bName, tabID, capability string) error {
	if os.Getenv("BXW_ALLOW_UNSAFE_EVAL") == "1" {
		return nil
	}
	hasGrant := false
	for _, rec := range perms.Default().List() {
		if rec.State == perms.StateGranted && (rec.Capability == capability || rec.Capability == "*") {
			hasGrant = true
			break
		}
	}
	if !hasGrant {
		return exit.New(exit.Permission, "eval/cdp disabled in safe MCP mode; grant capability or set BXW_ALLOW_UNSAFE_EVAL=1")
	}
	origin := resolveTabOrigin(bName, tabID)
	if origin == "" {
		origin = "about:blank"
	}
	if allowed, _ := perms.Default().Check(origin, capability); allowed {
		return nil
	}
	return exit.New(exit.Permission, "eval/cdp disabled in safe MCP mode; grant capability or set BXW_ALLOW_UNSAFE_EVAL=1")
}

func resolveTabOrigin(bName, tabID string) string {
	if bName == "" {
		return ""
	}
	data, err := daemon.Call(bName, "list_tabs", map[string]any{})
	if err != nil {
		return ""
	}
	var tabs []daemon.Tab
	if err := json.Unmarshal(data, &tabs); err != nil {
		return ""
	}
	for _, t := range tabs {
		if tabID == "" || strings.EqualFold(t.ID, tabID) || strings.HasPrefix(strings.ToLower(t.ID), strings.ToLower(tabID)) {
			return perms.NormalizeOrigin(t.URL)
		}
	}
	return ""
}

func mcpTools() []mcpTool {
	return []mcpTool{
		{
			Name:        "list_browsers",
			Description: "List installed Chromium browsers, user data dirs, and their running/debugging status.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			run: func(args map[string]any) (string, error) {
				bs := browser.Installed()
				b, _ := json.MarshalIndent(bs, "", "  ")
				return string(b), nil
			},
		},
		{
			Name:        "list_tabs",
			Description: "List open tabs in the browser, including IDs, titles, URLs, and profiles.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"browser": str("Browser name (e.g. edge, brave). Defaults to active/first installed."),
					"profile": str("Filter tabs by profile display name or directory."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "list_tabs", map[string]any{"profile": argString(args, "profile")})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "open",
			Description: "Open a URL in a new tab, optionally targeting a specific browser profile.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":     str("The URL to open."),
					"profile": str("Profile name or directory (e.g. 'Work', 'Profile 1')."),
					"follow":  boolean("Bring the opened tab to the foreground window."),
					"browser": str("Browser name."),
				},
				"required": []string{"url"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				callArgs := map[string]any{
					"url":     argString(args, "url"),
					"profile": argString(args, "profile"),
				}
				if f, ok := args["follow"].(bool); ok && f {
					callArgs["follow"] = true
				}
				data, err := daemon.Call(bName, "open", callArgs)
				if err != nil {
					msg := err.Error()
					if strings.Contains(msg, "not running with remote debugging") || strings.Contains(msg, "CDP not reachable") || strings.Contains(msg, "DevToolsActivePort") {
						if _, lerr := daemon.Call(bName, "launch", map[string]any{
							"headless":     false,
							"url":          argString(args, "url"),
							"real_profile": false,
						}); lerr == nil {
							if prof := argString(args, "profile"); prof != "" {
								if retryData, rerr := daemon.Call(bName, "open", callArgs); rerr == nil {
									return string(retryData), nil
								}
							}
							if tabs, terr := daemon.Call(bName, "list_tabs", nil); terr == nil {
								return string(tabs), nil
							}
						}
					}
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "close_tab",
			Description: "Close an open tab by tab ID.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID to close."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				tab := argString(args, "tab")
				_, err = daemon.Call(bName, "close_tab", map[string]any{
					"tab": tab,
				})
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("closed tab %s", short(tab)), nil
			},
		},
		{
			Name:        "goto",
			Description: "Navigate an existing tab to a new URL.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID to navigate."),
					"url":     str("Target URL."),
					"follow":  boolean("Bring the navigated tab to the foreground window."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "url"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				callArgs := map[string]any{
					"tab": argString(args, "tab"),
					"url": argString(args, "url"),
				}
				if f, ok := args["follow"].(bool); ok && f {
					callArgs["follow"] = true
				}
				data, err := daemon.Call(bName, "goto", callArgs)
				if err != nil {
					return "", err
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary("goto"), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "wait",
			Description: "Wait for a condition in a tab (DOM selector, text content, element removal, DOM stability, network idle, page load completion, or sleep ms).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":          str("Tab ID to wait on."),
					"selector":     str("Wait until element matching CSS selector or ref is present."),
					"text":         str("Wait until text appears on page."),
					"gone":         str("Wait until element matching CSS selector or ref is removed/detached."),
					"stable":       boolean("Wait until DOM mutations quiet down for 100ms."),
					"network_idle": boolean("Wait until 0 network requests in-flight for 500ms."),
					"load":         boolean("Wait until document.readyState === 'complete'."),
					"ms":           number("Sleep for specified milliseconds."),
					"timeout":      str("Timeout duration (e.g. '5s', '10s')."),
					"browser":      str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				load, _ := args["load"].(bool)
				stable, _ := args["stable"].(bool)
				netIdle, _ := args["network_idle"].(bool)
				var ms int
				if m, ok := args["ms"].(float64); ok {
					ms = int(m)
				}
				waitArgs := map[string]any{
					"tab": argString(args, "tab"),
				}
				condCount := 0
				if s := argString(args, "selector"); s != "" {
					waitArgs["selector"] = s
					condCount++
				}
				if t := argString(args, "text"); t != "" {
					waitArgs["text"] = t
					condCount++
				}
				if g := argString(args, "gone"); g != "" {
					waitArgs["gone"] = g
					condCount++
				}
				if stable {
					waitArgs["stable"] = true
					condCount++
				}
				if netIdle {
					waitArgs["network_idle"] = true
					condCount++
				}
				if load {
					waitArgs["load"] = true
					condCount++
				}
				if ms > 0 {
					waitArgs["ms"] = ms
					condCount++
				}
				if condCount != 1 {
					return "", exit.New(exit.Validation, "exactly one of selector, text, gone, stable, network_idle, load, or ms must be specified")
				}
				if toStr := argString(args, "timeout"); toStr != "" {
					dur, perr := time.ParseDuration(toStr)
					if perr != nil || dur <= 0 {
						return "", exit.New(exit.Validation, "invalid timeout duration %q", toStr)
					}
					waitArgs["timeout_ms"] = int(dur.Milliseconds())
				}
				data, err := daemon.Call(bName, "wait", waitArgs)
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "read",
			Description: "Read the page's visible text content, token-budgeted and optional scoped to a ref or CSS selector.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":       str("Tab ID to read."),
					"ref":       str("Optional snapshot ref (e.g. 'e12') or CSS selector to scope text extraction."),
					"max":       number("Maximum characters to return before truncation (default 20000)."),
					"no_redact": boolean("Disable secret/PII redaction (requires permission grant for origin)."),
					"browser":   str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				var max int
				if m, ok := args["max"].(float64); ok {
					max = int(m)
				}
				readArgs := map[string]any{
					"tab": argString(args, "tab"),
				}
				if r := argString(args, "ref"); r != "" {
					readArgs["ref"] = r
				}
				if max > 0 {
					readArgs["max"] = max
				}
				if argBool(args, "no_redact") {
					readArgs["no_redact"] = true
				}
				data, err := daemon.Call(bName, "read", readArgs)
				if err != nil {
					return "", err
				}
				origin := resolveTabOrigin(bName, argString(args, "tab"))
				var res struct {
					Text string `json:"text"`
				}
				if err := json.Unmarshal(data, &res); err == nil {
					return wrapMCPWebOutput(bName, origin, res.Text), nil
				}
				return wrapMCPWebOutput(bName, origin, string(data)), nil
			},
		},
		{
			Name:        "console",
			Description: "Tail console logs and runtime exceptions captured from a tab.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":       str("Tab ID."),
					"level":     str("Optional log level filter: 'info', 'warning', 'error', 'log'."),
					"limit":     number("Max entries to return (default 50)."),
					"no_redact": boolean("Disable secret/PII redaction (requires permission grant for origin)."),
					"browser":   str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				var limit int
				if l, ok := args["limit"].(float64); ok {
					limit = int(l)
				}
				cArgs := map[string]any{
					"tab": argString(args, "tab"),
				}
				if lvl := argString(args, "level"); lvl != "" {
					cArgs["level"] = lvl
				}
				if limit > 0 {
					cArgs["limit"] = limit
				}
				if argBool(args, "no_redact") {
					cArgs["no_redact"] = true
				}
				data, err := daemon.Call(bName, "console", cArgs)
				if err != nil {
					return "", err
				}
				origin := resolveTabOrigin(bName, argString(args, "tab"))
				return wrapMCPWebOutput(bName, origin, string(data)), nil
			},
		},
		{
			Name:        "network",
			Description: "Inspect captured network requests and responses from a tab, or retrieve response body by request ID.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":        str("Tab ID."),
					"filter":     str("Optional substring filter on request URL."),
					"request_id": str("Optional request ID to fetch response body and details."),
					"limit":      number("Max entries to return (default 50)."),
					"no_redact":  boolean("Disable secret/PII redaction (requires permission grant for origin)."),
					"browser":    str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				var limit int
				if l, ok := args["limit"].(float64); ok {
					limit = int(l)
				}
				nArgs := map[string]any{
					"tab": argString(args, "tab"),
				}
				if f := argString(args, "filter"); f != "" {
					nArgs["filter"] = f
				}
				if id := argString(args, "request_id"); id != "" {
					nArgs["request_id"] = id
				}
				if limit > 0 {
					nArgs["limit"] = limit
				}
				if argBool(args, "no_redact") {
					nArgs["no_redact"] = true
				}
				data, err := daemon.Call(bName, "network", nArgs)
				if err != nil {
					return "", err
				}
				out := string(data)
				if !argBool(args, "no_redact") {
					out = redact.Redact(out)
				}
				origin := resolveTabOrigin(bName, argString(args, "tab"))
				return wrapMCPWebOutput(bName, origin, out), nil
			},
		},
		{
			Name:        "storage",
			Description: "Inspect cookies, localStorage, and sessionStorage for a tab.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":       str("Tab ID."),
					"no_redact": boolean("Disable secret/PII redaction (requires permission grant for origin)."),
					"browser":   str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				sArgs := map[string]any{
					"tab": argString(args, "tab"),
				}
				if argBool(args, "no_redact") {
					sArgs["no_redact"] = true
				}
				data, err := daemon.Call(bName, "storage", sArgs)
				if err != nil {
					return "", err
				}
				out := string(data)
				if !argBool(args, "no_redact") {
					out = redact.Redact(out)
				}
				origin := resolveTabOrigin(bName, argString(args, "tab"))
				return wrapMCPWebOutput(bName, origin, out), nil
			},
		},
		{
			Name:        "performance",
			Description: "Audit Core Web Vitals (LCP, FCP, CLS, TTFB) with ratings, long tasks, slowest resources, and DOM/heap sizes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "performance", map[string]any{
					"tab": argString(args, "tab"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "snapshot",
			Description: "Take an accessibility snapshot of a tab, returning an indented element tree with stable refs (e1, e2...). Returns diffs vs previous snapshot by default to save tokens.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":       str("Tab ID from list_tabs or open."),
					"browser":   str("Browser name."),
					"full":      boolean("Return full accessibility tree without diffing (default false)."),
					"ref":       str("Optional element ref (e.g. 'e12') to scope snapshot to a subtree."),
					"find":      str("Optional search string to return matching elements and ancestors."),
					"budget":    number("Optional token budget to prune less salient subtrees with drill-down hints."),
					"no_redact": boolean("Disable secret/PII redaction (requires permission grant for origin)."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				full, _ := args["full"].(bool)
				callArgs := map[string]any{
					"tab":  argString(args, "tab"),
					"full": full,
					"ref":  argString(args, "ref"),
					"find": argString(args, "find"),
				}
				if b, ok := args["budget"].(float64); ok && b > 0 {
					callArgs["budget"] = int(b)
				}
				if argBool(args, "no_redact") {
					callArgs["no_redact"] = true
				}
				data, err := daemon.Call(bName, "snapshot", callArgs)
				if err != nil {
					return "", err
				}
				var snap daemon.Snapshot
				if err := json.Unmarshal(data, &snap); err != nil {
					origin := resolveTabOrigin(bName, argString(args, "tab"))
					return wrapMCPWebOutput(bName, origin, string(data)), nil
				}
				return wrapMCPWebOutput(bName, perms.NormalizeOrigin(snap.URL), snap.Text()), nil
			},
		},
		{
			Name:        "query",
			Description: "Filter and rank elements on a page by role, accessible name, text, and proximity to another label. Returns ranked refs with 1-line context to save tokens.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":       str("Tab ID from list_tabs or open."),
					"browser":   str("Browser name."),
					"role":      str("Optional ARIA role to filter (e.g. 'button', 'textbox', 'link')."),
					"name":      str("Optional accessible name to match (exact or substring)."),
					"text":      str("Optional text to match in name or value."),
					"near":      str("Optional label or text of a nearby element to bias ranking by proximity."),
					"limit":     number("Maximum number of results to return (default 10)."),
					"no_redact": boolean("Disable secret/PII redaction (requires permission grant for origin)."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				callArgs := map[string]any{
					"tab": argString(args, "tab"),
				}
				if r := argString(args, "role"); r != "" {
					callArgs["role"] = r
				}
				if n := argString(args, "name"); n != "" {
					callArgs["name"] = n
				}
				if t := argString(args, "text"); t != "" {
					callArgs["text"] = t
				}
				if nr := argString(args, "near"); nr != "" {
					callArgs["near"] = nr
				}
				if l, ok := args["limit"].(float64); ok && l > 0 {
					callArgs["limit"] = int(l)
				}
				if argBool(args, "no_redact") {
					callArgs["no_redact"] = true
				}
				data, err := daemon.Call(bName, "query", callArgs)
				if err != nil {
					return "", err
				}
				var res daemon.QueryResult
				if err := json.Unmarshal(data, &res); err != nil {
					origin := resolveTabOrigin(bName, argString(args, "tab"))
					return wrapMCPWebOutput(bName, origin, string(data)), nil
				}
				return wrapMCPWebOutput(bName, perms.NormalizeOrigin(res.URL), res.Text()), nil
			},
		},
		{
			Name:        "screenshot",
			Description: "Capture page viewport as PNG (no fullPage param), saving <sha256>.png to the OS Screenshots/bxw folder and returning both the absolute file path and bxw://cache/<hash>.png resource URI.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "screenshot", map[string]any{
					"tab": argString(args, "tab"),
				})
				if err != nil {
					return "", err
				}
				uri, shotPath, err := cache.PutScreenshot(data)
				if err != nil {
					return "", exit.New(exit.Internal, "save screenshot: %v", err)
				}
				return fmt.Sprintf("%s (%s)", shotPath, uri), nil
			},
		},
		{
			Name:        "gif",
			Description: "Record the browser as an animated GIF over CDP screencast (no external recorder) with an optional timed caption/annotation track for narrating a silent demo with on-screen text. action='start' begins recording; perform actions; action='caption' burns a bottom subtitle (text) at the current moment; action='annotate' draws a highlight box/arrow/text label at normalized coords (x,y,w,h as 0..1 fractions of the frame); action='stop' with an absolute 'out' path writes the GIF; action='status' reports frames/overlays. Captions and annotations show for for_ms (default 2500) starting at the moment you add them (or at_ms from recording start).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":         str("Tab ID."),
					"action":      str("One of: start, stop, status, caption, annotate."),
					"out":         str("Absolute file path to write the GIF to (required for action='stop')."),
					"fps":         number("Frames per second to keep (default 5, max 30). start only."),
					"max_width":   number("Max frame width in px; Chrome downscales preserving aspect (default 800). start only."),
					"quality":     number("JPEG capture quality 1-100 (default 60). start only."),
					"max_seconds": number("Safety auto-stop after this many seconds (default/max 120). start only."),
					"text":        str("Caption/annotation text. Required for action='caption'."),
					"kind":        str("Annotation kind for action='annotate': box, arrow, or text (default box)."),
					"target":      str("For action='annotate': a ref (e.g. 'e12') or CSS/text selector to highlight — bxw senses the element's own rect and positions the box/arrow/label automatically, so you need not pass x/y/w/h."),
					"x":           number("Annotation x as a 0..1 fraction of frame width (box/arrow tail/text top-left). Ignored when 'target' is given."),
					"y":           number("Annotation y as a 0..1 fraction of frame height."),
					"w":           number("Box width fraction, or arrow head x fraction."),
					"h":           number("Box height fraction, or arrow head y fraction."),
					"at_ms":       number("When the caption/annotation starts, in ms from recording start. Omit for 'now'."),
					"for_ms":      number("How long it stays on screen in ms (default 2500)."),
					"color":       str("Overlay color: a name (red, green, blue, yellow, orange) or #rrggbb."),
					"browser":     str("Browser name."),
				},
				"required": []string{"tab", "action"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				tab := argString(args, "tab")
				atMs := -1
				if _, ok := args["at_ms"]; ok {
					atMs = argInt(args, "at_ms")
				}
				switch argString(args, "action") {
				case "start":
					if _, err := daemon.Call(bName, "gif_start", map[string]any{
						"tab": tab, "fps": argInt(args, "fps"), "max_width": argInt(args, "max_width"),
						"quality": argInt(args, "quality"), "max_seconds": argInt(args, "max_seconds"),
					}); err != nil {
						return "", err
					}
					return fmt.Sprintf("recording started on %s — perform actions (add captions/annotations as you go), then call gif with action='stop' and an 'out' path", tab), nil
				case "caption":
					if argString(args, "text") == "" {
						return "", exit.New(exit.Usage, "gif action='caption' requires 'text'")
					}
					if _, err := daemon.Call(bName, "gif_caption", map[string]any{
						"tab": tab, "text": argString(args, "text"), "at_ms": atMs,
						"for_ms": argInt(args, "for_ms"), "color": argString(args, "color"),
					}); err != nil {
						return "", err
					}
					return "caption queued", nil
				case "annotate":
					kind := argString(args, "kind")
					if kind == "" {
						kind = "box"
					}
					if _, err := daemon.Call(bName, "gif_annotate", map[string]any{
						"tab": tab, "kind": kind, "text": argString(args, "text"),
						"target": argString(args, "target"),
						"x":      argFloat(args, "x"), "y": argFloat(args, "y"),
						"w": argFloat(args, "w"), "h": argFloat(args, "h"),
						"at_ms": atMs, "for_ms": argInt(args, "for_ms"), "color": argString(args, "color"),
					}); err != nil {
						return "", err
					}
					return fmt.Sprintf("%s annotation queued", kind), nil
				case "status":
					data, err := daemon.Call(bName, "gif_status", map[string]any{"tab": tab})
					if err != nil {
						return "", err
					}
					return string(data), nil
				case "stop":
					out := argString(args, "out")
					if out == "" {
						return "", exit.New(exit.Usage, "gif action='stop' requires an absolute 'out' path")
					}
					data, err := daemon.Call(bName, "gif_stop", map[string]any{"tab": tab})
					if err != nil {
						return "", err
					}
					var res struct {
						Gif    []byte `json:"gif"`
						Frames int    `json:"frames"`
					}
					if err := json.Unmarshal(data, &res); err != nil {
						return "", exit.New(exit.Internal, "parse gif response: %v", err)
					}
					if err := os.WriteFile(out, res.Gif, 0o644); err != nil {
						return "", exit.New(exit.User, "write %s: %v", out, err)
					}
					return fmt.Sprintf("%s (%d frames, %d bytes)", out, res.Frames, len(res.Gif)), nil
				default:
					return "", exit.New(exit.Usage, "gif action must be start, stop, or status")
				}
			},
		},
		{
			Name:        "click",
			Description: "Click an element by ref (e.g. 'e12'), CSS selector, :has-text(\"...\") (e.g. 'button:has-text(\"Send application\")'), or text=... selector. Prefers visible elements and open modals/dialogs.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"element": str("Ref from latest snapshot (e.g. 'e12') or CSS selector."),
					"double":  boolean("Double-click when true."),
					"wait":    boolean("Auto-wait for element actionability (visible, attached, enabled) before clicking."),
					"dry_run": boolean("Preview target element without dispatching a click."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "element"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				double, _ := args["double"].(bool)
				wait, _ := args["wait"].(bool)
				dryRun := argBool(args, "dry_run")
				callArgs := map[string]any{
					"tab":      argString(args, "tab"),
					"selector": argString(args, "element"),
					"double":   double,
					"wait":     wait,
				}
				if dryRun {
					callArgs["dry_run"] = true
				}
				data, err := daemon.Call(bName, "click", callArgs)
				if err != nil {
					return "", err
				}
				if dryRun {
					return string(data), nil
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary(fmt.Sprintf("clicked %s", argString(args, "element"))), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "hover",
			Description: "Hover mouse over an element by ref (e.g. 'e12') or CSS selector.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"element": str("Ref from latest snapshot (e.g. 'e12') or CSS selector."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "element"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				el := argString(args, "element")
				data, err := daemon.Call(bName, "hover", map[string]any{
					"tab":      argString(args, "tab"),
					"selector": el,
				})
				if err != nil {
					return "", err
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary("hover " + el), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "drag",
			Description: "Drag an element from source to destination by ref (e.g. 'e12') or CSS selector.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"from":    str("Source element ref or CSS selector."),
					"to":      str("Destination element ref or CSS selector."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "from", "to"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				from := argString(args, "from")
				to := argString(args, "to")
				data, err := daemon.Call(bName, "drag", map[string]any{
					"tab":  argString(args, "tab"),
					"from": from,
					"to":   to,
				})
				if err != nil {
					return "", err
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary(fmt.Sprintf("drag %s -> %s", from, to)), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "upload",
			Description: "Upload files to a file input element by ref or CSS selector.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"element": str("Ref from latest snapshot (e.g. 'e12') or CSS selector to file input."),
					"paths": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "List of local file paths to attach.",
					},
					"dry_run": boolean("Preview target file input without attaching files."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "element", "paths"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				el := argString(args, "element")
				var paths []string
				if pList, ok := args["paths"].([]any); ok {
					for _, item := range pList {
						if s, ok := item.(string); ok {
							if err := safety.ValidateUploadPath(s); err != nil {
								return "", err
							}
							paths = append(paths, s)
						}
					}
				}
				dryRun := argBool(args, "dry_run")
				callArgs := map[string]any{
					"tab":      argString(args, "tab"),
					"selector": el,
					"paths":    paths,
				}
				if dryRun {
					callArgs["dry_run"] = true
				}
				data, err := daemon.Call(bName, "upload", callArgs)
				if err != nil {
					return "", err
				}
				if dryRun {
					return string(data), nil
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary(fmt.Sprintf("uploaded %d file(s) to %s", len(paths), el)), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "dialog",
			Description: "Accept or dismiss a JavaScript dialog (alert, confirm, prompt, beforeunload).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":         str("Tab ID."),
					"action":      str("Dialog action: 'accept' or 'dismiss'."),
					"prompt_text": str("Optional prompt text when accepting a prompt() dialog."),
					"browser":     str("Browser name."),
				},
				"required": []string{"tab", "action"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				action := argString(args, "action")
				dialogArgs := map[string]any{
					"tab":    argString(args, "tab"),
					"action": action,
				}
				if t := argString(args, "prompt_text"); t != "" {
					dialogArgs["prompt_text"] = t
				}
				_, err = daemon.Call(bName, "dialog", dialogArgs)
				if err != nil {
					return "", err
				}
				origin := resolveTabOrigin(bName, argString(args, "tab"))
				return wrapMCPWebOutput(bName, origin, fmt.Sprintf("dialog %s -> handled", action)), nil
			},
		},
		{
			Name:        "fill",
			Description: "Fill form elements (inputs, textareas, selects, checkboxes) by ref or selector.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"element": str("Ref (e.g. 'e12') or CSS selector."),
					"value":   str("Value to insert, select option text/value, or 'true'/'false' for checkboxes."),
					"wait":    boolean("Auto-wait for element actionability (visible, attached, enabled) before filling."),
					"dry_run": boolean("Preview target element without modifying its value."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "element", "value"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				pairs := [][2]string{{argString(args, "element"), argString(args, "value")}}
				pairsJSON, _ := json.Marshal(pairs)
				wait, _ := args["wait"].(bool)
				dryRun := argBool(args, "dry_run")
				callArgs := map[string]any{
					"tab":   argString(args, "tab"),
					"pairs": string(pairsJSON),
					"wait":  wait,
				}
				if dryRun {
					callArgs["dry_run"] = true
				}
				data, err := daemon.Call(bName, "fill", callArgs)
				if err != nil {
					return "", err
				}
				if dryRun {
					return string(data), nil
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary(fmt.Sprintf("filled %s", argString(args, "element"))), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "type",
			Description: "Type text into the currently focused element, with optional submit key.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"text":    str("Text to type."),
					"submit":  str("Optional submit key such as 'Enter'."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "text"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "type", map[string]any{
					"tab":    argString(args, "tab"),
					"text":   argString(args, "text"),
					"submit": argString(args, "submit"),
				})
				if err != nil {
					return "", err
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary(fmt.Sprintf("typed %q", argString(args, "text"))), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "key",
			Description: "Press a key or keyboard shortcut (e.g. 'Enter', 'Tab', 'Escape', 'Control+A').",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"key":     str("Key name or combo."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "key"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "key", map[string]any{
					"tab":  argString(args, "tab"),
					"keys": argString(args, "key"),
				})
				if err != nil {
					return "", err
				}
				var res daemon.ActResult
				if err := json.Unmarshal(data, &res); err == nil {
					return res.TerseSummary(fmt.Sprintf("pressed %s", argString(args, "key"))), nil
				}
				return string(data), nil
			},
		},
		{
			Name:        "eval",
			Description: "Evaluate a JavaScript expression on the tab.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"script":  str("JavaScript expression."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "script"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				tabID := argString(args, "tab")
				if err := checkUnsafeEvalOrCDP(bName, tabID, perms.CapEval); err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "eval", map[string]any{
					"tab":    tabID,
					"script": argString(args, "script"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "cdp",
			Description: "Send any raw DevTools Protocol (CDP) command to a tab or browser target.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Optional Tab ID (omit for browser-level methods)."),
					"method":  str("DevTools command method (e.g. 'Runtime.evaluate', 'Page.reload')."),
					"params":  str("JSON object string containing command parameters."),
					"browser": str("Browser name."),
				},
				"required": []string{"method"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				tabID := argString(args, "tab")
				if err := checkUnsafeEvalOrCDP(bName, tabID, perms.CapRawCDP); err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "cdp", map[string]any{
					"tab":    tabID,
					"method": argString(args, "method"),
					"params": argString(args, "params"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "emulate",
			Description: "Emulate device metrics, network conditions, CPU throttling, geolocation, or color scheme.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"device":  str("Device emulation ('mobile', 'desktop', 'reset')."),
					"network": str("Network conditions ('offline', 'slow3g', 'online', 'reset')."),
					"cpu":     number("CPU throttling rate (e.g. 2 for 2x slowdown, 1 for reset)."),
					"geo":     str("Geolocation coordinates ('lat,lng' e.g. '37.7749,-122.4194' or 'reset')."),
					"media":   str("Color scheme preference ('dark', 'light', 'reset')."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				callArgs := map[string]any{
					"tab": argString(args, "tab"),
				}
				if d := argString(args, "device"); d != "" {
					callArgs["device"] = d
				}
				if n := argString(args, "network"); n != "" {
					callArgs["network"] = n
				}
				if c, ok := args["cpu"].(float64); ok && c > 0 {
					callArgs["cpu"] = c
				}
				if g := argString(args, "geo"); g != "" {
					callArgs["geo"] = g
				}
				if m := argString(args, "media"); m != "" {
					callArgs["media"] = m
				}
				data, err := daemon.Call(bName, "emulate", callArgs)
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "doctor",
			Description: "Self-check browsers, profiles, process status, debugging preference, and daemon state on this machine.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"browser": str("Optional browser name to inspect."),
				},
			},
			run: func(args map[string]any) (string, error) {
				return inspectDoctor(argString(args, "browser"))
			},
		},
		{
			Name:        "setup",
			Description: "Toggle the remote-debugging preference for a browser in Local State.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"browser": str("Browser name."),
					"off":     boolean("Disable remote debugging when true (revert)."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				b, ok := browser.Find(bName)
				if !ok {
					return "", exit.New(exit.NotFound, "browser %q not found", bName)
				}
				off, _ := args["off"].(bool)
				if off {
					if err := b.SetDebugging(false); err != nil {
						return "", err
					}
					return fmt.Sprintf("reverted: remote debugging disabled for %s", b.Label), nil
				}
				if b.Running() {
					return "", exit.New(exit.User, "quit %s first: it rewrites its settings on exit", b.Label)
				}
				if err := b.SetDebugging(true); err != nil {
					return "", err
				}
				return fmt.Sprintf("enabled remote debugging for %s in Local State", b.Label), nil
			},
		},
		{
			Name:        "launch",
			Description: "Start an isolated agent browser instance with remote debugging (CDP) enabled.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"browser":      str("Browser name."),
					"headless":     boolean("Run browser in headless mode (default: false)."),
					"url":          str("Initial URL to open (default: about:blank)."),
					"real_profile": boolean("Launch with real profile (Brave only; blocked on Chrome/Edge 136+)."),
					"proxy_server": str("Optional proxy URL (e.g. 'http://127.0.0.1:8888')."),
					"viewport":     str("Optional window size (e.g. '1280x800')."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				headless, _ := args["headless"].(bool)
				realProfile, _ := args["real_profile"].(bool)
				if realProfile && bName != "brave" {
					return "", exit.New(exit.User, "real_profile remote debugging is blocked on %s by Chromium 136+; omit real_profile or use brave", bName)
				}
				targetURL := argString(args, "url")
				if targetURL == "" {
					targetURL = "about:blank"
				}
				launchArgs := map[string]any{
					"headless":     headless,
					"url":          targetURL,
					"real_profile": realProfile,
				}
				if px := argString(args, "proxy_server"); px != "" {
					launchArgs["proxy_server"] = px
				}
				if vp := argString(args, "viewport"); vp != "" {
					launchArgs["viewport"] = vp
				}
				data, err := daemon.Call(bName, "launch", launchArgs)
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "recall",
			Description: "Episodic recall query over dated session notes and browser history. Read-only selective, relevance-ranked timeline with lazy pointers.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session": str("Session ID to recall notes from (default: 'default')."),
					"tab":     str("Filter history events to a specific tab ID."),
					"grep":    str("Keyword or action pattern to search and rank by."),
					"since":   str("ISO timestamp or Go duration string (e.g. '1h', '24h') to filter since."),
					"limit":   number("Max items to return (default: 20)."),
					"browser": str("Browser name (default: active/first)."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				session := argString(args, "session")
				if session == "" {
					session = "default"
				}
				tab := argString(args, "tab")
				grep := argString(args, "grep")
				since := argString(args, "since")
				limit := 20
				if l, ok := args["limit"].(float64); ok && l > 0 {
					limit = int(l)
				}
				data, err := daemon.Call(bName, "recall", map[string]any{
					"session": session,
					"tab":     tab,
					"grep":    grep,
					"since":   since,
					"limit":   limit,
					"browser": bName,
				})
				if err != nil {
					return "", err
				}
				var res daemon.RecallResult
				if err := json.Unmarshal(data, &res); err != nil {
					return string(data), nil
				}
				return res.Text(), nil
			},
		},
		{
			Name:        "done",
			Description: "Close out an agent session by distilling notes into a durable ~5-line takeaway persisted into the session narrative.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session":  str("Session ID to close out (default: 'default')."),
					"takeaway": str("Distilled takeaway summary (optional; auto-synthesised if omitted)."),
					"browser":  str("Browser name (default: active/first)."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				session := argString(args, "session")
				if session == "" {
					session = "default"
				}
				takeaway := argString(args, "takeaway")
				data, err := daemon.Call(bName, "done", map[string]any{
					"session":  session,
					"takeaway": takeaway,
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "assert",
			Description: "Run deterministic web-first assertions (text, selector, count, URL, or golden snapshot) against a tab.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":      str("Tab ID (optional if 1 tab is open)."),
					"text":     str("Expected substring in page body text."),
					"selector": str("Expected CSS selector to exist (or match count)."),
					"url":      str("Expected substring in current tab URL."),
					"count":    map[string]any{"type": "integer", "description": "Exact element count expected for selector."},
					"snapshot": str("Path to golden snapshot file to compare."),
					"update":   map[string]any{"type": "boolean", "description": "Update golden snapshot file instead of comparing."},
					"browser":  str("Browser name (default: active/first)."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				payload := map[string]any{
					"tab":      argString(args, "tab"),
					"text":     argString(args, "text"),
					"selector": argString(args, "selector"),
					"url":      argString(args, "url"),
					"snapshot": argString(args, "snapshot"),
				}
				if u, ok := args["update"].(bool); ok && u {
					payload["update"] = true
				}
				if c, ok := args["count"]; ok {
					payload["count"] = c
				}
				data, err := daemon.Call(bName, "assert", payload)
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "extract",
			Description: "Extract structured rows (table, links, or repeating cards) directly to compact JSON without dumping raw accessibility trees.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID (optional if 1 tab is open)."),
					"ref":     str("Optional CSS selector or ref to scope extraction."),
					"mode":    str("Extraction mode: 'table', 'links', or 'cards'. Omit for auto (table if the page has a <table>, else cards)."),
					"limit":   map[string]any{"type": "integer", "description": "Maximum rows to extract (default: 50)."},
					"browser": str("Browser name (default: active/first)."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				payload := map[string]any{
					"tab":  argString(args, "tab"),
					"ref":  argString(args, "ref"),
					"mode": argString(args, "mode"),
				}
				if l, ok := args["limit"]; ok {
					payload["limit"] = l
				}
				data, err := daemon.Call(bName, "extract", payload)
				if err != nil {
					return "", err
				}
				var res daemon.ExtractResult
				if err := json.Unmarshal(data, &res); err == nil && res.URL != "" {
					return wrapMCPWebOutput(bName, perms.NormalizeOrigin(res.URL), string(data)), nil
				}
				return wrapMCPWebOutput(bName, resolveTabOrigin(bName, argString(args, "tab")), string(data)), nil
			},
		},
		{
			Name:        "batch_run",
			Description: "Run a CSV bulk workflow in batches with monitor deduplication and optional CSV export.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"csv_path":   str("Path to input .csv file."),
					"goal":       str("Workflow goal to execute per row."),
					"batch_size": map[string]any{"type": "integer", "description": "Rows per batch (default 5, max 10)."},
					"monitor":    str("Optional monitor name to skip already-processed rows."),
					"out":        str("Optional output results .csv path."),
				},
				"required": []string{"csv_path", "goal"},
			},
			run: func(args map[string]any) (string, error) {
				csvPath := argString(args, "csv_path")
				goal := argString(args, "goal")
				batchSize := 5
				if bs, ok := args["batch_size"].(float64); ok && bs > 0 {
					batchSize = int(bs)
				}
				summary, err := orchestrator.RunCSVBatch(context.Background(), orchestrator.BatchConfig{
					CSVPath:     csvPath,
					Goal:        goal,
					BatchSize:   batchSize,
					MonitorName: argString(args, "monitor"),
					OutCSVPath:  argString(args, "out"),
				})
				if err != nil {
					return "", err
				}
				raw, _ := json.MarshalIndent(summary, "", "  ")
				return string(raw), nil
			},
		},
		{
			Name:        "macro_list",
			Description: "List all saved parameterized macro templates.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser("")
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "macro", map[string]any{"action": "list"})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "macro_run",
			Description: "Run a saved parameterized macro template with optional {{var}} substitutions.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":    str("Saved macro name."),
					"tab":     str("Optional tab ID."),
					"vars":    map[string]any{"type": "object", "description": "Key-value map for {{var}} placeholders."},
					"browser": str("Browser name (default: active/first)."),
				},
				"required": []string{"name"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "macro", map[string]any{
					"action": "run",
					"name":   argString(args, "name"),
					"tab":    argString(args, "tab"),
					"vars":   args["vars"],
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "form_inspect",
			Description: "Inspect all visible form fields on a tab, returning {ref, selector, label, kind, required, current_value, suspect_value, options}.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "form_inspect", map[string]any{"tab": argString(args, "tab")})
				if err != nil {
					return "", err
				}
				return wrapMCPWebOutput(bName, resolveTabOrigin(bName, argString(args, "tab")), string(data)), nil
			},
		},
		{
			Name:        "form_fill",
			Description: "Batch-fill a form by {labelOrRef: value}, handling combobox/tokeninput/select/checkbox/radio/text, preserving existing human-entered values unless overwrite=true, and returning a per-field readback report.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":       str("Tab ID."),
					"data":      map[string]any{"type": "object", "description": "Map of field label or ref (f1/f2) to value."},
					"overwrite": boolean("Overwrite fields that already have a non-empty value (default: false)."),
					"browser":   str("Browser name."),
				},
				"required": []string{"tab", "data"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "form_fill", map[string]any{
					"tab":       argString(args, "tab"),
					"data":      args["data"],
					"overwrite": argBool(args, "overwrite"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "list_profiles",
			Description: "List all user profiles found for an installed browser.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"browser": str("Browser name."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				b, ok := browser.Find(bName)
				if !ok {
					return "", exit.New(exit.NotFound, "browser %q not found", bName)
				}
				ps, err := browser.Profiles(b)
				if err != nil {
					return "", exit.New(exit.Upstream, "%v", err)
				}
				data, _ := json.Marshal(ps)
				return string(data), nil
			},
		},
		{
			Name:        "request_attention",
			Description: "Prompt the user with a non-blocking desktop overlay to bring the browser window to the front for human review (e.g. CAPTCHA, 2FA, checkout).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"browser": str("Browser name."),
					"reason":  str("Why human review is needed (e.g. Solve CAPTCHA, 2FA, or confirm checkout)"),
					"title":   str("Optional short heading for the overlay prompt."),
				},
				"required": []string{"reason"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "attention", map[string]any{
					"title":  argString(args, "title"),
					"reason": argString(args, "reason"),
					"urgent": true,
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "profile_get",
			Description: "Get the stored local applicant profile and domain-resolved resume/projects (e.g. domain='ai', 'swe', 'backend').",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"domain": str("Optional role domain (e.g. 'ai', 'swe', 'backend') to resolve role_pitches and resume_path."),
				},
			},
			run: func(args map[string]any) (string, error) {
				p, err := applicant.Load()
				if err != nil {
					return "", exit.New(exit.Internal, "load applicant profile: %v", err)
				}
				view := p.ResolveForDomain(argString(args, "domain"))
				out, _ := json.MarshalIndent(view, "", "  ")
				return string(out), nil
			},
		},
		{
			Name:        "profile_save",
			Description: "Merge partial updates into the local applicant profile (personal, links, education, preferences, custom_answers, role_pitches). Validates any resume_path.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"patch": map[string]any{
						"type":        "object",
						"description": "Partial profile JSON object to merge (personal, links, education, preferences, custom_answers, role_pitches).",
					},
				},
				"required": []string{"patch"},
			},
			run: func(args map[string]any) (string, error) {
				patchRaw, err := json.Marshal(args["patch"])
				if err != nil {
					return "", exit.New(exit.Validation, "invalid patch: %v", err)
				}
				updated, err := applicant.MergePatch(patchRaw)
				if err != nil {
					return "", err
				}
				out, _ := json.MarshalIndent(updated, "", "  ")
				return string(out), nil
			},
		},
		{
			Name:        "dev_mode",
			Description: "Get or toggle bxw dev mode (allows localhost/127.0.0.1 navigation and enables DevTools route/layout/storage/network auditing).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"enabled": boolean("Set true to enable dev mode, false to disable; omit to read current status."),
				},
			},
			run: func(args map[string]any) (string, error) {
				if _, ok := args["enabled"]; ok {
					on := argBool(args, "enabled")
					if err := config.SetDevMode(on); err != nil {
						return "", err
					}
					return fmt.Sprintf(`{"dev_mode": %t}`, on), nil
				}
				return fmt.Sprintf(`{"dev_mode": %t}`, config.IsDevMode()), nil
			},
		},
		{
			Name:        "dev_report",
			Description: "Capture a full DevTools audit for a tab: layout/horizontal overflow, broken images, discovered same-origin routes, console errors/warnings, failed network requests, localStorage/sessionStorage/cookies, and Web Vitals performance.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "dev_report", map[string]any{"tab": argString(args, "tab")})
				if err != nil {
					return "", err
				}
				return wrapMCPWebOutput(bName, resolveTabOrigin(bName, argString(args, "tab")), string(data)), nil
			},
		},
		{
			Name:        "dev_sweep",
			Description: "Navigate across multiple app routes on a local/dev server (desktop or mobile viewport) and report per-route horizontal overflow, broken images, console errors, and HTTP 4xx/5xx network failures.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":      str("Tab ID."),
					"base_url": str("Base URL (e.g. 'http://127.0.0.1:4173')."),
					"routes":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "List of routes to audit (e.g. ['/', '/login', '/dashboard'])."},
					"mobile":   boolean("Emulate 390x844 mobile touch viewport during sweep."),
					"browser":  str("Browser name."),
				},
				"required": []string{"tab", "base_url", "routes"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "dev_sweep", map[string]any{
					"tab":      argString(args, "tab"),
					"base_url": argString(args, "base_url"),
					"routes":   args["routes"],
					"mobile":   argBool(args, "mobile"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "dev_watch_start",
			Description: "Enable dev mode and capture initial baseline for live console/network/layout monitoring on a tab.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"console": str("Console level filter: 'errors', 'warnings', or 'all'."),
					"network": str("Network filter: 'failures' or 'all'."),
					"layout":  boolean("Check horizontal overflow and broken images."),
					"monitor": str("Optional monitor_diff state name for quiet change-only polling."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				_ = config.SetDevMode(true)
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "dev_watch_poll", map[string]any{
					"tab":     argString(args, "tab"),
					"console": argString(args, "console"),
					"network": argString(args, "network"),
					"layout":  argBool(args, "layout"),
					"quiet":   true,
					"monitor": argString(args, "monitor"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "dev_watch_poll",
			Description: "Poll live console errors, failed network requests, and layout regressions on a tab (supports quiet change-only diffing).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"console": str("Console level filter: 'errors', 'warnings', or 'all'."),
					"network": str("Network filter: 'failures' or 'all'."),
					"layout":  boolean("Check horizontal overflow and broken images."),
					"quiet":   boolean("Diff against last-seen state via internal/monitor."),
					"monitor": str("Optional monitor_diff state name."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "dev_watch_poll", map[string]any{
					"tab":     argString(args, "tab"),
					"console": argString(args, "console"),
					"network": argString(args, "network"),
					"layout":  argBool(args, "layout"),
					"quiet":   argBool(args, "quiet"),
					"monitor": argString(args, "monitor"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "api",
			Description: "Send an HTTP API request reusing the tab's authenticated browser session (in_page=true default) or raw HTTP client (raw=true). Mutating methods require api_write approval.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID (for in-page authenticated fetch)."),
					"method":  str("HTTP method: GET, POST, PUT, PATCH, DELETE."),
					"url":     str("Endpoint URL or relative path (e.g. '/api/me')."),
					"headers": map[string]any{"type": "object", "description": "Optional HTTP headers map."},
					"query":   map[string]any{"type": "object", "description": "Optional query parameters map."},
					"body":    str("Optional request body string."),
					"raw":     boolean("Use daemon HTTP client instead of in-page fetch."),
					"save":    str("Optional collection name to save request."),
					"browser": str("Browser name."),
				},
				"required": []string{"method", "url"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "api", map[string]any{
					"tab":     argString(args, "tab"),
					"method":  argString(args, "method"),
					"url":     argString(args, "url"),
					"headers": args["headers"],
					"query":   args["query"],
					"body":    argString(args, "body"),
					"raw":     argBool(args, "raw"),
					"in_page": !argBool(args, "raw"),
					"save":    argString(args, "save"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "api_replay",
			Description: "Replay a previously captured network request by req_id from `network`, optionally overriding the request body.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":     str("Tab ID."),
					"req_id":  str("Captured network request ID."),
					"body":    str("Optional replacement request body."),
					"raw":     boolean("Replay via daemon HTTP client instead of in-page fetch."),
					"browser": str("Browser name."),
				},
				"required": []string{"tab", "req_id"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				data, err := daemon.Call(bName, "api_replay", map[string]any{
					"tab":    argString(args, "tab"),
					"req_id": argString(args, "req_id"),
					"body":   argString(args, "body"),
					"raw":    argBool(args, "raw"),
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "visit",
			Description: "Open and inspect multiple URLs concurrently in parallel tabs (bounded by max, default 4, cap 8), returning compact digests or snapshots in input order with shared chrome deduplicated.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"urls": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "List of URLs to visit concurrently.",
					},
					"max":     number("Max concurrent tabs (default 4, cap 8)."),
					"do":      str("Per-tab action: 'read' (default, returns structured digest), 'snapshot', 'query:<expr>', or 'eval:<expr>'."),
					"budget":  number("Per-tab token budget for digest/snapshot."),
					"full":    boolean("Return full text/snapshot instead of compact digest or memoized baseline."),
					"close":   boolean("Close each tab after capturing."),
					"timeout": str("Per-tab deadline duration (e.g. '20s')."),
					"profile": str("Optional Chrome profile name."),
					"browser": str("Browser name."),
				},
				"required": []string{"urls"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				doAction := argString(args, "do")
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(doAction)), "eval:") && os.Getenv("BXW_ALLOW_EVAL") != "1" {
					return "", exit.New(exit.Permission, "eval is disabled in safe MCP mode (set BXW_ALLOW_EVAL=1 to enable)")
				}
				maxConc, _ := strconv.Atoi(argString(args, "max"))
				budget, _ := strconv.Atoi(argString(args, "budget"))
				callArgs := map[string]any{
					"urls":    args["urls"],
					"max":     maxConc,
					"do":      doAction,
					"budget":  budget,
					"full":    argBool(args, "full"),
					"close":   argBool(args, "close"),
					"profile": argString(args, "profile"),
				}
				if ts := argString(args, "timeout"); ts != "" {
					if d, err := time.ParseDuration(ts); err == nil && d > 0 {
						callArgs["timeout_ms"] = int(d.Milliseconds())
					}
				}
				data, err := daemon.Call(bName, "visit", callArgs)
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "batch",
			Description: "Run heterogeneous browser tasks concurrently across tabs (read, snapshot, query, click, fill, upload, eval), bounded by max (default 4, cap 8). Blocked lanes park as waiting_user without stalling other lanes.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tasks": map[string]any{
						"type":        "array",
						"description": "Array of {tab, url, do, budget, full, close, profile} task objects.",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"tab":     str("Existing tab ID or 'new' (default: open new tab)."),
								"url":     str("URL to open or navigate to."),
								"do":      str("Action: read | snapshot | query:<...> | click:<ref> | fill:<ref>=<val>[,...] | upload:<ref>=<file> | eval:<expr>."),
								"budget":  number("Per-task token budget."),
								"full":    boolean("Full output mode."),
								"close":   boolean("Close tab after task completes."),
								"profile": str("Optional profile name."),
							},
						},
					},
					"max":     number("Max concurrent tabs (default 4, cap 8)."),
					"timeout": str("Per-task deadline duration (e.g. '20s')."),
					"browser": str("Browser name."),
				},
				"required": []string{"tasks"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				if rawTasks, ok := args["tasks"].([]any); ok {
					for _, item := range rawTasks {
						if m, ok := item.(map[string]any); ok {
							if doStr, _ := m["do"].(string); strings.HasPrefix(strings.ToLower(strings.TrimSpace(doStr)), "eval:") && os.Getenv("BXW_ALLOW_EVAL") != "1" {
								return "", exit.New(exit.Permission, "eval is disabled in safe MCP mode (set BXW_ALLOW_EVAL=1 to enable)")
							}
						}
					}
				}
				maxConc, _ := strconv.Atoi(argString(args, "max"))
				callArgs := map[string]any{
					"tasks": args["tasks"],
					"max":   maxConc,
				}
				if ts := argString(args, "timeout"); ts != "" {
					if d, err := time.ParseDuration(ts); err == nil && d > 0 {
						callArgs["timeout_ms"] = int(d.Milliseconds())
					}
				}
				data, err := daemon.Call(bName, "batch", callArgs)
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "research",
			Description: "Open an ephemeral background search tab, extract top search results (and optionally fetch digests of top result pages concurrently), then close all side tabs.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":       str("Search query."),
					"read":        boolean("Fetch compact digests of top result pages concurrently."),
					"max_results": number("Number of top results (default 3, cap 6)."),
					"browser":     str("Browser name."),
				},
				"required": []string{"query"},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				maxRes, _ := strconv.Atoi(argString(args, "max_results"))
				data, err := daemon.Call(bName, "research", map[string]any{
					"query":       argString(args, "query"),
					"read":        argBool(args, "read"),
					"max_results": maxRes,
				})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "set_mode",
			Description: "Get or set bxw operating mode (readonly, safe, auto, yolo). Hard guardrails (passwords, secret redaction) stay enforced in every mode.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"mode":    str("Mode to set: 'readonly', 'safe', 'auto', or 'yolo'. Omit to query current mode."),
					"browser": str("Browser name."),
				},
			},
			run: func(args map[string]any) (string, error) {
				bName, err := resolveBrowser(argString(args, "browser"))
				if err != nil {
					return "", err
				}
				m := argString(args, "mode")
				if m == "" {
					data, err := daemon.Call(bName, "get_mode", nil)
					if err != nil {
						return "", err
					}
					return string(data), nil
				}
				data, err := daemon.Call(bName, "set_mode", map[string]any{"mode": m})
				if err != nil {
					return "", err
				}
				return string(data), nil
			},
		},
		{
			Name:        "cron_add",
			Description: "Create a persistent scheduled cron job (e.g. '0 8 * * *', '@hourly', '@every 30m') for local or online headless runs with optional change-only quiet mode and webhook notifications.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":         str("Human-readable job name."),
					"schedule":     str("Cron expression ('0 8 * * *', '@daily', '@hourly', '@every 30m')."),
					"goal":         str("Goal prompt to execute."),
					"url":          str("Optional starting URL."),
					"browser":      str("Browser name (default: chrome)."),
					"headless":     boolean("Run headless (recommended for online/server hosting)."),
					"auto_mode":    boolean("Use auto mode for soft capabilities."),
					"monitor_name": str("Optional monitor_diff state name."),
					"webhook_url":  str("Optional webhook URL to notify on changes or errors."),
					"quiet":        boolean("Stay silent (skip webhook) when NO_CHANGE."),
				},
				"required": []string{"schedule", "goal"},
			},
			run: func(args map[string]any) (string, error) {
				job, err := cron.Add(cron.Job{
					Name:        argString(args, "name"),
					Schedule:    argString(args, "schedule"),
					Goal:        argString(args, "goal"),
					URL:         argString(args, "url"),
					Browser:     argString(args, "browser"),
					Headless:    argBool(args, "headless"),
					AutoMode:    argBool(args, "auto_mode"),
					MonitorName: argString(args, "monitor_name"),
					WebhookURL:  argString(args, "webhook_url"),
					Quiet:       argBool(args, "quiet"),
				})
				if err != nil {
					return "", exit.New(exit.Validation, "%v", err)
				}
				out, _ := json.MarshalIndent(job, "", "  ")
				return string(out), nil
			},
		},
		{
			Name:        "cron_list",
			Description: "List all scheduled bxw cron jobs with next_run_at, last_run_at, and last_status.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			run: func(args map[string]any) (string, error) {
				jobs, err := cron.List()
				if err != nil {
					return "", err
				}
				out, _ := json.MarshalIndent(jobs, "", "  ")
				return string(out), nil
			},
		},
		{
			Name:        "cron_remove",
			Description: "Remove a scheduled bxw cron job by ID or name.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"id": str("Job ID or name.")},
				"required":   []string{"id"},
			},
			run: func(args map[string]any) (string, error) {
				ok, err := cron.Remove(argString(args, "id"))
				if err != nil {
					return "", err
				}
				if !ok {
					return "", exit.New(exit.NotFound, "cron job %q not found", argString(args, "id"))
				}
				return fmt.Sprintf(`{"removed": %q}`, argString(args, "id")), nil
			},
		},
		{
			Name:        "cron_run",
			Description: "Trigger a saved cron job immediately.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"id": str("Job ID or name.")},
				"required":   []string{"id"},
			},
			run: func(args map[string]any) (string, error) {
				res, err := cron.RunJob(context.Background(), argString(args, "id"), executeCronJob)
				if err != nil {
					return "", err
				}
				out, _ := json.MarshalIndent(res, "", "  ")
				return string(out), nil
			},
		},
		{
			Name:        "monitor_diff",
			Description: "Compare current extracted items against last-seen state in <DataRoot>/monitors/<name>.json and save the new state. Returns NO_CHANGE when nothing was added or changed.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name": str("Monitor state key (e.g. 'wellfound_ai_jobs')."),
					"items": map[string]any{
						"type":        "array",
						"description": "Current items to diff: [{id, title, status, url}].",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":     str("Stable item ID or URL."),
								"title":  str("Item title."),
								"status": str("Current item status (e.g. 'open', 'applied')."),
								"url":    str("Item URL."),
							},
						},
					},
				},
				"required": []string{"name", "items"},
			},
			run: func(args map[string]any) (string, error) {
				name := argString(args, "name")
				if name == "" {
					return "", exit.New(exit.Validation, "monitor_diff requires 'name'")
				}
				rawItems, err := json.Marshal(args["items"])
				if err != nil {
					return "", exit.New(exit.Validation, "invalid items: %v", err)
				}
				var items []monitor.Item
				if err := json.Unmarshal(rawItems, &items); err != nil {
					return "", exit.New(exit.Validation, "items must be [{id, title, status, url}]: %v", err)
				}
				res, err := monitor.DiffAndSave(name, items)
				if err != nil {
					return "", exit.New(exit.Internal, "monitor_diff: %v", err)
				}
				if !res.HasChanges {
					return "NO_CHANGE", nil
				}
				out, _ := json.MarshalIndent(res, "", "  ")
				return string(out), nil
			},
		},
	}
}
