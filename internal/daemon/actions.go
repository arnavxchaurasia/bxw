package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"

	"bxw/internal/applicant"
	"bxw/internal/cache"
	"bxw/internal/config"
	"bxw/internal/contextmgr"
	"bxw/internal/exit"
	"bxw/internal/history"
	"bxw/internal/osport"
	"bxw/internal/perms"
	"bxw/internal/safety"
)

// ActResult describes what an action performed and whether navigation or dialogs occurred.
type ActResult struct {
	URL          string   `json:"url"`
	Title        string   `json:"title"`
	Navigated    bool     `json:"navigated"`
	NewTabs      []string `json:"new_tabs,omitempty"`
	Dialog       *Dialog  `json:"dialog,omitempty"`
	ChangedNodes int      `json:"changed_nodes,omitempty"`
	Terse        string   `json:"terse,omitempty"`
	Delta        string   `json:"delta,omitempty"`
	RawDiff      string   `json:"raw_diff,omitempty"`
	DiffBlob     string   `json:"diff_blob,omitempty"`
	Hint         string   `json:"hint,omitempty"`
}

func (r ActResult) TerseSummary(action string) string {
	if r.Hint != "" {
		return fmt.Sprintf("%s -> %s [%s]", action, r.URL, r.Hint)
	}
	if r.Delta != "" {
		return fmt.Sprintf("%s -> %s", action, r.Delta)
	}
	if r.Navigated {
		return fmt.Sprintf("%s -> navigated to %s (%s)", action, r.URL, r.Title)
	}
	if r.Dialog != nil {
		return fmt.Sprintf("%s -> dialog: %s (%q)", action, r.Dialog.Type, r.Dialog.Message)
	}
	if r.ChangedNodes > 0 {
		return fmt.Sprintf("%s -> %d nodes changed", action, r.ChangedNodes)
	}
	return fmt.Sprintf("%s -> done", action)
}

func (d *Daemon) actOn(tabID string, timeout time.Duration, fn func(ctx context.Context, sess *tabSession) error) (ActResult, error) {
	if err := d.checkRateLimit(); err != nil {
		return ActResult{}, err
	}
	sess, err := d.tabSession(tabID)
	if err != nil {
		return ActResult{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if err := sess.ensureAlive(context.Background()); err != nil {
		return ActResult{}, err
	}

	if err := sess.errIfDialog(); err != nil {
		return ActResult{}, err
	}

	actx, interrupt := context.WithCancelCause(context.Background())
	defer interrupt(nil)

	sess.dmu.Lock()
	sess.interrupt = interrupt
	sess.dmu.Unlock()
	defer func() {
		sess.dmu.Lock()
		sess.interrupt = nil
		sess.dmu.Unlock()
	}()

	loader := sess.loaderID(actx)
	var started atomic.Bool
	frameStarts := cdp.Events(actx, sess.conn, page.FrameStartedLoading)
	go func() {
		for _, err := range frameStarts {
			if err != nil {
				return
			}
			started.Store(true)
		}
	}()

	ctx, cancel := context.WithTimeout(actx, timeout)
	defer cancel()

	d.mu.Lock()
	headless := d.headless
	d.mu.Unlock()
	if !headless {
		SetTabWorkingVisual(ctx, sess.conn, true, "working")
		defer d.scheduleClearWorkingVisual(sess)
	}

	err = fn(ctx, sess)
	if errors.Is(context.Cause(actx), errDialog) {
		return ActResult{Dialog: sess.pendingDialog()}, nil
	}
	if err != nil {
		return ActResult{}, err
	}

	sess.settle(actx, &started)
	if errors.Is(context.Cause(actx), errDialog) {
		return ActResult{Dialog: sess.pendingDialog()}, nil
	}

	r := ActResult{}
	r.Navigated = sess.loaderID(actx) != loader
	r.URL, r.Title = sess.location(actx)

	// Follow mode: bring tab to front if enabled
	if config.IsFollowEnabled() {
		_, _ = cdp.Call(ctx, sess.conn, page.BringToFront, cdp.Empty{})
	}
	d.highlightActiveTab(tabID, r.Title, r.URL)

	// Check post-action node changes against stored baseline (bounded AX + DOM fallback, A1).
	if base, err := LoadTabState(d.br.Name, tabID); err == nil && len(base.Nodes) > 0 {
		nodes, refs, descs, err := captureAXSnapshotNodes(actx, sess, false)
		if err == nil {
			rawDiff, changedCount := DiffSnapshots(base.Nodes, nodes)
			r.ChangedNodes = changedCount
			if r.Navigated || len(sess.refDescs) == 0 {
				// New page or first capture: adopt the freshly built refs.
				sess.refs = refs
				sess.refDescs = descs
				if cur := sess.loaderID(actx); cur != "" {
					sess.refLoader = cur
				}
			}
			// Same-page mutation: deliberately DO NOT replace sess.refs/refDescs.
			// A sibling interaction (toggling a checkbox, opening a modal) must not
			// renumber or drop refs the agent still holds — the earlier attempt to
			// rebuild/reconcile them orphaned every ref because the recapture path
			// and the baseline snapshot use different Identity schemes. Stale refs
			// now fail cleanly at use via backend-id resolution, and new elements
			// surface on the next explicit snapshot. This recapture only feeds the
			// diff below.
			if rawDiff != "" && rawDiff != "unchanged\n" {
				if uri, _, err := cache.Put([]byte(rawDiff), ".txt"); err == nil {
					r.DiffBlob = uri
				}
				if len(rawDiff) > 1500 {
					r.RawDiff = rawDiff[:1500] + "\n…[full diff in diff_blob]"
				} else {
					r.RawDiff = rawDiff
				}
			}
			r.Delta = ClassifyDelta(base.Nodes, nodes, r.Navigated, r.URL, r.Title, r.Dialog)
			_ = SaveTabState(d.br.Name, tabID, Snapshot{URL: r.URL, Title: r.Title, Nodes: nodes, Hash: ComputeHash(nodes)}, sess.refs)
		}
	} else {
		// Even without baseline nodes, classify navigation/dialog
		r.Delta = ClassifyDelta(nil, nil, r.Navigated, r.URL, r.Title, r.Dialog)
	}

	if r.Navigated {
		_ = history.Log(d.br.Name, "Default", tabID, r.URL, r.Title, "agent")
	}

	// F2: Record action in durable session model and append dated note
	summaryText := r.TerseSummary("act")
	_ = contextmgr.RecordAction(d.br.Name, "default", tabID, "action", summaryText, "", "")

	return r, nil
}

// F5 threshold constants: when mutations exceed these ratios, snapshot returns wholesale replacement.
const (
	WholesaleThresholdChangedRatio = 0.70 // Changed nodes >= 70% of baseline
	WholesaleThresholdTextLenRatio = 0.85 // Diff text length >= 85% of full snapshot text
)

func (d *Daemon) snapshot(tabID string, full bool, scopeRef, findQuery string, budget int, timeout time.Duration) (Snapshot, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return Snapshot{}, err
	}
	d.setActiveTabID(sess.id)
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if err := sess.errIfDialog(); err != nil {
		return Snapshot{}, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := sess.ensureAlive(ctx); err != nil {
		return Snapshot{}, err
	}

	// L3: Scoped --ref drill-down uses Accessibility.getPartialAXTree when the ref's
	// BackendNodeID is known on the current page, avoiding a full-document AXTree fetch.
	if scopeRef != "" {
		if bid, ok := sess.refs[scopeRef]; ok && bid != 0 && sess.refLoader == sess.loaderID(ctx) {
			noRel := false
			if part, pErr := cdp.Call(ctx, sess.conn, accessibility.GetPartialAXTree, accessibility.GetPartialAXTreeParams{
				BackendNodeID:  bid,
				FetchRelatives: &noRel,
			}); pErr == nil && len(part.Nodes) > 0 {
				present := make(map[accessibility.NodeID]bool, len(part.Nodes))
				for _, pn := range part.Nodes {
					present[pn.NodeID] = true
				}
				for _, pn := range part.Nodes {
					if pn.ParentID != "" && !present[pn.ParentID] {
						pn.ParentID = ""
						break
					}
				}
				pNodes, pRefs, pDescs := buildSnapshotOffset(part.Nodes, len(sess.refs))
				if len(pNodes) > 0 {
					oldRootRef := pNodes[0].Ref
					if oldRootRef != scopeRef {
						pNodes[0].Ref = scopeRef
						if d0, ok := pDescs[oldRootRef]; ok {
							delete(pDescs, oldRootRef)
							pDescs[scopeRef] = d0
						}
						delete(pRefs, oldRootRef)
						pRefs[scopeRef] = bid
					}
					for k, v := range pRefs {
						sess.refs[k] = v
					}
					for k, v := range pDescs {
						sess.refDescs[k] = v
					}
					url, title := sess.location(ctx)
					if budget > 0 {
						pre := len(pNodes)
						var elided map[string]int
						pNodes, elided = BudgetSnapshot(pNodes, budget)
						snap := Snapshot{URL: url, Title: title, Nodes: pNodes, Hash: ComputeHash(pNodes), Elided: elided}
						if len(pNodes) < pre {
							snap.TotalNodes = pre
							snap.Truncated = true
						}
						return snap, nil
					}
					return Snapshot{URL: url, Title: title, Nodes: pNodes, Hash: ComputeHash(pNodes)}, nil
				}
			}
		}
	}

	nodes, refs, descs, err := captureAXSnapshotNodes(ctx, sess, true)
	if err != nil {
		return Snapshot{}, err
	}
	sess.refs = refs
	sess.refDescs = descs
	sess.refLoader = sess.loaderID(ctx)

	url, title := sess.location(ctx)
	currHash := ComputeHash(nodes)

	// Scoped subtree or find filter
	filteredNodes := nodes
	if scopeRef != "" {
		filteredNodes = FilterSubtree(nodes, scopeRef)
	} else if findQuery != "" {
		filteredNodes = FilterFind(nodes, findQuery)
	}

	// C4: Region memoization against stored F2 SessionModel region hashes
	var prevRegionHashes map[string]string
	if sc, err := contextmgr.LoadSession("default"); err == nil && sc.RegionHashes != nil {
		prevRegionHashes = sc.RegionHashes
	}

	var memoized map[string]MemoizedRegion
	var newRegionHashes map[string]string
	// Compute region hashes when unscoped; only elide/memoize output when !full (F22).
	if scopeRef == "" && findQuery == "" {
		memNodes, memMap, hashes := MemoizeRegions(filteredNodes, prevRegionHashes)
		newRegionHashes = hashes
		if !full {
			filteredNodes = memNodes
			memoized = memMap
		}
	}

	var elided map[string]int
	preBudgetCount := len(filteredNodes)
	truncated := false
	if budget > 0 {
		filteredNodes, elided = BudgetSnapshot(filteredNodes, budget)
		if len(filteredNodes) < preBudgetCount {
			truncated = true
		}
	}

	snap := Snapshot{
		URL:      url,
		Title:    title,
		Nodes:    filteredNodes,
		Hash:     currHash,
		Elided:   elided,
		Memoized: memoized,
	}
	if truncated {
		snap.TotalNodes = preBudgetCount
		snap.Truncated = true
	}

	// Diff snapshots against stored baseline on disk (Pillar B)
	base, err := LoadTabState(d.br.Name, tabID)
	hasBaseline := (err == nil && len(base.Nodes) > 0)

	if !full && hasBaseline && scopeRef == "" && findQuery == "" {
		diff, changedCount := DiffSnapshots(base.Nodes, nodes)
		if diff == "unchanged\n" {
			snap.Unchanged = true
			snap.Diff = diff
		} else {
			// F5: If the diff degenerates to ~full page replacement (changed >= 70% of baseline,
			// or diff length >= 85% of full snapshot text), return full snapshot with note and reset baseline
			fullTextLen := len(Snapshot{URL: url, Title: title, Nodes: nodes}.Text())
			isWholesale := (float64(changedCount) >= WholesaleThresholdChangedRatio*float64(len(base.Nodes))) ||
				(fullTextLen > 0 && float64(len(diff)) >= WholesaleThresholdTextLenRatio*float64(fullTextLen))

			if isWholesale {
				snap.PageReplaced = true
				snap.Diff = "" // Clear diff so full snapshot formats with [page replaced — full snapshot]
			} else {
				snap.Diff = diff
			}
		}
	}

	// Save baseline to disk: state/<browser>/<tab>.json
	_ = SaveTabState(d.br.Name, tabID, Snapshot{URL: url, Title: title, Nodes: nodes, Hash: currHash}, refs)

	// F2: Update structured machine state with latest snapshot digest and region hashes (C4)
	if sc, err := contextmgr.LoadSession("default"); err == nil {
		sc.Browser = d.br.Name
		sc.ActiveTab = tabID
		sc.URL = url
		sc.Title = title
		sc.LastSnapshot = currHash
		if len(newRegionHashes) > 0 {
			if sc.RegionHashes == nil {
				sc.RegionHashes = make(map[string]string)
			}
			for k, v := range newRegionHashes {
				sc.RegionHashes[k] = v
			}
		}
		_ = contextmgr.SaveSession(sc)
	}

	d.maybePromptCaptcha(url, title, nodes)
	d.highlightActiveTab(tabID, title, url)
	d.mu.Lock()
	headlessSnap := d.headless
	d.mu.Unlock()
	if !headlessSnap {
		SetTabWorkingVisual(ctx, sess.conn, true, "snapshot")
		d.scheduleClearWorkingVisual(sess)
	}

	return snap, nil
}

func (d *Daemon) highlightActiveTab(tabID, title, rawURL string) {
	d.setActiveTabID(tabID)
	d.mu.Lock()
	headless := d.headless
	profileDir := d.profileDir
	d.mu.Unlock()
	if headless {
		return
	}
	if tabID != "" && config.IsFollowEnabled() && !isDispatchActive() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if bconn, err := d.browserConn(ctx); err == nil {
			_, _ = cdp.Call(ctx, bconn, target.ActivateTarget, target.ActivateTargetParams{TargetID: target.ID(tabID)})
			_ = bconn.Close()
		}
		cancel()
	}
	if profileDir != "" {
		osport.Current().SetOverlayActiveTab(profileDir, shortTabLabel(title, rawURL), rawURL)
	}
}

func (d *Daemon) switchToTab(tabID, title, rawURL string) {
	d.setActiveTabID(tabID)
	d.mu.Lock()
	headless := d.headless
	profileDir := d.profileDir
	d.mu.Unlock()
	if headless {
		return
	}
	if tabID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if bconn, err := d.browserConn(ctx); err == nil {
			_, _ = cdp.Call(ctx, bconn, target.ActivateTarget, target.ActivateTargetParams{TargetID: target.ID(tabID)})
			_ = bconn.Close()
		}
		cancel()
	}
	if profileDir != "" {
		osport.Current().SetOverlayActiveTab(profileDir, shortTabLabel(title, rawURL), rawURL)
	}
}

func shortTabLabel(title, rawURL string) string {
	host := ""
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		host = strings.TrimPrefix(u.Host, "www.")
	}
	t := strings.TrimSpace(title)
	if len([]rune(t)) > 36 {
		t = string([]rune(t)[:36]) + "…"
	}
	switch {
	case host != "" && t != "":
		return host + " — " + t
	case host != "":
		return host
	default:
		return t
	}
}

var (
	benignClickRe = regexp.MustCompile(`(?i)\b(remove filter|remove tag|remove chip|clear filter|delete draft|confirm email|confirm password|subscribe to newsletter)\b`)
	deleteClickRe = regexp.MustCompile(`(?i)\b(delete|remove|destroy|close account|deactivate account|delete account|revoke|purge|terminate|cancel subscription|unsubscribe all|disable 2fa|remove 2fa|transfer ownership|reset password|change password)\b`)
	buyClickRe    = regexp.MustCompile(`(?i)\b(buy|purchase|place order|checkout|pay now|confirm payment|transfer|subscribe|upgrade plan|complete order|send money|wire|authorize payment|confirm order|donate)\b`)
	submitClickRe = regexp.MustCompile(`(?i)\b(submit|apply now|send application|submit application|confirm|send message|send email|post comment|publish|send invite|authorize|allow access|grant access|connect account)\b`)
)

func highRiskClickCapability(name string) string {
	if benignClickRe.MatchString(name) {
		return ""
	}
	if deleteClickRe.MatchString(name) {
		return perms.CapDelete
	}
	if buyClickRe.MatchString(name) {
		return perms.CapPurchase
	}
	if submitClickRe.MatchString(name) {
		return perms.CapFormSubmit
	}
	return ""
}

func (d *Daemon) maybePromptCaptcha(curURL, title string, nodes []SnapNode) {
	d.mu.Lock()
	headless := d.headless
	profileDir := d.profileDir
	lastURL := d.lastPromptURL
	lastAt := d.lastPromptAt
	d.mu.Unlock()
	if headless || profileDir == "" {
		return
	}
	if curURL == lastURL && time.Since(lastAt) < 60*time.Second {
		return
	}

	detected := containsCaptchaSignal(curURL) || containsCaptchaSignal(title)
	if !detected {
		limit := len(nodes)
		if limit > 40 {
			limit = 40
		}
		for _, n := range nodes[:limit] {
			if containsCaptchaSignal(n.Name) {
				detected = true
				break
			}
		}
	}
	if !detected {
		return
	}

	d.mu.Lock()
	d.lastPromptURL = curURL
	d.lastPromptAt = time.Now()
	d.mu.Unlock()

	osport.Current().PromptWindowOverlay(d.buildOverlayPrompt(
		profileDir,
		"CAPTCHA / review needed",
		"Click Show to solve it in "+d.br.Label,
		true,
	))
}

func (d *Daemon) scheduleClearWorkingVisual(sess *tabSession) {
	if sess == nil || sess.conn == nil {
		return
	}
	time.AfterFunc(1500*time.Millisecond, func() {
		convMu.Lock()
		busy := dispatchActive
		convMu.Unlock()
		if busy {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		SetTabWorkingVisual(ctx, sess.conn, false, "")
	})
}

func isSavedApplicantDoc(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	// Pre-allow files stored under <DataRoot>/docs or <DataRoot>/applicant_docs.
	for _, sub := range []string{"docs", "applicant_docs"} {
		if dir, err := filepath.Abs(filepath.Join(osport.Current().DataRoot(), sub)); err == nil {
			if strings.HasPrefix(strings.ToLower(abs), strings.ToLower(dir)+string(os.PathSeparator)) {
				return true
			}
		}
	}
	p, err := applicant.Load()
	if err != nil || p == nil {
		return false
	}
	matchOrSibling := func(cand string) bool {
		if cand == "" {
			return false
		}
		cabs, err := filepath.Abs(cand)
		if err != nil {
			return false
		}
		if strings.EqualFold(abs, cabs) {
			return true
		}
		// Allow supporting docs (cover letters, transcripts) in the same folder as a registered resume.
		parent := strings.ToLower(filepath.Dir(cabs))
		if parent != "" && strings.EqualFold(strings.ToLower(filepath.Dir(abs)), parent) {
			return true
		}
		return false
	}
	if matchOrSibling(p.Links.ResumePath) {
		return true
	}
	for _, rp := range p.RolePitches {
		if matchOrSibling(rp.ResumePath) {
			return true
		}
	}
	return false
}

func isTempUploadPath(p string) bool {
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	tmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.ToLower(abs), strings.ToLower(tmp))
}

func containsCaptchaSignal(s string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	for _, kw := range []string{"verify you are human", "recaptcha", "hcaptcha", "cloudflare", "turnstile", "captcha"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (d *Daemon) query(tabID string, params QueryParams, timeout time.Duration) (QueryResult, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return QueryResult{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if err := sess.errIfDialog(); err != nil {
		return QueryResult{}, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := sess.ensureAlive(ctx); err != nil {
		return QueryResult{}, err
	}

	if params.Near == "" && (params.Role != "" || params.Name != "" || params.Text != "") {
		if fastRes, ok := fastDOMQuery(ctx, sess, params); ok {
			return fastRes, nil
		}
	}

	nodes, refs, descs, err := captureAXSnapshotNodes(ctx, sess, false)
	if err != nil {
		return QueryResult{}, err
	}
	sess.refs = refs
	sess.refDescs = descs
	sess.refLoader = sess.loaderID(ctx)

	url, title := sess.location(ctx)
	res := RankNodes(nodes, params)
	res.URL = url
	res.Title = title
	return res, nil
}

// fastDOMQuery resolves scoped role/name/text queries directly via Runtime.evaluate
// without building a full AXTree (L3), preserving existing sess.refs when on the same page.
func fastDOMQuery(ctx context.Context, sess *tabSession, params QueryParams) (QueryResult, bool) {
	limit := params.Limit
	if limit <= 0 {
		limit = 20
	}
	roleQ, _ := json.Marshal(strings.ToLower(strings.TrimSpace(params.Role)))
	nameQ, _ := json.Marshal(strings.ToLower(strings.TrimSpace(params.Name)))
	textQ, _ := json.Marshal(strings.ToLower(strings.TrimSpace(params.Text)))
	js := fmt.Sprintf(`(() => {
		const wantRole = %s, wantName = %s, wantText = %s, limit = %d;
		const els = document.querySelectorAll('a[href], button, input, select, textarea, h1, h2, h3, [role]');
		const out = [];
		const matched = [];
		for (const el of els) {
			if (el.closest('[data-bxw-chrome="1"]')) continue;
			const tag = el.tagName.toLowerCase();
			let role = (el.getAttribute('role') || '').toLowerCase();
			if (!role) {
				if (tag === 'a') role = 'link';
				else if (tag === 'button') role = 'button';
				else if (tag === 'select') role = 'combobox';
				else if (tag === 'textarea') role = 'textbox';
				else if (tag === 'h1' || tag === 'h2' || tag === 'h3') role = 'heading';
				else if (tag === 'input') {
					const t = (el.type || 'text').toLowerCase();
					if (t === 'checkbox') role = 'checkbox';
					else if (t === 'radio') role = 'radio';
					else if (t === 'submit' || t === 'button') role = 'button';
					else role = 'textbox';
				}
			}
			if (wantRole && role !== wantRole) continue;
			const name = (el.getAttribute('aria-label') || el.innerText || el.placeholder || el.name || '').replace(/\s+/g, ' ').trim();
			const lowName = name.toLowerCase();
			if (wantName && !lowName.includes(wantName)) continue;
			if (wantText && !lowName.includes(wantText)) continue;
			matched.push(el);
			out.push({role, name: name.slice(0, 80)});
			if (out.length >= limit) break;
		}
		window.__bxwQMatches = matched;
		return out;
	})()`, string(roleQ), string(nameQ), string(textQ), limit)

	type matchItem struct {
		Role string `json:"role"`
		Name string `json:"name"`
	}
	var items []matchItem
	if err := sess.eval(ctx, js, &items); err != nil || len(items) == 0 {
		return QueryResult{}, false
	}

	curLoader := sess.loaderID(ctx)
	offset := 0
	if sess.refLoader == curLoader && len(sess.refs) > 0 {
		offset = len(sess.refs)
	} else {
		sess.refs = make(map[string]cdp.BackendNodeID)
		sess.refDescs = make(map[string]RefDescriptor)
		sess.refLoader = curLoader
	}

	matches := make([]QueryItem, 0, len(items))
	retByVal := false
	for i, it := range items {
		ref := fmt.Sprintf("e%d", offset+i+1)
		id := fmt.Sprintf("%s|%s||%d", it.Role, it.Name, i)
		sess.refDescs[ref] = RefDescriptor{Role: it.Role, Name: it.Name, Identity: id}
		if evalRes, eErr := cdp.Call(ctx, sess.conn, runtime.Evaluate, runtime.EvaluateParams{
			Expression:    fmt.Sprintf(`window.__bxwQMatches && window.__bxwQMatches[%d]`, i),
			ReturnByValue: &retByVal,
		}); eErr == nil && evalRes.Result != nil && evalRes.Result.ObjectID != "" {
			if desc, dErr := cdp.Call(ctx, sess.conn, dom.DescribeNode, dom.DescribeNodeParams{ObjectID: evalRes.Result.ObjectID}); dErr == nil && desc.Node != nil && desc.Node.BackendNodeID != 0 {
				sess.refs[ref] = desc.Node.BackendNodeID
			}
		}
		matches = append(matches, QueryItem{
			Ref:     ref,
			Role:    it.Role,
			Name:    it.Name,
			Context: fmt.Sprintf("%s %s %q", ref, it.Role, it.Name),
			Score:   100,
		})
	}
	_ = sess.eval(ctx, `delete window.__bxwQMatches; true`, nil)
	url, title := sess.location(ctx)
	return QueryResult{
		URL:   url,
		Title: title,
		Items: matches,
		Total: len(matches),
	}, true
}

// captureAXSnapshotNodes builds the full AX tree (including child iframes) and falls
// back to a lightweight DOM-query snapshot if GetFullAXTree times out on heavy SPAs (#3).
// When extractHrefs is true, it also populates SnapNode.Href on link nodes (#5).
func captureAXSnapshotNodes(ctx context.Context, sess *tabSession, extractHrefs bool) ([]SnapNode, map[string]cdp.BackendNodeID, map[string]RefDescriptor, error) {
	axCtx := ctx
	var axCancel context.CancelFunc
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem > 2500*time.Millisecond {
			axCtx, axCancel = context.WithTimeout(ctx, 2500*time.Millisecond)
		}
	}
	tree, err := cdp.Call(axCtx, sess.conn, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{})
	if axCancel != nil {
		axCancel()
	}
	if err != nil {
		if nodes, refs, descs, fbErr := domFallbackSnapshot(ctx, sess); fbErr == nil && len(nodes) > 0 {
			return nodes, refs, descs, nil
		}
		return nil, nil, nil, exit.New(exit.Upstream, "accessibility getFullAXTree: %v", err)
	}

	nodes, refs, descs := buildSnapshot(tree.Nodes)
	if ft, fErr := cdp.Call(ctx, sess.conn, page.GetFrameTree, cdp.Empty{}); fErr == nil && ft.FrameTree != nil {
		var childFrames []cdp.FrameID
		var collectFrames func(ftNode *page.FrameTree)
		collectFrames = func(ftNode *page.FrameTree) {
			if ftNode == nil {
				return
			}
			for _, ch := range ftNode.ChildFrames {
				if ch != nil && ch.Frame != nil {
					childFrames = append(childFrames, ch.Frame.ID)
					collectFrames(ch)
				}
			}
		}
		collectFrames(ft.FrameTree)
		for _, fid := range childFrames {
			if fTree, err := cdp.Call(ctx, sess.conn, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{FrameID: fid}); err == nil && len(fTree.Nodes) > 0 {
				fn, fr, fd := buildSnapshotOffset(fTree.Nodes, len(nodes))
				nodes = append(nodes, fn...)
				for k, v := range fr {
					refs[k] = v
				}
				for k, v := range fd {
					descs[k] = v
				}
			}
		}
	}

	if extractHrefs {
		const linkHrefJS = `(() => {
			const out = [];
			for (const a of document.querySelectorAll('a[href]')) {
				const href = a.getAttribute('href') || '';
				if (!href || href.startsWith('javascript:')) continue;
				const name = (a.getAttribute('aria-label') || a.innerText || '').replace(/\s+/g, ' ').trim().slice(0, 80);
				if (name) out.push({name, href: href.slice(0, 200)});
				if (out.length >= 250) break;
			}
			return out;
		})()`
		var linkPairs []struct {
			Name string `json:"name"`
			Href string `json:"href"`
		}
		if err := sess.eval(ctx, linkHrefJS, &linkPairs); err == nil && len(linkPairs) > 0 {
			byName := make(map[string]string, len(linkPairs))
			for _, lp := range linkPairs {
				if _, exists := byName[lp.Name]; !exists {
					byName[lp.Name] = lp.Href
				}
			}
			for i := range nodes {
				if nodes[i].Role == "link" && nodes[i].Name != "" {
					if href, ok := byName[nodes[i].Name]; ok {
						nodes[i].Href = href
					}
				}
			}
		}
	}
	return nodes, refs, descs, nil
}

func domFallbackSnapshot(ctx context.Context, sess *tabSession) ([]SnapNode, map[string]cdp.BackendNodeID, map[string]RefDescriptor, error) {
	const domJS = `(() => {
		const els = document.querySelectorAll('a[href], button, input, select, textarea, h1, h2, h3, [role]');
		const out = [];
		let idx = 0;
		for (const el of els) {
			if (el.closest('[data-bxw-chrome="1"]')) continue;
			const tag = el.tagName.toLowerCase();
			let role = el.getAttribute('role') || '';
			if (!role) {
				if (tag === 'a') role = 'link';
				else if (tag === 'button') role = 'button';
				else if (tag === 'select') role = 'combobox';
				else if (tag === 'textarea') role = 'textbox';
				else if (tag === 'h1' || tag === 'h2' || tag === 'h3') role = 'heading';
				else if (tag === 'input') {
					const t = (el.type || 'text').toLowerCase();
					if (t === 'checkbox') role = 'checkbox';
					else if (t === 'radio') role = 'radio';
					else if (t === 'submit' || t === 'button') role = 'button';
					else role = 'textbox';
				}
			}
			const name = (el.getAttribute('aria-label') || el.innerText || el.placeholder || el.name || '').replace(/\s+/g, ' ').trim().slice(0, 80);
			const href = tag === 'a' ? (el.getAttribute('href') || '').slice(0, 200) : '';
			out.push({role, name, href, idx});
			idx++;
			if (out.length >= 200) break;
		}
		return out;
	})()`

	type domItem struct {
		Role string `json:"role"`
		Name string `json:"name"`
		Href string `json:"href"`
		Idx  int    `json:"idx"`
	}
	var items []domItem
	if err := sess.eval(ctx, domJS, &items); err != nil {
		return nil, nil, nil, err
	}
	nodes := make([]SnapNode, 0, len(items))
	refs := make(map[string]cdp.BackendNodeID, len(items))
	descs := make(map[string]RefDescriptor, len(items))
	for i, it := range items {
		ref := fmt.Sprintf("e%d", i+1)
		nodes = append(nodes, SnapNode{
			Ref:      ref,
			Depth:    0,
			Role:     it.Role,
			Name:     it.Name,
			Href:     it.Href,
			Identity: fmt.Sprintf("%s|%s||%d", it.Role, it.Name, i),
		})
		descs[ref] = RefDescriptor{Role: it.Role, Name: it.Name, Identity: nodes[len(nodes)-1].Identity}
	}
	return nodes, refs, descs, nil
}

// waitActionable verifies an element is attached, visible, stable, and enabled (Playwright-style actionability).
const resolveElementJS = `((s) => {
	const allDocs = () => {
		const docs = [document];
		const walk = (d) => {
			try {
				for (const f of d.querySelectorAll('iframe,frame')) {
					try {
						if (f.contentDocument && !docs.includes(f.contentDocument)) {
							docs.push(f.contentDocument);
							walk(f.contentDocument);
						}
					} catch (_) {}
				}
			} catch (_) {}
		};
		walk(document);
		return docs;
	};
	const queryAll = (sel) => {
		const out = [];
		for (const d of allDocs()) {
			try {
				for (const e of d.querySelectorAll(sel)) out.push(e);
			} catch (_) {}
		}
		return out;
	};
	const isVis = (e) => {
		if (!e || !e.isConnected) return false;
		const win = (e.ownerDocument && e.ownerDocument.defaultView) || window;
		const st = win.getComputedStyle(e);
		if (st.display === "none" || st.visibility === "hidden" || st.opacity === "0") return false;
		const r = e.getBoundingClientRect();
		return r.width > 0 && r.height > 0;
	};
	// activePopup finds the topmost floating popup/menu currently open (ARIA
	// listbox/menu/dialog, or any absolutely/fixed-positioned, elevated,
	// visible overlay). Cascading editors like Bubble's open a menu "right next
	// to" the field; scoping matches to it stops a click from landing on an
	// identical label elsewhere on the page (e.g. an already-filled "Result of
	// step 1" higher up) instead of the freshly opened option.
	const isPopupLike = (e, st) => {
		const role = (e.getAttribute("role") || "").toLowerCase();
		if (role === "listbox" || role === "menu" || role === "dialog") return true;
		if (st.position !== "absolute" && st.position !== "fixed") return false;
		const z = parseInt(st.zIndex, 10);
		return Number.isFinite(z) && z >= 100;
	};
	const activePopup = () => {
		let best = null, bestZ = -1;
		for (const d of allDocs()) {
			let els;
			try {
				els = d.querySelectorAll('[role="listbox"],[role="menu"],[role="dialog"],[aria-modal="true"],[class*="popup" i],[class*="dropdown" i],[class*="flyout" i],[class*="overlay" i]');
			} catch (_) { continue; }
			for (const e of els) {
				if (!isVis(e)) continue;
				const win = (e.ownerDocument && e.ownerDocument.defaultView) || window;
				const st = win.getComputedStyle(e);
				if (!isPopupLike(e, st)) continue;
				let z = parseInt(st.zIndex, 10);
				if (!Number.isFinite(z)) z = 0;
				// Highest z wins; ties break to later DOM order (painted on top).
				if (z >= bestZ) { bestZ = z; best = e; }
			}
		}
		return best;
	};
	const pickBest = (list) => {
		const arr = Array.from(list || []).filter(e => e && e.isConnected);
		if (!arr.length) return null;
		// Prefer a candidate inside the active floating popup, even if it is
		// currently scrolled OUT of the popup's view — revealInContainer scrolls
		// to it before the click. Without this, a menu that opened already
		// scrolled past the wanted option would fall back to an identical label
		// outside the popup (e.g. an already-filled field higher up).
		const pop = activePopup();
		if (pop) {
			const inPop = arr.filter(e => pop.contains(e));
			if (inPop.length) {
				const inPopVis = inPop.filter(isVis);
				const chosen = inPopVis.length ? inPopVis : inPop;
				return chosen[chosen.length - 1];
			}
		}
		const vis = arr.filter(isVis);
		if (vis.length) {
			const inModal = vis.filter(e => e.closest('[role="dialog"],[aria-modal="true"],dialog[open]'));
			return inModal.length ? inModal[inModal.length - 1] : vis[0];
		}
		return arr[0];
	};
	const norm = (t) => (t || "").replace(/\s+/g, " ").trim().toLowerCase();
	// innermost drops any candidate that contains another candidate: when a
	// wrapper and the real clickable leaf both carry the text, the wrapper's
	// centre is often empty space, so the smallest matching element is the right
	// target (same rule Playwright's text engine uses).
	const innermost = (list) => list.filter(e => !list.some(o => o !== e && e.contains(o)));
	if (s.startsWith("text=")) {
		const needle = norm(s.slice(5).replace(/^["']|["']$/g, ""));
		const cands = queryAll('button,a,[role="button"],input[type="submit"],input[type="button"],[role="menuitem"],[role="tab"],[role="option"],label,span,div');
		const exact = [], sub = [];
		for (const e of cands) {
			const txt = norm(e.innerText || e.value || e.getAttribute("aria-label"));
			if (!txt) continue;
			if (txt === needle) exact.push(e);
			else if (txt.includes(needle)) sub.push(e);
		}
		return pickBest(exact.length ? innermost(exact) : innermost(sub));
	}
	const m = s.match(/^(.*):has-text\((["'])(.*?)\2\)\s*$/);
	if (m) {
		const base = m[1].trim() || "*";
		const needle = norm(m[3]);
		const list = queryAll(base).filter(e => {
			const txt = norm(e.innerText || e.value || e.getAttribute("aria-label"));
			return txt.includes(needle);
		});
		return pickBest(innermost(list));
	}
	return pickBest(queryAll(s));
})`

func resolveElExpr(quotedSel []byte) string {
	return fmt.Sprintf("(%s(%s))", resolveElementJS, string(quotedSel))
}

func waitActionable(ctx context.Context, sess *tabSession, el string, timeout time.Duration) error {
	sel, err := sess.selector(ctx, el)
	if err != nil {
		return err
	}
	q, _ := json.Marshal(sel)
	script := fmt.Sprintf(`(() => {
		const el = %s;
		if (!el) return {ok: false, reason: "not attached to DOM"};
		const r = el.getBoundingClientRect();
		const style = window.getComputedStyle(el);
		if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') {
			return {ok: false, reason: "element is hidden"};
		}
		if (r.width <= 0 || r.height <= 0) {
			return {ok: false, reason: "element has zero size"};
		}
		if (el.disabled) {
			return {ok: false, reason: "element is disabled"};
		}
		return {ok: true};
	})()`, resolveElExpr(q))

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	var lastReason string
	var disabledSince time.Time
	for {
		var res struct {
			OK     bool   `json:"ok"`
			Reason string `json:"reason"`
		}
		if err := sess.eval(ctx, script, &res); err == nil && res.OK {
			return nil
		} else if err == nil {
			lastReason = res.Reason
			if res.Reason == "element is disabled" {
				if disabledSince.IsZero() {
					disabledSince = time.Now()
				} else if time.Since(disabledSince) > 5*time.Second {
					return exit.New(exit.User, "element %q is disabled — missing required field or broken modal", el)
				}
			} else {
				disabledSince = time.Time{}
			}
		}

		select {
		case <-ctx.Done():
			if lastReason != "" {
				return exit.New(exit.User, "element %q is not actionable: %s (waited %s)", el, lastReason, timeout)
			}
			return exit.New(exit.User, "element %q is not actionable (waited %s)", el, timeout)
		case <-ticker.C:
		}
	}
}

func center(ctx context.Context, sess *tabSession, el string, timeout time.Duration) (float64, float64, error) {
	sel, err := sess.selector(ctx, el)
	if err != nil {
		return 0, 0, err
	}

	q, _ := json.Marshal(sel)
	script := fmt.Sprintf(`(() => {
		const el = %s;
		if (!el) return null;
		const vr = el.getBoundingClientRect();
		const vh = window.innerHeight || document.documentElement.clientHeight;
		const vw = window.innerWidth || document.documentElement.clientWidth;
		const fullyVisible = vr.width > 0 && vr.height > 0 &&
			vr.top >= 0 && vr.left >= 0 && vr.bottom <= vh && vr.right <= vw;
		// Scrolling an already-visible element can shift layout or dismiss
		// hover-activated React popovers (e.g. Bubble's expression editor). Only
		// scroll when the target is actually off-screen, and use 'nearest' so the
		// page moves as little as possible instead of recentering on every click.
		if (!fullyVisible) {
			el.scrollIntoView({block: 'nearest', inline: 'nearest', behavior: 'instant'});
		}
		const r = el.getBoundingClientRect();
		let x = r.x + r.width / 2;
		let y = r.y + r.height / 2;
		let win = el.ownerDocument && el.ownerDocument.defaultView;
		while (win && win !== window && win.frameElement) {
			const fr = win.frameElement.getBoundingClientRect();
			x += fr.left;
			y += fr.top;
			win = win.parent;
		}
		return [x, y];
	})()`, resolveElExpr(q))

	var xy []float64
	if err := sess.eval(ctx, script, &xy); err != nil {
		return 0, 0, exit.New(exit.Upstream, "locate %s: %v", el, err)
	}
	if len(xy) != 2 {
		return 0, 0, exit.New(exit.User, "no visible element matches %q (waited %s)", el, timeout)
	}
	return xy[0], xy[1], nil
}

func moveMouse(ctx context.Context, sess *tabSession, el string, timeout time.Duration) (float64, float64, error) {
	x, y, err := center(ctx, sess, el, timeout)
	if err != nil {
		return 0, 0, err
	}

	if sess.d != nil && config.IsCursorOverlayEnabled() {
		sess.d.mu.Lock()
		hl := sess.d.headless
		sess.d.mu.Unlock()
		if !hl {
			SetTabCursor(ctx, sess.conn, x, y, "act")
		}
	}

	_, err = cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type: input.DispatchMouseEventTypeMouseMoved,
		X:    x,
		Y:    y,
	})
	if err != nil {
		return 0, 0, err
	}
	return x, y, nil
}

// Pointer timing: hover-activated React widgets (menus, Bubble's expression
// editor, virtualized dropdowns) need the hover/active state to commit before
// the press, plus a brief hold between press and release. Without them a
// synthetic click lands before the handler is wired and the popover never opens.
const (
	hoverSettleDelay = 90 * time.Millisecond
	clickHoldDelay   = 24 * time.Millisecond
)

// sleepCtx sleeps for d or until ctx is cancelled, whichever comes first.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// revealInContainer brings el into view by scrolling ONLY its nearest scrollable
// ancestor — the popup/list's own scroller — via that container's scrollTop, and
// never the outer page. This matters because a CDP synthetic wheel event scrolls
// the document, not the element under the cursor (verified: a wheel aimed at a
// popup moves window.scrollY, leaving the popup's scrollTop at 0), which shifts
// the whole panel and dismisses popovers that close on outer-panel scroll.
// Writing the container's scrollTop directly moves only that container, revealing
// the option inside its menu without touching the page. Best-effort: if el is
// already visible, or has no scrollable sub-container, it does nothing and leaves
// any page-level scroll to center().
func revealInContainer(ctx context.Context, sess *tabSession, el string, timeout time.Duration) {
	sel, err := sess.selector(ctx, el)
	if err != nil {
		return
	}
	q, _ := json.Marshal(sel)
	js := fmt.Sprintf(`(() => {
		const el = %s;
		if (!el) return false;
		// Find the nearest scrollable ancestor (the popup/list's own scroller).
		let p = el.parentElement, sc = null;
		while (p && p !== document.body && p !== document.documentElement) {
			const s = getComputedStyle(p);
			if (/(auto|scroll|overlay)/.test(s.overflowY) && p.scrollHeight > p.clientHeight + 1) { sc = p; break; }
			p = p.parentElement;
		}
		if (!sc) return false; // no inner scroller; leave any page scroll to center()
		// Scroll ONLY sc when el is outside its visible band — above OR below. A
		// menu can open already scrolled past the wanted option (it sits above the
		// band) or with the option below the fold; both are brought in by adjusting
		// sc.scrollTop alone, so the outer page never moves.
		const er = el.getBoundingClientRect();
		const cr = sc.getBoundingClientRect();
		if (er.top < cr.top || er.bottom > cr.bottom) {
			sc.scrollTop += (er.top + er.height / 2) - (cr.top + cr.height / 2);
		}
		return true;
	})()`, resolveElExpr(q))
	_ = sess.eval(ctx, js, nil)
}

// waitResolve is a bounded auto-wait: it polls until the target resolves to a
// laid-out element, or the timeout elapses. Menus and their options frequently
// render a beat after the action that opened them (e.g. the second-operand
// dropdown that appears after an operator is chosen), so a click issued
// immediately would otherwise miss. The probe does not scroll — revealing is
// stage 2's job — and on timeout it simply returns, leaving center() to produce
// the normal "no visible element" error. Already-present targets return at once,
// so present elements are not slowed.
func waitResolve(ctx context.Context, sess *tabSession, el string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	// A ref (eN) that no longer resolves will not come back by waiting, and each
	// failed selector() runs a full GetFullAXTree — so polling a removed ref for
	// the whole timeout burns ~10s hammering the AX tree before the click fails
	// anyway. Cap how long we keep polling a ref that has NEVER resolved; the cap
	// is lifted the moment it resolves once (so a ref that is merely re-rendering
	// or not yet laid out keeps the full budget), and CSS/text selectors — which
	// legitimately wait for async content — are never capped.
	isRef := refPattern.MatchString(el)
	refGrace := time.Now().Add(1500 * time.Millisecond)
	for {
		if sel, err := sess.selector(ctx, el); err == nil {
			refGrace = deadline // resolved at least once: no longer a dead ref
			q, _ := json.Marshal(sel)
			var ok bool
			probe := fmt.Sprintf(`(() => { const el = %s; if (!el) return false; const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0; })()`, resolveElExpr(q))
			if e := sess.eval(ctx, probe, &ok); e == nil && ok {
				return
			}
		} else if isRef && time.Now().After(refGrace) {
			return
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return
		}
		sleepCtx(ctx, 100*time.Millisecond)
	}
}

// pointerClickAt runs the human-like click sequence at a fixed viewport point:
// a hover dwell so hover-activated handlers commit, a press, a brief hold, then
// a release. clickCount is 1 for a single click; pass 2 to add the second click
// of a double-click at the same point.
func pointerClickAt(ctx context.Context, sess *tabSession, x, y float64, clickCount int64) error {
	sleepCtx(ctx, hoverSettleDelay)
	if _, err := cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type:       input.DispatchMouseEventTypeMousePressed,
		Button:     input.MouseButtonLeft,
		Buttons:    1,
		ClickCount: clickCount,
		X:          x,
		Y:          y,
	}); err != nil {
		return err
	}
	sleepCtx(ctx, clickHoldDelay)
	_, err := cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type:       input.DispatchMouseEventTypeMouseReleased,
		Button:     input.MouseButtonLeft,
		Buttons:    0,
		ClickCount: clickCount,
		X:          x,
		Y:          y,
	})
	return err
}

