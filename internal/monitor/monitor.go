// Package monitor provides change-only state persistence and diffing for
// recurring browser monitoring and scheduled cron workflows.
package monitor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"bxw/internal/osport"
)

// Item represents one tracked entry (job, application, listing, etc.).
type Item struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
	URL    string `json:"url,omitempty"`
}

// ChangedItem records an item whose Status or Title changed since the last run.
type ChangedItem struct {
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	OldStatus string `json:"old_status,omitempty"`
	NewStatus string `json:"new_status,omitempty"`
	URL       string `json:"url,omitempty"`
}

// State is the persisted snapshot for a named monitor.
type State struct {
	Name      string          `json:"name"`
	UpdatedAt time.Time       `json:"updated_at"`
	Items     map[string]Item `json:"items"`
}

// DiffResult summarizes what changed compared to the previous saved state.
type DiffResult struct {
	Name       string        `json:"name"`
	FirstRun   bool          `json:"first_run,omitempty"`
	TotalSeen  int           `json:"total_seen"`
	Added      []Item        `json:"added,omitempty"`
	Changed    []ChangedItem `json:"changed,omitempty"`
	Removed    []string      `json:"removed,omitempty"`
	HasChanges bool          `json:"has_changes"`
	Summary    string        `json:"summary"`
}

var safeNameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// Dir returns <DataRoot>/monitors, creating it if needed.
func Dir() string {
	d := filepath.Join(osport.Current().DataRoot(), "monitors")
	_ = os.MkdirAll(d, 0o755)
	return d
}

// Path returns the state file path for a named monitor.
func Path(name string) string {
	clean := safeNameRe.ReplaceAllString(strings.TrimSpace(name), "_")
	if clean == "" {
		clean = "default"
	}
	return filepath.Join(Dir(), clean+".json")
}

// Load reads the persisted state for name (or returns an empty state if new).
func Load(name string) (State, bool, error) {
	p := Path(name)
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return State{Name: name, Items: map[string]Item{}}, false, nil
		}
		return State{}, false, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, false, err
	}
	if st.Items == nil {
		st.Items = map[string]Item{}
	}
	return st, true, nil
}

// DiffAndSave compares current items against the last-saved state for name,
// persists the updated state, and returns a DiffResult.
// When nothing was added or changed (excluding initial baseline? No: first run
// marks all items as Added so initial/cron runs can act on unseen items),
// HasChanges is false and Summary is "NO_CHANGE".
func DiffAndSave(name string, current []Item) (DiffResult, error) {
	prev, existed, err := Load(name)
	if err != nil {
		return DiffResult{}, err
	}

	nextMap := make(map[string]Item, len(current))
	res := DiffResult{
		Name:      name,
		FirstRun:  !existed,
		TotalSeen: len(current),
	}

	for _, it := range current {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = strings.TrimSpace(it.URL)
		}
		if id == "" {
			id = strings.TrimSpace(it.Title)
		}
		if id == "" {
			continue
		}
		it.ID = id
		nextMap[id] = it

		old, ok := prev.Items[id]
		if !ok {
			res.Added = append(res.Added, it)
			continue
		}
		if old.Status != it.Status || (it.Title != "" && old.Title != it.Title) {
			res.Changed = append(res.Changed, ChangedItem{
				ID:        id,
				Title:     it.Title,
				OldStatus: old.Status,
				NewStatus: it.Status,
				URL:       it.URL,
			})
		}
	}

	for id := range prev.Items {
		if _, ok := nextMap[id]; !ok {
			res.Removed = append(res.Removed, id)
		}
	}

	res.HasChanges = len(res.Added) > 0 || len(res.Changed) > 0
	if !res.HasChanges {
		res.Summary = "NO_CHANGE"
	} else {
		res.Summary = fmt.Sprintf("%d added, %d changed, %d removed", len(res.Added), len(res.Changed), len(res.Removed))
	}

	nextState := State{
		Name:      name,
		UpdatedAt: time.Now().UTC(),
		Items:     nextMap,
	}
	encoded, err := json.MarshalIndent(nextState, "", "  ")
	if err != nil {
		return DiffResult{}, err
	}
	if err := os.WriteFile(Path(name), encoded, 0o644); err != nil {
		return DiffResult{}, err
	}
	return res, nil
}

// List returns all saved monitor states in Dir().
func List() ([]State, error) {
	entries, err := os.ReadDir(Dir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []State
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		if st, ok, err := Load(name); err == nil && ok {
			out = append(out, st)
		}
	}
	return out, nil
}

// Reset removes the persisted state for name.
func Reset(name string) error {
	err := os.Remove(Path(name))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// DiskUsage returns total bytes and monitor file count in Dir().
func DiskUsage() (int64, int, error) {
	entries, err := os.ReadDir(Dir())
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	var total int64
	var count int
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if info, err := e.Info(); err == nil {
			total += info.Size()
			count++
		}
	}
	return total, count, nil
}
