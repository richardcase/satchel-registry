// Package site writes the static GitHub Pages output directory containing the
// versioned JSON API (/v1/index.json, /v1/meta.json, /v1/state.json) and the
// embedded browsable web directory.
package site

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/richardcase/satchel-registry/internal/catalog"
)

//go:embed assets/*
var assetsFS embed.FS

// Render validates idx against the Satchel Registry API v1 contract and writes
// the API endpoints and static web directory into outDir.
func Render(outDir string, idx catalog.IndexV1, meta catalog.MetaV1, state catalog.StateV1) error {
	if err := catalog.ValidateIndexV1(idx); err != nil {
		return fmt.Errorf("validate v1 index: %w", err)
	}

	v1Dir := filepath.Join(outDir, "v1")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", v1Dir, err)
	}

	if err := writeCompactJSON(filepath.Join(v1Dir, "index.json"), idx); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(v1Dir, "meta.json"), meta); err != nil {
		return err
	}
	if err := writeCompactJSON(filepath.Join(v1Dir, "state.json"), state); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, ".nojekyll"), nil, 0o644); err != nil {
		return fmt.Errorf("write .nojekyll: %w", err)
	}

	entries, err := fs.ReadDir(assetsFS, "assets")
	if err != nil {
		return fmt.Errorf("read embedded assets: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		blob, rerr := assetsFS.ReadFile("assets/" + entry.Name())
		if rerr != nil {
			return fmt.Errorf("read embedded asset %s: %w", entry.Name(), rerr)
		}
		dst := filepath.Join(outDir, entry.Name())
		if werr := os.WriteFile(dst, blob, 0o644); werr != nil {
			return fmt.Errorf("write %s: %w", dst, werr)
		}
	}
	return nil
}

func writeJSON(path string, v any) error {
	blob, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	if err := os.WriteFile(path, append(blob, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func writeCompactJSON(path string, v any) error {
	blob, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	if err := os.WriteFile(path, append(blob, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
