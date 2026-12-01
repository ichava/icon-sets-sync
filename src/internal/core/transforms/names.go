package transforms

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// NoSpacedNames fails when an icon's file name holds whitespace.
//
// An icon's name is its id, its URL segment and the path a consumer stores,
// so "bookmark copy 2.svg" beside the pack's "bookmark-copy-2.svg" is a rename
// that breaks every stored id, and it reached zondicons' refresh as a quiet
// add-and-remove. Hint names the setting that fixes it.
type NoSpacedNames struct {
	pipeline.TransformKind
	Hint string
}

func (NoSpacedNames) Name() string { return "NoSpacedNames" }

func (t NoSpacedNames) Execute(ctx *pipeline.Context) error {
	root, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("NoSpacedNames: fetched_path not set; needs a source upstream")
	}
	files, err := walkSVGs(root)
	if err != nil {
		return err
	}
	var spaced []string
	for _, path := range files {
		if strings.IndexFunc(filepath.Base(path), unicode.IsSpace) >= 0 {
			rel, _ := filepath.Rel(root, path)
			spaced = append(spaced, rel)
		}
	}
	ctx.Metric("no_spaced_names", map[string]any{"inspected": len(files), "spaced": len(spaced)})
	if len(spaced) == 0 {
		return nil
	}
	sample := spaced
	if len(sample) > 5 {
		sample = sample[:5]
	}
	msg := fmt.Sprintf("%d upstream file name(s) hold spaces (%s), which would land in the pack as ids no consumer can store",
		len(spaced), strings.Join(sample, ", "))
	if t.Hint != "" {
		msg += "; " + t.Hint
	}
	return fmt.Errorf("NoSpacedNames: %s", msg)
}

// Core's PathResolver patterns, both case-insensitive: an icon name may hold a
// dot, a directory segment may not.
var (
	addressableName = regexp.MustCompile(`(?i)^[a-z0-9._-]+$`)
	addressableDir  = regexp.MustCompile(`(?i)^[a-z0-9_-]+$`)
)

// AddressableNames fails when an icon's path holds a name core cannot resolve.
//
// Such a file ships and is listed, and `<x-ichava::icon>` throws "Invalid icon
// name" for it, so nobody can render it. Upstream renamed
// cryptocurrency-icons' pac.svg to $pac.svg, and a refresh would have shipped
// it unnoticed. Hint names the setting that fixes it.
type AddressableNames struct {
	pipeline.TransformKind
	Hint string
}

func (AddressableNames) Name() string { return "AddressableNames" }

func (t AddressableNames) Execute(ctx *pipeline.Context) error {
	root, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("AddressableNames: fetched_path not set; needs a source upstream")
	}
	files, err := walkSVGs(root)
	if err != nil {
		return err
	}
	var refused []string
	for _, path := range files {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		bad := !addressableName.MatchString(strings.TrimSuffix(parts[len(parts)-1], filepath.Ext(parts[len(parts)-1])))
		for _, dir := range parts[:len(parts)-1] {
			bad = bad || !addressableDir.MatchString(dir)
		}
		if bad {
			refused = append(refused, filepath.ToSlash(rel))
		}
	}
	ctx.Metric("addressable_names", map[string]any{"inspected": len(files), "refused": len(refused)})
	if len(refused) == 0 {
		return nil
	}
	sort.Strings(refused)
	msg := fmt.Sprintf("%d upstream file name(s) are ones core cannot resolve (%s), so they would ship and never render",
		len(refused), sample(refused))
	if t.Hint != "" {
		msg += "; " + t.Hint
	}
	return fmt.Errorf("AddressableNames: %s", msg)
}
