package doctor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/factory/sandbox"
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
// gives the same result for the same check ID on the same machine. Only gh's
// active account on the host the run reaches counts: another account, or
// another host, with every scope never passes a check.
func TestGHChecks(t *testing.T) {
	t.Parallel()
	const ghe = "ghe.example.com"
	for _, c := range []struct {
		name            string
		host            string // GH_HOST
		reply           ghtest.Reply
		auth, project   string
		authFix, projFx string
	}{
		{"both scopes", "", ghtest.Reply{Stdout: "  - Token scopes: 'gist', 'project', 'read:org', 'repo'\n"}, StatusOK, StatusOK, "", ""},
		{"on stderr, no project", "", ghtest.Reply{Stderr: "  - Token scopes: 'repo', 'workflow'\n"}, StatusOK, StatusProblem, "",
			"gh auth refresh --hostname github.com -s project, or switch to an account that has it with gh auth switch --hostname github.com"},
		{"signed out", "", ghtest.Reply{Stderr: "You are not logged into any GitHub hosts.\n", Code: 1}, StatusProblem, StatusProblem,
			"gh auth login --hostname github.com", "gh auth login --hostname github.com"},
		{"GH_HOST, no project", ghe, ghtest.Reply{Stdout: "  - Token scopes: 'repo'\n"}, StatusOK, StatusProblem, "", "gh auth refresh --hostname " + ghe + " -s project"},
	} {
		stub := ghtest.New(t)
		host := map[bool]string{true: c.host, false: "github.com"}[c.host != ""]
		stub.On(t, "auth status --active --hostname "+host, c.reply)
		// Any other question gets every account on every host, where an
		// inactive one has both scopes.
		stub.On(t, "auth status", ghtest.Reply{Stdout: "github.com\n  - Active account: false\n  - Token scopes: 'project', 'repo'\n"})
		// The stub needs mkdir and cat from the PATH it is given.
		e := withGH(testEnv(t, "/usr/bin:/bin"), stub)
		if c.host != "" {
			getenv := e.Getenv
			e.Getenv = func(k string) string {
				if k == "GH_HOST" {
					return c.host
				}
				return getenv(k)
			}
		}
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
	for _, name := range []string{"approval", "contract-manifest"} {
		data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+name+".json")
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(runDir, stateio.SnapshotDir), map[string]string{"schemas/" + name + ".json": string(data)})
	}
	profileDoc := func(checks string) {
		write(t, e.Home, map[string]string{"projects/demo.json": `{"version": 1, "id": "demo", "worktree": ` + strconv.Quote(root) +
			`, "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}, "checks": [` + checks + `]}`})
	}
	sum := sha256.Sum256([]byte("v1\n"))
	stub.On(t, "issue view 7 --repo o/r --json body", ghtest.Reply{Stdout: `{"body": "## Contract refs\n- architecture ` + "`docs/arch.md`" + ` sha256:` + hex.EncodeToString(sum[:]) + `\n"}`})
	pre := Default.Preflight(func() (Env, error) { return e, nil })
	in := steps.Input{With: map[string]string{"checks": RequiredChecksCheck + ", " + ContractsCheck, "class": ClassReadOnly, "issue": "#7"},
		WorkingDir: root, ProjectRoot: root, RunDir: runDir}

	// The cited revision, unchanged, still needs its approval, though the
	// profile does not set require_contract_approval (J3.1). A file the
	// profile doesn't list is no document approve-contracts approves: its fix
	// is a design run's gate.
	profileDoc(`{"id": "t", "command": "true", "required": true, "timeout_s": 60}`)
	res, err := pre(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked ||
		!strings.Contains(res.Outcome.Reason, "contracts.approved: the cited contract docs/arch.md is not approved at its current revision") ||
		!strings.Contains(res.Outcome.Next, "contracts gate") || strings.Contains(res.Outcome.Reason, RequiredChecksCheck) {
		t.Fatalf("an unchanged, unapproved contract: %+v, %v; want blocked by contracts.approved alone, with the approval as its fix", res, err)
	}
	if rep, _ := res.Output.(Report); len(rep.Approve) != 0 {
		t.Errorf("approvable %v; want none for a file the profile doesn't list", rep.Approve)
	}
	// Listed as the architecture, it is: the report records it apart from
	// other problems, and the fix is the command that approves it (J11.3).
	write(t, e.Home, map[string]string{"projects/demo.json": `{"version": 1, "id": "demo", "worktree": ` + strconv.Quote(root) +
		`, "context": {"docs": [{"role": "architecture", "path": "docs/arch.md"}]}, "github": {"repo": "o/r", "base_branch": "main"}, "checks": [{"id": "t", "command": "true", "required": true, "timeout_s": 60}]}`})
	res, err = pre(context.Background(), in)
	if rep, _ := res.Output.(Report); err != nil || res.Outcome.Status != steps.StatusBlocked || !slices.Equal(rep.Approve, []string{"docs/arch.md"}) ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain run approve-contracts for=run-1`") || strings.Count(res.Outcome.Next, "approve-contracts") != 1 {
		t.Fatalf("an unapproved architecture: %+v (output %+v), %v; want it approvable, with approve-contracts as the fix", res.Outcome, res.Output, err)
	}
	approve(t, e.Home, root, "docs/arch.md")

	profileDoc(`{"id": "t", "command": "true", "required": false, "timeout_s": 60}`)
	res, err = pre(context.Background(), in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "checks.required: no check is required") ||
		!strings.Contains(res.Outcome.Next, "`prodcaptain profile add-check <id> --command=<command> --for=run-1`, which then continues this run") ||
		strings.Contains(res.Outcome.Reason, ContractsCheck) {
		t.Fatalf("no required check: %+v, %v; want blocked by checks.required alone, with Add a check for this run as its fix", res, err)
	}
	// The park records it apart from the other problems (J1.4, #198).
	if rep, _ := res.Output.(Report); !rep.AddCheck || len(rep.Approve) != 0 {
		t.Errorf("no required check: report %+v; want add_check, and nothing to approve", rep)
	}

	// The project's last setup run found a check whose command needs
	// quoting: the fix prints it, and the printed command, run by a shell,
	// gives prodcaptain the check exactly as found, for this run (R1-3).
	const found = "printf '%s\\n' \"$HOME\" && echo `date` it's ok"
	candidates, _ := json.Marshal(map[string]any{"v": 1, "candidates": []any{
		map[string]any{"id": "lint", "command": "make lint", "timeout_s": 30, "required": false, "network": false, "source": "Makefile:2"},
		map[string]any{"id": "unit", "command": found, "timeout_s": 120, "required": true, "network": true, "source": "README.md:9"}}})
	setupRun, _ := json.Marshal(map[string]any{"run_id": "setup-1", "workflow": "onboard-project", "workflow_file": "workflows/onboard-project-v1.0.yaml",
		"params": map[string]string{}, "version": "v0", "project": "demo", "worktree": root, "created_at": "2026-01-01T00:00:00Z"})
	write(t, filepath.Join(e.Home, "runs", "demo", "setup-1"), map[string]string{"run.json": string(setupRun), "checks-candidates.json": string(candidates)})
	res, err = pre(context.Background(), in)
	_, after, _ := strings.Cut(res.Outcome.Next, "add one with `")
	printed, _, cut := strings.Cut(after, "`, which then continues this run")
	if err != nil || !cut || printed != `prodcaptain profile add-check unit '--command=printf '\''%s\n'\'' "$HOME" && echo `+"`date`"+` it'\''s ok' --timeout=120 --network --for=run-1` {
		t.Fatalf("no required check, after a setup run that found one: %+v, %v; want the fix to print its first required check, quoted for the shell", res.Outcome, err)
	}
	bin := t.TempDir()
	got := filepath.Join(bin, "args")
	write(t, bin, map[string]string{"prodcaptain": "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\0' \"$a\"; done > " + strconv.Quote(got) + "\n"})
	if err := os.Chmod(filepath.Join(bin, "prodcaptain"), 0o755); err != nil {
		t.Fatal(err)
	}
	sh := exec.Command("/bin/sh", "-c", printed)
	sh.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=/nowhere"}
	if out, err := sh.CombinedOutput(); err != nil {
		t.Fatalf("the printed command, run by sh: %v\n%s", err, out)
	}
	args, err := os.ReadFile(got)
	if want := []string{"profile", "add-check", "unit", "--command=" + found, "--timeout=120", "--network", "--for=run-1"}; err != nil ||
		!slices.Equal(strings.Split(strings.TrimSuffix(string(args), "\x00"), "\x00"), want) {
		t.Errorf("the printed command gave prodcaptain %q (%v); want %q", args, err, want)
	}
	// A newer setup run that found only optional checks: the command to fill
	// in, never one of them as required (R2-3).
	optional, _ := json.Marshal(map[string]any{"v": 1, "candidates": []any{
		map[string]any{"id": "lint", "command": "make lint", "timeout_s": 30, "required": false, "network": false, "source": "Makefile:2"}}})
	newer, _ := json.Marshal(map[string]any{"run_id": "setup-2", "workflow": "onboard-project", "workflow_file": "workflows/onboard-project-v1.0.yaml",
		"params": map[string]string{}, "version": "v0", "project": "demo", "worktree": root, "created_at": "2026-01-02T00:00:00Z"})
	write(t, filepath.Join(e.Home, "runs", "demo", "setup-2"), map[string]string{"run.json": string(newer), "checks-candidates.json": string(optional)})
	if res, err := pre(context.Background(), in); err != nil || !strings.Contains(res.Outcome.Next, "`prodcaptain profile add-check <id> --command=<command> --for=run-1`") {
		t.Errorf("no required check, after a setup run that found only optional ones: %+v, %v; want the command to fill in", res.Outcome, err)
	}
	// Setup confirmed its required check as optional: the profile holds it,
	// so the command to fill in, never one that would be refused as taken,
	// in any letter case (R3-1).
	profileDoc(`{"id": "Unit", "command": "make unit", "required": false, "timeout_s": 60}`)
	newest, _ := json.Marshal(map[string]any{"run_id": "setup-3", "workflow": "onboard-project", "workflow_file": "workflows/onboard-project-v1.0.yaml",
		"params": map[string]string{}, "version": "v0", "project": "demo", "worktree": root, "created_at": "2026-01-03T00:00:00Z"})
	write(t, filepath.Join(e.Home, "runs", "demo", "setup-3"), map[string]string{"run.json": string(newest), "checks-candidates.json": string(candidates)})
	if res, err := pre(context.Background(), in); err != nil || !strings.Contains(res.Outcome.Next, "`prodcaptain profile add-check <id> --command=<command> --for=run-1`") {
		t.Errorf("no required check, the profile holding the setup run's unit as optional: %+v, %v; want the command to fill in", res.Outcome, err)
	}

	profileDoc(`{"id": "t", "command": "true", "required": true, "timeout_s": 60}`)
	if res, err := pre(context.Background(), in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("a required check, an approved contract: %+v, %v; want ok", res, err)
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

// approve records the contracts gate's approval, for the project demo, of a
// manifest listing each path of worktree at its current sha256, with the
// manifest's text in the copy beside the record.
func approve(t *testing.T, home, worktree string, paths ...string) {
	t.Helper()
	m := contract.Manifest{FeatureSlug: "f", Brief: contract.ManifestBrief{Path: "docs/plans/f.brief.md", SHA256: strings.Repeat("b", 64)},
		BaseGitSHA: strings.Repeat("0", 40), CreatedAt: "2026-12-17T00:00:00Z", Docs: []contract.ManifestDoc{}}
	for _, p := range paths {
		data, err := os.ReadFile(filepath.Join(worktree, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		m.Docs = append(m.Docs, contract.ManifestDoc{Role: "architecture", Path: p, SHA256: contract.SHA256(data), GitSHA: strings.Repeat("0", 40), Changed: true})
	}
	text, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sum := contract.SHA256(text)
	rec, err := json.Marshal(contract.Approval{Gate: contract.Gate, Artifact: "docs/plans/f.contracts.json", SHA256: sum, GitBlob: strings.Repeat("0", 40),
		GitSHA: strings.Repeat("0", 40), Decision: "approve", DecidedAt: "2026-12-17T00:00:00Z", Choice: json.RawMessage("null"), Global: true})
	if err != nil {
		t.Fatal(err)
	}
	write(t, contract.ApprovalsDir(home, "demo"), map[string]string{sum + "." + contract.Gate + ".json": string(rec), sum + "." + contract.Gate + ".artifact": string(text)})
}

// Following a blocked run's next action, command by command up to the save,
// leaves the setup run's files as it recorded them, with nothing staged that
// the save would refuse: two files fully staged, one edited, and a file
// standing where a recorded file's folder must be.
func TestCleanWorktreeFollowsThePutBack(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before   func(t *testing.T, root string) // after the setup run wrote its files
		blocking string                          // what to move out of the way first, if any
	}{
		"two files staged, one edited": {func(t *testing.T, root string) {
			write(t, root, map[string]string{"docs/one.md": "edited\n"})
			git(t, root, "add", "docs", "two.md")
		}, ""},
		"a file where a folder must be": {func(t *testing.T, root string) {
			if err := os.RemoveAll(filepath.Join(root, "docs")); err != nil {
				t.Fatal(err)
			}
			write(t, root, map[string]string{"docs": "a file\n"})
		}, "docs"},
		"a link where a file must be": {func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, "docs", "one.md")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../a.txt", filepath.Join(root, "docs", "one.md")); err != nil {
				t.Fatal(err)
			}
		}, "docs/one.md"},
		"a folder where a file must be": {func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, "docs", "one.md")); err != nil {
				t.Fatal(err)
			}
			write(t, root, map[string]string{"docs/one.md/mine.md": "mine\n"})
		}, "docs/one.md"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := gitTree(t, map[string]string{"a.txt": "a\n", "docs/one.md": "base\n"}, nil)
			git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
			git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
			e := testEnv(t, "/usr/bin:/bin")
			write(t, root, map[string]string{"docs/one.md": "setup-1\n", "two.md": "setup-1 two\n"})
			var files []onboarding.File
			for _, p := range []string{"docs/one.md", "two.md"} {
				data, _ := os.ReadFile(filepath.Join(root, p))
				sum := sha256.Sum256(data)
				files = append(files, onboarding.File{Path: p, SHA256: hex.EncodeToString(sum[:]), Blob: git(t, root, "hash-object", "-w", p)})
			}
			run, _ := json.Marshal(map[string]any{"run_id": "setup-1", "workflow": "onboard-project", "workflow_file": "workflows/onboard-project-v1.0.yaml",
				"params": map[string]string{}, "version": "v0", "project": "demo", "worktree": root, "created_at": "2026-01-01T00:00:00Z"})
			record, _ := json.Marshal(onboarding.Files{V: 1, RunID: "setup-1", Workflow: "onboard-project", BaseBranch: "main", Files: files})
			dir := filepath.Join(e.Home, "runs", "demo", "setup-1")
			write(t, dir, map[string]string{"run.json": string(run), onboarding.Dir + "/" + onboarding.FilesFile: string(record)})
			if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status = model.StatusCompleted }); err != nil {
				t.Fatal(err)
			}
			check := func() Problem {
				t.Helper()
				e.Worktree = root
				r := checkCleanWorktree(context.Background(), e)
				if r.Status != StatusProblem || len(r.Problems) != 1 {
					t.Fatalf("worktree.clean: %+v; want one problem", r)
				}
				return r.Problems[0]
			}
			tt.before(t, root)
			p := check()
			todo, _, _ := strings.Cut(p.Fix, "save the files with Save the contracts")
			back := strings.Index(todo, "put back run setup-1's version of docs/one.md")
			first := "move " + tt.blocking + " out of the way"
			if !p.OtherRun || back < 0 || tt.blocking != "" && !strings.HasPrefix(todo, first) {
				t.Fatalf("%+v; want the save, after the file put back%s", p, map[bool]string{true: ", after " + first}[tt.blocking != ""])
			}
			if tt.blocking != "" {
				// The operator moves it out of the way.
				if err := os.RemoveAll(filepath.Join(root, tt.blocking)); err != nil {
					t.Fatal(err)
				}
			}
			for i, command := range strings.Split(todo, "`") {
				if i%2 == 0 || strings.Contains(command, "<path>") {
					continue
				}
				cmd := exec.Command("/bin/sh", "-c", command)
				cmd.Dir = root
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s, of the fix %q: %v\n%s", command, p.Fix, err, out)
				}
			}
			for path, want := range map[string]string{"docs/one.md": "setup-1\n", "two.md": "setup-1 two\n"} {
				if data, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(data) != want {
					t.Errorf("%s once the steps were followed: %q, %v; want the setup run's version", path, data, err)
				}
			}
			if staged := git(t, root, "diff", "--cached", "--name-only"); staged != "" {
				t.Errorf("staged once the steps were followed: %q; want nothing, as the save would refuse a part of it", staged)
			}
			if data, err := os.ReadFile(filepath.Join(root, "a.txt")); err != nil || string(data) != "a\n" {
				t.Errorf("a.txt once the steps were followed: %q, %v; want it untouched", data, err)
			}
			if p := check(); !p.OtherRun || strings.Contains(p.Fix, "put back") || strings.Contains(p.Fix, "unstage") {
				t.Errorf("the steps followed: %+v; want the save alone", p)
			}
		})
	}
}

