// Command indexer builds the satchel skills registry: it indexes curated
// repositories from sources.toml plus optional automated GitHub discovery,
// validates every SKILL.md against satchel's rules, merges resiliently with the
// previous state, and renders the Satchel Registry API v1 JSON endpoints and
// static web directory.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/richardcase/satchel-registry/internal/catalog"
	"github.com/richardcase/satchel-registry/internal/discover"
	"github.com/richardcase/satchel-registry/internal/github"
	"github.com/richardcase/satchel-registry/internal/site"
)

type config struct {
	sourcesPath   string
	blocklistPath string
	prevState     string
	outDir        string
	discover      bool
	minStars      int
	maxDiscovered int
	checkRepo     string
}

func main() {
	var cfg config
	flag.StringVar(&cfg.sourcesPath, "sources", "sources.toml", "path to curated repositories TOML file")
	flag.StringVar(&cfg.blocklistPath, "blocklist", "blocklist.toml", "path to blocklisted repositories TOML file")
	flag.StringVar(&cfg.prevState, "prev-state", "", "URL or path to previous v1/state.json for SHA-skipping and transient-error fallback")
	flag.StringVar(&cfg.outDir, "out", "dist", "output directory for API JSON and static web directory")
	flag.BoolVar(&cfg.discover, "discover", true, "run automated GitHub repository discovery in addition to sources.toml")
	flag.IntVar(&cfg.minStars, "min-stars", 25, "minimum stars required for auto-discovered repositories")
	flag.IntVar(&cfg.maxDiscovered, "max-discovered", 250, "maximum auto-discovered repositories to index per run")
	flag.StringVar(&cfg.checkRepo, "check-repo", "", "validate a single owner/repo and print a Markdown report (used by PR and submission checks)")
	flag.Parse()

	gh := &github.Client{
		Token: os.Getenv("GITHUB_TOKEN"),
	}

	ctx := context.Background()
	if cfg.checkRepo != "" {
		report, err := checkRepo(ctx, gh, cfg.checkRepo)
		if report != "" {
			fmt.Print(report)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "indexer: %v\n", err)
			os.Exit(1)
		}
		return
	}

	summary, err := runIndex(ctx, gh, http.DefaultClient, cfg, time.Now)
	if err != nil {
		fmt.Fprintf(os.Stderr, "indexer: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(summary)
}

func runIndex(ctx context.Context, gh github.API, httpClient *http.Client, cfg config, now func() time.Time) (string, error) {
	curatedRepos, err := catalog.LoadSources(cfg.sourcesPath)
	if err != nil {
		return "", err
	}
	blocklist, err := catalog.LoadBlocklist(cfg.blocklistPath)
	if err != nil {
		return "", err
	}
	prev, err := loadPrevState(ctx, httpClient, cfg.prevState)
	if err != nil {
		fmt.Fprintf(os.Stderr, "indexer: warning: could not load previous state (%v); continuing fresh\n", err)
	}

	prevRepos := map[string]catalog.RepoState{}
	if prev != nil && prev.Repos != nil {
		prevRepos = prev.Repos
	}

	type job struct {
		repoName  string
		preloaded *github.Repo
		curated   bool
		prev      catalog.RepoState
	}

	curatedSet := make(map[string]bool, len(curatedRepos))
	var jobs []job

	for _, repoName := range curatedRepos {
		key := strings.ToLower(repoName)
		curatedSet[key] = true
		if blocklist[key] {
			continue
		}
		jobs = append(jobs, job{
			repoName: repoName,
			curated:  true,
			prev:     prevRepos[key],
		})
	}

	discoveredCandidates := 0
	if cfg.discover {
		fmt.Fprintf(os.Stderr, "indexer: running automated GitHub discovery (min-stars=%d, max=%d)...\n", cfg.minStars, cfg.maxDiscovered)
		discovered, derr := gh.DiscoverRepos(ctx, cfg.minStars, cfg.maxDiscovered)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "indexer: warning: automated discovery failed (%v); continuing with curated repos\n", derr)
		} else {
			for i := range discovered {
				r := discovered[i]
				key := strings.ToLower(r.FullName)
				if curatedSet[key] || blocklist[key] {
					continue
				}
				discoveredCandidates++
				rCopy := r
				jobs = append(jobs, job{
					repoName:  r.FullName,
					preloaded: &rCopy,
					curated:   false,
					prev:      prevRepos[key],
				})
			}
		}
	}

	fmt.Fprintf(os.Stderr, "indexer: scanning %d repositories (%d curated, %d discovered)...\n", len(jobs), len(jobs)-discoveredCandidates, discoveredCandidates)

	results := make([]catalog.RepoResult, len(jobs))
	const workers = 4
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Add(1)
		go func(idx int, jb job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = indexRepo(ctx, gh, jb.repoName, jb.preloaded, jb.curated, jb.prev)
		}(i, j)
	}
	wg.Wait()

	idx, meta, state := catalog.Merge(prev, results, blocklist, now())
	if err := site.Render(cfg.outDir, idx, meta, state); err != nil {
		return "", err
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Indexed %d skills (%d curated, %d discovered) across %d repositories (discovery candidates evaluated: %d)\n",
		meta.SkillCount, meta.CuratedCount, meta.DiscoveredCount, meta.RepoCount, discoveredCandidates)
	return b.String(), nil
}

