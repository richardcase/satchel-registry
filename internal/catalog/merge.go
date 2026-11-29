package catalog

import (
	"slices"
	"strings"
	"time"
)

// RepoResult is the outcome of attempting to index one GitHub repository.
type RepoResult struct {
	Repo    string
	Curated bool
	HeadSHA string
	Skills  []SkillEntry

	// NotFound marks a confirmed 404/410/private/archived removal, which evicts
	// the repository immediately rather than retaining stale data.
	NotFound bool
	// TransientErr marks a rate limit, 5xx, or network timeout where retaining
	// the previous state is safer than deleting known-good entries.
	TransientErr error
}

// Merge combines current run results with the previous StateV1 (which may be
// nil on the first run), applying blocklist exclusions, transient-error
// retention, 3-strike eviction, and deterministic sorting.
func Merge(prev *StateV1, results []RepoResult, blocklist map[string]bool, now time.Time) (IndexV1, MetaV1, StateV1) {
	nowUTC := now.UTC().Truncate(time.Second)
	nextRepos := make(map[string]RepoState, len(results))

	prevRepos := map[string]RepoState{}
	if prev != nil && prev.Repos != nil {
		prevRepos = prev.Repos
	}

	for _, res := range results {
		key := strings.ToLower(res.Repo)
		if blocklist[key] {
			continue
		}

		if res.NotFound {
			continue
		}

		if res.TransientErr != nil {
			old, ok := prevRepos[key]
			if !ok {
				continue
			}
			failures := old.ConsecutiveFailures + 1
			if failures >= MaxConsecutiveFailures {
				continue
			}
			old.ConsecutiveFailures = failures
			old.LastError = res.TransientErr.Error()
			old.Curated = res.Curated
			for i := range old.Skills {
				old.Skills[i].Curated = res.Curated
			}
			nextRepos[key] = old
			continue
		}

		if len(res.Skills) == 0 {
			continue
		}

		skillsCopy := make([]SkillEntry, len(res.Skills))
		copy(skillsCopy, res.Skills)
		nextRepos[key] = RepoState{
			Repo:                res.Repo,
			HeadSHA:             res.HeadSHA,
			Curated:             res.Curated,
			ConsecutiveFailures: 0,
			Skills:              skillsCopy,
		}
	}

	allSkills := make([]SkillEntry, 0)
	curatedCount := 0
	discoveredCount := 0
	for _, rs := range nextRepos {
		for _, s := range rs.Skills {
			allSkills = append(allSkills, s)
			if s.Curated {
				curatedCount++
			} else {
				discoveredCount++
			}
		}
	}

	// Deterministic order: curated first, then stars descending, then name and
	// source ascending.
	slices.SortFunc(allSkills, func(a, b SkillEntry) int {
		if a.Curated != b.Curated {
			if a.Curated {
				return -1
			}
			return 1
		}
		if a.Stars != b.Stars {
			return b.Stars - a.Stars
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Source), strings.ToLower(b.Source))
	})

	idx := IndexV1{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   nowUTC,
		Skills:        allSkills,
	}
	meta := MetaV1{
		SchemaVersion:   SchemaVersion,
		GeneratedAt:     nowUTC,
		SkillCount:      len(allSkills),
		CuratedCount:    curatedCount,
		DiscoveredCount: discoveredCount,
		RepoCount:       len(nextRepos),
	}
	state := StateV1{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   nowUTC,
		Repos:         nextRepos,
	}
	return idx, meta, state
}

// RefreshCachedSkills returns a copy of previous skills updated with fresher
// repository metadata when the repository's HEAD SHA has not changed.
func RefreshCachedSkills(prev []SkillEntry, repo string, stars int, updatedAt time.Time, license string, topics []string, curated bool) []SkillEntry {
	out := make([]SkillEntry, len(prev))
	for i, s := range prev {
		s.Repo = repo
		s.Stars = stars
		s.RepoUpdatedAt = updatedAt.UTC().Truncate(time.Second)
		s.License = license
		s.Curated = curated
		s.Tags = NormalizeTags(s.Tags, topics, 10)
		out[i] = s
	}
	return out
}