// The files of two setup runs, both uncommitted, as a stash brought back can
// leave them: Save the contracts takes one run's files and refuses the
// other's, so the fix is to commit them, and the blocked run keeps its claim.
func TestCleanWorktreeWithTwoSetupRunsFiles(t *testing.T) {
	t.Parallel()
	root := gitTree(t, map[string]string{"a.txt": "a\n"}, nil)
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "c")
	git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	e := testEnv(t, "/usr/bin:/bin")
	// record writes the setup run id's record of path, with its git blob.
	record := func(id, path, blob string) {
		t.Helper()
		sum := sha256.Sum256([]byte(id + "\n"))
		run, _ := json.Marshal(map[string]any{"run_id": id, "workflow": "onboard-project", "workflow_file": "workflows/onboard-project-v1.0.yaml",
			"params": map[string]string{}, "version": "v0", "project": "demo", "worktree": root, "created_at": "2026-01-01T00:00:00Z"})
		files, _ := json.Marshal(onboarding.Files{V: 1, RunID: id, Workflow: "onboard-project", BaseBranch: "main",
			Files: []onboarding.File{{Path: path, SHA256: hex.EncodeToString(sum[:]), Blob: blob}}})
		dir := filepath.Join(e.Home, "runs", "demo", id)
		write(t, dir, map[string]string{"run.json": string(run), onboarding.Dir + "/" + onboarding.FilesFile: string(files)})
		if err := stateio.UpdateLifecycle(dir, func(l *model.Lifecycle) { l.Status = model.StatusCompleted }); err != nil {
			t.Fatal(err)
		}
	}
	add := func(id, path string) {
		t.Helper()
		write(t, root, map[string]string{path: id + "\n"})
		record(id, path, git(t, root, "hash-object", "-w", path))
	}
	check := func() Problem {
		t.Helper()
		e.Worktree = root
		r := checkCleanWorktree(context.Background(), e)
		if r.Status != StatusProblem || len(r.Problems) != 1 {
			t.Fatalf("worktree.clean: %+v; want one problem", r)
		}
		return r.Problems[0]
	}
	add("setup-1", "docs/one.md")
	if p := check(); !p.OtherRun || !strings.Contains(p.Fix, "save-contracts run=setup-1") {
		t.Errorf("one setup run's files: %+v; want them saved by save-contracts", p)
	} else if merge, pull := strings.Index(p.Fix, "merge that pull request into main"), strings.Index(p.Fix, "git pull"); merge < 0 || pull < merge {
		t.Errorf("one setup run's files: fix %q; want the merge, then the checkout brought up to date", p.Fix)
	}
	// Edited since, and the edit staged, it is still the setup run's: put
	// back, never removed, with nothing of the edit staged, then saved. The
	// save needs the sandbox too, so its fix comes before.
	write(t, root, map[string]string{"docs/one.md": "edited\n"})
	git(t, root, "add", "docs/one.md")
	p := check()
	if back := strings.Index(p.Fix, "put back run setup-1's version of docs/one.md"); !p.OtherRun || back < 0 || strings.Index(p.Fix, "save-contracts run=setup-1") < back || strings.Contains(p.Fix, "stash") {
		t.Errorf("a setup run's one file, edited: %+v; want it put back, then saved", p)
	}
	// The command it gives puts the file back.
	_, command, _ := strings.Cut(p.Fix, " with `")
	command, _, _ = strings.Cut(command, "`")
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", command, err, out)
	}
	if data, err := os.ReadFile(filepath.Join(root, "docs", "one.md")); err != nil || string(data) != "setup-1\n" {
		t.Errorf("docs/one.md after %s: %q, %v; want the setup run's version", command, data, err)
	}
	if staged := git(t, root, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("staged after %s: %q; want nothing, as the save's commit would refuse it", command, staged)
	}
	if p := check(); !p.OtherRun || strings.Contains(p.Fix, "put back") || strings.Contains(p.Fix, "unstage") {
		t.Errorf("the edit put back: %+v; want the save alone", p)
	}
	// A build before #242 kept no content in git: with nothing to put back,
	// no save is offered.
	blob := git(t, root, "hash-object", "docs/one.md")
	write(t, root, map[string]string{"docs/one.md": "edited\n"})
	record("setup-1", "docs/one.md", strings.Repeat("b", 40))
	if p := check(); p.OtherRun || strings.Contains(p.Fix, "run save-contracts") || strings.Contains(p.Fix, "put back") || !strings.Contains(p.Fix, "commit docs/one.md yourself") {
		t.Errorf("an edited file whose version is lost: %+v; want it committed by the operator, and no save offered", p)
	}
	record("setup-1", "docs/one.md", blob)
	e.SandboxSelfTest = func(context.Context) ([]sandbox.Boundary, error) { return nil, errors.New("no sandbox here") }
	res, err := Default.Preflight(func() (Env, error) { return e, nil })(context.Background(),
		steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root, RunDir: filepath.Join(t.TempDir(), "run-1")})
	if err != nil {
		t.Fatal(err)
	}
	if box, saving := strings.Index(res.Outcome.Next, "can't nest"), strings.Index(res.Outcome.Next, "save-contracts run=setup-1"); box < 0 || saving < box {
		t.Errorf("no sandbox, and a setup run's files: next %q; want the sandbox's fix before the save", res.Outcome.Next)
	}
	// So does the save's gh, which this run doesn't ask for.
	if gh, saving := strings.Index(res.Outcome.Next, ghInstallFix), strings.Index(res.Outcome.Next, "save-contracts run=setup-1"); gh < 0 || saving < gh {
		t.Errorf("no gh, and a setup run's files: next %q; want gh's fix before the save", res.Outcome.Next)
	}
	// Under a claim a milestone run lent it, the run offers no save, which
	// would wait for that claim: the operator commits the files, and resumes
	// the milestone run, which keeps the claim.
	gitDir, err := claim.GitDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claim.Release(gitDir, "run-1"); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(claim.Take(gitDir, "m-1", claim.Self()), claim.Lend(gitDir, "m-1", "run-1")); err != nil {
		t.Fatal(err)
	}
	res, err = Default.Preflight(func() (Env, error) { return e, nil })(context.Background(),
		steps.Input{With: map[string]string{"class": ClassEdit}, WorkingDir: root, ProjectRoot: root, RunDir: filepath.Join(t.TempDir(), "run-1")})
	if err != nil {
		t.Fatal(err)
	}
	if next := res.Outcome.Next; strings.Contains(next, "run save-contracts") || strings.Contains(next, ghInstallFix) || !strings.Contains(next, "commit docs/one.md yourself") || !strings.HasSuffix(next, "then resume run m-1") {
		t.Errorf("under a milestone run's claim: next %q; want the files committed by the operator, then the milestone run resumed", next)
	}
	if owner, err := claim.Holder(gitDir); err != nil || owner.RunID != "m-1" {
		t.Errorf("the claim: %+v, %v; want it kept by m-1", owner, err)
	}
	// Git never fetched main here: the files are still the setup run's, and
	// fetching it is the one step before the save is offered.
	main := git(t, root, "rev-parse", "refs/remotes/origin/main")
	git(t, root, "update-ref", "-d", "refs/remotes/origin/main")
	write(t, root, map[string]string{"notes.txt": "mine\n"})
	if p := check(); p.OtherRun || !strings.HasPrefix(p.Fix, "fetch main") || strings.Contains(p.Fix, "stash") || !strings.Contains(p.Message, "docs/one.md, which run setup-1") {
		t.Errorf("main never fetched: %+v; want it fetched first, and the file named as the setup run's", p)
	}
	git(t, root, "update-ref", "refs/remotes/origin/main", main)
	if err := os.Remove(filepath.Join(root, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if p := check(); !p.OtherRun || !strings.Contains(p.Fix, "save-contracts run=setup-1") {
		t.Errorf("main fetched: %+v; want the save offered", p)
	}
	// Main got another version of the file since: the save's switch would
	// overwrite it, until the checkout is brought up to date around it.
	const aside = "set docs/one.md aside"
	was := git(t, root, "rev-parse", "HEAD")
	write(t, root, map[string]string{"docs/one.md": "theirs\n"})
	git(t, root, "add", "docs/one.md")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "theirs")
	git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(t, root, "reset", "-q", "--hard", was)
	write(t, root, map[string]string{"docs/one.md": "setup-1\n"})
	p = check()
	if moved := strings.Index(p.Fix, aside); !p.OtherRun || moved < 0 || strings.Index(p.Fix, "save-contracts run=setup-1") < moved {
		t.Errorf("main has another docs/one.md: %+v; want the checkout updated around it, then the save", p)
	}
	// Edited as well: the file is put back, then set aside and put back as
	// the run recorded it, never as the edit. Each command, up to the save,
	// run as it is written, leaves the run's version and the save alone.
	bare := filepath.Join(t.TempDir(), "origin.git")
	git(t, root, "init", "-q", "--bare", bare)
	git(t, root, "remote", "add", "origin", bare)
	git(t, root, "push", "-q", "origin", "refs/remotes/origin/main:refs/heads/main")
	write(t, root, map[string]string{"docs/one.md": "edited\n"})
	p = check()
	todo, _, _ := strings.Cut(p.Fix, "save the files with Save the contracts")
	if back, moved := strings.Index(todo, "put back run setup-1's version"), strings.Index(todo, aside); back < 0 || moved < back {
		t.Fatalf("main has another docs/one.md, edited here: %+v; want it put back, then set aside", p)
	}
	for i, command := range strings.Split(todo, "`") {
		if i%2 == 0 || strings.Contains(command, "<path>") {
			continue
		}
		cmd := exec.Command("/bin/sh", "-c", command)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s, of the fix %q: %v\n%s", command, p.Fix, err, out)
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "docs", "one.md")); err != nil || string(data) != "setup-1\n" {
		t.Errorf("docs/one.md once the steps were followed: %q, %v; want the setup run's version", data, err)
	}
	if p := check(); !p.OtherRun || strings.Contains(p.Fix, aside) || strings.Contains(p.Fix, "put back") {
		t.Errorf("the steps followed: %+v; want the save alone", p)
	}
	if err := os.Remove(filepath.Join(root, "docs", "one.md")); err != nil {
		t.Fatal(err)
	}
	git(t, root, "reset", "-q", "--hard", "refs/remotes/origin/main")
	write(t, root, map[string]string{"docs/one.md": "setup-1\n"})
	if p := check(); !p.OtherRun || strings.Contains(p.Fix, aside) {
		t.Errorf("the checkout brought up to date: %+v; want the save alone", p)
	}
	write(t, root, map[string]string{"docs/one.md": "edited\n"})
	add("setup-2", "docs/two.md")
	// The first run's only file is still edited: saving the second's would be
	// refused, and the first's is not to be removed.
	if p := check(); p.OtherRun || strings.Contains(p.Fix, "run save-contracts") || strings.Contains(p.Fix, "stash") || !strings.Contains(p.Fix, "docs/one.md") {
		t.Errorf("two setup runs' files, one edited: %+v; want both committed by the operator, and no save offered", p)
	}
	write(t, root, map[string]string{"docs/one.md": "setup-1\n"})
	if p := check(); p.OtherRun || strings.Contains(p.Fix, "run save-contracts") || !strings.Contains(p.Fix, "docs/one.md") || !strings.Contains(p.Fix, "docs/two.md") {
		t.Errorf("two setup runs' files: %+v; want both committed by the operator, and no save offered", p)
	}
}
