// Package applicant manages the local domain-aware applicant profile stored
// at <DataRoot>/applicant_profile.json (auto-importing from sibling
// <LocalAppData>/apply-karo/applicant_profile.json when present).
package applicant

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"bxw/internal/osport"
	"bxw/internal/safety"
)

type PersonalInfo struct {
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	Phone    string `json:"phone,omitempty"`
	City     string `json:"city,omitempty"`
	Country  string `json:"country,omitempty"`
	Location string `json:"location,omitempty"`
}

type LinksInfo struct {
	ResumePath string `json:"resume_path,omitempty"`
	LinkedIn   string `json:"linkedin,omitempty"`
	GitHub     string `json:"github,omitempty"`
	Portfolio  string `json:"portfolio,omitempty"`
	LeetCode   string `json:"leetcode,omitempty"`
}

type EducationInfo struct {
	University string `json:"university,omitempty"`
	Degree     string `json:"degree,omitempty"`
	Branch     string `json:"branch,omitempty"`
	GradYear   string `json:"grad_year,omitempty"`
	CGPA       string `json:"cgpa,omitempty"`
}

type PreferencesInfo struct {
	Locations    []string `json:"locations,omitempty"`
	MinStipend   string   `json:"min_stipend,omitempty"`
	Availability string   `json:"availability,omitempty"`
	WorkAuth     string   `json:"work_auth,omitempty"`
}

type RolePitch struct {
	ResumePath string            `json:"resume_path,omitempty"`
	Skills     string            `json:"skills,omitempty"`
	Projects   []string          `json:"projects,omitempty"`
	Summary    string            `json:"summary,omitempty"`
	Custom     map[string]string `json:"custom_answers,omitempty"`
}

type Profile struct {
	Personal    PersonalInfo         `json:"personal,omitempty"`
	Links       LinksInfo            `json:"links,omitempty"`
	Education   EducationInfo        `json:"education,omitempty"`
	Preferences PreferencesInfo      `json:"preferences,omitempty"`
	Custom      map[string]string    `json:"custom_answers,omitempty"`
	RolePitches map[string]RolePitch `json:"role_pitches,omitempty"`
}

type ResolvedView struct {
	Profile        *Profile   `json:"profile"`
	Domain         string     `json:"domain,omitempty"`
	ResumePath     string     `json:"resume_path,omitempty"`
	RolePitch      *RolePitch `json:"role_pitch,omitempty"`
	ResumeValidErr string     `json:"resume_validation_error,omitempty"`
}

func profilePath() string {
	return filepath.Join(osport.Current().DataRoot(), "applicant_profile.json")
}

func siblingImportPath() string {
	return filepath.Join(osport.Current().LocalAppData(), "apply-karo", "applicant_profile.json")
}

