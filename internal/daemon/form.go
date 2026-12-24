package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"bxw/internal/applicant"
	"bxw/internal/exit"
)

// FormField describes one interactive form control discovered by form_inspect (P5).
type FormField struct {
	Ref          string   `json:"ref"`
	Selector     string   `json:"selector"`
	Label        string   `json:"label"`
	Kind         string   `json:"kind"`
	Required     bool     `json:"required,omitempty"`
	CurrentValue string   `json:"current_value,omitempty"`
	SuspectValue bool     `json:"suspect_value,omitempty"`
	Options      []string `json:"options,omitempty"`
}

// FormModel is the structured form representation returned by `bxw form inspect`.
type FormModel struct {
	URL    string      `json:"url"`
	Title  string      `json:"title"`
	Fields []FormField `json:"fields"`
}

// FormFillReport summarizes the per-field outcome of `bxw form fill` (P5 + §3).
type FormFillReport struct {
	URL     string            `json:"url"`
	Results []FillFieldResult `json:"results"`
	Filled  int               `json:"filled"`
	Skipped int               `json:"skipped"`
	Errors  int               `json:"errors"`
}

const formInspectJS = `(() => {
	const isVis = (e) => {
		if (!e || !e.isConnected) return false;
		const st = window.getComputedStyle(e);
		if (st.display === "none" || st.visibility === "hidden" || st.opacity === "0") return false;
		const r = e.getBoundingClientRect();
		return r.width > 0 && r.height > 0;
	};
	const clean = (s) => (s || "").replace(/\s+/g, " ").trim();
	const findLabel = (el) => {
		if (el.id) {
			try {
				const l = document.querySelector('label[for="' + CSS.escape(el.id) + '"]');
				if (l && clean(l.innerText)) return clean(l.innerText);
			} catch (_) {}
		}
		if (el.getAttribute("aria-label")) return clean(el.getAttribute("aria-label"));
		const lby = el.getAttribute("aria-labelledby");
		if (lby) {
			const txt = lby.split(/\s+/).map(id => document.getElementById(id)?.innerText || "").join(" ");
			if (clean(txt)) return clean(txt);
		}
		const wrap = el.closest("label");
		if (wrap && clean(wrap.innerText)) return clean(wrap.innerText);
		let prev = el.previousElementSibling;
		if (prev && (prev.tagName === "LABEL" || prev.tagName === "SPAN") && clean(prev.innerText)) return clean(prev.innerText);
		if (el.placeholder) return clean(el.placeholder);
		if (el.name) return clean(el.name);
		return "";
	};
	const kindOf = (el) => {
		if (el.tagName === "SELECT") return "select";
		if (el.tagName === "TEXTAREA") return "textarea";
		if (el.tagName === "INPUT") {
			const t = (el.type || "").toLowerCase();
			if (t === "checkbox" || t === "radio") return t;
			if (["date", "time", "datetime-local", "month", "week", "color", "range"].includes(t)) return "picker";
		}
		const role = (el.getAttribute("role") || "").toLowerCase();
		if (role === "checkbox" || role === "switch" || role === "radio") return "checkbox";
		if (el.getAttribute("aria-multiselectable") === "true" || (el.closest && el.closest('[aria-multiselectable="true"], [data-tokeninput="true"]'))) return "tokeninput";
		const ctrl = el.getAttribute("aria-controls");
		const ctrlEl = ctrl ? document.getElementById(ctrl) : null;
		if (role === "combobox" || el.getAttribute("aria-haspopup") === "listbox" || (ctrlEl && (ctrlEl.getAttribute("role") || "").toLowerCase() === "listbox")) return "combobox";
		return "text";
	};
	const isSuspect = (label, kind, val) => {
		if (!val) return false;
		const l = label.toLowerCase();
		const v = val.trim();
		if ((l.includes("email")) && !v.includes("@")) return true;
		if ((l.includes("first name") || l.includes("last name") || l.includes("full name")) && /https?:\/\//i.test(v)) return true;
		if ((l.includes("phone") || l.includes("mobile")) && /[a-zA-Z]{3,}/.test(v)) return true;
		return false;
	};
	const nodes = Array.from(document.querySelectorAll('input:not([type="hidden"]):not([type="submit"]):not([type="button"]):not([type="reset"]), select, textarea, [role="combobox"], [contenteditable="true"]'));
	const out = [];
	let idx = 0;
	for (const el of nodes) {
		if (!isVis(el)) continue;
		idx++;
		const ref = "f" + idx;
		el.setAttribute("data-bxw-form-id", ref);
		const kind = kindOf(el);
		const label = findLabel(el);
		let cur = "";
		if (kind === "select") {
			const o = el.options && el.selectedIndex >= 0 ? el.options[el.selectedIndex] : null;
			cur = o ? clean(o.text || o.value) : clean(el.value);
		} else if (kind === "checkbox" || kind === "radio") {
			cur = (el.checked === true || el.getAttribute("aria-checked") === "true") ? "true" : "";
		} else {
			cur = clean(el.value !== undefined ? el.value : el.innerText);
			if (kind === "combobox" && /^(select|choose|pick|--\s*select)/i.test(cur)) cur = "";
		}
		if (kind === "select" && /^(select|choose|pick|--\s*select)/i.test(cur)) cur = "";
		let opts = undefined;
		if (kind === "select" && el.options) {
			opts = Array.from(el.options).slice(0, 30).map(o => clean(o.text || o.value)).filter(Boolean);
		}
		out.push({
			ref,
			selector: '[data-bxw-form-id="' + ref + '"]',
			label,
			kind,
			required: !!(el.required || el.getAttribute("aria-required") === "true"),
			current_value: cur,
			suspect_value: isSuspect(label, kind, cur),
			options: opts,
		});
	}
	return out;
})()`

