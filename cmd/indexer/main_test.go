package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/richardcase/satchel-registry/internal/catalog"
	"github.com/richardcase/satchel-registry/internal/github"
)

type fakeGH struct {
	mu         sync.Mutex
	repos      map[string]github.Repo
	shas       map[string]string
	tarballs   map[string][]byte
	discovered []github.Repo
	tarCalls   map[string]int
}

func (f *fakeGH) RepoMeta(_ context.Context, ownerRepo string) (github.Repo, error) {
	r, ok := f.repos[ownerRepo]
	if !ok {
		return github.Repo{}, github.ErrNotFound
	}
	return r, nil
}

func (f *fakeGH) BranchSHA(_ context.Context, ownerRepo, _ string) (string, error) {
	sha, ok := f.shas[ownerRepo]
	if !ok {
		return "", github.ErrNotFound
	}
	return sha, nil
}

func (f *fakeGH) DownloadTarball(_ context.Context, ownerRepo, _ string) (io.ReadCloser, error) {
	f.mu.Lock()
	if f.tarCalls == nil {
		f.tarCalls = make(map[string]int)
	}
	f.tarCalls[ownerRepo]++
	f.mu.Unlock()
	blob, ok := f.tarballs[ownerRepo]
	if !ok {
		return nil, github.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(blob)), nil
}

func (f *fakeGH) DiscoverRepos(_ context.Context, _, _ int) ([]github.Repo, error) {
	return f.discovered, nil
}

func makeTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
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
	return buf.Bytes()
}

func TestRunIndexCuratedDiscoveredAndSHASkipping(t *testing.T) {
	dir := t.TempDir()
	sourcesPath := filepath.Join(dir, "sources.toml")
	if err := os.WriteFile(sourcesPath, []byte("[[repo]]\nname = \"org/curated\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 29, 6, 0, 0, 0, time.UTC)
	gh := &fakeGH{
		repos: map[string]github.Repo{
			"org/curated": {
				FullName:      "org/curated",
				DefaultBranch: "main",
				Stars:         100,
				PushedAt:      now,
				Topics:        []string{"devops"},
				License:       &github.License{SPDXID: "Apache-2.0"},
			},
		},
		shas: map[string]string{
			"org/curated":    "sha-1",
			"org/discovered": "sha-2",
		},
		tarballs: map[string][]byte{
			"org/curated": makeTarGz(t, map[string]string{
				"org-curated-sha1/skills/hello/SKILL.md": "---\nname: hello\ndescription: Curated skill\nagents: [claude]\n---\n",
			}),
			"org/discovered": makeTarGz(t, map[string]string{
				"org-discovered-sha2/SKILL.md": "---\nname: auto\ndescription: Auto-discovered skill\n---\n",
			}),
		},
		discovered: []github.Repo{{
			FullName:      "org/discovered",
			DefaultBranch: "main",
			Stars:         500,
			PushedAt:      now,
			Topics:        []string{"agent-skills"},
		}},
	}

	outDir := filepath.Join(dir, "dist")
	cfg := config{
		sourcesPath:   sourcesPath,
		outDir:        outDir,
		discover:      true,
		minStars:      25,
		maxDiscovered: 10,
	}

	summary, err := runIndex(context.Background(), gh, http.DefaultClient, cfg, func() time.Time { return now })
	if err != nil {
		t.Fatalf("runIndex (first): %v", err)
	}
	if !strings.Contains(summary, "Indexed 2 skills (1 curated, 1 discovered)") {
		t.Errorf("unexpected summary: %q", summary)
	}

	blob, err := os.ReadFile(filepath.Join(outDir, "v1", "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var idx catalog.IndexV1
	if err := json.Unmarshal(blob, &idx); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateIndexV1(idx); err != nil {
		t.Fatalf("ValidateIndexV1: %v", err)
	}
	if len(idx.Skills) != 2 || idx.Skills[0].Name != "hello" || !idx.Skills[0].Curated {
		t.Errorf("unexpected skills: %+v", idx.Skills)
	}

	// Second run using previous state with identical SHAs should skip tarball downloads.
	gh.repos["org/curated"] = github.Repo{
		FullName:      "org/curated",
		DefaultBranch: "main",
		Stars:         250,
		PushedAt:      now.Add(time.Hour),
		Topics:        []string{"devops"},
		License:       &github.License{SPDXID: "Apache-2.0"},
	}
	cfg.prevState = filepath.Join(outDir, "v1", "state.json")
	if _, err := runIndex(context.Background(), gh, http.DefaultClient, cfg, func() time.Time { return now.Add(time.Hour) }); err != nil {
		t.Fatalf("runIndex (second): %v", err)
	}
	if gh.tarCalls["org/curated"] != 1 || gh.tarCalls["org/discovered"] != 1 {
		t.Errorf("tarCalls = %v, want 1 per repo (SHA-skipping should have avoided second download)", gh.tarCalls)
	}
}

func TestCheckRepoReportsValidAndRejectsEmpty(t *testing.T) {
	gh := &fakeGH{
		repos: map[string]github.Repo{
			"org/good":  {FullName: "org/good", DefaultBranch: "main", Stars: 42},
			"org/empty": {FullName: "org/empty", DefaultBranch: "main", Stars: 10},
		},
		shas: map[string]string{
			"org/good":  "aaa",
			"org/empty": "bbb",
		},
		tarballs: map[string][]byte{
			"org/good":  makeTarGz(t, map[string]string{"org-good-aaa/SKILL.md": "---\nname: good\ndescription: Works\n---\n"}),
			"org/empty": makeTarGz(t, map[string]string{"org-empty-bbb/README.md": "no skills here"}),
		},
	}

	rep, err := checkRepo(context.Background(), gh, "org/good")
	if err != nil {
		t.Fatalf("checkRepo(good): %v\n%s", err, rep)
	}
	if !strings.Contains(rep, "Valid skills discovered:** 1") {
		t.Errorf("unexpected report:\n%s", rep)
	}

	if _, err := checkRepo(context.Background(), gh, "org/empty"); err == nil {
		t.Fatal("checkRepo(empty): want error, got nil")
	}
}
