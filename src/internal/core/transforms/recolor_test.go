package transforms

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecolorTurnsListedColoursIntoCurrentColor(t *testing.T) {
	attr, decl := recolorPatterns([]string{"#000", "#555", "black"})
	tests := []struct{ name, in, want string }{
		{"fill attribute", `<path fill="#555" d="M0"/>`, `<path fill="currentColor" d="M0"/>`},
		{"stroke attribute, single quotes, case", `<path stroke='#000' fill="#555"/>`, `<path stroke='currentColor' fill="currentColor"/>`},
		{"colour name", `<g fill="BLACK"/>`, `<g fill="currentColor"/>`},
		{"style attribute", `<rect style="fill:none;stroke:#000;stroke-width:32px"/>`, `<rect style="fill:none;stroke:currentColor;stroke-width:32px"/>`},
		{"style element", `<style>.a{fill:#000}</style>`, `<style>.a{fill:currentColor}</style>`},
		{"declaration at the end of a style attribute", `<rect style="stroke-width:2;fill:#555"/>`, `<rect style="stroke-width:2;fill:currentColor"/>`},
		{"unlisted colour stays", `<path fill="#fff"/>`, `<path fill="#fff"/>`},
		{"a longer hex is not a prefix match", `<path fill="#0000ff"/>`, `<path fill="#0000ff"/>`},
		{"stop-color is not a fill", `<stop stop-color="#000"/>`, `<stop stop-color="#000"/>`},
		{"fill-opacity is not a fill", `<path fill-opacity="#000"/>`, `<path fill-opacity="#000"/>`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(recolor([]byte(tc.in), attr, decl)); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRecolorRewritesTheTree(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"a.svg": `<svg><path fill="#555"/></svg>`,
		"b.svg": `<svg><path fill="#fff"/></svg>`,
	})
	if err := (Recolor{Colours: []string{"#555"}}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(filepath.Join(root, "a.svg"))
	b, _ := os.ReadFile(filepath.Join(root, "b.svg"))
	if string(a) != `<svg><path fill="currentColor"/></svg>` || string(b) != `<svg><path fill="#fff"/></svg>` {
		t.Errorf("a=%s b=%s", a, b)
	}
	if m := ctx.Metrics["recolor"].(map[string]any); m["inspected"] != 2 || m["changed"] != 1 {
		t.Errorf("metric = %v", m)
	}
}

// ikonate: no root fill or stroke upstream; the pack's root says
// fill="none" stroke="currentColor".
func TestRootStrokeFollowsRootFill(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"a.svg": `<svg viewBox="0 0 24 24"><path d="M0"/></svg>`,
		"b.svg": `<svg stroke="red"></svg>`,
	})
	if err := (RootFill{Value: "none"}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	if err := (RootFill{Attr: "stroke", Value: "currentColor"}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(filepath.Join(root, "a.svg"))
	b, _ := os.ReadFile(filepath.Join(root, "b.svg"))
	if string(a) != `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor"><path d="M0"/></svg>` {
		t.Errorf("a = %s", a)
	}
	if string(b) != `<svg stroke="red" fill="none"></svg>` {
		t.Errorf("an existing stroke changed: %s", b)
	}
	if (RootFill{Attr: "stroke"}).Name() != "RootStroke" {
		t.Error("stage name")
	}
}
