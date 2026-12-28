// Package osport is the single seam between the OS-agnostic core and the host
// operating system. The core depends only on the Platform interface; a new OS
// is a new file implementing current(). The core never branches on GOOS.
//
// This is what keeps bxw mergeable upstream into bx: the agnostic packages stay
// identical across platforms, and OS differences live behind this port.
package osport

import (
	"io"
	"os"
	"os/exec"
)

// BrowserDef describes where a browser's executable and user-data directory
// live, using %ENV% placeholders that each platform expands.
type BrowserDef struct {
	Name    string
	Label   string
	Exes    []string // candidate executable paths, most-specific first
	DataDir string   // user-data directory ("User Data" on Chromium)
	Inspect string   // URL where user enables remote debugging
}

// StepItem represents a single step in the overlay's live progress checklist.
type StepItem struct {
	Label  string `json:"label"`
	Status string `json:"status"` // "pending", "active", "done", "error"
}

// TabSummary describes an open browser tab for the overlay's tab switcher.
type TabSummary struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// PromptResult represents a live progress update or final outcome from OnPrompt.
type PromptResult struct {
	Kind           string       `json:"kind"` // "working", "done", "cached", "needs_context", "guardrail", "error"
	Title          string       `json:"title"`
	Detail         string       `json:"detail"`
	ActiveTab      string       `json:"active_tab,omitempty"`
	ActiveURL      string       `json:"active_url,omitempty"`
	ToolEvent      string       `json:"tool_event,omitempty"`
	Origin         string       `json:"origin,omitempty"`
	BlockedCap     string       `json:"blocked_cap,omitempty"`
	BrowserVisible *bool        `json:"browser_visible,omitempty"`
	Steps          []StepItem   `json:"steps,omitempty"`
	Tabs           []TabSummary `json:"tabs,omitempty"`
}

// OverlayPrompt configures the non-blocking desktop overlay asking the user
// whether to bring a background browser window to the front, or submit a
// follow-up prompt directly from the command bar.
type OverlayPrompt struct {
	ProfileDir       string
	Browser          string // e.g. "Google Chrome"
	Title            string // short heading, e.g. "Chrome is ready in background"
	Subtitle         string // e.g. "Click Show to bring to top, or open from taskbar."
	Urgent           bool   // false = subtle accent (launch), true = amber accent (CAPTCHA / review)
	Origin           string
	BlockedCap       string
	Mode             string
	OnPrompt         func(prompt string, onProgress func(res PromptResult)) PromptResult
	OnCancel         func()
	OnSwitchTab      func(tabID string)
	OnSetMode        func(mode string) string
	OnSiteBadge      func(tabID string) string
	OnApproveOnce    func(origin, cap string)
	OnApproveSession func(origin, cap string)
	OnApproveAlways  func(origin, cap string)
	OnSaveProfile    func(jsonStr string) error
	OnGetProfile     func() string
	OnRequestPreview func() string
	OnListTabs       func() []TabSummary
	OnOpenURL        func(rawURL string)
	OnCloseTab       func(tabID string) error
	OnReset          func()
	OnListMacros     func() []string
	OnRunMacro       func(name string, onProgress func(res PromptResult)) PromptResult
	OnBatchCSV       func(name, content, goal string, onProgress func(res PromptResult)) PromptResult
	OnDevWatch       func() string
	OnAPIRequest     func(method, url, headers, body string) string
}

