package daemon

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"bxw/internal/exit"
	"bxw/internal/monitor"
)

// DevLayoutAudit captures viewport, horizontal overflow, broken images, and same-origin routes.
type DevLayoutAudit struct {
	URL                string   `json:"url"`
	Title              string   `json:"title"`
	ViewportWidth      int      `json:"viewport_width"`
	ViewportHeight     int      `json:"viewport_height"`
	ScrollWidth        int      `json:"scroll_width"`
	ScrollHeight       int      `json:"scroll_height"`
	HorizontalOverflow bool     `json:"horizontal_overflow"`
	BrokenImages       []string `json:"broken_images,omitempty"`
	DiscoveredRoutes   []string `json:"discovered_routes,omitempty"`
}

// DevReport bundles full DevTools telemetry for local/dev debugging.
type DevReport struct {
	Tab             string           `json:"tab"`
	Layout          DevLayoutAudit   `json:"layout"`
	ConsoleErrors   []map[string]any `json:"console_errors,omitempty"`
	ConsoleWarnings []map[string]any `json:"console_warnings,omitempty"`
	NetworkFailures []map[string]any `json:"network_failures,omitempty"`
	NetworkTotal    int              `json:"network_total"`
	Storage         map[string]any   `json:"storage,omitempty"`
	Performance     map[string]any   `json:"performance,omitempty"`
}

// DevRouteAudit is the per-route result of `bxw dev sweep`.
type DevRouteAudit struct {
	Route              string   `json:"route"`
	URL                string   `json:"url"`
	Title              string   `json:"title"`
	HorizontalOverflow bool     `json:"horizontal_overflow"`
	BrokenImages       int      `json:"broken_images"`
	ConsoleErrors      int      `json:"console_errors"`
	NetworkFailures    int      `json:"network_failures"`
	ErrorSamples       []string `json:"error_samples,omitempty"`
}

// DevSweepReport summarizes an automated multi-route audit across a local/dev app.
type DevSweepReport struct {
	BaseURL         string          `json:"base_url"`
	Mobile          bool            `json:"mobile"`
	RoutesAudited   int             `json:"routes_audited"`
	OverflowRoutes  int             `json:"overflow_routes"`
	ErrorRoutes     int             `json:"error_routes"`
	Results         []DevRouteAudit `json:"results"`
}

const devLayoutJS = `(() => {
	const docEl = document.documentElement;
	const broken = Array.from(document.querySelectorAll('img'))
		.filter(img => img.complete && img.naturalWidth === 0 && img.getAttribute('src'))
		.map(img => img.getAttribute('src'))
		.slice(0, 20);
	const origin = window.location.origin;
	const seen = new Set();
	const routes = [];
	for (const a of document.querySelectorAll('a[href]')) {
		try {
			const u = new URL(a.getAttribute('href'), window.location.href);
			if (u.origin === origin) {
				const r = u.pathname + u.search;
				if (!seen.has(r)) {
					seen.add(r);
					routes.push(r);
					if (routes.length >= 40) break;
				}
			}
		} catch (_) {}
	}
	const vw = docEl && docEl.clientWidth ? Math.min(window.innerWidth || docEl.clientWidth, docEl.clientWidth) : (window.innerWidth || 0);
	return {
		url: window.location.href,
		title: document.title || "",
		viewport_width: vw,
		viewport_height: window.innerHeight || 0,
		scroll_width: docEl ? docEl.scrollWidth : 0,
		scroll_height: docEl ? docEl.scrollHeight : 0,
		horizontal_overflow: docEl ? (docEl.scrollWidth > vw + 1) : false,
		broken_images: broken,
		discovered_routes: routes,
	};
})()`

