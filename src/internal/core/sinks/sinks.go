// Package sinks writes the in-flight tree to its destination.
//
// Order matters and is set by the recipes: Filesystem, then VersionStamp, then
// GitBranch. Stamping after the commit would record a version that never
// shipped, and stamping into this repository rather than the pack repo is what
// made the sync non-convergent before (V49) -- the bump went into the runner's
// throwaway checkout and every run saw the same stale value.
package sinks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/ichava/icon-sets-sync/src/internal/core/text"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ichava/icon-sets-sync/src/internal/core/config"
	"github.com/ichava/icon-sets-sync/src/internal/core/gitx"
	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

// Filesystem copies the refreshed SVGs into the pack repo.
type Filesystem struct {
	pipeline.SinkKind

	// Root is the destination, with {pack_root} and {version} interpolated.
	Root string

	// Incremental keeps what is already there. Off by default, which means
	// the destination is wiped first -- that is what removes an icon upstream
	// has deleted. An incremental sink would leave it in the pack forever.
	Incremental bool

	// MinRetention refuses to replace a populated destination with
	// substantially fewer files, as a fraction of what is already there.
	// Zero disables the check.
	//
	// Because the wipe is the point, it is also the hazard. Observed while
	// building the aggregator refresh: iconoir's upstream reorganised into
	// per-weight directories, so a refresh matching one of them would have
	// replaced 1,671 committed icons with 1,383 -- deleting 288 without
	// anything failing. A pack losing a sixth of a set to an upstream
	// reshuffle should stop the run and ask, not proceed quietly on a Monday
	// morning cron.
	MinRetention float64

	// RefuseRemovals fails the sink, before the wipe, when any icon the
	// destination ships today is absent from the incoming tree. MinRetention
	// only catches a large shrink by count; this catches one icon, and a swap
	// of one for another that leaves the count unchanged. Off by default.
	RefuseRemovals bool

	// Force lets RefuseRemovals through, for an upstream that really did retire
	// icons. The removals are logged either way.
	Force bool

	Log *slog.Logger
}

func (Filesystem) Name() string { return "Filesystem" }

func (s Filesystem) Execute(ctx *pipeline.Context) error {
	source, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("Filesystem sink: fetched_path not set; needs a source upstream")
	}

	version, _ := ctx.FetchedVersion()
	target := config.Interpolate(s.Root, map[string]string{
		"version":   version,
		"pack_root": ctx.ConfigString(pipeline.ConfigPackRoot),
	})
	target, err := filepath.Abs(target)
	if err != nil {
		return err
	}

	log := s.Log
	if log == nil {
		log = ctx.Logger()
	}

	// Hashed before the wipe, so the diff is what this refresh changes, and a
	// dry run, which still runs this sink, reports it too.
	before, err := hashSVGs(target)
	if err != nil {
		return err
	}

	if !s.Incremental {
		if _, err := os.Stat(target); err == nil {
			err := s.guardRetention(source, target, log)
			if err == nil {
				err = s.guardRemovals(source, target, before, log)
			}
			if err != nil {
				var review *ReviewError
				if !ctx.DryRun() || !errors.As(err, &review) {
					return err
				}
				// A dry run reports, it does not fail: it records every icon a
				// real run would refuse, and the run reads "needs review".
				ctx.Metric("review", review.metric())
				log.Warn("filesystem: a real run would stop for review", "target", target,
					"renamed", review.Renamed(), "removed", review.Removed(), "reason", review.Reason)
			}
		}
	}

	if ctx.DryRun() {
		// Report the diff a real run would make and write nothing: the
		// fetched tree already sits in the pipeline's temporary working
		// directory, and that is the only place a dry run may write. The
		// guards above still run, and what they would refuse is recorded
		// as a review rather than failing the dry run.
		return s.reportDryRun(ctx, source, target, before, log)
	}

	if !s.Incremental {
		if _, err := os.Stat(target); err == nil {
			log.Info("filesystem: wiping", "target", target)
			if err := os.RemoveAll(target); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}

	var files []string
	err = filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(path), ".svg") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(files)

	copied := 0
	for _, src := range files {
		rel, err := filepath.Rel(source, src)
		if err != nil {
			return err
		}
		dest := filepath.Join(target, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := copyFile(src, dest); err != nil {
			return err
		}
		copied++
	}

	after, err := hashSVGs(source)
	if err != nil {
		return err
	}
	d := diffTrees(before, after, !s.Incremental)

	ctx.Metric("filesystem", map[string]any{
		"copied": copied, "target": target,
		"added": len(d.added), "removed": len(d.removed), "changed": len(d.changed),
		"added_names": capNames(d.added), "removed_names": capNames(d.removed), "changed_names": capNames(d.changed),
	})
	ctx.SetString(pipeline.KeyFilesystemTgt, target)
	log.Info("filesystem", "copied", copied, "target", target)
	return nil
}

// reportDryRun records the same metric a real run does, with copied 0 and
// would_write the number of SVGs a real run would copy.
func (s Filesystem) reportDryRun(ctx *pipeline.Context, source, target string, before map[string][32]byte, log *slog.Logger) error {
	after, err := hashSVGs(source)
	if err != nil {
		return err
	}
	d := diffTrees(before, after, !s.Incremental)
	ctx.Metric("filesystem", map[string]any{
		"copied": 0, "would_write": len(after), "dry_run": true, "target": target,
		"added": len(d.added), "removed": len(d.removed), "changed": len(d.changed),
		"added_names": capNames(d.added), "removed_names": capNames(d.removed), "changed_names": capNames(d.changed),
	})
	ctx.SetString(pipeline.KeyFilesystemTgt, target)
	log.Info("filesystem: dry run, pack left untouched", "would_write", len(after), "target", target,
		"added", len(d.added), "removed", len(d.removed), "changed", len(d.changed))
	return nil
}

// guardRetention refuses a wipe that would shrink the destination too far.
//
// Counted before anything is removed, so a refusal leaves the pack exactly as
// it was.
func (s Filesystem) guardRetention(source, target string, log *slog.Logger) error {
	if s.MinRetention <= 0 {
		return nil
	}

	existing, err := countSVGs(target)
	if err != nil || existing == 0 {
		return nil //nolint:nilerr // nothing to protect
	}
	incoming, err := countSVGs(source)
	if err != nil {
		return err
	}

	ratio := float64(incoming) / float64(existing)
	if ratio >= s.MinRetention {
		if incoming < existing {
			// A small shrink is ordinary -- upstreams retire icons -- but it
			// is worth saying out loud, because nothing else in the run will.
			log.Warn("filesystem: destination shrinks",
				"target", target, "from", existing, "to", incoming)
		}
		return nil
	}

	return &ReviewError{Target: target, Reason: fmt.Sprintf(
		"refusing to replace %d icons in %s with %d (%.0f%% of what is there, floor is %.0f%%): "+
			"upstream has probably reorganised, so check the manifest path before letting this through",
		existing, target, incoming, ratio*100, s.MinRetention*100)}
}

// guardRemovals refuses a wipe that would delete a shipped icon. Compared by
// path relative to the root, which is how a pack addresses an icon; an icon
// whose bytes reappear at another path is reported as renamed to it.
func (s Filesystem) guardRemovals(source, target string, before map[string][32]byte, log *slog.Logger) error {
	if !s.RefuseRemovals {
		return nil
	}
	incoming, err := hashSVGs(source)
	if err != nil {
		return err
	}
	gone := removals(before, incoming)
	if len(gone) == 0 {
		return nil
	}
	review := &ReviewError{Target: target, Removals: gone}
	if s.Force {
		log.Warn("filesystem: removing shipped icons because the run is forced",
			"target", target, "renamed", review.Renamed(), "removed", review.Removed())
		return nil
	}
	return review
}

func countSVGs(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(path), ".svg") {
			n++
		}
		return nil
	})
	return n, err
}

// copyFile copies contents and mode. Only .svg files reach it -- anything else
// in the upstream tree is deliberately not carried into the pack.
func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	info, err := in.Stat()
	if err != nil {
		return err
	}

	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// VersionStamp records the fetched version in the pack repo's own config.
//
// Into the pack repo, never back into this one. The GitBranch sink commits it
// alongside the assets, so the version and the SVGs it describes move in one
// commit and the next run compares against what actually shipped.
type VersionStamp struct {
	pipeline.SinkKind

	Pack *config.PackConfig
	Log  *slog.Logger
}

func (VersionStamp) Name() string { return "VersionStamp" }

func (s VersionStamp) Execute(ctx *pipeline.Context) error {
	log := s.Log
	if log == nil {
		log = ctx.Logger()
	}

	version, ok := ctx.FetchedVersion()
	if !ok || version == "" {
		ctx.Metric("version_stamp", map[string]any{"status": "no-version"})
		return nil
	}

	previous := config.ReadVendoredVersion(s.Pack)
	path, err := config.WriteVendoredVersion(s.Pack, version)
	if err != nil {
		return err
	}
	if previous != "" && previous != version {
		// Version keys move on their own; prose that names the old version
		// (a description, ATTRIBUTION.md, docs) needs a person.
		stale, err := config.StaleVersionMentions(s.Pack, previous)
		if err != nil {
			log.Warn("version-stamp: could not check prose for the old version", "pack", s.Pack.Pack, "err", err)
		} else if len(stale) > 0 {
			log.Warn("version-stamp: prose still names the old version; update it by hand",
				"pack", s.Pack.Pack, "old", previous, "new", version, "files", stale)
			ctx.Metric("version_stamp_stale_prose", map[string]any{"old": previous, "files": stale})
		}
	}
	if path == "" {
		// Not a failure: a pack with no version file simply has nothing to
		// stamp, and the sync will re-detect the same version next run.
		log.Warn("version-stamp: pack ships no version file, so the sync will re-detect",
			"pack", s.Pack.Pack, "file", s.Pack.VersionFile, "version", version)
		ctx.Metric("version_stamp", map[string]any{"status": "no-file"})
		return nil
	}

	ctx.Metric("version_stamp", map[string]any{
		"status": "stamped", "version": version, "file": path,
	})
	log.Info("version-stamp", "pack", s.Pack.Pack, "version", version, "file", path)
	return nil
}

// GitBranch commits the refreshed pack and opens a pull request.
type GitBranch struct {
	pipeline.SinkKind

	RepoRoot      string
	Branch        string
	CommitSubject string
	CommitBody    string
	Base          string
	OpenPR        bool

	// Verify is a shell command run in the pack, on the sync's commit, before
	// anything is pushed: the pack's own tests. When it fails nothing is
	// pushed and no pull request opens (icon-sets-bundled#136 opened red, four
	// of the pack's tests broken by the refresh it carried). It must leave the
	// pack's tracked files as it found them. Empty skips it.
	Verify string

	Git *gitx.Git
	Log *slog.Logger
}

func (GitBranch) Name() string { return "GitBranch" }

// Defaults matching the Python templates.
const (
	DefaultBranch        = "chore/sync-upstream-{version}"
	DefaultCommitSubject = "chore(upstream): bump {pack} to v{new}"
	DefaultCommitBody    = "Automated sync from upstream {pack} {old} -> {new}.\n\n" +
		"Generated by ichava/icon-sets-sync. See docs/maintainer-sync.md in that repository."
)

func (s GitBranch) Execute(ctx *pipeline.Context) error {
	log := s.Log
	if log == nil {
		log = ctx.Logger()
	}
	g := s.Git
	if g == nil {
		g = gitx.New()
	}

	version, _ := ctx.FetchedVersion()
	pack := ctx.ConfigString(pipeline.ConfigPack)
	if pack == "" {
		pack = ctx.PipelineName
	}
	old := ctx.ConfigString(pipeline.ConfigOldVersion)
	if old == "" {
		old = "unknown"
	}

	bindings := map[string]string{
		"version":   version,
		"pack_root": ctx.ConfigString(pipeline.ConfigPackRoot),
		"pack":      pack,
		"old":       old,
		"new":       version,
	}

	repo, err := filepath.Abs(config.Interpolate(s.RepoRoot, bindings))
	if err != nil {
		return err
	}

	runCtx := ctx.Context()

	dirty, err := g.HasUncommittedChanges(runCtx, repo)
	if err != nil {
		return err
	}
	if !dirty {
		// Nothing changed. Upstream published a version whose assets are
		// byte-identical to what the pack already ships, which happens and is
		// not an error.
		log.Info("git-branch: no diff, skipping", "repo", repo)
		ctx.Metric("git_branch", map[string]any{"status": "no-diff"})
		return nil
	}

	branch := config.Interpolate(text.OrDefault(s.Branch, DefaultBranch), bindings)
	subject := config.Interpolate(text.OrDefault(s.CommitSubject, DefaultCommitSubject), bindings)
	body := config.Interpolate(text.OrDefault(s.CommitBody, DefaultCommitBody), bindings)

	// Fetch the tracking ref before pushing. actions/checkout fetches only the
	// default branch, so refs/remotes/origin/<branch> does not exist on a
	// runner -- and --force-with-lease then has nothing to compare and git
	// rejects the push as "stale info". A missing branch upstream is fine, so
	// the error is logged rather than returned.
	if err := g.FetchBranch(runCtx, repo, branch); err != nil {
		log.Debug("git-branch: no existing remote branch to fetch", "branch", branch, "error", err)
	}

	// The branch is stable across runs, so it may already carry commits a
	// person added to the pull request (a test fix, a note). Resetting it to
	// HEAD would drop them, and the push would carry the loss to the pull
	// request. Every commit on it that the sync did not make is replayed on
	// top of the new sync commit instead.
	remoteTip := g.RevParse(runCtx, repo, "refs/remotes/origin/"+branch)
	keep, err := foreignCommits(runCtx, g, repo, syncSubjectPrefix(text.OrDefault(s.CommitSubject, DefaultCommitSubject)),
		remoteTip, g.RevParse(runCtx, repo, "refs/heads/"+branch))
	if err != nil {
		return err
	}

	// Where the checkout started, so a run that stops after switching to the
	// sync branch can put it back: left on the sync branch, the next run sees
	// the pack already at the new version and does nothing.
	startRef, _ := g.CurrentBranch(runCtx, repo)
	if startRef == "HEAD" || startRef == "" {
		startRef = g.RevParse(runCtx, repo, "HEAD")
	}
	restore := func() {
		if startRef == "" {
			return
		}
		if err := g.Checkout(runCtx, repo, startRef); err != nil {
			log.Warn("git-branch: could not return the checkout to where it started", "ref", startRef, "error", err)
		}
	}

	if err := g.CreateBranch(runCtx, repo, branch); err != nil {
		return err
	}
	// The trailer marks the commit as the sync's own, whatever git.author
	// says, so a later run replaces it and keeps everything else.
	sha, err := g.CommitAll(runCtx, repo, subject, withSyncTrailer(body))
	if err != nil {
		return err
	}
	kept := make([]string, 0, len(keep))
	for _, c := range keep {
		if err := g.CherryPick(runCtx, repo, c.SHA); err != nil {
			restore()
			return &KeptCommitError{Branch: branch, Commit: c, Err: err}
		}
		kept = append(kept, c.Short()+" "+c.Subject)
		log.Info("git-branch: kept a commit the sync did not make", "sha", c.Short(), "author", c.Author, "subject", c.Subject)
	}
	if len(keep) > 0 {
		if head := g.RevParse(runCtx, repo, "HEAD"); head != "" {
			sha = head
		}
	}
	// The pack's own tests, on exactly what would be pushed.
	if s.Verify != "" {
		log.Info("git-branch: verifying", "command", s.Verify)
		if out, err := runVerify(runCtx, repo, s.Verify); err != nil {
			restore()
			ctx.Metric("git_branch", map[string]any{"status": "verify-failed", "branch": branch, "sha": sha, "verified": false})
			return &VerifyError{Branch: branch, Command: s.Verify, Output: out, Err: err}
		}
	}

	// The lease names the tip inspected above, so a commit pushed since is
	// never overwritten: the push fails instead.
	if err := g.PushBranchLease(runCtx, repo, branch, remoteTip); err != nil {
		restore()
		return err
	}

	prURL := ""
	if s.OpenPR {
		prURL, err = g.OpenPR(runCtx, repo, branch, subject, body, s.Base)
		if err != nil {
			return err
		}
	}

	ctx.Metric("git_branch", map[string]any{
		"status": "committed", "branch": branch, "sha": sha, "pr_url": prURL, "kept_commits": kept,
		"verified": s.Verify != "",
	})
	ctx.SetString(pipeline.KeyGitBranch, branch)
	ctx.SetString(pipeline.KeyGitSHA, sha)
	if prURL != "" {
		ctx.SetString(pipeline.KeyPRURL, prURL)
	}

	short := sha
	if len(short) > 8 {
		short = short[:8]
	}
	log.Info("git-branch: committed", "sha", short, "branch", branch, "pr", prURL)
	return nil
}

