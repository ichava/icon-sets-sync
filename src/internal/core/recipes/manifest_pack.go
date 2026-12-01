package recipes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/config"
	"github.com/ichava/icon-sets-sync/src/internal/core/manifestpack"
	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
	"github.com/ichava/icon-sets-sync/src/internal/core/sinks"
	"github.com/ichava/icon-sets-sync/src/internal/core/sources"
	"github.com/ichava/icon-sets-sync/src/internal/core/transforms"
)

// buildManifestPack composes the aggregator pack's refresh: one pipeline per set,
// each from that set's own upstream, plus a trailing commit pipeline.
//
// This is a *native* refresh, not the `iconify` one the pack config asks for.
// The committed icons are each upstream's own SVG distribution -- many
// distinct <svg> attribute signatures across the pack -- where anything
// rendered from @iconify-json/* would have exactly one. Refreshing through
// Iconify would rewrite every file into a uniform dialect and discard, among
// much else, embedded licence attributions.
//
// Two properties follow from that and are the whole design:
//
//   - Each set goes back to its own upstream, so its dialect is preserved and
//     a refresh is a refresh rather than a migration.
//   - A set with no manifest entry is left completely alone. Not fetched, not
//     wiped, not touched. An aggregator pack that quietly stopped refreshing a
//     third of itself would be bad; one that quietly *emptied* a third of
//     itself would be unrecoverable from a scheduled job.
func buildManifestPack(pack *config.PackConfig, opts Options) ([]*pipeline.Pipeline, error) {
	configDir, dryRun := opts.ConfigDir, opts.DryRun
	manifest, err := manifestpack.LoadManifest(configDir, pack.Name)
	if err != nil {
		return nil, err
	}
	if manifest.Pack != "" && manifest.Pack != pack.Pack {
		return nil, fmt.Errorf("set manifest names %q but this pack is %q", manifest.Pack, pack.Pack)
	}

	filesRoot := filepath.Join(pack.PackRoot, "resources", "assets", "svg", "files")
	licencesRoot := filepath.Join(pack.PackRoot, "resources", "assets", "svg", "licenses")
	retainedPath := filepath.Join(pack.PackRoot, "resources", "assets", "svg", "retained.json")
	cfg := packConfig(pack)
	aliasesPath := filepath.Join(pack.PackRoot, "resources", "assets", "svg", "aliases.json")
	aliases, err := loadAliases(aliasesPath)
	if err != nil {
		return nil, err
	}

	var pipelines []*pipeline.Pipeline
	for _, name := range manifest.SetNames() {
		src := manifest.Sets[name]

		version := src.Version
		if version == "" {
			version = "latest"
		}

		p := pipeline.Named(fmt.Sprintf("%s:%s@%s", pack.Name, name, version)).
			Config(cfg).
			Source(sources.NpmTarball{Package: src.Package, Version: version}).
			// At the package root, before a variant flatten or a subset
			// narrows the tree past the licence.
			Transform(transforms.FindLicences{})

		switch {
		case len(src.Variants) > 0:
			// A flat set vendored from a multi-variant upstream. SubsetTo
			// cannot express this: it would pick one variant, and because the
			// sink wipes the destination first, the other variants' icons
			// would be deleted rather than left alone.
			p.Transform(transforms.FlattenVariants{
				Variants:  flattenVariants(src.Variants),
				Separator: src.Separator,
			})
		case src.Path != "":
			p.Transform(transforms.SubsetTo{Subdir: src.Path})
		}

		// The fill the pack gives the set, which upstream does not ship. It
		// runs before Slugify, because its variant filters match the
		// manifest's affixes as upstream spells them ("_o", "S-").
		for _, rf := range rootFills(src) {
			p.Transform(rf)
		}
		if src.RootStroke != "" {
			p.Transform(transforms.RootFill{Attr: "stroke", Value: src.RootStroke, First: src.RootFillPosition == "first"})
		}
		// The text colour the pack gave a set whose upstream paints grey or
		// black.
		if len(src.Recolor) > 0 {
			p.Transform(transforms.Recolor{Colours: src.Recolor})
		}

		if src.Slugify {
			p.Transform(transforms.Slugify{})
		}
		// A name with a space would reach the pack as an id nothing can
		// store; the set needs "slugify" instead.
		p.Transform(transforms.NoSpacedNames{Hint: fmt.Sprintf(`set "slugify": true on %q in the set manifest`, name)})
		p.Transform(transforms.AddressableNames{Hint: fmt.Sprintf(`set "slugify": true on %q in the set manifest`, name)})
		// The names the pack merged into another icon. Upstream still ships
		// them, so without this a refresh brings every merged duplicate back.
		if a := aliases[name]; len(a) > 0 {
			p.Transform(transforms.KeepAliases{Aliases: a, Current: filepath.Join(filesRoot, name)})
		}
		// Icons the pack ships that this release no longer has stay, unless the
		// set says drop_retired. After the aliases, so a merged name is not
		// copied back; then the check that nothing is lost either way.
		current := filepath.Join(filesRoot, name)
		if !src.DropRetired {
			p.Transform(transforms.KeepRetired{Current: current})
		}
		// Byte-identical icons in one directory become aliases, unless the set
		// says keep_duplicates. After the aliases and the retired icons, so it
		// sees the tree the set will ship; before the check, which reads what
		// it merged.
		if !src.KeepDuplicates {
			p.Transform(transforms.MergeDuplicates{Aliases: aliases[name], Current: current})
		}
		p.Transform(transforms.NoSilentLoss{Current: current, Aliases: aliases[name], AllowDrop: src.DropRetired})

		// Report, do not enforce. This pack has never been sanitised: its
		// icons keep comments the policy strips, and every fontawesome file
		// sampled changes under it. Enforcing here would turn a refresh into a
		// rewrite of tens of thousands of files and drop a licence notice, so
		// the violations are counted and surfaced and the bytes are left as
		// upstream shipped them. Turning this on is a decision for the pack's
		// owner, taken once, not a side effect of a Monday cron.
		p.Transform(transforms.Sanitise{ReportOnly: true})

		// Per-set destination. The sink wipes it first, which is what removes
		// an icon upstream has deleted -- and is exactly why an unresolved set
		// must never reach this point with a guessed package.
		// 90%: an upstream retiring a handful of icons is ordinary and passes
		// with a warning; one that reorganised its directories, so the manifest
		// path now matches only a fraction of the set, stops the run. That is
		// not hypothetical -- iconoir would have gone from 1,671 icons to
		// 1,383 under exactly that reshuffle.
		p.Sink(sinks.Filesystem{
			Root:         filepath.Join(filesRoot, name),
			MinRetention: manifestpack.PackageCoverageFloor,
		})
		// The set's own licence text, beside its icons and under the same
		// name, so files/<set> and licenses/<set> always pair up.
		p.Sink(sinks.LicenceTexts{Root: filepath.Join(licencesRoot, name), Set: name, MissingReason: src.LicenceMissing})
		// What the refresh kept, and from which release, recorded in the pack.
		p.Sink(sinks.RetainedIcons{Path: retainedPath, Set: name, Upstream: src.Package + "@" + version})
		// The names it merged, recorded as aliases so core still renders them.
		if !src.KeepDuplicates {
			p.Sink(sinks.AliasesFile{Path: aliasesPath, Set: name})
		}

		pipelines = append(pipelines, p)
	}

	if !dryRun {
		// One commit for the whole refresh rather than one per set: dozens of
		// sets would otherwise open dozens of pull requests against one pack.
		//
		// The stamped version is the pack's own upstream marker. Unlike the
		// single-upstream packs there is no one version to record here -- each
		// set has its own, and those live in the manifest -- so this carries
		// the aggregate version the pack already tracks.
		version := config.ResolvedCurrentVersion(pack)
		pipelines = append(pipelines,
			pipeline.Named(pack.Name+":commit").
				Config(cfg).
				Source(sources.Static{Version: version}).
				Sink(sinks.VersionStamp{Pack: pack}).
				Sink(gitBranch(pack, firstSink(pack, "git-branch"), opts)))
	}

	return pipelines, nil
}