func (d *Daemon) evalLayoutAudit(tabID string, timeout time.Duration) (DevLayoutAudit, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return DevLayoutAudit{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var audit DevLayoutAudit
	if err := sess.eval(ctx, devLayoutJS, &audit); err != nil {
		return DevLayoutAudit{}, exit.New(exit.Upstream, "dev layout audit: %v", err)
	}
	return audit, nil
}

func extractNetworkFailures(raw any) (total int, failures []map[string]any) {
	items, ok := raw.([]map[string]any)
	if !ok {
		return 0, nil
	}
	total = len(items)
	for _, it := range items {
		failed, _ := it["failed"].(bool)
		var status float64
		switch v := it["status"].(type) {
		case float64:
			status = v
		case int:
			status = float64(v)
		}
		if failed || status >= 400 {
			failures = append(failures, it)
		}
	}
	return total, failures
}

func (d *Daemon) devReport(tabID string, timeout time.Duration) (DevReport, error) {
	layout, err := d.evalLayoutAudit(tabID, timeout)
	if err != nil {
		return DevReport{}, err
	}
	errs, _ := d.console(tabID, "error", 50)
	warns, _ := d.console(tabID, "warning", 50)
	netRaw, _ := d.network(tabID, "", "", 200)
	netTotal, netFail := extractNetworkFailures(netRaw)
	stor, _ := d.storage(tabID, timeout)
	perf, _ := d.performance(tabID, timeout)

	return DevReport{
		Tab:             tabID,
		Layout:          layout,
		ConsoleErrors:   errs,
		ConsoleWarnings: warns,
		NetworkFailures: netFail,
		NetworkTotal:    netTotal,
		Storage:         stor,
		Performance:     perf,
	}, nil
}

func joinRouteURL(baseURL, route string) (string, error) {
	if strings.HasPrefix(route, "http://") || strings.HasPrefix(route, "https://") {
		return route, nil
	}
	b, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", err
	}
	ref, err := url.Parse(route)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(ref).String(), nil
}

func (d *Daemon) devSweep(tabID, baseURL string, routes []string, mobile bool, timeout time.Duration) (DevSweepReport, error) {
	if len(routes) == 0 {
		routes = []string{"/"}
	}
	if mobile {
		_ = d.emulate(tabID, emulateOpts{Device: "mobile"}, timeout)
		defer func() {
			_ = d.emulate(tabID, emulateOpts{Device: "desktop"}, timeout)
		}()
	}

	rep := DevSweepReport{
		BaseURL: baseURL,
		Mobile:  mobile,
	}

	for _, r := range routes {
		fullURL, err := joinRouteURL(baseURL, r)
		if err != nil {
			continue
		}
		prevErrs, _ := d.console(tabID, "error", 500)
		prevNet, _ := d.network(tabID, "", "", 500)
		prevNetTotal, _ := extractNetworkFailures(prevNet)

		if _, err := d.gotoURL(tabID, fullURL, timeout); err != nil {
			rep.Results = append(rep.Results, DevRouteAudit{
				Route:        r,
				URL:          fullURL,
				ErrorSamples: []string{err.Error()},
			})
			rep.RoutesAudited++
			rep.ErrorRoutes++
			continue
		}

		layout, _ := d.evalLayoutAudit(tabID, timeout)
		allErrs, _ := d.console(tabID, "error", 500)
		allNet, _ := d.network(tabID, "", "", 500)
		allNetTotal, _ := extractNetworkFailures(allNet)

		var newErrs []map[string]any
		if len(allErrs) > len(prevErrs) {
			newErrs = allErrs[len(prevErrs):]
		}
		var newNetFail []map[string]any
		if items, ok := allNet.([]map[string]any); ok && len(items) > prevNetTotal && prevNetTotal <= len(items) {
			_, newNetFail = extractNetworkFailures(items[prevNetTotal:])
		} else {
			_ = allNetTotal
		}

		var samples []string
		for _, e := range newErrs {
			if txt, ok := e["text"].(string); ok && txt != "" {
				samples = append(samples, "console: "+txt)
			}
			if len(samples) >= 5 {
				break
			}
		}
		for _, nf := range newNetFail {
			if u, ok := nf["url"].(string); ok {
				samples = append(samples, fmt.Sprintf("net %v: %s", nf["status"], u))
			}
			if len(samples) >= 5 {
				break
			}
		}

		audit := DevRouteAudit{
			Route:              r,
			URL:                layout.URL,
			Title:              layout.Title,
			HorizontalOverflow: layout.HorizontalOverflow,
			BrokenImages:       len(layout.BrokenImages),
			ConsoleErrors:      len(newErrs),
			NetworkFailures:    len(newNetFail),
			ErrorSamples:       samples,
		}
		rep.Results = append(rep.Results, audit)
		rep.RoutesAudited++
		if audit.HorizontalOverflow {
			rep.OverflowRoutes++
		}
		if audit.ConsoleErrors > 0 || audit.NetworkFailures > 0 || audit.BrokenImages > 0 {
			rep.ErrorRoutes++
		}
	}

	return rep, nil
}

