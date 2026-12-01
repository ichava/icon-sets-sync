package transforms

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// A pack that merged byte-identical duplicates into aliases (icon-sets-bundled's
// aliases.json, 4,509 of them) must not get them back from a refresh: the sync
// writes upstream's tree, duplicates and all, and the old name would then
// shadow the alias.
func TestKeepAliasesDropsTheFilesThePackReplaced(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"free/cil-delete.svg":    `<svg><path d="M1"/></svg>`,
		"free/cil-backspace.svg": `<svg><path d="M1"/></svg>`, // byte-identical to its kept icon
		"pax.svg":                `<svg><path d="M2"/></svg>`,
		"paxg.svg":               `<svg><path d="M3"/></svg>`, // upstream now draws it differently
		"gas.svg":                `<svg><path d="M4"/></svg>`,
	})
	k := KeepAliases{Aliases: map[string]string{
		"free/cil-backspace": "free/cil-delete",
		"paxg":               "pax",
		"neo":                "gas", // upstream no longer ships the old name
	}}
	if err := k.Execute(ctx); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"free/cil-backspace.svg", "paxg.svg"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still ships, shadowing its alias", gone)
		}
	}
	for _, kept := range []string{"free/cil-delete.svg", "pax.svg", "gas.svg"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%s was dropped: %v", kept, err)
		}
	}
	m := ctx.Metrics["keep_aliases"].(map[string]any)
	if m["aliases"] != 3 || m["dropped"] != 2 || m["identical"] != 1 || m["differ"] != 1 {
		t.Errorf("metric = %v", m)
	}
}

// Google Material Design Icons' 0.12.1 stopped shipping 24 icons whose
// suffixed duplicates (amp-stories-s, emoji-flags-o) the pack had merged into
// them. The old name's file takes the kept icon's place, so both names still
// render; a second alias of the same icon is then dropped as usual.
func TestKeepAliasesPromotesAnAliasWhoseKeptIconIsGone(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"emoji-flags-o.svg": `<svg><path d="M1"/></svg>`,
		"emoji-flags-s.svg": `<svg><path d="M1"/></svg>`,
	})
	k := KeepAliases{Aliases: map[string]string{"emoji-flags-o": "emoji-flags", "emoji-flags-s": "emoji-flags"}}
	if err := k.Execute(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "emoji-flags.svg"))
	if err != nil || string(got) != `<svg><path d="M1"/></svg>` {
		t.Fatalf("emoji-flags.svg = %q, %v; want the promoted alias's artwork", got, err)
	}
	for _, gone := range []string{"emoji-flags-o.svg", "emoji-flags-s.svg"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still ships, shadowing its alias", gone)
		}
	}
	if m := ctx.Metrics["keep_aliases"].(map[string]any); m["promoted"] != 1 || m["dropped"] != 1 || m["identical"] != 1 {
		t.Errorf("metric = %v", m)
	}
}

