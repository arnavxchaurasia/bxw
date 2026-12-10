package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatchChunkingResumeAndCSVExport(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	csvPath := filepath.Join(tmp, "jobs.csv")
	csvData := "id,url,title\n1,https://example.com/1,Job 1\n2,https://example.com/2,Job 2\n3,https://example.com/3,Job 3\n4,https://example.com/4,Job 4\n5,https://example.com/5,Job 5\n"
	if err := os.WriteFile(csvPath, []byte(csvData), 0o644); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	outCSV := filepath.Join(tmp, "results.csv")

	// First run: batch-size 2, hit a blocker on chunk 2 (row 4)
	var chunkSizes []int
	res1, err := RunCSVBatch(context.Background(), BatchConfig{
		CSVPath:     csvPath,
		Goal:        "apply",
		BatchSize:   2,
		MonitorName: "batch_test_mon",
		OutCSVPath:  outCSV,
		ExecuteBatch: func(_ context.Context, _ string, rows []map[string]string) ([]BatchRowResult, string, error) {
			chunkSizes = append(chunkSizes, len(rows))
			var out []BatchRowResult
			for _, r := range rows {
				if r["id"] == "4" {
					out = append(out, BatchRowResult{Row: r, Status: "blocked", Detail: "login required"})
					return out, "login required", nil
				}
				out = append(out, BatchRowResult{Row: r, Status: "done", Detail: "ok"})
			}
			return out, "", nil
		},
	})
	if err != nil {
		t.Fatalf("first RunCSVBatch failed: %v", err)
	}
	if !res1.Blocked || res1.ProcessedRows != 3 || res1.BatchesRun != 2 {
		t.Fatalf("unexpected first batch summary: %+v", res1)
	}
	if len(chunkSizes) != 2 || chunkSizes[0] != 2 || chunkSizes[1] != 2 {
		t.Fatalf("expected chunk sizes [2 2], got %v", chunkSizes)
	}

	// Second run: must skip rows 1..3 and only process rows 4..5
	var seenIDs []string
	res2, err := RunCSVBatch(context.Background(), BatchConfig{
		CSVPath:     csvPath,
		Goal:        "apply",
		BatchSize:   2,
		MonitorName: "batch_test_mon",
		OutCSVPath:  outCSV,
		ExecuteBatch: func(_ context.Context, _ string, rows []map[string]string) ([]BatchRowResult, string, error) {
			var out []BatchRowResult
			for _, r := range rows {
				seenIDs = append(seenIDs, r["id"])
				out = append(out, BatchRowResult{Row: r, Status: "done", Detail: "applied"})
			}
			return out, "", nil
		},
	})
	if err != nil {
		t.Fatalf("second RunCSVBatch failed: %v", err)
	}
	if res2.SkippedRows != 3 || res2.ProcessedRows != 2 || strings.Join(seenIDs, ",") != "4,5" {
		t.Fatalf("expected resume to skip 3 and process [4,5], got skipped=%d processed=%d seen=%v", res2.SkippedRows, res2.ProcessedRows, seenIDs)
	}

	rawOut, err := os.ReadFile(outCSV)
	if err != nil || !strings.Contains(string(rawOut), "skipped") || !strings.Contains(string(rawOut), "applied") {
		t.Fatalf("unexpected exported CSV: err=%v body=%q", err, string(rawOut))
	}
}
