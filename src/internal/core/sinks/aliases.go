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

// aliasesMu serialises the read-modify-write of aliases.json, which every set
// of a pack shares, when sets run concurrently.
var aliasesMu sync.Mutex

// AliasesFile records in the pack's aliases.json the names a set's refresh
// merged into another icon (pipeline.KeyMergedAliases, set by
// transforms.MergeDuplicates), so core still renders every old name.
//
// The file is {"<set>/<old>": "<set>/<kept>"}, sorted, four-space indented,
// the format icon-sets-bundled ships. Entries are only added: a name merged
// once stays an alias. An existing alias whose kept icon was itself merged away
// now points at the new kept icon, so no alias points at another alias. A set
// that merged nothing leaves the file byte for byte, and a set that does not
// merge (the key absent) is not looked at.
type AliasesFile struct {
	pipeline.SinkKind

	Path string
	Set  string
}

func (AliasesFile) Name() string { return "AliasesFile" }

func (s AliasesFile) Execute(ctx *pipeline.Context) error {
	raw, ok := ctx.String(pipeline.KeyMergedAliases)
	if !ok {
		return nil
	}
	merged := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if old, kept, found := strings.Cut(line, "\t"); found {
			merged[s.Set+"/"+old] = s.Set + "/" + kept
		}
	}
	ctx.Metric("aliases_file", map[string]any{"set": s.Set, "merged": len(merged), "dry_run": ctx.DryRun()})
	if len(merged) == 0 || ctx.DryRun() {
		return nil
	}

	aliasesMu.Lock()
	defer aliasesMu.Unlock()

	record := map[string]string{}
	data, err := os.ReadFile(s.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("AliasesFile %s: %w", s.Set, err)
	default:
		if err := json.Unmarshal(data, &record); err != nil {
			return fmt.Errorf("AliasesFile %s: %s: %w", s.Set, s.Path, err)
		}
	}
	for old, kept := range merged {
		record[old] = kept
	}
	for old, kept := range record {
		if next, ok := merged[kept]; ok {
			record[old] = next
		}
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
