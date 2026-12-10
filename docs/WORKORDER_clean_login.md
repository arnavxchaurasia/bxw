# Workorder: Clean Non-CDP `bxw login` for Google/OAuth Sign-In (`bxw`)

## Goal
Google's sign-in page rejects browsers started with `--remote-debugging-port` (`"This browser or app may not be secure"`).
Update `bxw login <browser> [url] [--wait] [--cdp]` so that by default it launches the persistent profile **without** `--remote-debugging-port` (so Google/OAuth logins succeed cleanly), while saving all cookies/sessions into `%LOCALAPPDATA%\bxw\profiles\<browser>` for future `bxw launch` runs.

---

## Step 1: Update `runLogin` (`internal/app/app.go`)
1. Support flags:
   - `--wait`: wait until the user closes the login browser window before exiting.
   - `--cdp`: opt-in to the old `daemon.Call(..., "launch")` behavior if CDP is explicitly needed during login.
2. Validate `targetURL` using `safety.ValidateNavigationURL(targetURL, true)` (default `"https://accounts.google.com"` if no URL arg is given, or keep `"https://google.com"` / `"https://accounts.google.com"` — use `"https://accounts.google.com"`).
3. When `!--cdp` (the new default):
   - Stop any active daemon for `b.Name` (`_, _ = daemon.Call(b.Name, "stop", nil)`) and ensure no stale process holds the profile lock (`_, _ = osport.Current().KillByProfileDir(osport.Current().ProfileDir(b.Name))`? Wait: only if `daemon.Call("stop")` ran or `cdpFromProfile` was active — calling `daemon.Call(b.Name, "stop", nil)` already runs `teardownBrowser`, which is clean and safe!).
   - Build args **without** `--remote-debugging-port`:
     ```go
     profileDir := osport.Current().ProfileDir(b.Name)
     _ = os.MkdirAll(profileDir, 0o755)
     args := []string{
         "--user-data-dir=" + profileDir,
         "--no-first-run",
         "--no-default-browser-check",
         "--new-window",
         targetURL,
     }
     ```
   - If `--wait`: run `cmd := exec.Command(b.Exe, args...); _ = cmd.Run()` (blocks until the user closes the login window).
   - Else: call `osport.Current().SpawnDetached(b.Exe, args)`.
   - Print:
     `"Opened %s cleanly (without CDP) at %s.\nSign into Google/your accounts, then close the browser window. Future bxw runs will reuse this session.\n"`

## Step 2: Suppress `navigator.webdriver` on Normal Launch (`internal/daemon/cdp.go`)
In `(d *Daemon) launch(...)`, add `"--disable-blink-features=AutomationControlled"` to `args` so `navigator.webdriver` is not exposed as `true` on regular sites.

## Step 3: Verification
```powershell
go test -count=1 ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
$env:GOOS="darwin"; go vet ./...; Remove-Item Env:GOOS
go build -o bxw_new.exe .
```
