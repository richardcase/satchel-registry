// Package github wraps the GitHub REST API endpoints used by the indexer to
// fetch repository metadata, commit SHAs, archive tarballs, and discover
// repositories publishing SKILL.md files.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// DefaultBaseURL is GitHub's public REST API root.
const DefaultBaseURL = "https://api.github.com"

var (
	// ErrNotFound reports a confirmed 404 or 410 response (repository deleted
	// or made private).
	ErrNotFound = errors.New("repository not found")
	// ErrRateLimited reports a 403/429 GitHub API rate-limit response.
	ErrRateLimited = errors.New("github API rate limited")
)

// Repo holds the repository metadata indexed alongside each skill.
type Repo struct {
	FullName      string    `json:"full_name"`
	DefaultBranch string    `json:"default_branch"`
	Stars         int       `json:"stargazers_count"`
	PushedAt      time.Time `json:"pushed_at"`
	Topics        []string  `json:"topics"`
	Fork          bool      `json:"fork"`
	Archived      bool      `json:"archived"`
	Disabled      bool      `json:"disabled"`
	License       *License  `json:"license"`
}

// License is the SPDX identifier block embedded in a GitHub repo payload.
type License struct {
	SPDXID string `json:"spdx_id"`
}

// LicenseID returns the repository's SPDX license identifier, or "" when unset
// or "NOASSERTION".
func (r Repo) LicenseID() string {
	if r.License == nil || r.License.SPDXID == "" || r.License.SPDXID == "NOASSERTION" {
		return ""
	}
	return r.License.SPDXID
}

// API is the GitHub surface the indexer depends on, behind an interface so
// indexer unit tests run offline against fakes.
type API interface {
	RepoMeta(ctx context.Context, ownerRepo string) (Repo, error)
	BranchSHA(ctx context.Context, ownerRepo, branch string) (string, error)
	DownloadTarball(ctx context.Context, ownerRepo, ref string) (io.ReadCloser, error)
	DiscoverRepos(ctx context.Context, minStars, maxRepos int) ([]Repo, error)
}

// Client talks to GitHub's REST API over HTTP.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
	UserAgent  string
}

func (c *Client) baseURL() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return DefaultBaseURL
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (c *Client) userAgent() string {
	if c.UserAgent != "" {
		return c.UserAgent
	}
	return "satchel-registry-indexer"
}

func (c *Client) newRequest(ctx context.Context, endpoint, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL()+endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request %s: %w", endpoint, err)
	}
	req.Header.Set("User-Agent", c.userAgent())
	if accept != "" {
		req.Header.Set("Accept", accept)
	} else {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return req, nil
}

func classifyStatus(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusGone:
		return fmt.Errorf("%w (%s)", ErrNotFound, resp.Status)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w (%s)", ErrRateLimited, resp.Status)
	case http.StatusForbidden:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
			return fmt.Errorf("%w (%s)", ErrRateLimited, resp.Status)
		}
		return fmt.Errorf("unexpected status %s", resp.Status)
	default:
		return fmt.Errorf("unexpected status %s", resp.Status)
	}
}

// RepoMeta fetches metadata for a single owner/repo.
func (c *Client) RepoMeta(ctx context.Context, ownerRepo string) (Repo, error) {
	req, err := c.newRequest(ctx, "/repos/"+ownerRepo, "")
	if err != nil {
		return Repo{}, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return Repo{}, fmt.Errorf("fetch repo %s: %w", ownerRepo, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return Repo{}, fmt.Errorf("fetch repo %s: %w", ownerRepo, classifyStatus(resp))
	}
	var r Repo
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return Repo{}, fmt.Errorf("decode repo %s: %w", ownerRepo, err)
	}
	return r, nil
}

// BranchSHA returns the current commit SHA for branch on owner/repo.
func (c *Client) BranchSHA(ctx context.Context, ownerRepo, branch string) (string, error) {
	endpoint := fmt.Sprintf("/repos/%s/commits/%s", ownerRepo, url.PathEscape(branch))
	req, err := c.newRequest(ctx, endpoint, "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("resolve head sha %s@%s: %w", ownerRepo, branch, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("resolve head sha %s@%s: %w", ownerRepo, branch, classifyStatus(resp))
	}
	blob, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return "", fmt.Errorf("read sha %s@%s: %w", ownerRepo, branch, err)
	}
	sha := strings.TrimSpace(string(blob))
	if sha == "" {
		return "", fmt.Errorf("empty commit sha for %s@%s", ownerRepo, branch)
	}
	return sha, nil
}

