package transforms

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// RootFill adds a fill to each icon's root <svg> that has none.
//
// A pack can add fill="currentColor" to a set so its icons take the text
// colour. Upstream ships them without it, so a refresh that copies upstream's
// bytes strips the attribute and the icons render black. This puts it back.
// A root that already says fill="..." (an upstream currentColor, or a stroke
// icon's fill="none") is left exactly as it is, and so is every child
// element: only the root gains the attribute.
type RootFill struct {
	pipeline.TransformKind

	// Value is the fill to add, "currentColor".
	Value string

	// First puts it first among the root's attributes; otherwise it goes
	// last. Matching how the pack already writes a set means an icon
	// upstream did not change refreshes byte for byte.
	First bool

	// Prefix and Suffix limit it to icons whose name (without .svg) carries
	// them: one variant of a flattened set. Except lists the other variants'
	// affixes, so the unmarked variant can be named by what it is not.
	Prefix, Suffix string
	Except         []Variant
}

func (RootFill) Name() string { return "RootFill" }

// rootTag finds the root <svg> start tag.
var rootTag = regexp.MustCompile(`(?s)<svg\b[^>]*>`)

// hasFill reports whether a start tag carries a fill attribute.
var hasFill = regexp.MustCompile(`\sfill\s*=`)

func (t RootFill) Execute(ctx *pipeline.Context) error {
	if t.Value == "" {
		return nil
	}
	root, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("RootFill: fetched_path not set; needs a source upstream")
	}
	files, err := walkSVGs(root)
	if err != nil {
		return err
	}
	added, inspected := 0, 0
	for _, path := range files {
		if !t.applies(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))) {
			continue
		}
		inspected++
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out, changed := addRootFill(data, t.Value, t.First)
		if !changed {
			continue
		}
		if err := os.WriteFile(path, out, 0o644); err != nil {
			return err
		}
		added++
	}
	ctx.Metric("root_fill", map[string]any{"inspected": inspected, "added": added})
	return nil
}

// applies reports whether the icon named name belongs to this transform's
// variant.
func (t RootFill) applies(name string) bool {
	if !strings.HasPrefix(name, t.Prefix) || !strings.HasSuffix(name, t.Suffix) {
		return false
	}
	for _, v := range t.Except {
		if (v.Prefix != "" || v.Suffix != "") && strings.HasPrefix(name, v.Prefix) && strings.HasSuffix(name, v.Suffix) {
			return false
		}
	}
	return true
}

// addRootFill returns data with fill="value" on its root <svg>, and whether it
// changed anything. A root that already has a fill, or no root, is left alone.
func addRootFill(data []byte, value string, first bool) ([]byte, bool) {
	loc := rootTag.FindIndex(data)
	if loc == nil {
		return data, false
	}
	tag := data[loc[0]:loc[1]]
	if hasFill.Match(tag) {
		return data, false
	}
	attr := []byte(` fill="` + value + `"`)
	var at int
	if first {
		at = loc[0] + len("<svg")
	} else {
		at = loc[1] - 1 // before '>'
		if at > loc[0] && data[at-1] == '/' {
			at-- // before '/>'
		}
		// Keep whitespace before the close where it is, after the attribute.
		for at > loc[0] && isSpace(data[at-1]) {
			at--
		}
	}
	out := make([]byte, 0, len(data)+len(attr))
	out = append(out, data[:at]...)
	out = append(out, attr...)
	out = append(out, data[at:]...)
	return out, !bytes.Equal(out, data)
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }
