package sinks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/ichava/icon-sets-sync/src/internal/core/docfile"
	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// RetainedIcon is one entry of a pack's retained.json.
type RetainedIcon struct {
	// DroppedIn is the upstream release ("package@version") that first no
	// longer shipped the icon.
	DroppedIn string `json:"dropped_in"`
}

// retainedMu serialises the read-modify-write of retained.json, which every
// set of a pack shares, when sets run concurrently.
var retainedMu sync.Mutex

// RetainedIcons records in the pack the icons a set's refresh kept because its
// release no longer ships them (pipeline.KeyRetainedIcons, set by
// transforms.KeepRetired).
//
// The record is resources/assets/svg/retained.json, {"<set>/<name>":
// {"dropped_in": "<package>@<version>"}}, so the choice to keep each icon is
// visible in the pack and can be reversed on purpose (drop_retired on the
// set). Each run replaces the set's entries: an entry keeps the release that
// first dropped the icon, an icon upstream ships again leaves the record, and
// a set that keeps nothing (drop_retired) leaves no entry. Other sets' entries
// are untouched. A pack with nothing retained gets no file.
type RetainedIcons struct {
	pipeline.SinkKind

	Path     string
	Set      string
	Upstream string
}

func (RetainedIcons) Name() string { return "RetainedIcons" }

func (s RetainedIcons) Execute(ctx *pipeline.Context) error {
	raw, _ := ctx.String(pipeline.KeyRetainedIcons)
	var names []string
	for _, n := range strings.Split(raw, "\n") {
		if n != "" {
			names = append(names, n)
		}
	}
	ctx.Metric("retained_icons", map[string]any{"set": s.Set, "retained": len(names), "dry_run": ctx.DryRun()})
	if ctx.DryRun() {
		return nil
	}

	retainedMu.Lock()
	defer retainedMu.Unlock()

	record := map[string]RetainedIcon{}
	data, err := os.ReadFile(s.Path)
	exists := err == nil
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("RetainedIcons %s: %w", s.Set, err)
	default:
		if err := json.Unmarshal(data, &record); err != nil {
			return fmt.Errorf("RetainedIcons %s: %s: %w", s.Set, s.Path, err)
		}
	}

	previous := map[string]RetainedIcon{}
	for k, v := range record {
		if strings.HasPrefix(k, s.Set+"/") {
			previous[k] = v
			delete(record, k)
		}
	}
	for _, n := range names {
		key := s.Set + "/" + n
		if old, ok := previous[key]; ok {
			record[key] = old
		} else {
			record[key] = RetainedIcon{DroppedIn: s.Upstream}
		}
	}
	if len(record) == 0 && !exists {
		return nil
	}

	keys := make([]string, 0, len(record))
	for k := range record {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(",")
		}
		kj, _ := json.Marshal(k)
		vj, _ := json.Marshal(record[k])
		fmt.Fprintf(&b, "\n    %s: %s", kj, vj)
	}
	if len(keys) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return docfile.WriteAtomic(s.Path, []byte(b.String()))
}
