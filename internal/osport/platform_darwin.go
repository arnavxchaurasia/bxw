//go:build darwin

package osport

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type darwinPlatform struct{}

func current() Platform { return darwinPlatform{} }

func (darwinPlatform) LocalAppData() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support")
}

func (darwinPlatform) ExpandEnv(s string) string { return os.ExpandEnv(s) }

func (darwinPlatform) Browsers() []BrowserDef {
	return []BrowserDef{
		{
			Name:    "chrome",
			Label:   "Google Chrome",
			Exes:    []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
			DataDir: filepath.Join(darwinPlatform{}.LocalAppData(), "Google", "Chrome"),
			Inspect: "chrome://inspect/#remote-debugging",
		},
		{
			Name:    "brave",
			Label:   "Brave",
			Exes:    []string{"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
			DataDir: filepath.Join(darwinPlatform{}.LocalAppData(), "BraveSoftware", "Brave-Browser"),
			Inspect: "brave://inspect/#remote-debugging",
		},
		{
			Name:    "edge",
			Label:   "Microsoft Edge",
			Exes:    []string{"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
			DataDir: filepath.Join(darwinPlatform{}.LocalAppData(), "Microsoft Edge"),
			Inspect: "edge://inspect/#remote-debugging",
		},
		{
			Name:    "vivaldi",
			Label:   "Vivaldi",
			Exes:    []string{"/Applications/Vivaldi.app/Contents/MacOS/Vivaldi"},
			DataDir: filepath.Join(darwinPlatform{}.LocalAppData(), "Vivaldi"),
			Inspect: "vivaldi://inspect/#remote-debugging",
		},
		{
			Name:    "chromium",
			Label:   "Chromium",
			Exes:    []string{"/Applications/Chromium.app/Contents/MacOS/Chromium"},
			DataDir: filepath.Join(darwinPlatform{}.LocalAppData(), "Chromium"),
			Inspect: "chrome://inspect/#remote-debugging",
		},
	}
}

func (p darwinPlatform) ResolveExe(def BrowserDef) (string, bool) {
	for _, cand := range def.Exes {
		expanded := p.ExpandEnv(cand)
		if info, err := os.Stat(expanded); err == nil && !info.IsDir() {
			return expanded, true
		}
	}
	return "", false
}

func (darwinPlatform) LocalStatePath(dataDir string) string {
	return filepath.Join(dataDir, "Local State")
}

func (p darwinPlatform) DataRoot() string {
	d := filepath.Join(p.LocalAppData(), "bxw")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) RunDir() string {
	d := filepath.Join(p.DataRoot(), "run")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) ProfilesDir() string {
	d := filepath.Join(p.DataRoot(), "profiles")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) ProfileDir(browser string) string {
	d := filepath.Join(p.ProfilesDir(), browser)
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) StateDir(browser string) string {
	d := filepath.Join(p.DataRoot(), "state", browser)
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) CacheDir() string {
	d := filepath.Join(p.DataRoot(), "cache")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) ScreenshotsDir() string {
	d := filepath.Join(p.DataRoot(), "screenshots")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		d = filepath.Join(home, "Pictures", "Screenshots", "bxw")
	}
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) LogsDir() string {
	d := filepath.Join(p.DataRoot(), "logs")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) HistoryDir() string {
	d := filepath.Join(p.DataRoot(), "history")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) ContextDir() string {
	d := filepath.Join(p.DataRoot(), "context")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p darwinPlatform) ConfigFile() string {
	return filepath.Join(p.DataRoot(), "config.toml")
}

func (p darwinPlatform) PermissionsFile() string {
	return filepath.Join(p.DataRoot(), "permissions.json")
}

func (p darwinPlatform) Dir() string                { return p.RunDir() }
func (p darwinPlatform) SocketPath(b string) string { return filepath.Join(p.RunDir(), b+".sock") }
func (p darwinPlatform) LockPath(b string) string   { return filepath.Join(p.RunDir(), b+".lock") }
func (p darwinPlatform) LogPath(b string) string    { return filepath.Join(p.LogsDir(), b+".log") }

func (darwinPlatform) Lock(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func (darwinPlatform) SpawnDaemon(self, browser, logPath string) (*os.Process, io.ReadCloser, error) {
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(self, "__daemon", "--browser", browser)
	cmd.Stderr = logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logf.Close()
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return nil, nil, err
	}
	logf.Close()
	return cmd.Process, stdout, nil
}

func (darwinPlatform) SpawnDetached(name string, args []string) (int, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func (darwinPlatform) ProcessRunning(exeName string) bool {
	out, err := exec.Command("pgrep", "-x", exeName).Output()
	return err == nil && len(strings.TrimSpace(string(out))) > 0
}

func (darwinPlatform) KillByProfileDir(profileDir string) (int, error) {
	if strings.TrimSpace(profileDir) == "" {
		return 0, nil
	}
	out, err := exec.Command("ps", "-eo", "pid,args").Output()
	if err != nil {
		return 0, err
	}
	needle := strings.ToLower(profileDir)
	killed := 0
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		if strings.Contains(strings.ToLower(line), needle) {
			if syscall.Kill(pid, syscall.SIGTERM) == nil {
				killed++
			}
		}
	}
	return killed, nil
}

func (darwinPlatform) FocusProfileWindow(profileDir string) bool {
	if strings.TrimSpace(profileDir) == "" {
		return false
	}
	script := fmt.Sprintf(`tell application "System Events" to set frontmost of (first process whose unix id is (do shell script "pgrep -f %q | head -n1")) to true`, profileDir)
	return exec.Command("osascript", "-e", script).Run() == nil
}

func (darwinPlatform) PromptWindowOverlay(req OverlayPrompt) {
	if strings.TrimSpace(req.Title) == "" {
		return
	}
	script := fmt.Sprintf(`display notification %q with title %q`, req.Subtitle, req.Title)
	_ = exec.Command("osascript", "-e", script).Start()
}

func (darwinPlatform) DismissOverlay(profileDir string)                        {}
func (darwinPlatform) SetOverlayActiveTab(profileDir, tabLabel, tabURL string) {}
func (darwinPlatform) SendProfileWindowToBack(profileDir string) bool          { return false }
func (darwinPlatform) CaptureForeground() uintptr                              { return 0 }
func (darwinPlatform) RestoreForeground(handle uintptr)                        {}
func (darwinPlatform) TileProfileAndOverlay(profileDir string) bool            { return false }
func (darwinPlatform) SetOverlayAlwaysOnTop(profileDir string, onTop bool)     {}

func (darwinPlatform) IsInteractiveDesktop() (string, bool) { return "", true }
func (darwinPlatform) CopyText(s string) error              { return nil }
func (darwinPlatform) HideCmdWindow(cmd *exec.Cmd)          {}
