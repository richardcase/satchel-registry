package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMergeRetainsOnTransientErrorAndEvictsAfterMaxFailures(t *testing.T) {
	now := time.Date(2026, 11, 29, 6, 0, 0, 0, time.UTC)
	skill := SkillEntry{
		Name:        "demo",
		Source:      "org/repo/skills/demo",
		Repo:        "org/repo",
		Description: "A demo skill",
		Stars:       100,
		Curated:     true,
	}

	prev := &StateV1{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   now.Add(-24 * time.Hour),
		Repos: map[string]RepoState{
			"org/repo": {
				Repo:                "org/repo",
				HeadSHA:             "abc123",
				Curated:             true,
				ConsecutiveFailures: 1,
				Skills:              []SkillEntry{skill},
			},
			"org/flaky": {
				Repo:                "org/flaky",
				HeadSHA:             "def456",
				Curated:             false,
				ConsecutiveFailures: MaxConsecutiveFailures - 1,
				Skills: []SkillEntry{{
					Name:        "flaky",
					Source:      "org/flaky",
					Repo:        "org/flaky",
					Description: "About to hit eviction limit",
				}},
			},
			"org/deleted": {
				Repo:    "org/deleted",
				HeadSHA: "999",
				Curated: true,
				Skills: []SkillEntry{{
					Name:        "gone",
					Source:      "org/deleted",
					Repo:        "org/deleted",
					Description: "Deleted upstream",
				}},
			},
		},
	}

	results := []RepoResult{
		{Repo: "org/repo", Curated: true, TransientErr: errors.New("503 service unavailable")},
		{Repo: "org/flaky", Curated: false, TransientErr: errors.New("timeout")},
		{Repo: "org/deleted", Curated: true, NotFound: true},
	}

	idx, meta, state := Merge(prev, results, nil, now)

	if err := ValidateIndexV1(idx); err != nil {
		t.Fatalf("ValidateIndexV1: %v", err)
	}
	if len(idx.Skills) != 1 || idx.Skills[0].Name != "demo" {
		t.Fatalf("idx.Skills = %+v, want only retained 'demo'", idx.Skills)
	}
	if state.Repos["org/repo"].ConsecutiveFailures != 2 {
		t.Errorf("org/repo consecutive_failures = %d, want 2", state.Repos["org/repo"].ConsecutiveFailures)
	}
	if _, exists := state.Repos["org/flaky"]; exists {
		t.Errorf("org/flaky should have been evicted at %d failures", MaxConsecutiveFailures)
	}
	if _, exists := state.Repos["org/deleted"]; exists {
		t.Errorf("org/deleted should have been evicted immediately on 404")
	}
	if meta.SkillCount != 1 || meta.CuratedCount != 1 || meta.DiscoveredCount != 0 || meta.RepoCount != 1 {
		t.Errorf("meta = %+v, want 1 curated skill across 1 repo", meta)
	}
}

func TestMergeAppliesBlocklistAndOrdersDeterministically(t *testing.T) {
	now := time.Date(2026, 11, 29, 6, 0, 0, 0, time.UTC)
	results := []RepoResult{
		{
			Repo:    "community/popular",
			Curated: false,
			HeadSHA: "111",
			Skills: []SkillEntry{{
				Name:        "pop",
				Source:      "community/popular",
				Repo:        "community/popular",
				Description: "High-star discovered skill",
				Stars:       5000,
				Curated:     false,
			}},
		},
		{
			Repo:    "curated/small",
			Curated: true,
			HeadSHA: "222",
			Skills: []SkillEntry{{
				Name:        "cur",
				Source:      "curated/small",
				Repo:        "curated/small",
				Description: "Curated skill",
				Stars:       50,
				Curated:     true,
			}},
		},
		{
			Repo:    "spam/bad",
			Curated: false,
			HeadSHA: "333",
			Skills: []SkillEntry{{
				Name:        "spam",
				Source:      "spam/bad",
				Repo:        "spam/bad",
				Description: "Blocked",
				Stars:       9999,
			}},
		},
	}

	blocklist := map[string]bool{"spam/bad": true}
	idx, _, _ := Merge(nil, results, blocklist, now)

	if len(idx.Skills) != 2 {
		t.Fatalf("len(idx.Skills) = %d, want 2", len(idx.Skills))
	}
	if idx.Skills[0].Name != "cur" || idx.Skills[1].Name != "pop" {
		t.Errorf("order = [%s, %s], want curated before discovered", idx.Skills[0].Name, idx.Skills[1].Name)
	}
}

func TestValidateIndexV1RejectsContractViolations(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		idx  IndexV1
	}{
		{"wrong schema version", IndexV1{SchemaVersion: 2, GeneratedAt: now, Skills: []SkillEntry{}}},
		{"zero timestamp", IndexV1{SchemaVersion: 1, Skills: []SkillEntry{}}},
		{"nil skills slice", IndexV1{SchemaVersion: 1, GeneratedAt: now, Skills: nil}},
		{"invalid skill name", IndexV1{SchemaVersion: 1, GeneratedAt: now, Skills: []SkillEntry{{Name: "../bad", Source: "a/b", Description: "x"}}}},
		{"empty source", IndexV1{SchemaVersion: 1, GeneratedAt: now, Skills: []SkillEntry{{Name: "ok", Source: "", Description: "x"}}}},
		{"empty description", IndexV1{SchemaVersion: 1, GeneratedAt: now, Skills: []SkillEntry{{Name: "ok", Source: "a/b", Description: ""}}}},
		{"negative stars", IndexV1{SchemaVersion: 1, GeneratedAt: now, Skills: []SkillEntry{{Name: "ok", Source: "a/b", Description: "x", Stars: -1}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateIndexV1(tc.idx); err == nil {
				t.Errorf("ValidateIndexV1(%s) = nil, want error", tc.name)
			}
		})
	}
}

func TestLoadSourcesAndBlocklist(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "sources.toml")
	if err := os.WriteFile(srcPath, []byte("[[repo]]\nname = \"owner/one\"\n[[repo]]\nname = \"OWNER/ONE\"\n[[repo]]\nname = \"owner/two\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSources(srcPath)
	if err != nil {
		t.Fatalf("LoadSources: %v", err)
	}
	if len(got) != 2 || got[0] != "owner/one" || got[1] != "owner/two" {
		t.Errorf("LoadSources = %v, want deduplicated [owner/one owner/two]", got)
	}

	blPath := filepath.Join(dir, "blocklist.toml")
	if err := os.WriteFile(blPath, []byte("[[repo]]\nname = \"Spam/Repo\"\nreason = \"spam\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bl, err := LoadBlocklist(blPath)
	if err != nil {
		t.Fatalf("LoadBlocklist: %v", err)
	}
	if !bl["spam/repo"] {
		t.Errorf("blocklist missing lowercase key spam/repo: %v", bl)
	}
}
