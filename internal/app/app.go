// Package app is the CLI/MCP surface. M0 ships discovery; M2/M3 add the daemon,
// agent launch, and the first live tab enumeration over CDP; M4 adds DOM/AX snapshot
// and ref-based actions (click, fill, type, key, eval).
package app

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"bxw/internal/browser"
	"bxw/internal/cache"
	"bxw/internal/config"
	"bxw/internal/contextmgr"
	"bxw/internal/cron"
	"bxw/internal/daemon"
	"bxw/internal/exit"
	"bxw/internal/history"
	"bxw/internal/monitor"
	"bxw/internal/orchestrator"
	"bxw/internal/osport"
	"bxw/internal/perms"
	"bxw/internal/safety"
)

// Version is overridden at build time via -ldflags "-X bxw/internal/app.Version=...".
var Version = "0.0.0-dev"

// Run dispatches a command line (os.Args[1:]).
func Run(args []string) error {
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--read-only" {
			_ = os.Setenv("BXW_READ_ONLY", "1")
			_ = os.Setenv("BXW_MODE", string(perms.ModeReadOnly))
			continue
		}
		if a == "--dangerously-skip-permissions" {
			_ = os.Setenv("BXW_MODE", string(perms.ModeYolo))
			continue
		}
		if a == "--mode" && i+1 < len(args) {
			if m, ok := perms.ParseMode(args[i+1]); ok {
				_ = os.Setenv("BXW_MODE", string(m))
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "--mode=") {
			if m, ok := perms.ParseMode(strings.TrimPrefix(a, "--mode=")); ok {
				_ = os.Setenv("BXW_MODE", string(m))
			}
			continue
		}
		filtered = append(filtered, a)
	}
	args = filtered
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Println("bxw", Version)
		return nil
	case "list":
		return runList(args[1:])
	case "launch":
		return runLaunch(args[1:])
	case "login":
		return runLogin(args[1:])
	case "snapshot":
		return runSnapshot(args[1:])
	case "query":
		return runQuery(args[1:])
	case "screenshot":
		return runScreenshot(args[1:])
	case "gif":
		return runGif(args[1:])
	case "click":
		return runClick(args[1:])
	case "hover":
		return runHover(args[1:])
	case "drag":
		return runDrag(args[1:])
	case "upload":
		return runUpload(args[1:])
	case "fill":
		return runFill(args[1:])
	case "type":
		return runType(args[1:])
	case "key":
		return runKey(args[1:])
	case "eval":
		return runEval(args[1:])
	case "cdp":
		return runCDP(args[1:])
	case "open":
		return runOpen(args[1:])
	case "visit":
		return runVisit(args[1:])
	case "batch":
		return runBatch(args[1:])
	case "research":
		return runResearch(args[1:])
	case "close-tab", "close_tab":
		return runCloseTab(args[1:])
	case "goto":
		return runGoto(args[1:])
	case "wait":
		return runWait(args[1:])
	case "read":
		return runRead(args[1:])
	case "dialog":
		return runDialog(args[1:])
	case "form":
		return runForm(args[1:])
	case "do":
		return runDo(args[1:])
	case "dev":
		return runDev(args[1:])
	case "api":
		return runAPI(args[1:])
	case "cron":
		return runCron(args[1:])
	case "__mcp-tools":
		return runMCPToolsJSON()
	case "__mcp-call":
		return runMCPCallOnce()
	case "console":
		return runConsole(args[1:])
	case "network":
		return runNetwork(args[1:])
	case "storage":
		return runStorage(args[1:])
	case "performance":
		return runPerformance(args[1:])
	case "emulate":
		return runEmulate(args[1:])
	case "perms":
		return runPerms(args[1:])
	case "mode":
		return runMode(args[1:])
	case "history":
		return runHistory(args[1:])
	case "context":
		return runContext(args[1:])
	case "recall":
		return runRecall(args[1:])
	case "done":
		return runDone(args[1:])
	case "assert":
		return runAssert(args[1:])
	case "record":
		return runRecord(args[1:])
	case "replay":
		return runReplay(args[1:])
	case "monitor":
		return runMonitor(args[1:])
	case "extract":
		return runExtract(args[1:])
	case "macro":
		return runMacro(args[1:])
	case "clean":
		return runClean(args[1:])
	case "setup":
		return runSetup(args[1:])
	case "mcp":
		return runMCP(args[1:])
	case "stop":
		return runStop(args[1:])
	case "ui":
		return runUI(args[1:])
	case "doctor":
		return runDoctor()
	case "__daemon": // internal: the background singleton entrypoint
		return runDaemon(args[1:])
	case "help", "-h", "--help":
		return usage()
	default:
		return exit.New(exit.Usage, "unknown command %q (try: bxw help)", args[0])
	}
}

func usage() error {
	fmt.Print(`bxw — drive your Windows Chromium browser by profile over CDP

usage:
  bxw list browsers                   list installed Chromium browsers
  bxw list profiles <browser>         list a browser's profiles
  bxw launch <browser> [url]          start an isolated agent instance (CDP on)
  bxw login <browser> [url]           open persistent profile headed to log in once
  bxw list tabs [browser]             list open tabs of the bxw-managed instance
  bxw open <url> [--profile <name>] [--follow]   open url in named profile window
  bxw close-tab <tab>                 close one tab
  bxw goto <tab> <url> [--follow]     navigate the current tab (vs open = new tab)
  bxw wait <tab> [flags]              wait for a condition
                                      flags: --selector <s>, --text <t>, --gone <sel>, --stable,
                                             --network-idle, --load, --ms <N>, --timeout <dur>
  bxw read <tab> [--ref e12] [--max 20000]   read the page's visible text
  bxw dialog <tab> <accept|dismiss> [--text t] respond to a JavaScript dialog
  bxw console <tab> [--level lvl] [--limit N]  tail page console and error logs
  bxw network <tab> [--filter s] [--id reqID]  inspect captured network requests and responses
  bxw storage <tab>                           inspect cookies, localStorage and sessionStorage
  bxw performance <tab>                       audit Core Web Vitals (LCP, FCP, CLS, TTFB, memory)
  bxw emulate <tab> [flags]                   emulate mobile/desktop, network, cpu, geo, dark mode
                                              flags: --device, --network, --cpu, --geo, --media
  bxw setup <browser> [--revert]      enable/disable remote debugging on real profile
  bxw ui [browser]                    reopen/focus the floating WebView2 command bar
  bxw mcp [install [client]]          speak MCP over stdio or install into AI clients (supports BXW_READ_ONLY=1)
  bxw snapshot <tab> [flags]          accessibility snapshot with stable element refs (e1, e2...)
                                      flags: --full, --ref <ref>, --find <text>, --budget <N>, --out <file>
  bxw query <tab> [flags]             filter and rank elements by role, name, text, proximity
                                      flags: --role <r>, --name <n>, --text <t>, --near <label>, --limit <k>, --json
  bxw screenshot <tab> [flags]        capture viewport PNG, saving to cache (prints bxw://cache link)
  bxw gif <tab> <start|stop|status>   record the browser as an animated GIF (CDP screencast; stop needs --out <file.gif>)
                                      flags: --fps N, --max-width N, --quality N, --max-seconds N
  bxw gif <tab> caption "<text>"      burn a timed subtitle into the recording (--at ms|now, --for ms, --color c)
  bxw gif <tab> annotate <box|arrow|text> [--text t] (--sel <css>|--ref e12 | --x f --y f [--w f --h f])
                                      highlight/point at an element (bxw senses its rect), or give 0..1 frame fractions;
                                      flags: --at ms|now, --for ms, --color name|#rrggbb
                                      flags: --out <file>
  bxw click <tab> <ref|sel> [--double] [--wait] [--dry-run] [--verbose] click an element by ref or CSS selector
  bxw hover <tab> <ref|sel> [--verbose] hover over an element by ref or CSS selector
  bxw drag <tab> <from> <to> [--verbose] drag element to destination element
  bxw upload <tab> <ref|sel> <file>.. [--dry-run] [--verbose] set files on an input[type=file] element
  bxw fill <tab> <ref|sel> <val>... [--wait] [--dry-run] [--verbose] fill form inputs, selects, or toggles
  global flags: --read-only           block all mutating operations (or set BXW_READ_ONLY=1)
                --mode <m>            operating mode: readonly | safe | auto | yolo (or BXW_MODE)
                --dangerously-skip-permissions   alias for --mode yolo
  bxw mode [readonly|safe|auto|yolo]  inspect or switch operating mode
  bxw visit <url1> <url2>... [flags]  open URLs concurrently (--max, --do, --budget, --close, --json)
  bxw batch [--max 4] [--file tasks.jsonl]  run parallel tab tasks (or CSV workflow with --goal)
  bxw research <query> [--read]       ephemeral background search tab (+ top result digests)
  bxw api <tab> <METHOD> <url> [flags] in-page or --raw HTTP testing (--headers, --body, --save)
  bxw type <tab> <text> [--submit <k>] [--verbose] type text into active element
  bxw key <tab> <combo> [--verbose]   press key or combination (e.g. Enter, Control+A)
  bxw eval <tab> <expr>               evaluate JavaScript on the tab
  bxw cdp <tab> <Domain.method> [--params <json>]   send any DevTools command
  bxw perms [list|grant|revoke]       inspect and manage capability permissions
  bxw history [browser] [flags]       query navigation history (--since, --grep, --profile)
  bxw context [browser] [--session id] view session context summary
  bxw recall <tab|session> [flags]    episodic recall timeline (--grep, --since, --limit, --browser)
  bxw done [session] [--takeaway <t>] close out a session with a distilled takeaway
  bxw assert <tab> [flags]            assert text/selector/url/count/snapshot on a tab
  bxw record <tab> --out <flow.json>  record deterministic actions (--stop to save)
  bxw replay <flow.json> [--tab <t>]  deterministically replay a recorded flow.json
  bxw monitor <list|show|reset|diff>  manage change-only monitor states (--quiet for cron)
  bxw form <inspect|fill> <tab>       inspect or batch-fill forms with human-value preservation
  bxw do "<goal>" [--auto] [--resume] run goal-driven layered agent loop & batch ledger
  bxw dev <on|off|status|report|sweep> toggle localhost dev mode & run DevTools/route audits
  bxw cron <add|list|remove|run|daemon> manage scheduled jobs & unattended HTTP health daemon
  bxw extract <tab> [flags]           extract table/links/cards to JSON or CSV (--mode, --ref, --limit, -o)
  bxw batch <file.csv> [flags]        run workflow row-by-row (--goal, --batch-size, --monitor, --out)
  bxw macro <save|list|run> [args]    manage & run parameterized saved macros (--var k=v)
  bxw clean [--all]                   clean cache, stale state, and logs
  bxw stop <browser>                  stop the daemon
  bxw doctor                          self-check this machine
  bxw version
`)
	return nil
}

