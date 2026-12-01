// Package pipeline composes one source, zero or more transforms and one or
// more sinks, and walks them in order threading a shared context between them.
//
// Ported from core/pipeline.py. Two things differ deliberately, both noted at
// the point they occur: Python's Source/Transform/Sink were pure runtime
// markers and are real types here, and a Go error carries no exception class
// name, so the failing stage is recorded as its own field rather than being
// spliced into the message.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
)

// Context is the state threaded through every stage of one run.
//
// Stages mutate Extras to hand data forward. The pipeline guarantees
// WorkingDir exists for the duration of the run and removes it afterwards when
// it created it -- so a sink must copy out of it, never move.
type Context struct {
	PipelineName string
	WorkingDir   string

	// Config is the overlay supplied by the builder's Config method. Stages
	// read each other's keys, so namespace anything ambiguous.
	Config map[string]any

	// Extras is free-form scratch space and the real coupling between stages:
	// a source drops its extracted tree under FetchedPath, and every transform
	// and sink picks it up from there. The well-known keys have typed accessors
	// below -- prefer those, because a misspelt string key fails at runtime and
	// an accessor fails at compile time.
	Extras map[string]any

	// Metrics is per-stage counters. The reporter reads this.
	Metrics map[string]any

	// run is the context the pipeline was started with. Stages read it
	// through Context(), and pass it to every subprocess and download, so
	// cancelling a run stops the work in flight rather than only the next
	// stage.
	run context.Context

	// log is the pipeline's logger, which a stage with no logger of its own
	// writes to. A per-run logger set with Pipeline.Logger therefore reaches
	// every stage's lines, not only the pipeline's.
	log *slog.Logger
}

// Logger returns the logger a stage should write to when it has none of its
// own: the pipeline's, else slog.Default().
func (c *Context) Logger() *slog.Logger {
	if c == nil || c.log == nil {
		return slog.Default()
	}
	return c.log
}

// Context returns the run's context.Context. A stage executed outside a
// pipeline (a test building a Context by hand) gets context.Background().
func (c *Context) Context() context.Context {
	if c == nil || c.run == nil {
		return context.Background()
	}
	return c.run
}

// Well-known Extras keys. These are the contract between stages; the accessors
// below exist so a typo cannot silently produce a missing value.
const (
	KeyFetchedPath    = "fetched_path"
	KeyFetchedVersion = "fetched_version"
	KeyFetchedSource  = "fetched_source"
	KeyCLDRPath       = "cldr_path"
	KeyCLDRText       = "cldr_text"
	KeyCLDRVersion    = "cldr_version"
	KeyCLDRRecords    = "cldr_records"
	KeyFilesystemTgt  = "filesystem_target"
	KeyGitBranch      = "git_branch"
	KeyGitSHA         = "git_sha"
	KeyPRURL          = "pr_url"

	// KeyLicenceFiles is the newline-separated list of upstream licence files
	// FindLicences found at the root of the fetched tree, as absolute paths to
	// copies it keeps in the working directory, so a stage that rebuilds the
	// fetched tree cannot delete them.
	// Present and empty means it looked and found none.
	KeyLicenceFiles = "licence_files"

	// KeyRetainedIcons is the newline-separated names (relative to the set,
	// without ".svg") that KeepRetired kept because the release no longer ships
	// them, for the sink that records them in the pack. Absent means the set
	// keeps nothing (drop_retired).
	KeyRetainedIcons = "retained_icons"

	// KeyMergedAliases is the names MergeDuplicates merged into another icon,
	// one "old<TAB>kept" line each (relative to the set, without ".svg"), for
	// NoSilentLoss and for the sink that records them in the pack's
	// aliases.json. Absent means the set does not merge duplicates.
	KeyMergedAliases = "merged_aliases"

	// KeyUpstreamRoot is the root of the fetched tree as the source left it,
	// recorded by FindLicences before anything narrows it, so a stage reading
	// an upstream data file (Exclude's metadata) still finds it.
	KeyUpstreamRoot = "upstream_root"
)

// Well-known Config keys, supplied by the recipes.
const (
	ConfigPack       = "pack"
	ConfigPackRoot   = "pack_root"
	ConfigOldVersion = "old_version"

	// ConfigDryRun is true on every pipeline a dry run builds. The sinks that
	// write into the pack checkout (Filesystem, LicenceTexts) read it and
	// report what they would write instead of writing it, so a dry run leaves
	// the pack byte-identical, tracked and untracked files alike.
	ConfigDryRun = "dry_run"
)