// Google Material's 0.12.1 also dropped 12 icons together with every alias the
// pack had merged into them (amp-stories and amp-stories-s). The pack's names
// must not break, so its own copy of the kept icon stays.
func TestKeepAliasesKeepsThePacksCopyWhenUpstreamRetiredBoth(t *testing.T) {
	ctx, root := tree(t, map[string]string{"other.svg": `<svg/>`})
	current := t.TempDir()
	if err := os.WriteFile(filepath.Join(current, "amp-stories.svg"), []byte(`<svg><path d="M9"/></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	k := KeepAliases{Current: current, Aliases: map[string]string{"amp-stories-s": "amp-stories"}}
	if err := k.Execute(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "amp-stories.svg"))
	if err != nil || string(got) != `<svg><path d="M9"/></svg>` {
		t.Fatalf("amp-stories.svg = %q, %v; want the pack's copy", got, err)
	}
	if m := ctx.Metrics["keep_aliases"].(map[string]any); m["retained"] != 1 {
		t.Errorf("metric = %v", m)
	}
}

// An alias with nothing left anywhere -- not upstream, not in the pack --
// points at nothing, so the run stops and names it.
func TestKeepAliasesRefusesAnAliasWithNothingLeft(t *testing.T) {
	ctx, _ := tree(t, map[string]string{"other.svg": `<svg/>`})
	err := (KeepAliases{Current: t.TempDir(), Aliases: map[string]string{"paxg": "pax"}}).Execute(ctx)
	if err == nil || !strings.Contains(err.Error(), `"paxg"`) || !strings.Contains(err.Error(), `"pax"`) {
		t.Fatalf("err = %v, want one naming the alias and its missing icon", err)
	}
}

// Core's PathResolver refuses a name outside [a-z0-9._-] and a directory
// outside [a-z0-9_-] (both case-insensitive), so such a file ships, is listed,
// and can never render. Upstream renamed cryptocurrency-icons' pac.svg to
// $pac.svg; the refresh would have shipped it.
func TestAddressableNamesRefusesWhatCoreCannotResolve(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		bad   string
	}{
		{"dollar in a name", []string{"pac.svg", "$pac.svg"}, "$pac.svg"},
		{"plus in a name", []string{"google+.svg"}, "google+.svg"},
		{"dot in a directory", []string{"v1.2/a.svg"}, "v1.2/a.svg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for _, f := range tc.files {
				files[f] = "<svg/>"
			}
			ctx, _ := tree(t, files)
			err := (AddressableNames{Hint: "set slugify"}).Execute(ctx)
			if err == nil || !strings.Contains(err.Error(), tc.bad) || !strings.Contains(err.Error(), "set slugify") {
				t.Fatalf("err = %v, want one naming %s and the hint", err, tc.bad)
			}
		})
	}

	// Upper case, dots in a name, hyphens and underscores all resolve.
	ctx, _ := tree(t, map[string]string{"bank-JP.svg": "<svg/>", "lucene.net.svg": "<svg/>", "free/a_b-c.svg": "<svg/>"})
	if err := (AddressableNames{}).Execute(ctx); err != nil {
		t.Fatalf("names core accepts were refused: %v", err)
	}
	if m := ctx.Metrics["addressable_names"].(map[string]any); m["inspected"] != 3 || m["refused"] != 0 {
		t.Errorf("metric = %v", m)
	}
}

// icon-sets-bundled ships 262 icons its pinned upstreams no longer have
// (ionicons 121, google-material-design-icons 94, jam-icons 44 among them).
// The owner chose to keep them (2026-12-01), so a refresh copies the pack's
// own file back for every icon upstream does not ship, and leaves alone the
// ones it does.
func TestKeepRetiredKeepsThePacksIconsUpstreamDropped(t *testing.T) {
	ctx, root := tree(t, map[string]string{
		"accessibility.svg": `<svg><path d="UP"/></svg>`, // upstream still ships it: upstream wins
		"new-icon.svg":      `<svg/>`,
	})
	current := t.TempDir()
	for name, body := range map[string]string{
		"accessibility.svg":         `<svg><path d="OLD"/></svg>`,
		"accessibility-outline.svg": `<svg><path d="KEEP"/></svg>`, // upstream dropped it
		"sub/dice.svg":              `<svg><path d="KEEP2"/></svg>`,
		"notes.txt":                 "not an icon",
	} {
		p := filepath.Join(current, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := (KeepRetired{Current: current}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"accessibility.svg":         `<svg><path d="UP"/></svg>`,
		"accessibility-outline.svg": `<svg><path d="KEEP"/></svg>`,
		"sub/dice.svg":              `<svg><path d="KEEP2"/></svg>`,
	} {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "notes.txt")); !os.IsNotExist(err) {
		t.Errorf("a non-SVG file was copied")
	}
	if m := ctx.Metrics["keep_retired"].(map[string]any); m["kept"] != 2 || m["inspected"] != 3 {
		t.Errorf("metric = %v", m)
	}
}

// A set the pack has not vendored yet has no current directory: nothing to keep.
func TestKeepRetiredWithNoCurrentDirectoryKeepsNothing(t *testing.T) {
	ctx, _ := tree(t, map[string]string{"a.svg": `<svg/>`})
	if err := (KeepRetired{Current: filepath.Join(t.TempDir(), "absent")}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
}

// The sync-time check behind KeepAliases and KeepRetired: whatever runs
// before it, a set's tree must not lose an icon the pack ships, unless the set
// says drop_retired, and must not hold a name the pack aliased.
func TestNoSilentLossRefusesADroppedIconOrAReturnedAlias(t *testing.T) {
	current := t.TempDir()
	for _, n := range []string{"kept.svg", "dropped.svg"} {
		if err := os.WriteFile(filepath.Join(current, n), []byte(`<svg/>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ctx, _ := tree(t, map[string]string{"kept.svg": `<svg/>`})
	err := (NoSilentLoss{Current: current}).Execute(ctx)
	if err == nil || !strings.Contains(err.Error(), "dropped") || !strings.Contains(err.Error(), "drop_retired") {
		t.Fatalf("a dropped icon: err = %v, want one naming it and drop_retired", err)
	}
	if err := (NoSilentLoss{Current: current, AllowDrop: true}).Execute(ctx); err != nil {
		t.Fatalf("drop_retired set: %v", err)
	}

	ctx, _ = tree(t, map[string]string{"kept.svg": `<svg/>`, "dropped.svg": `<svg/>`, "old.svg": `<svg/>`})
	err = (NoSilentLoss{Current: current, Aliases: map[string]string{"old": "kept"}}).Execute(ctx)
	if err == nil || !strings.Contains(err.Error(), "old") {
		t.Fatalf("an aliased name back as a file: err = %v", err)
	}
	if m := ctx.Metrics["no_silent_loss"].(map[string]any); m["inspected"] != 2 {
		t.Errorf("metric = %v", m)
	}
}

// KeepRetired hands the names it kept to the sink that records them.
func TestKeepRetiredNamesWhatItKept(t *testing.T) {
	ctx, _ := tree(t, map[string]string{"a.svg": `<svg/>`})
	current := t.TempDir()
	for _, n := range []string{"a.svg", "z.svg", "b.svg"} {
		if err := os.WriteFile(filepath.Join(current, n), []byte(`<svg/>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := (KeepRetired{Current: current}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	if got, ok := ctx.String(pipeline.KeyRetainedIcons); !ok || got != "b\nz" {
		t.Errorf("retained_icons = %q, %v; want \"b\\nz\"", got, ok)
	}
}
