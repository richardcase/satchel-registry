package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientRepoMetaAndErrorClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/org/ok":
			_ = json.NewEncoder(w).Encode(Repo{
				FullName:      "org/ok",
				DefaultBranch: "main",
				Stars:         120,
				PushedAt:      time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC),
				Topics:        []string{"claude", "skills"},
				License:       &License{SPDXID: "MIT"},
			})
		case "/repos/org/gone":
			http.NotFound(w, r)
		case "/repos/org/limited":
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, "rate limited", http.StatusForbidden)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "test-token"}

	r, err := c.RepoMeta(context.Background(), "org/ok")
	if err != nil {
		t.Fatalf("RepoMeta(ok): %v", err)
	}
	if r.Stars != 120 || r.LicenseID() != "MIT" {
		t.Errorf("RepoMeta(ok) = %+v", r)
	}

	if _, err := c.RepoMeta(context.Background(), "org/gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("RepoMeta(gone) err = %v, want ErrNotFound", err)
	}
	if _, err := c.RepoMeta(context.Background(), "org/limited"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("RepoMeta(limited) err = %v, want ErrRateLimited", err)
	}
	if _, err := c.RepoMeta(context.Background(), "org/500"); err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrRateLimited) {
		t.Errorf("RepoMeta(500) err = %v, want generic transient error", err)
	}
}

func TestClientBranchSHA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.github.sha" {
			t.Errorf("Accept = %q, want application/vnd.github.sha", r.Header.Get("Accept"))
		}
		_, _ = w.Write([]byte("deadbeef1234567890\n"))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL}
	sha, err := c.BranchSHA(context.Background(), "org/repo", "main")
	if err != nil {
		t.Fatalf("BranchSHA: %v", err)
	}
	if sha != "deadbeef1234567890" {
		t.Errorf("sha = %q, want deadbeef1234567890", sha)
	}
}

func TestClientDiscoverReposFiltersAndDeduplicates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/repositories":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []Repo{
					{FullName: "org/high", Stars: 200, DefaultBranch: "main"},
					{FullName: "org/forked", Stars: 500, Fork: true, DefaultBranch: "main"},
					{FullName: "org/archived", Stars: 300, Archived: true, DefaultBranch: "main"},
					{FullName: "org/low", Stars: 10, DefaultBranch: "main"},
				},
			})
		case "/search/code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"repository": map[string]any{"full_name": "org/from-code", "fork": false}},
					{"repository": map[string]any{"full_name": "org/high", "fork": false}},
				},
			})
		case "/repos/org/from-code":
			_ = json.NewEncoder(w).Encode(Repo{
				FullName:      "org/from-code",
				Stars:         80,
				DefaultBranch: "main",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, Token: "tok"}
	got, err := c.DiscoverRepos(context.Background(), 25, 10)
	if err != nil {
		t.Fatalf("DiscoverRepos: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d repos (%+v), want 2", len(got), got)
	}
	if got[0].FullName != "org/high" || got[1].FullName != "org/from-code" {
		t.Errorf("order = [%s, %s], want [org/high, org/from-code]", got[0].FullName, got[1].FullName)
	}
}
