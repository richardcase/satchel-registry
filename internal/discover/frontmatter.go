// Package discover extracts and validates SKILL.md metadata from repository
// archives using the same tolerant frontmatter parsing and strict lint rules
// that satchel itself applies.
package discover

import (
	"bytes"
	"fmt"
	"path"
	"strings"

	"gopkg.in/yaml.v3"
)

// FileName is the file that marks a directory as a skill.
const FileName = "SKILL.md"

// MaxDepth bounds how far below the repository root WalkTarGz looks for
// SKILL.md files, matching satchel's own discovery bound.
const MaxDepth = 5

// Meta holds the SKILL.md frontmatter fields indexed into the registry.
type Meta struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Tags        []string `yaml:"tags,omitempty"`
	Agents      []string `yaml:"agents,omitempty"`
}

// Skill is one discovered skill inside a repository archive.
type Skill struct {
	Meta
	// Rel is the slash-separated directory path relative to the repository
	// root, or "." when SKILL.md sits at the repository root.
	Rel string
}

// ValidateSkillName rejects any name that is not a single safe path element,
// matching satchel's target.ValidateSkillName rules.
func ValidateSkillName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("skill name is empty")
	case name == ".":
		return fmt.Errorf("skill name %q is a directory reference, not a name", name)
	case strings.Contains(name, ".."):
		return fmt.Errorf("skill name %q contains %q", name, "..")
	case strings.ContainsAny(name, `/\`):
		return fmt.Errorf("skill name %q contains a path separator", name)
	case strings.ContainsRune(name, 0):
		return fmt.Errorf("skill name %q contains a NUL byte", name)
	}
	return nil
}

// ValidateSubpath rejects relative paths that escape the repository root.
func ValidateSubpath(rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	if strings.ContainsRune(rel, 0) || strings.Contains(rel, `\`) {
		return fmt.Errorf("invalid subpath %q", rel)
	}
	if strings.HasPrefix(rel, "/") {
		return fmt.Errorf("subpath %q must be relative", rel)
	}
	cleaned := path.Clean(rel)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("subpath %q escapes repository root", rel)
	}
	return nil
}

// LintErrors returns strict validation errors for a discovered skill. An empty
// slice means the skill passes satchel's required-field checks and is eligible
// for indexing.
func LintErrors(s Skill) []string {
	var errs []string
	if err := ValidateSkillName(strings.TrimSpace(s.Name)); err != nil {
		errs = append(errs, err.Error())
	}
	if strings.TrimSpace(s.Description) == "" {
		errs = append(errs, "description is empty")
	}
	if err := ValidateSubpath(s.Rel); err != nil {
		errs = append(errs, err.Error())
	}
	return errs
}

// Frontmatter parses a leading `---` YAML frontmatter block from a SKILL.md.
func Frontmatter(data []byte) (Meta, error) {
	body := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))

	head, rest, found := bytes.Cut(body, []byte("\n"))
	if !found || !isFence(head) {
		return Meta{}, nil
	}

	end := -1
	for offset := 0; offset <= len(rest); {
		line := rest[offset:]
		nl := bytes.IndexByte(line, '\n')
		if nl >= 0 {
			line = line[:nl]
		}
		if isFence(line) {
			end = offset
			break
		}
		if nl < 0 {
			break
		}
		offset += nl + 1
	}
	if end < 0 {
		return Meta{}, fmt.Errorf("frontmatter block is not terminated by ---")
	}

	var m Meta
	err := yaml.Unmarshal(rest[:end], &m)
	if err == nil {
		return m, nil
	}
	var retry Meta
	if yaml.Unmarshal(quoteProblemValues(rest[:end]), &retry) == nil {
		return retry, nil
	}
	return Meta{}, fmt.Errorf("parse frontmatter: %w", err)
}

func quoteProblemValues(block []byte) []byte {
	lines := bytes.Split(block, []byte("\n"))
	for i, line := range lines {
		key, value, found := bytes.Cut(line, []byte(": "))
		if !found || !isPlainKey(key) {
			continue
		}
		value = bytes.TrimSpace(value)
		if len(value) == 0 || bytes.IndexByte([]byte(`"'[{|>&*!`), value[0]) >= 0 {
			continue
		}
		if !bytes.Contains(value, []byte(": ")) && !bytes.Contains(value, []byte(" #")) {
			continue
		}
		escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(string(value))
		lines[i] = fmt.Appendf(nil, "%s: \"%s\"", key, escaped)
	}
	return bytes.Join(lines, []byte("\n"))
}

func isPlainKey(key []byte) bool {
	if len(key) == 0 {
		return false
	}
	return bytes.IndexFunc(key, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-'
	}) < 0
}

func isFence(line []byte) bool {
	return bytes.Equal(bytes.TrimRight(line, " \t"), []byte("---"))
}
