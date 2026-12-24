package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"bxw/internal/browser"
	"bxw/internal/exit"
	"bxw/internal/osport"
	"bxw/internal/perms"
	"bxw/internal/redact"
	"bxw/internal/safety"
)

// APIRequestParams configures `bxw api` execution.
type APIRequestParams struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Query   map[string]string `json:"query,omitempty"`
	Body    string            `json:"body,omitempty"`
	InPage  bool              `json:"in_page"`
	Raw     bool              `json:"raw,omitempty"`
	SaveAs  string            `json:"save,omitempty"`
}

// APIResponse captures status, headers, timing, and redacted body.
type APIResponse struct {
	Method     string            `json:"method"`
	URL        string            `json:"url"`
	Status     int               `json:"status"`
	DurationMs int64             `json:"duration_ms"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body"`
	InPage     bool              `json:"in_page"`
}

var safeAPINameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func apiCollectionsDir() string {
	d := filepath.Join(osport.Current().DataRoot(), "api")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func isMutatingMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "", "GET", "HEAD", "OPTIONS":
		return false
	default:
		return true
	}
}

func parseHeaderInput(raw any) map[string]string {
	out := map[string]string{}
	switch v := raw.(type) {
	case map[string]any:
		for k, val := range v {
			out[k] = fmt.Sprint(val)
		}
	case map[string]string:
		return v
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return out
		}
		if strings.HasPrefix(s, "{") && json.Unmarshal([]byte(s), &out) == nil {
			return out
		}
		for _, line := range strings.Split(s, "\n") {
			if idx := strings.IndexByte(line, ':'); idx > 0 {
				k := strings.TrimSpace(line[:idx])
				val := strings.TrimSpace(line[idx+1:])
				if k != "" {
					out[k] = val
				}
			}
		}
	}
	return out
}

