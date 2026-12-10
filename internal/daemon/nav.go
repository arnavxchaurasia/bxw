package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"

	"bxw/internal/browser"
	"bxw/internal/exit"
)

type waitCond struct {
	Selector    string
	Text        string
	Gone        string // R1: wait until element matching selector or ref is removed/detached
	Stable      bool   // R1: wait until DOM mutations quiet down (quiet for 100ms)
	NetworkIdle bool   // R1: wait until 0 network requests in-flight for 500ms
	Load        bool
	MS          int
}

func (d *Daemon) gotoURL(tabID, targetURL string, timeout time.Duration) (ActResult, error) {
	if err := browser.CheckURL(targetURL); err != nil {
		return ActResult{}, err
	}

	r, err := d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		_, err := cdp.Call(ctx, sess.conn, page.Navigate, page.NavigateParams{URL: targetURL})
		return err
	})
	if err != nil {
		return r, err
	}
	if hint := d.detectSignInBlock(tabID, r.URL); hint != "" {
		r.Hint = hint
	}
	return r, nil
}

// detectSignInBlock reports a bxw-login hint when a navigation lands on a
// Google/OAuth sign-in interstitial that refuses CDP-driven browsers
// ("This browser or app may not be secure"). bxw's launched sessions always
// run with --remote-debugging-port, which Gaia blocks for a FRESH sign-in;
// the fix is `bxw login <browser>`, which signs in without remote debugging
// and persists the session for later `bxw launch` runs.
func (d *Daemon) detectSignInBlock(tabID, finalURL string) string {
	if !isSignInHost(finalURL) {
		return ""
	}
	sess, err := d.tabSession(tabID)
	if err != nil {
		return ""
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var blocked bool
	js := `(function(){try{var t=(document.body?document.body.innerText:'')||'';` +
		`return /browser or app may not be secure|couldn.?t sign you in/i.test(t);}catch(e){return false;}})()`
	if err := sess.eval(ctx, js, &blocked); err != nil || !blocked {
		return ""
	}
	return fmt.Sprintf("Google blocked this CDP sign-in. Run `bxw login %s` to sign in without remote debugging, then retry `bxw launch`.", d.br.Name)
}

// isSignInHost reports whether a URL points at a known Google/OAuth sign-in host.
func isSignInHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Host {
	case "accounts.google.com", "accounts.youtube.com", "accounts.google.co.in":
		return true
	}
	return false
}

func (d *Daemon) wait(tabID string, cond waitCond, timeout time.Duration) (map[string]any, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if err := sess.ensureAlive(context.Background()); err != nil {
		return nil, err
	}

	if cond.MS > 0 {
		time.Sleep(time.Duration(cond.MS) * time.Millisecond)
		return map[string]any{"satisfied": true, "waitedMs": cond.MS}, nil
	}

	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	start := time.Now()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	what := "condition"
	if cond.Selector != "" {
		what = fmt.Sprintf("selector %q", cond.Selector)
	} else if cond.Text != "" {
		what = fmt.Sprintf("text %q", cond.Text)
	} else if cond.Gone != "" {
		what = fmt.Sprintf("removal of %q", cond.Gone)
	} else if cond.Stable {
		what = "DOM stability"
	} else if cond.NetworkIdle {
		what = "network-idle (0 in-flight for 500ms)"
	} else if cond.Load {
		what = "page load"
	}

	// For network-idle: track when in-flight count reached 0
	var zeroNetStart time.Time

	for {
		if err := sess.errIfDialog(); err != nil {
			return nil, err
		}

		var ok bool
		var checkErr error

		if cond.Selector != "" {
			sel, err := sess.selector(ctx, cond.Selector)
			if err != nil {
				sel = cond.Selector
			}
			checkErr = sess.eval(ctx, fmt.Sprintf("(function(){ try { return !!document.querySelector(%q); } catch(e) { return false; } })()", sel), &ok)
		} else if cond.Text != "" {
			b, _ := json.Marshal(cond.Text)
			checkErr = sess.eval(ctx, fmt.Sprintf("(function(){ try { return document.body ? document.body.innerText.includes(%s) : false; } catch(e) { return false; } })()", string(b)), &ok)
		} else if cond.Gone != "" {
			sel, err := sess.selector(ctx, cond.Gone)
			if err != nil {
				sel = cond.Gone
			}
			// Succeeded when document.querySelector returns null
			var present bool
			checkErr = sess.eval(ctx, fmt.Sprintf("(function(){ try { return !!document.querySelector(%q); } catch(e) { return false; } })()", sel), &present)
			if checkErr == nil {
				ok = !present
			}
		} else if cond.Stable {
			// DOM quiet for 100ms
			var res bool
			checkErr = sess.eval(ctx, stableDOMJS, &res)
			if checkErr == nil && res {
				ok = true
			}
		} else if cond.NetworkIdle {
			// 0 in-flight requests for at least 500ms
			count := sess.inFlightCount()
			if count == 0 {
				if zeroNetStart.IsZero() {
					zeroNetStart = time.Now()
				} else if time.Since(zeroNetStart) >= 500*time.Millisecond {
					ok = true
				}
			} else {
				zeroNetStart = time.Time{}
			}
		} else if cond.Load {
			checkErr = sess.eval(ctx, "(function(){ try { return document.readyState === 'complete'; } catch(e) { return false; } })()", &ok)
		}

		if checkErr == nil && ok {
			elapsed := time.Since(start).Milliseconds()
			return map[string]any{"satisfied": true, "waitedMs": elapsed}, nil
		}

		select {
		case <-ctx.Done():
			return nil, exit.New(exit.User, "timed out after %s waiting for %s", timeout, what)
		case <-ticker.C:
		}
	}
}
