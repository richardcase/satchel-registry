package discover

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

const (
	// maxSkillFileBytes caps how much of any single SKILL.md we read, preventing
	// pathological files from exhausting CI memory.
	maxSkillFileBytes = 256 << 10
	// maxTotalSkillBytes caps total bytes read across all SKILL.md files in one
	// repository tarball.
	maxTotalSkillBytes = 16 << 20
	// maxArchiveEntries caps the number of tar entries scanned in a single archive.
	maxArchiveEntries = 200_000
)

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
}

// WalkTarGz scans a GitHub repository tarball (gzip-compressed tar whose entries
// share a single top-level directory prefix) and returns every discovered
// SKILL.md ordered by Rel.
//
// Just like satchel's own Walk, a directory holding a SKILL.md is a skill and
// any nested SKILL.md beneath it is ignored. Malformed SKILL.md files are
// recorded in skipped rather than aborting the whole repository.
func WalkTarGz(r io.Reader) (skills []Skill, skipped []string, err error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, nil, fmt.Errorf("open gzip stream: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	type rawSkill struct {
		rel  string
		data []byte
	}
	var candidates []rawSkill
	var totalRead int64
	entries := 0

	for {
		hdr, terr := tr.Next()
		if errors.Is(terr, io.EOF) {
			break
		}
		if terr != nil {
			return nil, nil, fmt.Errorf("read tar header: %w", terr)
		}
		entries++
		if entries > maxArchiveEntries {
			return nil, nil, fmt.Errorf("archive exceeds maximum entry count (%d)", maxArchiveEntries)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}

		relDir, ok := skillDirFromTarPath(hdr.Name)
		if !ok {
			continue
		}
		if hdr.Size > maxSkillFileBytes {
			skipped = append(skipped, fmt.Sprintf("%s: SKILL.md exceeds %d bytes", relDir, maxSkillFileBytes))
			continue
		}
		if totalRead+hdr.Size > maxTotalSkillBytes {
			return nil, nil, fmt.Errorf("repository SKILL.md bytes exceed %d", maxTotalSkillBytes)
		}

		blob, rerr := io.ReadAll(io.LimitReader(tr, maxSkillFileBytes+1))
		if rerr != nil {
			return nil, nil, fmt.Errorf("read %s: %w", hdr.Name, rerr)
		}
		if int64(len(blob)) > maxSkillFileBytes {
			skipped = append(skipped, fmt.Sprintf("%s: SKILL.md exceeds %d bytes", relDir, maxSkillFileBytes))
			continue
		}
		totalRead += int64(len(blob))
		candidates = append(candidates, rawSkill{rel: relDir, data: blob})
	}

	// Sort shallowest first so ancestor SKILL.md directories always precede
	// nested ones, then alphabetically by Rel.
	slices.SortFunc(candidates, func(a, b rawSkill) int {
		da, db := relDepth(a.rel), relDepth(b.rel)
		if da != db {
			return da - db
		}
		return strings.Compare(a.rel, b.rel)
	})

	keptDirs := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		if hasSkillAncestor(c.rel, keptDirs) {
			continue
		}
		keptDirs[c.rel] = true

		m, ferr := Frontmatter(c.data)
		if ferr != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", c.rel, ferr))
			continue
		}
		skills = append(skills, Skill{Meta: m, Rel: c.rel})
	}

	slices.SortFunc(skills, func(a, b Skill) int {
		return strings.Compare(a.Rel, b.Rel)
	})
	return skills, skipped, nil
}

// skillDirFromTarPath strips the leading GitHub tarball root directory and
// returns the skill's repository-relative directory when the entry is a valid,
// bounded-depth SKILL.md path.
func skillDirFromTarPath(tarName string) (string, bool) {
	if strings.ContainsRune(tarName, 0) || strings.Contains(tarName, `\`) || strings.HasPrefix(tarName, "/") {
		return "", false
	}
	for _, rawSeg := range strings.Split(strings.TrimPrefix(tarName, "./"), "/") {
		if rawSeg == ".." {
			return "", false
		}
	}

	cleaned := path.Clean(strings.TrimPrefix(tarName, "./"))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}

	// Strip the single GitHub tarball root folder (e.g. "owner-repo-sha/").
	_, inner, hasSlash := strings.Cut(cleaned, "/")
	if !hasSlash || inner == "" {
		return "", false
	}

	if path.Base(inner) != FileName {
		return "", false
	}

	dir := path.Dir(inner)
	if dir == "." {
		return ".", true
	}

	parts := strings.Split(dir, "/")
	if len(parts) > MaxDepth {
		return "", false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || skipDirs[seg] {
			return "", false
		}
	}
	return dir, true
}

func relDepth(rel string) int {
	if rel == "." {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

func hasSkillAncestor(rel string, kept map[string]bool) bool {
	if kept["."] && rel != "." {
		return true
	}
	cur := rel
	for cur != "." && cur != "" {
		parent := path.Dir(cur)
		if parent == cur {
			break
		}
		if kept[parent] {
			return true
		}
		cur = parent
	}
	return false
}