func newContext(name, workingDir string, config map[string]any) *Context {
	cloned := make(map[string]any, len(config))
	for k, v := range config {
		cloned[k] = v
	}
	return &Context{
		PipelineName: name,
		WorkingDir:   workingDir,
		Config:       cloned,
		Extras:       map[string]any{},
		Metrics:      map[string]any{},
	}
}

// String returns a string-valued extra, and whether it was present as one.
func (c *Context) String(key string) (string, bool) {
	v, ok := c.Extras[key].(string)
	return v, ok
}

// SetString records a string-valued extra.
func (c *Context) SetString(key, value string) { c.Extras[key] = value }

// FetchedPath is the extracted tree a source produced. Every transform and the
// filesystem sink read it; a stage that needs it and does not find it must
// fail rather than silently do nothing.
func (c *Context) FetchedPath() (string, bool) { return c.String(KeyFetchedPath) }

// SetFetchedPath records the extracted tree. SubsetTo rewrites it to a
// subdirectory, which is how a source's `source_path` is honoured.
func (c *Context) SetFetchedPath(path string) { c.SetString(KeyFetchedPath, path) }

// FetchedVersion is the upstream version a source actually retrieved. The
// version stamp and the git sink both key off it.
func (c *Context) FetchedVersion() (string, bool) { return c.String(KeyFetchedVersion) }

// SetFetchedVersion records the retrieved version.
func (c *Context) SetFetchedVersion(v string) { c.SetString(KeyFetchedVersion, v) }

// ConfigString returns a string-valued config key, or "" when absent. Callers
// that need to distinguish absent from empty should read Config directly.
func (c *Context) ConfigString(key string) string {
	v, _ := c.Config[key].(string)
	return v
}

// ConfigBool returns a bool-valued config key, or false when absent.
func (c *Context) ConfigBool(key string) bool {
	v, _ := c.Config[key].(bool)
	return v
}

// DryRun reports whether this run must leave the pack checkout untouched.
func (c *Context) DryRun() bool { return c.ConfigBool(ConfigDryRun) }

// Metric records a per-stage counter under a namespaced key.
func (c *Context) Metric(stage string, values map[string]any) {
	c.Metrics[stage] = values
}

// Observer is told when each stage starts and finishes. It exists so a
// front-end can draw stage progress from typed events rather than by parsing
// log lines. Calls arrive on the goroutine running the pipeline.
type Observer interface {
	StageStarted(pipeline, stage string)
	// StageFinished carries a snapshot of the run's metrics after the stage
	// and the stage's error, nil on success.
	StageFinished(pipeline, stage string, metrics map[string]any, err error)
}

// Stage is one step. Implementations are a Source, a Transform or a Sink.
type Stage interface {
	Name() string
	Execute(ctx *Context) error
}

// Source fetches assets and drops them under Context.WorkingDir.
//
// Python made Source/Transform/Sink empty subclasses of Stage, which the
// runner then treated identically -- they bought nothing but documentation.
// Here they are distinct, so passing a sink where a source belongs does not
// compile. Embed the matching Kind struct to declare which one a stage is.
type Source interface {
	Stage
	isSource()
}

// Transform mutates the in-flight tree under Context.FetchedPath.
type Transform interface {
	Stage
	isTransform()
}

// Sink writes the in-flight tree to its destination.
type Sink interface {
	Stage
	isSink()
}

// SourceKind, TransformKind and SinkKind are embedded to declare a stage's role.
type SourceKind struct{}

func (SourceKind) isSource() {}

type TransformKind struct{}

func (TransformKind) isTransform() {}

type SinkKind struct{}

func (SinkKind) isSink() {}

// Result is what a run returns.
type Result struct {
	PipelineName string
	Success      bool
	Metrics      map[string]any
	Extras       map[string]any

	// Err is the failure, or nil. Python formatted this as
	// "RuntimeError: boom"; Go errors carry no class name, so the message
	// stands alone and the stage that raised it is recorded separately.
	Err error

	// FailedStage names the stage that returned Err, empty on success.
	FailedStage string
}

// Error returns the failure as a string, or "" on success. It is the direct
// equivalent of Python's PipelineResult.error.
func (r Result) Error() string {
	if r.Err == nil {
		return ""
	}
	if r.FailedStage != "" {
		return r.FailedStage + ": " + r.Err.Error()
	}
	return r.Err.Error()
}

