package checks

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// fixture is a run of the project demo, whose worktree, with one commit, is
// in the operator's home folder, as most are. Each is in the test's own
// temporary folder.
type fixture struct {
	in       steps.Input
	r        Runner
	userHome string
	home     string
}

// check is one check of a profile, as its JSON.
func check(id, command string, required bool, extra string) string {
	q, _ := json.Marshal(command)
	r, _ := json.Marshal(required)
	return `{"id": "` + id + `", "command": ` + string(q) + `, "required": ` + string(r) + `, "timeout_s": 60` + extra + `}`
}

func setup(t *testing.T, checks ...string) fixture {
	t.Helper()
	userHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(userHome, ".prodcaptain")
	worktree := filepath.Join(userHome, "projects", "demo")
	gittest.Git(t, "", "init", "-q", "-b", "main", worktree)
	writeFile(t, filepath.Join(worktree, "README.md"), "readme\n")
	gittest.Git(t, worktree, "add", "README.md")
	gittest.Git(t, worktree, "commit", "-q", "-m", "first")

	writeProfile(t, home, worktree, checks...)

	// The run's snapshot holds the check-result schema this build ships, as
	// runs.Create snapshots it.
	runDir := filepath.Join(home, "runs", "demo", "run-1")
	shipped, err := fs.ReadFile(prodcaptain.Content, "schemas/check-result.json")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(runDir, stateio.SnapshotDir, "schemas", "check-result.json"), string(shipped))
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "develop-issue", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(runDir, runs.RunFile), string(run))

	vars := map[string]string{"HOME": userHome, "PATH": os.Getenv("PATH"), "TMPDIR": os.Getenv("TMPDIR")}
	return fixture{
		in:       steps.Input{StepID: "checks", RunDir: runDir, ProjectRoot: worktree, WorkingDir: worktree},
		r:        Runner{Getenv: func(k string) string { return vars[k] }},
		userHome: userHome,
		home:     home,
	}
}

