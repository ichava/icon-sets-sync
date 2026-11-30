package config

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// StaleVersionMentions lists the pack's prose that still names old, the
// version a sync just replaced: Markdown at the pack root and under docs/,
// and package.description in the version file. CHANGELOG.md is history and is
// skipped. The sync stamps version keys only; prose such as an icon count
// "vendored from 1.68.0" needs a person, and this tells the sync PR where
// (icon-sets-lucide#6 kept 1.68.0 in four places after moving to 1.72.0).
//
// A match is old as a whole version token, so 1.68.0 does not match 11.68.01.
// Returns nil when old is empty or nothing names it.
func StaleVersionMentions(pack *PackConfig, old string) ([]string, error) {
	if old == "" || pack == nil || pack.PackRoot == "" {
		return nil, nil
	}
	token := regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(old) + `($|[^0-9])`)

	var hits []string
	add := func(path string) error {
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if token.Match(body) {
			rel, err := filepath.Rel(pack.PackRoot, path)
			if err != nil {
				return err
			}
			hits = append(hits, filepath.ToSlash(rel))
		}
		return nil
	}

	top, err := filepath.Glob(filepath.Join(pack.PackRoot, "*.md"))
	if err != nil {
		return nil, err
	}
	for _, p := range top {
		if strings.EqualFold(filepath.Base(p), "CHANGELOG.md") {
			continue
		}
		if err := add(p); err != nil {
			return nil, err
		}
	}

	docs := filepath.Join(pack.PackRoot, "docs")
	if info, err := os.Stat(docs); err == nil && info.IsDir() {
		err := filepath.WalkDir(docs, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".md") {
				return nil
			}
			return add(p)
		})
		if err != nil {
			return nil, err
		}
	}

	if pack.VersionFile != "" {
		if data, err := os.ReadFile(VendoredVersionFile(pack)); err == nil {
			if desc, ok := getStringAtPath(data, "package.description"); ok && token.MatchString(desc) {
				hits = append(hits, filepath.ToSlash(pack.VersionFile)+" (package.description)")
			}
		}
	}

	sort.Strings(hits)
	return hits, nil
}