func runList(args []string) error {
	if len(args) == 0 {
		return exit.New(exit.Usage, "usage: bxw list <browsers|profiles|tabs> [browser]")
	}
	switch args[0] {
	case "browsers":
		bs := browser.Installed()
		if len(bs) == 0 {
			return exit.New(exit.NotFound, "no supported Chromium browser found")
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tEXE\tUSER DATA")
		for _, b := range bs {
			fmt.Fprintf(w, "%s\t%s\t%s\n", b.Name, b.Exe, b.DataDir)
		}
		return w.Flush()
	case "profiles":
		if len(args) < 2 {
			return exit.New(exit.Usage, "usage: bxw list profiles <browser>")
		}
		b, ok := browser.Find(args[1])
		if !ok {
			return exit.New(exit.NotFound, "browser %q not installed (try: bxw list browsers)", args[1])
		}
		ps, err := browser.Profiles(b)
		if err != nil {
			return exit.New(exit.Upstream, "%v", err)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "DIR\tNAME")
		for _, p := range ps {
			fmt.Fprintf(w, "%s\t%s\n", p.Dir, p.Name)
		}
		return w.Flush()
	case "tabs":
		var profileName, browserName string
		for i := 0; i < len(args[1:]); i++ {
			switch args[1:][i] {
			case "--profile":
				if i+1 < len(args[1:]) {
					profileName = args[1:][i+1]
					i++
				}
			case "--browser":
				if i+1 < len(args[1:]) {
					browserName = args[1:][i+1]
					i++
				}
			default:
				if strings.HasPrefix(args[1:][i], "--profile=") {
					profileName = strings.TrimPrefix(args[1:][i], "--profile=")
				} else if strings.HasPrefix(args[1:][i], "--browser=") {
					browserName = strings.TrimPrefix(args[1:][i], "--browser=")
				} else if !strings.HasPrefix(args[1:][i], "-") && browserName == "" {
					browserName = args[1:][i]
				}
			}
		}

		name, err := resolveBrowser(browserName)
		if err != nil {
			return err
		}
		data, err := daemon.Call(name, "list_tabs", map[string]any{"profile": profileName})
		if err != nil {
			return exit.New(exit.Upstream, "%v", err)
		}
		var tabs []daemon.Tab
		if err := json.Unmarshal(data, &tabs); err != nil {
			return exit.New(exit.Internal, "decode tabs: %v", err)
		}
		if len(tabs) == 0 {
			fmt.Println("(no open tabs)")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		hasProfiles := false
		for _, t := range tabs {
			if t.Profile != "" || t.ProfileDir != "" {
				hasProfiles = true
				break
			}
		}

		if hasProfiles {
			fmt.Fprintln(w, "ID\tPROFILE\tTITLE\tURL")
			for _, t := range tabs {
				prof := t.Profile
				if prof == "" {
					prof = t.ProfileDir
				}
				if prof == "" {
					prof = "-"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", short(t.ID), prof, t.Title, t.URL)
			}
		} else {
			fmt.Fprintln(w, "ID\tTITLE\tURL")
			for _, t := range tabs {
				fmt.Fprintf(w, "%s\t%s\t%s\n", short(t.ID), t.Title, t.URL)
			}
		}
		return w.Flush()
	default:
		return exit.New(exit.Usage, "unknown list target %q (want: browsers|profiles|tabs)", args[0])
	}
}

func runLaunch(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw launch <browser> [url] [--headless] [--real-profile]")
	}
	headless := false
	realProfile := false
	targetURL := "about:blank"
	proxyServer := ""
	viewport := ""
	var browserName string

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--headless":
			headless = true
		case a == "--real-profile":
			realProfile = true
		case a == "--proxy-server" && i+1 < len(args):
			i++
			proxyServer = args[i]
		case strings.HasPrefix(a, "--proxy-server="):
			proxyServer = strings.TrimPrefix(a, "--proxy-server=")
		case a == "--viewport" && i+1 < len(args):
			i++
			viewport = args[i]
		case strings.HasPrefix(a, "--viewport="):
			viewport = strings.TrimPrefix(a, "--viewport=")
		case browserName == "" && !strings.HasPrefix(a, "-"):
			browserName = a
		case targetURL == "about:blank" && !strings.HasPrefix(a, "-"):
			targetURL = a
		}
	}

	b, ok := browser.Find(browserName)
	if !ok {
		return exit.New(exit.NotFound, "browser %q not installed (try: bxw list browsers)", browserName)
	}

	if realProfile && b.Name != "brave" {
		return exit.New(exit.User, "real-profile remote debugging is blocked on %s by Chromium 136; persistent profile is used instead", b.Label)
	}

	data, err := daemon.Call(b.Name, "launch", map[string]any{
		"headless":     headless,
		"url":          targetURL,
		"real_profile": realProfile,
		"proxy_server": proxyServer,
		"viewport":     viewport,
	})
	if err != nil {
		return exit.New(exit.Upstream, "%v", err)
	}
	var res map[string]any
	_ = json.Unmarshal(data, &res)
	ws := res["ws"]
	if ws == nil {
		ws = string(data)
	}
	fmt.Printf("launched %s agent instance (CDP ready: %v)\n", b.Label, ws)
	return nil
}

func runLogin(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw login <browser> [url] [--wait] [--cdp]")
	}
	targetURL := "https://accounts.google.com"
	var browserName string
	wait := false
	withCDP := false
	for _, a := range args {
		switch a {
		case "--wait":
			wait = true
		case "--cdp":
			withCDP = true
		default:
			if strings.HasPrefix(a, "-") {
				return exit.New(exit.Usage, "unknown flag %q (usage: bxw login <browser> [url] [--wait] [--cdp])", a)
			}
			if browserName == "" {
				browserName = a
			} else {
				targetURL = a
			}
		}
	}
	if browserName == "" {
		return exit.New(exit.Usage, "usage: bxw login <browser> [url] [--wait] [--cdp]")
	}
	if err := safety.ValidateNavigationURL(targetURL, true); err != nil {
		return err
	}

	b, ok := browser.Find(browserName)
	if !ok {
		return exit.New(exit.NotFound, "browser %q not installed (try: bxw list browsers)", browserName)
	}

	if withCDP {
		fmt.Printf("Launching %s with persistent profile (CDP enabled) for login at %s...\n", b.Label, targetURL)
		data, err := daemon.Call(b.Name, "launch", map[string]any{
			"headless":     false,
			"url":          targetURL,
			"real_profile": false,
		})
		if err != nil {
			return exit.New(exit.Upstream, "%v", err)
		}
		var res map[string]any
		_ = json.Unmarshal(data, &res)
		fmt.Printf("Persistent profile opened. Log into your accounts in the opened browser window.\nSession tokens will persist across future bxw runs.\n")
		return nil
	}

	// Stop any active daemon so no existing CDP instance holds the profile lock.
	_, _ = daemon.Call(b.Name, "stop", nil)
	profileDir := osport.Current().ProfileDir(b.Name)
	_ = os.MkdirAll(profileDir, 0o755)
	_, _ = osport.Current().KillByProfileDir(profileDir)

	launchArgs := []string{
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--new-window",
		targetURL,
	}

	if wait {
		fmt.Printf("Opened %s cleanly (without CDP) at %s.\nSign into Google/your accounts, then close the browser window. Future bxw runs will reuse this session.\n", b.Label, targetURL)
		cmd := exec.Command(b.Exe, launchArgs...)
		if err := cmd.Run(); err != nil {
			return exit.New(exit.Upstream, "login browser exited with error: %v", err)
		}
		return nil
	}

	if _, err := osport.Current().SpawnDetached(b.Exe, launchArgs); err != nil {
		return exit.New(exit.Upstream, "spawn %s: %v", b.Label, err)
	}
	fmt.Printf("Opened %s cleanly (without CDP) at %s.\nSign into Google/your accounts, then close the browser window. Future bxw runs will reuse this session.\n", b.Label, targetURL)
	return nil
}

func runSnapshot(args []string) error {
	var pos []string
	var browserName, outFile, scopeRef, findQuery string
	full := false
	digest := false
	budget := 0
	noRedact := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--full":
			full = true
		case "--digest":
			digest = true
		case "--no-redact":
			noRedact = true
		case "--budget":
			if i+1 < len(args) {
				budget, _ = strconv.Atoi(args[i+1])
				i++
			}
		case "--ref":
			if i+1 < len(args) {
				scopeRef = args[i+1]
				i++
			}
		case "--find":
			if i+1 < len(args) {
				findQuery = args[i+1]
				i++
			}
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--out":
			if i+1 < len(args) {
				outFile = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--out=") {
				outFile = strings.TrimPrefix(args[i], "--out=")
			} else if strings.HasPrefix(args[i], "--ref=") {
				scopeRef = strings.TrimPrefix(args[i], "--ref=")
			} else if strings.HasPrefix(args[i], "--find=") {
				findQuery = strings.TrimPrefix(args[i], "--find=")
			} else if strings.HasPrefix(args[i], "--budget=") {
				budget, _ = strconv.Atoi(strings.TrimPrefix(args[i], "--budget="))
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	tab := ""
	if len(pos) >= 1 {
		tab = pos[0]
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"tab":    tab,
		"full":   full,
		"digest": digest,
		"ref":    scopeRef,
		"find":   findQuery,
	}
	if budget > 0 {
		callArgs["budget"] = budget
	}
	if noRedact {
		callArgs["no_redact"] = true
	}

	data, err := daemon.Call(name, "snapshot", callArgs)
	if err != nil {
		return err
	}

	var snap daemon.Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return exit.New(exit.Internal, "decode snapshot: %v", err)
	}

	text := snap.Text()
	if outFile != "" {
		if err := os.WriteFile(outFile, []byte(text), 0o644); err != nil {
			return exit.New(exit.User, "write %s: %v", outFile, err)
		}
		fmt.Printf("wrote %s (%d elements)\n", outFile, len(snap.Nodes))
		return nil
	}

	fmt.Print(text)
	return nil
}

func runQuery(args []string) error {
	var pos []string
	var browserName, role, name, text, near string
	var limit int
	var jsonOutput bool
	var noRedact bool

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-redact":
			noRedact = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--role":
			if i+1 < len(args) {
				role = args[i+1]
				i++
			}
		case "--name":
			if i+1 < len(args) {
				name = args[i+1]
				i++
			}
		case "--text":
			if i+1 < len(args) {
				text = args[i+1]
				i++
			}
		case "--near":
			if i+1 < len(args) {
				near = args[i+1]
				i++
			}
		case "--limit":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &limit)
				i++
			}
		case "--json":
			jsonOutput = true
		default:
			if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	tab := ""
	if len(pos) >= 1 {
		tab = pos[0]
	}

	bName, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"tab": tab,
	}
	if noRedact {
		callArgs["no_redact"] = true
	}
	if role != "" {
		callArgs["role"] = role
	}
	if name != "" {
		callArgs["name"] = name
	}
	if text != "" {
		callArgs["text"] = text
	}
	if near != "" {
		callArgs["near"] = near
	}
	if limit > 0 {
		callArgs["limit"] = limit
	}

	data, err := daemon.Call(bName, "query", callArgs)
	if err != nil {
		return err
	}

	var res daemon.QueryResult
	if err := json.Unmarshal(data, &res); err != nil {
		return exit.New(exit.Internal, "decode query result: %v", err)
	}

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}

	fmt.Print(res.Text())
	return nil
}

