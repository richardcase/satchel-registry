package discover

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

func buildTarGz(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestWalkTarGzDiscoversSkillsAndSkipsNestedAndIgnoredDirs(t *testing.T) {
	tarball := buildTarGz(t, map[string]string{
		"org-repo-abc123/README.md":                             "# Hello",
		"org-repo-abc123/skills/alpha/SKILL.md":                 "---\nname: alpha\ndescription: First skill: with colon\ntags: [go, cli]\nagents: [claude, codex]\n---\nBody\n",
		"org-repo-abc123/skills/alpha/examples/nested/SKILL.md": "---\nname: nested\ndescription: Should be ignored\n---\n",
		"org-repo-abc123/node_modules/pkg/SKILL.md":             "---\nname: nm\ndescription: Ignored\n---\n",
		"org-repo-abc123/.git/SKILL.md":                         "---\nname: git\ndescription: Ignored\n---\n",
		"org-repo-abc123/a/b/c/d/e/f/too-deep/SKILL.md":         "---\nname: deep\ndescription: Too deep\n---\n",
		"org-repo-abc123/skills/beta/SKILL.md":                  "---\nname: beta\ndescription: Second skill\n---\n",
		"org-repo-abc123/skills/broken/SKILL.md":                "---\nname: [unterminated\n",
		"../escape/SKILL.md":                                    "---\nname: escape\ndescription: Path traversal\n---\n",
		"org-repo-abc123/skills/../../outside/SKILL.md":         "---\nname: outside\ndescription: Path traversal\n---\n",
	})

	skills, skipped, err := WalkTarGz(tarball)
	if err != nil {
		t.Fatalf("WalkTarGz: %v", err)
	}
	if len(skills) != 2 {
		t.Fatalf("got %d skills (%+v), want 2", len(skills), skills)
	}
	if skills[0].Name != "alpha" || skills[0].Rel != "skills/alpha" {
		t.Errorf("skills[0] = %+v, want alpha at skills/alpha", skills[0])
	}
	if skills[0].Description != "First skill: with colon" {
		t.Errorf("skills[0].Description = %q, want unquoted colon preserved", skills[0].Description)
	}
	if skills[1].Name != "beta" || skills[1].Rel != "skills/beta" {
		t.Errorf("skills[1] = %+v, want beta at skills/beta", skills[1])
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "skills/broken") {
		t.Errorf("skipped = %+v, want skills/broken reported", skipped)
	}
}

func TestWalkTarGzRootSkillPreventsNestedDiscovery(t *testing.T) {
	tarball := buildTarGz(t, map[string]string{
		"org-repo-abc123/SKILL.md":             "---\nname: root-skill\ndescription: At repo root\n---\n",
		"org-repo-abc123/sub/example/SKILL.md": "---\nname: sub\ndescription: Nested under root skill\n---\n",
	})

	skills, _, err := WalkTarGz(tarball)
	if err != nil {
		t.Fatalf("WalkTarGz: %v", err)
	}
	if len(skills) != 1 || skills[0].Rel != "." || skills[0].Name != "root-skill" {
		t.Fatalf("skills = %+v, want only root-skill at '.'", skills)
	}
}

func TestValidateSkillNameRejectsUnsafeNames(t *testing.T) {
	cases := []struct {
		name    string
		wantErr bool
	}{
		{"valid-skill_1", false},
		{"", true},
		{".", true},
		{"..", true},
		{"../escape", true},
		{"a/b", true},
		{`a\b`, true},
		{"bad\x00name", true},
	}
	for _, tc := range cases {
		err := ValidateSkillName(tc.name)
		if (err != nil) != tc.wantErr {
			t.Errorf("ValidateSkillName(%q) err = %v, wantErr = %v", tc.name, err, tc.wantErr)
		}
	}
}

func TestLintErrors(t *testing.T) {
	valid := Skill{Meta: Meta{Name: "demo", Description: "A valid skill"}, Rel: "skills/demo"}
	if errs := LintErrors(valid); len(errs) != 0 {
		t.Errorf("LintErrors(valid) = %v, want empty", errs)
	}

	invalid := Skill{Meta: Meta{Name: "../bad", Description: ""}, Rel: "../escape"}
	if errs := LintErrors(invalid); len(errs) != 3 {
		t.Errorf("LintErrors(invalid) = %v, want 3 errors", errs)
	}
}
