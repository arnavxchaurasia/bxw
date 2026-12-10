package daemon

import (
	"testing"

	"bxw/internal/perms"
)

func TestHighRiskClickCapability(t *testing.T) {
	cases := []struct {
		label string
		want  string
	}{
		// Destructive
		{"Delete account", perms.CapDelete},
		{"Deactivate account", perms.CapDelete},
		{"Disable 2FA", perms.CapDelete},
		{"Cancel subscription", perms.CapDelete},
		{"Reset password", perms.CapDelete},
		// Financial
		{"Pay now", perms.CapPurchase},
		{"Complete order", perms.CapPurchase},
		{"Upgrade plan", perms.CapPurchase},
		{"Authorize payment", perms.CapPurchase},
		// Form submit / external mutation / OAuth
		{"Send application", perms.CapFormSubmit},
		{"Submit application", perms.CapFormSubmit},
		{"Send email", perms.CapFormSubmit},
		{"Post comment", perms.CapFormSubmit},
		{"Allow access", perms.CapFormSubmit},
		{"Authorize", perms.CapFormSubmit},
		// Benign UI & word-boundary / negative-context exclusions
		{"Search jobs", ""},
		{"Next page", ""},
		{"Filters", ""},
		{"Remove filter", ""},
		{"Remove tag", ""},
		{"Clear filter", ""},
		{"Delete draft", ""},
		{"Confirm email", ""},
		{"Confirmed", ""},
		{"Removable", ""},
	}
	for _, tc := range cases {
		if got := highRiskClickCapability(tc.label); got != tc.want {
			t.Errorf("highRiskClickCapability(%q) = %q, want %q", tc.label, got, tc.want)
		}
	}
}

func TestGuardrailAlwaysAllowPersistence(t *testing.T) {
	origin := "https://example-guardrail-test.local"
	_ = perms.Default().Revoke(origin, perms.CapFormSubmit)
	t.Cleanup(func() {
		_ = perms.Default().Revoke(origin, perms.CapFormSubmit)
	})

	if allowed, _ := perms.Default().Check(origin, perms.CapFormSubmit); allowed {
		t.Fatalf("expected %s to be blocked initially", origin)
	}
	if err := perms.Default().Grant(origin, perms.CapFormSubmit, perms.ScopeAlways, 0); err != nil {
		t.Fatalf("Grant(ScopeAlways): %v", err)
	}
	if allowed, state := perms.Default().Check(origin, perms.CapFormSubmit); !allowed || state != perms.StateGranted {
		t.Fatalf("expected allowed=true state=%q after ScopeAlways grant, got allowed=%v state=%q", perms.StateGranted, allowed, state)
	}
}
