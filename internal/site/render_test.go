package site

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/richardcase/satchel-registry/internal/catalog"
)

func TestRenderWritesContractCompliantV1APIAndStaticSite(t *testing.T) {
	now := time.Date(2026, 11, 29, 6, 0, 0, 0, time.UTC)
	idx := catalog.IndexV1{
		SchemaVersion: catalog.SchemaVersion,
		GeneratedAt:   now,
		Skills: []catalog.SkillEntry{{
			Name:          "frontend-design",
			Source:        "anthropics/skills/skills/frontend-design",
			Repo:          "anthropics/skills",
			Description:   "Guidance for visual design.",
			Tags:          []string{"design", "ui"},
			Agents:        []string{"claude", "codex"},
			Stars:         1000,
			RepoUpdatedAt: now.Add(-24 * time.Hour),
			License:       "Apache-2.0",
			Curated:       true,
		}},
	}
	meta := catalog.MetaV1{
		SchemaVersion: catalog.SchemaVersion,
		GeneratedAt:   now,
		SkillCount:    1,
		CuratedCount:  1,
		RepoCount:     1,
	}
	state := catalog.StateV1{
		SchemaVersion: catalog.SchemaVersion,
		GeneratedAt:   now,
		Repos:         map[string]catalog.RepoState{},
	}

	outDir := t.TempDir()
	if err := Render(outDir, idx, meta, state); err != nil {
		t.Fatalf("Render: %v", err)
	}

	blob, err := os.ReadFile(filepath.Join(outDir, "v1", "index.json"))
	if err != nil {
		t.Fatalf("read v1/index.json: %v", err)
	}
	var decoded catalog.IndexV1
	if err := json.Unmarshal(blob, &decoded); err != nil {
		t.Fatalf("decode v1/index.json: %v", err)
	}
	if err := catalog.ValidateIndexV1(decoded); err != nil {
		t.Fatalf("decoded v1/index.json violates contract: %v", err)
	}
	if len(decoded.Skills) != 1 || decoded.Skills[0].Name != "frontend-design" {
		t.Errorf("decoded skills = %+v", decoded.Skills)
	}

	for _, rel := range []string{".nojekyll", "index.html", "app.js", "styles.css", "v1/meta.json", "v1/state.json"} {
		if _, err := os.Stat(filepath.Join(outDir, rel)); err != nil {
			t.Errorf("missing rendered file %s: %v", rel, err)
		}
	}

	html, err := os.ReadFile(filepath.Join(outDir, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), "Submit a Skill") {
		t.Errorf("index.html missing Submit a Skill UI")
	}
	if !strings.Contains(string(html), "Third-party skills disclaimer") {
		t.Errorf("index.html missing disclaimer")
	}
	if !strings.Contains(string(html), "brew install richardcase/tap/satchel") {
		t.Errorf("index.html missing satchel quick-install command")
	}
	if !strings.Contains(string(html), "https://github.com/richardcase/satchel") {
		t.Errorf("index.html missing satchel repository link")
	}
}

func TestRenderRejectsContractViolation(t *testing.T) {
	bad := catalog.IndexV1{
		SchemaVersion: 99,
		GeneratedAt:   time.Now().UTC(),
		Skills:        []catalog.SkillEntry{},
	}
	if err := Render(t.TempDir(), bad, catalog.MetaV1{}, catalog.StateV1{}); err == nil {
		t.Fatal("Render: want error for invalid schema_version, got nil")
	}
}
