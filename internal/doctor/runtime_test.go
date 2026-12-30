package doctor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/lima"
	"prodcaptain/internal/lima/limatest"
	"prodcaptain/internal/steps"
)

// J1.2, J3.1: a missing Lima affects only the checks that need the runtime: an
// edit run's preflight is not refused for it, and doctor still reports it.
func TestRuntimeCheckDoesNotRefuseAnEditRun(t *testing.T) {
	t.Parallel()
	root := gitTree(t, map[string]string{"a.txt": "a\n"}, nil)
	git(t, root, "add", "-A")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
	e := testEnv(t, "")
	vars := map[string]string{"PATH": "", "HOME": e.Getenv("HOME")}
	e.Getenv = func(k string) string { return vars[k] }
	write(t, e.Home, map[string]string{"projects/demo.json": `{"version": 1, "id": "demo", "worktree": ` + strconv.Quote(root) +
		`, "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}, "runtime": {"kind": "lima"}}`})
	pre := Default.Preflight(func() (Env, error) { return e, nil })
	in := steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root, RunDir: filepath.Join(t.TempDir(), "run-1")}
	ctx := context.Background()

	if got := checkRuntime(ctx, e); got.Status != StatusProblem || len(got.Problems) != 1 || !strings.Contains(got.Problems[0].Fix, "brew install lima") {
		t.Errorf("doctor with no Lima: %+v; want a problem fixed by brew install lima", got)
	}
	if res, err := pre(ctx, in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("an edit run's preflight with no Lima: %+v, %v; want ok, as a missing Lima affects only the checks that need it", res.Outcome, err)
	}
}

// J1.2, J3.1: a project with a runtime needs Lima at the minimum version,
// which ProdCaptain never installs: a missing or old Lima is a problem whose
// fix is brew install lima. doctor probes a stopped VM, and leaves one that
// doesn't exist to the first run. A project with no runtime starts no
// limactl.
func TestRuntimeCheck(t *testing.T) {
	t.Parallel()
	lima.UseProbeListener(limatest.NoPort)
	home := t.TempDir()
	worktree := t.TempDir()
	write := func(runtime string) {
		w, _ := json.Marshal(worktree)
		data := `{"version": 1, "id": "demo", "worktree": ` + string(w) + `, "lifecycle": "inception", "context": {"docs": []}` + runtime + `}`
		if err := os.MkdirAll(filepath.Join(home, "projects"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "projects", "demo.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stub := limatest.New(t, lima.InstanceName("demo"))
	vars := map[string]string{"HOME": t.TempDir(), "PATH": ""}
	e := Env{Home: home, Getenv: func(k string) string { return vars[k] }}
	ctx := context.Background()

	write("")
	vars[lima.EnvLimactl] = stub.Path
	if res := checkRuntime(ctx, e); res.Status != StatusSkipped || len(stub.Calls(t)) != 0 {
		t.Errorf("no runtime: %+v, limactl calls %q; want skipped, with no limactl", res, stub.Calls(t))
	}

	write(`, "runtime": {"kind": "lima"}`)
	delete(vars, lima.EnvLimactl)
	// The install advice is said once, as the fix, never also in the message.
	once := func(p Problem) bool {
		return p.Fix == lima.InstallFix && strings.Count(p.Message+"\n"+p.Fix, lima.InstallFix) == 1
	}
	if res := checkRuntime(ctx, e); res.Status != StatusProblem || len(res.Problems) != 1 || !once(res.Problems[0]) {
		t.Errorf("no Lima: %+v; want one problem fixed by %q, said once", res, lima.InstallFix)
	}
	vars[lima.EnvLimactl] = stub.Path
	stub.SetVersion(t, "2.0.0")
	if res := checkRuntime(ctx, e); res.Status != StatusProblem || len(res.Problems) != 1 || !strings.Contains(res.Problems[0].Message, "older than") || !once(res.Problems[0]) {
		t.Errorf("an old Lima: %+v; want one problem fixed by %q, said once", res, lima.InstallFix)
	}
	stub.SetVersion(t, "2.3.2")
	if res := checkRuntime(ctx, e); res.Status != StatusOK || !strings.Contains(res.Summary, "when a run first needs it") {
		t.Errorf("no VM yet: %+v; want ok, the probe left to the first run", res)
	}
	stub.SetState(t, lima.StatusStopped)
	if res := checkRuntime(ctx, e); res.Status != StatusOK || !strings.Contains(res.Summary, "probe passed") || stub.State(t) != lima.StatusStopped {
		t.Errorf("a stopped VM: %+v, it is %q; want it probed and stopped again", res, stub.State(t))
	}
	stub.FailProbe(t)
	if res := checkRuntime(ctx, e); res.Status != StatusProblem || !strings.Contains(res.Problems[0].Message, "runtime probe failed") {
		t.Errorf("a failed probe: %+v; want a problem", res)
	}
	// preflight.run checks the tool, and leaves the probe to the run.
	e.RunDir = t.TempDir()
	if res := checkRuntime(ctx, e); res.Status != StatusOK || !strings.Contains(res.Summary, "Lima 2.3.2") {
		t.Errorf("in preflight: %+v; want ok with the version", res)
	}
}
