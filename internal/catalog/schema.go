// Package catalog defines the Satchel Registry API v1 schema, configuration
// files (sources.toml, blocklist.toml), contract validation, and resilient
// state merging across indexing runs.
package catalog

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/richardcase/satchel-registry/internal/discover"
)

// SchemaVersion is the API contract version implemented by this registry.
// See https://github.com/richardcase/satchel/blob/main/docs/registry-api.md.
const SchemaVersion = 1

// MaxConsecutiveFailures is how many consecutive transient fetch failures a
// repository survives before being evicted from the published index.
const MaxConsecutiveFailures = 3

var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ValidateRepoName checks that repo is a canonical GitHub "owner/repo" string.
func ValidateRepoName(repo string) error {
	if !repoNameRe.MatchString(repo) {
		return fmt.Errorf("invalid repository name %q: expected owner/repo", repo)
	}
	return nil
}

// IndexV1 is the top-level JSON document published at /v1/index.json.
type IndexV1 struct {
	SchemaVersion int          `json:"schema_version"`
	GeneratedAt   time.Time    `json:"generated_at"`
	Skills        []SkillEntry `json:"skills"`
}

// SkillEntry is one skill record in IndexV1, adhering to the Satchel Registry
// API v1 contract.
type SkillEntry struct {
	Name          string    `json:"name"`
	Source        string    `json:"source"`
	Repo          string    `json:"repo,omitempty"`
	Description   string    `json:"description"`
	Tags          []string  `json:"tags,omitempty"`
	Agents        []string  `json:"agents,omitempty"`
	Stars         int       `json:"stars,omitempty"`
	RepoUpdatedAt time.Time `json:"repo_updated_at,omitempty"`
	License       string    `json:"license,omitempty"`
	Curated       bool      `json:"curated,omitempty"`
}

// MetaV1 is the companion summary published at /v1/meta.json.
type MetaV1 struct {
	SchemaVersion   int       `json:"schema_version"`
	GeneratedAt     time.Time `json:"generated_at"`
	SkillCount      int       `json:"skill_count"`
	CuratedCount    int       `json:"curated_count"`
	DiscoveredCount int       `json:"discovered_count"`
	RepoCount       int       `json:"repo_count"`
}

// StateV1 records per-repository indexing state between scheduled runs so
// unchanged repositories skip tarball downloads and transient failures retain
// last-known-good skills.
type StateV1 struct {
	SchemaVersion int                  `json:"schema_version"`
	GeneratedAt   time.Time            `json:"generated_at"`
	Repos         map[string]RepoState `json:"repos"`
}

// RepoState tracks the last indexed commit and failure counter for one repo.
type RepoState struct {
	Repo                string       `json:"repo"`
	HeadSHA             string       `json:"head_sha"`
	Curated             bool         `json:"curated"`
	ConsecutiveFailures int          `json:"consecutive_failures,omitempty"`
	LastError           string       `json:"last_error,omitempty"`
	Skills              []SkillEntry `json:"skills"`
}

// SourcesFile is the parsed representation of sources.toml.
type SourcesFile struct {
	Repos []SourceRepo `toml:"repo"`
}

// SourceRepo is one curated repository entry in sources.toml.
type SourceRepo struct {
	Name string `toml:"name"`
}

// BlocklistFile is the parsed representation of blocklist.toml.
type BlocklistFile struct {
	Repos []BlockedRepo `toml:"repo"`
}

// BlockedRepo is one excluded repository entry in blocklist.toml.
type BlockedRepo struct {
	Name   string `toml:"name"`
	Reason string `toml:"reason,omitempty"`
}

// LoadSources reads and validates a sources.toml file, returning deduplicated
// repository names in order.
func LoadSources(path string) ([]string, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var sf SourcesFile
	if err := toml.Unmarshal(blob, &sf); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	seen := make(map[string]bool, len(sf.Repos))
	out := make([]string, 0, len(sf.Repos))
	for _, r := range sf.Repos {
		name := strings.TrimSpace(r.Name)
		if err := ValidateRepoName(name); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out, nil
}

// LoadBlocklist reads blocklist.toml into a lowercase lookup map. A missing
// file is treated as an empty blocklist.
func LoadBlocklist(path string) (map[string]bool, error) {
	out := make(map[string]bool)
	if path == "" {
		return out, nil
	}
	blob, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var bf BlocklistFile
	if err := toml.Unmarshal(blob, &bf); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, r := range bf.Repos {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			continue
		}
		if err := ValidateRepoName(name); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out[strings.ToLower(name)] = true
	}
	return out, nil
}

// ValidateIndexV1 checks that idx strictly conforms to the Satchel Registry
// API v1 contract.
func ValidateIndexV1(idx IndexV1) error {
	if idx.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schema_version = %d, want %d", idx.SchemaVersion, SchemaVersion)
	}
	if idx.GeneratedAt.IsZero() {
		return fmt.Errorf("generated_at must not be zero")
	}
	if idx.Skills == nil {
		return fmt.Errorf("skills must be a non-nil slice so JSON encodes [] rather than null")
	}
	for i, s := range idx.Skills {
		if err := discover.ValidateSkillName(s.Name); err != nil {
			return fmt.Errorf("skills[%d] (%q): %w", i, s.Name, err)
		}
		if strings.TrimSpace(s.Source) == "" {
			return fmt.Errorf("skills[%d] (%q): source is empty", i, s.Name)
		}
		if strings.TrimSpace(s.Description) == "" {
			return fmt.Errorf("skills[%d] (%q): description is empty", i, s.Name)
		}
		if s.Stars < 0 {
			return fmt.Errorf("skills[%d] (%q): stars (%d) must be >= 0", i, s.Name, s.Stars)
		}
	}
	return nil
}

// NormalizeTags merges skill frontmatter tags and GitHub repository topics into
// a deduplicated, sorted, lowercase slice capped at maxTags.
func NormalizeTags(frontmatterTags, repoTopics []string, maxTags int) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(list []string) {
		for _, raw := range list {
			tag := strings.ToLower(strings.TrimSpace(raw))
			if tag == "" || seen[tag] {
				continue
			}
			seen[tag] = true
			out = append(out, tag)
		}
	}
	add(frontmatterTags)
	add(repoTopics)
	slices.Sort(out)
	if maxTags > 0 && len(out) > maxTags {
		out = out[:maxTags]
	}
	return out
}

// NormalizeAgents cleans and deduplicates declared agent names.
func NormalizeAgents(agents []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, raw := range agents {
		a := strings.ToLower(strings.TrimSpace(raw))
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out
}

// BuildSource constructs the satchel-installable source string for a skill in
// repo at relative directory rel.
func BuildSource(repo, rel string) string {
	if rel == "" || rel == "." {
		return repo
	}
	return repo + "/" + strings.TrimPrefix(rel, "/")
}