func runScreenshot(args []string) error {
	var pos []string
	var browserName, outFile string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--out":
			if i+1 < len(args) {
				outFile = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--out=") {
				outFile = strings.TrimPrefix(args[i], "--out=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	tab := ""
	if len(pos) >= 1 {
		tab = pos[0]
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "screenshot", map[string]any{"tab": tab})
	if err != nil {
		return err
	}

	uri, shotPath, err := cache.PutScreenshot(data)
	if err != nil {
		return exit.New(exit.Internal, "save screenshot: %v", err)
	}

	if outFile != "" {
		if err := os.WriteFile(outFile, data, 0o644); err != nil {
			return exit.New(exit.User, "write %s: %v", outFile, err)
		}
		fmt.Printf("wrote %s (%s)\n", outFile, uri)
		return nil
	}
	fmt.Printf("%s (%s)\n", shotPath, uri)
	return nil
}

// runGif records the browser as an animated GIF via the daemon's CDP screencast.
// Usage: bxw gif <tab> start [--fps N --max-width N --quality N --max-seconds N]
//
//	bxw gif <tab> stop --out <file.gif>
//	bxw gif <tab> status
func runGif(args []string) error {
	gifAtoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	gifAtof := func(s string) float64 { f, _ := strconv.ParseFloat(s, 64); return f }
	var pos []string
	var browserName, outFile, kind, text, colorName, atStr, target string
	fps, maxWidth, quality, maxSeconds, forMs := 0, 0, 0, 0, 0
	x, y, w, h := 0.0, 0.0, 0.0, 0.0

	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		kv := func(flag string) (string, bool) {
			if strings.HasPrefix(a, flag+"=") {
				return strings.TrimPrefix(a, flag+"="), true
			}
			return "", false
		}
		switch {
		case a == "--browser":
			browserName = next()
		case a == "--out":
			outFile = next()
		case a == "--fps":
			fps = gifAtoi(next())
		case a == "--max-width":
			maxWidth = gifAtoi(next())
		case a == "--quality":
			quality = gifAtoi(next())
		case a == "--max-seconds":
			maxSeconds = gifAtoi(next())
		case a == "--kind":
			kind = next()
		case a == "--text":
			text = next()
		case a == "--color":
			colorName = next()
		case a == "--sel", a == "--ref", a == "--target":
			target = next()
		case a == "--at":
			atStr = next()
		case a == "--for":
			forMs = gifAtoi(next())
		case a == "--x":
			x = gifAtof(next())
		case a == "--y":
			y = gifAtof(next())
		case a == "--w":
			w = gifAtof(next())
		case a == "--h":
			h = gifAtof(next())
		case strings.HasPrefix(a, "--"):
			if v, ok := kv("--browser"); ok {
				browserName = v
			} else if v, ok := kv("--out"); ok {
				outFile = v
			} else if v, ok := kv("--kind"); ok {
				kind = v
			} else if v, ok := kv("--text"); ok {
				text = v
			} else if v, ok := kv("--color"); ok {
				colorName = v
			} else if v, ok := kv("--sel"); ok {
				target = v
			} else if v, ok := kv("--ref"); ok {
				target = v
			} else if v, ok := kv("--target"); ok {
				target = v
			} else if v, ok := kv("--at"); ok {
				atStr = v
			} else if v, ok := kv("--fps"); ok {
				fps = gifAtoi(v)
			} else if v, ok := kv("--max-width"); ok {
				maxWidth = gifAtoi(v)
			} else if v, ok := kv("--quality"); ok {
				quality = gifAtoi(v)
			} else if v, ok := kv("--max-seconds"); ok {
				maxSeconds = gifAtoi(v)
			} else if v, ok := kv("--for"); ok {
				forMs = gifAtoi(v)
			} else if v, ok := kv("--x"); ok {
				x = gifAtof(v)
			} else if v, ok := kv("--y"); ok {
				y = gifAtof(v)
			} else if v, ok := kv("--w"); ok {
				w = gifAtof(v)
			} else if v, ok := kv("--h"); ok {
				h = gifAtof(v)
			}
		default:
			pos = append(pos, a)
		}
	}

	sub, tab := "", ""
	for _, p := range pos {
		switch p {
		case "start", "stop", "status", "caption", "annotate":
			sub = p
		case "box", "arrow", "text":
			// annotation kind as a bare positional (e.g. `gif <tab> annotate arrow`)
			if kind == "" {
				kind = p
			} else if tab == "" {
				tab = p
			}
		default:
			if tab == "" {
				tab = p
			} else if text == "" {
				// allow a bare positional caption/annotation message
				text = p
			}
		}
	}
	if sub == "" {
		return exit.New(exit.Usage, "usage: bxw gif <tab> <start|stop|status|caption|annotate> [flags] (caption/annotate take --text; annotate takes --kind box|arrow|text --x --y [--w --h]; positions are 0..1 fractions of the frame)")
	}

	atMs := -1
	if atStr != "" && atStr != "now" {
		atMs = gifAtoi(atStr)
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	switch sub {
	case "caption":
		if text == "" {
			return exit.New(exit.Usage, "bxw gif caption requires --text \"...\" (or a quoted message)")
		}
		if _, err := daemon.Call(name, "gif_caption", map[string]any{
			"tab": tab, "text": text, "at_ms": atMs, "for_ms": forMs, "color": colorName,
		}); err != nil {
			return err
		}
		fmt.Printf("caption queued on %s\n", tab)
		return nil

	case "annotate":
		if kind == "" {
			kind = "box"
		}
		if _, err := daemon.Call(name, "gif_annotate", map[string]any{
			"tab": tab, "kind": kind, "text": text, "target": target,
			"x": x, "y": y, "w": w, "h": h,
			"at_ms": atMs, "for_ms": forMs, "color": colorName,
		}); err != nil {
			return err
		}
		fmt.Printf("%s annotation queued on %s\n", kind, tab)
		return nil
	case "start":
		if _, err := daemon.Call(name, "gif_start", map[string]any{
			"tab": tab, "fps": fps, "max_width": maxWidth, "quality": quality, "max_seconds": maxSeconds,
		}); err != nil {
			return err
		}
		fmt.Printf("recording started on %s — perform your actions, then: bxw gif %s stop --out <file.gif>\n", tab, tab)
		return nil

	case "status":
		data, err := daemon.Call(name, "gif_status", map[string]any{"tab": tab})
		if err != nil {
			return err
		}
		var st struct {
			Recording bool  `json:"recording"`
			Frames    int   `json:"frames"`
			Overlays  int   `json:"overlays"`
			ElapsedMs int64 `json:"elapsed_ms"`
		}
		_ = json.Unmarshal(data, &st)
		fmt.Printf("recording=%v frames=%d overlays=%d elapsed=%dms\n", st.Recording, st.Frames, st.Overlays, st.ElapsedMs)
		return nil

	case "stop":
		if outFile == "" {
			return exit.New(exit.Usage, "bxw gif stop requires --out <file.gif>")
		}
		data, err := daemon.Call(name, "gif_stop", map[string]any{"tab": tab})
		if err != nil {
			return err
		}
		var res struct {
			Gif    []byte `json:"gif"`
			Frames int    `json:"frames"`
		}
		if err := json.Unmarshal(data, &res); err != nil {
			return exit.New(exit.Internal, "parse gif response: %v", err)
		}
		if err := os.WriteFile(outFile, res.Gif, 0o644); err != nil {
			return exit.New(exit.User, "write %s: %v", outFile, err)
		}
		fmt.Printf("wrote %s (%d frames, %d bytes)\n", outFile, res.Frames, len(res.Gif))
		return nil
	}
	return nil
}

func runClick(args []string) error {
	var pos []string
	var browserName string
	double := false
	wait := false
	dryRun := false
	verbose := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--double":
			double = true
		case "--wait":
			wait = true
		case "--dry-run":
			dryRun = true
		case "--verbose":
			verbose = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 2 {
		return exit.New(exit.Usage, "usage: bxw click <tab> <element> [--double] [--wait] [--verbose]")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"tab":      pos[0],
		"selector": pos[1],
		"double":   double,
		"wait":     wait,
	}
	if dryRun {
		callArgs["dry_run"] = true
	}
	data, err := daemon.Call(name, "click", callArgs)
	if err != nil {
		return err
	}
	if dryRun {
		fmt.Println(string(data))
		return nil
	}

	var res daemon.ActResult
	_ = json.Unmarshal(data, &res)

	action := "clicked"
	if double {
		action = "double-clicked"
	}
	fmt.Printf("%s %s\n", action, pos[1])
	if res.Delta != "" {
		fmt.Printf("delta: %s\n", res.Delta)
	} else if res.Navigated {
		fmt.Printf("navigated to %s (%s)\n", res.URL, res.Title)
	}
	if verbose && res.RawDiff != "" {
		fmt.Println("--- raw diff ---")
		fmt.Print(res.RawDiff)
	}
	return nil
}

func runHover(args []string) error {
	var pos []string
	var browserName string
	verbose := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--verbose":
			verbose = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 2 {
		return exit.New(exit.Usage, "usage: bxw hover <tab> <ref|sel> [--verbose] [--browser <name>]")
	}

	tab := pos[0]
	el := pos[1]

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "hover", map[string]any{
		"tab":      tab,
		"selector": el,
	})
	if err != nil {
		return err
	}

	var res daemon.ActResult
	if err := json.Unmarshal(data, &res); err == nil {
		fmt.Println(res.TerseSummary("hover " + el))
		if verbose && res.RawDiff != "" {
			fmt.Println("--- raw diff ---")
			fmt.Print(res.RawDiff)
		}
		return nil
	}
	fmt.Printf("hover %s -> done\n", el)
	return nil
}

func runDrag(args []string) error {
	var pos []string
	var browserName string
	verbose := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--verbose":
			verbose = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 3 {
		return exit.New(exit.Usage, "usage: bxw drag <tab> <from> <to> [--verbose] [--browser <name>]")
	}

	tab := pos[0]
	from := pos[1]
	to := pos[2]

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "drag", map[string]any{
		"tab":  tab,
		"from": from,
		"to":   to,
	})
	if err != nil {
		return err
	}

	var res daemon.ActResult
	if err := json.Unmarshal(data, &res); err == nil {
		fmt.Println(res.TerseSummary(fmt.Sprintf("drag %s -> %s", from, to)))
		if verbose && res.RawDiff != "" {
			fmt.Println("--- raw diff ---")
			fmt.Print(res.RawDiff)
		}
		return nil
	}
	fmt.Printf("drag %s -> %s -> done\n", from, to)
	return nil
}

func runUpload(args []string) error {
	var pos []string
	var browserName string
	dryRun := false
	verbose := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--dry-run":
			dryRun = true
		case "--verbose":
			verbose = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 3 {
		return exit.New(exit.Usage, "usage: bxw upload <tab> <ref|sel> <file>... [--verbose] [--browser <name>]")
	}

	tab := pos[0]
	el := pos[1]
	files := pos[2:]

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"tab":      tab,
		"selector": el,
		"paths":    files,
	}
	if dryRun {
		callArgs["dry_run"] = true
	}
	data, err := daemon.Call(name, "upload", callArgs)
	if err != nil {
		return err
	}
	if dryRun {
		fmt.Println(string(data))
		return nil
	}

	var res daemon.ActResult
	if err := json.Unmarshal(data, &res); err == nil {
		fmt.Println(res.TerseSummary(fmt.Sprintf("uploaded %d file(s) to %s", len(files), el)))
		if verbose && res.RawDiff != "" {
			fmt.Println("--- raw diff ---")
			fmt.Print(res.RawDiff)
		}
		return nil
	}
	fmt.Printf("uploaded %d file(s) to %s\n", len(files), el)
	return nil
}

func runFill(args []string) error {
	var pos []string
	var browserName string
	wait := false
	dryRun := false
	verbose := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--wait":
			wait = true
		case "--dry-run":
			dryRun = true
		case "--verbose":
			verbose = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 3 || len(pos)%2 != 1 {
		return exit.New(exit.Usage, "usage: bxw fill <tab> <element> <value> [<element> <value> ...] [--wait] [--verbose]")
	}

	tab := pos[0]
	var pairs [][2]string
	for i := 1; i < len(pos); i += 2 {
		pairs = append(pairs, [2]string{pos[i], pos[i+1]})
	}
	pairsJSON, _ := json.Marshal(pairs)

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"tab":   tab,
		"pairs": string(pairsJSON),
		"wait":  wait,
	}
	if dryRun {
		callArgs["dry_run"] = true
	}
	data, err := daemon.Call(name, "fill", callArgs)
	if err != nil {
		return err
	}
	if dryRun {
		fmt.Println(string(data))
		return nil
	}

	var res daemon.ActResult
	_ = json.Unmarshal(data, &res)

	fmt.Printf("filled %d field(s)\n", len(pairs))
	if res.Delta != "" {
		fmt.Printf("delta: %s\n", res.Delta)
	} else if res.Navigated {
		fmt.Printf("navigated to %s (%s)\n", res.URL, res.Title)
	}
	if verbose && res.RawDiff != "" {
		fmt.Println("--- raw diff ---")
		fmt.Print(res.RawDiff)
	}
	return nil
}

func runType(args []string) error {
	var pos []string
	var browserName, submit string
	verbose := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--verbose":
			verbose = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--submit":
			if i+1 < len(args) {
				submit = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--submit=") {
				submit = strings.TrimPrefix(args[i], "--submit=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 2 {
		return exit.New(exit.Usage, "usage: bxw type <tab> <text> [--submit <key>] [--verbose]")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "type", map[string]any{
		"tab":    pos[0],
		"text":   pos[1],
		"submit": submit,
	})
	if err != nil {
		return err
	}

	var res daemon.ActResult
	_ = json.Unmarshal(data, &res)

	fmt.Printf("typed %q\n", pos[1])
	if res.Delta != "" {
		fmt.Printf("delta: %s\n", res.Delta)
	} else if res.Navigated {
		fmt.Printf("navigated to %s (%s)\n", res.URL, res.Title)
	}
	if verbose && res.RawDiff != "" {
		fmt.Println("--- raw diff ---")
		fmt.Print(res.RawDiff)
	}
	return nil
}

func runKey(args []string) error {
	var pos []string
	var browserName string
	verbose := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--verbose":
			verbose = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 2 {
		return exit.New(exit.Usage, "usage: bxw key <tab> <key> [--verbose] (such as Enter, Tab, Control+A)")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "key", map[string]any{
		"tab":  pos[0],
		"keys": pos[1],
	})
	if err != nil {
		return err
	}

	var res daemon.ActResult
	_ = json.Unmarshal(data, &res)

	fmt.Printf("pressed %s\n", pos[1])
	if res.Delta != "" {
		fmt.Printf("delta: %s\n", res.Delta)
	} else if res.Navigated {
		fmt.Printf("navigated to %s (%s)\n", res.URL, res.Title)
	}
	if verbose && res.RawDiff != "" {
		fmt.Println("--- raw diff ---")
		fmt.Print(res.RawDiff)
	}
	return nil
}

func runEval(args []string) error {
	var pos []string
	var browserName, filePath string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--file":
			if i+1 < len(args) {
				filePath = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--file=") {
				filePath = strings.TrimPrefix(args[i], "--file=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	var script string
	if filePath != "" {
		b, err := os.ReadFile(filePath)
		if err != nil {
			return exit.New(exit.User, "read %s: %v", filePath, err)
		}
		script = string(b)
	} else if len(pos) >= 2 {
		script = pos[1]
	} else {
		return exit.New(exit.Usage, "usage: bxw eval <tab> '<expression>' | bxw eval <tab> --file <script.js>")
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw eval <tab> '<expression>'")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "eval", map[string]any{
		"tab":    pos[0],
		"script": script,
	})
	if err != nil {
		return err
	}

	var formatted any
	if err := json.Unmarshal(data, &formatted); err == nil {
		pretty, _ := json.MarshalIndent(formatted, "", "  ")
		fmt.Println(string(pretty))
	} else {
		fmt.Println(string(data))
	}
	return nil
}

func runCDP(args []string) error {
	var pos []string
	var browserName, paramsStr string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--params":
			if i+1 < len(args) {
				paramsStr = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--params=") {
				paramsStr = strings.TrimPrefix(args[i], "--params=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 2 {
		return exit.New(exit.Usage, "usage: bxw cdp <tab> <Domain.method> [--params <json>]")
	}

	tab := pos[0]
	method := pos[1]

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "cdp", map[string]any{
		"tab":    tab,
		"method": method,
		"params": paramsStr,
	})
	if err != nil {
		return err
	}

	var formatted any
	if err := json.Unmarshal(data, &formatted); err == nil {
		pretty, _ := json.MarshalIndent(formatted, "", "  ")
		fmt.Println(string(pretty))
	} else {
		fmt.Println(string(data))
	}
	return nil
}

func runOpen(args []string) error {
	var pos []string
	var browserName, profileName string
	follow := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--profile":
			if i+1 < len(args) {
				profileName = args[i+1]
				i++
			}
		case "--follow":
			follow = true
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--profile=") {
				profileName = strings.TrimPrefix(args[i], "--profile=")
			} else if args[i] == "--follow=true" {
				follow = true
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw open <url> [--profile <name>] [--follow] [--browser <name>]")
	}

	rawURL := pos[0]
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"url":     rawURL,
		"profile": profileName,
	}
	if follow {
		callArgs["follow"] = true
	}

	data, err := daemon.Call(name, "open", callArgs)
	if err != nil {
		return err
	}

	var tab daemon.Tab
	_ = json.Unmarshal(data, &tab)

	profStr := ""
	if tab.Profile != "" {
		profStr = fmt.Sprintf(" in %s (%s)", tab.Profile, tab.ProfileDir)
	}
	fmt.Printf("opened %s%s: %s (%s)\n", short(tab.ID), profStr, tab.Title, tab.URL)
	return nil
}

