package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"log"
	"net"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"

	"bxw/internal/browser"
	"bxw/internal/config"
	"bxw/internal/contextmgr"
	"bxw/internal/exit"
	"bxw/internal/history"
	"bxw/internal/osport"
	"bxw/internal/perms"
	"bxw/internal/redact"
	"bxw/internal/safety"
)

// Daemon manages the browser connection and handles client requests.
type Daemon struct {
	br            browser.Browser
	mu            sync.Mutex
	launchMu      sync.Mutex
	bconnMu       sync.Mutex
	sharedBConn   *TabConn
	sharedBConnWS string
	cdpPort       int
	agentPID      int
	headless      bool
	profileDir    string
	lastPromptAt  time.Time
	lastPromptURL string
	actionTimes   []time.Time
	stop          chan struct{}
	since         time.Time

	sessions    map[string]*tabSession
	profileOf   map[cdp.BrowserContextID]string
	activeTabID string
	mode        perms.Mode
	warmMu      sync.Mutex
	warmTabs    []string
	recorder    *recordSession
}

func (d *Daemon) currentMode() perms.Mode {
	if d == nil {
		return perms.DefaultMode()
	}
	d.mu.Lock()
	m := d.mode
	d.mu.Unlock()
	if m == "" {
		return perms.DefaultMode()
	}
	return m
}

func (d *Daemon) setMode(m perms.Mode) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.mode = m
	d.mu.Unlock()
}

// Serve runs the daemon for browserName until stopped.
func Serve(browserName string) int {
	b, ok := browser.Find(browserName)
	if !ok {
		return reportStart(exit.New(exit.NotFound, "browser %q not found", browserName))
	}

	p := osport.Current()
	sock := p.SocketPath(b.Name)
	lock := p.LockPath(b.Name)
	portF := portFile(p, b.Name)
	_ = os.Remove(sock) // clean up stale socket

	ln, err := net.Listen("unix", sock)
	if err != nil {
		return reportStart(exit.New(exit.Upstream, "listen on %s: %v", sock, err))
	}
	defer func() {
		_ = os.Remove(sock)
		_ = os.Remove(lock)
		_ = os.Remove(portF)
	}()
	defer ln.Close()

	d := &Daemon{
		br:        b,
		stop:      make(chan struct{}),
		since:     time.Now(),
		sessions:  make(map[string]*tabSession),
		profileOf: make(map[cdp.BrowserContextID]string),
	}

	// Try discovering existing port (if already running)
	_, _ = d.discoverPort()

	reportStart(nil)

	go d.accept(ln)

	select {
	case <-d.stop:
		log.Printf("stop requested; daemon exiting")
	}
	d.teardownBrowser(p)
	return 0
}

// teardownBrowser terminates the browser instance this daemon launched into its
// own persistent bxw profile, so launch→stop cycles leave no orphaned process
// and the next launch starts clean instead of colliding with the singleton
// lock. Only the bxw-managed profile path is targeted; a real-profile (brave)
// attach launched nothing here, and the user's own browser uses a different
// profile, so neither is touched. The on-disk profile (logins, cookies)
// persists — only the running process is killed.
func (d *Daemon) teardownBrowser(p osport.Platform) {
	d.mu.Lock()
	profileDir := d.profileDir
	headless := d.headless
	sessions := make([]*tabSession, 0, len(d.sessions))
	for _, s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.mu.Unlock()
	if !headless {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		for _, s := range sessions {
			if s != nil && s.conn != nil {
				SetTabWorkingVisual(ctx, s.conn, false, "")
			}
		}
		cancel()
	}
	for _, s := range sessions {
		if s != nil && s.conn != nil {
			s.conn.mu.Lock()
			if s.conn.closeErr == nil {
				s.conn.closeErr = fmt.Errorf("daemon stopping")
			}
			ws := s.conn.ws
			s.conn.mu.Unlock()
			if ws != nil {
				_ = ws.CloseNow()
			}
		}
	}
	if profileDir == "" {
		profileDir = p.ProfileDir(d.br.Name)
	}
	p.DismissOverlay(profileDir)
	if n, err := p.KillByProfileDir(profileDir); err != nil {
		log.Printf("browser teardown for %s failed: %v", d.br.Name, err)
	} else if n > 0 {
		log.Printf("terminated %d browser process(es) for profile %s", n, profileDir)
	}
}

func reportStart(err error) int {
	r := Response{}
	if err != nil {
		r = errorResponse(err)
		log.Printf("daemon start failed: %s", r.Error)
	}
	_ = json.NewEncoder(os.Stdout).Encode(r)
	_ = os.Stdout.Close()
	if err != nil {
		return r.Code
	}
	return 0
}

func (d *Daemon) accept(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-d.stop:
				return
			default:
				log.Printf("accept err: %v", err)
				return
			}
		}
		go d.handle(conn)
	}
}

func (d *Daemon) handle(conn net.Conn) {
	defer conn.Close()
	// Recover from any panic in request dispatch so one bad request returns an
	// error to that caller instead of crashing the whole daemon. Without this a
	// panic in a goroutine kills the process, resetting every other in-flight
	// connection (Windows AF_UNIX surfaces that as "wsarecv: forcibly closed")
	// and leaving a stale socket that makes later calls fail with EOF.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("recovered panic in op handler: %v\n%s", r, debug.Stack())
			_ = json.NewEncoder(conn).Encode(Response{
				Error: fmt.Sprintf("internal error: %v", r),
				Code:  int(exit.Internal),
			})
		}
	}()
	var req Request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(Response{Error: "malformed request", Code: int(exit.Usage)})
		return
	}

	resp := d.dispatch(req)
	resp = d.maybeRedact(req, resp)
	_ = json.NewEncoder(conn).Encode(resp)
}

