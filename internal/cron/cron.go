// Package cron provides durable scheduled job management, 5-field cron parsing,
// and an unattended daemon/HTTP health runner for local or online-hosted bxw deployments.
package cron

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bxw/internal/osport"
)

// Job defines a scheduled bxw automation run.
type Job struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Schedule    string    `json:"schedule"` // e.g. "0 8 * * *", "@daily", "@hourly", "@every 30m"
	Goal        string    `json:"goal"`
	URL         string    `json:"url,omitempty"`
	Browser     string    `json:"browser,omitempty"`
	Headless    bool      `json:"headless,omitempty"`
	AutoMode    bool      `json:"auto_mode,omitempty"`
	MonitorName string    `json:"monitor_name,omitempty"`
	WebhookURL  string    `json:"webhook_url,omitempty"`
	Quiet       bool      `json:"quiet,omitempty"` // skip webhook/notification on NO_CHANGE
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	NextRunAt   time.Time `json:"next_run_at,omitempty"`
	LastRunAt   time.Time `json:"last_run_at,omitempty"`
	LastStatus  string    `json:"last_status,omitempty"` // ok | no_change | error
	LastSummary string    `json:"last_summary,omitempty"`
}

// RunResult is returned by a job executor callback.
type RunResult struct {
	Status  string // ok | no_change | error
	Summary string
	Changed bool
}

// RunnerFunc executes a single scheduled Job.
type RunnerFunc func(ctx context.Context, job Job) (RunResult, error)

var mu sync.Mutex

func jobsFile() string {
	dir := filepath.Join(osport.Current().DataRoot(), "cron")
	_ = os.MkdirAll(dir, 0o755)
	return filepath.Join(dir, "jobs.json")
}

// List returns all saved cron jobs.
func List() ([]Job, error) {
	mu.Lock()
	defer mu.Unlock()
	return loadUnlocked()
}

func loadUnlocked() ([]Job, error) {
	raw, err := os.ReadFile(jobsFile())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var jobs []Job
	if err := json.Unmarshal(raw, &jobs); err != nil {
		return nil, err
	}
	return jobs, nil
}

func saveUnlocked(jobs []Job) error {
	raw, err := json.MarshalIndent(jobs, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(jobsFile(), raw, 0o644)
}

// Add validates the schedule, computes NextRunAt, and persists a new cron job.
func Add(j Job) (Job, error) {
	if strings.TrimSpace(j.Goal) == "" {
		return Job{}, fmt.Errorf("cron job requires a goal")
	}
	if strings.TrimSpace(j.Schedule) == "" {
		return Job{}, fmt.Errorf("cron job requires a schedule")
	}
	now := time.Now()
	next, err := NextRun(j.Schedule, now)
	if err != nil {
		return Job{}, err
	}
	if j.ID == "" {
		j.ID = fmt.Sprintf("cron_%d", now.UnixNano()%1000000000)
	}
	if j.Name == "" {
		j.Name = j.ID
	}
	if j.Browser == "" {
		j.Browser = "chrome"
	}
	j.Enabled = true
	j.CreatedAt = now.UTC()
	j.NextRunAt = next

	mu.Lock()
	defer mu.Unlock()
	jobs, err := loadUnlocked()
	if err != nil {
		return Job{}, err
	}
	jobs = append(jobs, j)
	if err := saveUnlocked(jobs); err != nil {
		return Job{}, err
	}
	return j, nil
}

// Remove deletes a job by ID or Name.
func Remove(idOrName string) (bool, error) {
	mu.Lock()
	defer mu.Unlock()
	jobs, err := loadUnlocked()
	if err != nil {
		return false, err
	}
	var out []Job
	removed := false
	for _, j := range jobs {
		if j.ID == idOrName || strings.EqualFold(j.Name, idOrName) {
			removed = true
			continue
		}
		out = append(out, j)
	}
	if !removed {
		return false, nil
	}
	return true, saveUnlocked(out)
}

// Find returns a job by ID or Name.
func Find(idOrName string) (Job, bool, error) {
	jobs, err := List()
	if err != nil {
		return Job{}, false, err
	}
	for _, j := range jobs {
		if j.ID == idOrName || strings.EqualFold(j.Name, idOrName) {
			return j, true, nil
		}
	}
	return Job{}, false, nil
}

// NextRun computes the next run time strictly after `after` for a 5-field cron
// expression (min hour dom month dow) or @hourly/@daily/@every <duration>.
func NextRun(expr string, after time.Time) (time.Time, error) {
	s := strings.TrimSpace(strings.ToLower(expr))
	switch s {
	case "@hourly":
		s = "0 * * * *"
	case "@daily", "@midnight":
		s = "0 0 * * *"
	case "@weekly":
		s = "0 0 * * 0"
	}
	if strings.HasPrefix(s, "@every ") {
		dStr := strings.TrimSpace(strings.TrimPrefix(s, "@every "))
		d, err := time.ParseDuration(dStr)
		if err != nil || d <= 0 {
			return time.Time{}, fmt.Errorf("invalid @every duration %q", dStr)
		}
		return after.Add(d), nil
	}

	fields := strings.Fields(s)
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("invalid cron expression %q (expected 5 fields or @hourly/@daily/@every)", expr)
	}
	mins, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return time.Time{}, fmt.Errorf("minute field %q: %w", fields[0], err)
	}
	hours, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return time.Time{}, fmt.Errorf("hour field %q: %w", fields[1], err)
	}
	doms, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-month field %q: %w", fields[2], err)
	}
	months, err := parseCronField(fields[3], 1, 12)
	if err != nil {
		return time.Time{}, fmt.Errorf("month field %q: %w", fields[3], err)
	}
	dows, err := parseCronField(fields[4], 0, 6)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-week field %q: %w", fields[4], err)
	}

	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.Add(366 * 24 * time.Hour)
	for !t.After(limit) {
		if months[int(t.Month())] && doms[t.Day()] && dows[int(t.Weekday())] && hours[t.Hour()] && mins[t.Minute()] {
			return t, nil
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}, fmt.Errorf("no matching run time within 1 year for %q", expr)
}