// flattenVariants converts the manifest's variants into the transform's.
//
// The two types are deliberately separate: transforms is a generic layer and
// has no business importing this pack's manifest schema.
func flattenVariants(in []manifestpack.Variant) []transforms.Variant {
	out := make([]transforms.Variant, len(in))
	for i, v := range in {
		out[i] = transforms.Variant{Subdir: v.Path, Prefix: v.Prefix, Suffix: v.Suffix}
	}
	return out
}

// rootFills turns the manifest's root_fill settings into transforms: one for
// the whole set, or one per variant that asks for it.
func rootFills(src manifestpack.SetSource) []transforms.RootFill {
	if src.RootFill != "" {
		return []transforms.RootFill{{Value: src.RootFill, First: src.RootFillPosition == "first"}}
	}
	var out []transforms.RootFill
	for i, v := range src.Variants {
		if v.RootFill == "" {
			continue
		}
		rf := transforms.RootFill{Value: v.RootFill, First: v.RootFillPosition == "first", Prefix: v.Prefix, Suffix: v.Suffix}
		if v.Prefix == "" && v.Suffix == "" {
			// The unmarked variant: every icon no other variant claims.
			for j, other := range src.Variants {
				if j != i {
					rf.Except = append(rf.Except, transforms.Variant{Prefix: other.Prefix, Suffix: other.Suffix})
				}
			}
		}
		out = append(out, rf)
	}
	return out
}

// loadAliases reads the pack's aliases.json ({"<set>/<old>": "<set>/<kept>"}) and
// groups it by set, each name relative to the set's root. A pack without the
// file has no aliases.
func loadAliases(path string) (map[string]map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var flat map[string]string
	if err := json.Unmarshal(data, &flat); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	bySet := map[string]map[string]string{}
	for old, kept := range flat {
		set, oldRel, ok := strings.Cut(old, "/")
		keptSet, keptRel, ok2 := strings.Cut(kept, "/")
		if !ok || !ok2 || set != keptSet || oldRel == "" || keptRel == "" {
			return nil, fmt.Errorf("%s: alias %q -> %q must name an icon in the same set", path, old, kept)
		}
		if bySet[set] == nil {
			bySet[set] = map[string]string{}
		}
		bySet[set][oldRel] = keptRel
	}
	return bySet, nil
}