// syncTrailer marks every commit the sync makes (gitx.SyncTrailerKey).
const syncTrailer = gitx.SyncTrailerKey + ": icon-sets-sync"

func withSyncTrailer(body string) string {
	if body == "" {
		return syncTrailer
	}
	return strings.TrimRight(body, "\n") + "\n\n" + syncTrailer
}

// syncSubjectPrefix is the commit subject template up to its first
// placeholder ("chore(upstream): bump " for the default), which a commit the
// sync made before it wrote a trailer starts with.
func syncSubjectPrefix(subject string) string {
	if i := strings.Index(subject, "{"); i >= 0 {
		subject = subject[:i]
	}
	return subject
}

// isSyncCommit reports whether the sync made c. A commit with the trailer
// is the sync's. One without it is the sync's only when it also carries the
// sync's identity and a subject in the sync's form: those were made before
// the trailer existed. Identity alone is not enough, since git.author can be
// set to a person's own name and email.
//
// Deprecated path: the identity-and-subject match exists for commits made
// before 0.1.4 and can go once no open sync branch predates it (earliest
// removal 0.2.0).
func isSyncCommit(c gitx.Commit, ident, subjectPrefix string) bool {
	if c.SyncTrailer != "" {
		return true
	}
	if c.Author != ident {
		return false
	}
	return subjectPrefix == "" || strings.HasPrefix(c.Subject, subjectPrefix)
}