// Summary is the map the CLI prints. Byte payloads are dropped rather than
// dumped, matching Python.
func (r Result) Summary() map[string]any {
	extras := make(map[string]any, len(r.Extras))
	for k, v := range r.Extras {
		switch v.(type) {
		case []byte:
			continue
		}
		extras[k] = v
	}
	return map[string]any{
		"pipeline": r.PipelineName,
		"success":  r.Success,
		"metrics":  r.Metrics,
		"extras":   extras,
		"error":    r.Error(),
	}
}

// Headline is the one line a person reads for this result: the filesystem
// sink's counts when there was one, otherwise "finished", or the failure.
// Summary is the machine payload; printing it with %v produced the
// "done -- map[error: extras:map[..." line that R3 replaced.
func (r Result) Headline() string {
	if r.Err != nil {
		return "failed: " + r.Error()
	}
	fs, ok := r.Metrics["filesystem"].(map[string]any)
	if !ok {
		return "finished"
	}
	counts := fmt.Sprintf("%s added, %s removed, %s changed",
		group(metricInt(fs["added"])), group(metricInt(fs["removed"])), group(metricInt(fs["changed"])))
	across := ""
	if n := metricInt(fs["sets"]); n > 1 {
		across = fmt.Sprintf(" across %s sets", group(n))
	}
	if dry, _ := fs["dry_run"].(bool); dry {
		return fmt.Sprintf("%s SVGs%s, %s (dry run, pack left untouched)", group(metricInt(fs["would_write"])), across, counts)
	}
	return fmt.Sprintf("%s SVGs written%s, %s", group(metricInt(fs["copied"])), across, counts)
}

// metricInt reads a count a sink recorded, whatever integer or float type
// it arrived as (a metric read back from JSON is a float64).
func metricInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

