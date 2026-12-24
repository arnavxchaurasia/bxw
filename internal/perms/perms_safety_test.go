package perms

import "testing"

func TestSafetyCapabilitiesAreGated(t *testing.T) {
	for _, capName := range []string{CapEval, CapRawCDP, CapNoRedact, CapDelete, CapPurchase} {
		if !IsGated(capName) {
			t.Errorf("expected capability %q to be gated", capName)
		}
		allowed, state := Default().Check("https://example.com", capName)
		if allowed || (state != StatePrompt && state != StateDenied) {
			t.Errorf("expected %q to default to prompt/denied, got allowed=%v state=%q", capName, allowed, state)
		}
	}
}
