package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	jsonv2 "github.com/chromedp/cdproto/cdp/jsonv2"
	"github.com/chromedp/cdproto/target"

	"bxw/internal/browser"
	"bxw/internal/config"
	"bxw/internal/exit"
	"bxw/internal/osport"
)

func newNonce() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// browserWS returns the DevTools browser-level WebSocket URL from /json/version.
func (d *Daemon) browserWS() (string, error) {
	d.mu.Lock()
	port := d.cdpPort
	d.mu.Unlock()
	if port == 0 {
		discovered, err := d.discoverPort()
		if err != nil {
			return "", err
		}
		port = discovered
	}

	resp, err := (&http.Client{Timeout: 5 * time.Second}).
		Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
	if err != nil {
		return "", exit.New(exit.Upstream, "reach DevTools /json/version on port %d: %v", port, err)
	}
	defer resp.Body.Close()

	var ver struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ver); err != nil {
		return "", exit.New(exit.Upstream, "decode /json/version: %v", err)
	}
	if ver.WebSocketDebuggerURL == "" {
		return "", exit.New(exit.Upstream, "no webSocketDebuggerUrl reported by /json/version")
	}
	return ver.WebSocketDebuggerURL, nil
}

// BrowserConn is a handle to the daemon's long-lived, mutex-guarded browser-level
// CDP connection. Target-level calls serialize cleanly over one socket with auto-healing.
type BrowserConn struct {
	d *Daemon
}

func (b *BrowserConn) Call(ctx context.Context, method string, params, result any) error {
	b.d.bconnMu.Lock()
	defer b.d.bconnMu.Unlock()

	tc, err := b.d.ensureBrowserConnLocked(ctx)
	if err != nil {
		return err
	}
	err = tc.Call(ctx, method, params, result)
	if err != nil {
		tc.mu.Lock()
		closed := tc.closeErr != nil
		tc.mu.Unlock()
		if closed || strings.Contains(err.Error(), "closed") {
			_ = tc.Close()
			b.d.sharedBConn = nil
			b.d.sharedBConnWS = ""
			if tc2, err2 := b.d.ensureBrowserConnLocked(ctx); err2 == nil {
				return tc2.Call(ctx, method, params, result)
			}
		}
	}
	return err
}

// Close is a no-op because the underlying browser connection is shared and long-lived.
func (b *BrowserConn) Close() error { return nil }

// Subscribe implements cdp.Session on the shared browser connection.
func (b *BrowserConn) Subscribe(method string) (<-chan jsonv2.Value, func()) {
	b.d.bconnMu.Lock()
	defer b.d.bconnMu.Unlock()
	tc, err := b.d.ensureBrowserConnLocked(context.Background())
	if err != nil {
		ch := make(chan jsonv2.Value)
		close(ch)
		return ch, func() {}
	}
	return tc.Subscribe(method)
}

