package perms

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bxw/internal/osport"
)

// SiteProfile tracks per-origin trust and observed risk signals under <DataRoot>/sites/<origin>.json.
type SiteProfile struct {
	Origin            string    `json:"origin"`
	Host              string    `json:"host"`
	HTTPS             bool      `json:"https"`
	LocalDev          bool      `json:"local_dev"`
	SensitiveCategory bool      `json:"sensitive_category"`
	Visits            int       `json:"visits"`
	FirstSeen         time.Time `json:"first_seen"`
	LastSeen          time.Time `json:"last_seen"`
	GrantedCaps       []string  `json:"granted_caps,omitempty"`
}

var sitesMu sync.Mutex

func siteFilePath(origin string) string {
	safe := strings.NewReplacer("://", "_", ":", "_", "/", "_", "\\", "_").Replace(origin)
	if safe == "" {
		safe = "unknown"
	}
	return filepath.Join(osport.Current().DataRoot(), "sites", safe+".json")
}

func isLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".test") || h == "127.0.0.1" || h == "::1"
}

func isSensitiveHost(host string) bool {
	h := strings.ToLower(host)
	for _, kw := range []string{
		"bank", "chase", "wellsfargo", "citibank", "hdfc", "icici", "sbi",
		"paypal", "stripe", "razorpay", "checkout", "payments", "billing",
		".gov", "gov.", "irs.", "ssa.",
	} {
		if strings.Contains(h, kw) {
			return true
		}
	}
	return false
}

// ObserveSite updates the durable per-site profile for rawURL and returns the profile
// together with SiteRiskSignals for Resolve.
func ObserveSite(rawURL string) (SiteProfile, SiteRiskSignals) {
	origin := NormalizeOrigin(rawURL)
	u, err := url.Parse(rawURL)
	host := ""
	https := false
	if err == nil {
		host = strings.ToLower(u.Hostname())
		https = strings.EqualFold(u.Scheme, "https")
	}
	localDev := isLocalHost(host)
	sensitive := !localDev && isSensitiveHost(host)

	sitesMu.Lock()
	defer sitesMu.Unlock()

	path := siteFilePath(origin)
	var prof SiteProfile
	firstVisit := true
	if raw, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(raw, &prof) == nil && prof.Origin != "" {
			firstVisit = false
		}
	}
	now := time.Now().UTC()
	if firstVisit {
		prof = SiteProfile{
			Origin:    origin,
			Host:      host,
			FirstSeen: now,
		}
	}
	prof.Host = host
	prof.HTTPS = https
	prof.LocalDev = localDev
	prof.SensitiveCategory = sensitive
	prof.Visits++
	prof.LastSeen = now

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		if b, err := json.MarshalIndent(prof, "", "  "); err == nil {
			_ = os.WriteFile(path, b, 0o600)
		}
	}

	return prof, SiteRiskSignals{
		SensitiveCategory: prof.SensitiveCategory,
		FirstVisit:        firstVisit,
		HTTPS:             prof.HTTPS,
		LocalDev:          prof.LocalDev,
	}
}

// RecordSiteGrant records a granted capability on the site's profile.
func RecordSiteGrant(rawURL, capName string) {
	if capName == "" {
		return
	}
	origin := NormalizeOrigin(rawURL)
	sitesMu.Lock()
	defer sitesMu.Unlock()

	path := siteFilePath(origin)
	var prof SiteProfile
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &prof)
	}
	if prof.Origin == "" {
		prof.Origin = origin
		prof.FirstSeen = time.Now().UTC()
	}
	prof.LastSeen = time.Now().UTC()
	for _, c := range prof.GrantedCaps {
		if c == capName {
			return
		}
	}
	prof.GrantedCaps = append(prof.GrantedCaps, capName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		if b, err := json.MarshalIndent(prof, "", "  "); err == nil {
			_ = os.WriteFile(path, b, 0o600)
		}
	}
}

// FormatSiteBadge renders a compact one-line site trust/risk badge for the overlay.
func FormatSiteBadge(p SiteProfile) string {
	host := p.Host
	if host == "" {
		host = p.Origin
	}
	if host == "" {
		return ""
	}
	parts := []string{host}
	if p.LocalDev {
		parts = append(parts, "local/dev")
	} else if p.HTTPS {
		parts = append(parts, "https")
	} else {
		parts = append(parts, "http")
	}
	if p.Visits <= 1 {
		parts = append(parts, "first visit")
	} else {
		parts = append(parts, fmt.Sprintf("%d visits", p.Visits))
	}
	if p.SensitiveCategory {
		parts = append(parts, "sensitive")
	} else if len(p.GrantedCaps) == 0 {
		parts = append(parts, "no elevated grants")
	} else {
		parts = append(parts, fmt.Sprintf("%d grant(s)", len(p.GrantedCaps)))
	}
	return strings.Join(parts, " · ")
}
