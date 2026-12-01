package transforms

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

func merged(t *testing.T, ctx *pipeline.Context) map[string]string {
	t.Helper()
	raw, ok := ctx.String(pipeline.KeyMergedAliases)
	if !ok {
		t.Fatal("MergeDuplicates did not set merged_aliases")
	}
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if line == "" {
			continue
		}
		old, kept, found := strings.Cut(line, "\t")
		if !found {
			t.Fatalf("merged_aliases line %q has no tab", line)
		}
		out[old] = kept
	}
	return out
}

func gone(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(root, n+".svg")); !os.IsNotExist(err) {
			t.Errorf("%s.svg still ships", n)
		}
	}
}

func present(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(root, n+".svg")); err != nil {
			t.Errorf("%s.svg is missing: %v", n, err)
		}
	}
}

// Upstream ships new byte-identical aliases between refreshes (Google Material
// added 2,869 in the release icon-sets-bundled#136 took). The owner's rule of
// 2026-10-26 merges them: same set, same directory, same bytes, the shortest
// name is kept, and the others become aliases.
func TestMergeDuplicatesKeepsTheShortestNameInADirectory(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"outline/eye.svg":      `<svg><path d="M1"/></svg>`,
		"outline/eye-open.svg": `<svg><path d="M1"/></svg>`,
		"outline/visible.svg":  `<svg><path d="M1"/></svg>`,
		"outline/home.svg":     `<svg><path d="M2"/></svg>`,
		"outline/cat.svg":      `<svg><path d="M3"/></svg>`,
		"outline/dog.svg":      `<svg><path d="M3"/></svg>`, // a tie: the smaller name wins
	})
	if err := (MergeDuplicates{}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	gone(t, root, "outline/eye-open", "outline/visible", "outline/dog")
	present(t, root, "outline/eye", "outline/home", "outline/cat")
	want := map[string]string{"outline/eye-open": "outline/eye", "outline/visible": "outline/eye", "outline/dog": "outline/cat"}
	got := merged(t, ctx)
	if len(got) != len(want) {
		t.Fatalf("merged = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("merged[%s] = %q, want %q", k, got[k], v)
		}
	}
	m := ctx.Metrics["merge_duplicates"].(map[string]any)
	if m["inspected"] != 6 || m["merged"] != 3 || m["cross_directory"] != 0 {
		t.Errorf("metric = %v", m)
	}
}

// A name the pack already lists keeps its place, even when upstream's new
// duplicate is shorter, so a refresh never renames an icon people have stored;
// and a name an existing alias points at wins over everything, so no alias is
// left pointing at another alias.
func TestMergeDuplicatesKeepsThePacksOwnNames(t *testing.T) {
	current := t.TempDir()
	for _, n := range []string{"eye-open.svg", "arrow-left.svg", "back.svg"} {
		if err := os.WriteFile(filepath.Join(current, n), []byte(`<svg/>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, root := tree(t, map[string]string{
		"eye-open.svg":   `<svg><path d="M1"/></svg>`,
		"eye.svg":        `<svg><path d="M1"/></svg>`, // new upstream alias, shorter
		"arrow-left.svg": `<svg><path d="M2"/></svg>`,
		"back.svg":       `<svg><path d="M2"/></svg>`, // both the pack's; arrow-left is an alias target
	})
	m := MergeDuplicates{Current: current, Aliases: map[string]string{"left": "arrow-left"}}
	if err := m.Execute(ctx); err != nil {
		t.Fatal(err)
	}
	gone(t, root, "eye", "back")
	present(t, root, "eye-open", "arrow-left")
	got := merged(t, ctx)
	if got["eye"] != "eye-open" || got["back"] != "arrow-left" || len(got) != 2 {
		t.Errorf("merged = %v", got)
	}
}

// The same artwork in two directories is two styles of one icon (Font Awesome's
// solid and regular), and merging would take it out of a style's listing. It is
// counted, not merged.
func TestMergeDuplicatesLeavesOtherDirectoriesAlone(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"solid/star.svg":   `<svg><path d="M1"/></svg>`,
		"regular/star.svg": `<svg><path d="M1"/></svg>`,
	})
	if err := (MergeDuplicates{}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	present(t, root, "solid/star", "regular/star")
	if got := merged(t, ctx); len(got) != 0 {
		t.Errorf("merged = %v, want none", got)
	}
	if m := ctx.Metrics["merge_duplicates"].(map[string]any); m["merged"] != 0 || m["cross_directory"] != 1 {
		t.Errorf("metric = %v", m)
	}
}

// Off by default: a set opts in with merge_duplicates, so nothing changes for a
// pack that never asked.
func TestMergeDuplicatesWithNothingToMergeSetsAnEmptyList(t *testing.T) {
	ctx, _ := tree(t, map[string]string{"a.svg": `<svg/>`, "b.svg": `<svg><g/></svg>`})
	if err := (MergeDuplicates{}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	if got := merged(t, ctx); len(got) != 0 {
		t.Errorf("merged = %v", got)
	}
}

// A name merged into another is an alias, not a loss: NoSilentLoss reads the
// merged names and lets them go, and still fails on anything else.
func TestNoSilentLossAcceptsMergedNames(t *testing.T) {
	current := t.TempDir()
	for _, n := range []string{"cat.svg", "dog.svg", "fox.svg"} {
		if err := os.WriteFile(filepath.Join(current, n), []byte(`<svg/>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, _ := tree(t, map[string]string{"cat.svg": `<svg/>`})
	ctx.SetString(pipeline.KeyMergedAliases, "dog\tcat")
	err := NoSilentLoss{Current: current}.Execute(ctx)
	if err == nil || !strings.Contains(err.Error(), "1 icon(s)") || !strings.Contains(err.Error(), "fox") {
		t.Fatalf("err = %v, want only fox reported", err)
	}
	if strings.Contains(err.Error(), "dog") {
		t.Errorf("merged name dog reported as lost: %v", err)
	}
}
