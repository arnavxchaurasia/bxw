package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"bxw/internal/exit"
	"bxw/internal/perms"
	"bxw/internal/safety"
)

// BatchTask describes one unit of work in a parallel batch.
type BatchTask struct {
	Tab     string `json:"tab,omitempty"` // "" or "new" opens a new tab; otherwise targets existing tab ID
	URL     string `json:"url,omitempty"`
	Do      string `json:"do,omitempty"` // read | snapshot | query:<...> | click:<ref> | fill:<ref>=<val>[,...] | upload:<ref>=<path> | eval:<expr>
	Budget  int    `json:"budget,omitempty"`
	Full    bool   `json:"full,omitempty"`
	Close   bool   `json:"close,omitempty"`
	Profile string `json:"profile,omitempty"`
}

// BatchParams configures `bxw batch` execution.
type BatchParams struct {
	Tasks   []BatchTask
	Max     int
	Timeout time.Duration
}

// BatchTaskResult holds the outcome for one BatchTask in deterministic input order.
type BatchTaskResult struct {
	Index             int         `json:"index"`
	TabID             string      `json:"tab_id,omitempty"`
	URL               string      `json:"url,omitempty"`
	FinalURL          string      `json:"final_url,omitempty"`
	Title             string      `json:"title,omitempty"`
	Do                string      `json:"do,omitempty"`
	Status            string      `json:"status"` // "ok" | "error" | "waiting_user"
	Question          string      `json:"question,omitempty"`
	Origin            string      `json:"origin,omitempty"`
	Digest            *PageDigest `json:"digest,omitempty"`
	Text              string      `json:"text,omitempty"`
	Snapshot          *Snapshot   `json:"snapshot,omitempty"`
	Data              any         `json:"data,omitempty"`
	InjectionWarnings []string    `json:"injection_warnings,omitempty"`
	Error             string      `json:"error,omitempty"`
}

// BatchResult aggregates results from a parallel batch wave.
type BatchResult struct {
	Count     int               `json:"count"`
	Succeeded int               `json:"succeeded"`
	Failed    int               `json:"failed"`
	Waiting   int               `json:"waiting"`
	Results   []BatchTaskResult `json:"results"`
}

// batch executes heterogeneous tasks concurrently across tabs bounded by Max (default 4, cap 8),
// isolating panics/errors and parking blocked lanes as waiting_user without stalling other lanes.
func (d *Daemon) batch(p BatchParams) (BatchResult, error) {
	if len(p.Tasks) == 0 {
		return BatchResult{}, exit.New(exit.Usage, "batch requires at least one task")
	}
	maxConc := clampVisitMax(p.Max)
	if maxConc > len(p.Tasks) {
		maxConc = len(p.Tasks)
	}
	perTaskTimeout := p.Timeout
	if perTaskTimeout <= 0 {
		perTaskTimeout = 20 * time.Second
	}

	results := make([]BatchTaskResult, len(p.Tasks))
	sem := make(chan struct{}, maxConc)
	var wg sync.WaitGroup
	var tabLocksMu sync.Mutex
	tabLocks := make(map[string]*sync.Mutex)
	lockForTab := func(tabID string) *sync.Mutex {
		k := strings.TrimSpace(tabID)
		if k == "" || strings.EqualFold(k, "new") {
			return nil
		}
		tabLocksMu.Lock()
		defer tabLocksMu.Unlock()
		m, ok := tabLocks[k]
		if !ok {
			m = &sync.Mutex{}
			tabLocks[k] = m
		}
		return m
	}

	for i, t := range p.Tasks {
		wg.Add(1)
		go func(idx int, task BatchTask) {
			defer wg.Done()
			if tm := lockForTab(task.Tab); tm != nil {
				tm.Lock()
				defer tm.Unlock()
			}
			sem <- struct{}{}
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					results[idx] = BatchTaskResult{
						Index:  idx,
						URL:    task.URL,
						Do:     task.Do,
						Status: "error",
						Error:  fmt.Sprintf("panic: %v", r),
					}
				}
			}()
			results[idx] = d.runBatchTask(idx, task, perTaskTimeout)
		}(i, t)
	}
	wg.Wait()

	out := BatchResult{
		Count:   len(results),
		Results: results,
	}
	for _, r := range results {
		switch r.Status {
		case "ok":
			out.Succeeded++
		case "waiting_user":
			out.Waiting++
		default:
			out.Failed++
		}
	}
	return out, nil
}

func (d *Daemon) runBatchTask(idx int, task BatchTask, timeout time.Duration) BatchTaskResult {
	res := BatchTaskResult{
		Index:  idx,
		URL:    task.URL,
		Do:     strings.TrimSpace(task.Do),
		Status: "ok",
	}
	if res.Do == "" {
		res.Do = "read"
	}

	tabID := strings.TrimSpace(task.Tab)
	if tabID == "" || strings.EqualFold(tabID, "new") {
		targetURL := strings.TrimSpace(task.URL)
		if targetURL == "" {
			targetURL = "about:blank"
		}
		tab, err := d.open(task.Profile, targetURL, timeout)
		if err != nil {
			return failOrParkBatchTask(res, err)
		}
		tabID = tab.ID
		res.TabID = tab.ID
		res.Title = tab.Title
		res.FinalURL = tab.URL
		if task.Close {
			defer func() { _ = d.closeTarget(tabID) }()
		}
		if targetURL != "about:blank" {
			_, _ = d.wait(tabID, waitCond{Load: true}, timeout)
		}
	} else {
		res.TabID = tabID
		if strings.TrimSpace(task.URL) != "" {
			if _, err := d.gotoURL(tabID, task.URL, timeout); err != nil {
				return failOrParkBatchTask(res, err)
			}
			_, _ = d.wait(tabID, waitCond{Load: true}, timeout)
		}
		if task.Close {
			defer func() { _ = d.closeTarget(tabID) }()
		}
	}

	lower := strings.ToLower(res.Do)
	switch {
	case lower == "read":
		if task.Full {
			maxChars := 20000
			if task.Budget > 0 {
				maxChars = task.Budget * 4
			}
			txt, err := d.read(tabID, "", maxChars, timeout)
			if err != nil {
				return failOrParkBatchTask(res, err)
			}
			if matches := safety.DetectInjection(txt); len(matches) > 0 {
				res.InjectionWarnings = matches
			}
			res.Text = txt
		} else {
			dig, err := d.readDigest(tabID, task.Budget, timeout)
			if err != nil {
				return failOrParkBatchTask(res, err)
			}
			if dig.Title != "" {
				res.Title = dig.Title
			}
			if dig.URL != "" {
				res.FinalURL = dig.URL
			}
			if matches := safety.DetectInjection(dig.Summary); len(matches) > 0 {
				res.InjectionWarnings = matches
			}
			res.Digest = &dig
		}

	case lower == "snapshot":
		snap, err := d.snapshot(tabID, task.Full, "", "", task.Budget, timeout)
		if err != nil {
			return failOrParkBatchTask(res, err)
		}
		if snap.Title != "" {
			res.Title = snap.Title
		}
		if snap.URL != "" {
			res.FinalURL = snap.URL
		}
		if matches := safety.DetectInjection(snap.Text()); len(matches) > 0 {
			snap.InjectionWarnings = matches
			res.InjectionWarnings = matches
		}
		res.Snapshot = &snap

	case strings.HasPrefix(lower, "query:"):
		qp := parseVisitQuery(strings.TrimSpace(res.Do[len("query:"):]))
		qRes, err := d.query(tabID, qp, timeout)
		if err != nil {
			return failOrParkBatchTask(res, err)
		}
		res.Data = qRes

	case strings.HasPrefix(lower, "click:"):
		ref := strings.TrimSpace(res.Do[len("click:"):])
		act, err := d.click(tabID, ref, false, false, timeout)
		if err != nil {
			return failOrParkBatchTask(res, err)
		}
		res.FinalURL = act.URL
		res.Title = act.Title
		res.Data = act

	case strings.HasPrefix(lower, "fill:"):
		pairs := parseBatchFillPairs(res.Do[len("fill:"):])
		if len(pairs) == 0 {
			res.Status = "error"
			res.Error = "fill requires ref=value pairs"
			return res
		}
		kv := make([][2]string, len(pairs))
		for i, pair := range pairs {
			kv[i] = [2]string{pair.Ref, pair.Val}
		}
		act, err := d.fill(tabID, kv, false, timeout)
		if err != nil {
			return failOrParkBatchTask(res, err)
		}
		res.FinalURL = act.URL
		res.Title = act.Title
		res.Data = act

	case strings.HasPrefix(lower, "upload:"):
		spec := strings.TrimSpace(res.Do[len("upload:"):])
		ref, filePath, ok := strings.Cut(spec, "=")
		if !ok || strings.TrimSpace(ref) == "" || strings.TrimSpace(filePath) == "" {
			res.Status = "error"
			res.Error = "upload requires upload:<ref>=<file>"
			return res
		}
		act, err := d.upload(tabID, strings.TrimSpace(ref), []string{strings.TrimSpace(filePath)}, timeout)
		if err != nil {
			return failOrParkBatchTask(res, err)
		}
		res.FinalURL = act.URL
		res.Title = act.Title
		res.Data = act

	case strings.HasPrefix(lower, "eval:"):
		expr := strings.TrimSpace(res.Do[len("eval:"):])
		sess, err := d.tabSession(tabID)
		if err != nil {
			return failOrParkBatchTask(res, err)
		}
		sess.mu.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err = sess.eval(ctx, expr, &res.Data)
		if u, t := sess.location(ctx); u != "" || t != "" {
			if u != "" {
				res.FinalURL = u
			}
			if t != "" {
				res.Title = t
			}
		}
		cancel()
		sess.mu.Unlock()
		if err != nil {
			return failOrParkBatchTask(res, err)
		}

	default:
		res.Status = "error"
		res.Error = fmt.Sprintf("unsupported batch action %q", res.Do)
	}

	return res
}

type fillPair struct {
	Ref string
	Val string
}

func parseBatchFillPairs(raw string) []fillPair {
	var out []fillPair
	for _, chunk := range strings.Split(raw, ",") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		k, v, ok := strings.Cut(chunk, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k != "" {
			out = append(out, fillPair{Ref: k, Val: strings.TrimSpace(v)})
		}
	}
	return out
}

func failOrParkBatchTask(res BatchTaskResult, err error) BatchTaskResult {
	msg := err.Error()
	if exit.CodeOf(err) == int(exit.Permission) || containsCaptchaSignal(msg) || strings.Contains(strings.ToLower(msg), "requires ") {
		res.Status = "waiting_user"
		res.Question = msg
		if res.FinalURL != "" {
			res.Origin = perms.NormalizeOrigin(res.FinalURL)
		} else if res.URL != "" {
			res.Origin = perms.NormalizeOrigin(res.URL)
		}
		return res
	}
	res.Status = "error"
	res.Error = msg
	return res
}
