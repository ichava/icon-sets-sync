package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// icon-sets-lucide#6 bumped config.json to 1.72.0 while its description,
// ATTRIBUTION.md and two docs pages kept saying 1.68.0. The sync should name
// those files so the sync PR says what still needs a person.
func TestStaleVersionMentionsNamesProseStillOnTheOldVersion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "resources/assets/svg/config.json"),
		`{"package":{"description":"2,313 icons, vendored from lucide-static 1.68.0.","upstream_version":"1.72.0"}}`)
	writeFile(t, filepath.Join(root, "ATTRIBUTION.md"), "Vendored version: 1.68.0\n")
	writeFile(t, filepath.Join(root, "README.md"), "Lucide icons for Laravel.\n")
	writeFile(t, filepath.Join(root, "CHANGELOG.md"), "## 0.1.0\n- vendored 1.68.0\n")
	writeFile(t, filepath.Join(root, "docs/variants.md"), "Counted at 1.68.0.\n")
	writeFile(t, filepath.Join(root, "docs/tools/sync.md"), "Nothing versioned here.\n")
	writeFile(t, filepath.Join(root, "docs/recipes/old.md"), "Pinned to 1.68.0.\n")
	writeFile(t, filepath.Join(root, "docs/release.md"), "Bumped from 11.68.01 once, then 1.68.01 and 21.68.0.\n")

	pack := &PackConfig{PackRoot: root, VersionFile: "resources/assets/svg/config.json"}
	got, err := StaleVersionMentions(pack, "1.68.0")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ATTRIBUTION.md",
		"docs/recipes/old.md",
		"docs/variants.md",
		"resources/assets/svg/config.json (package.description)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("StaleVersionMentions = %q, want %q", got, want)
	}
}

func TestStaleVersionMentionsIsQuietWithoutAnOldVersion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "ATTRIBUTION.md"), "Vendored version: 1.68.0\n")
	got, err := StaleVersionMentions(&PackConfig{PackRoot: root}, "")
	if err != nil || got != nil {
		t.Fatalf("got %q, %v; want nil, nil", got, err)
	}
}
