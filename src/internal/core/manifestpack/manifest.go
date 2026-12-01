package manifestpack

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/config"
)

// Manifest records where each vendored set comes from.
//
// It lives in its own file beside the pack config -- config/<pack>.sets.json --
// rather than as a key inside it. That kept it invisible to the implementation
// this one replaced, whose pack config rejected unknown keys. That
// implementation is gone, so the manifest could now be folded into the pack
// config; it has not been, and the file is still where it is read from.
type Manifest struct {
	// Pack is the composer name, recorded so a manifest cannot be pointed at
	// the wrong pack by being copied.
	Pack string `json:"pack"`

	// Sets maps a vendored set directory to its upstream.
	Sets map[string]SetSource `json:"sets"`
}

// Variant is one upstream directory inside a flattened set, with the affix
// that distinguishes its icons once every variant shares a directory.
type Variant struct {
	// Path is the directory inside the extracted package.
	Path string `json:"path"`

	// Prefix and Suffix mark this variant's filenames. A variant carrying
	// neither is the unmarked one, which is how teeny-icons spells `solid`.
	Prefix string `json:"prefix,omitempty"`
	Suffix string `json:"suffix,omitempty"`

	// RootFill and RootFillPosition give this variant's icons a root fill
	// (see SetSource.RootFill), for a set whose variants differ: teeny-icons'
	// solid icons carry fill="currentColor" in the pack, its outline ones do
	// not.
	RootFill         string `json:"root_fill,omitempty"`
	RootFillPosition string `json:"root_fill_position,omitempty"`
}

// SetSource is one set's upstream.
type SetSource struct {
	// Package is the npm package the icons come from.
	Package string `json:"package"`

	// Version pins the release. Empty means the registry's `latest`, which is
	// what a refresh normally wants; a pin is for a set whose upstream has
	// changed format and whose migration has not been taken yet.
	Version string `json:"version,omitempty"`

	// Path is the directory inside the extracted package holding the SVGs.
	// Mutually exclusive with Variants.
	Path string `json:"path,omitempty"`

	// Variants merges several upstream directories into one flat set, which
	// is what a pack does when it vendors a multi-variant upstream under one
	// directory and distinguishes the variants by an affix on the filename.
	//
	// A single Path cannot express that, and the failure is not a partial
	// refresh but a destructive one: the sink wipes the set first, so
	// pointing Path at heroicons' 24/solid would refresh a quarter of the
	// icons and delete the other three quarters. Three sets in this pack are
	// this shape -- heroicons, google-material-design-icons and teeny-icons.
	Variants []Variant `json:"variants,omitempty"`

	// Separator normalises the character upstream puts between words when the
	// pack spells them differently. Only google-material-design-icons needs
	// it: upstream ships `18_up_rating` against the pack's `18-up-rating`.
	Separator string `json:"separator,omitempty"`

	// RootFill adds fill="<value>" to each icon's root <svg> that has no fill
	// of its own. The pack adds fill="currentColor" to many sets so an icon
	// takes the text colour; upstream ships them without it, so a refresh
	// would otherwise strip it and render them black. "currentColor" and
	// "none" are accepted; "none" is for a stroke set such as ikonate, whose
	// upstream leaves fill and stroke to a stylesheet. RootFillPosition is
	// where it goes among the root's attributes, "first" or "last" (the
	// default), matching how the pack already writes the set, so an
	// unchanged icon refreshes byte for byte.
	RootFill         string `json:"root_fill,omitempty"`
	RootFillPosition string `json:"root_fill_position,omitempty"`

	// RootStroke adds stroke="<value>" to each icon's root <svg> that has no
	// stroke of its own, after any root_fill and in the same position. Only
	// "currentColor" is accepted. ikonate draws with strokes it expects a
	// stylesheet to colour; without this its icons render invisible.
	RootStroke string `json:"root_stroke,omitempty"`

	// Recolor lists hard-coded colours ("#555", "black") that become
	// currentColor wherever an icon uses them as a fill or a stroke: in
	// fill and stroke attributes, and in fill and stroke declarations of a
	// style attribute or a <style> element. The pack made these sets take the
	// text colour when it vendored them; upstream ships grey or black. A
	// colour not listed (a white highlight, a brand colour) is left alone.
	Recolor []string `json:"recolor,omitempty"`

	// Slugify renames upstream files to slugs (lowercase, words joined by
	// hyphens), for a set whose upstream ships names with spaces:
	// zondicons' "bookmark copy 2.svg" is the pack's "bookmark-copy-2.svg".
	Slugify bool `json:"slugify,omitempty"`

	// Confidence is how the entry was established, carried over from the audit
	// so a reader can tell a measured entry from an asserted one. An entry
	// written by hand and never verified should say so.
	Confidence Confidence `json:"confidence,omitempty"`

	// Note carries anything a human needs to know before trusting it.
	Note string `json:"note,omitempty"`

	// LicenceMissing records, with the evidence, that this set's npm package
	// ships no licence file at its root. A refresh fails on such a set unless
	// this says why, because icons whose licence text cannot be found are the
	// defect the licence-text sink exists to end. Recording it here keeps the
	// gap visible in the manifest instead of hidden in a skipped stage, and
	// lets the other sets refresh while it is resolved by hand.
	LicenceMissing string `json:"licence_missing,omitempty"`

	// DropRetired lets a refresh remove the icons the pack ships that this
	// set's release no longer has. Off, the default, they stay, recorded in
	// the pack's retained.json with the release that dropped them, so no
	// refresh removes an icon as a side effect (owner, 2026-12-01).
	DropRetired bool `json:"drop_retired,omitempty"`

	// KeepDuplicates leaves byte-identical icons in one directory of this set
	// as separate files. Off, the default, a refresh merges them: the shortest
	// name is kept and the others become aliases in the pack's aliases.json
	// (owner's rule for icon-sets-bundled, 2026-10-26, made every refresh's
	// default on 2026-12-01).
	KeepDuplicates bool `json:"keep_duplicates,omitempty"`
}