// foreignCommits lists, oldest first, the commits on the existing branch
// (its remote tip, then any local-only ones) that are not on HEAD and were
// not made by the sync (isSyncCommit).
func foreignCommits(ctx context.Context, g *gitx.Git, repo, subjectPrefix string, tips ...string) ([]gitx.Commit, error) {
	seen := map[string]bool{}
	var out []gitx.Commit
	for _, tip := range tips {
		if tip == "" {
			continue
		}
		cs, err := g.CommitsNotIn(ctx, repo, "HEAD", tip)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			if seen[c.SHA] || isSyncCommit(c, g.AuthorIdent(), subjectPrefix) {
				continue
			}
			seen[c.SHA] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// KeptCommitError is a commit a person added to the sync's branch that no
// longer applies on top of the new sync. Nothing is pushed, so the pull
// request still has it; the run stops for a person (errors.Is
// ErrNeedsReview).
type KeptCommitError struct {
	Branch string
	Commit gitx.Commit
	Err    error
}

func (e *KeptCommitError) Error() string {
	return fmt.Sprintf("commit %s %q by %s on %s does not apply on top of the new sync, so nothing was pushed "+
		"and the pull request still has it. Rebase it onto the new sync by hand, or merge or close the pull request, "+
		"then run again (%v)", e.Commit.Short(), e.Commit.Subject, e.Commit.Author, e.Branch, e.Err)
}

func (e *KeptCommitError) Is(target error) bool { return target == ErrNeedsReview }
func (e *KeptCommitError) Unwrap() error        { return e.Err }

// VerifyError is a pack's verify command failing on the sync's commit.
type VerifyError struct {
	Branch  string
	Command string
	Output  string
	Err     error
}

func (e *VerifyError) Error() string {
	return fmt.Sprintf("the pack's verify command failed on the sync's commit (%v), so nothing was pushed and no pull request "+
		"was opened; the commit is on the local branch %s. Command: %s\n%s", e.Err, e.Branch, e.Command, e.Output)
}

func (e *VerifyError) Unwrap() error { return e.Err }

// verifyTail is how many lines of a failed verify's output the error keeps.
const verifyTail = 40

// runVerify runs command with sh in dir and returns the last verifyTail lines
// of its combined output.
func runVerify(ctx context.Context, dir, command string) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) > verifyTail {
		lines = lines[len(lines)-verifyTail:]
	}
	return strings.Join(lines, "\n"), err
}

// Discard counts the SVGs a pipeline would have written, and writes nothing.
//
// A pipeline needs at least one sink to run. A dry run of a pack whose only
// sink commits has none left once the committing sinks are dropped, and
// failing it there would make --dry-run useless for exactly the packs a person
// most wants to inspect before letting them commit.
type Discard struct {
	pipeline.SinkKind
}

func (Discard) Name() string { return "Discard" }

func (Discard) Execute(ctx *pipeline.Context) error {
	source, ok := ctx.FetchedPath()
	if !ok {
		return fmt.Errorf("Discard sink: fetched_path not set; needs a source upstream")
	}
	n, err := countSVGs(source)
	if err != nil {
		return err
	}
	ctx.Metric("discard", map[string]any{"would_write": n})
	return nil
}

// maxDiffNames caps each list of names the Filesystem sink reports. The
// counts are always complete; the names are a sample a person can read.
const maxDiffNames = 50

// hashSVGs maps every SVG under dir, by slash-separated relative path, to the
// sha256 of its bytes. A directory that does not exist yet is empty.
func hashSVGs(dir string) (map[string][32]byte, error) {
	out := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == dir {
				return filepath.SkipDir
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(path), ".svg") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = sha256.Sum256(b)
		return nil
	})
	return out, err
}

type treeDiff struct{ added, removed, changed []string }

// diffTrees compares the destination before a refresh with what the refresh
// writes. withRemovals is false for an incremental sink, which deletes nothing.
func diffTrees(before, after map[string][32]byte, withRemovals bool) treeDiff {
	var d treeDiff
	for name, sum := range after {
		old, ok := before[name]
		switch {
		case !ok:
			d.added = append(d.added, name)
		case old != sum:
			d.changed = append(d.changed, name)
		}
	}
	if withRemovals {
		for name := range before {
			if _, ok := after[name]; !ok {
				d.removed = append(d.removed, name)
			}
		}
	}
	sort.Strings(d.added)
	sort.Strings(d.removed)
	sort.Strings(d.changed)
	return d
}

func capNames(names []string) []string {
	if names == nil {
		return []string{}
	}
	if len(names) > maxDiffNames {
		return names[:maxDiffNames]
	}
	return names
}
