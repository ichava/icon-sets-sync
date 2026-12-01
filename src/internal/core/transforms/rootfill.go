package transforms

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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

	// Value is the value to add: "currentColor", or "none" for a fill.
	Value string

	// Attr is the attribute to add, "fill" (the default) or "stroke".
	Attr string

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

func (t RootFill) Name() string {
	if t.Attr == "stroke" {
		return "RootStroke"
	}
	return "RootFill"
}

func (t RootFill) attr() string {
	if t.Attr == "" {
		return "fill"
	}
	return t.Attr
}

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
		out, changed := addRootAttr(data, t.attr(), t.Value, t.First)
		if !changed {
			continue
		}
		if err := os.WriteFile(path, out, 0o644); err != nil {
			return err
		}
		added++
	}
	ctx.Metric("root_"+t.attr(), map[string]any{"inspected": inspected, "added": added})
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
	return addRootAttr(data, "fill", value, first)
}

// addRootAttr adds name="value" to the root <svg> when the root has no such
// attribute, and reports whether it changed anything.
func addRootAttr(data []byte, name, value string, first bool) ([]byte, bool) {
	start, end, ok := rootStartTag(data)
	if !ok || tagHasAttr(data[start:end], name) {
		return data, false
	}
	attr := []byte(" " + name + `="` + value + `"`)
	var at int
	if first {
		at = start + len("<svg")
	} else {
		at = end - 1 // before '>'
		if data[at-1] == '/' {
			at-- // before '/>'
		}
		// Keep whitespace before the close where it is, after the attribute.
		for at > start && isSpace(data[at-1]) {
			at--
		}
	}
	out := make([]byte, 0, len(data)+len(attr))
	out = append(out, data[:at]...)
	out = append(out, attr...)
	out = append(out, data[at:]...)
	return out, true
}

// rootStartTag finds the document's first element and reports the byte range
// of its start tag, when that element is <svg>. It skips the XML declaration,
// processing instructions, comments and a DOCTYPE (internal subset included),
// and reads attribute values as quoted strings, so a '>' inside a value or an
// <svg> inside a comment is not taken for the root.
func rootStartTag(data []byte) (int, int, bool) {
	i := 0
	for i < len(data) {
		lt := bytes.IndexByte(data[i:], '<')
		if lt < 0 {
			return 0, 0, false
		}
		i += lt
		rest := data[i:]
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			n := bytes.Index(rest[4:], []byte("-->"))
			if n < 0 {
				return 0, 0, false
			}
			i += 4 + n + 3
		case bytes.HasPrefix(rest, []byte("<?")):
			n := bytes.Index(rest[2:], []byte("?>"))
			if n < 0 {
				return 0, 0, false
			}
			i += 2 + n + 2
		case bytes.HasPrefix(rest, []byte("<!")):
			n, ok := declEnd(rest)
			if !ok {
				return 0, 0, false
			}
			i += n
		default:
			if !isSVGStart(rest) {
				return 0, 0, false // the first element is not <svg>
			}
			n, ok := tagEnd(rest)
			if !ok {
				return 0, 0, false
			}
			return i, i + n, true
		}
	}
	return 0, 0, false
}

// isSVGStart reports whether b opens an <svg> element (not <svgx>).
func isSVGStart(b []byte) bool {
	if !bytes.HasPrefix(b, []byte("<svg")) || len(b) == 4 {
		return false
	}
	c := b[4]
	return isSpace(c) || c == '>' || c == '/'
}

// declEnd is the length of a <!DOCTYPE ...> declaration, internal subset and
// quoted literals included.
func declEnd(b []byte) (int, bool) {
	depth := 0
	var quote byte
	for i := 2; i < len(b); i++ {
		c := b[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[':
			depth++
		case c == ']':
			depth--
		case c == '>' && depth <= 0:
			return i + 1, true
		}
	}
	return 0, false
}

// tagEnd is the length of the start tag at the front of b, through its '>',
// reading quoted attribute values whole.
func tagEnd(b []byte) (int, bool) {
	var quote byte
	for i := 1; i < len(b); i++ {
		c := b[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return i + 1, true
		}
	}
	return 0, false
}

// tagHasAttr reports whether the start tag carries the attribute name. Only
// attribute names are read: a value that says fill="..." does not count.
func tagHasAttr(tag []byte, name string) bool {
	i := len("<svg")
	for i < len(tag) {
		for i < len(tag) && (isSpace(tag[i]) || tag[i] == '/' || tag[i] == '>') {
			i++
		}
		j := i
		for j < len(tag) && !isSpace(tag[j]) && tag[j] != '=' && tag[j] != '>' && tag[j] != '/' {
			j++
		}
		if j > i && string(tag[i:j]) == name {
			return true
		}
		i = j
		for i < len(tag) && isSpace(tag[i]) {
			i++
		}
		if i < len(tag) && tag[i] == '=' {
			i++
			for i < len(tag) && isSpace(tag[i]) {
				i++
			}
			if i < len(tag) && (tag[i] == '"' || tag[i] == '\'') {
				q := tag[i]
				k := bytes.IndexByte(tag[i+1:], q)
				if k < 0 {
					return false
				}
				i += k + 2
			} else {
				for i < len(tag) && !isSpace(tag[i]) && tag[i] != '>' {
					i++
				}
			}
		} else if j == i && i < len(tag) {
			i++ // a stray character; step past it
		}
	}
	return false
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }
