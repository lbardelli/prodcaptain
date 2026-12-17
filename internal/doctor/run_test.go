package doctor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/steps"
)

// withGH is e with gh's override naming the stub.
func withGH(e Env, stub *ghtest.Stub) Env {
	getenv := e.Getenv
	e.Getenv = func(k string) string {
		if k == ghx.EnvGH {
			return stub.Path
		}
		return getenv(k)
	}
	return e
}

// gh's sign-in and scopes are registry checks doctor runs, and preflight.run
// gives the same result for the same check ID on the same machine.
func TestGHChecks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name            string
		reply           ghtest.Reply
		auth, project   string
		authFix, projFx string
	}{
		{"both scopes", ghtest.Reply{Stdout: "  - Token scopes: 'gist', 'project', 'read:org', 'repo'\n"}, StatusOK, StatusOK, "", ""},
		{"on stderr, no project", ghtest.Reply{Stderr: "  - Token scopes: 'repo', 'workflow'\n"}, StatusOK, StatusProblem, "", "gh auth refresh -s project"},
		{"signed out", ghtest.Reply{Stderr: "You are not logged into any GitHub hosts.\n", Code: 1}, StatusProblem, StatusProblem, "gh auth login", "gh auth login"},
	} {
		stub := ghtest.New(t)
		stub.On(t, "auth status", c.reply)
		// The stub needs mkdir and cat from the PATH it is given.
		e := withGH(testEnv(t, "/usr/bin:/bin"), stub)
		got := byID(Default.Doctor(context.Background(), e).Checks)
		for id, want := range map[string][2]string{GHAuthCheck: {c.auth, c.authFix}, GHProjectCheck: {c.project, c.projFx}} {
			r := got[id]
			if r.Status != want[0] || (want[1] != "" && (len(r.Problems) != 1 || !strings.Contains(r.Problems[0].Fix, want[1]))) {
				t.Errorf("%s: %s %+v; want %s with the fix %q", c.name, id, r, want[0], want[1])
			}
		}
		res, err := Default.Preflight(func() (Env, error) { return e, nil })(context.Background(),
			steps.Input{With: map[string]string{"checks": GHAuthCheck + "," + GHProjectCheck, "class": ClassReadOnly}})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res.Output.(Report).Checks {
			if !reflect.DeepEqual(r, got[r.ID]) {
				t.Errorf("%s: preflight.run %s %+v; doctor's %+v", c.name, r.ID, r, got[r.ID])
			}
		}
		if blocked := res.Outcome.Status == steps.StatusBlocked; blocked != (c.auth != StatusOK || c.project != StatusOK) {
			t.Errorf("%s: preflight.run %+v; want blocked exactly when a check has a problem", c.name, res.Outcome)
		}
	}
}

// gh older than MinGHVersion, or with a version that can't be read, is a
// problem with the upgrade as its fix.
func TestGHMinimumVersion(t *testing.T) {
	t.Parallel()
	for version, want := range map[string]string{"gh version 2.71.9 (2025-04-01)": StatusProblem, "gh version 2.72.0": StatusOK, "gh version 10.0.0": StatusOK, "gh dev": StatusProblem} {
		e := testEnv(t, stubTools(t, map[string]string{"gh": version}))
		r := byID(Default.Doctor(context.Background(), e).Checks)["tool.gh"]
		if r.Status != want || (want == StatusProblem && !strings.Contains(r.Problems[0].Fix, "upgrade gh to "+MinGHVersion)) {
			t.Errorf("%q: %+v; want %s", version, r, want)
		}
	}
	if !atLeast("2.107.0", "2.72.0") || atLeast("2.7.0", "2.72.0") || !atLeast("3.0.0", "2.72.0") {
		t.Error("atLeast compares numerically, by major, minor and patch")
	}
}

// preflight.run's run checks: at least one required check, and every
// contract the run's issue cites approved at its current revision. Doctor
// runs neither.
func TestPreflightRunChecks(t *testing.T) {
	t.Parallel()
	for _, id := range []string{RequiredChecksCheck, ContractsCheck} {
		if !slices.Contains(Default.IDs(true), id) || slices.Contains(Default.IDs(false), id) {
			t.Errorf("%s: want a run-only registry check", id)
		}
	}
	root := gitTree(t, map[string]string{"docs/arch.md": "v1\n"}, nil)
	e := testEnv(t, "/usr/bin:/bin") // the stub's mkdir and cat
	stub := ghtest.New(t)
	e = withGH(e, stub)
	runDir := filepath.Join(e.Home, "runs", "demo", "run-1")
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/approval.json")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(runDir, stateio.SnapshotDir), map[string]string{"schemas/approval.json": string(data)})
	profileDoc := func(checks string) {
		write(t, e.Home, map[string]string{"projects/demo.json": `{"version": 1, "id": "demo", "worktree": ` + strconv.Quote(root) +
			`, "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}, "checks": [` + checks + `]}`})
	}
	sum := sha256.Sum256([]byte("v1\n"))
	stub.On(t, "issue view 7 --repo o/r --json body", ghtest.Reply{Stdout: `{"body": "## Contract refs\n- architecture ` + "`docs/arch.md`" + ` sha256:` + hex.EncodeToString(sum[:]) + `\n"}`})
	pre := Default.Preflight(func() (Env, error) { return e, nil })
	in := steps.Input{With: map[string]string{"checks": RequiredChecksCheck + ", " + ContractsCheck, "class": ClassReadOnly, "issue": "#7"},
		WorkingDir: root, ProjectRoot: root, RunDir: runDir}

	profileDoc(`{"id": "t", "command": "true", "required": false, "timeout_s": 60}`)
	res, err := pre(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "checks.required: no check is required") ||
		!strings.Contains(res.Outcome.Next, "mark at least one check required") || strings.Contains(res.Outcome.Reason, ContractsCheck) {
		t.Fatalf("no required check: %+v, %v; want blocked by checks.required alone", res, err)
	}

	profileDoc(`{"id": "t", "command": "true", "required": true, "timeout_s": 60}`)
	if res, err := pre(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("a required check, an unchanged contract: %+v, %v; want ok", res, err)
	}

	write(t, root, map[string]string{"docs/arch.md": "v2\n"})
	res, err = pre(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "contracts.approved: contract changed since planning: docs/arch.md") ||
		!strings.Contains(res.Outcome.Next, "contracts gate") {
		t.Fatalf("a changed contract: %+v, %v; want blocked by contracts.approved, with the approval as its fix", res, err)
	}

	delete(in.With, "issue")
	if res, err := pre(context.Background(), in); err != nil || !strings.Contains(res.Outcome.Next, "pass with.issue") {
		t.Errorf("no issue: %+v, %v; want a problem naming with.issue", res, err)
	}
}