// ManifestPath is the conventional location beside a pack config: the
// private config directory's copy when it has one, else configDir's. A pack
// name that would leave the directory is refused (see config.ResolveFile).
func ManifestPath(configDir, packName string) (string, error) {
	return config.ResolveFile(configDir, packName+".sets.json")
}

// LoadManifest reads the manifest for a pack.
func LoadManifest(configDir, packName string) (*Manifest, error) {
	path, err := ManifestPath(configDir, packName)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("missing set manifest: %s -- run `icon-sets-sync manifest-pack audit --json` to build one", path)
		}
		return nil, err
	}
	return ParseManifestBytes(path, data)
}

// ParseManifestBytes validates and decodes a set manifest as if read from
// path. LoadManifest reads the file and calls it; an editor calls it on the
// bytes it is about to save.
func ParseManifestBytes(path string, data []byte) (*Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(m.Sets) == 0 {
		return nil, fmt.Errorf("%s declares no sets", path)
	}

	for name, src := range m.Sets {
		if src.Package == "" {
			return nil, fmt.Errorf("%s: set %q has no package", path, name)
		}
		// Exactly one form. Both would leave it ambiguous which the refresh
		// honours, and neither leaves it pointed at the package root, which
		// for most upstreams is a README and a licence rather than icons.
		if (src.Path == "") == (len(src.Variants) == 0) {
			return nil, fmt.Errorf(
				"%s: set %q must declare either `path` or `variants`, not both and not neither",
				path, name)
		}
		for i, v := range src.Variants {
			if v.Path == "" {
				return nil, fmt.Errorf("%s: set %q variant %d has no path", path, name, i)
			}
			if err := checkRootFill(v.RootFill, v.RootFillPosition); err != nil {
				return nil, fmt.Errorf("%s: set %q variant %d: %w", path, name, i, err)
			}
			if v.RootFill != "" && src.RootFill != "" {
				return nil, fmt.Errorf("%s: set %q sets root_fill on the set and on variant %d; use one", path, name, i)
			}
		}
		if err := checkRootFill(src.RootFill, src.RootFillPosition); err != nil {
			return nil, fmt.Errorf("%s: set %q: %w", path, name, err)
		}
		if src.RootStroke != "" && src.RootStroke != "currentColor" {
			return nil, fmt.Errorf("%s: set %q: root_stroke %q: only \"currentColor\" is supported", path, name, src.RootStroke)
		}
		for _, c := range src.Recolor {
			if !recolorable.MatchString(c) || c == "none" || c == "currentColor" || c == "transparent" {
				return nil, fmt.Errorf("%s: set %q: recolor %q: want a hex colour, a colour name or rgb(...)", path, name, c)
			}
		}
	}
	return &m, nil
}

// recolorable is what a recolor entry may name: a hex colour, a colour name
// or rgb(...). Not "none" or "currentColor", which are not colours to replace.
var recolorable = regexp.MustCompile(`^(#[0-9A-Fa-f]{3,8}|[a-z]+|rgb\([0-9 ,.%]+\))$`)

// checkRootFill refuses a root fill other than currentColor or none, a
// position other than first or last, and a position with no fill to place.
func checkRootFill(fill, position string) error {
	if fill != "" && fill != "currentColor" && fill != "none" {
		return fmt.Errorf("root_fill %q: only \"currentColor\" or \"none\" is supported", fill)
	}
	switch position {
	case "", "first", "last":
	default:
		return fmt.Errorf("root_fill_position %q: want \"first\" or \"last\"", position)
	}
	if position != "" && fill == "" {
		return fmt.Errorf("root_fill_position %q without a root_fill", position)
	}
	return nil
}

// Save writes a manifest, sorted and indented so a diff shows only what moved.
func (m *Manifest) Save(path string) error {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// SetNames returns the sets in a stable order.
func (m *Manifest) SetNames() []string {
	names := make([]string, 0, len(m.Sets))
	for name := range m.Sets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ManifestFromResolutions builds a manifest from an audit run.
//
// Only entries the audit actually established are included. A `partial` or
// `none` result is left out rather than written with a warning: a manifest is
// the input to something that overwrites a set directory, and an entry that is
// present but wrong replaces a set's icons with another project's. Absent means
// "not refreshed yet", which is safe; present-but-wrong is not.
func ManifestFromResolutions(pack string, rs []Resolution) *Manifest {
	m := &Manifest{Pack: pack, Sets: map[string]SetSource{}}

	for _, r := range rs {
		switch r.Confidence {
		case ConfidenceExact, ConfidenceStrong, ConfidencePackage:
		default:
			continue
		}
		m.Sets[r.Set] = SetSource{
			Package:    r.Package,
			Path:       r.Path,
			Confidence: r.Confidence,
			Note:       r.Note,
		}
	}
	return m
}

// Unresolved returns the sets present in the pack but absent from the manifest.
//
// A refresh reports these rather than skipping them silently: an aggregator
// pack that quietly stops refreshing a third of itself is the failure this
// whole exercise exists to avoid.
func (m *Manifest) Unresolved(sets []string) []string {
	var missing []string
	for _, s := range sets {
		if _, ok := m.Sets[s]; !ok {
			missing = append(missing, s)
		}
	}
	sort.Strings(missing)
	return missing
}