func (d *Daemon) dispatch(req Request) Response {
	if isReadOnlyBlocked(req) {
		return errorResponse(exit.New(exit.Permission, "read-only mode active (BXW_READ_ONLY=1): mutating op %q is blocked", req.Op))
	}

	timeout := 30 * time.Second
	if tStr, ok := req.Args["timeout"].(string); ok && tStr != "" {
		if t, err := time.ParseDuration(tStr); err == nil && t > 0 {
			timeout = t
		}
	}

	switch req.Op {
	case "tabs", "list_tabs":
		profileRef := ""
		if req.Args != nil {
			if pr, ok := req.Args["profile"].(string); ok {
				profileRef = pr
			}
		}
		tabs, err := d.listTabsFiltered(profileRef)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(tabs)
		return Response{Data: data}

	case "open":
		profileRef := ""
		targetURL := "about:blank"
		followOverride := false
		hasFollowOverride := false
		if req.Args != nil {
			if pr, ok := req.Args["profile"].(string); ok {
				profileRef = pr
			}
			if u, ok := req.Args["url"].(string); ok && u != "" {
				targetURL = u
			}
			if f, ok := req.Args["follow"].(bool); ok {
				followOverride = f
				hasFollowOverride = true
			}
		}
		if err := safety.ValidateNavigationURL(targetURL, allowLocalhostNav()); err != nil {
			return errorResponse(err)
		}
		tab, err := d.open(profileRef, targetURL, timeout)
		if err != nil {
			return errorResponse(err)
		}
		if hasFollowOverride && followOverride && !config.IsFollowEnabled() {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			if bconn, err := d.browserConn(ctx); err == nil {
				_, _ = cdp.Call(ctx, bconn, target.ActivateTarget, target.ActivateTargetParams{TargetID: target.ID(tab.ID)})
				_ = bconn.Close()
			}
		}
		data, _ := json.Marshal(tab)
		return Response{Data: data}

	case "close_tab":
		tab, _ := req.Args["tab"].(string)
		if tab == "" {
			return errorResponse(exit.New(exit.Validation, "close_tab requires tab id"))
		}
		t, err := d.findTab(tab)
		if err != nil {
			return errorResponse(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		bconn, err := d.browserConn(ctx)
		if err != nil {
			return errorResponse(err)
		}
		defer bconn.Close()

		// Refuse to close the last tab to avoid abrupt browser exit and lost CDP session
		if tabs, err := d.listTabs(); err == nil && len(tabs) <= 1 {
			return errorResponse(exit.New(exit.User, "refusing to close the last tab — the browser would exit; run bxw stop %s to shut down, or open another tab first", d.br.Name))
		}

		if _, err := cdp.Call(ctx, bconn, target.CloseTarget, target.CloseTargetParams{TargetID: target.ID(t.ID)}); err != nil {
			return errorResponse(exit.New(exit.Upstream, "close target: %v", err))
		}

		d.mu.Lock()
		delete(d.sessions, t.ID)
		d.mu.Unlock()

		_ = DeleteTabState(d.br.Name, t.ID)

		data, _ := json.Marshal(map[string]any{"closed": t.ID, "success": true})
		return Response{Data: data}

	case "goto":
		tab, _ := req.Args["tab"].(string)
		targetURL, _ := req.Args["url"].(string)
		followOverride := false
		hasFollowOverride := false
		if f, ok := req.Args["follow"].(bool); ok {
			followOverride = f
			hasFollowOverride = true
		}
		if targetURL == "" {
			return errorResponse(exit.New(exit.Validation, "goto requires url"))
		}
		if err := safety.ValidateNavigationURL(targetURL, allowLocalhostNav()); err != nil {
			return errorResponse(err)
		}
		res, err := d.gotoURL(tab, targetURL, timeout)
		if err != nil {
			return errorResponse(err)
		}
		if hasFollowOverride && followOverride && !config.IsFollowEnabled() {
			if sess, err := d.tabSession(tab); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				_, _ = cdp.Call(ctx, sess.conn, page.BringToFront, cdp.Empty{})
			}
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "wait":
		tab, _ := req.Args["tab"].(string)
		selector, _ := req.Args["selector"].(string)
		text, _ := req.Args["text"].(string)
		gone, _ := req.Args["gone"].(string)
		stable, _ := req.Args["stable"].(bool)
		netIdle, _ := req.Args["network_idle"].(bool)
		if !netIdle {
			netIdle, _ = req.Args["networkIdle"].(bool)
		}
		load, _ := req.Args["load"].(bool)
		var ms int
		if msVal, ok := req.Args["ms"].(float64); ok {
			ms = int(msVal)
		} else if msInt, ok := req.Args["ms"].(int); ok {
			ms = msInt
		}
		cond := waitCond{
			Selector:    selector,
			Text:        text,
			Gone:        gone,
			Stable:      stable,
			NetworkIdle: netIdle,
			Load:        load,
			MS:          ms,
		}
		res, err := d.wait(tab, cond, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "read":
		tab, _ := req.Args["tab"].(string)
		ref, _ := req.Args["ref"].(string)
		digest, _ := req.Args["digest"].(bool)
		var max int
		if mVal, ok := req.Args["max"].(float64); ok {
			max = int(mVal)
		} else if mInt, ok := req.Args["max"].(int); ok {
			max = mInt
		}
		if digest && ref == "" {
			dig, err := d.readDigest(tab, max, timeout)
			if err != nil {
				return errorResponse(err)
			}
			out, _ := json.Marshal(dig)
			return Response{Data: out}
		}
		text, err := d.read(tab, ref, max, timeout)
		if err != nil {
			return errorResponse(err)
		}
		payload := map[string]any{"text": text}
		if matches := safety.DetectInjection(text); len(matches) > 0 {
			_ = history.Log(d.br.Name, "", tab, "", "SECURITY WARNING: suspected prompt injection ("+strings.Join(matches, ", ")+")", "security")
			payload["injection_warnings"] = matches
			payload["text"] = fmt.Sprintf("[SECURITY WARNING: suspected prompt injection (%s)]\n%s", strings.Join(matches, ", "), text)
		}
		data, _ := json.Marshal(payload)
		return Response{Data: data}

	case "launch":
		headless := false
		realProfile := false
		targetURL := "about:blank"
		proxyServer := ""
		viewport := ""
		if req.Args != nil {
			if h, ok := req.Args["headless"].(bool); ok {
				headless = h
			}
			if r, ok := req.Args["real_profile"].(bool); ok {
				realProfile = r
			}
			if u, ok := req.Args["url"].(string); ok && u != "" {
				targetURL = u
			}
			if p, ok := req.Args["proxy_server"].(string); ok {
				proxyServer = p
			}
			if v, ok := req.Args["viewport"].(string); ok {
				viewport = v
			}
		}
		if err := safety.ValidateNavigationURL(targetURL, allowLocalhostNav()); err != nil {
			return errorResponse(err)
		}
		if err := d.launchWithOptions(headless, targetURL, realProfile, proxyServer, viewport); err != nil {
			return errorResponse(err)
		}
		d.mu.Lock()
		d.headless = headless
		port := d.cdpPort
		d.mu.Unlock()
		respMap := map[string]any{"port": port, "ws": fmt.Sprintf("ws://127.0.0.1:%d", port)}
		if !headless {
			if deskName, ok := osport.Current().IsInteractiveDesktop(); !ok {
				log.Printf("warning: running on isolated desktop %s; windows may not be visible", deskName)
				respMap["warning"] = "running on isolated desktop " + deskName + "; use bxw mcp or an interactive terminal for visible windows"
			}
		}
		data, _ := json.Marshal(respMap)
		return Response{Data: data}

	case "status":
		d.mu.Lock()
		port := d.cdpPort
		pid := d.agentPID
		d.mu.Unlock()
		st := map[string]any{
			"browser":   d.br.Name,
			"pid":       os.Getpid(),
			"cdp_port":  port,
			"agent_pid": pid,
			"since":     d.since,
		}
		data, _ := json.Marshal(st)
		return Response{Data: data}

	case "snapshot":
		tab, _ := req.Args["tab"].(string)
		full, _ := req.Args["full"].(bool)
		digest, _ := req.Args["digest"].(bool)
		scopeRef, _ := req.Args["ref"].(string)
		findQuery, _ := req.Args["find"].(string)
		budget := 0
		if b, ok := req.Args["budget"].(float64); ok {
			budget = int(b)
		} else if b, ok := req.Args["budget"].(int); ok {
			budget = b
		}
		if digest && budget == 0 && !full {
			budget = 400
		}
		snap, err := d.snapshot(tab, full, scopeRef, findQuery, budget, timeout)
		if err != nil {
			return errorResponse(err)
		}
		if matches := safety.DetectInjection(snap.Text()); len(matches) > 0 {
			snap.InjectionWarnings = matches
			_ = history.Log(d.br.Name, "", tab, snap.URL, "SECURITY WARNING: suspected prompt injection ("+strings.Join(matches, ", ")+")", "security")
		}
		data, _ := json.Marshal(snap)
		return Response{Data: data}

	case "query":
		tab, _ := req.Args["tab"].(string)
		role, _ := req.Args["role"].(string)
		name, _ := req.Args["name"].(string)
		text, _ := req.Args["text"].(string)
		near, _ := req.Args["near"].(string)
		limit := 0
		if l, ok := req.Args["limit"].(float64); ok {
			limit = int(l)
		} else if l, ok := req.Args["limit"].(int); ok {
			limit = l
		}
		res, err := d.query(tab, QueryParams{
			Role:  role,
			Name:  name,
			Text:  text,
			Near:  near,
			Limit: limit,
		}, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "click":
		tab, _ := req.Args["tab"].(string)
		sel, _ := req.Args["selector"].(string)
		double, _ := req.Args["double"].(bool)
		wait, _ := req.Args["wait"].(bool)
		if dry, _ := req.Args["dry_run"].(bool); dry {
			prev, err := d.dryRunPreview("click", tab, sel, timeout)
			if err != nil {
				return errorResponse(err)
			}
			data, _ := json.Marshal(prev)
			return Response{Data: data}
		}
		desc := d.snapshotRefDescriptor(tab, sel)
		res, err := d.click(tab, sel, double, wait, timeout)
		if err != nil {
			return errorResponse(err)
		}
		d.recordStep(tab, RecordedStep{Op: "click", Selector: sel, Descriptor: desc, ExpectedURL: res.URL})
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "hover":
		tab, _ := req.Args["tab"].(string)
		sel, _ := req.Args["selector"].(string)
		res, err := d.hover(tab, sel, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "drag":
		tab, _ := req.Args["tab"].(string)
		from, _ := req.Args["from"].(string)
		to, _ := req.Args["to"].(string)
		res, err := d.drag(tab, from, to, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "upload":
		tab, _ := req.Args["tab"].(string)
		sel, _ := req.Args["selector"].(string)
		var paths []string
		if pSlice, ok := req.Args["paths"].([]any); ok {
			for _, p := range pSlice {
				if s, ok := p.(string); ok {
					paths = append(paths, s)
				}
			}
		} else if pStr, ok := req.Args["paths"].(string); ok {
			_ = json.Unmarshal([]byte(pStr), &paths)
		}
		if dry, _ := req.Args["dry_run"].(bool); dry {
			prev, err := d.dryRunPreview("upload", tab, sel, timeout)
			if err != nil {
				return errorResponse(err)
			}
			data, _ := json.Marshal(prev)
			return Response{Data: data}
		}
		res, err := d.upload(tab, sel, paths, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "fill":
		tab, _ := req.Args["tab"].(string)
		var pairs [][2]string
		if raw, ok := req.Args["pairs"].(string); ok {
			_ = json.Unmarshal([]byte(raw), &pairs)
		}
		if len(pairs) == 0 {
			if sel, _ := req.Args["selector"].(string); sel != "" {
				val, _ := req.Args["value"].(string)
				pairs = [][2]string{{sel, val}}
			}
		}
		wait, _ := req.Args["wait"].(bool)
		if dry, _ := req.Args["dry_run"].(bool); dry {
			sel := ""
			if len(pairs) > 0 {
				sel = pairs[0][0]
			}
			prev, err := d.dryRunPreview("fill", tab, sel, timeout)
			if err != nil {
				return errorResponse(err)
			}
			data, _ := json.Marshal(prev)
			return Response{Data: data}
		}
		var desc RefDescriptor
		var sel0 string
		if len(pairs) > 0 {
			sel0 = pairs[0][0]
			desc = d.snapshotRefDescriptor(tab, sel0)
		}
		res, err := d.fill(tab, pairs, wait, timeout)
		if err != nil {
			return errorResponse(err)
		}
		d.recordStep(tab, RecordedStep{Op: "fill", Selector: sel0, Descriptor: desc, Pairs: pairs, ExpectedURL: res.URL})
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "type":
		tab, _ := req.Args["tab"].(string)
		text, _ := req.Args["text"].(string)
		submit, _ := req.Args["submit"].(string)
		res, err := d.typeText(tab, text, submit, timeout)
		if err != nil {
			return errorResponse(err)
		}
		d.recordStep(tab, RecordedStep{Op: "type", Value: text, ExpectedURL: res.URL})
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "key":
		tab, _ := req.Args["tab"].(string)
		keys, _ := req.Args["keys"].(string)
		res, err := d.key(tab, keys, timeout)
		if err != nil {
			return errorResponse(err)
		}
		d.recordStep(tab, RecordedStep{Op: "key", Value: keys, ExpectedURL: res.URL})
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "form_inspect":
		tab, _ := req.Args["tab"].(string)
		model, err := d.formInspect(tab, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(model)
		return Response{Data: data}

	case "form_fill":
		tab, _ := req.Args["tab"].(string)
		overwrite, _ := req.Args["overwrite"].(bool)
		dataMap := map[string]string{}
		if raw, ok := req.Args["data"].(string); ok && raw != "" {
			_ = json.Unmarshal([]byte(raw), &dataMap)
		} else if m, ok := req.Args["data"].(map[string]any); ok {
			for k, v := range m {
				dataMap[k] = fmt.Sprint(v)
			}
		}
		report, err := d.formFill(tab, dataMap, overwrite, timeout)
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(report)
		return Response{Data: out}

	case "dev_report":
		tab, _ := req.Args["tab"].(string)
		rep, err := d.devReport(tab, timeout)
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(rep)
		return Response{Data: out}

	case "dev_watch_poll":
		tab, _ := req.Args["tab"].(string)
		consoleLevel, _ := req.Args["console"].(string)
		netMode, _ := req.Args["network"].(string)
		checkLayout, _ := req.Args["layout"].(bool)
		quiet, _ := req.Args["quiet"].(bool)
		monitorName, _ := req.Args["monitor"].(string)
		rep, err := d.devWatchPoll(tab, consoleLevel, strings.EqualFold(netMode, "all"), checkLayout, quiet, monitorName, timeout)
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(rep)
		return Response{Data: out}

	case "api":
		tab, _ := req.Args["tab"].(string)
		method, _ := req.Args["method"].(string)
		targetURL, _ := req.Args["url"].(string)
		body, _ := req.Args["body"].(string)
		saveAs, _ := req.Args["save"].(string)
		rawMode, _ := req.Args["raw"].(bool)
		inPage, hasInPage := req.Args["in_page"].(bool)
		if !hasInPage && !rawMode {
			inPage = true
		}
		qMap := parseHeaderInput(req.Args["query"])
		hMap := parseHeaderInput(req.Args["headers"])
		resp, err := d.apiRequest(tab, APIRequestParams{
			Method:  method,
			URL:     targetURL,
			Headers: hMap,
			Query:   qMap,
			Body:    body,
			InPage:  inPage,
			Raw:     rawMode,
			SaveAs:  saveAs,
		}, timeout)
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(resp)
		return Response{Data: out}

	case "api_replay":
		tab, _ := req.Args["tab"].(string)
		reqID, _ := req.Args["req_id"].(string)
		overrideBody, _ := req.Args["body"].(string)
		rawMode, _ := req.Args["raw"].(bool)
		resp, err := d.apiReplay(tab, reqID, overrideBody, !rawMode, timeout)
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(resp)
		return Response{Data: out}

	case "visit":
		var urls []string
		if rawList, ok := req.Args["urls"].([]any); ok {
			for _, item := range rawList {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					urls = append(urls, strings.TrimSpace(s))
				}
			}
		} else if rawStr, ok := req.Args["urls"].(string); ok && rawStr != "" {
			for _, line := range strings.Split(rawStr, "\n") {
				if s := strings.TrimSpace(line); s != "" && !strings.HasPrefix(s, "#") {
					urls = append(urls, s)
				}
			}
		}
		maxConc := 0
		if m, ok := req.Args["max"].(float64); ok {
			maxConc = int(m)
		} else if m, ok := req.Args["max"].(int); ok {
			maxConc = m
		}
		budget := 0
		if b, ok := req.Args["budget"].(float64); ok {
			budget = int(b)
		} else if b, ok := req.Args["budget"].(int); ok {
			budget = b
		}
		doAction, _ := req.Args["do"].(string)
		full, _ := req.Args["full"].(bool)
		closeTabs, _ := req.Args["close"].(bool)
		profileRef, _ := req.Args["profile"].(string)
		perTabTimeout := timeout
		if perTabTimeout <= 0 {
			perTabTimeout = 20 * time.Second
		}
		res, err := d.visit(VisitParams{
			URLs:    urls,
			Max:     maxConc,
			Action:  doAction,
			Budget:  budget,
			Full:    full,
			Close:   closeTabs,
			Timeout: perTabTimeout,
			Profile: profileRef,
		})
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(res)
		return Response{Data: out}

	case "batch":
		rawTasks, _ := req.Args["tasks"].([]any)
		var tasks []BatchTask
		if len(rawTasks) > 0 {
			if b, err := json.Marshal(rawTasks); err == nil {
				_ = json.Unmarshal(b, &tasks)
			}
		} else if rawJSON, ok := req.Args["tasks"].(string); ok && strings.TrimSpace(rawJSON) != "" {
			for _, line := range strings.Split(rawJSON, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var t BatchTask
				if json.Unmarshal([]byte(line), &t) == nil {
					tasks = append(tasks, t)
				}
			}
		}
		maxConc := 0
		if m, ok := req.Args["max"].(float64); ok {
			maxConc = int(m)
		} else if m, ok := req.Args["max"].(int); ok {
			maxConc = m
		}
		perTaskTimeout := timeout
		if perTaskTimeout <= 0 {
			perTaskTimeout = 20 * time.Second
		}
		res, err := d.batch(BatchParams{
			Tasks:   tasks,
			Max:     maxConc,
			Timeout: perTaskTimeout,
		})
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(res)
		return Response{Data: out}

	case "research":
		query, _ := req.Args["query"].(string)
		readPages, _ := req.Args["read"].(bool)
		maxRes := 0
		if m, ok := req.Args["max_results"].(float64); ok {
			maxRes = int(m)
		} else if m, ok := req.Args["max_results"].(int); ok {
			maxRes = m
		}
		res, err := d.research(ResearchParams{
			Query:      query,
			Read:       readPages,
			MaxResults: maxRes,
			Timeout:    timeout,
		})
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(res)
		return Response{Data: out}

	case "set_mode":
		rawMode, _ := req.Args["mode"].(string)
		m, ok := perms.ParseMode(rawMode)
		if !ok {
			return errorResponse(exit.New(exit.Usage, "invalid mode %q (expected readonly, safe, auto, or yolo)", rawMode))
		}
		d.setMode(m)
		_ = history.Log(d.br.Name, "", "", "", "operating mode set to "+string(m), "audit")
		out, _ := json.Marshal(map[string]any{"mode": string(m)})
		return Response{Data: out}

	case "get_mode":
		out, _ := json.Marshal(map[string]any{"mode": string(d.currentMode())})
		return Response{Data: out}

	case "warm":
		count := 2
		if n, ok := req.Args["count"].(float64); ok && n > 0 {
			count = int(n)
		} else if n, ok := req.Args["count"].(int); ok && n > 0 {
			count = n
		}
		warmed := d.warmPool(count)
		out, _ := json.Marshal(map[string]any{"warmed": warmed})
		return Response{Data: out}

	case "dev_sweep":
		tab, _ := req.Args["tab"].(string)
		baseURL, _ := req.Args["base_url"].(string)
		mobile, _ := req.Args["mobile"].(bool)
		var routes []string
		if rawList, ok := req.Args["routes"].([]any); ok {
			for _, item := range rawList {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					routes = append(routes, strings.TrimSpace(s))
				}
			}
		} else if csvStr, ok := req.Args["routes"].(string); ok && csvStr != "" {
			for _, part := range strings.Split(csvStr, ",") {
				if s := strings.TrimSpace(part); s != "" {
					routes = append(routes, s)
				}
			}
		}
		rep, err := d.devSweep(tab, baseURL, routes, mobile, 60*time.Second)
		if err != nil {
			return errorResponse(err)
		}
		out, _ := json.Marshal(rep)
		return Response{Data: out}

	case "eval":
		tab, _ := req.Args["tab"].(string)
		script, _ := req.Args["script"].(string)
		sess, err := d.tabSession(tab)
		if err != nil {
			return errorResponse(err)
		}
		sess.mu.Lock()
		defer sess.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var out any
		if err := sess.eval(ctx, script, &out); err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(out)
		return Response{Data: data}

	case "screenshot":
		tab, _ := req.Args["tab"].(string)
		pngBytes, err := d.screenshot(tab, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(pngBytes)
		return Response{Data: data}

	case "gif_start":
		tab, _ := req.Args["tab"].(string)
		argInt := func(k string) int {
			if v, ok := req.Args[k].(float64); ok {
				return int(v)
			}
			if v, ok := req.Args[k].(int); ok {
				return v
			}
			return 0
		}
		if err := d.startGIF(tab, argInt("fps"), argInt("max_width"), argInt("quality"), argInt("max_seconds")); err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(map[string]any{"recording": true})
		return Response{Data: data}

	case "gif_status":
		tab, _ := req.Args["tab"].(string)
		rec, frames, overlays, elapsed := d.gifStatus(tab)
		data, _ := json.Marshal(map[string]any{"recording": rec, "frames": frames, "overlays": overlays, "elapsed_ms": elapsed.Milliseconds()})
		return Response{Data: data}

	case "gif_caption":
		tab, _ := req.Args["tab"].(string)
		text, _ := req.Args["text"].(string)
		at := gifArgInt(req.Args, "at_ms", -1)
		forMs := gifArgInt(req.Args, "for_ms", 0)
		colStr, _ := req.Args["color"].(string)
		col := parseOverlayColor(colStr, color.RGBA{0, 0, 0, 255})
		if err := d.addCaption(tab, text, at, forMs, col); err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(map[string]any{"ok": true})
		return Response{Data: data}

	case "gif_annotate":
		tab, _ := req.Args["tab"].(string)
		kind, _ := req.Args["kind"].(string)
		text, _ := req.Args["text"].(string)
		target, _ := req.Args["target"].(string)
		fx, _ := req.Args["x"].(float64)
		fy, _ := req.Args["y"].(float64)
		fw, _ := req.Args["w"].(float64)
		fh, _ := req.Args["h"].(float64)
		at := gifArgInt(req.Args, "at_ms", -1)
		forMs := gifArgInt(req.Args, "for_ms", 0)
		colStr, _ := req.Args["color"].(string)
		col := parseOverlayColor(colStr, color.RGBA{220, 38, 38, 255})
		if err := d.addAnnotation(tab, kind, text, target, fx, fy, fw, fh, at, forMs, col); err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(map[string]any{"ok": true})
		return Response{Data: data}

	case "gif_stop":
		tab, _ := req.Args["tab"].(string)
		gifBytes, frames, err := d.stopGIF(tab)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(map[string]any{"gif": gifBytes, "frames": frames})
		return Response{Data: data}

	case "dialog":
		tab, _ := req.Args["tab"].(string)
		action, _ := req.Args["action"].(string)
		promptText, _ := req.Args["prompt_text"].(string)
		if action != "accept" && action != "dismiss" {
			return errorResponse(exit.New(exit.Validation, "dialog action must be 'accept' or 'dismiss'"))
		}
		sess, err := d.tabSession(tab)
		if err != nil {
			return errorResponse(err)
		}
		sess.mu.Lock()
		defer sess.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		accept := action == "accept"
		if _, err := cdp.Call(ctx, sess.conn, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{
			Accept:     accept,
			PromptText: promptText,
		}); err != nil {
			return errorResponse(exit.New(exit.Upstream, "handle dialog: %v", err))
		}

		sess.dmu.Lock()
		sess.dialog = nil
		sess.dmu.Unlock()

		data, _ := json.Marshal(map[string]any{"action": action, "handled": true})
		return Response{Data: data}

	case "console":
		tab, _ := req.Args["tab"].(string)
		level, _ := req.Args["level"].(string)
		var limit int
		if lVal, ok := req.Args["limit"].(float64); ok {
			limit = int(lVal)
		} else if lInt, ok := req.Args["limit"].(int); ok {
			limit = lInt
		}
		logs, err := d.console(tab, level, limit)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(logs)
		return Response{Data: data}

	case "network":
		tab, _ := req.Args["tab"].(string)
		filter, _ := req.Args["filter"].(string)
		requestID, _ := req.Args["request_id"].(string)
		var limit int
		if lVal, ok := req.Args["limit"].(float64); ok {
			limit = int(lVal)
		} else if lInt, ok := req.Args["limit"].(int); ok {
			limit = lInt
		}
		res, err := d.network(tab, filter, requestID, limit)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "storage":
		tab, _ := req.Args["tab"].(string)
		res, err := d.storage(tab, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "performance":
		tab, _ := req.Args["tab"].(string)
		res, err := d.performance(tab, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "emulate":
		tab, _ := req.Args["tab"].(string)
		device, _ := req.Args["device"].(string)
		netCond, _ := req.Args["network"].(string)
		var cpu float64
		if cVal, ok := req.Args["cpu"].(float64); ok {
			cpu = cVal
		} else if cInt, ok := req.Args["cpu"].(int); ok {
			cpu = float64(cInt)
		}
		geo, _ := req.Args["geo"].(string)
		media, _ := req.Args["media"].(string)

		opts := emulateOpts{
			Device:  device,
			Network: netCond,
			CPU:     cpu,
			Geo:     geo,
			Media:   media,
		}
		if err := d.emulate(tab, opts, timeout); err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(map[string]any{"emulated": true})
		return Response{Data: data}

	case "cdp":
		tab, _ := req.Args["tab"].(string)
		method, _ := req.Args["method"].(string)
		paramsStr, _ := req.Args["params"].(string)
		if method == "" {
			return errorResponse(exit.New(exit.Validation, "cdp requires method"))
		}

		var p any
		if paramsStr != "" {
			if err := json.Unmarshal([]byte(paramsStr), &p); err != nil {
				return errorResponse(exit.New(exit.Validation, "bad params json: %v", err))
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		var raw json.RawMessage
		if tab != "" {
			sess, err := d.tabSession(tab)
			if err != nil {
				return errorResponse(err)
			}
			sess.mu.Lock()
			defer sess.mu.Unlock()
			if err := sess.conn.Call(ctx, method, p, &raw); err != nil {
				return errorResponse(exit.New(exit.Upstream, "%s: %v", method, err))
			}
		} else {
			bconn, err := d.browserConn(ctx)
			if err != nil {
				return errorResponse(err)
			}
			defer bconn.Close()
			if err := bconn.Call(ctx, method, p, &raw); err != nil {
				return errorResponse(exit.New(exit.Upstream, "%s: %v", method, err))
			}
		}

		if len(raw) == 0 {
			raw = []byte("{}")
		}
		return Response{Data: []byte(raw)}

	case "recall":
		session, _ := req.Args["session"].(string)
		tab, _ := req.Args["tab"].(string)
		grep, _ := req.Args["grep"].(string)
		since, _ := req.Args["since"].(string)
		var limit int
		if lVal, ok := req.Args["limit"].(float64); ok {
			limit = int(lVal)
		} else if lInt, ok := req.Args["limit"].(int); ok {
			limit = lInt
		}
		browserName, _ := req.Args["browser"].(string)
		res, err := d.Recall(RecallParams{
			Session: session,
			Tab:     tab,
			Grep:    grep,
			Since:   since,
			Limit:   limit,
			Browser: browserName,
		})
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "done":
		session, _ := req.Args["session"].(string)
		takeaway, _ := req.Args["takeaway"].(string)
		if err := contextmgr.CloseoutSession(session, takeaway); err != nil {
			return errorResponse(err)
		}
		sc, _ := contextmgr.LoadSession(session)
		data, _ := json.Marshal(map[string]any{
			"session_id": sc.SessionID,
			"takeaway":   sc.Takeaway,
			"closed_at":  sc.UpdatedAt,
		})
		return Response{Data: data}

	case "assert":
		tab, _ := req.Args["tab"].(string)
		spec := AssertSpec{}
		spec.Text, _ = req.Args["text"].(string)
		spec.Selector, _ = req.Args["selector"].(string)
		spec.URL, _ = req.Args["url"].(string)
		spec.SnapshotPath, _ = req.Args["snapshot"].(string)
		spec.Update, _ = req.Args["update"].(bool)
		if cVal, ok := req.Args["count"].(float64); ok {
			spec.Count = int(cVal)
			spec.CountSet = true
		} else if cInt, ok := req.Args["count"].(int); ok {
			spec.Count = cInt
			spec.CountSet = true
		}
		res, err := d.assertTab(tab, spec, 10*time.Second)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		if !res.Passed {
			r := errorResponse(exit.New(exit.User, "%s", res.Failure))
			r.Data = data
			return r
		}
		return Response{Data: data}

	case "record":
		tab, _ := req.Args["tab"].(string)
		outPath, _ := req.Args["out"].(string)
		stopRec, _ := req.Args["stop"].(bool)
		var outMap map[string]any
		var err error
		if stopRec {
			outMap, err = d.stopRecord()
		} else {
			outMap, err = d.startRecord(tab, outPath)
		}
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(outMap)
		return Response{Data: data}

	case "replay":
		tab, _ := req.Args["tab"].(string)
		flowPath, _ := req.Args["path"].(string)
		flow, err := loadRecordedFlow(flowPath)
		if err != nil {
			return errorResponse(err)
		}
		res, err := d.replayFlow(tab, flow)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "extract":
		tab, _ := req.Args["tab"].(string)
		ref, _ := req.Args["ref"].(string)
		mode, _ := req.Args["mode"].(string)
		limit := 0
		if lVal, ok := req.Args["limit"].(float64); ok {
			limit = int(lVal)
		} else if lInt, ok := req.Args["limit"].(int); ok {
			limit = lInt
		}
		res, err := d.extract(tab, ref, mode, limit, timeout)
		if err != nil {
			return errorResponse(err)
		}
		data, _ := json.Marshal(res)
		return Response{Data: data}

	case "macro":
		action, _ := req.Args["action"].(string)
		name, _ := req.Args["name"].(string)
		switch action {
		case "list":
			names, err := ListMacros()
			if err != nil {
				return errorResponse(err)
			}
			data, _ := json.Marshal(map[string]any{"macros": names})
			return Response{Data: data}
		case "save":
			flowPath, _ := req.Args["path"].(string)
			flow, err := loadRecordedFlow(flowPath)
			if err != nil {
				return errorResponse(err)
			}
			savedPath, err := SaveMacro(name, flow)
			if err != nil {
				return errorResponse(err)
			}
			data, _ := json.Marshal(map[string]any{"name": name, "path": savedPath})
			return Response{Data: data}
		case "run":
			tab, _ := req.Args["tab"].(string)
			flow, err := LoadMacro(name)
			if err != nil {
				return errorResponse(err)
			}
			vars := map[string]string{}
			if vm, ok := req.Args["vars"].(map[string]any); ok {
				for k, v := range vm {
					vars[k] = fmt.Sprint(v)
				}
			}
			flow = SubstituteMacroVars(flow, vars)
			res, err := d.replayFlow(tab, flow)
			if err != nil {
				return errorResponse(err)
			}
			data, _ := json.Marshal(res)
			return Response{Data: data}
		default:
			return errorResponse(exit.New(exit.Validation, "macro action must be list, save, or run"))
		}

	case "attention":
		reason, _ := req.Args["reason"].(string)
		title, _ := req.Args["title"].(string)
		urgent := true
		if u, ok := req.Args["urgent"].(bool); ok {
			urgent = u
		}
		d.mu.Lock()
		headless := d.headless
		profileDir := d.profileDir
		d.mu.Unlock()
		if !headless && profileDir != "" {
			if title == "" {
				title = "Needs your review in " + d.br.Label
			}
			if reason == "" {
				reason = "Click Show to bring browser to top, or open from taskbar."
			}
			osport.Current().PromptWindowOverlay(d.buildOverlayPrompt(
				profileDir,
				title,
				reason,
				urgent,
			))
		}
		data, _ := json.Marshal(map[string]any{"prompted": !headless && profileDir != ""})
		return Response{Data: data}

	case "stop":
		select {
		case <-d.stop:
		default:
			close(d.stop)
		}
		return Response{}

	default:
		return Response{Error: fmt.Sprintf("unknown op %q", req.Op), Code: int(exit.Usage)}
	}
}

func (d *Daemon) maybeRedact(req Request, resp Response) Response {
	if resp.Error != "" || len(resp.Data) == 0 {
		return resp
	}

	switch req.Op {
	case "snapshot", "read", "query", "console", "network", "storage", "cdp":
		// Outbound data from these ops is subject to secret/PII redaction.
		// "eval" is intentionally excluded: it returns the result of JS the
		// operator explicitly authored (like "extract", already excluded), and
		// the generic high-entropy pass was corrupting legitimate structured
		// output (long IDs, URL slugs) with [REDACTED] mid-string. Known-format
		// secrets a page could leak are still caught when surfaced via the
		// redacted ops above.
	default:
		return resp
	}

	noRedact, _ := req.Args["no_redact"].(bool)
	if noRedact {
		origin := ""
		tabID, _ := req.Args["tab"].(string)
		if tab, err := d.findTab(tabID); err == nil {
			origin = perms.NormalizeOrigin(tab.URL)
		}
		if origin == "" {
			origin = "about:blank"
		}

		if perms.Resolve(d.currentMode(), origin, perms.CapNoRedact) != perms.DecisionAllow {
			return errorResponse(exit.New(exit.Permission, "no-redact is a hard guardrail and cannot be disabled"))
		}
		return resp
	}

	resp.Data = redact.RedactJSON(resp.Data)
	return resp
}

func (d *Daemon) findTab(tabID string) (Tab, error) {
	tabs, err := d.listTabs()
	if err != nil {
		return Tab{}, err
	}
	if len(tabs) == 0 {
		return Tab{}, exit.New(exit.NotFound, "no open tabs in %s", d.br.Label)
	}

	tabIDLower := strings.ToLower(strings.TrimSpace(tabID))
	if tabIDLower == "" && len(tabs) == 1 {
		return tabs[0], nil
	}

	for _, t := range tabs {
		if strings.EqualFold(t.ID, tabIDLower) || strings.EqualFold(shortTabID(t.ID), tabIDLower) {
			return t, nil
		}
	}
	// Prefix match
	for _, t := range tabs {
		if strings.HasPrefix(strings.ToLower(t.ID), tabIDLower) {
			return t, nil
		}
	}

	return Tab{}, exit.New(exit.NotFound, "tab %q not found (run: bxw list tabs %s)", tabID, d.br.Name)
}

func (d *Daemon) tabSession(tabID string) (*tabSession, error) {
	tab, err := d.findTab(tabID)
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	if sess := d.sessions[tab.ID]; sess != nil && sess.conn != nil && sess.conn.closeErr == nil {
		d.mu.Unlock()
		return sess, nil
	}
	d.mu.Unlock()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
	tc, err := dialTab(dialCtx, tab.WS)
	dialCancel()
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, _ = cdp.Call(ctx, tc, page.Enable, page.EnableParams{})
	_, _ = cdp.Call(ctx, tc, emulation.SetFocusEmulationEnabled, emulation.SetFocusEmulationEnabledParams{Enabled: true})
	_, _ = cdp.Call(ctx, tc, dom.Enable, dom.EnableParams{})
	_, _ = cdp.Call(ctx, tc, accessibility.Enable, cdp.Empty{})
	_, _ = cdp.Call(ctx, tc, runtime.Enable, cdp.Empty{})
	_, _ = cdp.Call(ctx, tc, cdplog.Enable, cdp.Empty{})
	_, _ = cdp.Call(ctx, tc, network.Enable, network.EnableParams{})

	wctx, wcancel := context.WithCancel(context.Background())
	sess := &tabSession{
		id:           tab.ID,
		wsURL:        tab.WS,
		conn:         tc,
		refs:         make(map[string]cdp.BackendNodeID),
		refDescs:     make(map[string]RefDescriptor),
		consoleBuf:   newRingBuffer(500),
		netBuf:       newRingBuffer(500),
		inFlightReqs: make(map[network.RequestID]time.Time),
		d:            d,
		watchCancel:  wcancel,
	}
	sess.watchDialogs(wctx)
	sess.startDebugCapture(wctx)

	d.mu.Lock()
	d.sessions[tab.ID] = sess
	d.mu.Unlock()

	return sess, nil
}

func shortTabID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func allowLocalhostNav() bool {
	return os.Getenv("BXW_ALLOW_LOCALHOST") == "1" || config.IsDevMode()
}

func (d *Daemon) setActiveTabID(tabID string) {
	if tabID == "" {
		return
	}
	d.mu.Lock()
	d.activeTabID = tabID
	d.mu.Unlock()
}

func (d *Daemon) getActiveTabID() string {
	d.mu.Lock()
	id := d.activeTabID
	d.mu.Unlock()
	return id
}

func isReadOnlyBlocked(req Request) bool {
	ro := os.Getenv("BXW_READ_ONLY") == "1" || os.Getenv("BXW_READONLY") == "1"
	if !ro && req.Args != nil {
		ro, _ = req.Args["read_only"].(bool)
	}
	if !ro {
		return false
	}
	switch req.Op {
	case "click", "fill", "type", "key", "drag", "upload", "dialog", "eval", "cdp":
		return true
	default:
		return false
	}
}

func (d *Daemon) checkRateLimit() error {
	const maxActions = 60
	const window = 10 * time.Second
	now := time.Now()
	cutoff := now.Add(-window)

	d.mu.Lock()
	defer d.mu.Unlock()
	kept := d.actionTimes[:0]
	for _, t := range d.actionTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= maxActions {
		d.actionTimes = kept
		return exit.New(exit.Permission, "rate limit exceeded: max %d mutating actions per %s", maxActions, window)
	}
	d.actionTimes = append(kept, now)
	return nil
}

func errorResponse(err error) Response {
	var e *exit.Error
	if errorsAs(err, &e) {
		return Response{Error: e.Msg, Code: int(e.Class)}
	}
	return Response{Error: fmt.Sprint(err), Code: int(exit.Upstream)}
}

// gifArgInt reads an int arg (JSON numbers arrive as float64), returning def if absent.
func gifArgInt(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return def
}

func errorsAs(err error, target any) bool {
	if e, ok := err.(*exit.Error); ok {
		if ptr, ok := target.(**exit.Error); ok {
			*ptr = e
			return true
		}
	}
	return false
}