func (d *Daemon) ensureBrowserConnLocked(ctx context.Context) (*TabConn, error) {
	wsURL, err := d.browserWS()
	if err != nil {
		return nil, err
	}
	if d.sharedBConn != nil && d.sharedBConnWS == wsURL {
		d.sharedBConn.mu.Lock()
		alive := d.sharedBConn.closeErr == nil
		d.sharedBConn.mu.Unlock()
		if alive {
			return d.sharedBConn, nil
		}
		_ = d.sharedBConn.Close()
		d.sharedBConn = nil
		d.sharedBConnWS = ""
	}
	tc, err := dialTab(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	d.sharedBConn = tc
	d.sharedBConnWS = wsURL
	return tc, nil
}

func (d *Daemon) browserConn(ctx context.Context) (*BrowserConn, error) {
	d.bconnMu.Lock()
	_, err := d.ensureBrowserConnLocked(ctx)
	d.bconnMu.Unlock()
	if err != nil {
		return nil, err
	}
	return &BrowserConn{d: d}, nil
}

func (d *Daemon) profileNames() map[string]string {
	m := map[string]string{}
	ps, err := browser.Profiles(d.br)
	if err != nil {
		return m
	}
	for _, p := range ps {
		m[p.Dir] = p.Name
	}
	return m
}

func (d *Daemon) resolveProfile(ref string) (browser.Profile, error) {
	ps, err := browser.Profiles(d.br)
	if err != nil {
		// When Local State does not exist yet (e.g. brand-new profile or CI runner),
		// default to the standard "Default" profile.
		if ref == "" || strings.EqualFold(ref, "default") {
			return browser.Profile{Dir: "Default", Name: "Default"}, nil
		}
		return browser.Profile{}, err
	}
	if len(ps) == 0 {
		return browser.Profile{Dir: "Default", Name: "Default"}, nil
	}
	if ref == "" {
		return ps[0], nil
	}
	return browser.FindProfile(ps, ref)
}

func (d *Daemon) learn(ctx cdp.BrowserContextID, dir string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.profileOf == nil {
		d.profileOf = make(map[cdp.BrowserContextID]string)
	}
	for c, ddir := range d.profileOf {
		if ddir == dir {
			delete(d.profileOf, c)
		}
	}
	d.profileOf[ctx] = dir
}

func (d *Daemon) launchInProfile(profileDir, rawURL string) error {
	p := osport.Current()
	args := []string{"--profile-directory=" + profileDir, rawURL}

	d.mu.Lock()
	port := d.cdpPort
	isHeadless := d.headless
	d.mu.Unlock()

	// If this daemon manages an agent instance, pass its user data dir
	if port != 0 {
		agentDir := filepath.Join(p.LocalAppData(), "bxw", d.br.Name+"-agent")
		args = append([]string{"--user-data-dir=" + agentDir}, args...)
	}
	if isHeadless {
		args = append(args, "--headless=new")
	}

	_, err := p.SpawnDetached(d.br.Exe, args)
	return err
}

func (d *Daemon) browserTargets(ctx context.Context, bconn cdp.Session) ([]*target.Info, error) {
	res, err := cdp.Call(ctx, bconn, target.GetTargets, target.GetTargetsParams{})
	if err != nil {
		return nil, err
	}
	return res.TargetInfos, nil
}

// contextFor returns the BrowserContextID of profileDir, running a nonce probe if unknown.
func (d *Daemon) contextFor(ctx context.Context, bconn cdp.Session, dir string) (cdp.BrowserContextID, string, error) {
	targets, err := d.browserTargets(ctx, bconn)
	if err == nil {
		d.mu.Lock()
		for _, t := range targets {
			if t.Type == "page" && d.profileOf[t.BrowserContextID] == dir {
				d.mu.Unlock()
				return t.BrowserContextID, "", nil
			}
		}
		// Fresh profile / single profile Default: learn from first open page context.
		// On fresh profiles, Chromium may spawn first-run/welcome tabs (e.g. chrome://welcome)
		// whose BrowserContextID represents the default context.
		if len(d.profileOf) == 0 && (dir == "Default" || dir == "") {
			var fallbackTarget *target.Info
			for _, t := range targets {
				if t.Type == "page" {
					if !strings.HasPrefix(t.URL, "chrome://") && !strings.HasPrefix(t.URL, "edge://") {
						fallbackTarget = t
						break
					}
					if fallbackTarget == nil {
						fallbackTarget = t
					}
				}
			}
			if fallbackTarget != nil {
				d.profileOf[fallbackTarget.BrowserContextID] = "Default"
				d.mu.Unlock()
				return fallbackTarget.BrowserContextID, "", nil
			}
		}
		d.mu.Unlock()
	}

	// Not found; run nonce probe
	nonce := newNonce()
	probeURL := browser.ProbeURL(nonce)

	if err := d.launchInProfile(dir, probeURL); err != nil {
		return "", "", exit.New(exit.Upstream, "launch probe in %s: %v", dir, err)
	}

	deadline := time.Now().Add(10 * time.Second)
	marker := browser.ProbeMarker + nonce

	// On a fresh profile, Chrome spawns first-run/welcome tabs (chrome://welcome) that can
	// swallow or delay the probe URL navigation. We poll for the specific marker probe tab,
	// but if not seen after a short grace period, relax the predicate to accept the first available
	// page target (preferring non-internal pages, or accepting first-run pages) associated with the launch.
	var firstRunFallback *target.Info
	for time.Now().Before(deadline) && ctx.Err() == nil {
		all, err := d.browserTargets(ctx, bconn)
		if err == nil {
			for _, t := range all {
				if t.Type == "page" {
					if strings.Contains(t.URL, marker) {
						d.learn(t.BrowserContextID, dir)
						return t.BrowserContextID, string(t.TargetID), nil
					}
					// Track potential first-run / welcome tab fallback
					if firstRunFallback == nil {
						firstRunFallback = t
					} else if (strings.HasPrefix(firstRunFallback.URL, "chrome://") || strings.HasPrefix(firstRunFallback.URL, "edge://")) &&
						(!strings.HasPrefix(t.URL, "chrome://") && !strings.HasPrefix(t.URL, "edge://")) {
						firstRunFallback = t
					}
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	// If probe tab was swallowed by a fresh profile first-run window, use the fallback page target
	if firstRunFallback != nil {
		d.learn(firstRunFallback.BrowserContextID, dir)
		return firstRunFallback.BrowserContextID, "", nil
	}

	return "", "", exit.New(exit.Upstream, "timed out waiting for probe tab in profile %s", dir)
}

func (d *Daemon) closeTarget(targetID string) error {
	if targetID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	bconn, err := d.browserConn(ctx)
	if err != nil {
		return err
	}
	defer bconn.Close()

	_, err = cdp.Call(ctx, bconn, target.CloseTarget, target.CloseTargetParams{TargetID: target.ID(targetID)})
	d.mu.Lock()
	if sess, ok := d.sessions[targetID]; ok {
		delete(d.sessions, targetID)
		d.mu.Unlock()
		if sess != nil {
			if sess.watchCancel != nil {
				sess.watchCancel()
			}
			if sess.conn != nil {
				_ = sess.conn.Close()
			}
		}
	} else {
		d.mu.Unlock()
	}
	return err
}

// warmPool pre-opens up to n (max 4) idle background about:blank tabs (L7).
func (d *Daemon) warmPool(n int) int {
	if n <= 0 {
		return 0
	}
	if n > 4 {
		n = 4
	}
	d.warmMu.Lock()
	have := len(d.warmTabs)
	d.warmMu.Unlock()

	added := 0
	for i := have; i < n; i++ {
		tab, err := d.open("", "about:blank", 10*time.Second)
		if err != nil {
			break
		}
		d.warmMu.Lock()
		d.warmTabs = append(d.warmTabs, tab.ID)
		d.warmMu.Unlock()
		added++
	}
	return added
}

func (d *Daemon) acquireWarmTab(rawURL string, timeout time.Duration) (Tab, bool) {
	d.warmMu.Lock()
	if len(d.warmTabs) == 0 {
		d.warmMu.Unlock()
		return Tab{}, false
	}
	tabID := d.warmTabs[0]
	d.warmTabs = d.warmTabs[1:]
	d.warmMu.Unlock()

	act, err := d.gotoURL(tabID, rawURL, timeout)
	if err != nil {
		return Tab{}, false
	}
	return Tab{
		ID:    tabID,
		Type:  "page",
		Title: act.Title,
		URL:   act.URL,
	}, true
}

func (d *Daemon) open(profileRef, rawURL string, timeout time.Duration) (Tab, error) {
	if err := browser.CheckURL(rawURL); err != nil {
		return Tab{}, err
	}
	if profileRef == "" && rawURL != "about:blank" {
		if tab, ok := d.acquireWarmTab(rawURL, timeout); ok {
			return tab, nil
		}
	}

	prof, err := d.resolveProfile(profileRef)
	if err != nil {
		return Tab{}, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	bconn, err := d.browserConn(ctx)
	if err != nil {
		return Tab{}, err
	}
	defer bconn.Close()

	d.mu.Lock()
	hlOpen := d.headless
	profDirOpen := d.profileDir
	d.mu.Unlock()
	followOpen := config.IsFollowEnabled()
	// Remember the window the user is working in (e.g. the bxw composer or their
	// editor) so a background tab open never steals their focus, even if Chrome
	// raises itself on target creation.
	var savedForeground uintptr
	if !followOpen && !hlOpen {
		savedForeground = osport.Current().CaptureForeground()
	}

	// Hold launchMu only for browser context probe + target creation / process launch
	// so parallel callers (e.g. bxw visit) can load and inspect pages concurrently.
	d.launchMu.Lock()
	ctxID, probeID, err := d.contextFor(ctx, bconn, prof.Dir)
	if err != nil {
		d.launchMu.Unlock()
		return Tab{}, err
	}
	if probeID != "" {
		defer func() {
			_ = d.closeTarget(probeID)
		}()
	}

	// Try Target.createTarget directly.
	// Keep the tab and browser window in the background unless follow mode is enabled
	// so opening tabs does not pop Chrome over the user's active screen (use Show button).
	var newTargetID target.ID
	createParams := target.CreateTargetParams{URL: rawURL}
	if !followOpen {
		focusFalse := false
		createParams.Focus = &focusFalse
		if !hlOpen {
			bgTrue := true
			createParams.Background = &bgTrue
		}
	}
	if ctxID != "" {
		createParams.BrowserContextID = ctxID
	}
	res, err := cdp.Call(ctx, bconn, target.CreateTarget, createParams)
	if err == nil && res.TargetID != "" {
		newTargetID = res.TargetID
	}

	// Fallback to launchInProfile if createTarget did not return a target ID
	unlocked := false
	if newTargetID == "" {
		beforeTargets, err := d.browserTargets(ctx, bconn)
		if err != nil {
			d.launchMu.Unlock()
			return Tab{}, exit.New(exit.Upstream, "query targets before open: %v", err)
		}

		seen := make(map[target.ID]bool, len(beforeTargets))
		for _, t := range beforeTargets {
			seen[t.TargetID] = true
		}

		if err := d.launchInProfile(prof.Dir, rawURL); err != nil {
			d.launchMu.Unlock()
			return Tab{}, exit.New(exit.Upstream, "launch URL in profile %s: %v", prof.Dir, err)
		}
		// Release launchMu before polling so parallel opens don't stall behind a 20s wait (C3).
		d.launchMu.Unlock()
		unlocked = true

		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			current, err := d.browserTargets(ctx, bconn)
			if err == nil {
				for _, t := range current {
					if t.Type == "page" && !seen[t.TargetID] && string(t.TargetID) != probeID && t.BrowserContextID == ctxID {
						newTargetID = t.TargetID
						break
					}
				}
			}
			if newTargetID != "" {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	if !unlocked {
		d.launchMu.Unlock()
	}

	if newTargetID == "" {
		return Tab{}, exit.New(exit.Upstream, "timed out waiting for new tab in profile %s", prof.Name)
	}

	// Query target info to return title and URL
	title := ""
	allTargets, err := d.browserTargets(ctx, bconn)
	if err == nil {
		for _, t := range allTargets {
			if t.TargetID == newTargetID {
				title = t.Title
				break
			}
		}
	}

	tab := Tab{
		ID:         string(newTargetID),
		Type:       "page",
		Title:      title,
		URL:        rawURL,
		Profile:    prof.Name,
		ProfileDir: prof.Dir,
	}

	// Follow mode: bring newly opened tab to front; otherwise push window back behind active app.
	if config.IsFollowEnabled() {
		_, _ = cdp.Call(ctx, bconn, target.ActivateTarget, target.ActivateTargetParams{TargetID: newTargetID})
	} else if !hlOpen {
		targetDir := profDirOpen
		if targetDir == "" {
			if prof.Dir != "" && prof.Dir != "Default" {
				targetDir = prof.Dir
			} else {
				targetDir = d.br.DataDir
			}
		}
		if targetDir != "" {
			osport.Current().SendProfileWindowToBack(targetDir)
		}
		// Re-assert whatever window the user was working in, so a background tab
		// open never steals focus even if Chrome raised itself on creation.
		osport.Current().RestoreForeground(savedForeground)
	}
	d.highlightActiveTab(tab.ID, tab.Title, tab.URL)

	return tab, nil
}