func runCloseTab(args []string) error {
	var pos []string
	var browserName string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw close-tab <tab> [--browser <name>]")
	}

	tab := pos[0]
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	_, err = daemon.Call(name, "close_tab", map[string]any{
		"tab": tab,
	})
	if err != nil {
		return err
	}

	fmt.Printf("closed tab %s\n", short(tab))
	return nil
}

func runGoto(args []string) error {
	var pos []string
	var browserName string
	follow := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--follow":
			follow = true
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if args[i] == "--follow=true" {
				follow = true
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 2 {
		return exit.New(exit.Usage, "usage: bxw goto <tab> <url> [--follow] [--browser <name>]")
	}

	tab := pos[0]
	targetURL := pos[1]

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"tab": tab,
		"url": targetURL,
	}
	if follow {
		callArgs["follow"] = true
	}

	data, err := daemon.Call(name, "goto", callArgs)
	if err != nil {
		return err
	}

	var res daemon.ActResult
	if err := json.Unmarshal(data, &res); err == nil {
		fmt.Println(res.TerseSummary("goto"))
		return nil
	}
	fmt.Println(string(data))
	return nil
}

func runWait(args []string) error {
	var pos []string
	var browserName string
	var selector string
	var text string
	var gone string
	var stable bool
	var netIdle bool
	var load bool
	var ms int
	var timeoutStr string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--selector":
			if i+1 < len(args) {
				selector = args[i+1]
				i++
			}
		case "--text":
			if i+1 < len(args) {
				text = args[i+1]
				i++
			}
		case "--gone":
			if i+1 < len(args) {
				gone = args[i+1]
				i++
			}
		case "--stable":
			stable = true
		case "--network-idle", "--network_idle":
			netIdle = true
		case "--load":
			load = true
		case "--ms":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &ms)
				i++
			}
		case "--timeout":
			if i+1 < len(args) {
				timeoutStr = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--selector=") {
				selector = strings.TrimPrefix(args[i], "--selector=")
			} else if strings.HasPrefix(args[i], "--text=") {
				text = strings.TrimPrefix(args[i], "--text=")
			} else if strings.HasPrefix(args[i], "--gone=") {
				gone = strings.TrimPrefix(args[i], "--gone=")
			} else if strings.HasPrefix(args[i], "--ms=") {
				fmt.Sscanf(strings.TrimPrefix(args[i], "--ms="), "%d", &ms)
			} else if strings.HasPrefix(args[i], "--timeout=") {
				timeoutStr = strings.TrimPrefix(args[i], "--timeout=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw wait <tab> [--selector s|--text t|--gone s|--stable|--network-idle|--load|--ms N] [--timeout <dur>] [--browser <name>]")
	}

	tab := pos[0]

	count := 0
	if selector != "" {
		count++
	}
	if text != "" {
		count++
	}
	if gone != "" {
		count++
	}
	if stable {
		count++
	}
	if netIdle {
		count++
	}
	if load {
		count++
	}
	if ms > 0 {
		count++
	}
	if count != 1 {
		return exit.New(exit.Usage, "exactly one of --selector, --text, --gone, --stable, --network-idle, --load, or --ms must be specified")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	var timeoutMs int
	if timeoutStr != "" {
		dur, err := time.ParseDuration(timeoutStr)
		if err != nil || dur <= 0 {
			return exit.New(exit.Usage, "invalid --timeout duration %q", timeoutStr)
		}
		timeoutMs = int(dur.Milliseconds())
	}

	waitArgs := map[string]any{
		"tab": tab,
	}
	if selector != "" {
		waitArgs["selector"] = selector
	}
	if text != "" {
		waitArgs["text"] = text
	}
	if gone != "" {
		waitArgs["gone"] = gone
	}
	if stable {
		waitArgs["stable"] = true
	}
	if netIdle {
		waitArgs["network_idle"] = true
	}
	if load {
		waitArgs["load"] = true
	}
	if ms > 0 {
		waitArgs["ms"] = ms
	}
	if timeoutMs > 0 {
		waitArgs["timeout_ms"] = timeoutMs
	}

	data, err := daemon.Call(name, "wait", waitArgs)
	if err != nil {
		return err
	}

	fmt.Println(string(data))
	return nil
}

func runRead(args []string) error {
	var pos []string
	var browserName string
	var ref string
	var max int
	var noRedact, digest bool

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-redact":
			noRedact = true
		case "--digest":
			digest = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--ref":
			if i+1 < len(args) {
				ref = args[i+1]
				i++
			}
		case "--max":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &max)
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--ref=") {
				ref = strings.TrimPrefix(args[i], "--ref=")
			} else if strings.HasPrefix(args[i], "--max=") {
				fmt.Sscanf(strings.TrimPrefix(args[i], "--max="), "%d", &max)
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw read <tab> [--ref e12] [--max 20000] [--browser <name>]")
	}

	tab := pos[0]

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	readArgs := map[string]any{
		"tab": tab,
	}
	if noRedact {
		readArgs["no_redact"] = true
	}
	if ref != "" {
		readArgs["ref"] = ref
	}
	if max > 0 {
		readArgs["max"] = max
	}
	if digest {
		readArgs["digest"] = true
	}

	data, err := daemon.Call(name, "read", readArgs)
	if err != nil {
		return err
	}

	if digest {
		var dig daemon.PageDigest
		if err := json.Unmarshal(data, &dig); err == nil {
			b, _ := json.MarshalIndent(dig, "", "  ")
			fmt.Println(string(b))
			return nil
		}
	}

	var res struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &res); err == nil {
		fmt.Println(res.Text)
		return nil
	}

	fmt.Println(string(data))
	return nil
}

func runVisit(args []string) error {
	var urls []string
	var browserName, profileName, filePath, doAction, timeoutStr string
	var maxConc, budget int
	var closeTabs, jsonOut, full bool

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--max":
			if i+1 < len(args) {
				maxConc, _ = strconv.Atoi(args[i+1])
				i++
			}
		case "--do":
			if i+1 < len(args) {
				doAction = args[i+1]
				i++
			}
		case "--budget":
			if i+1 < len(args) {
				budget, _ = strconv.Atoi(args[i+1])
				i++
			}
		case "--file":
			if i+1 < len(args) {
				filePath = args[i+1]
				i++
			}
		case "--timeout":
			if i+1 < len(args) {
				timeoutStr = args[i+1]
				i++
			}
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--profile":
			if i+1 < len(args) {
				profileName = args[i+1]
				i++
			}
		case "--close":
			closeTabs = true
		case "--json":
			jsonOut = true
		case "--full":
			full = true
		default:
			if strings.HasPrefix(args[i], "--max=") {
				maxConc, _ = strconv.Atoi(strings.TrimPrefix(args[i], "--max="))
			} else if strings.HasPrefix(args[i], "--do=") {
				doAction = strings.TrimPrefix(args[i], "--do=")
			} else if strings.HasPrefix(args[i], "--budget=") {
				budget, _ = strconv.Atoi(strings.TrimPrefix(args[i], "--budget="))
			} else if strings.HasPrefix(args[i], "--file=") {
				filePath = strings.TrimPrefix(args[i], "--file=")
			} else if strings.HasPrefix(args[i], "--timeout=") {
				timeoutStr = strings.TrimPrefix(args[i], "--timeout=")
			} else if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--profile=") {
				profileName = strings.TrimPrefix(args[i], "--profile=")
			} else if !strings.HasPrefix(args[i], "-") {
				urls = append(urls, args[i])
			}
		}
	}

	if filePath != "" {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return exit.New(exit.User, "read %s: %v", filePath, err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if u := strings.TrimSpace(line); u != "" && !strings.HasPrefix(u, "#") {
				urls = append(urls, u)
			}
		}
	}

	if len(urls) == 0 {
		return exit.New(exit.Usage, "usage: bxw visit <url1> <url2> ... [--file urls.txt] [--max 4] [--do read|snapshot|query:...|eval:...] [--budget N] [--close] [--full] [--timeout 20s] [--json]")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"urls":  urls,
		"close": closeTabs,
		"full":  full,
	}
	if maxConc > 0 {
		callArgs["max"] = maxConc
	}
	if doAction != "" {
		callArgs["do"] = doAction
	}
	if budget > 0 {
		callArgs["budget"] = budget
	}
	if profileName != "" {
		callArgs["profile"] = profileName
	}
	if timeoutStr != "" {
		if d, err := time.ParseDuration(timeoutStr); err == nil && d > 0 {
			callArgs["timeout_ms"] = int(d.Milliseconds())
		}
	}

	data, err := daemon.Call(name, "visit", callArgs)
	if err != nil {
		return err
	}
	if jsonOut {
		fmt.Println(string(data))
		return nil
	}

	var res daemon.VisitResult
	if err := json.Unmarshal(data, &res); err != nil {
		fmt.Println(string(data))
		return nil
	}

	fmt.Printf("visit: %d total (%d ok, %d failed)\n", res.Count, res.Succeeded, res.Failed)
	if len(res.Baseline) > 0 {
		fmt.Printf("\n[shared baseline: %d region(s)]\n", len(res.Baseline))
		for _, b := range res.Baseline {
			fmt.Printf("--- %s (%d pages, cache %q) ---\n%s\n", b.Key, b.Count, b.Hash, b.Text)
		}
	}
	for i, r := range res.Results {
		fmt.Printf("\n[%d] %s\n", i+1, r.URL)
		if r.Error != "" {
			fmt.Printf("  ERROR: %s\n", r.Error)
			continue
		}
		if r.Title != "" || r.FinalURL != "" {
			fmt.Printf("  title: %s | final: %s\n", r.Title, r.FinalURL)
		}
		if len(r.InjectionWarnings) > 0 {
			fmt.Printf("  [SECURITY WARNING: suspected prompt injection (%s)]\n", strings.Join(r.InjectionWarnings, ", "))
		}
		if r.Digest != nil {
			if len(r.Digest.Headings) > 0 {
				fmt.Printf("  headings: %s\n", strings.Join(r.Digest.Headings, " | "))
			}
			if r.Digest.Summary != "" {
				fmt.Printf("  summary: %s\n", r.Digest.Summary)
			}
			if r.Digest.Truncated {
				fmt.Printf("  truncated: showing %d of %d chars (use --full for full text)\n", len([]rune(r.Digest.Summary)), r.Digest.TotalChars)
			}
		} else if r.Snapshot != nil {
			fmt.Print(r.Snapshot.Text())
		} else if r.Text != "" {
			fmt.Println(r.Text)
		} else if r.Data != nil {
			b, _ := json.Marshal(r.Data)
			fmt.Printf("  data: %s\n", string(b))
		}
	}
	return nil
}

func runBatch(args []string) error {
	for _, a := range args {
		if a == "--goal" || strings.HasSuffix(strings.ToLower(a), ".csv") {
			return runCSVBatch(args)
		}
	}
	var browserName, filePath, timeoutStr string
	var maxConc int
	var jsonOut bool
	var tasks []daemon.BatchTask

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--max":
			if i+1 < len(args) {
				maxConc, _ = strconv.Atoi(args[i+1])
				i++
			}
		case "--file":
			if i+1 < len(args) {
				filePath = args[i+1]
				i++
			}
		case "--timeout":
			if i+1 < len(args) {
				timeoutStr = args[i+1]
				i++
			}
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--json":
			jsonOut = true
		default:
			if strings.HasPrefix(args[i], "--max=") {
				maxConc, _ = strconv.Atoi(strings.TrimPrefix(args[i], "--max="))
			} else if strings.HasPrefix(args[i], "--file=") {
				filePath = strings.TrimPrefix(args[i], "--file=")
			} else if strings.HasPrefix(args[i], "--timeout=") {
				timeoutStr = strings.TrimPrefix(args[i], "--timeout=")
			} else if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				var t daemon.BatchTask
				if json.Unmarshal([]byte(args[i]), &t) == nil {
					tasks = append(tasks, t)
				}
			}
		}
	}

	var rawInput []byte
	if filePath != "" {
		b, err := os.ReadFile(filePath)
		if err != nil {
			return exit.New(exit.User, "read %s: %v", filePath, err)
		}
		rawInput = b
	} else if len(tasks) == 0 {
		if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			b, _ := io.ReadAll(os.Stdin)
			rawInput = b
		}
	}

	if len(rawInput) > 0 {
		trim := strings.TrimSpace(string(rawInput))
		if strings.HasPrefix(trim, "[") {
			_ = json.Unmarshal([]byte(trim), &tasks)
		} else {
			for _, line := range strings.Split(trim, "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				var t daemon.BatchTask
				if err := json.Unmarshal([]byte(line), &t); err != nil {
					return exit.New(exit.Usage, "invalid batch JSON line: %v", err)
				}
				tasks = append(tasks, t)
			}
		}
	}

	if len(tasks) == 0 {
		return exit.New(exit.Usage, "usage: bxw batch [--max 4] [--file tasks.jsonl] [--timeout 20s] [--json] <json-task>...")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}
	callArgs := map[string]any{
		"tasks": tasks,
	}
	if maxConc > 0 {
		callArgs["max"] = maxConc
	}
	if timeoutStr != "" {
		if d, err := time.ParseDuration(timeoutStr); err == nil && d > 0 {
			callArgs["timeout_ms"] = int(d.Milliseconds())
		}
	}

	data, err := daemon.Call(name, "batch", callArgs)
	if err != nil {
		return err
	}
	if jsonOut {
		fmt.Println(string(data))
		return nil
	}

	var res daemon.BatchResult
	if err := json.Unmarshal(data, &res); err != nil {
		fmt.Println(string(data))
		return nil
	}
	fmt.Printf("batch: %d total (%d ok, %d waiting_user, %d failed)\n", res.Count, res.Succeeded, res.Waiting, res.Failed)
	for _, r := range res.Results {
		fmt.Printf("\n[%d] status=%s do=%s tab=%s\n", r.Index+1, r.Status, r.Do, r.TabID)
		if r.Status == "waiting_user" {
			fmt.Printf("  WAITING_USER (%s): %s\n", r.Origin, r.Question)
			continue
		}
		if r.Error != "" {
			fmt.Printf("  ERROR: %s\n", r.Error)
			continue
		}
		if r.Digest != nil {
			fmt.Printf("  title: %s | %s\n  summary: %s\n", r.Digest.Title, r.Digest.URL, r.Digest.Summary)
		} else if r.Snapshot != nil {
			fmt.Print(r.Snapshot.Text())
		} else if r.Text != "" {
			fmt.Println(r.Text)
		} else if r.Data != nil {
			b, _ := json.Marshal(r.Data)
			fmt.Printf("  data: %s\n", string(b))
		}
	}
	return nil
}