func indexRepo(ctx context.Context, gh github.API, repoName string, preloaded *github.Repo, curated bool, prev catalog.RepoState) catalog.RepoResult {
	res := catalog.RepoResult{Repo: repoName, Curated: curated}

	var repo github.Repo
	if preloaded != nil && preloaded.DefaultBranch != "" {
		repo = *preloaded
	} else {
		var err error
		repo, err = gh.RepoMeta(ctx, repoName)
		if err != nil {
			if errors.Is(err, github.ErrNotFound) {
				res.NotFound = true
			} else {
				res.TransientErr = err
			}
			return res
		}
	}

	if repo.Archived || repo.Disabled || (!curated && repo.Fork) {
		res.NotFound = true
		return res
	}
	if repo.FullName != "" {
		res.Repo = repo.FullName
	}

	sha, err := gh.BranchSHA(ctx, res.Repo, repo.DefaultBranch)
	if err != nil {
		if errors.Is(err, github.ErrNotFound) {
			res.NotFound = true
		} else {
			res.TransientErr = err
		}
		return res
	}
	res.HeadSHA = sha

	// Skip tarball download when HEAD commit has not moved since the last
	// successful scan, refreshing only repo metadata (stars, pushed_at, topics).
	if prev.HeadSHA != "" && prev.HeadSHA == sha && len(prev.Skills) > 0 {
		res.Skills = catalog.RefreshCachedSkills(
			prev.Skills,
			res.Repo,
			repo.Stars,
			repo.PushedAt,
			repo.LicenseID(),
			repo.Topics,
			curated,
		)
		return res
	}

	rc, err := gh.DownloadTarball(ctx, res.Repo, sha)
	if err != nil {
		if errors.Is(err, github.ErrNotFound) {
			res.NotFound = true
		} else {
			res.TransientErr = err
		}
		return res
	}
	defer func() { _ = rc.Close() }()

	found, _, err := discover.WalkTarGz(rc)
	if err != nil {
		res.TransientErr = err
		return res
	}

	res.Skills = buildEntries(repo, found, curated)
	return res
}

func buildEntries(repo github.Repo, skills []discover.Skill, curated bool) []catalog.SkillEntry {
	var out []catalog.SkillEntry
	for _, s := range skills {
		if len(discover.LintErrors(s)) > 0 {
			continue
		}
		out = append(out, catalog.SkillEntry{
			Name:          strings.TrimSpace(s.Name),
			Source:        catalog.BuildSource(repo.FullName, s.Rel),
			Repo:          repo.FullName,
			Description:   strings.TrimSpace(s.Description),
			Tags:          catalog.NormalizeTags(s.Tags, repo.Topics, 10),
			Agents:        catalog.NormalizeAgents(s.Agents),
			Stars:         repo.Stars,
			RepoUpdatedAt: repo.PushedAt.UTC().Truncate(time.Second),
			License:       repo.LicenseID(),
			Curated:       curated,
		})
	}
	return out
}

