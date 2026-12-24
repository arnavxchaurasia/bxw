package perms

import (
	"strings"
	"testing"
)

func TestResolveModesAndHardGuardrails(t *testing.T) {
	// Hard guardrails (enter_credentials, no_redact) must ALWAYS deny in every mode.
	for _, m := range []Mode{ModeReadOnly, ModeSafe, ModeAuto, ModeYolo} {
		for _, hard := range []string{CapEnterCredentials, CapNoRedact} {
			if got := Resolve(m, "https://example.com", hard); got != DecisionDeny {
				t.Fatalf("Resolve(%s, %s) = %s, want deny", m, hard, got)
			}
		}
	}

	// ReadOnly blocks all gated capabilities.
	if got := Resolve(ModeReadOnly, "https://example.com", CapUpload); got != DecisionDeny {
		t.Fatalf("readonly upload = %s, want deny", got)
	}

	// Safe prompts for gated capabilities.
	if got := Resolve(ModeSafe, "https://example.com", CapUpload); got != DecisionPrompt {
		t.Fatalf("safe upload = %s, want prompt", got)
	}

	// Auto allows soft caps on normal sites, prompts on sensitive sites.
	if got := Resolve(ModeAuto, "https://wellfound.com", CapUpload); got != DecisionAllow {
		t.Fatalf("auto upload = %s, want allow", got)
	}
	if got := Resolve(ModeAuto, "https://chase.com", CapUpload, SiteRiskSignals{SensitiveCategory: true}); got != DecisionPrompt {
		t.Fatalf("auto sensitive upload = %s, want prompt", got)
	}

	// Yolo allows form_submit and upload on normal sites, prompts on sensitive purchase/submit.
	if got := Resolve(ModeYolo, "https://wellfound.com", CapFormSubmit); got != DecisionAllow {
		t.Fatalf("yolo form_submit = %s, want allow", got)
	}
	if got := Resolve(ModeYolo, "https://paypal.com", CapPurchase, SiteRiskSignals{SensitiveCategory: true}); got != DecisionPrompt {
		t.Fatalf("yolo sensitive purchase = %s, want prompt", got)
	}
}

func TestObserveSiteAndBadge(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	prof, sig := ObserveSite("https://example.com/jobs")
	if !sig.FirstVisit || !sig.HTTPS || sig.SensitiveCategory {
		t.Fatalf("unexpected signals: %+v", sig)
	}
	badge := FormatSiteBadge(prof)
	if !strings.Contains(badge, "example.com") || !strings.Contains(badge, "first visit") {
		t.Fatalf("unexpected badge: %q", badge)
	}
	prof2, sig2 := ObserveSite("https://example.com/about")
	if sig2.FirstVisit || prof2.Visits != 2 {
		t.Fatalf("expected second visit, got %+v %+v", prof2, sig2)
	}
}

func TestAbsoluteHardGuardrailRejectsGrantAndCheck(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	s := Default()
	for _, capName := range []string{CapNoRedact, CapEnterCredentials} {
		if err := s.Grant("https://example.com", capName, ScopeAlways, 0); err == nil {
			t.Fatalf("expected Grant(%s) to be rejected", capName)
		}
		if allowed, state := s.Check("https://example.com", capName); allowed || state != StateDenied {
			t.Fatalf("Check(%s) = (%v, %s), want (false, denied)", capName, allowed, state)
		}
	}
}
