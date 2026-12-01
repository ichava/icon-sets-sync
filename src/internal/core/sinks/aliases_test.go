package sinks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

func mergedCtx(lines string, dryRun bool) *pipeline.Context {
	ctx := &pipeline.Context{PipelineName: "test", Config: map[string]any{}, Extras: map[string]any{}, Metrics: map[string]any{}}
	ctx.SetString(pipeline.KeyMergedAliases, lines)
	if dryRun {
		ctx.Config[pipeline.ConfigDryRun] = true
	}
	return ctx
}

func readAliases(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// The names a refresh merged are added to the pack's aliases.json in its own
// format (sorted, four spaces), so core renders every old name. An existing
// alias whose kept icon was itself merged away is pointed at the new kept icon,
// so no alias points at an alias; other sets' entries stay as they were.
func TestAliasesFileRecordsMergedNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aliases.json")
	if err := os.WriteFile(path, []byte("{\n    \"akar-icons/eye-open\": \"akar-icons/eye\",\n    \"mdi/left\": \"mdi/back\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := AliasesFile{Path: path, Set: "mdi"}
	if err := s.Execute(mergedCtx("back\tarrow-left\nhome-outline\thome", false)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	want := "{\n" +
		"    \"akar-icons/eye-open\": \"akar-icons/eye\",\n" +
		"    \"mdi/back\": \"mdi/arrow-left\",\n" +
		"    \"mdi/home-outline\": \"mdi/home\",\n" +
		"    \"mdi/left\": \"mdi/arrow-left\"\n" +
		"}\n"
	if string(data) != want {
		t.Errorf("aliases.json =\n%s\nwant\n%s", data, want)
	}
	if got := readAliases(t, path); len(got) != 4 {
		t.Errorf("aliases.json holds %d entries, want 4", len(got))
	}
}

// Nothing merged leaves the file byte for byte, and a pack without one gets none.
func TestAliasesFileWritesNothingWhenNothingMerged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "aliases.json")
	if err := (AliasesFile{Path: path, Set: "mdi"}).Execute(mergedCtx("", false)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("aliases.json was created with nothing to record")
	}
	original := "{\n  \"mdi/a\": \"mdi/b\"\n}\n" // a format the sink would not write
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (AliasesFile{Path: path, Set: "mdi"}).Execute(mergedCtx("", false)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != original {
		t.Errorf("aliases.json rewritten with nothing merged: %q", data)
	}
}

// A dry run counts what it would record and writes nothing.
func TestAliasesFileWritesNothingInADryRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aliases.json")
	ctx := mergedCtx("b\ta", true)
	if err := (AliasesFile{Path: path, Set: "mdi"}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote aliases.json")
	}
	if m := ctx.Metrics["aliases_file"].(map[string]any); m["merged"] != 1 || m["dry_run"] != true {
		t.Errorf("metric = %v", m)
	}
}

// A set that does not merge (the key absent) leaves the file alone.
func TestAliasesFileIgnoresASetThatDoesNotMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aliases.json")
	ctx := &pipeline.Context{PipelineName: "test", Config: map[string]any{}, Extras: map[string]any{}, Metrics: map[string]any{}}
	if err := (AliasesFile{Path: path, Set: "mdi"}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("aliases.json written for a set that does not merge")
	}
}