// Platform abstracts every host-specific operation bxw relies on.
type Platform interface {
	// LocalAppData is the per-user state root (%LOCALAPPDATA% on Windows).
	LocalAppData() string
	// ExpandEnv resolves this platform's env-var syntax in a path.
	ExpandEnv(string) string
	// Browsers is the platform's table of supported browsers.
	Browsers() []BrowserDef
	// ResolveExe returns the first usable executable for a browser, if installed.
	ResolveExe(BrowserDef) (string, bool)
	// LocalStatePath is the absolute path to a data dir's "Local State" file.
	LocalStatePath(dataDir string) string
	// Dir is the directory where bxw stores runtime sockets, locks, and ports.
	Dir() string
	// SocketPath is the daemon's per-browser IPC socket path.
	SocketPath(browser string) string
	// LockPath is the daemon's per-browser lock file path.
	LockPath(browser string) string
	// LogPath is the daemon's per-browser log file path.
	LogPath(browser string) string

	// DataRoot is the root storage directory (%LOCALAPPDATA%\bxw on Windows).
	DataRoot() string
	// ProfilesDir is where persistent isolated Chromium profiles live.
	ProfilesDir() string
	// ProfileDir is the persistent profile path for a specific browser.
	ProfileDir(browser string) string
	// RunDir is where runtime IPC sockets, locks, and port files live.
	RunDir() string
	// StateDir is where per-browser tab state and ref baselines are stored.
	StateDir(browser string) string
	// CacheDir is where content-addressed blobs (snapshots, html) are cached.
	CacheDir() string
	// ScreenshotsDir is where PNG screenshots are saved (e.g. OS Screenshots/bxw).
	ScreenshotsDir() string
	// LogsDir is where daemon logs are stored.
	LogsDir() string
	// HistoryDir is where per-browser audit navigation logs are appended.
	HistoryDir() string
	// ContextDir is where durable agent task/session context is stored.
	ContextDir() string
	// ConfigFile is the path to the optional configuration file.
	ConfigFile() string
	// PermissionsFile is the path to permissions.json.
	PermissionsFile() string

	// Lock acquires a blocking exclusive lock on path. The returned function
	// releases the lock when called.
	Lock(path string) (unlock func(), err error)
	// SpawnDetached starts a process in its own group, detached from any console.
	SpawnDetached(name string, args []string) (pid int, err error)
	// SpawnDaemon starts the daemon process in the background, detached,
	// returning the process and its stdout pipe for reading the startup handshake.
	SpawnDaemon(self, browser, logPath string) (*os.Process, io.ReadCloser, error)
	// ProcessRunning reports whether any running process has the given executable name.
	ProcessRunning(exeName string) bool
	// KillByProfileDir terminates every browser process whose command line
	// references the given --user-data-dir profile directory, and reports how
	// many were killed. It matches on the profile path (never the image name),
	// so it only ever touches bxw-managed instances — never the user's own
	// browser running a different profile. This is what makes launch→stop
	// cycles clean: on stop the daemon tears down the instance it launched, so
	// the next launch starts fresh instead of colliding with Chromium's
	// single-instance lock (which silently drops --remote-debugging-port).
	KillByProfileDir(profileDir string) (killed int, err error)

	// FocusProfileWindow finds the visible top-level browser window for profileDir
	// and brings it to the very top of the Z-order. Returns true if a window was found.
	FocusProfileWindow(profileDir string) bool
	// PromptWindowOverlay displays (or updates in-place) a non-blocking, no-activate
	// floating prompt in the bottom-right work area. Clicking Show calls FocusProfileWindow.
	// Safe no-op if the profile window is already in the foreground.
	PromptWindowOverlay(req OverlayPrompt)
	// DismissOverlay closes any active overlay prompt for profileDir.
	DismissOverlay(profileDir string)
	// SetOverlayActiveTab updates the active-tab label and URL shown in the overlay.
	SetOverlayActiveTab(profileDir, tabLabel, tabURL string)
	// SendProfileWindowToBack pushes the browser window behind the IDE without destroying it.
	SendProfileWindowToBack(profileDir string) bool
	// CaptureForeground returns an opaque handle to the window that currently has
	// focus, for later restoration via RestoreForeground. Returns 0 if unknown.
	CaptureForeground() uintptr
	// RestoreForeground re-asserts the given window (from CaptureForeground) as the
	// foreground window, so a background tab open never steals the user's focus.
	// No-op for a zero handle or where unsupported.
	RestoreForeground(handle uintptr)
	// TileProfileAndOverlay snaps the browser to the left 72% and overlay to the right 28%.
	TileProfileAndOverlay(profileDir string) bool
	// SetOverlayAlwaysOnTop toggles HWND_TOPMOST on the overlay window.
	SetOverlayAlwaysOnTop(profileDir string, onTop bool)
	// IsInteractiveDesktop reports whether the current process is running on an
	// interactive desktop (e.g. "Default" on Windows, always true on macOS/Linux).
	IsInteractiveDesktop() (desktopName string, ok bool)
	// CopyText copies s to the host clipboard (best-effort; no-op where unsupported).
	CopyText(s string) error
	// HideCmdWindow configures cmd so it does not flash a console window when run.
	HideCmdWindow(cmd *exec.Cmd)
}

// Current returns the platform adapter for this build's GOOS.
func Current() Platform { return current() }
