package onboarding

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// #66: a completed Feature intake run's recorded files reach SetupNext and
// setupRun. Save the contracts comes first, listing them; a run that recorded
// none, or whose files origin's base branch holds, has no action.
func TestFeatureIntakeSetupNext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	worktree, _ := gittest.Clone(t)
	env := gittest.Env(os.Environ())
	git := gitx.Repo{Dir: worktree, Env: env}
	home := t.TempDir()
	completed := func(id string) runs.Info {
		dir := filepath.Join(runs.RunsDir(home), "demo", id)
		rec, _ := json.Marshal(runs.Run{ID: id, Workflow: FeatureIntake, Project: "demo", Worktree: worktree})
		writeFile(t, filepath.Join(dir, runs.RunFile), string(rec))
		writeFile(t, filepath.Join(dir, runs.StateFile), `{"completed":true}`)
		info, err := runs.Status(dir)
		if err != nil || info.Status != runs.Completed {
			t.Fatalf("run %s: %q, %v; want completed", id, info.Status, err)
		}
		return info
	}

	none := completed("run-none")
	if _, err := recordFiles(ctx, git, none.Dir, "run-none", FeatureIntake, "main"); err != nil {
		t.Fatal(err)
	}
	if a, ok := SetupNext(ctx, none, env); !ok || len(a) != 0 {
		t.Errorf("a run with no files: %+v, %v; want ok and no action", a, ok)
	}

	writeFile(t, filepath.Join(worktree, "docs/a.research.md"), "# a\n")
	writeFile(t, filepath.Join(worktree, "docs/b.md"), "# b\n")
	info := completed("run-files")
	if _, err := recordFiles(ctx, git, info.Dir, "run-files", FeatureIntake, "main"); err != nil {
		t.Fatal(err)
	}
	a, ok := SetupNext(ctx, info, env)
	if !ok || len(a) == 0 || a[0].Label != "Save the contracts" || a[0].Workflow != SaveWorkflow || a[0].Values["run"] != "run-files" ||
		!strings.Contains(a[0].Why, "docs/a.research.md, docs/b.md") || !strings.HasPrefix(a[0].Why, "Feature intake wrote 2 files") {
		t.Fatalf("a run with files: %+v, %v; want Save the contracts first, listing both", a, ok)
	}
	r := &run{ctx: ctx, home: home, in: steps.Input{With: map[string]string{"run": "run-files"}, ProjectRoot: worktree}}
	if _, f, err := r.setupRun(); err != nil || f.Workflow != FeatureIntake || len(f.Files) != 2 {
		t.Errorf("setupRun: %+v, %v; want the Feature intake run's two files", f, err)
	}

	gittest.Git(t, worktree, "add", "docs/a.research.md", "docs/b.md")
	gittest.Git(t, worktree, "commit", "-q", "-m", "contracts")
	gittest.Git(t, worktree, "push", "-q", "origin", "main")
	if a, ok := SetupNext(ctx, info, env); !ok || len(a) != 0 {
		t.Errorf("files on origin's base branch: %+v, %v; want ok and no action", a, ok)
	}
}
