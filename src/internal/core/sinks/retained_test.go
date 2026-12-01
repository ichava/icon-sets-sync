package sinks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

func retainedCtx(names string, set bool) *pipeline.Context {
	ctx := &pipeline.Context{PipelineName: "test", Config: map[string]any{}, Extras: map[string]any{}, Metrics: map[string]any{}}
	if set {
		ctx.SetString(pipeline.KeyRetainedIcons, names)
	}
	return ctx
}

func readRetained(t *testing.T, path string) map[string]RetainedIcon {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]RetainedIcon
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// Every icon a refresh kept is recorded in the pack with the upstream release
// that no longer had it, so the choice is visible and can be reversed on
// purpose. An entry keeps the release that first dropped the icon, an icon
// upstream ships again leaves the record, and other sets' entries stay.
func TestRetainedIconsRecordsWhatARefreshKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retained.json")
	if err := os.WriteFile(path, []byte(`{
    "ionicons/old": {"dropped_in": "ionicons@5.0.0"},
    "ionicons/back-upstream": {"dropped_in": "ionicons@5.0.0"},
    "jam-icons/dice": {"dropped_in": "jam-icons@2.0.0"}
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := RetainedIcons{Path: path, Set: "ionicons", Upstream: "ionicons@5.1.2"}
	if err := s.Execute(retainedCtx("new\nold", true)); err != nil {
		t.Fatal(err)
	}
	got := readRetained(t, path)
	want := map[string]RetainedIcon{
		"ionicons/new":   {DroppedIn: "ionicons@5.1.2"},
		"ionicons/old":   {DroppedIn: "ionicons@5.0.0"},
		"jam-icons/dice": {DroppedIn: "jam-icons@2.0.0"},
	}
	if len(got) != len(want) {
		t.Fatalf("retained = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %+v, want %+v", k, got[k], v)
		}
	}
}

// A set that says drop_retired keeps nothing, so its entries leave the record;
// a pack with nothing retained gets no file.
func TestRetainedIconsClearsASetThatDropsAndWritesNothingWhenEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retained.json")
	if err := os.WriteFile(path, []byte(`{"jam-icons/dice": {"dropped_in": "jam-icons@2.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (RetainedIcons{Path: path, Set: "jam-icons", Upstream: "jam-icons@2.0.0"}).Execute(retainedCtx("", false)); err != nil {
		t.Fatal(err)
	}
	if got := readRetained(t, path); len(got) != 0 {
		t.Errorf("retained = %v, want empty", got)
	}

	fresh := filepath.Join(t.TempDir(), "retained.json")
	if err := (RetainedIcons{Path: fresh, Set: "x", Upstream: "x@1"}).Execute(retainedCtx("", true)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Errorf("a pack with nothing retained got a record file")
	}
}

// A dry run reports what it would record and writes nothing.
func TestRetainedIconsWritesNothingInADryRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retained.json")
	ctx := retainedCtx("a", true)
	ctx.Config[pipeline.ConfigDryRun] = true
	if err := (RetainedIcons{Path: path, Set: "x", Upstream: "x@1"}).Execute(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote %s", path)
	}
	if m := ctx.Metrics["retained_icons"].(map[string]any); m["retained"] != 1 {
		t.Errorf("metric = %v", m)
	}
}
