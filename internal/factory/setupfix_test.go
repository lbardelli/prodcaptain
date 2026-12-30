package factory_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/runs"
)

// profileFile is the delivery project's profile.
func (d delivery) profileFile() string {
	return filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json")
}

// withChecks replaces the profile's checks with the JSON list given.
func (d delivery) withChecks(t *testing.T, list string) {
	t.Helper()
	doc, err := os.ReadFile(d.profileFile())
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(doc), `"checks"`)
	if i < 0 {
		t.Fatalf("the profile has no checks:\n%s", doc)
	}
	head := strings.TrimRight(string(doc[:i]), " \n\t")
	write(t, d.profileFile(), head+`
  "checks": `+list+"}", 0o600)
}

// settle waits for the run r, which a fix continued, to leave the states of a
// run on its way, and returns it.
func (d delivery) settle(t *testing.T, r result) result {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if r = d.result(t, "status", r.ID); r.Status != runs.Running && r.Status != runs.Interrupted {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s is still %s at %s after 2 minutes", r.ID, r.Status, r.Step)
		}
	}
}

// fixedCheck is the delivery's required check, which passes once a.txt says
// fixed.
const fixedCheck = `{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}`

// blockedOnce makes the fix round stop as blocked the first time only, after
// it edited the worktree, and finish its work the second.
const blockedOnce = `if [ ! -e "$stub/blocked-once" ]; then
  touch "$stub/blocked-once"
  echo partial > a.txt
  printf '%s' '{"status":"blocked","reason":"the tool frobnicate is missing, so the checks cannot run","summary":"Stopped.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}' > "$handoff"
else
  cp a.txt "$stub/a-at-rerun"
` + remediate + `fi
`

// deliveryPhases are the agent phases of a delivery whose implementation
// leaves a.txt broken, its one repair fixes, and whose remediation addresses
// the finding.
func (d delivery) deliveryPhases(t *testing.T, implement string) {
	t.Helper()
	d.phase(t, "implement", implement)
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)
}

// #357, J1.7, J5.11: a run blocked at its preflight on a missing tool stays
// blocked, with the same ID, while the tool is missing; `setup --fix --for`
// once it is installed continues that run to its end.
func TestSetupFixContinuesARunBlockedAtItsPreflight(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	d.deliveryPhases(t, implementBroken+handoffDone("Made a.txt say it.", "[]"))
	claude := filepath.Join(d.stub, "claude")
	if err := os.Rename(claude, claude+".away"); err != nil {
		t.Fatal(err)
	}

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "preflight", "claude", "")
	if n := d.nextStep(t, r.ID); n.Main == nil || n.Main.ID != "fix_setup" {
		t.Fatalf("next step %+v; want Fix setup", n)
	}

	// The tool is still missing: the same run is blocked again, nothing ran.
	d.prodcaptain(t, "setup", "--fix", "--for="+r.ID)
	got := d.settle(t, r)
	want(t, got, blocked, "preflight", "claude", "")
	if got.ID != r.ID || d.recorded(t, "phases") != "" {
		t.Fatalf("run %s (was %s), phases %q; want the same run, blocked, with no agent run", got.ID, r.ID, d.recorded(t, "phases"))
	}

	// The tool is installed: the same run continues, and completes.
	if err := os.Rename(claude+".away", claude); err != nil {
		t.Fatal(err)
	}
	out := d.prodcaptain(t, "setup", "--fix", "--for="+r.ID)
	if !strings.Contains(out, "Run "+r.ID+" continues, with the same ID") {
		t.Errorf("setup --fix said:\n%s\nwant the run continued with the same ID", out)
	}
	got = d.settle(t, r)
	want(t, got, runs.Completed, "", "", "")
	if got.ID != r.ID || d.recorded(t, "phases") != "implement\nrepair\nremediate\n" {
		t.Errorf("run %s (was %s), phases %q; want the same run to complete the whole delivery", got.ID, r.ID, d.recorded(t, "phases"))
	}
}

