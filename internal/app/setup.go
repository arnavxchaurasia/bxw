package app

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"

	"bxw/internal/browser"
	"bxw/internal/daemon"
	"bxw/internal/exit"
	"bxw/internal/monitor"
	"bxw/internal/osport"
)

func runSetup(args []string) error {
	revert := false
	var browserName string

	for _, a := range args {
		switch a {
		case "--revert":
			revert = true
		default:
			if !strings.HasPrefix(a, "-") && browserName == "" {
				browserName = a
			}
		}
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}
	b, ok := browser.Find(name)
	if !ok {
		return exit.New(exit.NotFound, "browser %q not found", name)
	}

	if revert {
		if err := b.SetDebugging(false); err != nil {
			return err
		}
		fmt.Printf("reverted: remote debugging disabled for %s\n", b.Label)
		return nil
	}

	if b.Running() {
		return exit.New(exit.User, "quit %s first: it rewrites its settings on exit", b.Label)
	}

	if err := b.SetDebugging(true); err != nil {
		return err
	}

	fmt.Printf("✓ enabled remote debugging for %s in Local State\n", b.Label)
	fmt.Printf("\nNext steps:\n")
	fmt.Printf("  1. Launch %s normally\n", b.Label)
	fmt.Printf("  2. When an agent first attaches via bxw, %s will ask to 'Allow remote debugging'\n", b.Label)
	fmt.Printf("  3. Click 'Allow' — the bxw background daemon maintains the connection so you only click once\n")
	fmt.Printf("  (To revert at any time: bxw setup %s --revert)\n", b.Name)
	return nil
}

type doctorCheck struct {
	Name   string
	OK     bool
	Detail string
}

func runDoctor() error {
	out, err := inspectDoctor("")
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}

func inspectDoctor(browserFilter string) (string, error) {
	var buf strings.Builder
	buf.WriteString("bxw doctor — " + Version + "\n")
	bs := browser.Installed()
	if len(bs) == 0 {
		return "", exit.New(exit.NotFound, "no supported Chromium browser found on this machine")
	}

	w := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "STATUS\tCHECK\tDETAIL")

	for _, b := range bs {
		if browserFilter != "" && b.Name != browserFilter {
			continue
		}
		// 1. Installed
		fmt.Fprintf(w, "ok\t%s installed\t%s\n", b.Label, b.Exe)

		// 2. Profiles
		ps, err := browser.Profiles(b)
		if err != nil {
			fmt.Fprintf(w, "WARN\t%s profiles\tunreadable: %v\n", b.Label, err)
		} else {
			fmt.Fprintf(w, "ok\t%s profiles\t%d profile(s)\n", b.Label, len(ps))
		}

		// 3. Running
		running := "not running"
		if b.Running() {
			running = "running"
		}
		fmt.Fprintf(w, "info\t%s process\t%s\n", b.Label, running)

		// 4. Remote debugging pref
		on, err := b.DebuggingEnabled()
		if err != nil || !on {
			fmt.Fprintf(w, "info\t%s real debugging\toff (enable with: bxw setup %s or use: bxw launch %s)\n", b.Label, b.Name, b.Name)
		} else {
			fmt.Fprintf(w, "ok\t%s real debugging\ton (Local State pref set)\n", b.Label)
		}

		// 5. Active CDP connection / DevToolsActivePort
		ws, err := b.WSURL()
		if err == nil {
			fmt.Fprintf(w, "ok\t%s CDP reachability\tactive (%s)\n", b.Label, ws)
		} else {
			fmt.Fprintf(w, "info\t%s CDP reachability\tinactive\n", b.Label)
		}

		// 6. Daemon
		daemonStatus := "stopped"
		if daemon.Running(b.Name) {
			daemonStatus = "running (connected)"
		}
		fmt.Fprintf(w, "info\t%s daemon\t%s\n", b.Label, daemonStatus)

		// 7. Stale DevToolsActivePort / locked profile check
		profDir := osport.Current().ProfileDir(b.Name)
		if _, err := os.Stat(filepath.Join(profDir, "DevToolsActivePort")); err == nil && !daemon.Running(b.Name) && !b.Running() {
			fmt.Fprintf(w, "WARN\t%s DevToolsActivePort\tstale port file in %s\n", b.Label, profDir)
		}
		if _, err := os.Stat(filepath.Join(profDir, "SingletonLock")); err == nil && !b.Running() {
			fmt.Fprintf(w, "WARN\t%s profile lock\tstale SingletonLock in %s\n", b.Label, profDir)
		}
	}

	// permissions.json validity
	permPath := osport.Current().PermissionsFile()
	if raw, err := os.ReadFile(permPath); err == nil {
		var tmp any
		if jErr := json.Unmarshal(raw, &tmp); jErr != nil {
			fmt.Fprintf(w, "WARN\tpermissions.json\tinvalid JSON in %s: %v\n", permPath, jErr)
		} else {
			fmt.Fprintf(w, "ok\tpermissions.json\tvalid (%s)\n", permPath)
		}
	} else if os.IsNotExist(err) {
		fmt.Fprintf(w, "info\tpermissions.json\tnot created yet\n")
	}

	// monitor disk usage
	if mBytes, mCount, err := monitor.DiskUsage(); err == nil {
		fmt.Fprintf(w, "info\tmonitor storage\t%d monitor(s), %d bytes\n", mCount, mBytes)
	}

	if runtime.GOOS == "windows" {
		wv2OK := false
		for _, regPath := range []string{
			`HKLM\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
			`HKCU\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
		} {
			if exec.Command("reg", "query", regPath).Run() == nil {
				wv2OK = true
				break
			}
		}
		if wv2OK {
			fmt.Fprintf(w, "ok\tWebView2 runtime\tinstalled\n")
		} else {
			fmt.Fprintf(w, "WARN\tWebView2 runtime\tnot detected in registry\n")
		}
	}

	agyPath := ""
	if lp, err := exec.LookPath("agy"); err == nil && lp != "" {
		agyPath = lp
	} else if local := os.Getenv("LOCALAPPDATA"); local != "" {
		cand := filepath.Join(local, "agy", "bin", "agy.exe")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			agyPath = cand
		}
	}
	if agyPath != "" {
		fmt.Fprintf(w, "ok\tagy CLI\t%s\n", agyPath)
	} else {
		fmt.Fprintf(w, "info\tagy CLI\tnot found (overlay prompts will fall back to clipboard)\n")
	}

	if err := w.Flush(); err != nil {
		return "", err
	}
	return buf.String(), nil
}