// pointerClick is the single context-aware click primitive that every
// click/select path routes through, so popup and virtualized behaviour is
// handled once instead of per widget. It senses the target's scroll context —
// scrolling only the element's own container via synthetic wheel, never the
// outer panel, and not at all when the target is already visible — settles on
// the final coordinates, then runs the hover-dwell click sequence. Popup-scoped
// target resolution happens upstream in resolveElementJS, so cascading-menu
// options are matched and clicked here without any widget-specific code. Returns
// the click coordinates for callers that want to pulse a spotlight.
func pointerClick(ctx context.Context, sess *tabSession, el string, timeout time.Duration) (float64, float64, error) {
	waitResolve(ctx, sess, el, timeout)
	revealInContainer(ctx, sess, el, timeout)
	x, y, err := moveMouse(ctx, sess, el, timeout)
	if err != nil {
		return 0, 0, err
	}
	if err := pointerClickAt(ctx, sess, x, y, 1); err != nil {
		return 0, 0, err
	}
	return x, y, nil
}

func (d *Daemon) dryRunPreview(action, tabID, el string, timeout time.Duration) (map[string]any, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	curURL, curTitle := sess.location(ctx)
	target := map[string]any{
		"selector": el,
	}
	if refPattern.MatchString(el) {
		if bid, ok := sess.refs[el]; ok {
			target["backend_node_id"] = bid
		}
		if desc, ok := sess.refDescs[el]; ok {
			target["role"] = desc.Role
			target["name"] = desc.Name
		}
	}
	if x, y, err := center(ctx, sess, el, timeout); err == nil {
		target["center_x"] = x
		target["center_y"] = y
	}
	return map[string]any{
		"dry_run": true,
		"action":  action,
		"origin":  perms.NormalizeOrigin(curURL),
		"url":     curURL,
		"title":   curTitle,
		"target":  target,
	}, nil
}

