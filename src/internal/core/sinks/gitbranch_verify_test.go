package sinks

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ichava/icon-sets-sync/src/internal/core/gitx"
	"github.com/ichava/icon-sets-sync/src/internal/core/pipeline"
)

func runGitBranchVerify(t *testing.T, pack, version, verify string) (*pipeline.Context, error) {
	t.Helper()
	ctx := &pipeline.Context{PipelineName: "demo", WorkingDir: t.TempDir(),
		Config: map[string]any{}, Extras: map[string]any{}, Metrics: map[string]any{}}
	ctx.SetFetchedVersion(version)
	g := gitx.New()
	g.Env = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	err := GitBranch{RepoRoot: pack, Branch: "chore/sync-upstream", Git: g, Verify: verify}.Execute(ctx)
	return ctx, err
}

func remoteHasBranch(t *testing.T, pack string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", pack, "ls-remote", "--heads", "origin", "chore/sync-upstream").CombinedOutput()
	if err != nil {
		t.Fatalf("ls-remote: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out)) != ""
}

// icon-sets-bundled#136 opened red: the refresh broke four of the pack's own
// tests, and nothing ran them before the pull request. The pack's verify
// command now runs on the sync's commit, in the pack, before anything is
// pushed; it sees the refreshed tree.
func TestVerifyRunsOnTheSyncCommitBeforeThePush(t *testing.T) {
	pack, _ := packWithRemote(t)
	write(t, filepath.Join(pack, "icons/a.svg"), "<svg>a2</svg>")
	ctx, err := runGitBranchVerify(t, pack, "2.0.0", "grep -q a2 icons/a.svg && git diff --quiet HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !remoteHasBranch(t, pack) {
		t.Error("a passing verify did not push the branch")
	}
	if m := ctx.Metrics["git_branch"].(map[string]any); m["status"] != "committed" || m["verified"] != true {
		t.Errorf("metric = %v", m)
	}
}

// A failing verify pushes nothing and opens nothing: the run fails with the
// command and the end of its output, the checkout goes back where it started,
// and the commit stays on the local branch for a person to look at.
func TestAFailingVerifyPushesNothing(t *testing.T) {
	pack, _ := packWithRemote(t)
	write(t, filepath.Join(pack, "icons/a.svg"), "<svg>a2</svg>")
	ctx, err := runGitBranchVerify(t, pack, "2.0.0", "echo '4 failed, 96 passed'; exit 3")
	var ve *VerifyError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want a VerifyError", err)
	}
	for _, want := range []string{"exit 3", "4 failed, 96 passed", "nothing was pushed", "chore/sync-upstream"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if remoteHasBranch(t, pack) {
		t.Error("a failing verify still pushed the branch")
	}
	if b := gitIn(t, pack, "rev-parse", "--abbrev-ref", "HEAD"); b != "main" {
		t.Errorf("the checkout was left on %q, want main", b)
	}
	if got := gitIn(t, pack, "show", "chore/sync-upstream:icons/a.svg"); got != "<svg>a2</svg>" {
		t.Errorf("the local sync branch holds %q, want the refreshed icon", got)
	}
	if m := ctx.Metrics["git_branch"].(map[string]any); m["status"] != "verify-failed" {
		t.Errorf("metric = %v", m)
	}
}

// No verify command, no change: the push happens as before.
func TestNoVerifyCommandPushesAsBefore(t *testing.T) {
	pack, _ := packWithRemote(t)
	write(t, filepath.Join(pack, "icons/a.svg"), "<svg>a2</svg>")
	ctx, err := runGitBranchVerify(t, pack, "2.0.0", "")
	if err != nil {
		t.Fatal(err)
	}
	if !remoteHasBranch(t, pack) {
		t.Error("no push")
	}
	if m := ctx.Metrics["git_branch"].(map[string]any); m["verified"] != false {
		t.Errorf("metric = %v", m)
	}
}
