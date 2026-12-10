package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bxw/internal/exit"
)

// AssertSpec configures web-first assertions for X2 (`bxw assert`).
type AssertSpec struct {
	Text         string
	Selector     string
	URL          string
	Count        int
	CountSet     bool
	SnapshotPath string
	Update       bool
}

// AssertCheck records the outcome of a single assertion check.
type AssertCheck struct {
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// AssertResult is the structured output of `bxw assert`.
type AssertResult struct {
	Passed  bool          `json:"passed"`
	Checks  []AssertCheck `json:"checks"`
	Failure string        `json:"failure,omitempty"`
}

func (d *Daemon) assertTab(tabID string, spec AssertSpec, timeout time.Duration) (AssertResult, error) {
	if spec.Text == "" && spec.Selector == "" && spec.URL == "" && spec.SnapshotPath == "" {
		return AssertResult{}, exit.New(exit.Validation, "assert requires at least one of --text, --selector, --url, or --snapshot")
	}

	sess, err := d.tabSession(tabID)
	if err != nil {
		return AssertResult{}, err
	}
	if err := sess.ensureAlive(context.Background()); err != nil {
		return AssertResult{}, err
	}
	d.setActiveTabID(sess.id)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	res := AssertResult{Passed: true}
	var failures []string

	if spec.URL != "" {
		curURL, _ := sess.location(ctx)
		ok := strings.Contains(curURL, spec.URL)
		detail := fmt.Sprintf("url %q contains %q", curURL, spec.URL)
		if !ok {
			detail = fmt.Sprintf("expected url containing %q, got %q", spec.URL, curURL)
			failures = append(failures, detail)
			res.Passed = false
		}
		res.Checks = append(res.Checks, AssertCheck{Kind: "url", Target: spec.URL, Passed: ok, Detail: detail})
	}

	if spec.Text != "" {
		var bodyText string
		if err := sess.eval(ctx, `document.body ? document.body.innerText : ""`, &bodyText); err != nil {
			return AssertResult{}, exit.New(exit.Upstream, "assert text: %v", err)
		}
		ok := strings.Contains(bodyText, spec.Text)
		detail := fmt.Sprintf("page text contains %q", spec.Text)
		if !ok {
			detail = fmt.Sprintf("expected page text containing %q", spec.Text)
			failures = append(failures, detail)
			res.Passed = false
		}
		res.Checks = append(res.Checks, AssertCheck{Kind: "text", Target: spec.Text, Passed: ok, Detail: detail})
	}

	if spec.Selector != "" {
		q, _ := json.Marshal(spec.Selector)
		var cnt int
		if err := sess.eval(ctx, fmt.Sprintf(`document.querySelectorAll(%s).length`, q), &cnt); err != nil {
			return AssertResult{}, exit.New(exit.Upstream, "assert selector %q: %v", spec.Selector, err)
		}
		var ok bool
		var detail string
		if spec.CountSet {
			ok = cnt == spec.Count
			if ok {
				detail = fmt.Sprintf("selector %q matched %d element(s)", spec.Selector, cnt)
			} else {
				detail = fmt.Sprintf("selector %q: expected count %d, got %d", spec.Selector, spec.Count, cnt)
			}
		} else {
			ok = cnt > 0
			if ok {
				detail = fmt.Sprintf("selector %q matched %d element(s)", spec.Selector, cnt)
			} else {
				detail = fmt.Sprintf("selector %q matched 0 elements", spec.Selector)
			}
		}
		if !ok {
			failures = append(failures, detail)
			res.Passed = false
		}
		res.Checks = append(res.Checks, AssertCheck{Kind: "selector", Target: spec.Selector, Passed: ok, Detail: detail})
	}

	if spec.SnapshotPath != "" {
		snap, err := d.snapshot(sess.id, true, "", "", 0, timeout)
		if err != nil {
			return AssertResult{}, err
		}
		got := strings.TrimSpace(snap.Text())
		if spec.Update {
			if err := os.MkdirAll(filepath.Dir(spec.SnapshotPath), 0o755); err != nil {
				return AssertResult{}, exit.New(exit.Internal, "mkdir golden dir: %v", err)
			}
			if err := os.WriteFile(spec.SnapshotPath, []byte(got+"\n"), 0o644); err != nil {
				return AssertResult{}, exit.New(exit.Internal, "write golden snapshot: %v", err)
			}
			res.Checks = append(res.Checks, AssertCheck{
				Kind:   "snapshot",
				Target: spec.SnapshotPath,
				Passed: true,
				Detail: "updated golden snapshot",
			})
		} else {
			rawWant, err := os.ReadFile(spec.SnapshotPath)
			if err != nil {
				detail := fmt.Sprintf("read golden snapshot %s: %v", spec.SnapshotPath, err)
				failures = append(failures, detail)
				res.Passed = false
				res.Checks = append(res.Checks, AssertCheck{Kind: "snapshot", Target: spec.SnapshotPath, Passed: false, Detail: detail})
			} else {
				want := strings.TrimSpace(string(rawWant))
				if want == got {
					res.Checks = append(res.Checks, AssertCheck{
						Kind:   "snapshot",
						Target: spec.SnapshotPath,
						Passed: true,
						Detail: "snapshot matches golden",
					})
				} else {
					detail := firstDiffLine(want, got)
					failures = append(failures, detail)
					res.Passed = false
					res.Checks = append(res.Checks, AssertCheck{Kind: "snapshot", Target: spec.SnapshotPath, Passed: false, Detail: detail})
				}
			}
		}
	}

	if !res.Passed {
		res.Failure = strings.Join(failures, "; ")
	}
	return res, nil
}

func firstDiffLine(want, got string) string {
	wLines := strings.Split(want, "\n")
	gLines := strings.Split(got, "\n")
	n := len(wLines)
	if len(gLines) < n {
		n = len(gLines)
	}
	for i := 0; i < n; i++ {
		if wLines[i] != gLines[i] {
			return fmt.Sprintf("snapshot mismatch at line %d: want %q, got %q", i+1, wLines[i], gLines[i])
		}
	}
	return fmt.Sprintf("snapshot line count mismatch: want %d lines, got %d", len(wLines), len(gLines))
}
