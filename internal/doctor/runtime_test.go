package doctor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/lima"
	"prodcaptain/internal/lima/limatest"
)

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
	if res := checkRuntime(ctx, e); res.Status != StatusProblem || len(res.Problems) != 1 || !strings.Contains(res.Problems[0].Fix, "brew install lima") {
		t.Errorf("no Lima: %+v; want a problem fixed by brew install lima", res)
	}
	vars[lima.EnvLimactl] = stub.Path
	stub.SetVersion(t, "2.0.0")
	if res := checkRuntime(ctx, e); res.Status != StatusProblem || !strings.Contains(res.Problems[0].Message, "older than") {
		t.Errorf("an old Lima: %+v; want a problem", res)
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