// DownloadTarball streams the gzip-compressed repository archive at ref.
func (c *Client) DownloadTarball(ctx context.Context, ownerRepo, ref string) (io.ReadCloser, error) {
	endpoint := fmt.Sprintf("/repos/%s/tarball/%s", ownerRepo, url.PathEscape(ref))
	req, err := c.newRequest(ctx, endpoint, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("download tarball %s@%s: %w", ownerRepo, ref, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download tarball %s@%s: %w", ownerRepo, ref, classifyStatus(resp))
	}
	return resp.Body, nil
}

var discoveryTopics = []string{
	"agent-skills",
	"claude-skills",
	"claude-code-skills",
	"codex-skills",
	"ai-agent-skills",
}

// DiscoverRepos finds public, non-fork, non-archived repositories with at least
// minStars stars that publish agent skills, combining topic searches with
// filename:SKILL.md code search when authenticated. Rate limits stop discovery
// gracefully and return whatever repositories were already gathered.
func (c *Client) DiscoverRepos(ctx context.Context, minStars, maxRepos int) ([]Repo, error) {
	byKey := make(map[string]Repo)

	for _, topic := range discoveryTopics {
		q := fmt.Sprintf("topic:%s stars:>=%d fork:false archived:false", topic, minStars)
		repos, err := c.searchRepositories(ctx, q, 100)
		if errors.Is(err, ErrRateLimited) {
			break
		}
		if err != nil {
			return nil, err
		}
		for _, r := range repos {
			if !eligibleRepo(r, minStars) {
				continue
			}
			byKey[strings.ToLower(r.FullName)] = r
		}
	}

	// Code search requires authentication on GitHub; skip gracefully when
	// running unauthenticated locally. Cap the number of RepoMeta lookups so
	// discovery stays fast and within GitHub's API budget.
	if c.Token != "" {
		codeRepoNames, err := c.searchSkillCodeRepos(ctx, 2)
		if err != nil && !errors.Is(err, ErrRateLimited) {
			return nil, err
		}
		metaLimit := maxRepos * 2
		if metaLimit <= 0 || metaLimit > 150 {
			metaLimit = 150
		}
		lookups := 0
		for _, fullName := range codeRepoNames {
			if lookups >= metaLimit {
				break
			}
			key := strings.ToLower(fullName)
			if _, seen := byKey[key]; seen {
				continue
			}
			lookups++
			r, rerr := c.RepoMeta(ctx, fullName)
			if errors.Is(rerr, ErrRateLimited) {
				break
			}
			if rerr != nil {
				continue
			}
			if eligibleRepo(r, minStars) {
				byKey[key] = r
			}
		}
	}

	out := make([]Repo, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Repo) int {
		if a.Stars != b.Stars {
			return b.Stars - a.Stars
		}
		return strings.Compare(strings.ToLower(a.FullName), strings.ToLower(b.FullName))
	})
	if maxRepos > 0 && len(out) > maxRepos {
		out = out[:maxRepos]
	}
	return out, nil
}

func eligibleRepo(r Repo, minStars int) bool {
	return r.FullName != "" && !r.Fork && !r.Archived && !r.Disabled && r.Stars >= minStars
}

func (c *Client) searchRepositories(ctx context.Context, query string, perPage int) ([]Repo, error) {
	endpoint := fmt.Sprintf("/search/repositories?q=%s&sort=stars&order=desc&per_page=%d", url.QueryEscape(query), perPage)
	req, err := c.newRequest(ctx, endpoint, "")
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("search repositories (%s): %w", query, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search repositories (%s): %w", query, classifyStatus(resp))
	}
	var payload struct {
		Items []Repo `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode repository search: %w", err)
	}
	return payload.Items, nil
}

func (c *Client) searchSkillCodeRepos(ctx context.Context, maxPages int) ([]string, error) {
	seen := make(map[string]bool)
	var out []string

	for page := 1; page <= maxPages; page++ {
		endpoint := fmt.Sprintf("/search/code?q=%s&per_page=100&page=%d", url.QueryEscape("filename:SKILL.md"), page)
		req, err := c.newRequest(ctx, endpoint, "")
		if err != nil {
			return out, err
		}
		resp, err := c.httpClient().Do(req)
		if err != nil {
			return out, fmt.Errorf("search code page %d: %w", page, err)
		}
		if resp.StatusCode != http.StatusOK {
			cerr := classifyStatus(resp)
			_ = resp.Body.Close()
			return out, fmt.Errorf("search code page %d: %w", page, cerr)
		}

		var payload struct {
			Items []struct {
				Repository struct {
					FullName string `json:"full_name"`
					Fork     bool   `json:"fork"`
				} `json:"repository"`
			} `json:"items"`
		}
		err = json.NewDecoder(resp.Body).Decode(&payload)
		_ = resp.Body.Close()
		if err != nil {
			return out, fmt.Errorf("decode code search page %d: %w", page, err)
		}
		if len(payload.Items) == 0 {
			break
		}
		for _, item := range payload.Items {
			if item.Repository.Fork || item.Repository.FullName == "" {
				continue
			}
			key := strings.ToLower(item.Repository.FullName)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, item.Repository.FullName)
		}
		if len(payload.Items) < 100 {
			break
		}
	}
	return out, nil
}
