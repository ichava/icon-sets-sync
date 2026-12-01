package recipes

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/config"
	"github.com/ichava/icon-sets-sync/src/internal/core/manifestpack"
)

func TestRootFillsNameTheUnmarkedVariantByWhatItIsNot(t *testing.T) {
	got := rootFills(manifestpack.SetSource{Variants: []manifestpack.Variant{
		{Path: "solid", RootFill: "currentColor"},
		{Path: "outline", Suffix: "-o"},
	}})
	if len(got) != 1 || len(got[0].Except) != 1 || got[0].Except[0].Suffix != "-o" || got[0].First {
		t.Fatalf("rootFills = %+v", got)
	}

	set := rootFills(manifestpack.SetSource{Path: "svgs", RootFill: "currentColor", RootFillPosition: "first"})
	if len(set) != 1 || !set[0].First || set[0].Prefix != "" {
		t.Fatalf("set-level rootFills = %+v", set)
	}
	if n := rootFills(manifestpack.SetSource{Path: "x"}); len(n) != 0 {
		t.Fatalf("no root_fill gave %+v", n)
	}
}

// RootFill matches the manifest's affixes as upstream spells them, so it runs
// before Slugify rewrites "_o" to "-o" or "S-" to "s-".
func TestRootFillRunsBeforeSlugify(t *testing.T) {
	dir := t.TempDir()
	m := &manifestpack.Manifest{
		Pack: "ichava/icon-sets-example",
		Sets: map[string]manifestpack.SetSource{
			"demo": {Package: "demo", Version: "1.0.0", Slugify: true, Variants: []manifestpack.Variant{
				{Path: "solid", RootFill: "currentColor"},
				{Path: "outline", Suffix: "_o"},
			}},
		},
	}
	if err := m.Save(mustManifestPath(t, dir, "icon-sets-example")); err != nil {
		t.Fatal(err)
	}
	pack := &config.PackConfig{
		Name: "icon-sets-example", Pack: "ichava/icon-sets-example", PackRoot: "/work/p", Recipe: RecipeManifestPack,
		VersionFile: config.DefaultVersionFile, VersionKeys: config.DefaultVersionKeys(),
		Source: config.SourceConfig{Type: "url"},
	}
	built, err := Build(pack, "1.0.0", Options{ConfigDir: dir, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	stages := strings.Join(stageNames(built[0]), ",")
	if r, s := strings.Index(stages, "RootFill"), strings.Index(stages, "Slugify"); r < 0 || s < 0 || r > s {
		t.Fatalf("RootFill must run before Slugify: %s", stages)
	}
}
