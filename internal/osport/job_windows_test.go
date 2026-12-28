//go:build windows

package osport

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestBreakawayModeForLimits(t *testing.T) {
	const killOnClose = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	const breakawayOK = windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	const silentOK = windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK

	cases := []struct {
		name  string
		inJob bool
		flags uint32
		want  jobBreakawayMode
	}{
		{"not in job", false, 0, breakawayNotInJob},
		{"not in job ignores flags", false, breakawayOK, breakawayNotInJob},
		{"in job, no flags", true, 0, breakawayBlocked},
		{"in job, kill-on-close only", true, killOnClose, breakawayBlocked},
		{"explicit breakaway", true, breakawayOK, breakawayExplicit},
		{"explicit breakaway with kill-on-close", true, breakawayOK | killOnClose, breakawayExplicit},
		{"silent breakaway", true, silentOK, breakawaySilent},
		{"silent takes precedence over explicit", true, silentOK | breakawayOK, breakawaySilent},
		{"silent with kill-on-close", true, silentOK | killOnClose, breakawaySilent},
	}
	for _, c := range cases {
		if got := breakawayModeForLimits(c.inJob, c.flags); got != c.want {
			t.Errorf("%s: breakawayModeForLimits(%v, %#x) = %d, want %d",
				c.name, c.inJob, c.flags, got, c.want)
		}
	}
}

func TestNeedsBreakawayFlag(t *testing.T) {
	if !breakawayExplicit.needsBreakawayFlag() {
		t.Error("breakawayExplicit must require the CREATE_BREAKAWAY_FROM_JOB flag")
	}
	for _, m := range []jobBreakawayMode{breakawayNotInJob, breakawaySilent, breakawayBlocked} {
		if m.needsBreakawayFlag() {
			t.Errorf("mode %d must not require the breakaway flag", m)
		}
	}
}
