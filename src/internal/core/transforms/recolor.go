package transforms

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// Recolor turns listed hard-coded colours into currentColor wherever an icon
// paints with them: fill and stroke attributes, and fill and stroke
// declarations in a style attribute or a <style> element.
//
// A pack can make a set take the text colour when it vendors it; upstream
// keeps its grey or black ("#555", "#000"), so a refresh that copies
// upstream's bytes would turn every icon that colour. Colours not listed are
// left alone, so a white highlight or a brand colour stays as drawn.
type Recolor struct {
	pipeline.TransformKind

	// Colours are matched without regard to case: "#0D0D0D" matches
	// "#0d0d0d".
	Colours []string
}

func (Recolor) Name() string { return "Recolor" }

func (t Recolor) Execute(ctx *pipeline.Context) error {
	if len(t.Colours) == 0 {
		return nil
	}
	root, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("Recolor: fetched_path not set; needs a source upstream")
	}
	files, err := walkSVGs(root)
	if err != nil {
		return err
	}
	attr, decl := recolorPatterns(t.Colours)
	changed := 0
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out := recolor(data, attr, decl)
		if string(out) == string(data) {
			continue
		}
		if err := os.WriteFile(path, out, 0o644); err != nil {
			return err
		}
		changed++
	}
	ctx.Metric("recolor", map[string]any{"inspected": len(files), "changed": changed})
	return nil
}

// recolorPatterns builds the two matchers: an attribute (fill="#555") and a
// CSS declaration (fill:#555 in a style attribute or a <style> element).
func recolorPatterns(colours []string) (*regexp.Regexp, *regexp.Regexp) {
	quoted := make([]string, len(colours))
	for i, c := range colours {
		quoted[i] = regexp.QuoteMeta(strings.TrimSpace(c))
	}
	alt := strings.Join(quoted, "|")
	attr := regexp.MustCompile(`(?i)(\s(?:fill|stroke)\s*=\s*)(["'])\s*(?:` + alt + `)\s*(["'])`)
	decl := regexp.MustCompile(`(?i)((?:^|[\s;{"'])(?:fill|stroke)\s*:\s*)(?:` + alt + `)(\s*(?:!important\s*)?(?:[;}"']|$))`)
	return attr, decl
}

// recolor rewrites the listed colours to currentColor.
func recolor(data []byte, attr, decl *regexp.Regexp) []byte {
	data = attr.ReplaceAll(data, []byte(`${1}${2}currentColor${3}`))
	return decl.ReplaceAll(data, []byte(`${1}currentColor${2}`))
}