// Load reads <DataRoot>/applicant_profile.json, auto-importing from
// <LocalAppData>/apply-karo/applicant_profile.json if bxw's file does not exist.
func Load() (*Profile, error) {
	p := &Profile{}
	path := profilePath()
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		// Auto-import from sibling apply-karo profile if present
		sib := siblingImportPath()
		sibData, sibErr := os.ReadFile(sib)
		if sibErr == nil && len(sibData) > 0 {
			if json.Unmarshal(sibData, p) == nil {
				_ = Save(p)
				return p, nil
			}
		}
		return p, nil
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, p); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Save validates any resume paths and writes p to <DataRoot>/applicant_profile.json.
func Save(p *Profile) error {
	if p == nil {
		p = &Profile{}
	}
	if rp := strings.TrimSpace(p.Links.ResumePath); rp != "" {
		if err := safety.ValidateUploadPath(rp); err != nil {
			return err
		}
	}
	for _, pitch := range p.RolePitches {
		if rp := strings.TrimSpace(pitch.ResumePath); rp != "" {
			if err := safety.ValidateUploadPath(rp); err != nil {
				return err
			}
		}
	}
	path := profilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ResolveForDomain returns the profile with domain-specific resume_path and
// RolePitch resolved (preferring RolePitches[domain].ResumePath over Links.ResumePath).
func (p *Profile) ResolveForDomain(domain string) ResolvedView {
	view := ResolvedView{
		Profile:    p,
		Domain:     strings.ToLower(strings.TrimSpace(domain)),
		ResumePath: p.Links.ResumePath,
	}
	if view.Domain != "" && p.RolePitches != nil {
		if pitch, ok := p.RolePitches[view.Domain]; ok {
			pitchCopy := pitch
			view.RolePitch = &pitchCopy
			if strings.TrimSpace(pitch.ResumePath) != "" {
				view.ResumePath = pitch.ResumePath
			}
		}
	}
	if strings.TrimSpace(view.ResumePath) != "" {
		if err := safety.ValidateUploadPath(view.ResumePath); err != nil {
			view.ResumeValidErr = err.Error()
			view.ResumePath = ""
		}
	}
	return view
}

// MergePatch applies a partial JSON update to the stored profile, validates
// resume paths, and persists to disk.
func MergePatch(patchJSON []byte) (*Profile, error) {
	cur, err := Load()
	if err != nil {
		return nil, err
	}

	var incoming Profile
	if err := json.Unmarshal(patchJSON, &incoming); err != nil {
		return nil, err
	}

	if incoming.Personal.Name != "" {
		cur.Personal.Name = incoming.Personal.Name
	}
	if incoming.Personal.Email != "" {
		cur.Personal.Email = incoming.Personal.Email
	}
	if incoming.Personal.Phone != "" {
		cur.Personal.Phone = incoming.Personal.Phone
	}
	if incoming.Personal.City != "" {
		cur.Personal.City = incoming.Personal.City
	}
	if incoming.Personal.Country != "" {
		cur.Personal.Country = incoming.Personal.Country
	}
	if incoming.Personal.Location != "" {
		cur.Personal.Location = incoming.Personal.Location
	}

	if incoming.Links.ResumePath != "" {
		cur.Links.ResumePath = incoming.Links.ResumePath
	}
	if incoming.Links.LinkedIn != "" {
		cur.Links.LinkedIn = incoming.Links.LinkedIn
	}
	if incoming.Links.GitHub != "" {
		cur.Links.GitHub = incoming.Links.GitHub
	}
	if incoming.Links.Portfolio != "" {
		cur.Links.Portfolio = incoming.Links.Portfolio
	}
	if incoming.Links.LeetCode != "" {
		cur.Links.LeetCode = incoming.Links.LeetCode
	}

	if incoming.Education.University != "" {
		cur.Education.University = incoming.Education.University
	}
	if incoming.Education.Degree != "" {
		cur.Education.Degree = incoming.Education.Degree
	}
	if incoming.Education.Branch != "" {
		cur.Education.Branch = incoming.Education.Branch
	}
	if incoming.Education.GradYear != "" {
		cur.Education.GradYear = incoming.Education.GradYear
	}
	if incoming.Education.CGPA != "" {
		cur.Education.CGPA = incoming.Education.CGPA
	}

	if len(incoming.Preferences.Locations) > 0 {
		cur.Preferences.Locations = incoming.Preferences.Locations
	}
	if incoming.Preferences.MinStipend != "" {
		cur.Preferences.MinStipend = incoming.Preferences.MinStipend
	}
	if incoming.Preferences.Availability != "" {
		cur.Preferences.Availability = incoming.Preferences.Availability
	}
	if incoming.Preferences.WorkAuth != "" {
		cur.Preferences.WorkAuth = incoming.Preferences.WorkAuth
	}

	if len(incoming.Custom) > 0 {
		if cur.Custom == nil {
			cur.Custom = make(map[string]string)
		}
		for k, v := range incoming.Custom {
			cur.Custom[k] = v
		}
	}

	if len(incoming.RolePitches) > 0 {
		if cur.RolePitches == nil {
			cur.RolePitches = make(map[string]RolePitch)
		}
		for dom, incPitch := range incoming.RolePitches {
			key := strings.ToLower(strings.TrimSpace(dom))
			existing := cur.RolePitches[key]
			if incPitch.ResumePath != "" {
				existing.ResumePath = incPitch.ResumePath
			}
			if incPitch.Skills != "" {
				existing.Skills = incPitch.Skills
			}
			if len(incPitch.Projects) > 0 {
				existing.Projects = incPitch.Projects
			}
			if incPitch.Summary != "" {
				existing.Summary = incPitch.Summary
			}
			if len(incPitch.Custom) > 0 {
				if existing.Custom == nil {
					existing.Custom = make(map[string]string)
				}
				for k, v := range incPitch.Custom {
					existing.Custom[k] = v
				}
			}
			cur.RolePitches[key] = existing
		}
	}

	if err := Save(cur); err != nil {
		return nil, err
	}
	return cur, nil
}