// writeProfile writes the profile of the project demo, with checks.
func writeProfile(t *testing.T, home, worktree string, checks ...string) {
	t.Helper()
	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "inception",
  "context": {"docs": []}, "checks": [`+strings.Join(checks, ", ")+`]}`)
}

// profileSHA is the sha256 a check record keeps of the project's profile as
// it is now.
func (f fixture) profileSHA(t *testing.T) string {
	t.Helper()
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	return p.CheckSHA256()
}

// stub writes an executable sandbox-exec stand-in into a new temporary
// folder.
func stub(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sandbox-exec")
	writeFile(t, path, "#!/bin/sh\n"+script)
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// passthrough runs the command that follows the profile, applying none, so a
// test sees what checks.run does around its checks where the seatbelt can't
// nest.
const passthrough = `while [ "$#" -gt 0 ] && [ "$1" != "-p" ]; do shift; done
shift 2
exec "$@"
`

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// record writes a certification record of check id with status, on the
// worktree's candidate tree, and returns that tree.
func (f fixture) record(t *testing.T, id, status string) string {
	t.Helper()
	head, tree, err := candidate(context.Background(), f.in.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	exit := 0
	if status == StatusFail {
		exit = 1
	}
	dir := filepath.Join(f.in.RunDir, CertDir, tree)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	res := Result{ID: id, Command: "true", Exit: &exit, Status: status, HeadSHA: head, TreeSHA: tree, ProfileSHA256: f.profileSHA(t)}
	if err := writeResult(f.in.RunDir, dir, res); err != nil {
		t.Fatal(err)
	}
	return tree
}

// Apple's tools in /usr/bin add nothing to a check's stderr, also in a check
// home no lookup was cached for (#249): a test that compares stderr exactly
// would fail otherwise. Their lookups are cached in the check home, never in
// the operator's own cache, where another process can drop them.
func TestAppleToolsAddNoStderr(t *testing.T) {
	sandboxtest.Require(t)
	if err := exec.Command("/usr/bin/xcrun", "--find", "git").Run(); err != nil {
		t.Skipf("skipped: this Mac has no developer tools: %v", err)
	}
	var cmds []string
	for _, tool := range []string{"git", "make", "python3", "clang", "c++", "ar", "m4"} {
		cmds = append(cmds, "/usr/bin/"+tool+" --version 2>&1 >/dev/null </dev/null | grep 'cache file'")
	}
	f := setup(t, check("tools", "! { "+strings.Join(cmds, "; ")+`; } | grep . && test -s "$HOME/xcrun_db"`, true, ""))
	if _, err := f.r.Run(context.Background(), f.in); err != nil {
		t.Fatal(err)
	}
	_, tree, err := candidate(context.Background(), f.in.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.in.RunDir, CertDir, tree)
	data, err := os.ReadFile(filepath.Join(dir, "tools.json"))
	if err != nil {
		t.Fatal(err)
	}
	var res Result
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusPass {
		out, _ := os.ReadFile(filepath.Join(dir, "tools.out"))
		t.Errorf("the check is %s, and Apple's tools printed:\n%s", res.Status, out)
	}
}

// A required check with no record, or a failed one, is never a pass (P8):
// checks.require fails, naming each, and passes only once every required
// check, and each the step adds, passed on the candidate tree.
func TestRequireMissingIsNotPass(t *testing.T) {
	t.Parallel()
	f := setup(t, check("go-test", "true", true, ""), check("lint", "true", false, ""))
	f.in.With = map[string]string{"checks": "secret-scan"}

	res, err := f.r.Require(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "go-test missing") ||
		!strings.Contains(res.Outcome.Reason, "secret-scan missing") || strings.Contains(res.Outcome.Reason, "lint") || res.Captures["problems"] != "2" {
		t.Fatalf("no records: %+v; want failed, naming go-test and secret-scan as missing, and not the optional lint", res)
	}

	f.record(t, "go-test", StatusFail)
	f.record(t, "secret-scan", StatusPass)
	if res, err = f.r.Require(context.Background(), f.in); err != nil || res.Outcome.Status != steps.StatusFailed ||
		!strings.Contains(res.Outcome.Reason, "go-test failed (its status is FAIL)") || res.Captures["problems"] != "1" {
		t.Fatalf("go-test failed: %+v, %v; want failed, naming it", res, err)
	}

	f.record(t, "go-test", StatusPass)
	if res, err = f.r.Require(context.Background(), f.in); err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["problems"] != "0" {
		t.Errorf("all passed: %+v, %v; want ok", res, err)
	}

	none := setup(t, check("lint", "true", false, ""))
	if res, err := none.r.Require(context.Background(), none.in); err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "no check is required") {
		t.Errorf("no required check: %+v, %v; want failed", res, err)
	}
}

// A check that passed on another tree is stale once the worktree changes,
// untracked files included, and is refused, naming the tree it ran on.
func TestStaleTreeRefused(t *testing.T) {
	t.Parallel()
	f := setup(t, check("go-test", "true", true, ""))
	ranOn := f.record(t, "go-test", StatusPass)
	if res, err := f.r.Require(context.Background(), f.in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("same tree: %+v, %v; want ok", res, err)
	}

	writeFile(t, filepath.Join(f.in.ProjectRoot, "new.go"), "package demo\n")
	res, err := f.r.Require(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "go-test stale") || !strings.Contains(res.Outcome.Reason, ranOn) || res.Captures["tree_sha"] == ranOn {
		t.Fatalf("changed tree: %+v; want failed, go-test stale, naming %s", res, ranOn)
	}

	// A record copied into the new tree's folder still names the old tree.
	tree := res.Captures["tree_sha"]
	data, err := os.ReadFile(filepath.Join(f.in.RunDir, CertDir, ranOn, "go-test.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.in.RunDir, CertDir, tree, "go-test.json"), string(data))
	if res, err := f.r.Require(context.Background(), f.in); err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "go-test stale") {
		t.Errorf("a copied record: %+v, %v; want failed, go-test stale", res, err)
	}
}

// A record made under another profile is stale on the same tree: the check's
// command may have changed, or a check skipped as not applicable may now
// apply.
func TestRequireStaleAfterProfileChange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, before, after, status string }{
		{"a changed command", check("go-test", "true", true, ""), check("go-test", "go test ./...", true, ""), StatusPass},
		{"a check made applicable", check("go-test", "true", true, `, "not_applicable_reason": "nothing to test yet"`), check("go-test", "true", true, ""), StatusNotApplicable},
	} {
		f := setup(t, c.before)
		f.record(t, "go-test", c.status)
		if res, err := f.r.Require(context.Background(), f.in); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("%s, before: %+v, %v; want ok", c.name, res, err)
		}
		old := f.profileSHA(t)
		writeProfile(t, f.home, f.in.ProjectRoot, c.after)
		res, err := f.r.Require(context.Background(), f.in)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "go-test stale") ||
			!strings.Contains(res.Outcome.Reason, old) || !strings.Contains(res.Outcome.Reason, f.profileSHA(t)) {
			t.Errorf("%s, after: %+v; want failed, go-test stale, naming both profiles' sha256", c.name, res)
		}
	}
}

// A check that changes the worktree certifies nothing: it is FAIL on the tree
// it started on, and no later check runs, so a later check that puts the
// worktree back can't make the earlier results count on that tree.
func TestCheckChangingTheWorktreeCertifiesNothing(t *testing.T) {
	t.Parallel()
	f := setup(t, check("dirty", "printf changed > README.md", true, ""), check("restore", `printf 'readme\n' > README.md`, true, ""))
	f.r.Exe = stub(t, passthrough)
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	out := res.Output.(RunOutput)
	if len(out.Checks) != 2 || out.Checks[0].Status != StatusPass || out.Checks[1].Status != StatusFail || !strings.Contains(out.Checks[1].Next, "changed the worktree") || res.Captures["failed_ids"] != "dirty" {
		t.Fatalf("checks.run: %+v; want secret-scan PASS, dirty FAIL, saying it changed the worktree, and restore not run", res)
	}
	// Put the worktree back, as restore would have.
	writeFile(t, filepath.Join(f.in.ProjectRoot, "README.md"), "readme\n")
	req, err := f.r.Require(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	if req.Captures["tree_sha"] != out.TreeSHA || req.Outcome.Status != steps.StatusFailed ||
		!strings.Contains(req.Outcome.Reason, "dirty failed") || !strings.Contains(req.Outcome.Reason, "restore missing") {
		t.Errorf("checks.require on the first tree %s: %+v; want failed, dirty failed and restore missing", out.TreeSHA, req)
	}
}

// A check whose profile entry names go-test-json has its skipped tests
// counted and named in its result, the line the readiness comment shows and
// the run's last certification, with its log as text; a check that names no
// format, or whose output can't be read that way, has them unknown, never
// none (#289).
func TestSkippedTestsKnownOrUnknown(t *testing.T) {
	t.Parallel()
	const events = `printf '%s\n' '{"Action":"output","Package":"p/a","Test":"TestSeatbelt","Output":"--- SKIP: TestSeatbelt\n"}' ` +
		`'{"Action":"skip","Package":"p/a","Test":"TestSeatbelt"}' '{"Action":"pass","Package":"p/a","Test":"TestRan"}'`
	f := setup(t,
		check("go-test", events, true, `, "skips": "go-test-json"`),
		check("plain", events, true, ""),
		check("text", "echo ok", true, `, "skips": "go-test-json"`))
	f.r.Exe = stub(t, passthrough)
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	out := res.Output.(RunOutput)
	want := map[string]string{
		"go-test": "1 test skipped: TestSeatbelt (p/a)",
		"plain":   "skipped tests unknown: the check names no format of its output to read them from",
		"text":    "skipped tests unknown: its output holds no `go test -json` event to read them from",
	}
	for _, o := range out.Checks {
		switch {
		case o.ID == secretscan.CheckID && o.Skipped != nil:
			t.Errorf("the secret scan has skipped tests %+v; it runs no test", o.Skipped)
		case o.ID != secretscan.CheckID && (o.Skipped == nil || o.Skipped.String() != want[o.ID]):
			t.Errorf("checks.run's %s says %v, want %q", o.ID, o.Skipped, want[o.ID])
		}
	}
	log, err := os.ReadFile(filepath.Join(f.in.RunDir, CertDir, out.TreeSHA, "go-test.out"))
	if err != nil {
		t.Fatal(err)
	}
	if string(log) != "--- SKIP: TestSeatbelt\n" {
		t.Errorf("go-test's log is %q, want the tests' output as text", log)
	}
	found, problems, err := f.r.Certify(f.in.RunDir, out.TreeSHA)
	if err != nil || len(problems) != 0 {
		t.Fatalf("Certify: %v, %v", problems, err)
	}
	for _, x := range found {
		if x.ID != secretscan.CheckID && !strings.Contains(x.Line(), "; "+want[x.ID]+";") {
			t.Errorf("the readiness line of %s is %q, want it to say %q", x.ID, x.Line(), want[x.ID])
		}
	}
	tree, recorded := LastCertified(f.in.RunDir)
	if tree != out.TreeSHA || len(recorded) != 4 || recorded[0].ID != secretscan.CheckID {
		t.Fatalf("LastCertified = %s, %+v; want the 4 checks on %s, the secret scan first", tree, recorded, out.TreeSHA)
	}
	for _, r := range recorded[1:] {
		if r.Line() != r.ID+": PASS; "+want[r.ID] {
			t.Errorf("status shows %q, want %q", r.Line(), r.ID+": PASS; "+want[r.ID])
		}
	}
}

// The secret scan always runs, with no entry in the profile: a planted secret,
// even in a file git doesn't track yet, parks the run before any other check
// runs (J3.11) and fails checks.require, and its park, record and output name
// the place, never the value.
func TestSecretScanAlwaysRuns(t *testing.T) {
	t.Parallel()
	// Put together so that this file is no hit.
	planted := "hunter2" + "hunter2"
	text := "a: 1\npassword: " + planted + "\n"
	f := setup(t, check("go-test", "true", true, ""))
	f.r.Exe = stub(t, passthrough)
	f.in.With = map[string]string{"checks": secretscan.CheckID}
	ctx := context.Background()

	file := filepath.Join(f.in.ProjectRoot, "conf.yaml")
	writeFile(t, file, text)
	res, err := f.r.Run(ctx, f.in)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.in.RunDir, CertDir, res.Captures["tree_sha"])
	printed, err := os.ReadFile(filepath.Join(dir, "secret-scan.out"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := os.ReadFile(filepath.Join(dir, "secret-scan.json"))
	if err != nil {
		t.Fatal(err)
	}
	park, ok := res.Output.(secretscan.Park)
	if res.Outcome.Status != steps.StatusBlocked || !strings.HasPrefix(res.Outcome.Reason, secretscan.Findings+":") || !strings.Contains(res.Outcome.Reason, "conf.yaml:2") ||
		!strings.Contains(res.Outcome.Next, "prodcaptain secret-scan review run-1 <path>:<line> threat|false-positive") ||
		!ok || park.Places() != "conf.yaml:2" || park.Findings[0].State != secretscan.StateUndecided || string(printed) != "conf.yaml:2\n" {
		t.Errorf("checks.run: %+v, output %q; want parked on conf.yaml:2, undecided", res, printed)
	}
	if _, err := os.Stat(filepath.Join(dir, "go-test.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("go-test ran on a tree the scan parked on: %v", err)
	}
	if all, _ := json.Marshal(res); strings.Contains(string(all)+string(rec), planted) {
		t.Errorf("the result %s or the record %s holds the planted value", all, rec)
	}
	if res, err := f.r.Require(ctx, f.in); err != nil || res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "secret-scan failed") {
		t.Errorf("checks.require: %+v, %v; want failed, naming secret-scan", res, err)
	}

	writeFile(t, file, "a: 1\n")
	if res, err := f.r.Run(ctx, f.in); err != nil || res.Captures["failed"] != "0" {
		t.Fatalf("removed: %+v, %v; want every check passed", res, err)
	}
	if res, err := f.r.Require(ctx, f.in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("removed: %+v, %v; want ok", res, err)
	}
}

// The scan of a run takes the allow list where its branch left the base: an
// entry there accepts its line, and the record says so. One the run adds, on
// disk or in a commit of its branch, accepts nothing.
func TestSecretScanTakesTheBasesAllowList(t *testing.T) {
	t.Parallel()
	planted := "hunter2" + "hunter2"
	hit := "password: " + planted + "\n"
	f := setup(t, check("go-test", "true", true, ""))
	f.r.Exe = stub(t, passthrough)
	ctx := context.Background()
	root := f.in.ProjectRoot
	writeFile(t, filepath.Join(f.in.RunDir, "delivery.json"), `{"branch": "feat/x", "base": "main"}`)
	commit := func(message string) {
		t.Helper()
		gittest.Git(t, root, "add", "-A")
		gittest.Git(t, root, "commit", "-q", "-m", message)
	}
	accept := func(place string) {
		t.Helper()
		if _, added, err := secretscan.Allow(ctx, root, place); err != nil || !added {
			t.Fatalf("allow %s: %v, %v", place, added, err)
		}
	}
	scan := func(name, failed, want string) {
		t.Helper()
		res, err := f.r.Run(ctx, f.in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tree := res.Captures["tree_sha"]
		out, err := os.ReadFile(filepath.Join(f.in.RunDir, CertDir, tree, "secret-scan.out"))
		if err != nil || res.Captures["failed"] != failed || string(out) != want {
			t.Errorf("%s: failed %s, output %q, %v; want failed %s and %q", name, res.Captures["failed"], out, err, failed, want)
		}
		if parked := res.Outcome.Status == steps.StatusBlocked; parked != (failed != "0") {
			t.Errorf("%s: %+v; want parked only on a hit", name, res.Outcome)
		}
	}

	writeFile(t, filepath.Join(root, "dev.yaml"), hit)
	commit("a hit on the base")
	gittest.Git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	gittest.Git(t, root, "switch", "-q", "-c", "feat/x")
	scan("a hit of the base", "1", "dev.yaml:1\n")

	accept("dev.yaml:1")
	scan("accepted on disk by the run", "1", "dev.yaml:1\n")
	commit("accepted by the run")
	scan("accepted in a commit of the run", "1", "dev.yaml:1\n")

	gittest.Git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	scan("accepted on the base", "0", "accepted in .secret-scan-allow: dev.yaml:1\n")

	writeFile(t, filepath.Join(root, "new.yaml"), hit)
	scan("a new hit", "1", "new.yaml:1\naccepted in .secret-scan-allow: dev.yaml:1\n")
}

// The operator's review of a run's findings (J3.11, #322): each finding is
// decided on its own, a rescan keeps each decision on its unchanged line and
// shows a changed one undecided, and only an entry origin's base branch holds
// clears a false positive, never one in the worktree or on the run's branch.
// Once the threat is removed and the entry merged, the rescan passes and the
// other checks run: the run recovers without being abandoned. No file of the
// run folder holds a matched value.
func TestSecretScanReview(t *testing.T) {
	t.Parallel()
	planted, other := "hunter2"+"hunter2", "swordfish"+"swordfish"
	f := setup(t, check("go-test", "true", true, ""))
	f.r.Exe = stub(t, passthrough)
	ctx := context.Background()
	root := f.in.ProjectRoot
	remote := gittest.Bare(t)
	gittest.Git(t, root, "remote", "add", "origin", remote)
	gittest.Git(t, root, "push", "-q", "-u", "origin", "main")
	gittest.Git(t, root, "switch", "-q", "-c", "feat/x")
	writeFile(t, filepath.Join(f.in.RunDir, "delivery.json"), `{"branch": "feat/x", "base": "main"}`)
	// Put together with spaces, so that this file is no hit.
	hit := "password: " + planted + "\n"
	changed := "password: " + other + "\n"
	writeFile(t, filepath.Join(root, "a.yaml"), hit)
	writeFile(t, filepath.Join(root, "b.yaml"), "x: 1\n"+hit)

	run := func(name string) (steps.Result, map[string]string) {
		t.Helper()
		res, err := f.r.Run(ctx, f.in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		states := map[string]string{}
		if p, ok := res.Output.(secretscan.Park); ok {
			for _, x := range p.Findings {
				states[x.Place()] = x.State
			}
		}
		return res, states
	}
	parked := func(name string, want map[string]string) {
		t.Helper()
		res, states := run(name)
		if res.Outcome.Status != steps.StatusBlocked || !maps.Equal(states, want) {
			t.Errorf("%s: %+v, findings %v; want parked with %v", name, res.Outcome, states, want)
		}
		if _, err := os.Stat(filepath.Join(f.in.RunDir, CertDir, res.Captures["tree_sha"], "go-test.json")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: go-test ran while the scan parked the run", name)
		}
	}

	parked("both found", map[string]string{"a.yaml:1": "undecided", "b.yaml:2": "undecided"})
	if _, _, err := secretscan.Decide(f.in.RunDir, "a.yaml:1", secretscan.Threat, time.Now()); err != nil {
		t.Fatal(err)
	}
	review, _, err := secretscan.Decide(f.in.RunDir, "b.yaml:2", secretscan.FalsePositive, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := review.Find("b.yaml:2")
	// Mixed decisions, kept by the rescan, which fetches origin/main for the
	// false positive's entry; an entry on the worktree's disk, as the
	// operator's own `secret-scan allow` would write it, accepts nothing.
	writeFile(t, filepath.Join(root, secretscan.AllowFile), fp.Entry()+"\n")
	parked("decided, entry uncommitted", map[string]string{"a.yaml:1": "remediate", "b.yaml:2": "pending"})
	gittest.Git(t, root, "add", "-A")
	gittest.Git(t, root, "commit", "-q", "-m", "the run's own entry")
	parked("entry on the run's branch", map[string]string{"a.yaml:1": "remediate", "b.yaml:2": "pending"})

	// A changed line is a new finding, reviewed again.
	writeFile(t, filepath.Join(root, "a.yaml"), changed)
	parked("a.yaml changed", map[string]string{"a.yaml:1": "undecided", "b.yaml:2": "pending"})

	// The operator merges the entry into origin/main, and removes the threat.
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, "", "clone", "-q", remote, clone)
	writeFile(t, filepath.Join(clone, secretscan.AllowFile), fp.Entry()+"\n")
	gittest.Git(t, clone, "add", "-A")
	gittest.Git(t, clone, "commit", "-q", "-m", "accept a false positive")
	gittest.Git(t, clone, "push", "-q", "origin", "main")
	parked("entry merged, threat still there", map[string]string{"a.yaml:1": "undecided"})
	writeFile(t, filepath.Join(root, "a.yaml"), "password: $FROM_ENV\n")
	res, states := run("recovered")
	if res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" || len(states) != 0 {
		t.Fatalf("recovered: %+v, captures %v; want every check passed", res.Outcome, res.Captures)
	}
	f.in.With = map[string]string{"checks": secretscan.CheckID}
	if res, err := f.r.Require(ctx, f.in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Errorf("checks.require after the recovery: %+v, %v; want ok", res.Outcome, err)
	}

	err = filepath.WalkDir(f.in.RunDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && (strings.Contains(string(data), planted) || strings.Contains(string(data), other)) {
			t.Errorf("%s holds a matched value", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A profile can't replace the secret scan with a check of its own.
func TestSecretScanIDReserved(t *testing.T) {
	t.Parallel()
	f := setup(t, check("Secret-Scan", "true", true, ""))
	if res, err := f.r.Run(context.Background(), f.in); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("checks.run: %+v, %v; want the ID refused as reserved", res, err)
	}
}

// A sandbox that applies a trivial profile but refuses a check's own runs no
// check: checks.run parks the run as blocked, with the fix, and prodcaptain
// check refuses, and neither records the check as failed.
func TestCheckProfileRefused(t *testing.T) {
	t.Parallel()
	f := setup(t, check("go-test", "true", true, ""))
	// A check's profile has its paths as -D parameters; the trivial one has
	// none.
	f.r.Exe = stub(t, `case "$1" in -D) echo "sandbox-exec: the profile is refused" >&2; exit 65 ;; esac
