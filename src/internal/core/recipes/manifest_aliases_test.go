package recipes

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/config"
	"github.com/ichava/icon-sets-sync/src/internal/core/manifestpack"
	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
	"github.com/ichava/icon-sets-sync/src/internal/core/sinks"
	"github.com/ichava/icon-sets-sync/src/internal/core/transforms"
)

func aliasPack(t *testing.T, aliases string) (*config.PackConfig, string) {
	t.Helper()
	dir, packRoot := t.TempDir(), t.TempDir()
	m := &manifestpack.Manifest{
		Pack: "ichava/icon-sets-example",
		Sets: map[string]manifestpack.SetSource{
			"demo":  {Package: "demo", Version: "1.0.0", Path: "svg"},
			"plain": {Package: "plain", Version: "1.0.0", Path: "svg"},
		},
	}
	if err := m.Save(mustManifestPath(t, dir, "icon-sets-example")); err != nil {
		t.Fatal(err)
	}
	if aliases != "" {
		p := filepath.Join(packRoot, "resources", "assets", "svg", "aliases.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(aliases), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &config.PackConfig{
		Name: "icon-sets-example", Pack: "ichava/icon-sets-example", PackRoot: packRoot, Recipe: RecipeManifestPack,
		VersionFile: config.DefaultVersionFile, VersionKeys: config.DefaultVersionKeys(),
		Source: config.SourceConfig{Type: "url"},
	}, dir
}

func keepAliasesOf(p *pipeline.Pipeline) (transforms.KeepAliases, bool) {
	for _, s := range p.Stages() {
		if k, ok := s.(transforms.KeepAliases); ok {
			return k, true
		}
	}
	return transforms.KeepAliases{}, false
}

// A refresh writes each set from its upstream, so a pack whose aliases.json
// merged duplicates gets every one of them back unless the set's pipeline
// drops the alias names. icon-sets-bundled lost 2,619 of 4,509 that way.
func TestManifestPackKeepsThePacksAliases(t *testing.T) {
	pack, dir := aliasPack(t, `{"demo/old": "demo/new", "demo/sub/a": "demo/sub/b", "elsewhere/x": "elsewhere/y"}`)
	built, err := Build(pack, "1.0.0", Options{ConfigDir: dir, DryRun: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*pipeline.Pipeline{}
	for _, p := range built {
		byName[strings.SplitN(strings.TrimPrefix(p.Name(), "icon-sets-example:"), "@", 2)[0]] = p
	}

	k, ok := keepAliasesOf(byName["demo"])
	if !ok {
		t.Fatalf("demo has aliases and no KeepAliases stage: %v", stageNames(byName["demo"]))
	}
	if len(k.Aliases) != 2 || k.Aliases["old"] != "new" || k.Aliases["sub/a"] != "sub/b" {
		t.Errorf("demo aliases = %v, want the two under demo/ relative to the set", k.Aliases)
	}
	if want := filepath.Join(pack.PackRoot, "resources", "assets", "svg", "files", "demo"); k.Current != want {
		t.Errorf("demo Current = %q, want the set's directory in the pack, %q", k.Current, want)
	}
	stages := strings.Join(stageNames(byName["demo"]), ",")
	if a, s, f := strings.Index(stages, "KeepAliases"), strings.Index(stages, "Slugify"), strings.Index(stages, "Sanitise"); a < 0 || f < 0 || a > f || (s >= 0 && s > a) {
		t.Errorf("KeepAliases must run after Slugify and before the sinks: %s", stages)
	}
	if _, ok := keepAliasesOf(byName["plain"]); ok {
		t.Errorf("plain has no aliases and still got a KeepAliases stage")
	}
}

func TestManifestPackRefusesAnUnreadableAliasesFile(t *testing.T) {
	pack, dir := aliasPack(t, `{"demo/old": 7}`)
	_, err := Build(pack, "1.0.0", Options{ConfigDir: dir, DryRun: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err == nil || !strings.Contains(err.Error(), "aliases.json") {
		t.Fatalf("err = %v, want one naming aliases.json", err)
	}
}

func TestManifestPackChecksNamesCoreCanResolve(t *testing.T) {
	pack, dir := aliasPack(t, "")
	built, err := Build(pack, "1.0.0", Options{ConfigDir: dir, DryRun: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	stages := strings.Join(stageNames(built[0]), ",")
	if a, f := strings.Index(stages, "AddressableNames"), strings.Index(stages, "Sanitise"); a < 0 || a > f {
		t.Errorf("AddressableNames must run before the sinks: %s", stages)
	}
}

// Keeping what upstream retired is the default for every set; drop_retired
// on a set is the only way a refresh removes an icon the pack ships. Either
// way the sync-time check runs, and the record of kept icons is written.
func TestManifestPackKeepsRetiredIconsUnlessASetSaysDrop(t *testing.T) {
	dir, packRoot := t.TempDir(), t.TempDir()
	m := &manifestpack.Manifest{Pack: "ichava/icon-sets-example", Sets: map[string]manifestpack.SetSource{
		"keep": {Package: "keep", Version: "1.0.0", Path: "svg"},
		"drop": {Package: "drop", Version: "2.0.0", Path: "svg", DropRetired: true},
	}}
	if err := m.Save(mustManifestPath(t, dir, "icon-sets-example")); err != nil {
		t.Fatal(err)
	}
	pack := &config.PackConfig{
		Name: "icon-sets-example", Pack: "ichava/icon-sets-example", PackRoot: packRoot, Recipe: RecipeManifestPack,
		VersionFile: config.DefaultVersionFile, VersionKeys: config.DefaultVersionKeys(),
		Source: config.SourceConfig{Type: "url"},
	}
	built, err := Build(pack, "1.0.0", Options{ConfigDir: dir, DryRun: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range built {
		name := strings.SplitN(strings.TrimPrefix(p.Name(), "icon-sets-example:"), "@", 2)[0]
		stages := strings.Join(stageNames(p), ",")
		k, n, f := strings.Index(stages, "KeepRetired"), strings.Index(stages, "NoSilentLoss"), strings.Index(stages, "Sanitise")
		if n < 0 || n > f || (k >= 0 && k > n) {
			t.Errorf("%s: NoSilentLoss must run after KeepRetired and before the sinks: %s", name, stages)
		}
		if !strings.Contains(stages, "RetainedIcons") {
			t.Errorf("%s: no RetainedIcons sink: %s", name, stages)
		}
		for _, s := range p.Stages() {
			switch st := s.(type) {
			case transforms.NoSilentLoss:
				if st.AllowDrop != (name == "drop") {
					t.Errorf("%s: NoSilentLoss.AllowDrop = %v", name, st.AllowDrop)
				}
			case sinks.RetainedIcons:
				if st.Upstream != map[string]string{"keep": "keep@1.0.0", "drop": "drop@2.0.0"}[name] || st.Path != filepath.Join(packRoot, "resources", "assets", "svg", "retained.json") {
					t.Errorf("%s: RetainedIcons = %+v", name, st)
				}
			}
		}
		if (k >= 0) != (name == "keep") {
			t.Errorf("%s: KeepRetired present = %v: %s", name, k >= 0, stages)
		}
	}
}

// Merging byte-identical duplicates is the default for every set, after the
// aliases and retired icons are settled and before NoSilentLoss, with the
// merged names recorded by the AliasesFile sink; keep_duplicates opts a set
// out. icon-sets-bundled#136 failed DuplicateIconsTest on 3,273 copies a
// refresh brought in.
func TestManifestPackMergesDuplicatesUnlessASetKeepsThem(t *testing.T) {
	dir, packRoot := t.TempDir(), t.TempDir()
	m := &manifestpack.Manifest{Pack: "ichava/icon-sets-example", Sets: map[string]manifestpack.SetSource{
		"merge": {Package: "merge", Version: "1.0.0", Path: "svg"},
		"keep":  {Package: "keep", Version: "1.0.0", Path: "svg", KeepDuplicates: true},
	}}
	if err := m.Save(mustManifestPath(t, dir, "icon-sets-example")); err != nil {
		t.Fatal(err)
	}
	pack := &config.PackConfig{
		Name: "icon-sets-example", Pack: "ichava/icon-sets-example", PackRoot: packRoot, Recipe: RecipeManifestPack,
		VersionFile: config.DefaultVersionFile, VersionKeys: config.DefaultVersionKeys(),
		Source: config.SourceConfig{Type: "url"},
	}
	built, err := Build(pack, "1.0.0", Options{ConfigDir: dir, DryRun: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, p := range built {
		name := strings.SplitN(strings.TrimPrefix(p.Name(), "icon-sets-example:"), "@", 2)[0]
		stages := strings.Join(stageNames(p), ",")
		md, r, n := strings.Index(stages, "MergeDuplicates"), strings.Index(stages, "KeepRetired"), strings.Index(stages, "NoSilentLoss")
		switch name {
		case "merge":
			seen++
			if md < 0 || md < r || md > n || !strings.Contains(stages, "AliasesFile") {
				t.Errorf("merge: MergeDuplicates must run after KeepRetired and before NoSilentLoss, with an AliasesFile sink: %s", stages)
			}
			for _, s := range p.Stages() {
				if a, ok := s.(sinks.AliasesFile); ok {
					if want := filepath.Join(packRoot, "resources", "assets", "svg", "aliases.json"); a.Path != want || a.Set != "merge" {
						t.Errorf("AliasesFile = %+v, want %s for set merge", a, want)
					}
				}
			}
		case "keep":
			seen++
			if md >= 0 || strings.Contains(stages, "AliasesFile") {
				t.Errorf("keep: keep_duplicates still merges: %s", stages)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("inspected %d set pipelines, want 2", seen)
	}
}
