package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"bxw/internal/exit"
	"bxw/internal/safety"
)

const (
	defaultVisitConcurrency = 4
	maxVisitConcurrency     = 8
)

// VisitParams configures concurrent multi-URL fan-out.
type VisitParams struct {
	URLs    []string
	Max     int
	Action  string // "read" (default), "snapshot", "query:<expr>", "eval:<expr>"
	Budget  int
	Full    bool
	Close   bool
	Timeout time.Duration
	Profile string
}

// VisitBaselineRegion holds a landmark subtree shared across >=2 pages in a visit batch.
type VisitBaselineRegion struct {
	Key   string `json:"key"`
	Role  string `json:"role"`
	Name  string `json:"name,omitempty"`
	Hash  string `json:"hash"`
	Count int    `json:"count"`
	Text  string `json:"text"`
}

// VisitEntry is the per-URL digest or action output, returned in input order.
type VisitEntry struct {
	URL               string      `json:"url"`
	FinalURL          string      `json:"final_url,omitempty"`
	Title             string      `json:"title,omitempty"`
	TabID             string      `json:"tab_id,omitempty"`
	Digest            *PageDigest `json:"digest,omitempty"`
	Text              string      `json:"text,omitempty"`
	Snapshot          *Snapshot   `json:"snapshot,omitempty"`
	Data              any         `json:"data,omitempty"`
	SharedRegions     []string    `json:"shared_regions,omitempty"`
	InjectionWarnings []string    `json:"injection_warnings,omitempty"`
	Error             string      `json:"error,omitempty"`
}

// VisitResult aggregates concurrent page visits and any deduplicated shared chrome baseline.
type VisitResult struct {
	Count     int                   `json:"count"`
	Succeeded int                   `json:"succeeded"`
	Failed    int                   `json:"failed"`
	Baseline  []VisitBaselineRegion `json:"baseline,omitempty"`
	Results   []VisitEntry          `json:"results"`
}

func clampVisitMax(m int) int {
	if m <= 0 {
		return defaultVisitConcurrency
	}
	if m > maxVisitConcurrency {
		return maxVisitConcurrency
	}
	return m
}

// visit opens URLs concurrently (bounded by semaphore), runs the per-tab action,
// isolates panics/timeouts per URL, and returns digests in deterministic input order.
func (d *Daemon) visit(p VisitParams) (VisitResult, error) {
	if len(p.URLs) == 0 {
		return VisitResult{}, exit.New(exit.Usage, "visit requires at least one URL")
	}

	maxConc := clampVisitMax(p.Max)
	if maxConc > len(p.URLs) {
		maxConc = len(p.URLs)
	}
	action := strings.TrimSpace(p.Action)
	if action == "" {
		action = "read"
	}
	perTabTimeout := p.Timeout
	if perTabTimeout <= 0 {
		perTabTimeout = 20 * time.Second
	}

	results := make([]VisitEntry, len(p.URLs))
	sem := make(chan struct{}, maxConc)
	var wg sync.WaitGroup

	for i, rawURL := range p.URLs {
		wg.Add(1)
		go func(idx int, targetURL string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					results[idx] = VisitEntry{
						URL:   targetURL,
						Error: fmt.Sprintf("panic: %v", r),
					}
				}
			}()

			results[idx] = d.visitOne(targetURL, action, p, perTabTimeout)
		}(i, rawURL)
	}
	wg.Wait()

	out := VisitResult{
		Count:   len(results),
		Results: results,
	}
	for _, r := range results {
		if r.Error != "" {
			out.Failed++
		} else {
			out.Succeeded++
		}
	}

	if strings.EqualFold(action, "snapshot") && !p.Full {
		out.Baseline = DeduplicateVisitSnapshots(out.Results)
	}
	return out, nil
}

