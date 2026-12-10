package osport

import "testing"

func TestFocusAndDismissNoOp(t *testing.T) {
	p := Current()
	if p.FocusProfileWindow("") {
		t.Fatal("expected FocusProfileWindow(\"\") to return false")
	}
	p.DismissOverlay("")
	p.DismissOverlay("nonexistent-profile-dir-bxw")
	p.SetOverlayActiveTab("", "", "")
	p.SetOverlayActiveTab("nonexistent-profile-dir-bxw", "youtube.com — test", "https://youtube.com")
	_ = p.SendProfileWindowToBack("")
	_ = p.TileProfileAndOverlay("")
	p.SetOverlayAlwaysOnTop("", true)
	_, _ = p.IsInteractiveDesktop()
}
