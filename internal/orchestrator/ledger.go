package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bxw/internal/osport"
)

// LedgerItem tracks one item in a durable multi-item batch run (§9.1).
type LedgerItem struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Status   string `json:"status"` // pending | in_progress | done | ready_for_review | applied | blocked | needs_context | failed
	Question string `json:"question,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Summary  string `json:"summary,omitempty"`
}

// BatchLedger persists Layer-0 lead progress across restarts and --resume (§9.1/§9.4).
type BatchLedger struct {
	ID          string       `json:"id"`
	Goal        string       `json:"goal"`
	Domain      string       `json:"domain,omitempty"`
	AutoMode    bool         `json:"auto_mode,omitempty"`
	Concurrency int          `json:"concurrency,omitempty"`
	Items       []LedgerItem `json:"items"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

// BatchReport is the final aggregate deliverable of a batch run (§9.4).
type BatchReport struct {
	LedgerID       string       `json:"ledger_id"`
	Done           int          `json:"done"`
	ReadyForReview int          `json:"ready_for_review"`
	Blocked        int          `json:"blocked"`
	NeedsContext   int          `json:"needs_context"`
	Failed         int          `json:"failed"`
	Pending        int          `json:"pending"`
	Questions      []string     `json:"questions,omitempty"`
	Items          []LedgerItem `json:"items"`
	Tally          string       `json:"tally"`
}

func ledgersDir() string {
	d := filepath.Join(osport.Current().DataRoot(), "ledgers")
	_ = os.MkdirAll(d, 0o755)
	return d
}

// SaveLedger atomically writes the ledger and updates latest.json for `bxw do --resume`.
func SaveLedger(l *BatchLedger) error {
	if l == nil {
		return nil
	}
	if l.ID == "" {
		l.ID = fmt.Sprintf("batch_%d", time.Now().Unix())
	}
	l.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	dir := ledgersDir()
	if err := os.WriteFile(filepath.Join(dir, l.ID+".json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "latest.json"), raw, 0o644)
}

// LoadLedger loads a saved ledger by ID (or latest.json when id == "").
func LoadLedger(id string) (*BatchLedger, error) {
	name := "latest.json"
	if strings.TrimSpace(id) != "" {
		name = strings.TrimSuffix(strings.TrimSpace(id), ".json") + ".json"
	}
	raw, err := os.ReadFile(filepath.Join(ledgersDir(), name))
	if err != nil {
		return nil, err
	}
	var l BatchLedger
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, err
	}
	return &l, nil
}

// BatchQuestions deduplicates needs_context questions across items (§9.3).
func BatchQuestions(items []LedgerItem) []string {
	seen := make(map[string]bool)
	var out []string
	for _, it := range items {
		q := strings.TrimSpace(it.Question)
		if q == "" {
			continue
		}
		key := strings.ToLower(q)
		if !seen[key] {
			seen[key] = true
			out = append(out, q)
		}
	}
	return out
}

func isTerminalLedgerStatus(st string) bool {
	return st == "done" || st == "ready_for_review" || st == "applied"
}

func summarizeTally(l *BatchLedger) (BatchReport, string) {
	rep := BatchReport{LedgerID: l.ID, Items: append([]LedgerItem(nil), l.Items...)}
	for _, it := range l.Items {
		switch it.Status {
		case "done", "applied":
			rep.Done++
		case "ready_for_review":
			rep.ReadyForReview++
		case "blocked":
			rep.Blocked++
		case "needs_context":
			rep.NeedsContext++
		case "failed":
			rep.Failed++
		default:
			rep.Pending++
		}
	}
	rep.Questions = BatchQuestions(l.Items)
	rep.Tally = fmt.Sprintf("done %d / ready-for-review %d / blocked %d / needs-context %d / failed %d / pending %d",
		rep.Done, rep.ReadyForReview, rep.Blocked, rep.NeedsContext, rep.Failed, rep.Pending)
	return rep, rep.Tally
}

// RunBatchLedger executes all non-terminal items in ledger using Layer-1 sub-agents
// with bounded concurrency, auto-continue across failures/blocks, and durable checkpoints (§8/§9).
func RunBatchLedger(ctx context.Context, hooks Hooks, ledger *BatchLedger, onTally func(string)) (BatchReport, error) {
	if ledger == nil {
		return BatchReport{}, fmt.Errorf("nil ledger")
	}
	conc := ledger.Concurrency
	if conc <= 0 {
		conc = maxParallelWorkers
	}

	var indices []int
	for i, it := range ledger.Items {
		if !isTerminalLedgerStatus(it.Status) {
			indices = append(indices, i)
		}
	}

	var mu sync.Mutex
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup

	for _, idx := range indices {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			mu.Lock()
			item := ledger.Items[i]
			ledger.Items[i].Status = "in_progress"
			_ = SaveLedger(ledger)
			mu.Unlock()

			brief := SubAgentBrief{
				ItemID:   item.ID,
				URL:      item.URL,
				Goal:     ledger.Goal,
				Domain:   ledger.Domain,
				AutoMode: ledger.AutoMode,
			}

			var res ItemResult
			var err error
			if hooks.RunSubAgent != nil {
				res, err = hooks.RunSubAgent(ctx, brief)
			} else {
				// Fallback: single-item plan execution via BuildPlan + ExecutePlan
				plan, perr := BuildPlan(ctx, hooks, fmt.Sprintf("%s (target: %s)", ledger.Goal, item.URL), item.URL, "", "")
				if perr != nil {
					err = perr
				} else {
					pr, _ := ExecutePlan(ctx, hooks, ledger.Goal, plan, 0, nil, nil)
					res = ItemResult{ItemID: item.ID, URL: item.URL, Summary: pr.Detail}
					switch pr.Kind {
					case "done":
						res.Status = "ready_for_review"
					case "guardrail":
						res.Status = "ready_for_review"
						res.Reason = pr.Detail
					case "needs_context":
						res.Status = "needs_context"
						res.Question = pr.Detail
					default:
						res.Status = "failed"
						res.Reason = pr.Detail
					}
				}
			}

			mu.Lock()
			if err != nil {
				ledger.Items[i].Status = "failed"
				ledger.Items[i].Reason = err.Error()
			} else {
				if res.Status == "" {
					res.Status = "done"
				}
				ledger.Items[i].Status = res.Status
				ledger.Items[i].Question = res.Question
				ledger.Items[i].Reason = res.Reason
				ledger.Items[i].Summary = res.Summary
			}
			_ = SaveLedger(ledger)
			_, tally := summarizeTally(ledger)
			mu.Unlock()

			if onTally != nil {
				onTally(tally)
			}
		}(idx)
	}
	wg.Wait()

	mu.Lock()
	_ = SaveLedger(ledger)
	rep, _ := summarizeTally(ledger)
	mu.Unlock()
	return rep, nil
}
