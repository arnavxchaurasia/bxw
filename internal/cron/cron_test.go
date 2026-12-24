package cron

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestNextRunParsing(t *testing.T) {
	base := time.Date(2026, 12, 19, 7, 30, 0, 0, time.UTC)

	next, err := NextRun("0 8 * * *", base)
	if err != nil {
		t.Fatalf("NextRun daily 8am: %v", err)
	}
	if next.Hour() != 8 || next.Minute() != 0 || next.Day() != 19 {
		t.Fatalf("expected 2026-12-19 08:00, got %v", next)
	}

	next15, err := NextRun("*/15 * * * *", base)
	if err != nil {
		t.Fatalf("NextRun */15: %v", err)
	}
	if next15.Minute() != 45 {
		t.Fatalf("expected minute 45, got %v", next15)
	}

	nextEvery, err := NextRun("@every 10m", base)
	if err != nil {
		t.Fatalf("NextRun @every 10m: %v", err)
	}
	if !nextEvery.Equal(base.Add(10 * time.Minute)) {
		t.Fatalf("expected +10m, got %v", nextEvery)
	}
}

func TestAddListRunDueAndQuietWebhook(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	var webhookHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&webhookHits, 1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	job, err := Add(Job{
		Name:       "daily-wellfound",
		Schedule:   "@every 1m",
		Goal:       "check wellfound jobs",
		Headless:   true,
		AutoMode:   true,
		Quiet:      true,
		WebhookURL: srv.URL,
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	// Simulate NO_CHANGE run with Quiet=true -> webhook must stay silent
	_, err = RunJob(context.Background(), job.Name, func(ctx context.Context, j Job) (RunResult, error) {
		return RunResult{Status: "no_change", Summary: "NO_CHANGE", Changed: false}, nil
	})
	if err != nil {
		t.Fatalf("RunJob no_change: %v", err)
	}
	if atomic.LoadInt32(&webhookHits) != 0 {
		t.Fatalf("expected 0 webhook hits on Quiet no_change, got %d", webhookHits)
	}

	// Simulate Changed=true run -> webhook fires
	_, err = RunJob(context.Background(), job.Name, func(ctx context.Context, j Job) (RunResult, error) {
		return RunResult{Status: "ok", Summary: "2 new openings", Changed: true}, nil
	})
	if err != nil {
		t.Fatalf("RunJob changed: %v", err)
	}
	if atomic.LoadInt32(&webhookHits) != 1 {
		t.Fatalf("expected 1 webhook hit when Changed=true, got %d", webhookHits)
	}

	ok, err := Remove("daily-wellfound")
	if err != nil || !ok {
		t.Fatalf("Remove: ok=%v err=%v", ok, err)
	}
}