func parseCronField(spec string, minVal, maxVal int) (map[int]bool, error) {
	allowed := make(map[int]bool)
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("empty token")
		}
		step := 1
		if slash := strings.IndexByte(part, '/'); slash >= 0 {
			st, err := strconv.Atoi(part[slash+1:])
			if err != nil || st <= 0 {
				return nil, fmt.Errorf("invalid step in %q", part)
			}
			step = st
			part = part[:slash]
		}
		lo, hi := minVal, maxVal
		if part != "*" {
			if dash := strings.IndexByte(part, '-'); dash >= 0 {
				a, err1 := strconv.Atoi(part[:dash])
				b, err2 := strconv.Atoi(part[dash+1:])
				if err1 != nil || err2 != nil || a < minVal || b > maxVal || a > b {
					return nil, fmt.Errorf("invalid range %q", part)
				}
				lo, hi = a, b
			} else {
				v, err := strconv.Atoi(part)
				if err != nil || v < minVal || v > maxVal {
					return nil, fmt.Errorf("value %q out of range [%d,%d]", part, minVal, maxVal)
				}
				lo, hi = v, v
			}
		}
		for v := lo; v <= hi; v += step {
			allowed[v] = true
		}
	}
	return allowed, nil
}

// RunJob executes a single job, updates its persisted NextRunAt/LastRunAt/LastStatus,
// and dispatches a webhook notification if configured and applicable.
func RunJob(ctx context.Context, idOrName string, runner RunnerFunc) (RunResult, error) {
	job, ok, err := Find(idOrName)
	if err != nil {
		return RunResult{}, err
	}
	if !ok {
		return RunResult{}, fmt.Errorf("cron job %q not found", idOrName)
	}
	return executeAndRecord(ctx, job, runner)
}

// RunDue checks all enabled jobs whose NextRunAt <= now and runs them.
func RunDue(ctx context.Context, now time.Time, runner RunnerFunc) (int, error) {
	jobs, err := List()
	if err != nil {
		return 0, err
	}
	ran := 0
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		if j.NextRunAt.IsZero() || !j.NextRunAt.After(now) {
			_, _ = executeAndRecord(ctx, j, runner)
			ran++
		}
	}
	return ran, nil
}

func executeAndRecord(ctx context.Context, job Job, runner RunnerFunc) (RunResult, error) {
	res, err := runner(ctx, job)
	now := time.Now()
	if err != nil {
		res.Status = "error"
		if res.Summary == "" {
			res.Summary = err.Error()
		}
	} else if res.Status == "" {
		if res.Changed || !job.Quiet {
			res.Status = "ok"
		} else {
			res.Status = "no_change"
		}
	}

	next, _ := NextRun(job.Schedule, now)

	mu.Lock()
	jobs, lerr := loadUnlocked()
	if lerr == nil {
		for i := range jobs {
			if jobs[i].ID == job.ID {
				jobs[i].LastRunAt = now.UTC()
				jobs[i].LastStatus = res.Status
				jobs[i].LastSummary = res.Summary
				if !next.IsZero() {
					jobs[i].NextRunAt = next
				}
				break
			}
		}
		_ = saveUnlocked(jobs)
	}
	mu.Unlock()

	if job.WebhookURL != "" && (!job.Quiet || res.Changed || res.Status == "error") {
		_ = NotifyWebhook(ctx, job.WebhookURL, job, res)
	}
	return res, err
}

// NotifyWebhook sends a compact JSON notification (compatible with Slack/Discord/custom hooks).
func NotifyWebhook(ctx context.Context, webhookURL string, job Job, res RunResult) error {
	payload := map[string]any{
		"job_id":   job.ID,
		"job_name": job.Name,
		"status":   res.Status,
		"changed":  res.Changed,
		"summary":  res.Summary,
		"text":     fmt.Sprintf("[bxw cron %s] %s: %s", job.Name, res.Status, res.Summary),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Serve runs the background cron loop (and an optional HTTP health/trigger server
// if httpAddr != "", e.g. ":8080" for online hosting) until ctx is cancelled.
func Serve(ctx context.Context, httpAddr string, runner RunnerFunc) error {
	var srv *http.Server
	if strings.TrimSpace(httpAddr) != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		})
		mux.HandleFunc("/jobs", func(w http.ResponseWriter, r *http.Request) {
			jobs, err := List()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(jobs)
		})
		mux.HandleFunc("/run", func(w http.ResponseWriter, r *http.Request) {
			id := r.URL.Query().Get("id")
			if id == "" {
				http.Error(w, "missing ?id=", http.StatusBadRequest)
				return
			}
			res, err := RunJob(r.Context(), id, runner)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
			}
			_ = json.NewEncoder(w).Encode(res)
		})
		srv = &http.Server{Addr: httpAddr, Handler: mux}
		go func() {
			<-ctx.Done()
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
		}()
		go func() {
			_ = srv.ListenAndServe()
		}()
	}

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		_, _ = RunDue(ctx, time.Now(), runner)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
