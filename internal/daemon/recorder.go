package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"bxw/internal/exit"
	"bxw/internal/osport"
)

// RecordedStep captures one deterministic browser action for X1 replay.
type RecordedStep struct {
	Op          string        `json:"op"`
	Selector    string        `json:"selector,omitempty"`
	Descriptor  RefDescriptor `json:"ref_descriptor,omitempty"`
	Value       string        `json:"value,omitempty"`
	Pairs       [][2]string   `json:"pairs,omitempty"`
	URL         string        `json:"url,omitempty"`
	ExpectedURL string        `json:"expected_url,omitempty"`
}

// RecordedFlow is the JSON-serializable flow artifact produced by `bxw record`.
type RecordedFlow struct {
	Name      string         `json:"name,omitempty"`
	StartURL  string         `json:"start_url,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	Steps     []RecordedStep `json:"steps"`
}

// ReplayResult summarizes a deterministic `bxw replay` run.
type ReplayResult struct {
	StepsExecuted int    `json:"steps_executed"`
	FinalURL      string `json:"final_url"`
	TabID         string `json:"tab_id"`
}

type recordSession struct {
	mu      sync.Mutex
	active  bool
	tabID   string
	outPath string
	flow    RecordedFlow
}

func (d *Daemon) startRecord(tabID, outPath string) (map[string]any, error) {
	if outPath == "" {
		return nil, exit.New(exit.Validation, "record requires --out <flow.json>")
	}
	sess, err := d.tabSession(tabID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	curURL, _ := sess.location(ctx)
	cancel()

	d.mu.Lock()
	if d.recorder == nil {
		d.recorder = &recordSession{}
	}
	d.mu.Unlock()

	d.recorder.mu.Lock()
	d.recorder.active = true
	d.recorder.tabID = sess.id
	d.recorder.outPath = outPath
	d.recorder.flow = RecordedFlow{
		Name:      filepath.Base(outPath),
		StartURL:  curURL,
		CreatedAt: time.Now().UTC(),
		Steps:     nil,
	}
	d.recorder.mu.Unlock()

	return map[string]any{
		"recording": true,
		"tab":       sess.id,
		"out":       outPath,
		"start_url": curURL,
	}, nil
}

func (d *Daemon) stopRecord() (map[string]any, error) {
	d.mu.Lock()
	rec := d.recorder
	d.mu.Unlock()
	if rec == nil {
		return nil, exit.New(exit.User, "no active recording")
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !rec.active {
		return nil, exit.New(exit.User, "no active recording")
	}
	rec.active = false

	if err := os.MkdirAll(filepath.Dir(rec.outPath), 0o755); err != nil {
		return nil, exit.New(exit.Internal, "mkdir flow dir: %v", err)
	}
	data, err := json.MarshalIndent(rec.flow, "", "  ")
	if err != nil {
		return nil, exit.New(exit.Internal, "marshal flow: %v", err)
	}
	tmp := rec.outPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return nil, exit.New(exit.Internal, "write flow: %v", err)
	}
	if err := os.Rename(tmp, rec.outPath); err != nil {
		return nil, exit.New(exit.Internal, "save flow: %v", err)
	}

	return map[string]any{
		"recording": false,
		"out":       rec.outPath,
		"steps":     len(rec.flow.Steps),
	}, nil
}

func (d *Daemon) snapshotRefDescriptor(tabID, el string) RefDescriptor {
	if !refPattern.MatchString(el) {
		return RefDescriptor{}
	}
	sess, err := d.tabSession(tabID)
	if err != nil {
		return RefDescriptor{}
	}
	sess.mu.Lock()
	desc := sess.refDescs[el]
	sess.mu.Unlock()
	return desc
}

func (d *Daemon) recordStep(tabID string, step RecordedStep) {
	d.mu.Lock()
	rec := d.recorder
	d.mu.Unlock()
	if rec == nil {
		return
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !rec.active || (rec.tabID != "" && tabID != "" && rec.tabID != tabID) {
		return
	}
	rec.flow.Steps = append(rec.flow.Steps, step)
}

func (d *Daemon) replayFlow(tabID string, flow RecordedFlow) (ReplayResult, error) {
	if len(flow.Steps) == 0 {
		return ReplayResult{}, exit.New(exit.Validation, "flow has 0 steps")
	}

	if tabID == "" {
		if flow.StartURL != "" {
			tab, err := d.open("", flow.StartURL, 15*time.Second)
			if err != nil {
				return ReplayResult{}, err
			}
			tabID = tab.ID
		} else {
			sess, err := d.tabSession("")
			if err != nil {
				return ReplayResult{}, err
			}
			tabID = sess.id
		}
	} else if flow.StartURL != "" {
		if _, err := d.gotoURL(tabID, flow.StartURL, 15*time.Second); err != nil {
			return ReplayResult{}, exit.New(exit.Upstream, "replay start_url %q: %v", flow.StartURL, err)
		}
	}
	_, _ = d.wait(tabID, waitCond{Load: true}, 10*time.Second)

	for i, step := range flow.Steps {
		targetEl := step.Selector
		if step.Descriptor.Role != "" || step.Descriptor.Name != "" {
			snap, err := d.snapshot(tabID, true, "", "", 0, 10*time.Second)
			if err != nil {
				return ReplayResult{}, exit.New(exit.Upstream, "replay step %d (%s) snapshot: %v", i, step.Op, err)
			}
			if ref, ok := findRefByDescriptor(snap.Nodes, step.Descriptor); ok {
				targetEl = ref
			} else if step.Descriptor.Name != "" {
				// P8-2 fallback: try :has-text(...) when descriptor ref isn't matched
				targetEl = fmtHasTextSelector(step.Descriptor.Name)
			} else if targetEl == "" || refPattern.MatchString(targetEl) {
				return ReplayResult{}, exit.New(exit.User, "replay step %d (%s): element descriptor {role:%q name:%q} not found on %s", i, step.Op, step.Descriptor.Role, step.Descriptor.Name, snap.URL)
			}
		}

		var err error
		switch step.Op {
		case "goto":
			_, err = d.gotoURL(tabID, step.URL, 15*time.Second)
			if err == nil {
				_, _ = d.wait(tabID, waitCond{Load: true}, 10*time.Second)
			}
		case "click":
			_, err = d.click(tabID, targetEl, false, true, 10*time.Second)
		case "fill":
			pairs := step.Pairs
			if len(pairs) == 0 && targetEl != "" {
				pairs = [][2]string{{targetEl, step.Value}}
			} else if len(pairs) > 0 && targetEl != "" {
				pairs = append([][2]string(nil), pairs...)
				pairs[0][0] = targetEl
			}
			_, err = d.fill(tabID, pairs, true, 10*time.Second)
		case "type":
			_, err = d.typeText(tabID, step.Value, "", 10*time.Second)
		case "key":
			_, err = d.key(tabID, step.Value, 10*time.Second)
		default:
			return ReplayResult{}, exit.New(exit.Validation, "replay step %d: unsupported op %q", i, step.Op)
		}
		if err != nil {
			return ReplayResult{}, exit.New(exit.User, "replay step %d (%s) failed: %v", i, step.Op, err)
		}

		if step.ExpectedURL != "" {
			sess, serr := d.tabSession(tabID)
			if serr != nil {
				return ReplayResult{}, exit.New(exit.Upstream, "replay step %d verify url: %v", i, serr)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			curURL, _ := sess.location(ctx)
			cancel()
			if curURL != step.ExpectedURL {
				return ReplayResult{}, exit.New(exit.User, "replay step %d (%s): expected url %q, got %q", i, step.Op, step.ExpectedURL, curURL)
			}
		}
	}

	finalURL := ""
	if sess, err := d.tabSession(tabID); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		finalURL, _ = sess.location(ctx)
		cancel()
	}
	return ReplayResult{
		StepsExecuted: len(flow.Steps),
		FinalURL:      finalURL,
		TabID:         tabID,
	}, nil
}

func loadRecordedFlow(path string) (RecordedFlow, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return RecordedFlow{}, exit.New(exit.User, "read flow %s: %v", path, err)
	}
	var flow RecordedFlow
	if err := json.Unmarshal(raw, &flow); err != nil {
		return RecordedFlow{}, exit.New(exit.Validation, "parse flow %s: %v", path, err)
	}
	return flow, nil
}

var safeMacroRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func fmtHasTextSelector(name string) string {
	b, _ := json.Marshal(name)
	return ":has-text(" + string(b) + ")"
}

// MacroDir returns <DataRoot>/macros, creating it if needed.
func MacroDir() string {
	d := filepath.Join(osport.Current().DataRoot(), "macros")
	_ = os.MkdirAll(d, 0o755)
	return d
}

// MacroPath returns the file path for a named saved macro.
func MacroPath(name string) string {
	clean := safeMacroRe.ReplaceAllString(strings.TrimSpace(name), "_")
	if clean == "" {
		clean = "default"
	}
	return filepath.Join(MacroDir(), clean+".json")
}

// SaveMacro persists flow as a named macro under <DataRoot>/macros/<name>.json.
func SaveMacro(name string, flow RecordedFlow) (string, error) {
	flow.Name = name
	if flow.CreatedAt.IsZero() {
		flow.CreatedAt = time.Now().UTC()
	}
	p := MacroPath(name)
	data, err := json.MarshalIndent(flow, "", "  ")
	if err != nil {
		return "", err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		return "", err
	}
	return p, nil
}

// LoadMacro reads a saved macro by name.
func LoadMacro(name string) (RecordedFlow, error) {
	return loadRecordedFlow(MacroPath(name))
}

// ListMacros returns sorted names of all saved macros.
func ListMacros() ([]string, error) {
	entries, err := os.ReadDir(MacroDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, strings.TrimSuffix(e.Name(), ".json"))
		}
	}
	sort.Strings(names)
	return names, nil
}

// SubstituteMacroVars replaces {{var}} placeholders across a RecordedFlow copy.
func SubstituteMacroVars(flow RecordedFlow, vars map[string]string) RecordedFlow {
	if len(vars) == 0 {
		return flow
	}
	rep := func(s string) string {
		for k, v := range vars {
			s = strings.ReplaceAll(s, "{{"+k+"}}", v)
		}
		return s
	}
	out := flow
	out.StartURL = rep(flow.StartURL)
	out.Steps = make([]RecordedStep, len(flow.Steps))
	for i, st := range flow.Steps {
		nst := st
		nst.Selector = rep(st.Selector)
		nst.Value = rep(st.Value)
		nst.URL = rep(st.URL)
		nst.ExpectedURL = rep(st.ExpectedURL)
		nst.Descriptor.Name = rep(st.Descriptor.Name)
		if len(st.Pairs) > 0 {
			nst.Pairs = make([][2]string, len(st.Pairs))
			for j, p := range st.Pairs {
				nst.Pairs[j] = [2]string{rep(p[0]), rep(p[1])}
			}
		}
		out.Steps[i] = nst
	}
	return out
}