func (d *Daemon) hover(tabID, el string, timeout time.Duration) (ActResult, error) {
	return d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		_, _, err := moveMouse(ctx, sess, el, timeout)
		return err
	})
}

func (d *Daemon) drag(tabID, from, to string, timeout time.Duration) (ActResult, error) {
	return d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		fx, fy, err := center(ctx, sess, from, timeout)
		if err != nil {
			return err
		}
		tx, ty, err := center(ctx, sess, to, timeout)
		if err != nil {
			return err
		}
		if config.IsCursorOverlayEnabled() {
			d.mu.Lock()
			hl := d.headless
			d.mu.Unlock()
			if !hl {
				SetTabCursor(ctx, sess.conn, fx, fy, "drag")
			}
		}

		// 1. Move to source
		if _, err := cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type: input.DispatchMouseEventTypeMouseMoved,
			X:    fx,
			Y:    fy,
		}); err != nil {
			return err
		}

		// 2. Mouse press
		if _, err := cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:       input.DispatchMouseEventTypeMousePressed,
			Button:     input.MouseButtonLeft,
			Buttons:    1,
			ClickCount: 1,
			X:          fx,
			Y:          fy,
		}); err != nil {
			return err
		}

		// 3. Move halfway (triggers dragover/HTML5 DnD)
		if _, err := cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:    input.DispatchMouseEventTypeMouseMoved,
			Buttons: 1,
			X:       (fx + tx) / 2,
			Y:       (fy + ty) / 2,
		}); err != nil {
			return err
		}

		// 4. Move to destination
		if _, err := cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:    input.DispatchMouseEventTypeMouseMoved,
			Buttons: 1,
			X:       tx,
			Y:       ty,
		}); err != nil {
			return err
		}

		// 5. Release mouse
		if _, err := cdp.Call(ctx, sess.conn, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:       input.DispatchMouseEventTypeMouseReleased,
			Button:     input.MouseButtonLeft,
			Buttons:    0,
			ClickCount: 1,
			X:          tx,
			Y:          ty,
		}); err != nil {
			return err
		}

		return nil
	})
}

func (d *Daemon) upload(tabID, el string, paths []string, timeout time.Duration) (ActResult, error) {
	if len(paths) == 0 {
		return ActResult{}, exit.New(exit.Validation, "upload requires at least one file path")
	}
	for _, p := range paths {
		if err := safety.ValidateUploadPath(p); err != nil {
			return ActResult{}, err
		}
		if !isSavedApplicantDoc(p) && !isTempUploadPath(p) {
			if tab, err := d.findTab(tabID); err == nil {
				if !d.waitForInteractiveApproval(context.Background(), tab.URL, "Blocked file upload", fmt.Sprintf("Blocked %s upload (%s) on %s", perms.CapUpload, filepath.Base(p), perms.NormalizeOrigin(tab.URL)), perms.CapUpload) {
					return ActResult{}, exit.New(exit.Permission, "upload of file %q requires %s permission on %s", filepath.Base(p), perms.CapUpload, perms.NormalizeOrigin(tab.URL))
				}
			}
		}
	}

	return d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		if refPattern.MatchString(el) {
			backend, ok := sess.refs[el]
			cur := sess.loaderID(ctx)
			if !ok || (sess.refLoader != "" && cur != "" && cur != sess.refLoader) {
				return exit.New(exit.User, "%s is not in this tab's latest snapshot: run bxw snapshot %s again", el, sess.id)
			}
			_, err := cdp.Call(ctx, sess.conn, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
				Files:         paths,
				BackendNodeID: backend,
			})
			if err == nil {
				return nil
			}
			// #6b: If target is a custom upload button wrapping/adjacent to a hidden <input type="file">,
			// resolve the descendant or sibling file input automatically.
			if resolved, rErr := cdp.Call(ctx, sess.conn, dom.ResolveNode, dom.ResolveNodeParams{BackendNodeID: backend}); rErr == nil && resolved.Object != nil && resolved.Object.ObjectID != "" {
				if nid, fErr := resolveNearbyFileInputNodeID(ctx, sess, resolved.Object.ObjectID); fErr == nil && nid != 0 {
					_, err2 := cdp.Call(ctx, sess.conn, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
						Files:  paths,
						NodeID: nid,
					})
					if err2 == nil {
						return nil
					}
				}
			}
			return err
		}

		sel, err := sess.selector(ctx, el)
		if err != nil {
			return err
		}
		q, _ := json.Marshal(sel)
		retByVal := false
		evalRes, err := cdp.Call(ctx, sess.conn, runtime.Evaluate, runtime.EvaluateParams{
			Expression:    resolveElExpr(q),
			ReturnByValue: &retByVal,
		})
		if err != nil || evalRes.Result == nil || evalRes.Result.ObjectID == "" {
			return exit.New(exit.User, "no element matches selector %q", el)
		}
		_, _ = cdp.Call(ctx, sess.conn, dom.GetDocument, dom.GetDocumentParams{})
		reqNode, err := cdp.Call(ctx, sess.conn, dom.RequestNode, dom.RequestNodeParams{
			ObjectID: evalRes.Result.ObjectID,
		})
		if err != nil || reqNode.NodeID == 0 {
			return exit.New(exit.User, "no element matches selector %q", el)
		}

		_, err = cdp.Call(ctx, sess.conn, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
			Files:  paths,
			NodeID: reqNode.NodeID,
		})
		if err != nil {
			if nid, fErr := resolveNearbyFileInputNodeID(ctx, sess, evalRes.Result.ObjectID); fErr == nil && nid != 0 {
				_, err2 := cdp.Call(ctx, sess.conn, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
					Files:  paths,
					NodeID: nid,
				})
				if err2 == nil {
					return nil
				}
			}
		}
		return err
	})
}

func resolveNearbyFileInputNodeID(ctx context.Context, sess *tabSession, objID runtime.RemoteObjectID) (cdp.NodeID, error) {
	retByVal := false
	callRes, err := cdp.Call(ctx, sess.conn, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
		ObjectID: objID,
		FunctionDeclaration: `function() {
			if (this.matches && this.matches('input[type="file"]')) return this;
			let inp = this.querySelector && this.querySelector('input[type="file"]');
			if (inp) return inp;
			if (this.parentElement) {
				inp = this.parentElement.querySelector('input[type="file"]');
				if (inp) return inp;
			}
			return null;
		}`,
		ReturnByValue: &retByVal,
	})
	if err != nil || callRes.Result == nil || callRes.Result.ObjectID == "" {
		return 0, fmt.Errorf("no nearby file input found")
	}
	_, _ = cdp.Call(ctx, sess.conn, dom.GetDocument, dom.GetDocumentParams{})
	reqNode, err := cdp.Call(ctx, sess.conn, dom.RequestNode, dom.RequestNodeParams{
		ObjectID: callRes.Result.ObjectID,
	})
	if err != nil || reqNode.NodeID == 0 {
		return 0, fmt.Errorf("requestNode failed")
	}
	return reqNode.NodeID, nil
}

func (d *Daemon) promptPermissionBlocked(curURL, title, subtitle, capReq string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	headless := d.headless
	profileDir := d.profileDir
	d.mu.Unlock()
	if !headless && profileDir != "" {
		pr := d.buildOverlayPrompt(profileDir, title, subtitle, true)
		pr.Origin = perms.NormalizeOrigin(curURL)
		pr.BlockedCap = capReq
		osport.Current().PromptWindowOverlay(pr)
	}
}