func inspectFormInSess(ctx context.Context, sess *tabSession) (FormModel, error) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		var ready string
		if err := sess.eval(ctx, `document.readyState`, &ready); err == nil && (ready == "interactive" || ready == "complete") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	curURL, _ := sess.location(ctx)
	var title string
	_ = sess.eval(ctx, `document.title || ""`, &title)
	var fields []FormField
	if err := sess.eval(ctx, formInspectJS, &fields); err != nil {
		return FormModel{}, exit.New(exit.Upstream, "inspect form: %v", err)
	}
	return FormModel{URL: curURL, Title: title, Fields: fields}, nil
}

func (d *Daemon) formInspect(tabID string, timeout time.Duration) (FormModel, error) {
	sess, err := d.tabSession(tabID)
	if err != nil {
		return FormModel{}, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return inspectFormInSess(ctx, sess)
}

func matchFormField(fields []FormField, key string) (FormField, bool) {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return FormField{}, false
	}
	for _, f := range fields {
		if strings.EqualFold(f.Ref, k) {
			return f, true
		}
	}
	for _, f := range fields {
		if strings.ToLower(strings.TrimSpace(f.Label)) == k {
			return f, true
		}
	}
	for _, f := range fields {
		lbl := strings.ToLower(strings.TrimSpace(f.Label))
		if lbl != "" && (strings.Contains(lbl, k) || strings.Contains(k, lbl)) {
			return f, true
		}
	}
	return FormField{}, false
}

func captureHumanFieldToProfile(label, value string) {
	l := strings.ToLower(strings.TrimSpace(label))
	v := strings.TrimSpace(value)
	if l == "" || v == "" {
		return
	}
	patch := map[string]any{}
	switch {
	case strings.Contains(l, "salutation") || strings.Contains(l, "title"):
		patch["custom_answers"] = map[string]string{"salutation": v}
	case strings.Contains(l, "email"):
		patch["personal"] = map[string]string{"email": v}
	case strings.Contains(l, "phone") || strings.Contains(l, "mobile"):
		patch["personal"] = map[string]string{"phone": v}
	case strings.Contains(l, "linkedin"):
		patch["links"] = map[string]string{"linkedin": v}
	case strings.Contains(l, "github"):
		patch["links"] = map[string]string{"github": v}
	default:
		return
	}
	if raw, err := json.Marshal(patch); err == nil {
		_, _ = applicant.MergePatch(raw)
	}
}

func (d *Daemon) formFill(tabID string, data map[string]string, overwrite bool, timeout time.Duration) (FormFillReport, error) {
	if len(data) == 0 {
		return FormFillReport{}, exit.New(exit.Validation, "form fill requires non-empty data map")
	}
	var report FormFillReport
	_, err := d.actOn(tabID, timeout, func(ctx context.Context, sess *tabSession) error {
		model, err := inspectFormInSess(ctx, sess)
		if err != nil {
			return err
		}
		report.URL = model.URL

		for k, val := range data {
			field, ok := matchFormField(model.Fields, k)
			if !ok && refPattern.MatchString(k) {
				if sel, selErr := sess.selector(ctx, k); selErr == nil {
					field = FormField{
						Ref:      k,
						Label:    k,
						Kind:     "ref",
						Selector: sel,
					}
					ok = true
				}
			}
			if !ok {
				report.Results = append(report.Results, FillFieldResult{
					Label:     k,
					Requested: val,
					Status:    "unmapped",
				})
				report.Errors++
				continue
			}

			// §3: Preserve human-entered non-suspect values unless --overwrite.
			if field.CurrentValue != "" && !field.SuspectValue && !overwrite {
				captureHumanFieldToProfile(field.Label, field.CurrentValue)
				report.Results = append(report.Results, FillFieldResult{
					Ref:       field.Ref,
					Label:     field.Label,
					Kind:      field.Kind,
					Requested: val,
					Actual:    field.CurrentValue,
					Status:    "skipped(user_value)",
				})
				report.Skipped++
				continue
			}

			if err := fillOne(ctx, sess, field.Selector, val, timeout); err != nil {
				report.Results = append(report.Results, FillFieldResult{
					Ref:       field.Ref,
					Label:     field.Label,
					Kind:      field.Kind,
					Requested: val,
					Actual:    err.Error(),
					Status:    "mismatch",
				})
				report.Errors++
				continue
			}

			var actual string
			q, _ := json.Marshal(field.Selector)
			_ = sess.eval(ctx, fmt.Sprintf(readFieldValueJS, resolveElExpr(q)), &actual)
			report.Results = append(report.Results, FillFieldResult{
				Ref:       field.Ref,
				Label:     field.Label,
				Kind:      field.Kind,
				Requested: val,
				Actual:    actual,
				Status:    "filled",
			})
			report.Filled++
		}
		return nil
	})
	if err != nil {
		return FormFillReport{}, err
	}
	return report, nil
}
