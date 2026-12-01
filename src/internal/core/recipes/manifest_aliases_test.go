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

// keep_retired is the manifest's own choice: off, a refresh still removes
// what upstream retired; on, every set keeps the pack's copies, after its
// aliases are applied so a merged name is not copied back.
func TestManifestPackKeepsRetiredIconsOnlyWhenTheManifestSaysSo(t *testing.T) {
	for _, keep := range []bool{false, true} {
		dir, packRoot := t.TempDir(), t.TempDir()
		m := &manifestpack.Manifest{Pack: "ichava/icon-sets-example", KeepRetired: keep,
			Sets: map[string]manifestpack.SetSource{"demo": {Package: "demo", Version: "1.0.0", Path: "svg"}}}
		if err := m.Save(mustManifestPath(t, dir, "icon-sets-example")); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(packRoot, "resources", "assets", "svg", "aliases.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"demo/old": "demo/new"}`), 0o644); err != nil {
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
		stages := strings.Join(stageNames(built[0]), ",")
		k, a, f := strings.Index(stages, "KeepRetired"), strings.Index(stages, "KeepAliases"), strings.Index(stages, "Sanitise")
		if !keep {
			if k >= 0 {
				t.Errorf("keep_retired off and still a KeepRetired stage: %s", stages)
			}
			continue
		}
		if k < 0 || k < a || k > f {
			t.Errorf("keep_retired: KeepRetired must run after KeepAliases and before the sinks: %s", stages)
		}
		for _, s := range built[0].Stages() {
			if kr, ok := s.(transforms.KeepRetired); ok && kr.Current != filepath.Join(packRoot, "resources", "assets", "svg", "files", "demo") {
				t.Errorf("KeepRetired.Current = %q", kr.Current)
			}
		}
	}
}