`+passthrough)
	if err := sandbox.Probe(context.Background(), f.r.Exe); err != nil {
		t.Fatalf("the trivial profile: %v; want it applied", err)
	}
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "the profile is refused") || !strings.Contains(res.Outcome.Next, "can't nest") {
		t.Fatalf("checks.run: %+v, %v; want blocked, with sandbox-exec's refusal and the fix", res, err)
	}
	if _, err := os.Stat(filepath.Join(f.in.RunDir, CertDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("records: %v; want none", err)
	}

	gitDir, err := claim.GitDir(f.in.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, "run-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.r.Agent(context.Background(), f.in.ProjectRoot, "go-test"); !errors.Is(err, ErrSandboxUnavailable) || !strings.Contains(err.Error(), "can't nest") {
		t.Errorf("prodcaptain check: %v; want a refusal, as the sandbox can't run, with the fix", err)
	}
	if _, err := os.Stat(filepath.Join(f.in.RunDir, AgentDir, "go-test.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the agent's record: %v; want none", err)
	}
}

// A certification check runs in the sandbox: it reads and writes its
// worktree and its check home, which is HOME, but a planted gh sign-in in the
// operator's home can't be read.
func TestCheckReadsGhConfigDenied(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	// The worktree is <home>/projects/demo, so ../../.config/gh is the
	// operator's gh sign-in.
	f := setup(t,
		check("gh", "cat ../../.config/gh/hosts.yml", true, ""),
		check("worktree", `cat README.md && printf x > built.txt && test "$PRODCAPTAIN_IN_SANDBOX" = 1 && printf x > "$HOME/cache"`, true, ""),
		check("skipped", "false", true, `, "not_applicable_reason": "no docs here"`))
	writeFile(t, filepath.Join(f.userHome, ".config", "gh", "hosts.yml"), "github.com:\n  oauth_token: planted-token\n")
	// built.txt is a build output git ignores, so writing it leaves the
	// candidate tree as it was.
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".git", "info", "exclude"), "built.txt\n")
	checkHome := sandbox.CheckHome(f.home, "demo")

	res, err := f.r.Run(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	out := res.Output.(RunOutput)
	got := map[string]string{}
	printed := map[string]string{}
	for _, c := range out.Checks {
		got[c.ID] = c.Status
		if c.Output != "" {
			data, _ := os.ReadFile(c.Output)
			printed[c.ID] = string(data)
		}
	}
	if res.Outcome.Status != steps.StatusOK || got["gh"] != StatusFail || got["worktree"] != StatusPass || got["skipped"] != StatusNotApplicable ||
		res.Captures["failed"] != "1" || res.Captures["failed_ids"] != "gh" {
		t.Fatalf("checks.run: %+v, statuses %v, outputs %q; want gh FAIL, worktree PASS, skipped NOT_APPLICABLE", res, got, printed)
	}
	ghOut, err := os.ReadFile(filepath.Join(f.in.RunDir, CertDir, out.TreeSHA, "gh.out"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ghOut), "planted-token") || !strings.Contains(string(ghOut), "Operation not permitted") {
		t.Errorf("gh's output %q; want the read refused, and no token", ghOut)
	}
	if _, err := os.Stat(filepath.Join(checkHome, "cache")); err != nil {
		t.Errorf("the check home: %v; want the check's cache written in it", err)
	}
	for _, id := range []string{"gh", "worktree", "skipped"} {
		if _, err := readResult(f.in.RunDir, filepath.Join(f.in.RunDir, CertDir, out.TreeSHA, id+".json")); err != nil {
			t.Errorf("record of %s: %v", id, err)
		}
	}
}

// With no network: true, a check that reaches the network fails, and its next
// action names network: true.
func TestNetworkDeniedByDefault(t *testing.T) {
	t.Parallel()
	sandboxtest.Require(t)
	// -v: without it, nc prints nothing when the connection fails.
	f := setup(t, check("deps", "/usr/bin/nc -v -z -G 3 -w 3 1.1.1.1 443", true, ""))
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	out := res.Output.(RunOutput)
	printed, _ := os.ReadFile(filepath.Join(f.in.RunDir, CertDir, out.TreeSHA, "deps.out"))
	if len(out.Checks) != 2 || out.Checks[1].Status != StatusFail || out.Checks[1].Next != NetworkHint || !strings.Contains(res.Captures["next"], "network: true") ||
		!strings.Contains(string(printed), "Operation not permitted") {
		t.Errorf("checks.run: %+v, the check printed %q; want deps FAIL on the sandbox's denial, with the next action naming network: true", res, printed)
	}
}

// The network hint is given for what failed connections and lookups print,
// and not for any other failure.
func TestNetworkFailureHint(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		output string
		want   bool
	}{
		{"go: downloading x\ndial tcp: lookup proxy.golang.org: no such host", true},
		{"nc: connectx to 1.1.1.1 port 443 (tcp) failed: Operation not permitted", true},
		{"npm error code ENOTFOUND", true},
		{"Caused by: java.net.UnknownHostException: services.gradle.org", true},
		{"curl: (6) Could not resolve host: example.com", true},
		{"curl: (7) Failed to connect to 1.1.1.1 port 443 after 0 ms: Couldn't connect to server", true},
		{"--- FAIL: TestX\n    x_test.go:9: got 1, want 2", false},
		{"open /x: operation not permitted", false},
		{"listen tcp 127.0.0.1:0: bind: operation not permitted", true},
		{"Error: listen EPERM: operation not permitted 127.0.0.1", true},
		{"listen unix /tmp/s: bind: operation not permitted", false},
	} {
		if got := networkFailure(c.output); got != c.want {
			t.Errorf("networkFailure(%q) = %v; want %v", c.output, got, c.want)
		}
	}
}

// A setup diagnosis stands only when its repair changes the result.
func TestSetupDiagnosisStands(t *testing.T) {
	t.Parallel()
	gradle := "java.net.UnknownHostException: services.gradle.org"
	setup := classifyOutput(gradle, false)
	if setup.Class != ClassSetup || setup.Why == "" {
		t.Errorf("classifyOutput(gradle) = %+v; want setup with a reason", setup)
	}
	if c := classifyOutput("--- FAIL: TestX\n x_test.go:9: got 1, want 2", false); c.Class != ClassCode {
		t.Errorf("a failing assertion = %+v; want code", c)
	}
	assertion := "--- FAIL: TestDial\n x_test.go:9: want error no such host, got nil"
	if c := Stands(setup, true, assertion, false); c.Class != ClassCode {
		t.Errorf("same failure after repair, mentioning a network error: %+v; want code", c)
	}
	if c := Stands(setup, true, "ok", false); c.Class != ClassSetup {
		t.Errorf("repair changed the result: %+v; want setup", c)
	}
}

// Where the seatbelt can't apply, checks.run runs nothing and parks the run,
// with the fix.
func TestRunBlockedWithoutSandbox(t *testing.T) {
	t.Parallel()
	f := setup(t, check("go-test", "true", true, ""))
	f.r.Exe = filepath.Join(t.TempDir(), "missing-sandbox-exec")
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Next, "can't nest") {
		t.Fatalf("no seatbelt: %+v, %v; want blocked with the fix", res, err)
	}
	if _, err := os.Stat(filepath.Join(f.in.RunDir, CertDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("records: %v; want none", err)
	}
}

// prodcaptain check runs one check for the run that holds the worktree, and
// records it under agent-checks/, never as delivery evidence. It refuses
// inside the sandbox, where no run holds the worktree, and an unknown check.
func TestAgentCheck(t *testing.T) {
	t.Parallel()
	f := setup(t, check("go-test", "true", true, ""), check("docs", "false", false, `, "not_applicable_reason": "no docs"`))
	ctx := context.Background()

	if _, _, err := f.r.Agent(ctx, f.in.ProjectRoot, "go-test"); err == nil || !strings.Contains(err.Error(), "no run holds") {
		t.Fatalf("no claim: %v; want a refusal", err)
	}
	gitDir, err := claim.GitDir(f.in.ProjectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := claim.Take(gitDir, "run-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.r.Agent(ctx, f.in.ProjectRoot, "nope"); err == nil || !strings.Contains(err.Error(), "go-test, docs") {
		t.Errorf("unknown check: %v; want an error listing the checks", err)
	}
	nested := f.r
	nested.Getenv = func(k string) string {
		if k == sandbox.EnvInSandbox {
			return "1"
		}
		return f.r.Getenv(k)
	}
	if _, _, err := nested.Agent(ctx, f.in.ProjectRoot, "go-test"); err == nil || !strings.Contains(err.Error(), "can't nest") {
		t.Errorf("inside the sandbox: %v; want a refusal", err)
	}

	rec, path, err := f.r.Agent(ctx, f.in.ProjectRoot, "docs")
	if err != nil || rec.Status != StatusNotApplicable || path != filepath.Join(f.in.RunDir, AgentDir, "docs.json") {
		t.Fatalf("not applicable: %+v at %s, %v; want NOT_APPLICABLE under agent-checks/", rec, path, err)
	}
	var stored map[string]any
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &stored)
	}
	if err != nil || stored["delivery_evidence"] != false {
		t.Errorf("record %s (%v); want delivery_evidence false", data, err)
	}

	sandboxtest.Require(t)
	rec, _, err = f.r.Agent(ctx, f.in.ProjectRoot, "go-test")
	if err != nil || rec.Status != StatusPass || rec.DeliveryEvidence {
		t.Errorf("go-test: %+v, %v; want PASS, not evidence", rec, err)
	}
	if _, err := os.Stat(filepath.Join(f.in.RunDir, CertDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("certification records: %v; want none from an agent's check", err)
	}
}
