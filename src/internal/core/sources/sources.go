// Package sources fetches upstream artefacts into the pipeline's working
// directory and records where they landed.
package sources

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/httpx"
	"github.com/ichava/icon-sets-sync/src/internal/core/pathguard"
	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// Downloader is the HTTP surface the sources need.
type Downloader interface {
	Download(ctx context.Context, url, dest string, force bool) (string, error)
}

// NpmTarball fetches a package's npm tarball and extracts it.
//
// It fetches straight from registry.npmjs.org, checking the tarball against
// the sha512 integrity the registry publishes, so a sync needs no Node.js.
// npm pack is the fallback, found by FindNpm, for a registry that answers
// something unexpected.
type NpmTarball struct {
	pipeline.SourceKind

	Package string
	Version string
	// Via is "" (the registry, then npm), "registry" or "npm".
	Via  string
	HTTP *httpx.Client
	Log  *slog.Logger
}

func (NpmTarball) Name() string { return "NpmTarball" }

func (s NpmTarball) Execute(ctx *pipeline.Context) error {
	if s.Package == "" {
		return fmt.Errorf("NpmTarball: package is required")
	}
	if s.Version == "" {
		return fmt.Errorf("NpmTarball: version is required")
	}

	log := s.Log
	if log == nil {
		log = ctx.Logger()
	}

	workDir := filepath.Join(ctx.WorkingDir, "npm")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	spec := s.Package + "@" + s.Version

	var archive, version string
	var regErr error
	if s.Via != "npm" {
		client := s.HTTP
		if client == nil {
			client = httpx.New()
		}
		log.Info("npm registry", "spec", spec, "registry", NpmRegistry)
		archive, version, regErr = fetchFromRegistry(ctx.Context(), client, s.Package, s.Version, workDir)
		if regErr != nil {
			if cerr := ctx.Context().Err(); cerr != nil {
				return fmt.Errorf("fetching %s: %w", spec, cerr)
			}
			if s.Via == "registry" {
				return regErr
			}
			log.Warn("npm registry fetch failed; trying npm pack", "spec", spec, "error", regErr)
		}
	}
	if archive == "" {
		var err error
		archive, version, err = s.npmPack(ctx, workDir, spec, log)
		if err != nil {
			if regErr != nil {
				return fmt.Errorf("%w (the registry fetch before it failed too: %v)", err, regErr)
			}
			return err
		}
	}

	target := filepath.Join(workDir, "extracted")
	if err := ExtractTarGz(archive, target); err != nil {
		return err
	}

	// Every npm tarball wraps its contents in package/.
	pkgDir := filepath.Join(target, "package")
	if info, err := os.Stat(pkgDir); err != nil || !info.IsDir() {
		return fmt.Errorf("npm tarball %s has no package/ directory", filepath.Base(archive))
	}

	ctx.SetFetchedPath(pkgDir)
	// Record what was resolved, not what was asked for. A set tracking
	// "latest" would otherwise stamp the literal string "latest" as its
	// version, which is not a version and compares as one.
	ctx.SetFetchedVersion(version)
	return nil
}

// npmPack runs `npm pack` into workDir and returns the tarball and the
// version npm resolved.
func (s NpmTarball) npmPack(ctx *pipeline.Context, workDir, spec string, log *slog.Logger) (string, string, error) {
	found, err := FindNpm()
	if err != nil {
		return "", "", err
	}
	log.Info("npm pack", "spec", spec, "npm", found.Found)

	cmd := exec.CommandContext(ctx.Context(), found.Found, NpmPackArgs(spec)...)
	cmd.Dir = workDir
	out, err := cmd.Output()
	if err != nil {
		if cerr := ctx.Context().Err(); cerr != nil {
			return "", "", fmt.Errorf("npm pack %s: %w", spec, cerr)
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return "", "", fmt.Errorf("npm pack failed (%s): %s", found.Found, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", "", fmt.Errorf("npm pack failed (%s): %w", found.Found, err)
	}

	// npm prints the tarball name on stdout; --silent suppresses everything
	// else, but take the last non-empty line rather than the whole output in
	// case a warning still slips through.
	tarball := ""
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			tarball = line
		}
	}
	if tarball == "" {
		return "", "", fmt.Errorf("npm pack printed no tarball name for %s", spec)
	}
	archive, err := pathguard.Join(workDir, tarball)
	if err != nil {
		return "", "", fmt.Errorf("npm pack printed %q: %w", tarball, err)
	}
	return archive, resolvedVersion(tarball, s.Package, s.Version), nil
}