func runResearch(args []string) error {
	var pos []string
	var browserName string
	var readPages, jsonOut bool
	var maxResults int

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--read":
			readPages = true
		case "--json":
			jsonOut = true
		case "--max-results":
			if i+1 < len(args) {
				maxResults, _ = strconv.Atoi(args[i+1])
				i++
			}
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--max-results=") {
				maxResults, _ = strconv.Atoi(strings.TrimPrefix(args[i], "--max-results="))
			} else if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	query := strings.TrimSpace(strings.Join(pos, " "))
	if query == "" {
		return exit.New(exit.Usage, "usage: bxw research <query> [--read] [--max-results 3] [--json] [--browser <name>]")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"query":       query,
		"read":        readPages,
		"max_results": maxResults,
	}
	data, err := daemon.Call(name, "research", callArgs)
	if err != nil {
		return err
	}
	if jsonOut {
		fmt.Println(string(data))
		return nil
	}

	var res daemon.ResearchResult
	if err := json.Unmarshal(data, &res); err != nil {
		fmt.Println(string(data))
		return nil
	}
	fmt.Printf("research (%s): %q\n%s\n", res.Engine, res.Query, res.Provenance)
	if len(res.InjectionWarnings) > 0 {
		fmt.Printf("[SECURITY WARNING: suspected prompt injection (%s)]\n", strings.Join(res.InjectionWarnings, ", "))
	}
	for i, h := range res.Hits {
		fmt.Printf("\n[%d] %s\n  %s\n", i+1, h.Title, h.URL)
		if h.Snippet != "" {
			fmt.Printf("  %s\n", h.Snippet)
		}
		if h.Digest != nil && h.Digest.Summary != "" {
			fmt.Printf("  digest: %s\n", h.Digest.Summary)
		}
		if h.Error != "" {
			fmt.Printf("  error: %s\n", h.Error)
		}
	}
	return nil
}

func runMode(args []string) error {
	var browserName string
	var pos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--browser" && i+1 < len(args) {
			browserName = args[i+1]
			i++
		} else if strings.HasPrefix(args[i], "--browser=") {
			browserName = strings.TrimPrefix(args[i], "--browser=")
		} else if !strings.HasPrefix(args[i], "-") {
			pos = append(pos, args[i])
		}
	}
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		data, err := daemon.Call(name, "get_mode", nil)
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	m, ok := perms.ParseMode(pos[0])
	if !ok {
		return exit.New(exit.Usage, "invalid mode %q (expected readonly, safe, auto, or yolo)", pos[0])
	}
	data, err := daemon.Call(name, "set_mode", map[string]any{"mode": string(m)})
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func runDialog(args []string) error {
	var pos []string
	var browserName string
	var promptText string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--text":
			if i+1 < len(args) {
				promptText = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--text=") {
				promptText = strings.TrimPrefix(args[i], "--text=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 2 {
		return exit.New(exit.Usage, "usage: bxw dialog <tab> <accept|dismiss> [--text <prompt>] [--browser <name>]")
	}

	tab := pos[0]
	action := pos[1]
	if action != "accept" && action != "dismiss" {
		return exit.New(exit.Validation, "dialog action must be 'accept' or 'dismiss'")
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	dialogArgs := map[string]any{
		"tab":    tab,
		"action": action,
	}
	if promptText != "" {
		dialogArgs["prompt_text"] = promptText
	}

	data, err := daemon.Call(name, "dialog", dialogArgs)
	if err != nil {
		return err
	}

	fmt.Printf("dialog %s -> handled\n", action)
	_ = data
	return nil
}

func runConsole(args []string) error {
	var pos []string
	var browserName, level string
	var limit int
	var noRedact bool

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-redact":
			noRedact = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--level":
			if i+1 < len(args) {
				level = args[i+1]
				i++
			}
		case "--limit":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &limit)
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--level=") {
				level = strings.TrimPrefix(args[i], "--level=")
			} else if strings.HasPrefix(args[i], "--limit=") {
				fmt.Sscanf(strings.TrimPrefix(args[i], "--limit="), "%d", &limit)
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw console <tab> [--level <info|warning|error>] [--limit <n>] [--browser <name>]")
	}

	tab := pos[0]
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	cArgs := map[string]any{"tab": tab}
	if noRedact {
		cArgs["no_redact"] = true
	}
	if level != "" {
		cArgs["level"] = level
	}
	if limit > 0 {
		cArgs["limit"] = limit
	}

	data, err := daemon.Call(name, "console", cArgs)
	if err != nil {
		return err
	}

	var logs []map[string]any
	if err := json.Unmarshal(data, &logs); err == nil {
		if len(logs) == 0 {
			fmt.Println("(no console messages)")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "TIME\tLEVEL\tMESSAGE\tLOCATION")
		for _, l := range logs {
			tStr, _ := l["t"].(string)
			if len(tStr) > 19 {
				tStr = tStr[11:19]
			}
			loc := ""
			if url, ok := l["url"].(string); ok && url != "" {
				line, _ := l["line"].(float64)
				loc = fmt.Sprintf("%s:%d", filepath.Base(url), int(line))
			}
			fmt.Fprintf(w, "%s\t%v\t%v\t%s\n", tStr, l["level"], l["text"], loc)
		}
		return w.Flush()
	}

	fmt.Println(string(data))
	return nil
}

func runNetwork(args []string) error {
	var pos []string
	var browserName, filter, reqID string
	var limit int
	var noRedact bool

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-redact":
			noRedact = true
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--filter":
			if i+1 < len(args) {
				filter = args[i+1]
				i++
			}
		case "--id":
			if i+1 < len(args) {
				reqID = args[i+1]
				i++
			}
		case "--limit":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &limit)
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--filter=") {
				filter = strings.TrimPrefix(args[i], "--filter=")
			} else if strings.HasPrefix(args[i], "--id=") {
				reqID = strings.TrimPrefix(args[i], "--id=")
			} else if strings.HasPrefix(args[i], "--limit=") {
				fmt.Sscanf(strings.TrimPrefix(args[i], "--limit="), "%d", &limit)
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw network <tab> [--filter <substr>] [--id <reqID>] [--limit <n>] [--browser <name>]")
	}

	tab := pos[0]
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	nArgs := map[string]any{"tab": tab}
	if noRedact {
		nArgs["no_redact"] = true
	}
	if filter != "" {
		nArgs["filter"] = filter
	}
	if reqID != "" {
		nArgs["request_id"] = reqID
	}
	if limit > 0 {
		nArgs["limit"] = limit
	}

	data, err := daemon.Call(name, "network", nArgs)
	if err != nil {
		return err
	}

	if reqID != "" {
		var detail map[string]any
		if err := json.Unmarshal(data, &detail); err == nil {
			pretty, _ := json.MarshalIndent(detail, "", "  ")
			fmt.Println(string(pretty))
			return nil
		}
		fmt.Println(string(data))
		return nil
	}

	var reqs []map[string]any
	if err := json.Unmarshal(data, &reqs); err == nil {
		if len(reqs) == 0 {
			fmt.Println("(no network requests captured)")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tMETHOD\tSTATUS\tTYPE\tDURATION\tURL")
		for _, r := range reqs {
			dur := "-"
			if ms, ok := r["ms"].(float64); ok {
				dur = fmt.Sprintf("%.0fms", ms)
			}
			status := "-"
			if st, ok := r["status"].(float64); ok && st > 0 {
				status = fmt.Sprintf("%.0f", st)
			}
			urlStr, _ := r["url"].(string)
			if len(urlStr) > 60 {
				urlStr = urlStr[:57] + "..."
			}
			fmt.Fprintf(w, "%v\t%v\t%s\t%v\t%s\t%s\n", r["id"], r["method"], status, r["type"], dur, urlStr)
		}
		return w.Flush()
	}

	fmt.Println(string(data))
	return nil
}

func runStorage(args []string) error {
	var pos []string
	var browserName string
	var noRedact bool

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--no-redact":
			noRedact = true
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw storage <tab> [--browser <name>] [--no-redact]")
	}

	tab := pos[0]
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{"tab": tab}
	if noRedact {
		callArgs["no_redact"] = true
	}

	data, err := daemon.Call(name, "storage", callArgs)
	if err != nil {
		return err
	}

	var res map[string]any
	if err := json.Unmarshal(data, &res); err == nil {
		pretty, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(pretty))
		return nil
	}

	fmt.Println(string(data))
	return nil
}

func runPerformance(args []string) error {
	var pos []string
	var browserName string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw performance <tab> [--browser <name>]")
	}

	tab := pos[0]
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "performance", map[string]any{"tab": tab})
	if err != nil {
		return err
	}

	var res map[string]any
	if err := json.Unmarshal(data, &res); err == nil {
		pretty, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(pretty))
		return nil
	}

	fmt.Println(string(data))
	return nil
}

func runEmulate(args []string) error {
	var pos []string
	var browserName, device, netCond, geo, media string
	var cpu float64

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--device":
			if i+1 < len(args) {
				device = args[i+1]
				i++
			}
		case "--network":
			if i+1 < len(args) {
				netCond = args[i+1]
				i++
			}
		case "--cpu":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%f", &cpu)
				i++
			}
		case "--geo":
			if i+1 < len(args) {
				geo = args[i+1]
				i++
			}
		case "--media":
			if i+1 < len(args) {
				media = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if strings.HasPrefix(args[i], "--device=") {
				device = strings.TrimPrefix(args[i], "--device=")
			} else if strings.HasPrefix(args[i], "--network=") {
				netCond = strings.TrimPrefix(args[i], "--network=")
			} else if strings.HasPrefix(args[i], "--cpu=") {
				fmt.Sscanf(strings.TrimPrefix(args[i], "--cpu="), "%f", &cpu)
			} else if strings.HasPrefix(args[i], "--geo=") {
				geo = strings.TrimPrefix(args[i], "--geo=")
			} else if strings.HasPrefix(args[i], "--media=") {
				media = strings.TrimPrefix(args[i], "--media=")
			} else if !strings.HasPrefix(args[i], "-") {
				pos = append(pos, args[i])
			}
		}
	}

	if len(pos) < 1 {
		return exit.New(exit.Usage, "usage: bxw emulate <tab> [--device <mobile|desktop|reset>] [--network <offline|slow3g|online|reset>] [--cpu <N>] [--geo <lat,lng|reset>] [--media <dark|light|reset>]")
	}

	tab := pos[0]
	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	callArgs := map[string]any{
		"tab": tab,
	}
	if device != "" {
		callArgs["device"] = device
	}
	if netCond != "" {
		callArgs["network"] = netCond
	}
	if cpu > 0 {
		callArgs["cpu"] = cpu
	}
	if geo != "" {
		callArgs["geo"] = geo
	}
	if media != "" {
		callArgs["media"] = media
	}

	if _, err := daemon.Call(name, "emulate", callArgs); err != nil {
		return err
	}

	fmt.Println("Emulation settings applied successfully.")
	return nil
}

