package transforms

import (
	"fmt"
	"path/filepath"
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