// group writes n with thousands separators.
func group(n int) string {
	s := strconv.Itoa(n)
	if n < 0 {
		return "-" + group(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// Pipeline is the fluent builder and runner.
type Pipeline struct {
	name       string
	source     Source
	transforms []Transform
	sinks      []Sink
	workingDir string
	config     map[string]any
	log        *slog.Logger
	observer   Observer

	// buildErr defers a builder misuse to Run, so the fluent chain stays
	// unbroken. Python raised immediately; a Go builder cannot without either
	// panicking or returning an error from every method, and both make the
	// recipes unreadable.
	buildErr error
}

// Named starts a pipeline.
func Named(name string) *Pipeline {
	return &Pipeline{name: name, config: map[string]any{}, log: slog.Default()}
}

// Source sets the single source. Setting it twice is an error, surfaced by Run.
func (p *Pipeline) Source(s Source) *Pipeline {
	if p.source != nil {
		p.setBuildErr(fmt.Errorf("pipeline %q already has a source set; only one source per run", p.name))
		return p
	}
	p.source = s
	return p
}

// Transform appends a transform. Any number is valid.
func (p *Pipeline) Transform(t Transform) *Pipeline {
	p.transforms = append(p.transforms, t)
	return p
}

// Sink appends a sink. Any number is valid; the order is load-bearing --
// filesystem, then version stamp, then git branch, so the version that is
// committed is the version that shipped.
func (p *Pipeline) Sink(s Sink) *Pipeline {
	p.sinks = append(p.sinks, s)
	return p
}

// WorkingDir overrides the per-run temporary directory. A caller-supplied
// directory is left in place afterwards; one the pipeline created is removed.
func (p *Pipeline) WorkingDir(path string) *Pipeline {
	p.workingDir = path
	return p
}

// Config merges keys any stage can read through Context.Config.
func (p *Pipeline) Config(kv map[string]any) *Pipeline {
	for k, v := range kv {
		p.config[k] = v
	}
	return p
}

// ConfigValue returns one config key as the stages will see it, so a caller
// can check what a recipe put there without running the pipeline.
func (p *Pipeline) ConfigValue(key string) (any, bool) {
	v, ok := p.config[key]
	return v, ok
}

// Logger replaces the logger. The TUI swaps in a handler that routes stage
// lines into the run view instead of stderr.
func (p *Pipeline) Logger(l *slog.Logger) *Pipeline {
	if l != nil {
		p.log = l
	}
	return p
}

// Observer sets the stage observer. Nil leaves none.
func (p *Pipeline) Observer(o Observer) *Pipeline {
	p.observer = o
	return p
}

// Name returns the pipeline's name.
func (p *Pipeline) Name() string { return p.name }

// Stages returns the stages in execution order. The TUI reads this to draw a
// row per stage before the run starts, so a pending stage is visible rather
// than appearing only once it begins.
func (p *Pipeline) Stages() []Stage {
	stages := make([]Stage, 0, 1+len(p.transforms)+len(p.sinks))
	if p.source != nil {
		stages = append(stages, p.source)
	}
	for _, t := range p.transforms {
		stages = append(stages, t)
	}
	for _, s := range p.sinks {
		stages = append(stages, s)
	}
	return stages
}

func (p *Pipeline) setBuildErr(err error) {
	if p.buildErr == nil {
		p.buildErr = err
	}
}

// RunContext executes the stages in order and returns the result.
//
// A stage failure stops the run -- the remaining stages do not execute, which
// is what keeps a sink from committing assets a transform failed to produce.
//
// Cancelling ctx stops the run too: it is checked before every stage, and
// stages hand it to their subprocesses and downloads. A cancelled run is a
// failed result whose Err is ctx.Err(), naming the stage it did not start, so
// a caller can tell a cancel from a fault with errors.Is.
func (p *Pipeline) RunContext(runCtx context.Context) (Result, error) {
	if runCtx == nil {
		runCtx = context.Background()
	}
	if p.buildErr != nil {
		return Result{PipelineName: p.name}, p.buildErr
	}
	if p.source == nil {
		return Result{PipelineName: p.name}, fmt.Errorf("pipeline %q has no source -- nothing to fetch", p.name)
	}
	if len(p.sinks) == 0 {
		return Result{PipelineName: p.name}, fmt.Errorf("pipeline %q has no sinks -- nothing to do with the data", p.name)
	}

	workingDir := p.workingDir
	createdTempDir := workingDir == ""
	if createdTempDir {
		dir, err := os.MkdirTemp("", "icon-sets-sync-"+slugify(p.name)+"-")
		if err != nil {
			return Result{PipelineName: p.name}, err
		}
		workingDir = dir
	}
	if err := os.MkdirAll(workingDir, 0o755); err != nil {
		return Result{PipelineName: p.name}, err
	}
	if createdTempDir {
		// Only clean up what we created. A caller-supplied --working-dir is
		// theirs; removing it would delete a directory they may be inspecting.
		defer func() { _ = os.RemoveAll(workingDir) }()
	}

	ctx := newContext(p.name, workingDir, p.config)
	ctx.run = runCtx
	ctx.log = p.log
	p.log.Info("pipeline starting", "pipeline", p.name, "working_dir", workingDir)

	for _, stage := range p.Stages() {
		if err := runCtx.Err(); err != nil {
			p.log.Warn("pipeline cancelled", "pipeline", p.name, "before_stage", stage.Name())
			return Result{
				PipelineName: p.name,
				Success:      false,
				Metrics:      ctx.Metrics,
				Extras:       ctx.Extras,
				Err:          err,
				FailedStage:  stage.Name(),
			}, nil
		}
		p.log.Info("stage", "pipeline", p.name, "stage", stage.Name())
		if p.observer != nil {
			p.observer.StageStarted(p.name, stage.Name())
		}
		err := stage.Execute(ctx)
		if p.observer != nil {
			p.observer.StageFinished(p.name, stage.Name(), cloneMetrics(ctx.Metrics), err)
		}
		if err != nil {
			p.log.Error("pipeline failed", "pipeline", p.name, "stage", stage.Name(), "error", err)
			return Result{
				PipelineName: p.name,
				Success:      false,
				Metrics:      ctx.Metrics,
				Extras:       ctx.Extras,
				Err:          err,
				FailedStage:  stage.Name(),
			}, nil
		}
	}

	return Result{
		PipelineName: p.name,
		Success:      true,
		Metrics:      ctx.Metrics,
		Extras:       ctx.Extras,
	}, nil
}

func cloneMetrics(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ErrRecipePending is returned for a pack whose recipe has not been written.
//
// No recipe returns it today: every pack in config/ has one, and the
// aggregator pack runs the manifest-pack recipe. icon-sets-bundled's
// sync-upstream.yml used to grep the run output for "recipe pending" and turn
// the failure into a green no-op; that wrapper was removed in
// icon-sets-bundled#95, so nothing outside this module reads the wording now.
// It stays so a future pack added before its recipe still fails with a clear
// message rather than a nil pipeline.
var ErrRecipePending = errors.New("recipe pending")

// slugify lowercases and hyphenates, for the temporary directory prefix.
func slugify(name string) string {
	var b strings.Builder
	lastHyphen := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastHyphen = false
		} else if !lastHyphen {
			b.WriteByte('-')
			lastHyphen = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "pipeline"
	}
	return out
}
