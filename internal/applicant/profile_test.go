package applicant

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfileRoundTripAndDomainResolution(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)

	defaultResume := filepath.Join(tmp, "resume_general.pdf")
	aiResume := filepath.Join(tmp, "resume_ai.pdf")
	if err := os.WriteFile(defaultResume, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aiResume, []byte("pdf-ai"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := &Profile{
		Personal: PersonalInfo{Name: "Arnav", Email: "arnav@example.com"},
		Links:    LinksInfo{ResumePath: defaultResume},
		RolePitches: map[string]RolePitch{
			"ai": {
				ResumePath: aiResume,
				Projects:   []string{"LLM Browser Agent"},
			},
			"swe": {
				Projects: []string{"Go CLI"},
			},
		},
	}
	if err := Save(p); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Personal.Name != "Arnav" {
		t.Fatalf("unexpected name: %q", loaded.Personal.Name)
	}

	aiView := loaded.ResolveForDomain("ai")
	if aiView.ResumePath != aiResume {
		t.Fatalf("expected AI resume %q, got %q", aiResume, aiView.ResumePath)
	}
	if aiView.RolePitch == nil || len(aiView.RolePitch.Projects) != 1 {
		t.Fatalf("expected AI projects, got %+v", aiView.RolePitch)
	}

	sweView := loaded.ResolveForDomain("swe")
	if sweView.ResumePath != defaultResume {
		t.Fatalf("expected SWE to fall back to default resume %q, got %q", defaultResume, sweView.ResumePath)
	}
}

func TestProfileRejectsSensitiveResumePath(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)

	sshDir := filepath.Join(tmp, ".ssh")
	_ = os.MkdirAll(sshDir, 0o755)
	idRsa := filepath.Join(sshDir, "id_rsa")
	_ = os.WriteFile(idRsa, []byte("key"), 0o600)

	if _, err := MergePatch([]byte(`{"links":{"resume_path":` + `"` + filepath.ToSlash(idRsa) + `"` + `}}`)); err == nil {
		t.Fatal("expected MergePatch to reject .ssh/id_rsa")
	}

	envFile := filepath.Join(tmp, ".env")
	_ = os.WriteFile(envFile, []byte("SECRET=1"), 0o600)
	if _, err := MergePatch([]byte(`{"role_pitches":{"ai":{"resume_path":` + `"` + filepath.ToSlash(envFile) + `"` + `}}}`)); err == nil {
		t.Fatal("expected MergePatch to reject .env")
	}
}
