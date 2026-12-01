package transforms

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// KeepAliases drops the upstream files a pack replaced with aliases.
//
// A pack can merge an icon into another and keep the old name as an alias
// (icon-sets-bundled's aliases.json: 4,050 byte-identical duplicates and 459
// superseded Font Awesome names). A refresh writes upstream's tree, so without
// this every merged file comes back, and the old name, now a file again,
// shadows its alias. icon-sets-bundled's first refresh brought back 2,619.
//
// The pack's decision stands: an alias name is dropped whether or not upstream
// still draws it the same as the kept icon, and the ones that differ are
// counted and named, so a merge that has stopped being a duplicate is seen.
// When this release no longer ships the kept icon but still ships an alias
// of it (Google Material's 0.12.1 dropped 24 such icons), the first alias's
// file, by name, takes the kept icon's place, so both names still render.
// When it ships neither (12 more there), the pack's own copy of the kept icon,
// read from Current, stays. Only an alias with nothing left anywhere stops the
// run: it would point at nothing.
type KeepAliases struct {
	pipeline.TransformKind

	// Aliases maps an old name to the name kept in its place, both relative to
	// the set's root and without ".svg".
	Aliases map[string]string

	// Current is the set's directory in the pack as it stands, before the
	// sink replaces it: where a kept icon upstream retired is read back from.
	Current string
}

func (KeepAliases) Name() string { return "KeepAliases" }

func (t KeepAliases) Execute(ctx *pipeline.Context) error {
	root, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("KeepAliases: fetched_path not set; needs a source upstream")
	}

	olds := make([]string, 0, len(t.Aliases))
	for old := range t.Aliases {
		olds = append(olds, old)
	}
	sort.Strings(olds)

	svg := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)+".svg") }
	exists := func(name string) bool { _, err := os.Stat(svg(name)); return err == nil }

	// A kept icon upstream retired takes its first surviving alias's file.
	var missing, promotedNames []string
	for _, old := range olds {
		kept := t.Aliases[old]
		if exists(kept) || !exists(old) {
			continue
		}
		if err := os.Rename(svg(old), svg(kept)); err != nil {
			return fmt.Errorf("KeepAliases: %w", err)
		}
		promotedNames = append(promotedNames, old+" -> "+kept)
	}

	// A kept icon upstream retired together with all its aliases stays as the
	// pack has it.
	var retainedNames []string
	for _, old := range olds {
		kept := t.Aliases[old]
		if exists(kept) || t.Current == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(t.Current, filepath.FromSlash(kept)+".svg"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("KeepAliases: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(svg(kept)), 0o755); err != nil {
			return fmt.Errorf("KeepAliases: %w", err)
		}
		if err := os.WriteFile(svg(kept), data, 0o644); err != nil {
			return fmt.Errorf("KeepAliases: %w", err)
		}
		retainedNames = append(retainedNames, kept)
	}

	var differ []string
	identical := 0
	for _, old := range olds {
		kept := t.Aliases[old]
		keptBytes, err := os.ReadFile(svg(kept))
		if os.IsNotExist(err) {
			missing = append(missing, fmt.Sprintf("%q -> %q", old, kept))
			continue
		}
		if err != nil {
			return fmt.Errorf("KeepAliases: %w", err)
		}
		oldPath := svg(old)
		oldBytes, err := os.ReadFile(oldPath)
		if os.IsNotExist(err) {
			continue // upstream no longer ships the old name either
		}
		if err != nil {
			return fmt.Errorf("KeepAliases: %w", err)
		}
		if bytes.Equal(oldBytes, keptBytes) {
			identical++
		} else {
			differ = append(differ, old)
		}
		if err := os.Remove(oldPath); err != nil {
			return fmt.Errorf("KeepAliases: %w", err)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("KeepAliases: %d alias(es) point at an icon this release does not ship (%s); update aliases.json",
			len(missing), sample(missing))
	}

	ctx.Metric("keep_aliases", map[string]any{
		"aliases": len(t.Aliases), "dropped": identical + len(differ), "identical": identical, "differ": len(differ),
		"promoted": len(promotedNames), "retained": len(retainedNames),
	})
	if len(retainedNames) > 0 {
		ctx.Logger().Warn("keep-aliases: this release retired icons the pack's aliases point at; the pack's copies stay",
			"count", len(retainedNames), "names", retainedNames)
	}
	if len(promotedNames) > 0 {
		ctx.Logger().Warn("keep-aliases: this release no longer ships icons the pack kept; an alias's file took each one's place",
			"count", len(promotedNames), "names", promotedNames)
	}
	if len(differ) > 0 {
		ctx.Logger().Warn("keep-aliases: dropped alias names upstream now draws differently from the icon kept in their place",
			"count", len(differ), "names", differ)
	}
	return nil
}

// sample is the first five entries, joined, with a count of the rest.
func sample(entries []string) string {
	if len(entries) <= 5 {
		return strings.Join(entries, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(entries[:5], ", "), len(entries)-5)
}

// KeepRetired copies back every icon the pack ships that this release does not.
//
// A refresh writes upstream's tree over the set, so an icon upstream retired
// is deleted, and every id a consumer stored for it stops resolving.
// icon-sets-bundled ships 262 such icons at its pins (ionicons 121,
// google-material-design-icons 94, jam-icons 44, and six others), and the owner
// chose to keep them (2026-12-01). An icon upstream still ships is upstream's;
// only the missing ones come from the pack, as the pack has them.
type KeepRetired struct {
	pipeline.TransformKind

	// Current is the set's directory in the pack as it stands, before the
	// sink replaces it.
	Current string
}

func (KeepRetired) Name() string { return "KeepRetired" }

func (t KeepRetired) Execute(ctx *pipeline.Context) error {
	root, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("KeepRetired: fetched_path not set; needs a source upstream")
	}
	if _, err := os.Stat(t.Current); os.IsNotExist(err) {
		ctx.Metric("keep_retired", map[string]any{"inspected": 0, "kept": 0})
		return nil
	}
	current, err := walkSVGs(t.Current)
	if err != nil {
		return fmt.Errorf("KeepRetired: %w", err)
	}
	var kept []string
	for _, path := range current {
		rel, err := filepath.Rel(t.Current, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(root, rel)
		if _, err := os.Stat(dest); err == nil {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("KeepRetired: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return fmt.Errorf("KeepRetired: %w", err)
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			return fmt.Errorf("KeepRetired: %w", err)
		}
		kept = append(kept, filepath.ToSlash(rel))
	}
	ctx.Metric("keep_retired", map[string]any{"inspected": len(current), "kept": len(kept)})
	if len(kept) > 0 {
		sort.Strings(kept)
		ctx.Logger().Info("keep-retired: kept the pack's icons this release does not ship", "count", len(kept), "sample", sample(kept))
	}
	return nil
}