// #357, J1.7, J5.11: a run whose agent stopped as blocked on a tool a check
// needs stays blocked, with the question, while the tool is missing. Once
// it is installed, `setup --fix --for` runs the same agent step again: its
// edits are kept, and its prompt holds the "Setup fixed:" note, once.
func TestSetupFixContinuesARunBlockedAtItsAgent(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	d.withChecks(t, `[`+fixedCheck+`, {"id": "tool", "command": "frobnicate", "required": true, "timeout_s": 60}]`)
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", blockedOnce)
	// The tool is there while the run's checks run, and gone when the fix
	// round stops: the project's setup broke meanwhile.
	tool := filepath.Join(filepath.Dir(d.stub), "bin", "frobnicate")
	write(t, tool, "#!/bin/sh\nexit 0\n", 0o755)

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "review/remediation/handoff", "frobnicate is missing", "resume")
	if err := os.Remove(tool); err != nil {
		t.Fatal(err)
	}
	// The project's last diagnosis names the check that can't run.
	d.prodcaptain(t, "setup", "--diagnose")
	if n := d.nextStep(t, r.ID); n.Main == nil || n.Main.ID != "fix_setup" {
		t.Fatalf("next step %+v; want Fix setup", n)
	}

	// Still missing: the run stays blocked, and the question is asked.
	out := d.prodcaptain(t, "setup", "--fix", "--for="+r.ID)
	if !strings.Contains(out, "Question:") || !strings.Contains(out, "stays blocked") {
		t.Errorf("setup --fix with the tool missing said:\n%s\nwant the question, and the run kept blocked", out)
	}
	if got := d.result(t, "status", r.ID); got.Status != blocked || d.recorded(t, "phases") != "implement\nrepair\nremediate\n" {
		t.Fatalf("run is %s, phases %q; want it blocked, the agent not run again", got.Status, d.recorded(t, "phases"))
	}
	if strings.Contains(d.recorded(t, "launches"), "Setup fixed:") {
		t.Fatal("the agent was told of a fix before any")
	}

	// Installed: the same agent step runs again.
	write(t, tool, "#!/bin/sh\nexit 0\n", 0o755)
	out = d.prodcaptain(t, "setup", "--fix", "--for="+r.ID)
	if !strings.Contains(out, "Run "+r.ID+" continues, with the same ID") {
		t.Fatalf("setup --fix said:\n%s\nwant the run continued with the same ID", out)
	}
	got := d.settle(t, r)
	want(t, got, runs.Completed, "", "", "")
	if got.ID != r.ID || d.recorded(t, "phases") != "implement\nrepair\nremediate\nremediate\n" {
		t.Errorf("run %s (was %s), phases %q; want the same run, its fix step run again once", got.ID, r.ID, d.recorded(t, "phases"))
	}
	if d.recorded(t, "a-at-rerun") != "partial\n" {
		t.Errorf("the rerun saw a.txt = %q; want its earlier edit kept", d.recorded(t, "a-at-rerun"))
	}
	if n := strings.Count(d.recorded(t, "launches"), "Setup fixed:"); n != 1 {
		t.Errorf("%d launches hold the Setup fixed note; want the rerun's alone", n)
	}
}