// resolvedVersion reads the version out of the filename npm produced.
//
// `npm pack` names the file <name>-<version>.tgz with the scope stripped and
// its slash replaced by a dash. Falls back to the requested version, which is
// right whenever that was already concrete.
func resolvedVersion(tarball, pkg, requested string) string {
	base := strings.TrimSuffix(tarball, ".tgz")

	name := pkg
	if i := strings.Index(name, "/"); i >= 0 {
		name = strings.TrimPrefix(name[:i], "@") + "-" + name[i+1:]
	}
	if v := strings.TrimPrefix(base, name+"-"); v != base && v != "" {
		return v
	}
	return requested
}

// GithubArchive downloads a tagged archive and extracts it.
type GithubArchive struct {
	pipeline.SourceKind

	// ArchiveURL is a template with {version}. When empty it is built from
	// Owner, Repo and Version -- note the built form hardcodes a `v` prefix,
	// which is why a project tagging without one has to supply the template.
	ArchiveURL string
	Owner      string
	Repo       string
	Version    string

	// MaxDownloadBytes raises the download cap for this archive; zero keeps
	// httpx's default. Only read when HTTP is nil.
	MaxDownloadBytes int64

	HTTP Downloader
	Log  *slog.Logger
}

func (GithubArchive) Name() string { return "GithubArchive" }

// URL is the archive this source downloads, with {version} filled in.
func (s GithubArchive) URL() string {
	template := s.ArchiveURL
	if template == "" {
		template = fmt.Sprintf("https://github.com/%s/%s/archive/refs/tags/v{version}.zip", s.Owner, s.Repo)
	}
	return strings.ReplaceAll(template, "{version}", s.Version)
}

func (s GithubArchive) Execute(ctx *pipeline.Context) error {
	if s.ArchiveURL == "" && (s.Owner == "" || s.Repo == "" || s.Version == "") {
		return fmt.Errorf("GithubArchive: needs archive_url, or all of owner, repo and version")
	}
	if s.Version == "" {
		return fmt.Errorf("GithubArchive: version is required")
	}

	log := s.Log
	if log == nil {
		log = ctx.Logger()
	}
	client := s.HTTP
	if client == nil {
		c := httpx.New()
		if s.MaxDownloadBytes > 0 {
			c.MaxDownloadBytes = s.MaxDownloadBytes
		}
		client = c
	}

	url := s.URL()

	workDir := filepath.Join(ctx.WorkingDir, "gh-archive")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	archive := filepath.Join(workDir, "src.archive")

	log.Info("downloading", "url", url)
	if _, err := client.Download(ctx.Context(), url, archive, false); err != nil {
		return err
	}

	target := filepath.Join(workDir, "extracted")
	if err := ExtractZip(archive, target); err != nil {
		// GitHub serves .zip for the tags URL, but a project can point
		// archive_url at a tarball instead.
		if tarErr := ExtractTarGz(archive, target); tarErr != nil {
			return fmt.Errorf("%s is neither a zip (%v) nor a gzipped tar (%v)", url, err, tarErr)
		}
	}
	_ = os.Remove(archive)

	root, err := singleExtractedRoot(target)
	if err != nil {
		return err
	}

	ctx.SetFetchedPath(root)
	ctx.SetFetchedVersion(s.Version)
	ctx.SetString(pipeline.KeyFetchedSource,
		fmt.Sprintf("github-archive:%s/%s@v%s", s.Owner, s.Repo, s.Version))
	return nil
}

