// Package orchestrator implements bxw's 4-layer agent runtime:
// Planner -> Parallel Worker Dispatcher -> Anti-Hallucination Verifier -> Guardrails & UI.
package orchestrator

import "context"

// WorkerType identifies the specialized worker role for a subtask.
type WorkerType string

const (
	WorkerAuthGate   WorkerType = "auth_gate"
	WorkerNavigator  WorkerType = "navigator"
	WorkerExtractor  WorkerType = "extractor"
	WorkerFormFiller WorkerType = "form_filler"
)

// Subtask represents a single decomposed step in a Plan.
type Subtask struct {
	ID            string     `json:"id"`
	Title         string     `json:"title"`
	Worker        WorkerType `json:"worker"`
	ParallelGroup int        `json:"parallel_group"` // subtasks sharing a group > 0 run in parallel
	Goal          string     `json:"goal"`           // narrow, concrete instruction for this worker
	DoneCriteria  string     `json:"done_criteria"`  // verifiable URL/DOM condition
}

// Plan is the structured output of Layer 1 (Planner).
type Plan struct {
	NeedsLoginSite string    `json:"needs_login_site,omitempty"`
	NeedsContext   string    `json:"needs_context,omitempty"` // ask user upfront if critical preference is missing
	Steps          []Subtask `json:"steps"`
}

// NeedsContextPrompt is the structured clarification payload (§2.4).
type NeedsContextPrompt struct {
	Question string   `json:"question"`
	Field    string   `json:"field,omitempty"`
	Options  []string `json:"options,omitempty"`
	Why      string   `json:"why,omitempty"`
}

// SubAgentBrief is passed from Layer 0 (Lead) to a Layer 1 isolated item sub-agent (§8).
type SubAgentBrief struct {
	ItemID   string `json:"item_id"`
	URL      string `json:"url"`
	Goal     string `json:"goal"`
	Domain   string `json:"domain,omitempty"`
	AutoMode bool   `json:"auto_mode,omitempty"`
}

// ItemResult is the compact structured summary returned by a Layer 1 sub-agent (§8).
type ItemResult struct {
	ItemID   string `json:"item_id"`
	URL      string `json:"url"`
	Status   string `json:"status"` // applied | ready_for_review | blocked | needs_context | failed | done
	Question string `json:"question,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Summary  string `json:"summary,omitempty"`
}

// PausedExecution captures an in-progress plan paused at a wave (e.g. auth_gate
// login wall or NEEDS_CONTEXT) so a user's reply resumes from that exact step.
type PausedExecution struct {
	UserGoal       string
	Plan           Plan
	NextWave       int
	StepState      []string // "pending", "active", "done", "error"
	ContextReplies []string
	AutoMode       bool
	MaxSteps       int
}

// LiveBrowserState summarizes the currently open tabs and active tab URL/title.
type LiveBrowserState struct {
	ActiveURL   string
	ActiveTitle string
	OpenURLs    []string
	Summary     string
}

// Hooks provides host-agnostic callbacks to run agy CLI commands and query
// live browser state without creating a package cycle with internal/daemon.
type Hooks struct {
	AgyPath       string
	HideCmdWindow func(cmd any)
	LiveState     func(ctx context.Context) LiveBrowserState
	AssertCheck   func(ctx context.Context, criteria string) (bool, string)
	RunPlanner    func(ctx context.Context, prompt string) (string, error)
	RunWorker     func(ctx context.Context, sub Subtask, prompt string) (output string, err error)
	RunCritic     func(ctx context.Context, prompt string) (string, error)
	RunSubAgent   func(ctx context.Context, brief SubAgentBrief) (ItemResult, error)
}