func (d *Daemon) waitForInteractiveApproval(ctx context.Context, curURL, title, subtitle, capReq string) bool {
	prof, sig := perms.ObserveSite(curURL)
	mode := d.currentMode()
	switch perms.Resolve(mode, perms.NormalizeOrigin(curURL), capReq, sig) {
	case perms.DecisionDeny:
		_ = history.Log(d.br.Name, prof.Origin, "", curURL, fmt.Sprintf("denied %s in mode=%s", capReq, mode), "audit")
		return false
	case perms.DecisionAllow:
		perms.RecordSiteGrant(curURL, capReq)
		_ = history.Log(d.br.Name, prof.Origin, "", curURL, fmt.Sprintf("auto-granted %s in mode=%s", capReq, mode), "audit")
		return true
	}

	if allowed, _ := perms.Default().Check(curURL, capReq); allowed {
		return true
	}
	d.promptPermissionBlocked(curURL, title, subtitle, capReq)
	if d == nil {
		return false
	}
	d.mu.Lock()
	headless := d.headless
	profileDir := d.profileDir
	d.mu.Unlock()
	if headless || profileDir == "" {
		return false
	}

	waitCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return false
		case <-ticker.C:
			if allowed, _ := perms.Default().Check(curURL, capReq); allowed {
				return true
			}
		}
	}
}

func (d *Daemon) checkHighRiskClick(ctx context.Context, sess *tabSession, label string) error {
	capReq := highRiskClickCapability(label)
	if capReq == "" {
		return nil
	}
	curURL, _ := sess.location(ctx)
	if !d.waitForInteractiveApproval(
		ctx,
		curURL,
		"Blocked high-risk action",
		fmt.Sprintf("Blocked %s click (%q) on %s", capReq, label, perms.NormalizeOrigin(curURL)),
		capReq,
	) {
		return exit.New(exit.Permission, "blocked %s click on %q (%s): run bxw perms grant %s %s", capReq, label, perms.NormalizeOrigin(curURL), perms.NormalizeOrigin(curURL), capReq)
	}
	return nil
}

func (d *Daemon) checkSensitiveInput(ctx context.Context, sess *tabSession, elExpr, actionName string) error {
	var sensitiveKind string
	_ = sess.eval(ctx, fmt.Sprintf(`(el => {
		if (!el || el.tagName !== "INPUT") return "";
		const t = (el.type || "").toLowerCase();
		const ac = (el.getAttribute("autocomplete") || "").toLowerCase();
		if (t === "password" || ["current-password", "new-password"].includes(ac)) return "password";
		if (["cc-number", "cc-csc", "cc-exp", "cc-exp-month", "cc-exp-year"].includes(ac)) return "payment";
		const meta = ((el.name || "") + " " + (el.id || "") + " " + (el.placeholder || "") + " " + (el.getAttribute("aria-label") || "")).toLowerCase();
		if (/(card.?number|\bcvv\b|\bcvc\b|security.?code)/.test(meta)) return "payment";
		if (/(\bssn\b|social.?security|routing.?number|\biban\b|bank.?account)/.test(meta)) return "financial_id";
		return "";
	})(%s)`, elExpr), &sensitiveKind)
	if sensitiveKind == "" {
		return nil
	}
	capReq := perms.CapEnterCredentials
	if sensitiveKind == "payment" {
		capReq = perms.CapPurchase
	}
	curURL, _ := sess.location(ctx)
	title := "Blocked sensitive field entry"
	if sensitiveKind == "password" {
		title = "Blocked password entry"
	}
	if !d.waitForInteractiveApproval(
		ctx,
		curURL,
		title,
		fmt.Sprintf("Blocked %s (%s) on %s", capReq, sensitiveKind, perms.NormalizeOrigin(curURL)),
		capReq,
	) {
		return exit.New(exit.Permission, "blocked %s %s (%s) on %s: run bxw perms grant %s %s", capReq, actionName, sensitiveKind, perms.NormalizeOrigin(curURL), perms.NormalizeOrigin(curURL), capReq)
	}
	return nil
}

func (d *Daemon) click(tabID, el string, double, wait bool, timeout time.Duration) (ActResult, error) {
	return d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		if refPattern.MatchString(el) {
			if desc, ok := sess.refDescs[el]; ok {
				if err := d.checkHighRiskClick(ctx, sess, desc.Name); err != nil {
					return err
				}
			}
		} else {
			q, _ := json.Marshal(el)
			var targetLabel string
			_ = sess.eval(ctx, fmt.Sprintf(`(e => e ? (e.innerText || e.value || e.getAttribute("aria-label") || "") : "")(%s)`, resolveElExpr(q)), &targetLabel)
			if err := d.checkHighRiskClick(ctx, sess, targetLabel); err != nil {
				return err
			}
		}
		if wait {
			if err := waitActionable(ctx, sess, el, timeout); err != nil {
				return err
			}
		}
		// Context-aware click: wait for the target to render, scroll only its own
		// container, settle, dwell for hover-activated handlers, then press/release.
		// Shared with the select/toggle paths so every click behaves the same.
		waitResolve(ctx, sess, el, timeout)
		revealInContainer(ctx, sess, el, timeout)
		x, y, err := moveMouse(ctx, sess, el, timeout)
		if err != nil {
			return err
		}
		d.mu.Lock()
		hlClick := d.headless
		d.mu.Unlock()
		if !hlClick {
			PulseElementSpotlight(ctx, sess.conn, x, y)
		}

		if err := pointerClickAt(ctx, sess, x, y, 1); err != nil {
			return err
		}

		if double {
			if err := pointerClickAt(ctx, sess, x, y, 2); err != nil {
				return err
			}
		}

		return nil
	})
}

func (d *Daemon) fill(tabID string, pairs [][2]string, wait bool, timeout time.Duration) (ActResult, error) {
	if len(pairs) == 0 {
		return ActResult{}, exit.New(exit.Validation, "fill requires an element and a value")
	}
	return d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		for _, p := range pairs {
			if wait {
				if err := waitActionable(ctx, sess, p[0], timeout); err != nil {
					return err
				}
			}
			if err := fillOne(ctx, sess, p[0], p[1], timeout); err != nil {
				return err
			}
		}
		return nil
	})
}

