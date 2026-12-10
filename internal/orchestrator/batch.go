package orchestrator

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"bxw/internal/monitor"
)

// BatchConfig configures P8-1 CSV bulk workflow execution.
type BatchConfig struct {
	CSVPath      string
	CSVContent   string
	Goal         string
	BatchSize    int
	MonitorName  string
	OutCSVPath   string
	ExecuteBatch func(ctx context.Context, goal string, rows []map[string]string) ([]BatchRowResult, string, error)
}

// BatchRowResult captures the outcome of processing one CSV row.
type BatchRowResult struct {
	Row    map[string]string `json:"row"`
	Status string            `json:"status"` // "done", "skipped", "blocked", "error"
	Detail string            `json:"detail,omitempty"`
}

// BatchSummary summarizes a CSV bulk workflow run.
type BatchSummary struct {
	TotalRows     int              `json:"total_rows"`
	ProcessedRows int              `json:"processed_rows"`
	SkippedRows   int              `json:"skipped_rows"`
	BatchesRun    int              `json:"batches_run"`
	Blocked       bool             `json:"blocked,omitempty"`
	BlockerReason string           `json:"blocker_reason,omitempty"`
	OutCSVPath    string           `json:"out_csv,omitempty"`
	Results       []BatchRowResult `json:"results"`
}

// ParseCSVRows parses a CSV with header row into ordered maps and column names.
func ParseCSVRows(raw []byte) ([]string, []map[string]string, error) {
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	recs, err := r.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	if len(recs) == 0 {
		return nil, nil, fmt.Errorf("empty CSV")
	}
	headers := make([]string, len(recs[0]))
	for i, h := range recs[0] {
		headers[i] = strings.TrimSpace(strings.TrimPrefix(h, "\uFEFF"))
	}
	var rows []map[string]string
	for _, rec := range recs[1:] {
		m := make(map[string]string, len(headers))
		nonEmpty := false
		for i, h := range headers {
			val := ""
			if i < len(rec) {
				val = strings.TrimSpace(rec[i])
			}
			if val != "" {
				nonEmpty = true
			}
			m[h] = val
		}
		if nonEmpty {
			rows = append(rows, m)
		}
	}
	return headers, rows, nil
}

func rowKey(headers []string, row map[string]string) string {
	for _, k := range []string{"url", "URL", "id", "ID", "link", "Link"} {
		if v := strings.TrimSpace(row[k]); v != "" {
			return v
		}
	}
	for _, h := range headers {
		if v := strings.TrimSpace(row[h]); v != "" {
			return v
		}
	}
	return ""
}

// RunCSVBatch executes a CSV workflow in chunks of BatchSize (default 5),
// deduplicating seen rows via internal/monitor and continuing unless a hard blocker hits.
func RunCSVBatch(ctx context.Context, cfg BatchConfig) (BatchSummary, error) {
	var raw []byte
	var err error
	if cfg.CSVContent != "" {
		raw = []byte(cfg.CSVContent)
	} else {
		raw, err = os.ReadFile(cfg.CSVPath)
		if err != nil {
			return BatchSummary{}, err
		}
	}

	headers, rows, err := ParseCSVRows(raw)
	if err != nil {
		return BatchSummary{}, err
	}

	batchSize := cfg.BatchSize
	if batchSize <= 0 {
		batchSize = 5
	}
	if batchSize > 10 {
		batchSize = 10
	}

	seen := map[string]monitor.Item{}
	if cfg.MonitorName != "" {
		if st, existed, err := monitor.Load(cfg.MonitorName); err == nil && existed {
			for k, v := range st.Items {
				seen[k] = v
			}
		}
	}

	summary := BatchSummary{TotalRows: len(rows), OutCSVPath: cfg.OutCSVPath}
	var pending []map[string]string
	for _, row := range rows {
		id := rowKey(headers, row)
		if cfg.MonitorName != "" && id != "" {
			if _, ok := seen[id]; ok {
				summary.SkippedRows++
				summary.Results = append(summary.Results, BatchRowResult{
					Row:    row,
					Status: "skipped",
					Detail: "already processed in monitor " + cfg.MonitorName,
				})
				continue
			}
		}
		pending = append(pending, row)
	}

	var processedItems []monitor.Item
	for _, it := range seen {
		processedItems = append(processedItems, it)
	}

	for start := 0; start < len(pending); start += batchSize {
		end := start + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		chunk := pending[start:end]
		summary.BatchesRun++

		var chunkRes []BatchRowResult
		var blocker string
		var execErr error
		if cfg.ExecuteBatch != nil {
			chunkRes, blocker, execErr = cfg.ExecuteBatch(ctx, cfg.Goal, chunk)
		} else {
			for _, r := range chunk {
				chunkRes = append(chunkRes, BatchRowResult{Row: r, Status: "done"})
			}
		}

		if execErr != nil && len(chunkRes) == 0 {
			for _, r := range chunk {
				summary.Results = append(summary.Results, BatchRowResult{Row: r, Status: "error", Detail: execErr.Error()})
			}
			continue
		}

		for i, r := range chunkRes {
			if r.Row == nil && i < len(chunk) {
				r.Row = chunk[i]
			}
			summary.Results = append(summary.Results, r)
			if r.Status == "done" {
				summary.ProcessedRows++
				if cfg.MonitorName != "" {
					id := rowKey(headers, r.Row)
					if id != "" {
						processedItems = append(processedItems, monitor.Item{
							ID:     id,
							Title:  r.Row["title"],
							Status: "done",
							URL:    r.Row["url"],
						})
					}
				}
			}
		}

		if cfg.MonitorName != "" && len(processedItems) > 0 {
			_, _ = monitor.DiffAndSave(cfg.MonitorName, processedItems)
		}

		if blocker != "" {
			summary.Blocked = true
			summary.BlockerReason = blocker
			break
		}
	}

	if cfg.OutCSVPath != "" {
		if err := writeBatchCSV(cfg.OutCSVPath, headers, summary.Results); err != nil {
			return summary, err
		}
	}
	return summary, nil
}

func writeBatchCSV(path string, headers []string, results []BatchRowResult) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	outHeaders := append(append([]string(nil), headers...), "status", "detail")
	_ = w.Write(outHeaders)
	for _, res := range results {
		rec := make([]string, len(outHeaders))
		for i, h := range headers {
			rec[i] = res.Row[h]
		}
		rec[len(headers)] = res.Status
		rec[len(headers)+1] = res.Detail
		_ = w.Write(rec)
	}
	w.Flush()
	return w.Error()
}
