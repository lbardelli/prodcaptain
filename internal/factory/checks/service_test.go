package checks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/lima/limatest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// A check's own sandbox lets a test bind a socket only under its temporary
// folder (sandboxtest.SocketRoot).
func init() {
	socketRoot = sandboxtest.SocketRoot()
	lima.UseProbeListener(limatest.NoPort)
}

// envOf is the environment an access gives, as getenv reads it.
func envOf(env []string) func(string) string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

// startService serves the fixture run's check service until the test ends.
func (f fixture) startService(t *testing.T) *Service {
	t.Helper()
	s, err := StartService(f.in.RunDir, f.in.ProjectRoot, f.r, io.Discard, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// refused reports whether err is the service's refusal, saying why.
func refused(err error, why string) bool {
	var ref *lima.Refusal
	return errors.As(err, &ref) && strings.Contains(ref.Reason, "refused") && strings.Contains(ref.Reason, why)
}

// The check service runs a check only for the edit step that is running,
// with its token: the agent gets the output, as it comes, and the exit
// status, in a record that is not evidence. A request from another run, with
// another step's token, from an earlier step, or after the step ended, is
// refused and recorded. With no runtime, exec is refused with a next action.
func TestServiceAcceptsOnlyTheRunningEditStep(t *testing.T) {
	t.Parallel()
	f := setup(t, check("unit", "echo unit-out; exit 3", true, ""))
	f.r.Exe = stub(t, passthrough)
	s := f.startService(t)
	ctx := context.Background()
	idle := envOf([]string{model.EnvCheckSocket + "=" + s.Socket(), model.EnvCheckRun + "=run-1", model.EnvCheckStep + "=implement", model.EnvCheckToken + "=guess"})
	if _, err := Ask(ctx, idle, KindCheck, "unit", nil, io.Discard); !refused(err, "no edit step") {
		t.Fatalf("before any step: %v; want a refusal", err)
	}
	if _, err := Ask(ctx, func(string) string { return "" }, KindCheck, "unit", nil, io.Discard); !errors.Is(err, ErrNoService) {
		t.Errorf("with no service: %v; want ErrNoService", err)
	}

	implement, err := s.Access(ctx, "implement", "claude")
	if err != nil || implement.Socket != s.Socket() {
		t.Fatalf("Access = %+v, %v; want the service's socket", implement, err)
	}
	var out strings.Builder
	reply, err := Ask(ctx, envOf(implement.Env), KindCheck, "unit", nil, &out)
	if err != nil || reply.Status != StatusFail || reply.Exit == nil || *reply.Exit != 3 || !strings.Contains(out.String(), "unit-out") {
		t.Fatalf("Ask = %+v, %v, output %q; want the check's FAIL with exit 3 and its output", reply, err, out.String())
	}
	var rec map[string]any
	data, err := os.ReadFile(reply.Record)
	if err == nil {
		err = json.Unmarshal(data, &rec)
	}
	if err != nil || reply.Record != filepath.Join(f.in.RunDir, AgentDir, "unit.json") || rec["delivery_evidence"] != false {
		t.Errorf("record %s %s (%v); want agent-checks/unit.json, never evidence", reply.Record, data, err)
	}

	// Another run, or a token that isn't the step's, is refused.
	forged := append(slices.Clone(implement.Env), model.EnvCheckToken+"=forged")
	if _, err := Ask(ctx, envOf(forged), KindCheck, "unit", nil, io.Discard); !refused(err, "not that step's") {
		t.Errorf("a forged token: %v; want a refusal", err)
	}
	other := append(slices.Clone(implement.Env), model.EnvCheckRun+"=run-2")
	if _, err := Ask(ctx, envOf(other), KindCheck, "unit", nil, io.Discard); !refused(err, "this is run run-1") {
		t.Errorf("another run's request: %v; want a refusal", err)
	}
	// The next step's access revokes the earlier one's; its end revokes its
	// own.
	repair, err := s.Access(ctx, "checks/repair", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Ask(ctx, envOf(implement.Env), KindCheck, "unit", nil, io.Discard); !refused(err, "(checks/repair)") {
		t.Errorf("an earlier step's token: %v; want a refusal", err)
	}
	if _, err := Ask(ctx, envOf(repair.Env), KindExec, "", []string{"make", "test"}, io.Discard); err == nil || !strings.Contains(err.Error(), "no runtime") {
		t.Errorf("exec with no runtime: %v; want it refused", err)
	}
	implement.End() // an earlier step's end leaves the next step's access
	if _, err := Ask(ctx, envOf(repair.Env), KindCheck, "unit", nil, io.Discard); err != nil {
		t.Errorf("after an earlier step's end: %v; want the running step's request run", err)
	}
	repair.End()
	if _, err := Ask(ctx, envOf(repair.Env), KindCheck, "unit", nil, io.Discard); !refused(err, "no edit step") {
		t.Errorf("after the step ended: %v; want a refusal", err)
	}
	lines, err := os.ReadFile(filepath.Join(f.in.RunDir, AgentDir, RefusedFile))
	if n := strings.Count(string(lines), "\n"); err != nil || n != 5 {
		t.Errorf("%s has %d lines (%v); want each of the 5 refusals recorded:\n%s", RefusedFile, n, err, lines)
	}
}

// ADR-025: a device operation runs only for a platform of the profile's
// mobile checks, so a project with none has no device. A mobile check's own
// grant runs device operations alone, on its own devices, and ends with the
// check.
func TestServiceDeviceRequests(t *testing.T) {
	t.Parallel()
	f := setup(t, check("unit", "true", true, ""))
	s := f.startService(t)
	ctx := context.Background()
	implement, err := s.Access(ctx, "implement", "claude")
	if err != nil {
		t.Fatal(err)
	}
	defer implement.End()
	if _, err := Ask(ctx, envOf(implement.Env), KindDevice, "ios", []string{"info"}, io.Discard); err == nil || !strings.Contains(err.Error(), "no mobile check") {
		t.Errorf("a device request in a project with no mobile check: %v; want it refused", err)
	}
	env, end, err := s.checkGrant(profile.Check{ID: "ios-smoke", Devices: []string{"ios"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Ask(ctx, envOf(env), KindCheck, "unit", nil, io.Discard); !refused(err, "only for device operations") {
		t.Errorf("a check's grant asking for a check: %v; want a refusal", err)
	}
	if _, err := Ask(ctx, envOf(env), KindDevice, "android", []string{"info"}, io.Discard); err == nil || !strings.Contains(err.Error(), "may use the ios device, not android") {
		t.Errorf("a check's grant on another platform: %v; want a refusal", err)
	}
	forged := append(slices.Clone(env), model.EnvCheckToken+"=forged")
	if _, err := Ask(ctx, envOf(forged), KindDevice, "ios", []string{"info"}, io.Discard); !refused(err, "not that check's") {
		t.Errorf("a forged check token: %v; want a refusal", err)
	}
	end()
	if _, err := Ask(ctx, envOf(env), KindDevice, "ios", []string{"info"}, io.Discard); !refused(err, "does not come from the edit step") {
		t.Errorf("after the check ended: %v; want a refusal", err)
	}
}

// A Codex step is given the service only once the Codex socket probe has
// passed with the run's pinned Codex; when it can't, the step is refused,
// with how to run it on Claude.
func TestServiceRefusesCodexWithoutAProbe(t *testing.T) {
	t.Parallel()
	f := setup(t, check("unit", "true", true, ""))
	s := f.startService(t)
	if _, err := s.Access(context.Background(), "implement", "codex"); err == nil || !strings.Contains(err.Error(), "Codex sandbox probe failed") ||
		!strings.Contains(err.Error(), "--provider claude") {
		t.Errorf("Access for Codex with no recorded Codex: %v; want the step refused", err)
	}
	if _, err := s.Access(context.Background(), "implement", "claude"); err != nil {
		t.Errorf("Access for Claude: %v; want it given", err)
	}
}

// runtimeProfile is the demo profile with a Lima runtime, which it allows,
// a database reset task that runs in it, and a sql check in it whose setup
// is that reset.
func (f fixture) runtimeProfile(t *testing.T, sql string) {
	t.Helper()
	w, _ := json.Marshal(f.in.ProjectRoot)
	q, _ := json.Marshal(sql)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "inception",
  "context": {"docs": []}, "runtime": {"kind": "lima"}, "permissions": {"uses": ["runtime"]},
  "tasks": [{"id": "db-reset", "command": "echo reset >> resets.log", "timeout_s": 60, "runtime": true}],
  "checks": [{"id": "sql", "command": `+string(q)+`, "required": true, "timeout_s": 60, "runtime": true, "setup": ["db-reset"]}]}`)
}

// withLimactl makes the fixture's runner use the limactl stub.
func (f *fixture) withLimactl(t *testing.T) *limatest.Stub {
	t.Helper()
	stub := limatest.New(t, lima.InstanceName("demo"))
	base := f.r.Getenv
	f.r.Getenv = func(k string) string {
		if k == lima.EnvLimactl {
			return stub.Path
		}
		return base(k)
	}
	return stub
}

// An agent's task and exec command run in the project's VM, through the
// service, which starts the VM at its first use; an agent's runtime check
// runs there with no setup task. Certification first removes what commands
// wrote in the VM, then runs the check's setup task, on the candidate tree
// alone: a check that passed only on a file exec wrote fails there, then
// passes once the tree holds the fix. The run's cleanup stops the VM it
// started.
func TestRuntimeChecksTasksAndExec(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.runtimeProfile(t, "grep -q fixed status.txt")
	stub := f.withLimactl(t)
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".gitignore"), "resets.log\nstatus.txt\n.prodcaptain/\n")
	writeFile(t, filepath.Join(f.in.ProjectRoot, "status.txt"), "broken\n")
	s := f.startService(t)
	ctx := context.Background()
	access, err := s.Access(ctx, "implement", "claude")
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(access.Env)
	var out strings.Builder
	if reply, err := Ask(ctx, env, KindCheck, "sql", nil, &out); err != nil || reply.Status != StatusFail || reply.Exit == nil || *reply.Exit != 1 {
		t.Fatalf("the sql check before the fix: %+v, %v (%s); want it failed in the VM", reply, err, out.String())
	}
	if _, err := os.Stat(filepath.Join(f.in.ProjectRoot, "resets.log")); err == nil {
		t.Error("an agent's check ran its setup task; the agent runs tasks itself")
	}
	if reply, err := Ask(ctx, env, KindTask, "db-reset", nil, io.Discard); err != nil || reply.Status != StatusPass ||
		reply.Record != filepath.Join(f.in.RunDir, AgentDir, "task-db-reset.json") {
		t.Fatalf("the task: %+v, %v; want it passed, recorded as task-db-reset", reply, err)
	}
	out.Reset()
	if reply, err := Ask(ctx, env, KindExec, "", []string{"sh", "-c", "echo fixed > status.txt; echo done"}, &out); err != nil || reply.Status != StatusPass || !strings.Contains(out.String(), "done") {
		t.Fatalf("exec: %+v, %v (%s); want it run in the VM", reply, err, out.String())
	}
	if reply, err := Ask(ctx, env, KindCheck, "sql", nil, io.Discard); err != nil || reply.Status != StatusPass {
		t.Fatalf("the sql check after the fix: %+v, %v; want it passed", reply, err)
	}
	probes := 0
	for _, g := range stub.Guest(t) {
		if g == "probe" {
			probes++
		}
	}
	if guest := stub.Guest(t); !slices.Equal(guest[:2], []string{"pull", "probe"}) || probes != 1 {
		t.Errorf("the guest got %q; want the VM created and probed once, then reused", guest)
	}
	access.End()

	// Certification: what commands wrote goes first, status.txt, which only
	// exec wrote, and the agent's resets.log among it; then the setup task,
	// then the check, which fails without the file.
	n := len(stub.Guest(t))
	res, err := f.r.Run(ctx, f.in)
	if err != nil || res.Captures["failed"] != "1" || res.Captures["failed_ids"] != "sql" {
		t.Fatalf("checks.run = %+v, %v; want the sql check failed on the candidate tree, which lacks the file exec wrote", res, err)
	}
	if guest := stub.Guest(t)[n:]; len(guest) < 3 || !slices.Equal(guest[:3], []string{"sync", "clean", "sync"}) {
		t.Errorf("certification sent the guest %q; want the copy synced and cleaned before the setup task", guest)
	}
	if resets, err := os.ReadFile(filepath.Join(f.in.ProjectRoot, "resets.log")); err != nil || string(resets) != "reset\n" {
		t.Errorf("resets.log = %q (%v); want the agent's removed, then the setup task run once, before the check", resets, err)
	}

	// The fix in the candidate tree passes.
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".gitignore"), "resets.log\n.prodcaptain/\n")
	writeFile(t, filepath.Join(f.in.ProjectRoot, "status.txt"), "fixed\n")
	res, err = f.r.Run(ctx, f.in)
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" {
		t.Fatalf("checks.run = %+v, %v; want the sql check passed", res, err)
	}
	log, err := os.ReadFile(filepath.Join(f.in.RunDir, CertDir, res.Captures["tree_sha"], "sql.out"))
	if err != nil || !strings.Contains(string(log), "setup task db-reset") {
		t.Errorf("the certification's output %q (%v); want the setup task named first", log, err)
	}
	if resets, err := os.ReadFile(filepath.Join(f.in.ProjectRoot, "resets.log")); err != nil || string(resets) != "reset\n" {
		t.Errorf("resets.log = %q (%v); want the setup task run once, before the check", resets, err)
	}

	if err := lima.Cleanup(ctx, f.in.RunDir, io.Discard); err != nil || stub.State(t) != lima.StatusStopped {
		t.Errorf("cleanup: %v, the VM is %q; want it stopped", err, stub.State(t))
	}
}

// A check the run's issue lists under Required checks: is required, as
// the profile's own are: checks.require refuses a tree where it didn't pass,
// and an ID no check of the profile has.
func TestIssueRequiredChecks(t *testing.T) {
	t.Parallel()
	if got := RequiredByIssue("Do it.\n\nRequired checks: `sql`, e2e.\n- Required checks: sql lint\nRequired checks: none\n"); !slices.Equal(got, []string{"sql", "e2e", "lint"}) {
		t.Errorf("RequiredByIssue = %q; want sql, e2e, lint", got)
	}
	f := setup(t, check("unit", "true", true, ""), check("e2e", "false", false, ""))
	f.r.Exe = stub(t, passthrough)
	writeFile(t, filepath.Join(f.in.RunDir, "issue.json"), `{"number": 7, "title": "t", "body": "Required checks: e2e", "url": "u", "labels": []}`)
	ctx := context.Background()
	res, err := f.r.Run(ctx, f.in)
	if err != nil || res.Captures["failed"] != "1" {
		t.Fatalf("checks.run = %+v, %v; want the optional e2e, which the issue requires, counted as a required failure", res, err)
	}
	req, err := f.r.Require(ctx, f.in)
	if err != nil || req.Outcome.Status == steps.StatusOK || !strings.Contains(req.Outcome.Reason, "e2e failed") {
		t.Errorf("checks.require = %+v, %v; want it refused on e2e", req.Outcome, err)
	}
	_, problems, err := f.r.Certify(f.in.RunDir, res.Captures["tree_sha"])
	if err != nil || len(problems) != 1 || !strings.HasPrefix(problems[0], "e2e failed") {
		t.Errorf("Certify problems = %q, %v; want e2e alone", problems, err)
	}
	writeFile(t, filepath.Join(f.in.RunDir, "issue.json"), `{"number": 7, "title": "t", "body": "Required checks: sql", "url": "u", "labels": []}`)
	_, problems, err = f.r.Certify(f.in.RunDir, res.Captures["tree_sha"])
	named := slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "the check sql (the profile has no such check)") })
	if err != nil || !named {
		t.Errorf("Certify problems = %q, %v; want the unknown sql named", problems, err)
	}

	// review-pr: a closing issue's token that isn't a valid ID, and one no
	// check of the profile has, are named problems with their fix, never a
	// with.checks error; correcting the issue's line clears them.
	if err := os.Remove(filepath.Join(f.in.RunDir, fetch.IssueFile)); err != nil {
		t.Fatal(err)
	}
	closing := filepath.Join(f.in.RunDir, fetch.ClosingIssuesFile)
	writeFile(t, closing, `[{"number": 8, "title": "t", "body": "Required checks: `+"`sql/e2e`"+`, lint", "url": "u", "labels": []}]`)
	req, err = f.r.Require(ctx, f.in)
	for _, want := range []string{"the issue requires the check sql/e2e (the profile has no such check)", "the issue requires the check lint (the profile has no such check)"} {
		if err != nil || req.Outcome.Status == steps.StatusOK || !strings.Contains(req.Outcome.Reason, want) {
			t.Errorf("checks.require = %+v, %v; want it failed, naming %q", req.Outcome, err, want)
		}
	}
	if !strings.Contains(req.Outcome.Next, "prodcaptain profile add-check") || !strings.Contains(req.Outcome.Next, "correct the issue's Required checks: line") {
		t.Errorf("checks.require next = %q; want add-check, or the issue's line corrected", req.Outcome.Next)
	}
	writeFile(t, closing, `[{"number": 8, "title": "t", "body": "Required checks: unit", "url": "u", "labels": []}]`)
	if req, err = f.r.Require(ctx, f.in); err != nil || req.Outcome.Status != steps.StatusOK {
		t.Errorf("checks.require after the issue's line was corrected = %+v, %v; want it passed", req.Outcome, err)
	}
}

// A check's artifacts are copied into its record on the tree, each with its
// sha256, and the readiness line cites them and the log by their path in the
// run folder.
func TestArtifactsRecorded(t *testing.T) {
	t.Parallel()
	f := setup(t, check("shots", "mkdir -p out && echo png > out/map.png", true, `, "artifacts": ["out"]`))
	f.r.Exe = stub(t, passthrough)
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".gitignore"), "out/\n")
	res, err := f.r.Run(context.Background(), f.in)
	if err != nil || res.Captures["failed"] != "0" {
		t.Fatalf("checks.run = %+v, %v", res, err)
	}
	tree := res.Captures["tree_sha"]
	found, _, err := f.r.Certify(f.in.RunDir, tree)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(found, func(x Finding) bool { return x.ID == "shots" })
	if i < 0 || len(found[i].Artifacts) != 1 || found[i].Artifacts[0].Path != "checks/"+tree+"/shots/out/map.png" {
		t.Fatalf("findings = %+v; want the artifact recorded", found)
	}
	line := found[i].Line()
	if !strings.Contains(line, "log `checks/"+tree+"/shots.out`") || !strings.Contains(line, "(sha256 `"+found[i].Artifacts[0].SHA256+"`)") {
		t.Errorf("line = %q; want the log and the artifact with its sha256", line)
	}

	// An artifact whose folder a check made a link out of the worktree is
	// refused, and nothing of it is copied.
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "sql.xml"), "outside\n")
	if err := os.Symlink(outside, filepath.Join(f.in.ProjectRoot, "reports")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"reports/sql.xml", "reports"} {
		dest := t.TempDir()
		files, err := copyArtifacts(f.in.ProjectRoot, []string{p}, dest)
		entries, _ := os.ReadDir(dest)
		if err == nil || !strings.Contains(err.Error(), "leads out of the worktree") || len(files) != 0 || len(entries) != 0 {
			t.Errorf("copyArtifacts(%q) = %q, %v, and %d entries copied; want it refused, nothing copied", p, files, err, len(entries))
		}
	}
}
