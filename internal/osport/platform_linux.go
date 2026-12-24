//go:build linux

package osport

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type linuxPlatform struct{}

func current() Platform { return linuxPlatform{} }

func (linuxPlatform) LocalAppData() string {
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return xdg
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

func (linuxPlatform) ExpandEnv(s string) string { return os.ExpandEnv(s) }

func (linuxPlatform) Browsers() []BrowserDef {
	home, _ := os.UserHomeDir()
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home, ".config")
	}
	return []BrowserDef{
		{
			Name:    "chrome",
			Label:   "Google Chrome",
			Exes:    []string{"google-chrome", "google-chrome-stable"},
			DataDir: filepath.Join(cfg, "google-chrome"),
			Inspect: "chrome://inspect/#remote-debugging",
		},
		{
			Name:    "chromium",
			Label:   "Chromium",
			Exes:    []string{"chromium", "chromium-browser"},
			DataDir: filepath.Join(cfg, "chromium"),
			Inspect: "chrome://inspect/#remote-debugging",
		},
		{
			Name:    "brave",
			Label:   "Brave",
			Exes:    []string{"brave-browser", "brave"},
			DataDir: filepath.Join(cfg, "BraveSoftware", "Brave-Browser"),
			Inspect: "brave://inspect/#remote-debugging",
		},
		{
			Name:    "edge",
			Label:   "Microsoft Edge",
			Exes:    []string{"microsoft-edge", "microsoft-edge-stable"},
			DataDir: filepath.Join(cfg, "microsoft-edge"),
			Inspect: "edge://inspect/#remote-debugging",
		},
		{
			Name:    "vivaldi",
			Label:   "Vivaldi",
			Exes:    []string{"vivaldi", "vivaldi-stable"},
			DataDir: filepath.Join(cfg, "vivaldi"),
			Inspect: "vivaldi://inspect/#remote-debugging",
		},
	}
}

func (p linuxPlatform) ResolveExe(def BrowserDef) (string, bool) {
	for _, cand := range def.Exes {
		expanded := p.ExpandEnv(cand)
		if filepath.IsAbs(expanded) {
			if info, err := os.Stat(expanded); err == nil && !info.IsDir() {
				return expanded, true
			}
			continue
		}
		if lp, err := exec.LookPath(expanded); err == nil {
			return lp, true
		}
	}
	return "", false
}

func (linuxPlatform) LocalStatePath(dataDir string) string {
	return filepath.Join(dataDir, "Local State")
}

func (p linuxPlatform) DataRoot() string {
	d := filepath.Join(p.LocalAppData(), "bxw")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) RunDir() string {
	d := filepath.Join(p.DataRoot(), "run")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) ProfilesDir() string {
	d := filepath.Join(p.DataRoot(), "profiles")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) ProfileDir(browser string) string {
	d := filepath.Join(p.ProfilesDir(), browser)
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) StateDir(browser string) string {
	d := filepath.Join(p.DataRoot(), "state", browser)
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) CacheDir() string {
	d := filepath.Join(p.DataRoot(), "cache")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) ScreenshotsDir() string {
	d := filepath.Join(p.DataRoot(), "screenshots")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		d = filepath.Join(home, "Pictures", "Screenshots", "bxw")
	}
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) LogsDir() string {
	d := filepath.Join(p.DataRoot(), "logs")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) HistoryDir() string {
	d := filepath.Join(p.DataRoot(), "history")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) ContextDir() string {
	d := filepath.Join(p.DataRoot(), "context")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (p linuxPlatform) ConfigFile() string {
	return filepath.Join(p.DataRoot(), "config.toml")
}

func (p linuxPlatform) PermissionsFile() string {
	return filepath.Join(p.DataRoot(), "permissions.json")
}

func (p linuxPlatform) Dir() string                { return p.RunDir() }
func (p linuxPlatform) SocketPath(b string) string { return filepath.Join(p.RunDir(), b+".sock") }
func (p linuxPlatform) LockPath(b string) string   { return filepath.Join(p.RunDir(), b+".lock") }
func (p linuxPlatform) LogPath(b string) string    { return filepath.Join(p.LogsDir(), b+".log") }

func (linuxPlatform) Lock(path string) (func(), error) {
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

func (linuxPlatform) SpawnDaemon(self, browser, logPath string) (*os.Process, io.ReadCloser, error) {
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

func (linuxPlatform) SpawnDetached(name string, args []string) (int, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func (linuxPlatform) ProcessRunning(exeName string) bool {
	out, err := exec.Command("pgrep", "-x", exeName).Output()
	return err == nil && len(strings.TrimSpace(string(out))) > 0
}

func (linuxPlatform) KillByProfileDir(profileDir string) (int, error) {
	if strings.TrimSpace(profileDir) == "" {
		return 0, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	needle := strings.ToLower(profileDir)
	killed := 0
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "cmdline"))
		if err != nil {
			continue
		}
		cl := strings.ToLower(strings.ReplaceAll(string(raw), "\x00", " "))
		if strings.Contains(cl, needle) {
			if syscall.Kill(pid, syscall.SIGTERM) == nil {
				killed++
			}
		}
	}
	return killed, nil
}

func (linuxPlatform) FocusProfileWindow(profileDir string) bool {
	if strings.TrimSpace(profileDir) == "" {
		return false
	}
	if _, err := exec.LookPath("wmctrl"); err == nil {
		if exec.Command("wmctrl", "-a", "Chrome").Run() == nil {
			return true
		}
	}
	if _, err := exec.LookPath("xdotool"); err == nil {
		out, err := exec.Command("xdotool", "search", "--onlyvisible", "--class", "chrome").Output()
		if err == nil {
			for _, id := range strings.Fields(string(out)) {
				if exec.Command("xdotool", "windowactivate", id).Run() == nil {
					return true
				}
			}
		}
	}
	return false
}

func (linuxPlatform) PromptWindowOverlay(req OverlayPrompt) {
	if strings.TrimSpace(req.Title) == "" {
		return
	}
	if _, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command("notify-send", req.Title, req.Subtitle).Start()
	}
}

func (linuxPlatform) DismissOverlay(profileDir string)                        {}
func (linuxPlatform) SetOverlayActiveTab(profileDir, tabLabel, tabURL string) {}
func (linuxPlatform) SendProfileWindowToBack(profileDir string) bool          { return false }
func (linuxPlatform) CaptureForeground() uintptr                              { return 0 }
func (linuxPlatform) RestoreForeground(handle uintptr)                        {}
func (linuxPlatform) TileProfileAndOverlay(profileDir string) bool            { return false }
func (linuxPlatform) SetOverlayAlwaysOnTop(profileDir string, onTop bool)     {}

func (linuxPlatform) IsInteractiveDesktop() (string, bool) { return "", true }
func (linuxPlatform) CopyText(s string) error              { return nil }
func (linuxPlatform) HideCmdWindow(cmd *exec.Cmd)          {}