func checkRepo(ctx context.Context, gh github.API, repoName string) (string, error) {
	if err := catalog.ValidateRepoName(repoName); err != nil {
		return "", err
	}
	repo, err := gh.RepoMeta(ctx, repoName)
	if err != nil {
		return fmt.Sprintf("### Validation failed for `%s`\n\nCould not fetch repository metadata: %v\n", repoName, err), err
	}
	if repo.Archived || repo.Disabled {
		err := fmt.Errorf("repository %s is archived or disabled", repo.FullName)
		return fmt.Sprintf("### Validation failed for `%s`\n\n%v\n", repo.FullName, err), err
	}

	sha, err := gh.BranchSHA(ctx, repo.FullName, repo.DefaultBranch)
	if err != nil {
		return fmt.Sprintf("### Validation failed for `%s`\n\nCould not resolve default branch `%s`: %v\n", repo.FullName, repo.DefaultBranch, err), err
	}
	rc, err := gh.DownloadTarball(ctx, repo.FullName, sha)
	if err != nil {
		return fmt.Sprintf("### Validation failed for `%s`\n\nCould not download tarball: %v\n", repo.FullName, err), err
	}
	defer func() { _ = rc.Close() }()

	found, skipped, err := discover.WalkTarGz(rc)
	if err != nil {
		return fmt.Sprintf("### Validation failed for `%s`\n\nCould not scan archive: %v\n", repo.FullName, err), err
	}

	var valid []catalog.SkillEntry
	var lintIssues []string
	for _, s := range found {
		if errs := discover.LintErrors(s); len(errs) > 0 {
			lintIssues = append(lintIssues, fmt.Sprintf("- `%s`: %s", s.Rel, strings.Join(errs, "; ")))
			continue
		}
		valid = append(valid, catalog.SkillEntry{
			Name:        strings.TrimSpace(s.Name),
			Source:      catalog.BuildSource(repo.FullName, s.Rel),
			Description: strings.TrimSpace(s.Description),
		})
	}
	for _, msg := range skipped {
		lintIssues = append(lintIssues, "- "+msg)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "### Validation report for `%s`\n\n", repo.FullName)
	fmt.Fprintf(&b, "- **Stars:** %d\n", repo.Stars)
	if lic := repo.LicenseID(); lic != "" {
		fmt.Fprintf(&b, "- **License:** %s\n", lic)
	}
	if repo.Fork {
		b.WriteString("- **Note:** Repository is a fork.\n")
	}
	fmt.Fprintf(&b, "- **Valid skills discovered:** %d\n\n", len(valid))

	for _, s := range valid {
		fmt.Fprintf(&b, "- `%s` (`%s`) — %s\n", s.Name, s.Source, s.Description)
	}
	if len(lintIssues) > 0 {
		b.WriteString("\n#### Skipped / lint issues\n\n")
		for _, issue := range lintIssues {
			b.WriteString(issue + "\n")
		}
	}

	if len(valid) == 0 {
		return b.String(), fmt.Errorf("%s contains no valid SKILL.md files passing lint", repo.FullName)
	}
	return b.String(), nil
}

func loadPrevState(ctx context.Context, client *http.Client, location string) (*catalog.StateV1, error) {
	if location == "" {
		return nil, nil
	}
	var blob []byte
	var err error
	if strings.HasPrefix(location, "http://") || strings.HasPrefix(location, "https://") {
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
		if rerr != nil {
			return nil, rerr
		}
		resp, derr := client.Do(req)
		if derr != nil {
			return nil, derr
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch %s: status %s", location, resp.Status)
		}
		blob, err = io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	} else {
		blob, err = os.ReadFile(location)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	var st catalog.StateV1
	if err := json.Unmarshal(blob, &st); err != nil {
		return nil, fmt.Errorf("parse previous state: %w", err)
	}
	return &st, nil
}