// singleExtractedRoot returns the one directory an archive unpacked into.
//
// A GitHub archive wraps everything in <repo>-<tag>/, and the name embeds the
// tag, so it cannot be predicted from the config alone. More than one root
// means the archive is not the shape this expects and guessing would pick the
// wrong tree.
func singleExtractedRoot(target string) (string, error) {
	entries, err := os.ReadDir(target)
	if err != nil {
		return "", err
	}

	var dirs []string
	for _, e := range entries {
		// __MACOSX is resource-fork noise a zip made on macOS carries.
		if e.IsDir() && e.Name() != "__MACOSX" {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) != 1 {
		return "", fmt.Errorf("expected exactly one extracted root under %s, got %v", target, dirs)
	}
	return filepath.Join(target, dirs[0]), nil
}

// UnicodeCldr downloads the emoji taxonomy the categoriser needs.
type UnicodeCldr struct {
	pipeline.SourceKind

	// UnicodeVersion is the emoji release, e.g. "16.0".
	//
	// The default has bitten this project: it ran ahead of what Unicode had
	// published, every fetch 404'd, and the pack shipped a tagged release with
	// zero SVGs. Set it to a version that exists.
	UnicodeVersion string

	HTTP Downloader
	Log  *slog.Logger
}

func (UnicodeCldr) Name() string { return "UnicodeCldr" }

// URL is the emoji-test.txt this source downloads.
//
// Unicode stopped publishing new emoji releases under /Public/emoji/<version>/
// after 16.0 (17.0 answers 404 there); from 17.0 the file lives under the full
// version, /Public/17.0.0/emoji/. Releases up to 16.0 keep their old URL, so
// nothing already fetched changes.
func (s UnicodeCldr) URL() string {
	if major, _, ok := strings.Cut(s.UnicodeVersion, "."); ok {
		if n, err := strconv.Atoi(major); err == nil && n >= 17 {
			return fmt.Sprintf("https://unicode.org/Public/%s.0/emoji/emoji-test.txt", s.UnicodeVersion)
		}
	}
	return fmt.Sprintf("https://unicode.org/Public/emoji/%s/emoji-test.txt", s.UnicodeVersion)
}

func (s UnicodeCldr) Execute(ctx *pipeline.Context) error {
	version := s.UnicodeVersion
	if version == "" {
		return fmt.Errorf("UnicodeCldr: unicode_version is required")
	}

	client := s.HTTP
	if client == nil {
		client = httpx.New()
	}
	log := s.Log
	if log == nil {
		log = ctx.Logger()
	}

	url := s.URL()
	dest := filepath.Join(ctx.WorkingDir, fmt.Sprintf("emoji-test-%s.txt", version))

	log.Info("downloading emoji taxonomy", "url", url)
	if _, err := client.Download(ctx.Context(), url, dest, false); err != nil {
		return err
	}

	text, err := os.ReadFile(dest)
	if err != nil {
		return err
	}

	// Deliberately does not set fetched_path: this is a taxonomy, not assets.
	// The asset source runs alongside it and owns that key.
	ctx.SetString(pipeline.KeyCLDRPath, dest)
	ctx.SetString(pipeline.KeyCLDRText, string(text))
	ctx.SetString(pipeline.KeyCLDRVersion, version)
	return nil
}

// Compound runs two sources in order.
//
// A pipeline takes exactly one source, and the emoji recipe needs both an
// asset fetch and the CLDR taxonomy. The taxonomy runs first so the asset
// source owns fetched_path -- reverse them and the categoriser is handed the
// taxonomy file as its tree.
type Compound struct {
	pipeline.SourceKind
	First, Second pipeline.Source
}

func (c Compound) Name() string {
	return fmt.Sprintf("Compound(%s,%s)", c.First.Name(), c.Second.Name())
}

func (c Compound) Execute(ctx *pipeline.Context) error {
	if err := c.First.Execute(ctx); err != nil {
		return err
	}
	return c.Second.Execute(ctx)
}

// Static satisfies the pipeline's "must have a source" rule for a commit-only
// pipeline, which has nothing to fetch but still has a version to record.
//
// It replaces Python's _NoOpSource, and the difference is a bug fix rather
// than a rename. Each pipeline gets its own context, so nothing the emoji
// recipe's three asset pipelines set reaches its trailing commit pipeline.
// With a source that set nothing, VersionStamp found no fetched_version,
// logged "skipping" and did nothing -- so icon-sets-twemoji was never stamped at
// all, and its sync could not converge. That is precisely the V49 failure the
// vendored-version design exists to prevent, still live in the one recipe that
// composes several pipelines.
type Static struct {
	pipeline.SourceKind
	Version string
}

func (Static) Name() string { return "StaticSource" }

func (s Static) Execute(ctx *pipeline.Context) error {
	if s.Version != "" {
		ctx.SetFetchedVersion(s.Version)
	}
	return nil
}

// --- archive extraction ---

// ExtractLimits bounds what one archive may expand to (S6).
//
// Zip-slip is stopped by pathguard.Join; a decompression bomb is a different attack
// and it is the size of the output that matters, not of the archive: gzip and
// deflate both reach about 1000:1, so a few hundred KiB can ask for hundreds of
// GiB. The inputs are pinned upstreams, so this needs a compromised one.
type ExtractLimits struct {
	// MaxMemberBytes caps one file.
	MaxMemberBytes int64
	// MaxTotalBytes caps everything written from one archive.
	MaxTotalBytes int64
	// MaxEntries caps members of any type, directories included.
	MaxEntries int
}

// DefaultExtractLimits sit well above the largest real upstream (tens of
// thousands of files, a few hundred MiB) and well below a bomb.
var DefaultExtractLimits = ExtractLimits{
	MaxMemberBytes: 256 << 20,
	MaxTotalBytes:  2 << 30,
	MaxEntries:     200_000,
}

// NpmPackArgs is the argument list for every `npm pack` this tool runs.
//
// --ignore-scripts is the point (S7). A registry spec does not run lifecycle
// scripts, but a git or local spec runs `prepare`, and the spec comes from repo
// config or the token-authenticated local web UI. Both call sites share this so
// neither can lose the flag.
func NpmPackArgs(spec string) []string {
	return []string{"pack", spec, "--silent", "--ignore-scripts"}
}

// extractBudget tracks what one extraction has written.
type extractBudget struct {
	limits  ExtractLimits
	entries int
	total   int64
}

func (b *extractBudget) entry(name string) error {
	b.entries++
	if b.limits.MaxEntries > 0 && b.entries > b.limits.MaxEntries {
		return fmt.Errorf("archive has more than %d entries (at %q)", b.limits.MaxEntries, name)
	}
	return nil
}

// room is how many more bytes the next member may be, and which limit that is.
func (b *extractBudget) room() (n int64, member bool) {
	n, member = b.limits.MaxMemberBytes, true
	if b.limits.MaxMemberBytes <= 0 {
		n = 1<<63 - 1
	}
	if b.limits.MaxTotalBytes > 0 {
		if left := b.limits.MaxTotalBytes - b.total; left < n {
			n, member = left, false
		}
	}
	return n, member
}

// ExtractTarGz unpacks a gzipped tar, refusing any entry that escapes dest.
func ExtractTarGz(archive, dest string) error {
	return extractTarGz(archive, dest, DefaultExtractLimits)
}

func extractTarGz(archive, dest string, limits ExtractLimits) error {
	budget := &extractBudget{limits: limits}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		if err := budget.entry(hdr.Name); err != nil {
			return err
		}
		path, err := pathguard.Join(dest, hdr.Name)
		if err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeMember(path, tr, os.FileMode(hdr.Mode), budget); err != nil {
				return err
			}
			// Symlinks and every other type are skipped: an icon pack has no
			// legitimate use for one, and following it is how an extraction
			// writes outside its destination.
		}
	}
}

