package daemon

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/runtime"
)

// SetTabWorkingVisual injects or removes a non-blocking blue border overlay and
// tab-bar title badge (`● [bxw] ...`) in the target tab via CDP Runtime.evaluate.
func SetTabWorkingVisual(ctx context.Context, conn *TabConn, active bool, actionLabel string) {
	if conn == nil {
		return
	}
	var expr string
	if active {
		lblJSON, _ := json.Marshal("● bxw: " + actionLabel)
		expr = fmt.Sprintf(`(() => {
			const prefix = '● [bxw] ';
			const ensureTitle = () => {
				if (document.title && !document.title.startsWith(prefix)) {
					document.title = prefix + document.title;
				} else if (!document.title) {
					document.title = prefix.trim();
				}
			};
			ensureTitle();
			if (!window.__bxwTitleObserver && document.head) {
				window.__bxwTitleObserver = new MutationObserver(ensureTitle);
				window.__bxwTitleObserver.observe(document.head, { subtree: true, childList: true, characterData: true });
			}
			if (!window.__bxwTitleTimer) {
				window.__bxwTitleTimer = setInterval(ensureTitle, 750);
			}
			let el = document.getElementById('__bxw_active_border');
			if (!el) {
				el = document.createElement('div');
				el.id = '__bxw_active_border';
				el.style.cssText = 'pointer-events:none;position:fixed;inset:0;z-index:2147483647;border:3px solid #3B82F6;box-shadow:inset 0 0 18px rgba(59,130,246,0.35);border-radius:4px;';
				const pill = document.createElement('div');
				pill.id = '__bxw_active_pill';
				pill.style.cssText = 'position:fixed;top:10px;right:12px;background:rgba(15,23,42,0.92);color:#93C5FD;border:1px solid #3B82F6;border-radius:999px;padding:3px 10px;font:600 11px/1.3 "Segoe UI",system-ui,sans-serif;box-shadow:0 4px 12px rgba(0,0,0,0.35);';
				el.appendChild(pill);
				(document.documentElement || document.body).appendChild(el);
			}
			const p = document.getElementById('__bxw_active_pill');
			if (p) p.textContent = %s;
		})()`, string(lblJSON))
	} else {
		expr = `(() => {
			if (window.__bxwTitleObserver) {
				window.__bxwTitleObserver.disconnect();
				delete window.__bxwTitleObserver;
			}
			if (window.__bxwTitleTimer) {
				clearInterval(window.__bxwTitleTimer);
				delete window.__bxwTitleTimer;
			}
			const el = document.getElementById('__bxw_active_border');
			if (el) el.remove();
			if (document.title.startsWith('● [bxw] ')) {
				document.title = document.title.replace(/^● \[bxw\] /, '');
			}
			delete window.__bxwOrigTitle;
		})()`
	}
	_, _ = cdp.Call(ctx, conn, runtime.Evaluate, runtime.EvaluateParams{Expression: expr})
}

// PulseElementSpotlight briefly renders a 600ms pulsing #3B82F6 ring around (x, y)
// before click/fill so the user can see every action in real time.
func PulseElementSpotlight(ctx context.Context, conn *TabConn, x, y float64) {
	if conn == nil {
		return
	}
	expr := fmt.Sprintf(`(() => {
		const ring = document.createElement('div');
		ring.style.cssText = 'pointer-events:none;position:fixed;left:%fpx;top:%fpx;width:28px;height:28px;margin:-14px 0 0 -14px;border-radius:50%%;border:2.5px solid #3B82F6;box-shadow:0 0 14px rgba(59,130,246,0.75);z-index:2147483647;transform:scale(0.6);opacity:1;transition:transform 0.55s cubic-bezier(0.16,1,0.3,1),opacity 0.55s ease;';
		(document.documentElement || document.body).appendChild(ring);
		requestAnimationFrame(() => {
			ring.style.transform = 'scale(1.85)';
			ring.style.opacity = '0';
		});
		setTimeout(() => ring.remove(), 620);
	})()`, x, y)
	_, _ = cdp.Call(ctx, conn, runtime.Evaluate, runtime.EvaluateParams{Expression: expr})
}