// FillFieldResult reports the readback outcome of filling one form field (P4/P5).
type FillFieldResult struct {
	Ref       string `json:"ref,omitempty"`
	Label     string `json:"label,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Requested string `json:"requested"`
	Actual    string `json:"actual"`
	Status    string `json:"status"` // filled | noop | mismatch | not_found | skipped_user_value | unmapped
}

const fieldKindJS = `(el => {
	if (!el) return "none";
	if (el.tagName === "SELECT") return "select";
	if (el.tagName === "INPUT") {
		const t = (el.type || "").toLowerCase();
		if (t === "checkbox" || t === "radio") return t;
		if (["date", "time", "datetime-local", "month", "week", "color", "range"].includes(t)) return "picker";
	}
	const role = (el.getAttribute("role") || "").toLowerCase();
	if (role === "checkbox" || role === "switch" || role === "radio") return "checkbox";
	if (el.getAttribute("aria-multiselectable") === "true" || (el.closest && el.closest('[aria-multiselectable="true"], [data-tokeninput="true"]'))) return "tokeninput";
	const ctrl = el.getAttribute("aria-controls");
	const ctrlEl = ctrl ? (el.ownerDocument || document).getElementById(ctrl) : null;
	if (role === "combobox" || el.getAttribute("aria-haspopup") === "listbox" || (ctrlEl && (ctrlEl.getAttribute("role") || "").toLowerCase() === "listbox") || (el.closest && el.closest('[role="combobox"]'))) return "combobox";
	return "text";
})(%s)`

const pickComboboxOptionJS = `((el, val) => {
	if (!el) return {found: false, actual: ""};
	const doc = el.ownerDocument || document;
	const norm = s => (s || "").replace(/\s+/g, " ").trim().toLowerCase();
	const want = norm(val);
	const isVis = e => {
		if (!e || !e.isConnected) return false;
		const st = window.getComputedStyle(e);
		if (st.display === "none" || st.visibility === "hidden" || st.opacity === "0") return false;
		const r = e.getBoundingClientRect();
		return r.width > 0 && r.height > 0;
	};
	let scope = null;
	const ctrl = el.getAttribute("aria-controls");
	if (ctrl) scope = doc.getElementById(ctrl);
	let opts = scope ? Array.from(scope.querySelectorAll('[role="option"], option, li')) : [];
	if (!opts.length) opts = Array.from(doc.querySelectorAll('[role="option"]')).filter(isVis);
	if (!opts.length) opts = Array.from(doc.querySelectorAll('[role="listbox"] li, [role="listbox"] div[data-value]')).filter(isVis);
	let match = opts.find(o => norm(o.innerText || o.textContent || o.getAttribute("data-value")) === want);
	if (!match) match = opts.find(o => norm(o.innerText || o.textContent).startsWith(want));
	if (!match) match = opts.find(o => norm(o.innerText || o.textContent).includes(want));
	if (!match) return {found: false, actual: (el.value !== undefined ? el.value : el.innerText) || ""};
	match.scrollIntoView({block: "nearest", behavior: "instant"});
	match.click();
	const actual = (el.value !== undefined && el.value !== "" ? el.value : (el.innerText || match.innerText || "")) || "";
	return {found: true, actual: actual.trim()};
})(%s, %s)`

const readFieldValueJS = `(el => {
	if (!el) return "";
	if (el.tagName === "SELECT") {
		const o = el.options && el.selectedIndex >= 0 ? el.options[el.selectedIndex] : null;
		return (o ? (o.text || o.value) : el.value) || "";
	}
	if (el.tagName === "INPUT" && (el.type === "checkbox" || el.type === "radio")) {
		return (el.checked === true) ? "true" : "false";
	}
	const role = (el.getAttribute("role") || "").toLowerCase();
	if (role === "checkbox" || role === "switch" || role === "radio") {
		return (el.getAttribute("aria-checked") === "true") ? "true" : "false";
	}
	return ((el.value !== undefined ? el.value : el.innerText) || "").trim();
})(%s)`

const selectOptionJS = `((el, v) => {
	if (!el) return false;
	const o = [...el.options].find(o => o.value === v || o.text.trim() === v);
	if (!o) return false;
	el.value = o.value;
	el.dispatchEvent(new Event("input", {bubbles: true}));
	el.dispatchEvent(new Event("change", {bubbles: true}));
	return true;
})(%s, %s)`

const fillPickerJS = `((el, v) => {
	if (!el) return {ok: false, err: "element not found"};
	try {
		el.focus();
		el.value = v;
		el.dispatchEvent(new Event("input", {bubbles: true}));
		el.dispatchEvent(new Event("change", {bubbles: true}));
		if (v !== "" && (!el.value || el.value === "")) {
			return {ok: false, err: "value " + JSON.stringify(v) + " did not stick to input[type=" + el.type + "]"};
		}
		return {ok: true, val: el.value};
	} catch (e) {
		return {ok: false, err: e.message};
	}
})(%s, %s)`

const checkedJS = `(el => el ? (el.checked === true || el.getAttribute("aria-checked") === "true") : false)(%s)`

func fillOne(ctx context.Context, sess *tabSession, el, value string, timeout time.Duration) error {
	sel, err := sess.selector(ctx, el)
	if err != nil {
		return err
	}

	q, _ := json.Marshal(sel)
	elExpr := resolveElExpr(q)
	var kind string
	if err := sess.eval(ctx, fmt.Sprintf(fieldKindJS, elExpr), &kind); err != nil {
		return exit.New(exit.Upstream, "fill %s: %v", el, err)
	}
	if kind == "none" {
		return exit.New(exit.User, "no element matches %q", el)
	}

	if err := sess.d.checkSensitiveInput(ctx, sess, elExpr, "fill"); err != nil {
		return err
	}

	switch kind {
	case "picker":
		v, _ := json.Marshal(value)
		var res struct {
			OK  bool   `json:"ok"`
			Val string `json:"val"`
			Err string `json:"err"`
		}
		if err := sess.eval(ctx, fmt.Sprintf(fillPickerJS, elExpr, v), &res); err != nil {
			return exit.New(exit.Upstream, "fill picker %s: %v", el, err)
		}
		if !res.OK {
			return exit.New(exit.User, "failed to fill %s: %s", el, res.Err)
		}
		return nil

	case "select":
		v, _ := json.Marshal(value)
		var ok bool
		if err := sess.eval(ctx, fmt.Sprintf(selectOptionJS, elExpr, v), &ok); err != nil {
			return exit.New(exit.Upstream, "fill select %s: %v", el, err)
		}
		if !ok {
			return exit.New(exit.User, "%s has no option with value or text %q", el, value)
		}
		return nil

	case "checkbox", "radio":
		want := value == "true"
		if !want && value != "false" {
			return exit.New(exit.Validation, "%s is a %s: value must be 'true' or 'false'", el, kind)
		}
		var on bool
		_ = sess.eval(ctx, fmt.Sprintf(checkedJS, elExpr), &on)
		if on == want {
			return nil
		}
		// Click to toggle, then verify; fall back to associated <label> or el.click().
		// Routes through the shared context-aware primitive (wheel-scroll container,
		// hover dwell, press/hold/release) like every other click path.
		_, _, _ = pointerClick(ctx, sess, el, timeout)
		var after bool
		_ = sess.eval(ctx, fmt.Sprintf(checkedJS, elExpr), &after)
		if after != want {
			fallbackJS := fmt.Sprintf(`((el) => {
				if (!el) return;
				const doc = el.ownerDocument || document;
				let lbl = null;
				if (el.id) {
					try { lbl = doc.querySelector('label[for="' + CSS.escape(el.id) + '"]'); } catch (_) {}
				}
				if (!lbl && el.closest) lbl = el.closest('label');
				if (lbl) lbl.click();
			})(%s)`, elExpr)
			_ = sess.eval(ctx, fallbackJS, nil)
			_ = sess.eval(ctx, fmt.Sprintf(checkedJS, elExpr), &after)
			if after != want {
				_ = sess.eval(ctx, fmt.Sprintf(`((el) => { if (el) el.click(); })(%s)`, elExpr), nil)
			}
		}
		return nil

	case "combobox":
		_ = sess.eval(ctx, fmt.Sprintf(`((el) => { if (el) { el.scrollIntoView({block:'center',behavior:'instant'}); el.click(); el.focus(); } })(%s)`, elExpr), nil)
		time.Sleep(80 * time.Millisecond)
		v, _ := json.Marshal(value)
		var cbRes struct {
			Found  bool   `json:"found"`
			Actual string `json:"actual"`
		}
		_ = sess.eval(ctx, fmt.Sprintf(pickComboboxOptionJS, elExpr, v), &cbRes)
		if !cbRes.Found && value != "" {
			// Typeahead fallback: type value and wait briefly for filtered options.
			_, _ = cdp.Call(ctx, sess.conn, input.InsertText, input.InsertTextParams{Text: value})
			time.Sleep(200 * time.Millisecond)
			_ = sess.eval(ctx, fmt.Sprintf(pickComboboxOptionJS, elExpr, v), &cbRes)
		}
		if !cbRes.Found {
			return exit.New(exit.User, "combobox %s has no option matching %q (actual: %q)", el, value, cbRes.Actual)
		}
		return nil

	case "tokeninput":
		_ = sess.eval(ctx, fmt.Sprintf(`((el) => { if (!el) return; el.scrollIntoView({block:'center',behavior:'instant'}); const inp = el.tagName === 'INPUT' ? el : (el.querySelector('input') || el); inp.focus(); })(%s)`, elExpr), nil)
		if value != "" {
			_, err := cdp.Call(ctx, sess.conn, input.InsertText, input.InsertTextParams{Text: value})
			if err != nil {
				return exit.New(exit.Upstream, "insert token %s: %v", el, err)
			}
			time.Sleep(100 * time.Millisecond)
			v, _ := json.Marshal(value)
			var optRes struct {
				Found bool `json:"found"`
			}
			_ = sess.eval(ctx, fmt.Sprintf(pickComboboxOptionJS, elExpr, v), &optRes)
			if !optRes.Found {
				_, _ = cdp.Call(ctx, sess.conn, input.DispatchKeyEvent, input.DispatchKeyEventParams{
					Type:                  input.DispatchKeyEventTypeRawKeyDown,
					Key:                   "Enter",
					Code:                  "Enter",
					WindowsVirtualKeyCode: 13,
				})
				_, _ = cdp.Call(ctx, sess.conn, input.DispatchKeyEvent, input.DispatchKeyEventParams{
					Type:                  input.DispatchKeyEventTypeKeyUp,
					Key:                   "Enter",
					Code:                  "Enter",
					WindowsVirtualKeyCode: 13,
				})
			}
			time.Sleep(80 * time.Millisecond)
			var hasChip bool
			_ = sess.eval(ctx, fmt.Sprintf(`((el, val) => {
				if (!el) return false;
				const box = el.closest('[aria-multiselectable="true"], [data-tokeninput="true"]') || el.parentElement || el;
				return (box.innerText || "").toLowerCase().includes((val || "").trim().toLowerCase());
			})(%s, %s)`, elExpr, v), &hasChip)
			if !hasChip {
				return exit.New(exit.User, "tokeninput %s did not record chip %q", el, value)
			}
		}
		return nil
	}

	// Text input or textarea or contenteditable: focus, select all, insert
	focusScript := fmt.Sprintf(`(() => {
		const el = %s;
		if (!el) return false;
		el.focus();
		if (typeof el.select === "function") {
			el.select();
		} else {
			document.execCommand("selectAll");
		}
		return true;
	})()`, elExpr)

	var focused bool
	if err := sess.eval(ctx, focusScript, &focused); err != nil || !focused {
		// Fallback to clicking it first, via the shared context-aware primitive.
		if _, _, err := pointerClick(ctx, sess, el, timeout); err != nil {
			return err
		}
		_ = sess.eval(ctx, focusScript, nil)
	}

	if value == "" {
		_ = sess.eval(ctx, `document.execCommand("delete")`, nil)
		return nil
	}

	_, err = cdp.Call(ctx, sess.conn, input.InsertText, input.InsertTextParams{Text: value})
	if err != nil {
		return exit.New(exit.Upstream, "insert text: %v", err)
	}
	if value != "" {
		var actual string
		_ = sess.eval(ctx, fmt.Sprintf(readFieldValueJS, elExpr), &actual)
		if strings.TrimSpace(actual) == "" {
			return exit.New(exit.User, "fill %s mismatch: value %q did not stick (actual is empty)", el, value)
		}
	}
	return nil
}

func (d *Daemon) typeText(tabID, text, submit string, timeout time.Duration) (ActResult, error) {
	var submitCombo keyCombo
	if submit != "" {
		c, err := parseCombo(submit)
		if err != nil {
			return ActResult{}, err
		}
		submitCombo = c
	}

	return d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		if text != "" {
			if err := d.checkSensitiveInput(ctx, sess, "document.activeElement", "type"); err != nil {
				return err
			}
			_, err := cdp.Call(ctx, sess.conn, input.InsertText, input.InsertTextParams{Text: text})
			if err != nil {
				return exit.New(exit.Upstream, "type text: %v", err)
			}
		}

		if submit != "" {
			_, err := cdp.Call(ctx, sess.conn, input.DispatchKeyEvent, input.DispatchKeyEventParams{
				Type:                  input.DispatchKeyEventTypeRawKeyDown,
				Key:                   submitCombo.key,
				Code:                  submitCombo.code,
				WindowsVirtualKeyCode: submitCombo.vk,
				Modifiers:             submitCombo.modifiers,
				Commands:              submitCombo.commands,
			})
			if err != nil {
				return err
			}
			_, _ = cdp.Call(ctx, sess.conn, input.DispatchKeyEvent, input.DispatchKeyEventParams{
				Type:                  input.DispatchKeyEventTypeKeyUp,
				Key:                   submitCombo.key,
				Code:                  submitCombo.code,
				WindowsVirtualKeyCode: submitCombo.vk,
				Modifiers:             submitCombo.modifiers,
			})
		}
		return nil
	})
}

func (d *Daemon) key(tabID, keys string, timeout time.Duration) (ActResult, error) {
	combo, err := parseCombo(keys)
	if err != nil {
		return ActResult{}, err
	}

	return d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		keyType := input.DispatchKeyEventTypeRawKeyDown
		if combo.text != "" && combo.modifiers == 0 {
			keyType = input.DispatchKeyEventTypeKeyDown
		}

		_, err := cdp.Call(ctx, sess.conn, input.DispatchKeyEvent, input.DispatchKeyEventParams{
			Type:                  keyType,
			Key:                   combo.key,
			Code:                  combo.code,
			Text:                  combo.text,
			UnmodifiedText:        combo.text,
			WindowsVirtualKeyCode: combo.vk,
			Modifiers:             combo.modifiers,
			Commands:              combo.commands,
		})
		if err != nil {
			return exit.New(exit.Upstream, "key down: %v", err)
		}

		if combo.text != "" && combo.modifiers == 0 {
			_, _ = cdp.Call(ctx, sess.conn, input.DispatchKeyEvent, input.DispatchKeyEventParams{
				Type:                  input.DispatchKeyEventTypeChar,
				Key:                   combo.key,
				Code:                  combo.code,
				Text:                  combo.text,
				UnmodifiedText:        combo.text,
				WindowsVirtualKeyCode: combo.vk,
			})
		}

		_, err = cdp.Call(ctx, sess.conn, input.DispatchKeyEvent, input.DispatchKeyEventParams{
			Type:                  input.DispatchKeyEventTypeKeyUp,
			Key:                   combo.key,
			Code:                  combo.code,
			WindowsVirtualKeyCode: combo.vk,
			Modifiers:             combo.modifiers,
		})
		if err != nil {
			return exit.New(exit.Upstream, "key up: %v", err)
		}
		return nil
	})
}

// Screenshot captures the page visible viewport as PNG bytes.
func (d *Daemon) screenshot(tabID string, timeout time.Duration) ([]byte, error) {
	return d.screenshotOpts(tabID, timeout, true)
}

// screenshotOpts captures a tab. When intrusive is false (e.g. the background
// preview poll), it NEVER activates, un-minimizes, or focuses the browser window
// — it only grabs whatever surface is already composited, so a hidden browser is
// left hidden and the user's focus is never stolen. Intrusive captures (the
// explicit `bxw screenshot` command) may raise the window to force a frame.
func (d *Daemon) screenshotOpts(tabID string, timeout time.Duration, intrusive bool) ([]byte, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := sess.ensureAlive(ctx); err != nil {
		return nil, err
	}

	d.mu.Lock()
	headless := d.headless
	profileDir := d.profileDir
	d.mu.Unlock()
	if !headless && intrusive {
		if bconn, berr := d.browserConn(ctx); berr == nil {
			_, _ = cdp.Call(ctx, bconn, target.ActivateTarget, target.ActivateTargetParams{TargetID: target.ID(tabID)})
			if win, werr := cdp.Call(ctx, bconn, browser.GetWindowForTarget, browser.GetWindowForTargetParams{TargetID: target.ID(tabID)}); werr == nil && win.Bounds != nil && win.Bounds.WindowState == browser.WindowStateMinimized {
				_, _ = cdp.Call(ctx, bconn, browser.SetWindowBounds, browser.SetWindowBoundsParams{
					WindowID: win.WindowID,
					Bounds:   &browser.Bounds{WindowState: browser.WindowStateNormal},
				})
			}
			_ = bconn.Close()
		}
	}

	fromSurface := true
	optSpeed := true
	params := page.CaptureScreenshotParams{
		Format:           page.CaptureScreenshotFormatPng,
		FromSurface:      &fromSurface,
		OptimizeForSpeed: &optSpeed,
	}

	firstTimeout := timeout
	if !headless && timeout > 8*time.Second {
		firstTimeout = 8 * time.Second
	}
	tryCtx, tryCancel := context.WithTimeout(ctx, firstTimeout)
	buf, err := cdp.Call(tryCtx, sess.conn, page.CaptureScreenshot, params)
	tryCancel()

	if err != nil && !headless && intrusive && ctx.Err() == nil {
		// Windows DWM/Viz compositor can suspend frames when Chrome is minimized
		// or occluded; restore/focus the window via Win32 and retry once. Only on
		// intrusive (user-initiated) captures — a background preview must never
		// yank the window to the foreground to grab a frame.
		if profileDir != "" {
			osport.Current().FocusProfileWindow(profileDir)
		}
		if bconn, berr := d.browserConn(ctx); berr == nil {
			_, _ = cdp.Call(ctx, bconn, target.ActivateTarget, target.ActivateTargetParams{TargetID: target.ID(tabID)})
			_ = bconn.Close()
		}
		buf, err = cdp.Call(ctx, sess.conn, page.CaptureScreenshot, params)
	}
	if err != nil {
		return nil, exit.New(exit.Upstream, "capture screenshot: %v", err)
	}
	return buf.Data, nil
}

// Read extracts visible innerText from the page or a scoped ref/selector, budgeted by max chars.
func (d *Daemon) read(tabID, ref string, max int, timeout time.Duration) (string, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return "", err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if err := sess.errIfDialog(); err != nil {
		return "", err
	}

	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := sess.ensureAlive(ctx); err != nil {
		return "", err
	}

	var js string
	if ref == "" {
		js = `(() => {
			let txt = (document.querySelector('main, article') || document.body || document.documentElement).innerText || "";
			for (const f of document.querySelectorAll('iframe')) {
				try {
					const ft = f.contentDocument && f.contentDocument.body && f.contentDocument.body.innerText;
					if (ft && ft.trim()) txt += "\n" + ft;
				} catch (_) {}
			}
			return txt;
		})()`
	} else {
		sel, err := sess.selector(ctx, ref)
		if err != nil {
			sel = ref
		}
		q, _ := json.Marshal(sel)
		js = fmt.Sprintf(`(function(){ var el = %s; return el ? (el.innerText || "") : ""; })()`, resolveElExpr(q))
	}

	var text string
	if err := sess.eval(ctx, js, &text); err != nil {
		return "", err
	}

	if max <= 0 {
		max = 20000
	}

	runes := []rune(text)
	if len(runes) > max {
		truncatedCount := len(runes) - max
		text = string(runes[:max]) + fmt.Sprintf("\n…[truncated %d chars]", truncatedCount)
	}

	return text, nil
}

// DigestLink represents a primary link in a compact page digest.
type DigestLink struct {
	Text string `json:"text"`
	Href string `json:"href"`
}

// PageDigest is a compact, token-efficient summary of a page.
type PageDigest struct {
	Title      string       `json:"title"`
	URL        string       `json:"url"`
	Headings   []string     `json:"headings,omitempty"`
	Links      []DigestLink `json:"links,omitempty"`
	Summary    string       `json:"summary"`
	TotalChars int          `json:"total_chars,omitempty"`
	Truncated  bool         `json:"truncated,omitempty"`
}

// readDigest extracts a structured digest (title, final URL, headings, primary links, and
// the first ~maxTokens*4 chars of main content) rather than dumping the entire DOM text.
func (d *Daemon) readDigest(tabID string, maxTokens int, timeout time.Duration) (PageDigest, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return PageDigest{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if err := sess.errIfDialog(); err != nil {
		return PageDigest{}, err
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := sess.ensureAlive(ctx); err != nil {
		return PageDigest{}, err
	}

	if maxTokens <= 0 {
		maxTokens = 350
	}
	maxChars := maxTokens * 4

	const digestJS = `(() => {
		const root = document.querySelector('main, article, [role="main"]') || document.body || document.documentElement;
		const headings = [];
		const seenH = new Set();
		for (const h of document.querySelectorAll('h1, h2')) {
			const t = (h.innerText || '').replace(/\s+/g, ' ').trim();
			if (t && !seenH.has(t)) {
				seenH.add(t);
				headings.push(t.slice(0, 140));
				if (headings.length >= 8) break;
			}
		}
		const links = [];
		const seenL = new Set();
		for (const a of (root ? root.querySelectorAll('a[href]') : [])) {
			const href = a.href || '';
			if (!href || href.startsWith('javascript:')) continue;
			const t = (a.innerText || a.getAttribute('aria-label') || '').replace(/\s+/g, ' ').trim();
			if (!t || seenL.has(href)) continue;
			seenL.add(href);
			links.push({text: t.slice(0, 80), href: href.slice(0, 240)});
			if (links.length >= 10) break;
		}
		let txt = root ? (root.innerText || '') : '';
		txt = txt.replace(/\n{3,}/g, '\n\n').trim();
		return {
			title: document.title || '',
			url: location.href || '',
			headings,
			links,
			text: txt
		};
	})()`

	var raw struct {
		Title    string       `json:"title"`
		URL      string       `json:"url"`
		Headings []string     `json:"headings"`
		Links    []DigestLink `json:"links"`
		Text     string       `json:"text"`
	}
	if err := sess.eval(ctx, digestJS, &raw); err != nil {
		return PageDigest{}, err
	}

	runes := []rune(raw.Text)
	summary := raw.Text
	truncated := false
	if len(runes) > maxChars {
		summary = strings.TrimSpace(string(runes[:maxChars]))
		truncated = true
	}
	return PageDigest{
		Title:      raw.Title,
		URL:        raw.URL,
		Headings:   raw.Headings,
		Links:      raw.Links,
		Summary:    summary,
		TotalChars: len(runes),
		Truncated:  truncated,
	}, nil
}

// ExtractResult holds structured rows extracted by `bxw extract`.
type ExtractResult struct {
	Mode  string              `json:"mode"`
	URL   string              `json:"url"`
	Count int                 `json:"count"`
	Rows  []map[string]string `json:"rows"`
}

func (d *Daemon) extract(tabID, ref, mode string, limit int, timeout time.Duration) (ExtractResult, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return ExtractResult{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if err := sess.errIfDialog(); err != nil {
		return ExtractResult{}, err
	}
	if mode == "" {
		// An omitted mode used to default to "table", which silently returns no
		// rows on the div/card layouts most job sites use (they have no <table>).
		// "auto" picks table when one exists, else falls back to cards.
		mode = "auto"
	}
	if limit <= 0 {
		limit = 50
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	d.setActiveTabID(sess.id)
	curURL, _ := sess.location(ctx)

	scopeExpr := "document"
	if ref != "" {
		sel, err := sess.selector(ctx, ref)
		if err != nil {
			sel = ref
		}
		q, _ := json.Marshal(sel)
		scopeExpr = fmt.Sprintf("(%s || document)", resolveElExpr(q))
	}

	script := fmt.Sprintf(`((scope, mode, limit) => {
		const norm = (s) => (s || "").replace(/\s+/g, " ").trim();
		const rows = [];
		if (mode === "auto") {
			mode = (scope.tagName === "TABLE" || scope.querySelector("table")) ? "table" : "cards";
		}
		if (mode === "table") {
			const tbl = scope.tagName === "TABLE" ? scope : scope.querySelector("table");
			if (!tbl) return rows;
			const trs = Array.from(tbl.querySelectorAll("tr"));
			if (!trs.length) return rows;
			let headers = Array.from(trs[0].querySelectorAll("th")).map((th, i) => norm(th.innerText) || ("col_" + i));
			let startIdx = 1;
			if (!headers.length) {
				const firstCells = trs[0].querySelectorAll("td,th");
				headers = Array.from(firstCells).map((_, i) => "col_" + i);
				startIdx = 0;
			}
			for (let i = startIdx; i < trs.length && rows.length < limit; i++) {
				const cells = Array.from(trs[i].querySelectorAll("td,th"));
				if (!cells.length) continue;
				const obj = {};
				cells.forEach((c, idx) => {
					const k = headers[idx] || ("col_" + idx);
					obj[k] = norm(c.innerText);
				});
				rows.push(obj);
			}
			return rows;
		}
		if (mode === "links") {
			const seen = new Set();
			for (const a of scope.querySelectorAll("a[href]")) {
				if (rows.length >= limit) break;
				const href = a.href || a.getAttribute("href") || "";
				if (!href || seen.has(href)) continue;
				seen.add(href);
				rows.push({ text: norm(a.innerText || a.getAttribute("aria-label")), href });
			}
			return rows;
		}
		// cards
		const cands = Array.from(scope.querySelectorAll('article, [role="listitem"], .card, [class*="card"], li'));
		for (const el of cands) {
			if (rows.length >= limit) break;
			const txt = norm(el.innerText);
			if (!txt) continue;
			const h = el.querySelector("h1,h2,h3,h4,strong,[class*='title']");
			const a = el.querySelector("a[href]");
			rows.push({
				title: norm(h ? h.innerText : txt.split("\n")[0]),
				text: txt.slice(0, 300),
				url: a ? (a.href || a.getAttribute("href") || "") : ""
			});
		}
		return rows;
	})(%s, %q, %d)`, scopeExpr, mode, limit)

	var rows []map[string]string
	if err := sess.eval(ctx, script, &rows); err != nil {
		return ExtractResult{}, exit.New(exit.Upstream, "extract (%s): %v", mode, err)
	}
	if rows == nil {
		rows = []map[string]string{}
	}
	return ExtractResult{
		Mode:  mode,
		URL:   curURL,
		Count: len(rows),
		Rows:  rows,
	}, nil
}