// ExtractZip unpacks a zip, refusing any entry that escapes dest.
func ExtractZip(archive, dest string) error {
	return extractZip(archive, dest, DefaultExtractLimits)
}

func extractZip(archive, dest string, limits ExtractLimits) error {
	budget := &extractBudget{limits: limits}
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()

	for _, f := range r.File {
		if err := budget.entry(f.Name); err != nil {
			return err
		}
		path, err := pathguard.Join(dest, f.Name)
		if err != nil {
			return err
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = writeMember(path, rc, f.Mode(), budget)
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// writeMember copies one archive member, stopping at the budget.
//
// The cap is enforced on the bytes actually read, never on a size the header
// declares: a zip header can claim any size, and a bomb is exactly the member
// whose header lies. The member is read one byte past its room so that
// reaching the limit exactly is allowed and exceeding it is not.
func writeMember(path string, src io.Reader, mode os.FileMode, budget *extractBudget) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}

	room, member := budget.room()
	if room < 0 {
		room = 0
	}
	n, err := io.Copy(out, io.LimitReader(src, room+1))
	budget.total += n
	if err == nil && n > room {
		which := "total"
		if member {
			which = "member"
		}
		err = fmt.Errorf("archive entry %q is over the %s size limit (%d bytes)", filepath.Base(path), which, room)
	}
	if err != nil {
		// Empty what was written through the handle already open, rather than
		// removing by path: the extraction is being abandoned, and a path built
		// from archive entry names should be touched only where it must be.
		_ = out.Truncate(0)
		_ = out.Close()
		return err
	}
	return out.Close()
}
