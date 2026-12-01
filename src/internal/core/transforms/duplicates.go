package transforms

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// MergeDuplicates merges byte-identical icons in one directory of a set into
// aliases.
//
// Upstreams add aliases between releases: icon-sets-bundled#136 took a Google
// Material release with 2,869 new byte-identical copies, and the pack's
// DuplicateIconsTest failed on 3,273 in all. The owner's rule for the pack
// (2026-10-26: same author, same pack, same bytes) keeps one name per group and
// makes the others aliases, so every name still renders through core's alias
// map. Which name is kept, in order:
//
//   - a name an existing alias points at, so no alias ends up pointing at an
//     alias;
//   - a name the pack already ships (Current), so a refresh never renames an
//     icon someone stored;
//   - the shortest name, then the alphabetically first.
//
// Only one directory at a time: the same artwork in two directories is two
// styles of one icon (Font Awesome's solid and regular), and merging it would
// take the icon out of a style's listing. Those are counted as
// cross_directory, not merged.
//
// The merged names go to pipeline.KeyMergedAliases, for NoSilentLoss and the
// AliasesFile sink. Run it after KeepAliases and KeepRetired, so it sees the
// tree the set will ship.
type MergeDuplicates struct {
	pipeline.TransformKind

	// Aliases are the set's existing alias names (old -> kept), relative to
	// the set.
	Aliases map[string]string

	// Current is the set's directory in the pack as it stands, before the
	// sink replaces it. Empty means the pack ships nothing there yet.
	Current string
}

func (MergeDuplicates) Name() string { return "MergeDuplicates" }

func (t MergeDuplicates) Execute(ctx *pipeline.Context) error {
	root, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("MergeDuplicates: fetched_path not set; needs a source upstream")
	}
	files, err := walkSVGs(root)
	if err != nil {
		return fmt.Errorf("MergeDuplicates: %w", err)
	}

	targets := map[string]bool{}
	for _, kept := range t.Aliases {
		targets[kept] = true
	}
	shipped := func(name string) bool {
		if t.Current == "" {
			return false
		}
		_, err := os.Stat(filepath.Join(t.Current, filepath.FromSlash(name)+".svg"))
		return err == nil
	}

	// Group by directory and bytes; count artwork repeated across directories.
	type key struct{ dir, sum string }
	groups := map[key][]string{}
	dirsBySum := map[string]map[string]bool{}
	for _, path := range files {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("MergeDuplicates: %w", err)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		name := strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(rel))
		dir := filepath.ToSlash(filepath.Dir(rel))
		groups[key{dir, sum}] = append(groups[key{dir, sum}], name)
		if dirsBySum[sum] == nil {
			dirsBySum[sum] = map[string]bool{}
		}
		dirsBySum[sum][dir] = true
	}
	cross := 0
	for _, dirs := range dirsBySum {
		cross += len(dirs) - 1
	}

	rank := func(name string) (int, int) {
		switch {
		case targets[name]:
			return 0, len(filepath.Base(name))
		case shipped(name):
			return 1, len(filepath.Base(name))
		default:
			return 2, len(filepath.Base(name))
		}
	}
	var lines, sampled []string
	for _, names := range groups {
		if len(names) < 2 {
			continue
		}
		sort.Slice(names, func(i, j int) bool {
			ti, li := rank(names[i])
			tj, lj := rank(names[j])
			if ti != tj {
				return ti < tj
			}
			if li != lj {
				return li < lj
			}
			return names[i] < names[j]
		})
		kept := names[0]
		for _, old := range names[1:] {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(old)+".svg")); err != nil {
				return fmt.Errorf("MergeDuplicates: %w", err)
			}
			lines = append(lines, old+"\t"+kept)
			sampled = append(sampled, old+" -> "+kept)
		}
	}
	sort.Strings(lines)
	sort.Strings(sampled)
	ctx.SetString(pipeline.KeyMergedAliases, strings.Join(lines, "\n"))
	ctx.Metric("merge_duplicates", map[string]any{"inspected": len(files), "merged": len(lines), "cross_directory": cross})
	if len(lines) > 0 {
		ctx.Logger().Info("merge-duplicates: merged byte-identical icons into aliases", "count", len(lines), "sample", sample(sampled))
	}
	if cross > 0 {
		ctx.Logger().Info("merge-duplicates: identical artwork in more than one directory left as it is", "count", cross)
	}
	return nil
}

// mergedNames reads pipeline.KeyMergedAliases back as old -> kept.
func mergedNames(ctx *pipeline.Context) map[string]string {
	raw, _ := ctx.String(pipeline.KeyMergedAliases)
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if old, kept, ok := strings.Cut(line, "\t"); ok {
			out[old] = kept
		}
	}
	return out
}
