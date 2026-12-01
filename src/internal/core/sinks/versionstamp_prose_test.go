package sinks

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/config"
)

// The lucide case: a sync moved config.json from 1.68.0 to 1.72.0 and left
// the description and ATTRIBUTION.md on 1.68.0. The stamp names them.
func TestVersionStampNamesProseLeftOnTheOldVersion(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "resources/assets/svg/config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"package":{"description":"2,313 icons from lucide-static 1.68.0.","upstream_version":"1.68.0"}}`
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ATTRIBUTION.md"), []byte("Vendored version: 1.68.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pack := &config.PackConfig{
		Pack: "icon-sets-lucide", PackRoot: root,
		VersionFile: "resources/assets/svg/config.json", VersionKeys: []string{"package.upstream_version"},
	}
	ctx := ctxFor(t, t.TempDir())
	ctx.SetFetchedVersion("1.72.0")
	if err := (VersionStamp{Pack: pack}).Execute(ctx); err != nil {
		t.Fatal(err)
	}

	if got := config.ReadVendoredVersion(pack); got != "1.72.0" {
		t.Fatalf("stamped version = %q, want 1.72.0", got)
	}
	m, ok := ctx.Metrics["version_stamp_stale_prose"].(map[string]any)
	if !ok {
		t.Fatalf("no version_stamp_stale_prose metric; metrics = %v", ctx.Metrics)
	}
	want := []string{"ATTRIBUTION.md", "resources/assets/svg/config.json (package.description)"}
	if !reflect.DeepEqual(m["files"], want) || m["old"] != "1.68.0" {
		t.Fatalf("stale prose metric = %v, want old 1.68.0 and files %q", m, want)
	}
}

// A first stamp (no version recorded before) and an unchanged version have
// nothing to compare, so they report no stale prose.
func TestVersionStampIsQuietWhenTheVersionDidNotMove(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfg, []byte(`{"package":{"description":"from 1.72.0","upstream_version":"1.72.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	pack := &config.PackConfig{Pack: "p", PackRoot: root, VersionFile: "config.json", VersionKeys: []string{"package.upstream_version"}}
	ctx := ctxFor(t, t.TempDir())
	ctx.SetFetchedVersion("1.72.0")
	if err := (VersionStamp{Pack: pack}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	for k := range ctx.Metrics {
		if strings.Contains(k, "stale") {
			t.Fatalf("unexpected %s metric when the version did not move", k)
		}
	}
}