// #357, J1.7, J5.11: a run whose delivery is pending on a check that can't
// run stays blocked, with the question, while the cause remains. Once the
// check can run, `setup --fix --for` continues the same run: its edits,
// saved as a patch while it waited, are kept, and the implementation is not
// run again.
func TestSetupFixContinuesARunBlockedAtItsChecks(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	// A runtime check, in a project that allows its VM, whose tool, limactl,
	// isn't installed: the PATH holds the system's folders alone.
	d.env = append(d.env, "PATH="+filepath.Join(filepath.Dir(d.stub), "bin")+":/usr/bin:/bin:/usr/sbin:/sbin")
	doc, err := os.ReadFile(d.profileFile())
	if err != nil {
		t.Fatal(err)
	}
	write(t, d.profileFile(), strings.Replace(string(doc), `"checks"`, `"runtime": {"kind": "lima"}, "permissions": {"uses": ["runtime"]}, "checks"`, 1), 0o600)
	d.withChecks(t, `[`+fixedCheck+`, {"id": "vm", "command": "true", "required": true, "timeout_s": 60, "runtime": true}]`)
	d.deliveryPhases(t, implementBroken+handoffDone("Made a.txt say it.", "[]"))

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "checks/run-checks", "limactl not found", "")
	// A pending delivery (J5.7, #350): its main action opens the setup view
	// at the question of the check it waits for.
	if n := d.nextStep(t, r.ID); n.Main == nil || n.Main.ID != "answer_setup" || !strings.Contains(n.Line, "limactl") {
		t.Fatalf("next step %+v; want Answer in setup, with the question as its reason", n)
	}

	// The cause remains: the run stays blocked, and the question is asked.
	out := d.prodcaptain(t, "setup", "--fix", "--for="+r.ID)
	if !strings.Contains(out, "Question:") || !strings.Contains(out, "stays blocked") {
		t.Errorf("setup --fix with the cause remaining said:\n%s\nwant the question, and the run kept blocked", out)
	}
	if got := d.result(t, "status", r.ID); got.Status != blocked {
		t.Fatalf("run is %s; want it blocked", got.Status)
	}
	// The setup view's question for it: its answer is the fix of the run's
	// own files, which continues it (#350).
	type missing struct {
		Check      string `json:"check"`
		Deliveries []struct {
			Run string `json:"run"`
		} `json:"deliveries"`
		Answers []struct {
			Argv   []string          `json:"argv"`
			Params map[string]string `json:"params"`
		} `json:"answers"`
	}
	var review struct {
		Result struct {
			Missing []missing `json:"missing"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(d.prodcaptain(t, "setup", "--review", "--json")), &review); err != nil {
		t.Fatal(err)
	}
	// The fix also tried runtime, which limactl's absence fails: its own
	// requirement is beside vm's.
	m := slices.DeleteFunc(review.Result.Missing, func(q missing) bool { return q.Check == "permissions" })
	if len(m) != 1 || m[0].Check != "vm" || len(m[0].Deliveries) != 1 || m[0].Deliveries[0].Run != r.ID || len(m[0].Answers) == 0 {
		t.Fatalf("setup view's questions = %+v; want vm's, with run %s waiting and an answer", m, r.ID)
	}
	answer := m[0].Answers[len(m[0].Answers)-1]
	if strings.Join(answer.Argv, " ") != "setup --fix" || answer.Params["for"] != r.ID {
		t.Fatalf("answer = %+v; want the fix of run %s", answer, r.ID)
	}

	// The check can run now (the operator took the VM out of the project, and
	// the check runs on the host): the same run continues, with its saved
	// edits, to its end.
	write(t, d.profileFile(), strings.Replace(string(mustRead(t, d.profileFile())), `"runtime": {"kind": "lima"},`, "", 1), 0o600)
	d.withChecks(t, `[`+fixedCheck+`, {"id": "vm", "command": "true", "required": true, "timeout_s": 60}]`)
	// The answer button's command, as the extension runs it.
	out = d.prodcaptain(t, append(answer.Argv, "--for="+answer.Params["for"])...)
	if !strings.Contains(out, "Run "+r.ID+" continues") {
		t.Fatalf("setup --fix said:\n%s\nwant the run continued", out)
	}
	got := d.settle(t, r)
	want(t, got, runs.Completed, "", "", "")
	if got.ID != r.ID || d.recorded(t, "phases") != "implement\nrepair\nremediate\n" {
		t.Errorf("run %s (was %s), phases %q; want the same run, its implementation not run again", got.ID, r.ID, d.recorded(t, "phases"))
	}
}