// DevWatchResult is returned by devWatchPoll / `bxw dev watch` / `dev_watch_poll`.
type DevWatchResult struct {
	URL             string           `json:"url"`
	IssuesCount     int              `json:"issues_count"`
	Summary         string           `json:"summary"`
	Changed         bool             `json:"changed"`
	Layout          DevLayoutAudit   `json:"layout"`
	ConsoleErrors   []map[string]any `json:"console_errors,omitempty"`
	NetworkFailures []map[string]any `json:"network_failures,omitempty"`
}

func (d *Daemon) devWatchPoll(tabID, consoleLevel string, netAll, checkLayout, quiet bool, monitorName string, timeout time.Duration) (DevWatchResult, error) {
	rep, err := d.devReport(tabID, timeout)
	if err != nil {
		return DevWatchResult{}, err
	}
	var errs []map[string]any
	switch strings.ToLower(consoleLevel) {
	case "all":
		errs, _ = d.console(tabID, "", 50)
	case "warnings":
		errs = append(errs, rep.ConsoleErrors...)
		errs = append(errs, rep.ConsoleWarnings...)
	default:
		errs = rep.ConsoleErrors
	}
	netFails := rep.NetworkFailures
	if netAll {
		if raw, nerr := d.network(tabID, "", "", 100); nerr == nil {
			if list, ok := raw.([]map[string]any); ok {
				netFails = list
			}
		}
	}

	var monItems []monitor.Item
	for i, e := range errs {
		txt, _ := e["text"].(string)
		monItems = append(monItems, monitor.Item{ID: fmt.Sprintf("console:%d:%s", i, txt), Title: txt, Status: "error", URL: rep.Layout.URL})
	}
	for _, nf := range netFails {
		u, _ := nf["url"].(string)
		st := fmt.Sprint(nf["status"])
		monItems = append(monItems, monitor.Item{ID: "net:" + st + ":" + u, Title: u, Status: st, URL: u})
	}
	if checkLayout && rep.Layout.HorizontalOverflow {
		monItems = append(monItems, monitor.Item{ID: "layout:overflow:" + rep.Layout.URL, Title: "horizontal overflow", Status: "overflow", URL: rep.Layout.URL})
	}
	if checkLayout {
		for _, src := range rep.Layout.BrokenImages {
			monItems = append(monItems, monitor.Item{ID: "img:" + src, Title: src, Status: "broken_img", URL: rep.Layout.URL})
		}
	}

	changed := len(monItems) > 0
	summary := fmt.Sprintf("%d issue(s)", len(monItems))
	if quiet {
		if monitorName == "" {
			monitorName = "dev_watch_" + shortTabID(tabID)
		}
		if diff, derr := monitor.DiffAndSave(monitorName, monItems); derr == nil {
			changed = diff.HasChanges
			summary = diff.Summary
		}
	}

	return DevWatchResult{
		URL:             rep.Layout.URL,
		IssuesCount:     len(monItems),
		Summary:         summary,
		Changed:         changed,
		Layout:          rep.Layout,
		ConsoleErrors:   errs,
		NetworkFailures: netFails,
	}, nil
}
