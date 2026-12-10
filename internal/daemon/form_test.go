package daemon

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"

	"bxw/internal/browser"
	"bxw/internal/osport"
)

func TestP5FormInspectAndFill(t *testing.T) {
	html := `<!doctype html><html><body><form>
		<label for="sal">Salutation</label>
		<input id="sal" value="Mr." />
		<label for="email">Email</label>
		<input id="email" value="not-an-email" />
		<label for="city">City</label>
		<div id="city-box" role="combobox" aria-controls="city-list" aria-expanded="false">Select City</div>
		<ul id="city-list" role="listbox"><li role="option">Bengaluru</li><li role="option">New Delhi</li></ul>
		<label for="skills">Skills</label>
		<div id="skills-box" aria-multiselectable="true"><input id="skills" /></div>
	</form>
	<script>
		document.querySelectorAll('#city-list [role="option"]').forEach(o => {
			o.addEventListener('click', () => {
				document.getElementById('city-box').textContent = o.textContent;
			});
		});
		document.getElementById('skills').addEventListener('keydown', e => {
			if (e.key === 'Enter' && e.target.value) {
				const chip = document.createElement('span');
				chip.textContent = e.target.value;
				document.getElementById('skills-box').appendChild(chip);
				e.target.value = '';
			}
		});
	</script></body></html>`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(html))
	}))
	defer ts.Close()

	b, ok := browser.Find("chrome")
	if !ok {
		b, ok = browser.Find("edge")
	}
	if !ok {
		t.Skip("no chrome or edge installed")
	}

	d := &Daemon{
		br:        b,
		stop:      make(chan struct{}),
		since:     time.Now(),
		sessions:  make(map[string]*tabSession),
		profileOf: make(map[cdp.BrowserContextID]string),
	}
	d.teardownBrowser(osport.Current())
	if err := d.launch(true, ts.URL, false); err != nil {
		t.Fatalf("launch: %v", err)
	}
	defer d.teardownBrowser(osport.Current())

	tabs, err := d.listTabs()
	if err != nil || len(tabs) == 0 {
		t.Fatalf("listTabs: %v", err)
	}
	tabID := tabs[0].ID

	model, err := d.formInspect(tabID, 10*time.Second)
	if err != nil {
		t.Fatalf("formInspect: %v", err)
	}
	if len(model.Fields) < 4 {
		t.Fatalf("expected >=4 form fields, got %+v", model.Fields)
	}

	report, err := d.formFill(tabID, map[string]string{
		"Salutation": "Dr.",
		"Email":      "arnav@example.com",
		"City":       "Bengaluru",
		"Skills":     "Go",
	}, false, 15*time.Second)
	if err != nil {
		t.Fatalf("formFill: %v", err)
	}
	if report.Skipped != 1 {
		t.Fatalf("expected Salutation to be skipped(user_value) (Skipped=1), got %+v", report)
	}
	if report.Filled != 3 || report.Errors != 0 {
		t.Fatalf("expected 3 filled (suspect email, combobox city, tokeninput skills) and 0 errors, got %+v", report)
	}
}
