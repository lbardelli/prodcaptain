package doctor

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/devices/devicestest"
	"prodcaptain/internal/steps"
)

// ADR-025, J1.2, J3.1: a project with a mobile check needs the device tools,
// which ProdCaptain never installs. doctor reports each one missing as a
// problem with its fix, and an edit run's preflight is refused with it
// before any agent starts; with the tools there, both pass.
func TestDevicesCheckRefusesAnEditRunBeforeItsAgent(t *testing.T) {
	t.Parallel()
	root := gitTree(t, map[string]string{"a.txt": "a\n"}, nil)
	git(t, root, "add", "-A")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
	e := testEnv(t, "")
	vars := map[string]string{"PATH": "", "HOME": e.Getenv("HOME")}
	e.Getenv = func(k string) string { return vars[k] }
	write(t, e.Home, map[string]string{"projects/demo.json": `{"version": 1, "id": "demo", "worktree": ` + strconv.Quote(root) +
		`, "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}, "devices": {"ios": {"device_type": "com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation", "runtime": "` + devicestest.Runtime + `"}},` +
		` "checks": [{"id": "ios-smoke", "command": "true", "required": true, "timeout_s": 60, "devices": ["ios"]}]}`})
	pre := Default.Preflight(func() (Env, error) { return e, nil })
	in := steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root, RunDir: filepath.Join(t.TempDir(), "run-1")}
	ctx := context.Background()

	if !slices.Contains(Default.IDs(false), DevicesCheck) {
		t.Fatalf("doctor's checks %v; want %s among them", Default.IDs(false), DevicesCheck)
	}
	got := checkDevices(ctx, e)
	fixes := ""
	for _, p := range got.Problems {
		fixes += p.Fix + "\n"
	}
	if got.Status != StatusProblem || !strings.Contains(fixes, devices.XcodeFix) || !strings.Contains(fixes, devices.IDBFix) {
		t.Errorf("doctor with no device tools: %+v; want problems fixed by %q and %q", got, devices.XcodeFix, devices.IDBFix)
	}
	res, err := pre(ctx, in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, DevicesCheck+": ") ||
		!strings.Contains(res.Outcome.Next, devices.XcodeFix) || !strings.Contains(res.Outcome.Next, devices.IDBFix) {
		t.Fatalf("an edit run's preflight with no device tools: %+v, %v; want it blocked by %s, with the fixes", res.Outcome, err, DevicesCheck)
	}

	// The fix: the tools installed.
	stub := devicestest.New(t)
	for k, v := range stub.Env() {
		vars[k] = v
	}
	if got := checkDevices(ctx, e); got.Status != StatusOK {
		t.Errorf("doctor with the device tools: %+v; want ok", got)
	}
	if res, err := pre(ctx, in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("an edit run's preflight with the device tools: %+v, %v; want ok", res.Outcome, err)
	}
}
