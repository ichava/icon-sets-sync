package transforms

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddRootFillPlacesTheAttribute(t *testing.T) {
	tests := []struct {
		name, in, want string
		first          bool
		changed        bool
	}{
		{"last", `<svg viewBox="0 0 24 24"><path d="M0"/></svg>`, `<svg viewBox="0 0 24 24" fill="currentColor"><path d="M0"/></svg>`, false, true},
		{"first", `<svg xmlns="x" viewBox="0 0 24 24"><path/></svg>`, `<svg fill="currentColor" xmlns="x" viewBox="0 0 24 24"><path/></svg>`, true, true},
		{"self-closing", `<svg viewBox="0 0 1 1"/>`, `<svg viewBox="0 0 1 1" fill="currentColor"/>`, false, true},
		{"space before close stays after", "<svg viewBox=\"0 0 1 1\"\n>", "<svg viewBox=\"0 0 1 1\" fill=\"currentColor\"\n>", false, true},
		{"existing fill none untouched", `<svg fill="none" viewBox="0 0 1 1"><path fill="red"/></svg>`, `<svg fill="none" viewBox="0 0 1 1"><path fill="red"/></svg>`, false, false},
		{"child fill does not count", `<svg viewBox="0 0 1 1"><path fill="red"/></svg>`, `<svg viewBox="0 0 1 1" fill="currentColor"><path fill="red"/></svg>`, false, true},
		{"fill-rule is not fill", `<svg fill-rule="evenodd"><path/></svg>`, `<svg fill-rule="evenodd" fill="currentColor"><path/></svg>`, false, true},
		{"xml prolog", `<?xml version="1.0"?><svg a="b"></svg>`, `<?xml version="1.0"?><svg a="b" fill="currentColor"></svg>`, false, true},
		{"no root", `<g/>`, `<g/>`, false, false},
		{"gt inside a quoted value", `<svg aria-label="a > b" viewBox="0 0 1 1"><path/></svg>`, `<svg aria-label="a > b" viewBox="0 0 1 1" fill="currentColor"><path/></svg>`, false, true},
		{"svg inside a leading comment", `<!-- <svg/> --><svg viewBox="0 0 1 1"></svg>`, `<!-- <svg/> --><svg viewBox="0 0 1 1" fill="currentColor"></svg>`, false, true},
		{"doctype with an internal subset", `<!DOCTYPE svg [<!ENTITY a "<svg>">]><svg a="b"></svg>`, `<!DOCTYPE svg [<!ENTITY a "<svg>">]><svg a="b" fill="currentColor"></svg>`, false, true},
		{"fill only inside a value", `<svg aria-label='fill="red"'></svg>`, `<svg aria-label='fill="red"' fill="currentColor"></svg>`, false, true},
		{"first element is not svg", `<g><svg/></g>`, `<g><svg/></g>`, false, false},
		{"svgx is not svg", `<svgx a="b"/>`, `<svgx a="b"/>`, false, false},
		{"unterminated root", `<svg a="b`, `<svg a="b`, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := addRootFill([]byte(tc.in), "currentColor", tc.first)
			if string(got) != tc.want || changed != tc.changed {
				t.Errorf("got %q (changed=%v), want %q (changed=%v)", got, changed, tc.want, tc.changed)
			}
		})
	}
}

// The unmarked variant of a flattened set is every icon no other variant
// claims: teeny-icons' solid icons get the fill, its "-o" outline ones not.
func TestRootFillOnlyTouchesItsVariant(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"a.svg":   `<svg viewBox="0 0 1 1"></svg>`,
		"a-o.svg": `<svg viewBox="0 0 1 1"></svg>`,
		"b.svg":   `<svg fill="none"></svg>`,
	})
	rf := RootFill{Value: "currentColor", Except: []Variant{{Suffix: "-o"}}}
	if err := rf.Execute(ctx); err != nil {
		t.Fatal(err)
	}
	read := func(n string) string {
		b, err := os.ReadFile(filepath.Join(root, n))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if !strings.Contains(read("a.svg"), `fill="currentColor"`) {
		t.Errorf("a.svg did not gain the fill: %s", read("a.svg"))
	}
	if strings.Contains(read("a-o.svg"), "fill") {
		t.Errorf("the outline variant gained a fill: %s", read("a-o.svg"))
	}
	if read("b.svg") != `<svg fill="none"></svg>` {
		t.Errorf("an existing fill changed: %s", read("b.svg"))
	}
	m := ctx.Metrics["root_fill"].(map[string]any)
	if m["inspected"] != 2 || m["added"] != 1 {
		t.Errorf("metric = %v, want 2 inspected, 1 added", m)
	}
}

func TestRootFillWithAPrefixLeavesOtherIcons(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"s-home.svg": `<svg></svg>`,
		"o-home.svg": `<svg></svg>`,
	})
	if err := (RootFill{Value: "currentColor", Prefix: "s-"}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	o, _ := os.ReadFile(filepath.Join(root, "o-home.svg"))
	s, _ := os.ReadFile(filepath.Join(root, "s-home.svg"))
	if strings.Contains(string(o), "fill") || !strings.Contains(string(s), "fill") {
		t.Errorf("s=%s o=%s", s, o)
	}
}

func TestNoSpacedNamesFailsWithTheHint(t *testing.T) {
	ctx, _ := tree(t, map[string]string{
		"bookmark copy 2.svg": `<svg/>`,
		"home.svg":            `<svg/>`,
	})
	err := (NoSpacedNames{Hint: "set slugify"}).Execute(ctx)
	if err == nil || !strings.Contains(err.Error(), "bookmark copy 2.svg") || !strings.Contains(err.Error(), "set slugify") {
		t.Fatalf("err = %v", err)
	}
	m := ctx.Metrics["no_spaced_names"].(map[string]any)
	if m["inspected"] != 2 || m["spaced"] != 1 {
		t.Errorf("metric = %v", m)
	}
}

func TestNoSpacedNamesPassesAfterSlugify(t *testing.T) {
	ctx, _ := tree(t, map[string]string{"bookmark copy 2.svg": `<svg/>`})
	if err := (Slugify{}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	if err := (NoSpacedNames{}).Execute(ctx); err != nil {
		t.Fatalf("slugified tree still refused: %v", err)
	}
	root, _ := ctx.FetchedPath()
	if _, err := os.Stat(filepath.Join(root, "bookmark-copy-2.svg")); err != nil {
		t.Errorf("slugify did not give the pack's name: %v", err)
	}
}