func (d *Daemon) visitOne(targetURL, action string, p VisitParams, timeout time.Duration) VisitEntry {
	entry := VisitEntry{URL: targetURL}

	tab, err := d.open(p.Profile, targetURL, timeout)
	if err != nil {
		entry.Error = err.Error()
		return entry
	}
	entry.TabID = tab.ID
	entry.Title = tab.Title
	entry.FinalURL = tab.URL
	if p.Close {
		defer func() { _ = d.closeTarget(tab.ID) }()
	}

	// Best-effort wait for initial load; continue to action even if a slow subresource stalls load.
	_, _ = d.wait(tab.ID, waitCond{Load: true}, timeout)

	lower := strings.ToLower(action)
	switch {
	case lower == "read":
		if p.Full {
			maxChars := 20000
			if p.Budget > 0 {
				maxChars = p.Budget * 4
			}
			txt, err := d.read(tab.ID, "", maxChars, timeout)
			if err != nil {
				entry.Error = err.Error()
				return entry
			}
			if matches := safety.DetectInjection(txt); len(matches) > 0 {
				entry.InjectionWarnings = matches
			}
			entry.Text = txt
		} else {
			dig, err := d.readDigest(tab.ID, p.Budget, timeout)
			if err != nil {
				entry.Error = err.Error()
				return entry
			}
			if dig.Title != "" {
				entry.Title = dig.Title
			}
			if dig.URL != "" {
				entry.FinalURL = dig.URL
			}
			if matches := safety.DetectInjection(dig.Summary); len(matches) > 0 {
				entry.InjectionWarnings = matches
			}
			entry.Digest = &dig
		}

	case lower == "snapshot":
		snap, err := d.snapshot(tab.ID, p.Full, "", "", p.Budget, timeout)
		if err != nil {
			entry.Error = err.Error()
			return entry
		}
		if snap.Title != "" {
			entry.Title = snap.Title
		}
		if snap.URL != "" {
			entry.FinalURL = snap.URL
		}
		if matches := safety.DetectInjection(snap.Text()); len(matches) > 0 {
			snap.InjectionWarnings = matches
			entry.InjectionWarnings = matches
		}
		entry.Snapshot = &snap

	case strings.HasPrefix(lower, "query:"):
		qExpr := strings.TrimSpace(action[len("query:"):])
		qp := parseVisitQuery(qExpr)
		res, err := d.query(tab.ID, qp, timeout)
		if err != nil {
			entry.Error = err.Error()
			return entry
		}
		entry.Data = res

	case strings.HasPrefix(lower, "eval:"):
		expr := strings.TrimSpace(action[len("eval:"):])
		sess, err := d.tabSession(tab.ID)
		if err != nil {
			entry.Error = err.Error()
			return entry
		}
		sess.mu.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err = sess.eval(ctx, expr, &entry.Data)
		if u, t := sess.location(ctx); u != "" || t != "" {
			if u != "" {
				entry.FinalURL = u
			}
			if t != "" {
				entry.Title = t
			}
		}
		cancel()
		sess.mu.Unlock()
		if err != nil {
			entry.Error = err.Error()
			return entry
		}

	default:
		entry.Error = fmt.Sprintf("unsupported --do action %q (expected read, snapshot, query:<...>, eval:<...>)", action)
	}

	return entry
}

func parseVisitQuery(expr string) QueryParams {
	qp := QueryParams{Limit: 20}
	for _, part := range strings.Fields(expr) {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			if qp.Text == "" {
				qp.Text = part
			} else {
				qp.Text += " " + part
			}
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "role":
			qp.Role = strings.TrimSpace(v)
		case "name":
			qp.Name = strings.TrimSpace(v)
		case "text":
			qp.Text = strings.TrimSpace(v)
		case "near":
			qp.Near = strings.TrimSpace(v)
		}
	}
	return qp
}

// DeduplicateVisitSnapshots finds landmark regions shared across >=2 snapshots in a
// visit batch, emits each shared region once in the returned baseline, and collapses
// duplicates in each entry's Snapshot to memoized placeholder nodes.
func DeduplicateVisitSnapshots(entries []VisitEntry) []VisitBaselineRegion {
	type regionKey struct {
		key  string
		hash string
	}
	counts := make(map[regionKey]int)
	samples := make(map[regionKey]RegionSegment)

	for i := range entries {
		s := entries[i].Snapshot
		if s == nil || len(s.Nodes) == 0 {
			continue
		}
		seenInPage := make(map[regionKey]bool)
		for _, r := range ExtractLandmarkRegions(s.Nodes) {
			rk := r.Role
			if r.Name != "" {
				rk += ":" + r.Name
			}
			k := regionKey{key: rk, hash: r.Hash}
			if !seenInPage[k] {
				seenInPage[k] = true
				counts[k]++
				if _, ok := samples[k]; !ok {
					samples[k] = r
				}
			}
		}
	}

	sharedHashes := make(map[string]string)
	var baseline []VisitBaselineRegion
	for k, cnt := range counts {
		if cnt < 2 {
			continue
		}
		sharedHashes[k.key] = k.hash
		r := samples[k]
		rendered := Snapshot{Nodes: r.Nodes}.Text()
		baseline = append(baseline, VisitBaselineRegion{
			Key:   k.key,
			Role:  r.Role,
			Name:  r.Name,
			Hash:  k.hash,
			Count: cnt,
			Text:  strings.TrimSpace(rendered),
		})
	}
	if len(baseline) == 0 {
		return nil
	}

	for i := range entries {
		s := entries[i].Snapshot
		if s == nil || len(s.Nodes) == 0 {
			continue
		}
		memNodes, memMap, _ := MemoizeRegions(s.Nodes, sharedHashes)
		if len(memMap) == 0 {
			continue
		}
		s.Nodes = memNodes
		if s.Memoized == nil {
			s.Memoized = make(map[string]MemoizedRegion, len(memMap))
		}
		for ref, mr := range memMap {
			s.Memoized[ref] = mr
			rk := mr.Role
			if mr.Name != "" {
				rk += ":" + mr.Name
			}
			entries[i].SharedRegions = append(entries[i].SharedRegions, rk)
		}
	}

	return baseline
}
