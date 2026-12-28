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

// Capability constants mapping to risk tiers.
const (
	CapFormSubmit       = "form_submit"
	CapUpload           = "upload"
	CapApiWrite         = "api_write"
	CapPurchase         = "purchase"
	CapDelete           = "delete"
	CapDownload         = "download"
	CapEnterCredentials = "enter_credentials"
	CapCrossOriginNav   = "cross_origin_nav"
	CapNoRedact         = "no_redact"
	CapEval             = "eval"
	CapRawCDP           = "raw_cdp"
)

// State constants.
const (
	StateGranted = "granted"
	StateDenied  = "denied"
	StatePrompt  = "prompt"
)

// Scope constants.
const (
	ScopeOnce    = "once"
	ScopeSession = "session"
	ScopeAlways  = "always"
)

// Mode controls how gated capabilities are resolved.
type Mode string

const (
	ModeReadOnly Mode = "readonly"
	ModeSafe     Mode = "safe"
	ModeAuto     Mode = "auto"
	ModeYolo     Mode = "yolo"
)

// Decision returned by Resolve.
type Decision string

const (
	DecisionAllow  Decision = "allow"
	DecisionPrompt Decision = "prompt"
	DecisionDeny   Decision = "deny"
)

// SiteRiskSignals provides observed origin signals to Resolve for risk-aware downgrades.
type SiteRiskSignals struct {
	SensitiveCategory bool
	CrossOriginTarget bool
	FirstVisit        bool
	HTTPS             bool
	LocalDev          bool
}

// ParseMode normalizes a mode string (supporting --dangerously-skip-permissions alias for yolo).
func ParseMode(raw string) (Mode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "readonly", "read-only":
		return ModeReadOnly, true
	case "safe", "default", "":
		return ModeSafe, true
	case "auto":
		return ModeAuto, true
	case "yolo", "dangerously-skip-permissions", "--dangerously-skip-permissions":
		return ModeYolo, true
	default:
		return ModeSafe, false
	}
}

// DefaultMode returns the initial operating mode from BXW_MODE, defaulting to ModeSafe.
func DefaultMode() Mode {
	if m, ok := ParseMode(os.Getenv("BXW_MODE")); ok {
		return m
	}
	return ModeSafe
}

// IsAbsoluteHardGuardrail reports whether a capability is non-negotiable in EVERY mode
// (including yolo): password/credential entry and disabling secret redaction.
func IsAbsoluteHardGuardrail(capability string) bool {
	switch strings.ToLower(capability) {
	case CapEnterCredentials, CapNoRedact:
		return true
	default:
		return false
	}
}

// Resolve decides whether capability on origin is allowed, prompted, or denied under mode.
func Resolve(mode Mode, origin, capability string, signals ...SiteRiskSignals) Decision {
	if !IsGated(capability) {
		return DecisionAllow
	}
	if IsAbsoluteHardGuardrail(capability) {
		return DecisionDeny
	}

	var sig SiteRiskSignals
	if len(signals) > 0 {
		sig = signals[0]
	}

	switch mode {
	case ModeReadOnly:
		return DecisionDeny
	case ModeYolo:
		if sig.SensitiveCategory && (capability == CapPurchase || capability == CapDelete || capability == CapFormSubmit) {
			return DecisionPrompt
		}
		return DecisionAllow
	case ModeAuto:
		if IsHardGuardrail(capability) {
			return DecisionPrompt
		}
		if sig.SensitiveCategory || (sig.CrossOriginTarget && sig.FirstVisit) {
			return DecisionPrompt
		}
		return DecisionAllow
	default: // ModeSafe
		return DecisionPrompt
	}
}

// PermissionRecord defines a capability grant for an origin.
type PermissionRecord struct {
	Origin     string    `json:"origin"`
	Capability string    `json:"capability"`
	State      string    `json:"state"`
	Scope      string    `json:"scope"`
	GrantedAt  time.Time `json:"granted_at"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
}

// Store manages durable and in-memory session capability grants.
type Store struct {
	mu      sync.RWMutex
	session map[string]PermissionRecord // key: origin|capability
}

var (
	defaultStore *Store
	once         sync.Once
)

// Default returns the singleton permissions store.
func Default() *Store {
	once.Do(func() {
		defaultStore = &Store{
			session: make(map[string]PermissionRecord),
		}
	})
	return defaultStore
}

// NormalizeOrigin extracts scheme://host[:port] from a raw URL.
func NormalizeOrigin(rawURL string) string {
	if rawURL == "" || rawURL == "about:blank" {
		return "about:blank"
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return rawURL
	}
	return u.Scheme + "://" + u.Host
}

// IsGated reports whether a capability is gated by risk policies.
func IsGated(capability string) bool {
	switch strings.ToLower(capability) {
	case CapFormSubmit, CapUpload, CapApiWrite, CapPurchase, CapDelete, CapDownload, CapEnterCredentials, CapCrossOriginNav, CapNoRedact, CapEval, CapRawCDP:
		return true
	default:
		return false
	}
}

// IsHardGuardrail reports whether a capability ALWAYS requires explicit human
// confirmation, even in --auto mode (§4.1).
func IsHardGuardrail(capability string) bool {
	switch strings.ToLower(capability) {
	case CapFormSubmit, CapPurchase, CapDelete, CapEnterCredentials, CapNoRedact, CapEval, CapRawCDP:
		return true
	default:
		return false
	}
}

// AutoModeAllowed reports whether --auto mode may grant a scoped session elevation
// for capability (soft guardrails only; hard guardrails are never auto-granted).
func AutoModeAllowed(capability string) bool {
	return IsGated(capability) && !IsHardGuardrail(capability)
}

// SoftCapabilities returns the gated capabilities that are not hard guardrails,
// i.e. the ones a "trust all sites" / auto-accept mode may blanket-grant.
func SoftCapabilities() []string {
	all := []string{
		CapFormSubmit, CapPurchase, CapDelete, CapDownload,
		CapEnterCredentials, CapCrossOriginNav, CapNoRedact, CapEval, CapRawCDP,
	}
	var out []string
	for _, c := range all {
		if AutoModeAllowed(c) {
			out = append(out, c)
		}
	}
	return out
}

// Check evaluates whether a capability is granted for an origin.
func (s *Store) Check(rawURL, capability string) (allowed bool, state string) {
	if IsAbsoluteHardGuardrail(capability) {
		return false, StateDenied
	}
	if !IsGated(capability) {
		return true, StateGranted
	}

	origin := NormalizeOrigin(rawURL)
	key := origin + "|" + capability

	s.mu.Lock()
	rec, ok := s.session[key]
	now := time.Now()
	if ok {
		if rec.ExpiresAt.IsZero() || rec.ExpiresAt.After(now) {
			allowed := rec.State == StateGranted
			if rec.Scope == ScopeOnce {
				delete(s.session, key)
			}
			s.mu.Unlock()
			return allowed, rec.State
		}
		delete(s.session, key)
	}
	s.mu.Unlock()

	// Consult durable store
	records, err := s.loadDurable()
	if err != nil {
		return false, StatePrompt
	}

	for _, r := range records {
		if (r.Origin == origin || r.Origin == "*") && (r.Capability == capability || r.Capability == "*") {
			if r.ExpiresAt.IsZero() || r.ExpiresAt.After(now) {
				return r.State == StateGranted, r.State
			}
		}
	}

	return false, StatePrompt
}

// Grant grants a capability for an origin with a scope and TTL.
func (s *Store) Grant(rawURL, capability, scope string, ttl time.Duration) error {
	if IsAbsoluteHardGuardrail(capability) {
		return fmt.Errorf("capability %q is an absolute hard guardrail and cannot be granted", capability)
	}
	origin := NormalizeOrigin(rawURL)
	now := time.Now()
	var expiresAt time.Time
	// For "always" scope, permissions never expire. Keep TTL only for session/once.
	if scope != ScopeAlways && ttl > 0 {
		expiresAt = now.Add(ttl)
	}

	rec := PermissionRecord{
		Origin:     origin,
		Capability: capability,
		State:      StateGranted,
		Scope:      scope,
		GrantedAt:  now,
		ExpiresAt:  expiresAt,
	}

	if scope == ScopeSession || scope == ScopeOnce {
		s.mu.Lock()
		s.session[origin+"|"+capability] = rec
		s.mu.Unlock()
		return nil
	}

	// Durable "always"
	return s.saveDurable(rec)
}

// GrantDurableTTL writes a durable, cross-process grant that expires after ttl.
// Unlike a ScopeSession grant (which lives only in the granting process's
// memory), this is persisted to the shared permissions file, so a grant made
// from the short-lived `bxw perms grant` CLI actually reaches the long-running
// daemon that performs and authorizes actions — otherwise `mode auto` keeps
// prompting/blocking despite the grant. loadDurable honors ExpiresAt, so the
// grant still self-expires after ttl.
func (s *Store) GrantDurableTTL(rawURL, capability string, ttl time.Duration) error {
	if IsAbsoluteHardGuardrail(capability) {
		return fmt.Errorf("capability %q is an absolute hard guardrail and cannot be granted", capability)
	}
	origin := NormalizeOrigin(rawURL)
	now := time.Now()
	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = now.Add(ttl)
	}
	return s.saveDurable(PermissionRecord{
		Origin:     origin,
		Capability: capability,
		State:      StateGranted,
		Scope:      ScopeSession,
		GrantedAt:  now,
		ExpiresAt:  expiresAt,
	})
}

// Revoke revokes a permission grant for an origin.
func (s *Store) Revoke(rawURL, capability string) error {
	origin := NormalizeOrigin(rawURL)
	s.mu.Lock()
	if capability == "" || capability == "*" {
		for k := range s.session {
			if strings.HasPrefix(k, origin+"|") {
				delete(s.session, k)
			}
		}
	} else {
		delete(s.session, origin+"|"+capability)
	}
	s.mu.Unlock()

	records, err := s.loadDurable()
	if err != nil {
		return err
	}

	var filtered []PermissionRecord
	for _, r := range records {
		if r.Origin == origin {
			if capability != "" && capability != "*" && r.Capability != capability {
				filtered = append(filtered, r)
			}
			continue
		}
		filtered = append(filtered, r)
	}

	return s.writeDurable(filtered)
}

// List returns all currently active permissions (durable + session).
func (s *Store) List() []PermissionRecord {
	s.mu.RLock()
	var all []PermissionRecord
	for _, r := range s.session {
		all = append(all, r)
	}
	s.mu.RUnlock()

	durable, err := s.loadDurable()
	if err == nil {
		all = append(all, durable...)
	}
	return all
}

func (s *Store) loadDurable() ([]PermissionRecord, error) {
	p := osport.Current()
	f := p.PermissionsFile()
	data, err := os.ReadFile(f)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var records []PermissionRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, err
	}
	return records, nil
}

func (s *Store) writeDurable(records []PermissionRecord) error {
	p := osport.Current()
	f := p.PermissionsFile()
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	unlock, err := p.Lock(f + ".lock")
	if err == nil {
		defer unlock()
	}
	return writeDurableLocked(f, records)
}

func writeDurableLocked(f string, records []PermissionRecord) error {
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(f), "perms-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, 0o644)
	if err := os.Rename(tmpPath, f); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (s *Store) saveDurable(rec PermissionRecord) error {
	p := osport.Current()
	f := p.PermissionsFile()
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	unlock, err := p.Lock(f + ".lock")
	if err == nil {
		defer unlock()
	}
	records, _ := s.loadDurable()
	updated := false
	for i, r := range records {
		if r.Origin == rec.Origin && r.Capability == rec.Capability {
			records[i] = rec
			updated = true
			break
		}
	}
	if !updated {
		records = append(records, rec)
	}
	return writeDurableLocked(f, records)
}