func runPerms(args []string) error {
	if len(args) == 0 || args[0] == "list" {
		records := perms.Default().List()
		if len(records) == 0 {
			fmt.Println("(no permissions granted)")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ORIGIN\tCAPABILITY\tSTATE\tSCOPE\tEXPIRES")
		for _, r := range records {
			exp := "never"
			if !r.ExpiresAt.IsZero() {
				exp = r.ExpiresAt.Format("2006-01-02 15:04:05")
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.Origin, r.Capability, r.State, r.Scope, exp)
		}
		return w.Flush()
	}

	switch args[0] {
	case "grant":
		if len(args) < 3 {
			return exit.New(exit.Usage, "usage: bxw perms grant <origin> <capability> [--always]")
		}
		origin := args[1]
		capName := args[2]
		scope := perms.ScopeSession
		for _, a := range args[3:] {
			if a == "--always" {
				scope = perms.ScopeAlways
			}
		}
		// Persist the grant so it reaches the separate, long-running daemon
		// process that actually enforces it. A plain (session) grant used to be
		// written only to this short-lived CLI process's memory, so the daemon
		// never saw it and `mode auto` kept prompting/blocking despite the grant.
		var grantErr error
		if scope == perms.ScopeAlways {
			grantErr = perms.Default().Grant(origin, capName, perms.ScopeAlways, 0)
		} else {
			grantErr = perms.Default().GrantDurableTTL(origin, capName, 24*time.Hour)
		}
		if grantErr != nil {
			return exit.New(exit.Internal, "grant permission: %v", grantErr)
		}
		fmt.Printf("granted %s for %s (scope: %s)\n", capName, origin, scope)
		return nil

	case "revoke":
		if len(args) < 2 {
			return exit.New(exit.Usage, "usage: bxw perms revoke <origin> [capability]")
		}
		origin := args[1]
		capName := "*"
		if len(args) >= 3 {
			capName = args[2]
		}
		if err := perms.Default().Revoke(origin, capName); err != nil {
			return exit.New(exit.Internal, "revoke permission: %v", err)
		}
		fmt.Printf("revoked %s for %s\n", capName, origin)
		return nil

	case "trust-all":
		// Blanket-allow the soft capabilities on every site so routine browsing
		// (new-site navigation, downloads, unredacted reads) never prompts —
		// like Claude Code's auto-accept. Hard guardrails (form submit, purchase,
		// delete, credentials, eval, raw CDP) are deliberately NOT granted and
		// still require explicit confirmation on each site.
		soft := perms.SoftCapabilities()
		for _, c := range soft {
			if err := perms.Default().Grant("*", c, perms.ScopeAlways, 0); err != nil {
				return exit.New(exit.Internal, "trust-all: grant %s: %v", c, err)
			}
		}
		fmt.Printf("trust-all enabled: %s are now auto-allowed on every site.\n", strings.Join(soft, ", "))
		fmt.Printf("Hard guardrails (form submit, purchase, delete, credentials, eval, raw CDP) still prompt.\n")
		fmt.Printf("(Revert with: bxw perms untrust-all)\n")
		return nil

	case "untrust-all":
		if err := perms.Default().Revoke("*", "*"); err != nil {
			return exit.New(exit.Internal, "untrust-all: %v", err)
		}
		fmt.Printf("trust-all disabled: every site prompts again for gated capabilities.\n")
		return nil

	default:
		return exit.New(exit.Usage, "usage: bxw perms [list|grant|revoke|trust-all|untrust-all]")
	}
}

func runHistory(args []string) error {
	var browserName string
	var sinceStr, grepStr, profileStr string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--since":
			if i+1 < len(args) {
				sinceStr = args[i+1]
				i++
			}
		case "--grep":
			if i+1 < len(args) {
				grepStr = args[i+1]
				i++
			}
		case "--profile":
			if i+1 < len(args) {
				profileStr = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--since=") {
				sinceStr = strings.TrimPrefix(args[i], "--since=")
			} else if strings.HasPrefix(args[i], "--grep=") {
				grepStr = strings.TrimPrefix(args[i], "--grep=")
			} else if strings.HasPrefix(args[i], "--profile=") {
				profileStr = strings.TrimPrefix(args[i], "--profile=")
			} else if !strings.HasPrefix(args[i], "-") && browserName == "" {
				browserName = args[i]
			}
		}
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	filter := history.Filter{
		Grep:    grepStr,
		Profile: profileStr,
	}
	if sinceStr != "" {
		if t, err := time.Parse(time.RFC3339, sinceStr); err == nil {
			filter.Since = t
		} else if d, err := time.ParseDuration(sinceStr); err == nil {
			filter.Since = time.Now().Add(-d)
		}
	}

	entries, err := history.Query(name, filter)
	if err != nil {
		return exit.New(exit.Internal, "query history: %v", err)
	}
	if len(entries) == 0 {
		fmt.Println("(no history recorded)")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TIME\tPROFILE\tURL\tTITLE")
	for _, e := range entries {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Timestamp.Format("2006-01-02 15:04:05"), e.Profile, e.URL, e.Title)
	}
	return w.Flush()
}

func runContext(args []string) error {
	var sessionID string
	for i := 0; i < len(args); i++ {
		if args[i] == "--session" && i+1 < len(args) {
			sessionID = args[i+1]
			i++
		} else if strings.HasPrefix(args[i], "--session=") {
			sessionID = strings.TrimPrefix(args[i], "--session=")
		}
	}

	sc, err := contextmgr.LoadSession(sessionID)
	if err != nil {
		return exit.New(exit.Internal, "load context: %v", err)
	}
	fmt.Print(sc.Summary())
	return nil
}

func runRecall(args []string) error {
	var target, browserName, grepStr, sinceStr string
	limit := 20
	jsonOut := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--grep":
			if i+1 < len(args) {
				grepStr = args[i+1]
				i++
			}
		case "--since":
			if i+1 < len(args) {
				sinceStr = args[i+1]
				i++
			}
		case "--limit":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &limit)
				i++
			}
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--json":
			jsonOut = true
		default:
			if strings.HasPrefix(args[i], "--grep=") {
				grepStr = strings.TrimPrefix(args[i], "--grep=")
			} else if strings.HasPrefix(args[i], "--since=") {
				sinceStr = strings.TrimPrefix(args[i], "--since=")
			} else if strings.HasPrefix(args[i], "--limit=") {
				fmt.Sscanf(strings.TrimPrefix(args[i], "--limit="), "%d", &limit)
			} else if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") && target == "" {
				target = args[i]
			}
		}
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	sessionID := target
	tabID := ""
	if strings.HasPrefix(target, "tab-") || len(target) > 20 {
		tabID = target
	}

	cArgs := map[string]any{
		"session": sessionID,
		"tab":     tabID,
		"grep":    grepStr,
		"since":   sinceStr,
		"limit":   limit,
		"browser": name,
	}

	data, err := daemon.Call(name, "recall", cArgs)
	if err != nil {
		return err
	}

	if jsonOut {
		fmt.Println(string(data))
		return nil
	}

	var res daemon.RecallResult
	if err := json.Unmarshal(data, &res); err != nil {
		fmt.Println(string(data))
		return nil
	}

	fmt.Print(res.Text())
	return nil
}

func runDone(args []string) error {
	var sessionID, takeaway, browserName string
	jsonOut := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--takeaway":
			if i+1 < len(args) {
				takeaway = args[i+1]
				i++
			}
		case "--browser":
			if i+1 < len(args) {
				browserName = args[i+1]
				i++
			}
		case "--json":
			jsonOut = true
		default:
			if strings.HasPrefix(args[i], "--takeaway=") {
				takeaway = strings.TrimPrefix(args[i], "--takeaway=")
			} else if strings.HasPrefix(args[i], "--browser=") {
				browserName = strings.TrimPrefix(args[i], "--browser=")
			} else if !strings.HasPrefix(args[i], "-") && sessionID == "" {
				sessionID = args[i]
			}
		}
	}

	if sessionID == "" {
		sessionID = "default"
	}

	name, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}

	data, err := daemon.Call(name, "done", map[string]any{
		"session":  sessionID,
		"takeaway": takeaway,
	})
	if err != nil {
		return err
	}

	if jsonOut {
		fmt.Println(string(data))
		return nil
	}

	var res map[string]any
	if err := json.Unmarshal(data, &res); err == nil {
		fmt.Printf("session %q closed out\nTakeaway: %v\n", res["session_id"], res["takeaway"])
		return nil
	}

	fmt.Println(string(data))
	return nil
}

func runClean(args []string) error {
	all := false
	for _, a := range args {
		if a == "--all" {
			all = true
		}
	}

	count, bytes, err := cache.Clean()
	if err != nil {
		return exit.New(exit.Internal, "clean cache: %v", err)
	}
	fmt.Printf("cleaned cache: removed %d blobs (%.2f MB)\n", count, float64(bytes)/(1024*1024))

	p := osport.Current()
	dataRoot := p.DataRoot()

	// Clean stale top-level legacy files/directories in DataRoot
	if entries, err := os.ReadDir(dataRoot); err == nil {
		for _, e := range entries {
			name := e.Name()
			fullPath := filepath.Join(dataRoot, name)
			// Remove orphaned agent dirs (brave-agent, edge-agent, test-agent-*, etc.)
			if e.IsDir() {
				if strings.HasSuffix(name, "-agent") || strings.HasPrefix(name, "test-agent-") {
					_ = os.RemoveAll(fullPath)
				}
			} else {
				// Remove legacy top-level .lock, .sock, .log, .port files
				if strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, ".sock") ||
					strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".port") {
					_ = os.Remove(fullPath)
				}
			}
		}
	}

	// Clean stale files in run/ whose owning daemon is not running
	runDir := p.RunDir()
	if entries, err := os.ReadDir(runDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			fullPath := filepath.Join(runDir, name)
			// e.g. edge.sock, edge.lock, edge.port
			browserName := strings.Split(name, ".")[0]
			if !daemon.Running(browserName) {
				_ = os.Remove(fullPath)
			}
		}
	}

	if all {
		// Clean logs
		logsDir := p.LogsDir()
		if entries, err := os.ReadDir(logsDir); err == nil {
			for _, e := range entries {
				_ = os.Remove(filepath.Join(logsDir, e.Name()))
			}
		}
		// Clean state
		baseStateDir := filepath.Join(p.DataRoot(), "state")
		_ = os.RemoveAll(baseStateDir)
		_ = os.MkdirAll(baseStateDir, 0o755)
		fmt.Println("cleaned logs and transient tab states")
	}
	return nil
}

func runStop(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw stop <browser>")
	}
	if _, err := daemon.Call(args[0], "stop", nil); err != nil {
		return exit.New(exit.Upstream, "%v", err)
	}
	fmt.Printf("stopped daemon for %s\n", args[0])
	return nil
}

func runUI(args []string) error {
	var browserFlag string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		browserFlag = args[0]
	}
	name, err := resolveBrowser(browserFlag)
	if err != nil {
		return err
	}
	if _, err := daemon.Call(name, "attention", map[string]any{
		"title":  "bxw — Browser Assistant",
		"reason": "Command bar reopened.",
		"urgent": false,
	}); err != nil {
		return exit.New(exit.Upstream, "%v", err)
	}
	fmt.Printf("opened command bar for %s\n", name)
	return nil
}

func runAssert(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw assert <tab> [--text t] [--selector s] [--url u] [--count n] [--snapshot f] [--update]")
	}
	tabID := args[0]
	payload := map[string]any{"tab": tabID}
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--text":
			if i+1 < len(args) {
				i++
				payload["text"] = args[i]
			}
		case "--selector":
			if i+1 < len(args) {
				i++
				payload["selector"] = args[i]
			}
		case "--url":
			if i+1 < len(args) {
				i++
				payload["url"] = args[i]
			}
		case "--count":
			if i+1 < len(args) {
				i++
				n, err := strconv.Atoi(args[i])
				if err != nil {
					return exit.New(exit.Validation, "invalid --count %q", args[i])
				}
				payload["count"] = n
			}
		case "--snapshot":
			if i+1 < len(args) {
				i++
				payload["snapshot"] = args[i]
			}
		case "--update":
			payload["update"] = true
		default:
			return exit.New(exit.Usage, "unknown assert flag %q", args[i])
		}
	}
	bName, err := resolveBrowser("")
	if err != nil {
		return err
	}
	data, err := daemon.Call(bName, "assert", payload)
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func runRecord(args []string) error {
	var tabID, outPath string
	stopRec := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--out":
			if i+1 < len(args) {
				i++
				outPath = args[i]
			}
		case "--stop":
			stopRec = true
		default:
			if !strings.HasPrefix(args[i], "-") && tabID == "" {
				tabID = args[i]
			}
		}
	}
	bName, err := resolveBrowser("")
	if err != nil {
		return err
	}
	data, err := daemon.Call(bName, "record", map[string]any{
		"tab":  tabID,
		"out":  outPath,
		"stop": stopRec,
	})
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func runReplay(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw replay <flow.json> [--tab <t>]")
	}
	var flowPath, tabID string
	for i := 0; i < len(args); i++ {
		if args[i] == "--tab" && i+1 < len(args) {
			i++
			tabID = args[i]
		} else if !strings.HasPrefix(args[i], "-") && flowPath == "" {
			flowPath = args[i]
		}
	}
	if flowPath == "" {
		return exit.New(exit.Usage, "usage: bxw replay <flow.json> [--tab <t>]")
	}
	bName, err := resolveBrowser("")
	if err != nil {
		return err
	}
	data, err := daemon.Call(bName, "replay", map[string]any{
		"tab":  tabID,
		"path": flowPath,
	})
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