func appendQueryParams(rawURL string, query map[string]string) string {
	if len(query) == 0 {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	for k, v := range query {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func prettyRedactBody(body string) string {
	trim := strings.TrimSpace(body)
	if (strings.HasPrefix(trim, "{") || strings.HasPrefix(trim, "[")) && json.Valid([]byte(trim)) {
		var buf bytes.Buffer
		if json.Indent(&buf, []byte(trim), "", "  ") == nil {
			body = buf.String()
		}
	}
	return redact.Redact(body)
}

func (d *Daemon) apiRequest(tabID string, params APIRequestParams, timeout time.Duration) (APIResponse, error) {
	method := strings.ToUpper(strings.TrimSpace(params.Method))
	if method == "" {
		method = "GET"
	}
	targetURL := appendQueryParams(strings.TrimSpace(params.URL), params.Query)
	if targetURL == "" {
		return APIResponse{}, exit.New(exit.Validation, "api requires a URL")
	}
	if err := safety.CheckRemoteLocalExfil(targetURL, params.Body); err != nil {
		return APIResponse{}, err
	}

	if !params.Raw && !params.InPage {
		params.InPage = true
	}

	if params.SaveAs != "" {
		_ = SaveAPICollection(params.SaveAs, []APIRequestParams{params})
	}

	start := time.Now()
	if params.Raw || tabID == "" {
		if err := browser.CheckURL(targetURL); err != nil {
			return APIResponse{}, err
		}
		if isMutatingMethod(method) {
			if !d.waitForInteractiveApproval(context.Background(), targetURL, "Blocked API write", fmt.Sprintf("Blocked %s %s", method, targetURL), perms.CapApiWrite) {
				return APIResponse{}, exit.New(exit.Permission, "blocked %s %s: run bxw perms grant %s %s", method, targetURL, perms.NormalizeOrigin(targetURL), perms.CapApiWrite)
			}
		}
		req, err := http.NewRequestWithContext(context.Background(), method, targetURL, strings.NewReader(params.Body))
		if err != nil {
			return APIResponse{}, exit.New(exit.Validation, "build request: %v", err)
		}
		for k, v := range params.Headers {
			req.Header.Set(k, v)
		}
		if params.Body != "" && req.Header.Get("Content-Type") == "" {
			req.Header.Set("Content-Type", "application/json")
		}
		client := &http.Client{
			Timeout: timeout,
			CheckRedirect: func(r *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return fmt.Errorf("stopped after 10 redirects")
				}
				return browser.CheckURL(r.URL.String())
			},
		}
		resp, err := client.Do(req)
		if err != nil {
			return APIResponse{}, exit.New(exit.Upstream, "api request failed: %v", err)
		}
		defer resp.Body.Close()
		rawBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		hdrs := make(map[string]string, len(resp.Header))
		for k, vals := range resp.Header {
			hdrs[k] = redact.Redact(strings.Join(vals, ", "))
		}
		return APIResponse{
			Method:     method,
			URL:        targetURL,
			Status:     resp.StatusCode,
			DurationMs: time.Since(start).Milliseconds(),
			Headers:    hdrs,
			Body:       prettyRedactBody(string(rawBytes)),
			InPage:     false,
		}, nil
	}

	// In-page fetch() using the tab's authenticated cookies and origin
	sess, err := d.tabSession(tabID)
	if err != nil {
		return APIResponse{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := sess.ensureAlive(ctx); err != nil {
		return APIResponse{}, err
	}

	curURL, _ := sess.location(ctx)
	if strings.HasPrefix(targetURL, "http://") || strings.HasPrefix(targetURL, "https://") {
		if err := browser.CheckURL(targetURL); err != nil {
			return APIResponse{}, err
		}
	}
	if isMutatingMethod(method) {
		gateURL := curURL
		if strings.HasPrefix(targetURL, "http://") || strings.HasPrefix(targetURL, "https://") {
			gateURL = targetURL
		}
		if !d.waitForInteractiveApproval(ctx, gateURL, "Blocked API write", fmt.Sprintf("Blocked %s %s", method, targetURL), perms.CapApiWrite) {
			return APIResponse{}, exit.New(exit.Permission, "blocked %s %s: run bxw perms grant %s %s", method, targetURL, perms.NormalizeOrigin(gateURL), perms.CapApiWrite)
		}
	}

	credMode := "include"
	if (strings.HasPrefix(targetURL, "http://") || strings.HasPrefix(targetURL, "https://")) &&
		perms.NormalizeOrigin(targetURL) != perms.NormalizeOrigin(curURL) {
		credMode = "same-origin"
	}

	hdrsJSON, _ := json.Marshal(params.Headers)
	methodJSON, _ := json.Marshal(method)
	urlJSON, _ := json.Marshal(targetURL)
	bodyJSON, _ := json.Marshal(params.Body)
	hasBody := params.Body != "" && method != "GET" && method != "HEAD"

	js := fmt.Sprintf(`(async () => {
		const opts = { method: %s, credentials: %q, headers: %s || {} };
		if (%t) {
			if (!Object.keys(opts.headers).some(k => k.toLowerCase() === "content-type")) {
				opts.headers["Content-Type"] = "application/json";
			}
			opts.body = %s;
		}
		const r = await fetch(%s, opts);
		const txt = await r.text();
		const hdrs = {};
		r.headers.forEach((v, k) => { hdrs[k] = v; });
		return { status: r.status, url: r.url || %s, headers: hdrs, body: txt };
	})()`, string(methodJSON), credMode, string(hdrsJSON), hasBody, string(bodyJSON), string(urlJSON), string(urlJSON))

	var out struct {
		Status  int               `json:"status"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
	}
	if err := sess.eval(ctx, js, &out); err != nil {
		return APIResponse{}, exit.New(exit.Upstream, "in-page fetch: %v", err)
	}
	for k, v := range out.Headers {
		out.Headers[k] = redact.Redact(v)
	}
	return APIResponse{
		Method:     method,
		URL:        out.URL,
		Status:     out.Status,
		DurationMs: time.Since(start).Milliseconds(),
		Headers:    out.Headers,
		Body:       prettyRedactBody(out.Body),
		InPage:     true,
	}, nil
}

func (d *Daemon) apiReplay(tabID, reqID, overrideBody string, inPage bool, timeout time.Duration) (APIResponse, error) {
	raw, err := d.network(tabID, "", reqID, 500)
	if err != nil {
		return APIResponse{}, err
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return APIResponse{}, exit.New(exit.NotFound, "request %q not found in network buffer", reqID)
	}
	method, _ := m["method"].(string)
	reqURL, _ := m["url"].(string)
	body, _ := m["post_data"].(string)
	if overrideBody != "" {
		body = overrideBody
	}
	hdrs := parseHeaderInput(m["headers"])
	return d.apiRequest(tabID, APIRequestParams{
		Method:  method,
		URL:     reqURL,
		Headers: hdrs,
		Body:    body,
		InPage:  inPage,
	}, timeout)
}

// SaveAPICollection persists a named API request collection under <DataRoot>/api/<name>.json.
func SaveAPICollection(name string, items []APIRequestParams) error {
	clean := safeAPINameRe.ReplaceAllString(strings.TrimSpace(name), "_")
	if clean == "" {
		return exit.New(exit.Validation, "collection name is required")
	}
	raw, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(apiCollectionsDir(), clean+".json"), raw, 0o644)
}

// ListAPICollections returns saved API collection names.
func ListAPICollections() ([]string, error) {
	entries, err := os.ReadDir(apiCollectionsDir())
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			out = append(out, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
	return out, nil
}

// LoadAPICollection loads saved requests for a collection.
func LoadAPICollection(name string) ([]APIRequestParams, error) {
	clean := safeAPINameRe.ReplaceAllString(strings.TrimSpace(name), "_")
	raw, err := os.ReadFile(filepath.Join(apiCollectionsDir(), clean+".json"))
	if err != nil {
		return nil, err
	}
	var items []APIRequestParams
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

// RemoveAPICollection deletes a saved collection.
func RemoveAPICollection(name string) error {
	clean := safeAPINameRe.ReplaceAllString(strings.TrimSpace(name), "_")
	return os.Remove(filepath.Join(apiCollectionsDir(), clean+".json"))
}