func runMonitor(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw monitor <list|show <name>|reset <name>|diff <name> <file.json|-> [--quiet]>")
	}
	switch args[0] {
	case "list":
		states, err := monitor.List()
		if err != nil {
			return exit.New(exit.Internal, "list monitors: %v", err)
		}
		if len(states) == 0 {
			fmt.Println("(no saved monitors)")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tITEMS\tUPDATED")
		for _, st := range states {
			fmt.Fprintf(w, "%s\t%d\t%s\n", st.Name, len(st.Items), st.UpdatedAt.Format(time.RFC3339))
		}
		return w.Flush()

	case "show":
		if len(args) < 2 {
			return exit.New(exit.Usage, "usage: bxw monitor show <name>")
		}
		st, existed, err := monitor.Load(args[1])
		if err != nil {
			return exit.New(exit.Internal, "load monitor: %v", err)
		}
		if !existed {
			return exit.New(exit.NotFound, "monitor %q not found", args[1])
		}
		raw, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(raw))
		return nil

	case "reset":
		if len(args) < 2 {
			return exit.New(exit.Usage, "usage: bxw monitor reset <name>")
		}
		if err := monitor.Reset(args[1]); err != nil {
			return exit.New(exit.Internal, "reset monitor: %v", err)
		}
		fmt.Printf("reset monitor %s\n", args[1])
		return nil

	case "diff":
		if len(args) < 3 {
			return exit.New(exit.Usage, "usage: bxw monitor diff <name> <file.json|-> [--quiet]")
		}
		name := args[1]
		src := args[2]
		quiet := false
		for _, a := range args[3:] {
			if a == "--quiet" || a == "-q" {
				quiet = true
			}
		}
		var raw []byte
		var err error
		if src == "-" {
			raw, err = io.ReadAll(os.Stdin)
		} else {
			raw, err = os.ReadFile(src)
		}
		if err != nil {
			return exit.New(exit.User, "read monitor items: %v", err)
		}
		var items []monitor.Item
		if err := json.Unmarshal(raw, &items); err != nil {
			return exit.New(exit.Validation, "parse monitor items JSON: %v", err)
		}
		res, err := monitor.DiffAndSave(name, items)
		if err != nil {
			return exit.New(exit.Internal, "monitor diff: %v", err)
		}
		if quiet && !res.HasChanges {
			return nil
		}
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
		return nil

	default:
		return exit.New(exit.Usage, "unknown monitor subcommand %q (want: list|show|reset|diff)", args[0])
	}
}

func runExtract(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw extract <tab> [--ref <r>] [--as table|links|cards] [--limit N] [-o out.csv]")
	}
	tabID := args[0]
	// Default "auto": the daemon picks table or cards from the DOM, so a bare
	// `bxw extract <tab>` works on card/div layouts instead of returning an empty
	// table. Mode is selected with --as (not --mode): the global --mode flag is the
	// operating mode and is stripped before this handler runs, so it would shadow
	// an extract --mode. --mode is still accepted here for anyone who reaches it.
	mode := "auto"
	ref := ""
	limit := 50
	outFile := ""
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--ref":
			if i+1 < len(args) {
				i++
				ref = args[i]
			}
		case "--as", "--mode":
			if i+1 < len(args) {
				i++
				mode = args[i]
			}
		case "--limit":
			if i+1 < len(args) {
				i++
				if n, err := strconv.Atoi(args[i]); err == nil {
					limit = n
				}
			}
		case "-o", "--out":
			if i+1 < len(args) {
				i++
				outFile = args[i]
			}
		}
	}
	bName, err := resolveBrowser("")
	if err != nil {
		return err
	}
	data, err := daemon.Call(bName, "extract", map[string]any{
		"tab":   tabID,
		"ref":   ref,
		"mode":  mode,
		"limit": limit,
	})
	if err != nil {
		return err
	}
	if outFile != "" && strings.HasSuffix(strings.ToLower(outFile), ".csv") {
		var res daemon.ExtractResult
		if err := json.Unmarshal(data, &res); err != nil {
			return exit.New(exit.Internal, "parse extract output: %v", err)
		}
		if err := writeExtractCSV(outFile, res.Rows); err != nil {
			return exit.New(exit.Internal, "write csv %s: %v", outFile, err)
		}
		fmt.Printf("wrote %d row(s) to %s\n", len(res.Rows), outFile)
		return nil
	}
	if outFile != "" {
		if err := os.WriteFile(outFile, data, 0o644); err != nil {
			return exit.New(exit.Internal, "write %s: %v", outFile, err)
		}
		fmt.Printf("wrote extract JSON to %s\n", outFile)
		return nil
	}
	fmt.Println(string(data))
	return nil
}

func writeExtractCSV(path string, rows []map[string]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if len(rows) == 0 {
		w.Flush()
		return w.Error()
	}
	colSet := map[string]bool{}
	for _, r := range rows {
		for k := range r {
			colSet[k] = true
		}
	}
	cols := make([]string, 0, len(colSet))
	for k := range colSet {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	_ = w.Write(cols)
	for _, r := range rows {
		rec := make([]string, len(cols))
		for i, c := range cols {
			rec[i] = r[c]
		}
		_ = w.Write(rec)
	}
	w.Flush()
	return w.Error()
}

func runCSVBatch(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw batch <file.csv> --goal <prompt> [--batch-size 5] [--monitor <name>] [--out results.csv]")
	}
	csvPath := ""
	goal := "Process each row in the browser"
	batchSize := 5
	monName := ""
	outPath := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--goal":
			if i+1 < len(args) {
				i++
				goal = args[i]
			}
		case "--batch-size":
			if i+1 < len(args) {
				i++
				if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
					batchSize = n
				}
			}
		case "--monitor":
			if i+1 < len(args) {
				i++
				monName = args[i]
			}
		case "--out", "-o":
			if i+1 < len(args) {
				i++
				outPath = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") && csvPath == "" {
				csvPath = args[i]
			}
		}
	}
	if csvPath == "" {
		return exit.New(exit.Usage, "batch requires a <file.csv> path")
	}
	summary, err := orchestrator.RunCSVBatch(context.Background(), orchestrator.BatchConfig{
		CSVPath:     csvPath,
		Goal:        goal,
		BatchSize:   batchSize,
		MonitorName: monName,
		OutCSVPath:  outPath,
	})
	if err != nil {
		return exit.New(exit.User, "batch failed: %v", err)
	}
	raw, _ := json.MarshalIndent(summary, "", "  ")
	fmt.Println(string(raw))
	return nil
}

func runMacro(args []string) error {
	if len(args) < 1 {
		return exit.New(exit.Usage, "usage: bxw macro <list|save <name> <flow.json>|run <name> [--var k=v] [--tab <t>]>")
	}
	bName, err := resolveBrowser("")
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		data, err := daemon.Call(bName, "macro", map[string]any{"action": "list"})
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	case "save":
		if len(args) < 3 {
			return exit.New(exit.Usage, "usage: bxw macro save <name> <flow.json>")
		}
		data, err := daemon.Call(bName, "macro", map[string]any{
			"action": "save",
			"name":   args[1],
			"path":   args[2],
		})
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	case "run":
		if len(args) < 2 {
			return exit.New(exit.Usage, "usage: bxw macro run <name> [--var k=v] [--tab <t>]")
		}
		name := args[1]
		tabID := ""
		vars := map[string]any{}
		for i := 2; i < len(args); i++ {
			switch args[i] {
			case "--tab":
				if i+1 < len(args) {
					i++
					tabID = args[i]
				}
			case "--var":
				if i+1 < len(args) {
					i++
					if kv := strings.SplitN(args[i], "=", 2); len(kv) == 2 {
						vars[kv[0]] = kv[1]
					}
				}
			}
		}
		data, err := daemon.Call(bName, "macro", map[string]any{
			"action": "run",
			"name":   name,
			"tab":    tabID,
			"vars":   vars,
		})
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	default:
		return exit.New(exit.Usage, "unknown macro subcommand %q (want: list|save|run)", args[0])
	}
}

func runDaemon(args []string) error {
	name := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--browser" && i+1 < len(args) {
			name = args[i+1]
			i++
		}
	}
	if name == "" {
		return exit.New(exit.Usage, "__daemon requires --browser <name>")
	}
	return daemon.Run(name)
}

func resolveBrowser(flag string) (string, error) {
	if flag != "" {
		if _, ok := browser.Find(flag); !ok {
			return "", exit.New(exit.NotFound, "browser %q not found (try: bxw list browsers)", flag)
		}
		return flag, nil
	}
	cfgDefault := strings.ToLower(strings.TrimSpace(config.Load().DefaultBrowser))
	if cfgDefault != "" {
		if _, ok := browser.Find(cfgDefault); ok && daemon.Running(cfgDefault) {
			return cfgDefault, nil
		}
	}
	if daemon.Running("chrome") {
		return "chrome", nil
	}
	bs := browser.Installed()
	for _, b := range bs {
		if daemon.Running(b.Name) {
			return b.Name, nil
		}
	}
	if cfgDefault != "" {
		if _, ok := browser.Find(cfgDefault); ok {
			return cfgDefault, nil
		}
	}
	if _, ok := browser.Find("chrome"); ok {
		return "chrome", nil
	}
	if len(bs) > 0 {
		return bs[0].Name, nil
	}
	return "", exit.New(exit.NotFound, "no supported Chromium browser found")
}

func browserFlag(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "--browser" && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], "--browser=") {
			return strings.TrimPrefix(args[i], "--browser=")
		}
		if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return ""
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func runForm(args []string) error {
	if len(args) < 2 {
		return exit.New(exit.Usage, "usage: bxw form inspect <tab> | bxw form fill <tab> --data <json> [--overwrite]")
	}
	sub := args[0]
	rest := args[1:]
	var tab, browserName, dataJSON string
	overwrite := false
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--browser", "-b":
			if i+1 < len(rest) {
				i++
				browserName = rest[i]
			}
		case "--data":
			if i+1 < len(rest) {
				i++
				dataJSON = rest[i]
			}
		case "--overwrite":
			overwrite = true
		default:
			if !strings.HasPrefix(rest[i], "-") && tab == "" {
				tab = rest[i]
			}
		}
	}
	if tab == "" {
		return exit.New(exit.Usage, "form %s requires <tab>", sub)
	}
	bName, err := resolveBrowser(browserName)
	if err != nil {
		return err
	}
	switch sub {
	case "inspect":
		out, err := daemon.Call(bName, "form_inspect", map[string]any{"tab": tab})
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	case "fill":
		if dataJSON == "" {
			return exit.New(exit.Usage, "form fill requires --data <json>")
		}
		out, err := daemon.Call(bName, "form_fill", map[string]any{
			"tab":       tab,
			"data":      dataJSON,
			"overwrite": overwrite,
		})
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	default:
		return exit.New(exit.Usage, "unknown form subcommand %q (use inspect or fill)", sub)
	}
}

func runDo(args []string) error {
	var goal, urlsCSV, resumeID, domain string
	autoMode := false
	resume := false
	concurrency := 3
	maxSteps := 10
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--auto":
			autoMode = true
		case "--resume":
			resume = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				resumeID = args[i]
			}
		case "--urls":
			if i+1 < len(args) {
				i++
				urlsCSV = args[i]
			}
		case "--domain":
			if i+1 < len(args) {
				i++
				domain = args[i]
			}
		case "--concurrency":
			if i+1 < len(args) {
				i++
				if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
					concurrency = n
				}
			}
		case "--max-steps":
			if i+1 < len(args) {
				i++
				if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
					maxSteps = n
				}
			}
		default:
			if !strings.HasPrefix(args[i], "-") && goal == "" {
				goal = args[i]
			}
		}
	}

	if autoMode {
		for _, capName := range []string{perms.CapDownload, perms.CapCrossOriginNav, perms.CapUpload} {
			if perms.AutoModeAllowed(capName) {
				_ = perms.Default().Grant("about:blank", capName, perms.ScopeSession, 0)
			}
		}
	}

	if !resume && goal == "" {
		return exit.New(exit.Usage, "usage: bxw do \"<goal>\" [--auto] [--urls u1,u2,...] [--concurrency 3] [--max-steps 10] | bxw do --resume [id]")
	}

	// `bxw do` drives the browser through the agy CLI; discover it once and wire the
	// orchestrator hooks so the planner/worker/sub-agent fallbacks actually have a backend.
	// Without this, RunBatchLedger would fail every item with "agy CLI not found".
	agyPath := daemon.FindAgyCLI()
	if agyPath == "" {
		return exit.New(exit.NotFound, "bxw do needs the agy CLI, but it was not found on PATH or in %%LOCALAPPDATA%%\\agy\\bin — install agy or add it to PATH")
	}
	hooks := daemon.OrchestratorHooks(agyPath)

	if resume {
		ledger, err := orchestrator.LoadLedger(resumeID)
		if err != nil {
			return exit.New(exit.NotFound, "load ledger %q: %v", resumeID, err)
		}
		if autoMode {
			ledger.AutoMode = true
		}
		ledger.Concurrency = concurrency
		rep, err := orchestrator.RunBatchLedger(context.Background(), hooks, ledger, func(tally string) {
			fmt.Println(tally)
		})
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(raw))
		return nil
	}

	if urlsCSV != "" {
		parts := strings.Split(urlsCSV, ",")
		var items []orchestrator.LedgerItem
		for idx, u := range parts {
			u = strings.TrimSpace(u)
			if u != "" {
				items = append(items, orchestrator.LedgerItem{
					ID:     fmt.Sprintf("item-%d", idx+1),
					URL:    u,
					Status: "pending",
				})
			}
		}
		ledger := &orchestrator.BatchLedger{
			Goal:        goal,
			Domain:      domain,
			AutoMode:    autoMode,
			Concurrency: concurrency,
			Items:       items,
		}
		rep, err := orchestrator.RunBatchLedger(context.Background(), hooks, ledger, func(tally string) {
			fmt.Println(tally)
		})
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(raw))
		return nil
	}

	_ = maxSteps
	plan, err := orchestrator.BuildPlan(context.Background(), hooks, goal, "", "", "")
	if err != nil {
		return err
	}
	res, _ := orchestrator.ExecutePlan(context.Background(), hooks, goal, plan, 0, nil, nil)
	out, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(out))
	return nil
}

func runDev(args []string) error {
	if len(args) == 0 || args[0] == "status" {
		fmt.Printf("dev_mode = %t (allows localhost/127.0.0.1 navigation + devtools telemetry)\n", config.IsDevMode())
		return nil
	}
	switch args[0] {
	case "on", "enable":
		if err := config.SetDevMode(true); err != nil {
			return err
		}
		fmt.Println("dev_mode enabled (localhost allowed)")
		return nil
	case "off", "disable":
		if err := config.SetDevMode(false); err != nil {
			return err
		}
		fmt.Println("dev_mode disabled")
		return nil
	case "report":
		var tab, browserName string
		for i := 1; i < len(args); i++ {
			if (args[i] == "--browser" || args[i] == "-b") && i+1 < len(args) {
				i++
				browserName = args[i]
			} else if !strings.HasPrefix(args[i], "-") && tab == "" {
				tab = args[i]
			}
		}
		if tab == "" {
			return exit.New(exit.Usage, "usage: bxw dev report <tab>")
		}
		bName, err := resolveBrowser(browserName)
		if err != nil {
			return err
		}
		raw, err := daemon.Call(bName, "dev_report", map[string]any{"tab": tab})
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	case "sweep":
		var tab, browserName, baseURL, routesCSV string
		mobile := false
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--browser", "-b":
				if i+1 < len(args) {
					i++
					browserName = args[i]
				}
			case "--base":
				if i+1 < len(args) {
					i++
					baseURL = args[i]
				}
			case "--routes":
				if i+1 < len(args) {
					i++
					routesCSV = args[i]
				}
			case "--mobile":
				mobile = true
			default:
				if !strings.HasPrefix(args[i], "-") && tab == "" {
					tab = args[i]
				}
			}
		}
		if tab == "" || baseURL == "" {
			return exit.New(exit.Usage, "usage: bxw dev sweep <tab> --base <url> --routes /,/app [--mobile]")
		}
		bName, err := resolveBrowser(browserName)
		if err != nil {
			return err
		}
		raw, err := daemon.Call(bName, "dev_sweep", map[string]any{
			"tab":      tab,
			"base_url": baseURL,
			"routes":   routesCSV,
			"mobile":   mobile,
		})
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	case "watch":
		var tab, browserName, consoleLvl, netMode, monitorName string
		checkLayout, quiet, jsonOut := false, false, false
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--browser", "-b":
				if i+1 < len(args) {
					i++
					browserName = args[i]
				}
			case "--console":
				if i+1 < len(args) {
					i++
					consoleLvl = args[i]
				}
			case "--network":
				if i+1 < len(args) {
					i++
					netMode = args[i]
				}
			case "--monitor":
				if i+1 < len(args) {
					i++
					monitorName = args[i]
				}
			case "--layout":
				checkLayout = true
			case "--quiet":
				quiet = true
			case "--json":
				jsonOut = true
			default:
				if !strings.HasPrefix(args[i], "-") && tab == "" {
					tab = args[i]
				}
			}
		}
		if tab == "" {
			return exit.New(exit.Usage, "usage: bxw dev watch <tab> [--console errors|warnings|all] [--network failures|all] [--layout] [--quiet] [--json]")
		}
		bName, err := resolveBrowser(browserName)
		if err != nil {
			return err
		}
		raw, err := daemon.Call(bName, "dev_watch_poll", map[string]any{
			"tab":     tab,
			"console": consoleLvl,
			"network": netMode,
			"layout":  checkLayout,
			"quiet":   quiet,
			"monitor": monitorName,
		})
		if err != nil {
			return err
		}
		var res daemon.DevWatchResult
		if json.Unmarshal(raw, &res) == nil && !jsonOut {
			if quiet && !res.Changed {
				return nil
			}
			fmt.Printf("[%s] %s (%s)\n", time.Now().Format("15:04:05"), res.Summary, res.URL)
			for _, e := range res.ConsoleErrors {
				fmt.Printf("  console: %v\n", e["text"])
			}
			for _, nf := range res.NetworkFailures {
				fmt.Printf("  network %v: %v\n", nf["status"], nf["url"])
			}
			return nil
		}
		fmt.Println(string(raw))
		return nil
	default:
		return exit.New(exit.Usage, "usage: bxw dev <on|off|status|report <tab>|sweep <tab>|watch <tab>>")
	}
}

func runAPI(args []string) error {
	if len(args) == 0 {
		return exit.New(exit.Usage, "usage: bxw api <tab> <METHOD> <url> [flags] | bxw api replay <tab> <reqID> | bxw api collection <list|run|rm>")
	}
	switch args[0] {
	case "collection":
		if len(args) < 2 || args[1] == "list" {
			names, err := daemon.ListAPICollections()
			if err != nil {
				return err
			}
			out, _ := json.MarshalIndent(names, "", "  ")
			fmt.Println(string(out))
			return nil
		}
		switch args[1] {
		case "rm", "remove":
			if len(args) < 3 {
				return exit.New(exit.Usage, "usage: bxw api collection rm <name>")
			}
			return daemon.RemoveAPICollection(args[2])
		case "run":
			if len(args) < 3 {
				return exit.New(exit.Usage, "usage: bxw api collection run <name> [--tab <t>]")
			}
			items, err := daemon.LoadAPICollection(args[2])
			if err != nil {
				return err
			}
			var tab, browserName string
			for i := 3; i < len(args); i++ {
				if args[i] == "--tab" && i+1 < len(args) {
					i++
					tab = args[i]
				} else if (args[i] == "--browser" || args[i] == "-b") && i+1 < len(args) {
					i++
					browserName = args[i]
				}
			}
			bName, err := resolveBrowser(browserName)
			if err != nil {
				return err
			}
			var results []any
			for _, it := range items {
				raw, err := daemon.Call(bName, "api", map[string]any{
					"tab":     tab,
					"method":  it.Method,
					"url":     it.URL,
					"headers": it.Headers,
					"query":   it.Query,
					"body":    it.Body,
					"in_page": it.InPage,
					"raw":     it.Raw,
				})
				if err != nil {
					results = append(results, map[string]any{"url": it.URL, "error": err.Error()})
				} else {
					var v any
					_ = json.Unmarshal(raw, &v)
					results = append(results, v)
				}
			}
			out, _ := json.MarshalIndent(results, "", "  ")
			fmt.Println(string(out))
			return nil
		default:
			return exit.New(exit.Usage, "usage: bxw api collection <list|run|rm>")
		}
	case "replay":
		if len(args) < 3 {
			return exit.New(exit.Usage, "usage: bxw api replay <tab> <reqID> [--body <json>] [--raw]")
		}
		tab, reqID := args[1], args[2]
		var body, browserName string
		rawMode := false
		for i := 3; i < len(args); i++ {
			switch args[i] {
			case "--body":
				if i+1 < len(args) {
					i++
					body = args[i]
				}
			case "--raw":
				rawMode = true
			case "--browser", "-b":
				if i+1 < len(args) {
					i++
					browserName = args[i]
				}
			}
		}
		bName, err := resolveBrowser(browserName)
		if err != nil {
			return err
		}
		out, err := daemon.Call(bName, "api_replay", map[string]any{
			"tab":    tab,
			"req_id": reqID,
			"body":   body,
			"raw":    rawMode,
		})
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	default:
		if len(args) < 3 {
			return exit.New(exit.Usage, "usage: bxw api <tab> <METHOD> <url> [--header K:V] [--body json|@file] [--query k=v] [--in-page|--raw] [--save name]")
		}
		tab, method, targetURL := args[0], args[1], args[2]
		headers := map[string]string{}
		query := map[string]string{}
		var body, saveAs, browserName string
		inPage, rawMode := true, false
		for i := 3; i < len(args); i++ {
			switch args[i] {
			case "--header":
				if i+1 < len(args) {
					i++
					if idx := strings.IndexByte(args[i], ':'); idx > 0 {
						headers[strings.TrimSpace(args[i][:idx])] = strings.TrimSpace(args[i][idx+1:])
					}
				}
			case "--query":
				if i+1 < len(args) {
					i++
					if idx := strings.IndexByte(args[i], '='); idx > 0 {
						query[strings.TrimSpace(args[i][:idx])] = strings.TrimSpace(args[i][idx+1:])
					}
				}
			case "--body":
				if i+1 < len(args) {
					i++
					body = args[i]
					if strings.HasPrefix(body, "@") {
						b, rerr := os.ReadFile(strings.TrimPrefix(body, "@"))
						if rerr != nil {
							return exit.New(exit.User, "read body file: %v", rerr)
						}
						body = string(b)
					}
				}
			case "--save":
				if i+1 < len(args) {
					i++
					saveAs = args[i]
				}
			case "--raw":
				rawMode = true
				inPage = false
			case "--in-page":
				inPage = true
				rawMode = false
			case "--browser", "-b":
				if i+1 < len(args) {
					i++
					browserName = args[i]
				}
			}
		}
		bName, err := resolveBrowser(browserName)
		if err != nil {
			return err
		}
		out, err := daemon.Call(bName, "api", map[string]any{
			"tab":     tab,
			"method":  method,
			"url":     targetURL,
			"headers": headers,
			"query":   query,
			"body":    body,
			"in_page": inPage,
			"raw":     rawMode,
			"save":    saveAs,
		})
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	}
}

func executeCronJob(ctx context.Context, job cron.Job) (cron.RunResult, error) {
	bName := job.Browser
	if bName == "" {
		bName = "chrome"
	}
	if _, err := daemon.Call(bName, "launch", map[string]any{
		"headless": job.Headless,
		"url":      job.URL,
	}); err != nil {
		return cron.RunResult{Status: "error", Summary: err.Error()}, err
	}
	plan, err := orchestrator.BuildPlan(ctx, orchestrator.Hooks{}, job.Goal, job.URL, "", "")
	if err != nil {
		return cron.RunResult{Status: "error", Summary: err.Error()}, err
	}
	res, _ := orchestrator.ExecutePlan(ctx, orchestrator.Hooks{}, job.Goal, plan, 0, nil, nil)
	changed := !strings.Contains(strings.ToUpper(res.Detail), "NO_CHANGE")
	status := "ok"
	if res.Kind == "error" {
		status = "error"
	} else if !changed && job.Quiet {
		status = "no_change"
	}
	return cron.RunResult{Status: status, Summary: res.Detail, Changed: changed}, nil
}

func runCron(args []string) error {
	if len(args) == 0 || args[0] == "list" {
		jobs, err := cron.List()
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(jobs, "", "  ")
		fmt.Println(string(out))
		return nil
	}
	switch args[0] {
	case "add":
		var j cron.Job
		j.Browser = "chrome"
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--name":
				if i+1 < len(args) {
					i++
					j.Name = args[i]
				}
			case "--schedule":
				if i+1 < len(args) {
					i++
					j.Schedule = args[i]
				}
			case "--goal":
				if i+1 < len(args) {
					i++
					j.Goal = args[i]
				}
			case "--url":
				if i+1 < len(args) {
					i++
					j.URL = args[i]
				}
			case "--browser":
				if i+1 < len(args) {
					i++
					j.Browser = args[i]
				}
			case "--monitor":
				if i+1 < len(args) {
					i++
					j.MonitorName = args[i]
				}
			case "--webhook":
				if i+1 < len(args) {
					i++
					j.WebhookURL = args[i]
				}
			case "--headless":
				j.Headless = true
			case "--auto":
				j.AutoMode = true
			case "--quiet":
				j.Quiet = true
			}
		}
		added, err := cron.Add(j)
		if err != nil {
			return exit.New(exit.Validation, "%v", err)
		}
		out, _ := json.MarshalIndent(added, "", "  ")
		fmt.Println(string(out))
		return nil
	case "remove", "rm":
		if len(args) < 2 {
			return exit.New(exit.Usage, "usage: bxw cron remove <id-or-name>")
		}
		ok, err := cron.Remove(args[1])
		if err != nil {
			return err
		}
		if !ok {
			return exit.New(exit.NotFound, "cron job %q not found", args[1])
		}
		fmt.Printf("removed %s\n", args[1])
		return nil
	case "run":
		if len(args) < 2 {
			return exit.New(exit.Usage, "usage: bxw cron run <id-or-name>")
		}
		res, err := cron.RunJob(context.Background(), args[1], executeCronJob)
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
		return nil
	case "daemon":
		addr := ":8080"
		for i := 1; i < len(args); i++ {
			if args[i] == "--addr" && i+1 < len(args) {
				i++
				addr = args[i]
			}
		}
		if envPort := os.Getenv("PORT"); envPort != "" && addr == ":8080" {
			addr = ":" + envPort
		}
		fmt.Printf("bxw cron daemon listening on %s (/healthz, /jobs, /run?id=...)\n", addr)
		return cron.Serve(context.Background(), addr, executeCronJob)
	default:
		return exit.New(exit.Usage, "usage: bxw cron <list|add|remove|run|daemon>")
	}
}
