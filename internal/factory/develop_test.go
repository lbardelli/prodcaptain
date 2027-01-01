package factory_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
)

// The delivery scenarios of develop-issue and review-pr, end to end
// through prodcaptain and its driver: real git with a bare origin, the recording
// gh stub for GitHub, stub claude and codex, and the shipped workflows.

// fakeSandboxEnv names a stand-in for sandbox-exec, for where the seatbelt
// can't nest, as when these tests run inside a check's own sandbox: it drops
// the profile's arguments and runs the check unconfined.
const fakeSandboxEnv = "PRODCAPTAIN_TEST_SANDBOX_EXEC"

const fakeSandbox = `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in -D|-p) shift 2 ;; *) break ;; esac
done
exec "$@"
`

// delivery is a project that delivers to the profile's github.repo o/r, whose
// origin is a bare repository on disk. Its agents' work is in shell files in
// the stub folder, one per phase: implement.sh, repair.sh and remediate.sh,
// run in the worktree with $handoff set to where the handoff goes. The git
// and gh it runs are wrappers that record each call, with how far the run's
// event log had got, in $stub/calls.
type delivery struct {
	project
	remote string
	gh     *ghtest.Stub
}

// claudeStub answers a read-only role with a JSON document, from the inputs
// ProdCaptain gave it, and runs an edit role's phase script.
const claudeStub = `#!/bin/sh
case "$1" in
--version) echo '2.1.332 (stub)'; exit ;;
auth) echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit ;;
esac
stub=%s
printf '%%s\n' "$@" >> "$stub/launches"
args=$(printf '%%s\n' "$@")
# The agents' folder of the run the prompt names: a milestone run has its
# own beside its child's.
run=.prodcaptain/runs/$(printf '%%s\n' "$args" | sed -n 's/^Run: //p' | head -1)/
if printf '%%s\n' "$args" | grep -qx -- --json-schema; then
  # The contract block's role line: the skills' text names roles too.
  role=$(printf '%%s\n' "$args" | sed -n 's/^Role: //p' | head -1)
  case "$role:$args" in
  # A reviewer on Claude answers with $stub/reviewer.json.
  reviewer:*"Skill: code-review"*) answer=$(cat "$stub/reviewer.json") ;;
  *"Role: challenger"*)
    id=$(sed -n 's/.*"id": "\(F-[^"]*\)".*/\1/p' "$run/challenge/findings.json" | head -1)
    answer='{"decisions":[{"finding_id":"'$id'","decision":"accepted","rationale":"real","invariant":"a.txt says fixed","narrowed_remedy":null,"assumptions":[],"follow_ups":[]}]}'
    # $stub/challenger.sh may change the decision, as in rejecting it.
    [ -e "$stub/challenger.sh" ] && . "$stub/challenger.sh" ;;
  *"Role: verifier"*)
    n=$(ls -d "$run"verify-* | sed 's/.*verify-//' | sort -n | tail -1)
    id=$(sed -n 's/.*"id": "\(F-[^"]*\)".*/\1/p' "$run/verify-$n/accepted.json" | head -1)
    shas=$(printf '%%s\n' "$args" | sed -n 's/.*Return baseline_sha \([0-9a-f]*\), head_sha \([0-9a-f]*\),.*/\1 \2/p' | head -1)
    answer='{"baseline_sha":"'${shas%% *}'","head_sha":"'${shas#* }'","results":[{"finding_id":"'$id'","verdict":"resolved","evidence":"a.txt holds on every path","criterion":null}],"rejected_acted_on":[],"unexpected_changes":[],"new_risks":[],"assumptions":[],"follow_ups":[]}'
    # $stub/verifier.sh may change the verdict.
    [ -e "$stub/verifier.sh" ] && . "$stub/verifier.sh" ;;
  *"Skill: implementation-plan-review"*) answer=$(cat "$stub/plan-review.json") ;;
  # #68: the criteria that need a command the implementer can't execute;
  # none unless $stub/criteria-commands.json lists some.
  *"Skill: criteria-commands"*)
    answer='{"criteria":[]}'
    [ -e "$stub/criteria-commands.json" ] && answer=$(cat "$stub/criteria-commands.json")
    # $stub/criteria-commands.sh may do more, as in writing a file.
    [ -e "$stub/criteria-commands.sh" ] && . "$stub/criteria-commands.sh" ;;
  *) answer=$(cat "$stub/drafter.json") ;;
  esac
  echo '{"type":"system","subtype":"init","session_id":"ro","tools":["Read","Grep","Glob","StructuredOutput"]}'
  echo '{"type":"result","subtype":"success","result":"done","structured_output":'"$answer"'}'
  exit
fi
handoff=$(printf '%%s\n' "$args" | sed -n 's/^Output: write .\(.*\). as one JSON document.*/\1/p')
[ -n "$handoff" ] || handoff=$(printf '%%s\n' "$args" | sed -n 's/.*handoff again at \([^,]*\), as.*/\1/p')
if ! printf '%%s\n' "$args" | grep -qx -- -p; then
  # An interactive session, which resume --attach starts: it runs
  # $stub/<skill>.sh, saves its turn and ends the step as its prompt says.
  skill=$(printf '%%s\n' "$args" | sed -n 's/^Skill: \([^ ]*\) (pinned.*/\1/p' | head -1)
  echo "interactive $skill" >> "$stub/phases"
  [ -e "$stub/$skill.sh" ] && . "$stub/$skill.sh"
  session=$(printf '%%s\n' "$args" | sed -n '/^--session-id$/{n;p;}')
  store=${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/stub
  mkdir -p "$store"
  # As Claude does, the turn's usage has every token field, and the status
  # line reports the same usage: the runner's wait for the final report then
  # ends at once, not after its 3 s timeout.
  usage='{"input_tokens":1,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":1}'
  printf '%%s\n' '{"type":"user","promptId":"prompt","message":{"content":"work"}}' \
    '{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"m1","model":"opus","content":[],"usage":'"$usage"'}}' >> "$store/$session.jsonl"
  line=$(printf '%%s\n' "$args" | sed -n '/^--settings$/{n;p;}' | sed -n 's/.*"statusLine":{[^}]*"command":"\([^"]*\)".*/\1/p')
  [ -z "$line" ] || printf '%%s' '{"session_id":"'"$session"'","context_window":{"current_usage":'"$usage"'}}' | eval "$line" >/dev/null
  complete=$(printf '%%s\n' "$args" | sed -n 's/.*You MUST run the absolute path command .\(.*\). with your shell tool.*/\1/p')
  eval "$complete" && eval "${complete%% step complete} internal turn-committed"
  exit
fi
case "$args" in
*"Check repair"*) phase=repair ;;
*"Skill: implement-cr"*) phase=remediate ;;
*) phase=implement ;;
esac
echo "$phase" >> "$stub/phases"
[ -e "$stub/$phase.sh" ] && . "$stub/$phase.sh"
echo '{"type":"result","subtype":"success","result":"done"}'
`

// codexStub is the reviewer: one finding on a.txt.
const codexStub = `#!/bin/sh
# As codex does, a -c setting may come before the subcommand.
first=$1; [ "$first" = -c ] && first=$3
case "$first" in
--version) echo 'codex-cli 0.177.4'; exit ;;
login) echo 'Logged in using ChatGPT'; exit ;;
esac
stub=%s
printf '%%s\n' "$@" >> "$stub/codex-launches"
out=
while [ $# -gt 0 ]; do
  if [ "$1" = -o ]; then out=$2; fi
  shift
done
echo '{"reviewed":null,"findings":[{"id":null,"path":"a.txt","line":1,"severity":"high","evidence":"a.txt says broken","contract_ref":null,"problem":"it is broken","remedy":"say fixed twice"}],"assumptions":[],"follow_ups":[],"reported_problems":[]}' > "$out"
echo '{"type":"thread.started","thread_id":"t-1"}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
`

// recorder runs the real program after it records the call, as a record
// "<program> <offsets> <args, each NUL-terminated>" ended by an ASCII record
// separator, since an argument may hold newlines: offsets are the size of
// each run's event log then, as "<run>=<size>,", or - before any run has one.
// A milestone run and its child run each have their own (runOffset).
const recorder = `#!/bin/sh
offset=
for log in "$PRODCAPTAIN_HOME"/runs/demo/*/events.jsonl; do
  [ -e "$log" ] || continue
  run=${log%%/events.jsonl}
  offset="$offset${run##*/}=$(wc -c < "$log" | tr -d ' '),"
done
[ -n "$offset" ] || offset=-
{ printf '%%s %%s ' %s "$offset"; printf '%%s\0' "$@"; printf '\036'; } >> %s
exec %s "$@"
`

const issueJSON = `{"number":7,"title":"Add a thing","body":"Make a.txt say fixed.","url":"https://github.com/o/r/issues/7","labels":[]}`

// newDelivery makes a delivery project whose required check passes when a.txt
// says fixed.
func newDelivery(t *testing.T) delivery {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree, remote := gittest.Clone(t)
	if worktree, err = filepath.EvalSymlinks(worktree); err != nil {
		t.Fatal(err)
	}
	d := delivery{project: project{worktree: worktree, stub: filepath.Join(root, "stub")}, remote: remote, gh: ghtest.New(t)}
	home := filepath.Join(root, "home")
	doctortest.CurrentReleases(t, home) // run start asks no vendor
	w, _ := json.Marshal(worktree)
	write(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}]}`, 0o600)
	write(t, filepath.Join(d.stub, "claude"), fmt.Sprintf(claudeStub, quote(d.stub)), 0o755)
	write(t, filepath.Join(d.stub, "codex"), fmt.Sprintf(codexStub, quote(d.stub)), 0o755)

	// git and gh, recorded.
	bin := filepath.Join(root, "bin")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(d.stub, "calls")
	write(t, filepath.Join(bin, "git"), fmt.Sprintf(recorder, "git", quote(calls), quote(realGit)), 0o755)
	write(t, filepath.Join(bin, "gh"), fmt.Sprintf(recorder, "gh", quote(calls), quote(d.gh.Path)), 0o755)

	view, _ := json.Marshal(map[string]string{"url": remote, "sshUrl": "git@example.invalid:o/r.git"})
	// Each fix round reads the description as GitHub has it (#326); openPR's
	// pull request has the same.
	described, _ := json.Marshal(map[string]string{"body": "Their change.", "state": "OPEN"})
	for _, rule := range []struct{ prefix, stdout string }{
		{"pr view 12 --repo o/r --json body,state", string(described)},
		{"--version", "gh version 2.107.0 (2026-12-01)\n"},
		{"auth status", "  - Token scopes: 'project', 'repo'\n"},
		{"repo view o/r --json url,sshUrl", string(view)},
		{"issue view 7 --repo o/r --json", issueJSON},
		{"pr list --repo o/r", "[]"},
		{"pr create --repo o/r", "https://github.com/o/r/pull/12\n"},
	} {
		d.gh.On(t, rule.prefix, ghtest.Reply{Stdout: rule.stdout})
	}
	// gh api, as ghx runs it: with the response's headers.
	d.gh.On(t, "api --include --paginate repos/o/r/issues/12/comments", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: "[]"})
	d.gh.On(t, "api --include --method POST repos/o/r/issues/12/comments",
		ghtest.Reply{Header: ghtest.Head("201 Created"), Stdout: `{"id":101,"html_url":"https://github.com/o/r/pull/12#issuecomment-101"}`})

	d.env = append(selection.CleanEnv(os.Environ(), false),
		cliEnv+"=1", "HOME="+root, "PRODCAPTAIN_HOME="+home, "PATH="+bin+":"+os.Getenv("PATH"),
		"PRODCAPTAIN_CLAUDE="+filepath.Join(d.stub, "claude"), "PRODCAPTAIN_CODEX="+filepath.Join(d.stub, "codex"),
		ghx.EnvGH+"="+filepath.Join(bin, "gh"), "GH_TOKEN=secret")
	d.env = gittest.Env(d.env)
	if sandbox.Probe(context.Background(), sandbox.Exec) != nil {
		fake := filepath.Join(root, "sandbox-exec")
		write(t, fake, fakeSandbox, 0o755)
		d.env = append(d.env, fakeSandboxEnv+"="+fake)
	}
	write(t, filepath.Join(worktree, "a.txt"), "broken\n", 0o644)
	d.git(t, "add", "a.txt")
	d.git(t, "commit", "-q", "-m", "a")
	d.git(t, "push", "-q", "origin", "main")
	// A stopped run's driver takes itself out of the claim just after stop
	// has returned: the worktree is deleted only once no driver is left.
	t.Cleanup(func() {
		gone := func() bool {
			owner, err := claim.Holder(filepath.Join(worktree, ".git"))
			return err != nil || !slices.ContainsFunc(owner.Processes, func(p claim.Process) bool { return syscall.Kill(p.PID, 0) == nil })
		}
		for deadline := time.Now().Add(10 * time.Second); !gone() && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return d
}

// quote is s in single quotes, for sh.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// phase makes the agent do script in the phase named.
func (d delivery) phase(t *testing.T, name, script string) {
	t.Helper()
	write(t, filepath.Join(d.stub, name+".sh"), script, 0o644)
}

// handoffDone writes a done handoff that addresses ids, given as a JSON list.
func handoffDone(summary, ids string) string {
	return `printf '%s' '{"status":"done","reason":null,"summary":"` + summary + `","addressed_ids":` + ids + `,"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}' > "$handoff"
`
}

// The implementation leaves a.txt broken; its one repair fixes it.
const (
	implementBroken = "echo broken again > a.txt\n"
	repairFixed     = "echo fixed > a.txt\n"
	// The remediation addresses the finding the reviewer bound.
	remediate = `id=$(sed -n 's/.*"id": "\(F-[^"]*\)".*/\1/p' "$run"remediate-*/accepted.json | head -1)
echo 'fixed twice' > a.txt
printf '%s' '{"status":"done","reason":null,"summary":"Fixed the finding.","addressed_ids":["'$id'"],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}' > "$handoff"
`
)

func readLedger(t *testing.T, r result) deliver.Ledger {
	t.Helper()
	l, err := deliver.ReadLedger(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// J3: an issue is implemented, its checks repaired, delivered as a pull
// request, reviewed, remediated, verified and reported ready, and only
// ProdCaptain's built-ins wrote to git and GitHub.
func TestDevelopIssue(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")

	if got := d.recorded(t, "phases"); got != "implement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q, want the implementation, one check repair and one remediation", got)
	}
	launches := d.recorded(t, "launches")
	if !strings.Contains(launches, "--resume\n") {
		t.Errorf("the repair started a new session; want it to resume the implementer's:\n%s", launches)
	}
	if n := strings.Count(launches, "--json-schema\n"); n != 3 {
		t.Errorf("%d read-only Claude launches, want the criteria check's, the challenger's and the verifier's", n)
	}
	if codex := d.recorded(t, "codex-launches"); !strings.Contains(codex, "--ephemeral\n") || !strings.Contains(codex, "--output-schema\n") {
		t.Errorf("the reviewer ran without the read-only transport:\n%s", codex)
	}

	branch := deliver.IssueBranch(7, "Add a thing")
	l := readLedger(t, r)
	head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	if len(l.Commits) != 2 || l.Pushed != head || l.PR == nil || l.PR.Number != 12 || l.Branch != branch {
		t.Fatalf("ledger = %+v, want two commits, HEAD %s pushed to PR #12 on %s", l, head, branch)
	}
	if got := strings.TrimSpace(gittest.Git(t, d.remote, "rev-parse", "refs/heads/"+branch)); got != head {
		t.Errorf("origin's %s is at %s, want %s", branch, got, head)
	}
	subjects := d.git(t, "log", "--format=%s", "origin/main.."+head)
	if subjects != "fix: address accepted review feedback\nfeat: implement #7 - Add a thing\n" {
		t.Errorf("commits = %q, want the implementation, then the remediation", subjects)
	}
	if body := d.git(t, "show", "-s", "--format=%B", head); !strings.Contains(body, "Factory-PR: #12") {
		t.Errorf("the remediation's message lacks its PR trailer:\n%s", body)
	}
	// The reviewer got the delivered pull request's body: the last handoff.
	if body, err := os.ReadFile(filepath.Join(d.worktree, ".prodcaptain", "runs", r.ID, "review", "pr-body.md")); err != nil || !strings.Contains(string(body), "Repaired the check.") {
		t.Errorf("the reviewer's pr-body.md = %q (%v), want the delivered body", body, err)
	}

	// The remediation and readiness comments, each once.
	var posts []string
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "api --include --method POST") {
			posts = append(posts, c.Stdin)
		}
	}
	if len(posts) != 2 || !strings.Contains(posts[0], "Remediation cycle 1") {
		t.Errorf("comments = %q, want the remediation's, then the readiness", posts)
	}

	status := d.result(t, "status", r.ID)
	s := status.Summary
	if s == nil || s.PR == nil || s.PR.Number != 12 || s.HeadSHA == nil || *s.HeadSHA != head || len(s.UnresolvedIDs) != 0 {
		t.Errorf("summary = %+v, want PR #12 at %s with nothing unresolved", s, head)
	}
	// #68: the criteria were checked before the implementation, and none
	// needs a command the implementer can't execute: no warning.
	if c := status.CriteriaCommands; c == nil || !c.Checked || len(c.Criteria) != 0 || c.Warning != "" {
		t.Errorf("criteria commands = %+v, want checked, with none", c)
	}
	if text := d.prodcaptain(t, "status", r.ID); strings.Contains(text, "warning:") {
		t.Errorf("status warns of a run with no criterion it can't run:\n%s", text)
	}
	if owner := d.claimedBy(t); owner != "" {
		t.Errorf("the completed run left the worktree claimed by %s", owner)
	}
	// P6: every git and gh write is made inside a deliver.* or comment.post
	// built-in, never by another built-in or an agent (no publish.* runs
	// here). The check is not vacuous: each kind of write was seen, in its
	// built-in.
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside deliver.* and comment.post:\n%s", strings.Join(outside, "\n"))
	}
	for _, w := range []string{"deliver.branch: git switch", "deliver.commit: git update-ref", "deliver.push: git push",
		"deliver.pr: gh pr create", "comment.post: gh api --include --method POST"} {
		if !slices.ContainsFunc(writes, func(s string) bool { return strings.HasPrefix(s, w) }) {
			t.Errorf("no write %q was recorded; writes:\n%s", w, strings.Join(writes, "\n"))
		}
	}
}

// #68: before the implementer makes any edit, the run reports each
// acceptance criterion that needs a command it can't execute, with the
// command and the reason, in its events, its status and the implementer's
// prompt. It then goes on without waiting for the operator, and delivers the
// criterion as not confirmed: the pull request names the issue as Part of #7,
// and the criterion waits for its outcome. TestDevelopIssue is the run with no
// such criterion.
func TestDevelopIssueWarnsOfACriterionItCantRun(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	const command = `printf 'x' > /tmp/o.yml && docker compose -f /tmp/o.yml run --rm app`
	write(t, filepath.Join(d.stub, "criteria-commands.json"),
		`{"criteria":[{"criterion":"Make a.txt say fixed.","command":"`+strings.ReplaceAll(command, `"`, `\"`)+`","reason":"No check or task runs it, and the project has no runtime."}]}`, 0o600)
	d.phase(t, "implement", repairFixed+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")

	line := "Make a.txt say fixed.: needs `" + command + "`, which the implementer can't execute: No check or task runs it, and the project has no runtime."
	// Reported before the implementer started: the warning is in the events
	// before the implement step's start.
	data, err := os.ReadFile(filepath.Join(r.Dir, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	warned, started := -1, -1
	for i, raw := range bytes.Split(data, []byte("\n")) {
		var e struct {
			Type string         `json:"type"`
			Path []string       `json:"path"`
			Data map[string]any `json:"data"`
		}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		reason, _ := e.Data["reason"].(string)
		step := strings.Join(e.Path, "/")
		switch {
		case e.Type == string(audit.EventStepEnd) && step == "unrunnable" && strings.Contains(reason, "warning: 1 acceptance criterion needs a command the implementer can't execute") && strings.Contains(reason, line):
			warned = i
		case e.Type == string(audit.EventStepStart) && step == "implement" && started < 0:
			started = i
		}
	}
	if warned < 0 || started < 0 || warned > started {
		t.Errorf("the warning is event %d and the implementation's start event %d; want the warning first:\n%s", warned, started, data)
	}
	launches := d.recorded(t, "launches")
	if !strings.Contains(launches, "Don't try the command or a variant of it") || !strings.Contains(launches, "- "+line) {
		t.Errorf("the implementer was not told of the criterion:\n%s", launches)
	}
	// The drafter was given the issue, by its path and sha256 in the input
	// manifest, and the commands the implementer's step grants.
	_, drafter, _ := strings.Cut(launches, "Skill: criteria-commands")
	drafter, _, _ = strings.Cut(drafter, "\nSkill: ")
	issue, err := os.ReadFile(filepath.Join(r.Dir, fetch.IssueFile))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(issue)
	given := "- `.prodcaptain/runs/" + r.ID + "/" + fetch.IssueFile + "` sha256:" + hex.EncodeToString(sum[:])
	// The command section itself lists the registered check: the profile,
	// which the block holds too, names it elsewhere (R2-4).
	_, section, _ := strings.Cut(drafter, "Commands the implementer can execute in its edit step")
	section, _, _ = strings.Cut(section, "Tool and output rules:")
	// Inside a check's own sandbox the seatbelt can't nest, so the implementer
	// can run no check, and the section says so.
	grants := "- Each registered check, with `prodcaptain check <id>`"
	if os.Getenv(sandbox.EnvInSandbox) != "" || sandbox.Probe(context.Background(), sandbox.Exec) != nil {
		grants = "- No check: the check sandbox can't apply where the run's driver runs"
	}
	if !strings.Contains(string(issue), "Make a.txt say fixed.") || !strings.Contains(drafter, given) ||
		!strings.Contains(section, grants) || !strings.Contains(section, ": says-fixed.\n") {
		t.Errorf("the drafter's prompt lacks the issue (%s) or the implementer's commands:\n%s", given, drafter)
	}

	// The command line shows it, and the Run screen's view has it.
	status := d.result(t, "status", r.ID)
	if c := status.CriteriaCommands; c == nil || !c.Checked || len(c.Criteria) != 1 || c.Criteria[0].Line() != line {
		t.Errorf("criteria commands = %+v, want the criterion", c)
	}
	text := d.prodcaptain(t, "status", r.ID)
	if !strings.Contains(text, "  warning: 1 acceptance criterion needs a command the implementer can't execute: the run goes on, and reports it as not confirmed\n    "+line+"\n") {
		t.Errorf("status doesn't warn of the criterion:\n%s", text)
	}

	// Delivered as not confirmed: Part of #7, and the criterion waits for
	// its outcome.
	var body string
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "pr create") {
			body = c.Stdin
		}
	}
	if !strings.Contains(body, "Part of #7") || strings.Contains(body, "Closes #7") || !strings.Contains(body, line) {
		t.Errorf("the pull request's body doesn't name the issue as Part of #7 with the criterion not confirmed:\n%s", body)
	}
	if !strings.Contains(text, "1 criteria not confirmed") || !strings.Contains(text, "1. "+line+": not confirmed") {
		t.Errorf("status doesn't list the criterion as not confirmed:\n%s", text)
	}
}

// #68 (R3-1): a review finding whose only gap is proof from the command the
// run recorded before the implementation never parks the run for the
// operator, even when the fix step asks the operator for that proof. The
// fix step and the verifier are told of the recorded criterion. Here the
// fix step fixes F-1 and, for F-2, asks the operator to run the command; the
// verifier, given the criterion, names it. The run's record is the other
// side of the agreement (J3.8): F-2 goes to the criterion, which is listed
// once, with F-2's ID, and the run delivers without waiting.
func TestDevelopIssueLeavesARecordedCriterionsProofToItsOutcome(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	profilePath := filepath.Join(filepath.Dir(d.stub), "home", "projects", "demo.json")
	prof, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	const docs = `"context": {"docs": []},`
	write(t, profilePath, strings.Replace(string(prof), docs, docs+` "roles": {"reviewer": {"cli": "claude"}},`, 1), 0o600)
	const command = "docker compose run --rm app"
	write(t, filepath.Join(d.stub, "criteria-commands.json"),
		`{"criteria":[{"criterion":"Make a.txt say fixed.","command":"`+command+`","reason":"No check or task runs it, and the project has no runtime."}]}`, 0o600)
	write(t, filepath.Join(d.stub, "reviewer.json"), `{"reviewed":null,"findings":[`+
		`{"id":null,"path":"a.txt","line":1,"severity":"high","evidence":"a.txt says broken","contract_ref":null,"problem":"it is broken","remedy":"say fixed twice"},`+
		`{"id":null,"path":"a.txt","line":1,"severity":"medium","evidence":"no result of `+command+` is given","contract_ref":null,"problem":"the criterion is not shown to pass","remedy":"give the result of `+command+`"}`+
		`],"assumptions":[],"follow_ups":[],"reported_problems":[]}`, 0o600)
	// Both findings accepted.
	write(t, filepath.Join(d.stub, "challenger.sh"), `answer='{"decisions":['
sep=
for f in $(sed -n 's/.*"id": "\(F-[^"]*\)".*/\1/p' "$run/challenge/findings.json"); do
  answer="$answer$sep"'{"finding_id":"'$f'","decision":"accepted","rationale":"real","invariant":"i","narrowed_remedy":null,"assumptions":[],"follow_ups":[]}'
  sep=,
done
answer="$answer"']}'
`, 0o644)
	d.phase(t, "implement", repairFixed+handoffDone("Made a.txt say it.", "[]"))
	// The fallback: whatever its prompt says, the fix step fixes the first
	// finding and asks the operator for the second's proof.
	d.phase(t, "remediate", `ids=$(sed -n 's/.*"id": "\(F-[^"]*\)".*/\1/p' "$run"remediate-*/accepted.json)
f1=$(echo "$ids" | sed -n 1p); f2=$(echo "$ids" | sed -n 2p)
echo 'fixed twice' > a.txt
review='{"description":null,"proof":[],"corrections":[],"missing_evidence":[],"operator_needed":[{"finding_id":"'$f2'","action":"run `+command+` and give its result"}]}'
printf '%s' '{"status":"done","reason":null,"summary":"Fixed F-1; F-2 needs the operator.","addressed_ids":["'$f1'"],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],"guide_disposition":{"status":"not_needed","detail":"no change"},"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":'"$review"'}' > "$handoff"
`)
	// The verifier resolves F-1, and names the recorded criterion for F-2
	// only when its prompt tells it of that criterion.
	write(t, filepath.Join(d.stub, "verifier.sh"), `ids=$(sed -n 's/.*"id": "\(F-[^"]*\)".*/\1/p' "$run/verify-$n/accepted.json")
f1=$(echo "$ids" | sed -n 1p); f2=$(echo "$ids" | sed -n 2p)
second='{"finding_id":"'$f2'","verdict":"unresolved","evidence":"no proof","criterion":null}'
case "$args" in
*"already listed as not confirmed: \"Make a.txt say fixed.\";"*"review.missing_evidence or review.operator_needed lists"*)
  second='{"finding_id":"'$f2'","verdict":"not_confirmable","evidence":"only the recorded command can show it","criterion":"Make a.txt say fixed."}' ;;
esac
answer='{"baseline_sha":"'${shas%% *}'","head_sha":"'${shas#* }'","results":[{"finding_id":"'$f1'","verdict":"resolved","evidence":"a.txt says fixed twice","criterion":null},'"$second"'],"rejected_acted_on":[],"unexpected_changes":[],"new_risks":[],"assumptions":[],"follow_ups":[]}'
`, 0o644)

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")
	if phases := d.recorded(t, "phases"); strings.Count(phases, "remediate") != 1 {
		t.Fatalf("phases %q; want one fix round", phases)
	}
	// The fix step was told of the criterion.
	if launches := d.recorded(t, "launches"); !strings.Contains(launches, "For a finding all that is left of which is proof from one of them, give `review.missing_evidence` naming that criterion") {
		t.Errorf("the fix step was not told of the recorded criterion:\n%s", launches)
	}

	line := "Make a.txt say fixed.: needs `" + command + "`, which the implementer can't execute: No check or task runs it, and the project has no runtime."
	text := d.prodcaptain(t, "status", r.ID)
	if !strings.Contains(text, "1 criteria not confirmed") || !regexp.MustCompile(`1\. `+regexp.QuoteMeta(line)+` \(finding F-[0-9a-f]+-2\): not confirmed`).MatchString(text) || strings.Contains(text, "\n    2. ") {
		t.Errorf("status doesn't list the criterion once as not confirmed, with F-2's ID:\n%s", text)
	}
	var body string
	for _, c := range d.gh.Calls(t) {
		if args := strings.Join(c.Args, " "); strings.HasPrefix(args, "pr create") || strings.HasPrefix(args, "pr edit") {
			body = c.Stdin
		}
	}
	if !strings.Contains(body, "Part of #7") || strings.Count(body, "Make a.txt say fixed.") != 1 {
		t.Errorf("the description doesn't list the criterion once, as Part of #7:\n%s", body)
	}
}

// #68: the drafter's check of the criteria only warns, so a drafter that
// can't run, as when its CLI is missing, holds nothing: preflight doesn't
// check its CLI, the run warns that the criteria weren't checked, and it
// delivers. Every other role is on Claude, and the drafter on Codex, which
// isn't installed.
func TestDevelopIssueGoesOnWhenTheDrafterCantRun(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	profilePath := filepath.Join(filepath.Dir(d.stub), "home", "projects", "demo.json")
	prof, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	const docs = `"context": {"docs": []},`
	write(t, profilePath, strings.Replace(string(prof), docs, docs+` "roles": {"reviewer": {"cli": "claude"}, "drafter": {"cli": "codex"}},`, 1), 0o600)
	if err := os.Remove(filepath.Join(d.stub, "codex")); err != nil {
		t.Fatal(err)
	}
	// The reviewer, on Claude: the finding the Codex stub gives.
	write(t, filepath.Join(d.stub, "reviewer.json"), `{"reviewed":null,"findings":[{"id":null,"path":"a.txt","line":1,"severity":"high","evidence":"a.txt says broken","contract_ref":null,"problem":"it is broken","remedy":"say fixed twice"}],"assumptions":[],"follow_ups":[],"reported_problems":[]}`, 0o600)
	d.phase(t, "implement", repairFixed+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")

	if launches := d.recorded(t, "launches"); strings.Contains(launches, "Skill: criteria-commands") {
		t.Errorf("the criteria check ran on Claude, not on the drafter's Codex:\n%s", launches)
	}
	status := d.result(t, "status", r.ID)
	if c := status.CriteriaCommands; c == nil || c.Checked || !strings.Contains(c.Warning, "the acceptance criteria were not checked") {
		t.Errorf("criteria commands = %+v; want not checked, with the warning", c)
	}
	if text := d.prodcaptain(t, "status", r.ID); !strings.Contains(text, "  warning: the acceptance criteria were not checked") {
		t.Errorf("status doesn't warn that the criteria weren't checked:\n%s", text)
	}
}

// R2-1, P7: the drafter's check of the criteria is a warning when it fails,
// but not when it wrote to the worktree: the run stops there, and the
// implementer never starts on top of the drafter's edit.
func TestDevelopIssueStopsWhenTheDrafterWrites(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	write(t, filepath.Join(d.stub, "criteria-commands.sh"), "echo drafted > b.txt\n", 0o600)
	d.phase(t, "implement", repairFixed+handoffDone("Made a.txt say it.", "[]"))

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Failed, "commands", "", "")
	if phases := d.recorded(t, "phases"); strings.Contains(phases, "implement") {
		t.Errorf("agent phases = %q; want no implementation after the drafter wrote", phases)
	}
	if log, _ := os.ReadFile(filepath.Join(r.Dir, runs.DriverLog)); !strings.Contains(string(log), "permission_violation") || strings.Contains(string(log), `step "commands" failed (warning`) {
		t.Errorf("the driver log doesn't fail the step on the write:\n%s", log)
	}
}

// #326, J3.8: a fix round of the review cycle that hands off blocked, with
// its checks passing or failing, parks the run with a resume that runs the
// fix step again and keeps the earlier steps: never abandon and re-run, as
// the pull request is open. The resumed fix round fixes the finding, and the
// run completes with no second implementation.
func TestBlockedFixRoundResumesTheFixStep(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, first string }{
		{"checks pass", ""},
		{"checks fail", "echo broken > a.txt\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDelivery(t)
			d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
			d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
			d.phase(t, "remediate", `if [ ! -e "$stub/blocked-once" ]; then
  touch "$stub/blocked-once"
  `+tc.first+`  printf '%s' '{"status":"blocked","reason":"needs read access to the staging bucket","summary":"Stopped.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],`+evidence+`}' > "$handoff"
else
`+remediate+`fi
`)

			r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
			t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
			want(t, r, blocked, "review/remediation/handoff", "needs read access to the staging bucket", "`prodcaptain resume "+r.ID+"`: step review/remediation/remediate runs again")
			next := r.Next
			if r.Park != nil {
				next = r.Park.Next
			}
			if strings.Contains(next, "abandon") || strings.Contains(next, "rerun") {
				t.Errorf("next = %q; want no abandon and no re-run while the pull request is open", next)
			}

			r = d.result(t, "resume", r.ID, "--wait")
			want(t, r, runs.Completed, "", "", "")
			if got := d.recorded(t, "phases"); got != "implement\nrepair\nremediate\nremediate\n" {
				t.Errorf("agent phases = %q; want the fix step run again, and nothing before it", got)
			}
		})
	}
}

// #326: the re-run of an issue whose last run spent its remediation budget
// with an accepted finding unresolved gives the new run's implementer that
// finding, with its problem and remedy; the first run's implementer was given
// none. The first run's rounds changed no file, and their remediation comments
// say no commit addresses the findings.
func TestRerunGivesTheImplementerTheUnresolvedFindings(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	// The implementer keeps what it is given of the run it re-runs.
	d.phase(t, "implement", `cp "${run}`+fetch.UnresolvedFile+`" "$stub/given.json" 2>/dev/null || :
`+implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	// Each fix round changes nothing, so it resolves nothing.
	d.phase(t, "remediate", handoffDone("Looked at it.", "[]"))

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Failed, "", review.BudgetExhausted, "")
	if given := d.recorded(t, "given.json"); given != "" {
		t.Fatalf("the first run's implementer was given %s; want no findings", given)
	}
	// Its fix rounds made no commit, and their comments on the pull request
	// never say that a commit addresses the findings.
	rounds := 0
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "api --include --method POST") && strings.Contains(c.Stdin, "Remediation cycle") {
			rounds++
			if strings.Contains(c.Stdin, "commit") || !strings.Contains(c.Stdin, "addressed the accepted review findings") {
				t.Errorf("a no-change round's comment = %q; want no commit named as addressing the findings", c.Stdin)
			}
		}
	}
	if rounds != 2 {
		t.Errorf("%d remediation comments; want one for each of the 2 rounds", rounds)
	}

	again := d.result(t, "rerun", r.ID, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
	given := d.recorded(t, "given.json")
	for _, want := range []string{`"run": "` + r.ID + `"`, `"id": "F-`, `"problem": "it is broken"`, `"remedy": "say fixed twice"`} {
		if !strings.Contains(given, want) {
			t.Errorf("the re-run's implementer was given %q; want it to hold %q", given, want)
		}
	}
	if launches := d.recorded(t, "launches"); !strings.Contains(launches, ".prodcaptain/runs/"+again.ID+"/"+fetch.UnresolvedFile) {
		t.Errorf("the re-run's implementation prompt doesn't list %s among its inputs:\n%s", fetch.UnresolvedFile, launches)
	}
}

// J11.3: a develop-issue run blocked at its preflight on a cited ADR that
// was never approved shows Review and approve 1 document as its main
// action. That command approves the ADR at the contracts gate while the run
// keeps its claim, and the run then continues on its own, to completion.
func TestDevelopIssueContinuesAfterApproval(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	file := filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json")
	profileDoc, _ := os.ReadFile(file)
	write(t, file, strings.Replace(string(profileDoc), `"docs": []`, `"docs": [{"role": "adr_dir", "path": "docs/adr/"}]`, 1), 0o600)
	const adr = "docs/adr/ADR-001-old.md"
	write(t, filepath.Join(d.worktree, adr), "# ADR-001: an old decision\n", 0o644)
	d.git(t, "add", "docs")
	d.git(t, "commit", "-q", "-m", "an old ADR")
	d.git(t, "push", "-q", "origin", "main")
	sum := sha256.Sum256([]byte("# ADR-001: an old decision\n"))
	issue, _ := json.Marshal(map[string]any{"number": 8, "title": "Add a thing", "url": "https://github.com/o/r/issues/8", "labels": []any{},
		"body": "Make a.txt say fixed.\n\n## Contract refs\n- adr_dir `" + adr + "` sha256:" + hex.EncodeToString(sum[:]) + "\n"})
	d.gh.On(t, "issue view 8 --repo o/r --json", ghtest.Reply{Stdout: string(issue)})
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=8", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "preflight", adr+" is not approved", "prodcaptain run approve-contracts for="+r.ID)
	n := d.nextStep(t, r.ID)
	if n.Main == nil || n.Main.ID != "approve_contracts" || n.Main.Label != "Review and approve 1 document" {
		t.Fatalf("next step %+v; want Review and approve 1 document", n)
	}

	a := d.result(t, "run", "approve-contracts", "for="+r.ID, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", a.ID) })
	want(t, a, string(model.ParkApproval), "gate", "", "prodcaptain approve")
	listed, manifest := gateDocs(t, a)
	if !slices.Equal(listed, []string{adr}) {
		t.Errorf("the gate lists %v; want the blocking ADR alone", listed)
	}
	if owner := d.claimedBy(t); owner != r.ID {
		t.Errorf("the worktree is claimed by %q while the approval waits; want the blocked run %s", owner, r.ID)
	}
	d.result(t, "approve", a.ID, "--sha256", manifest, "--wait")
	want(t, d.result(t, "status", a.ID), runs.Completed, "", "", "")
	c, ok, err := contract.ReadContinued(a.Dir)
	if err != nil || !ok || !c.Continued || c.For != r.ID {
		t.Fatalf("contract.continue recorded %+v (%v, %v); want run %s continued", c, ok, err, r.ID)
	}

	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if r = d.result(t, "status", r.ID); r.Status != runs.Running && r.Status != runs.Interrupted && r.Status != blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s is still %s at %s after 2 minutes", r.ID, r.Status, r.Step)
		}
	}
	want(t, r, runs.Completed, "", "", "")
	if got := d.recorded(t, "phases"); got != "implement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q; want the whole delivery after the approval", got)
	}
}

// J1.4, #198: a develop-issue run blocked at its preflight because the
// profile requires no check shows Add a check as its main action. The
// command its block prints, with the check's own ID and command, adds the
// check to the profile and continues the run, which then completes.
func TestDevelopIssueContinuesAfterAddCheck(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	file := filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json")
	profileDoc, _ := os.ReadFile(file)
	unchecked, _, _ := strings.Cut(string(profileDoc), `,
  "checks"`)
	write(t, file, unchecked+"}", 0o600)
	issue, _ := json.Marshal(map[string]any{"number": 8, "title": "Add a thing", "url": "https://github.com/o/r/issues/8", "labels": []any{}, "body": "Make a.txt say fixed.\n"})
	d.gh.On(t, "issue view 8 --repo o/r --json", ghtest.Reply{Stdout: string(issue)})
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=8", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	printed := "prodcaptain profile add-check <id> --command=<command> --for=" + r.ID
	want(t, r, blocked, "preflight", "checks.required", printed)
	if n := d.nextStep(t, r.ID); n.Main == nil || n.Main.ID != "add_check" || n.Main.Label != "Add a check" {
		t.Fatalf("next step %+v; want Add a check", n)
	}
	if d.recorded(t, "phases") != "" {
		t.Fatal("an agent ran before the profile required a check")
	}

	// The printed command, with the check filled in.
	added := d.prodcaptain(t, "profile", "add-check", "says-fixed", "--command=grep -q fixed a.txt", "--timeout=60", "--for="+r.ID)
	if !strings.Contains(added, "says-fixed") || !strings.Contains(added, r.ID) {
		t.Errorf("profile add-check said:\n%s\nwant the check added and the run continued", added)
	}
	if doc, _ := os.ReadFile(file); !strings.Contains(string(doc), `"command": "grep -q fixed a.txt"`) {
		t.Errorf("the profile is\n%s\nwant the check in it", doc)
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if r = d.result(t, "status", r.ID); r.Status != runs.Running && r.Status != runs.Interrupted && r.Status != blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s is still %s at %s after 2 minutes", r.ID, r.Status, r.Step)
		}
	}
	want(t, r, runs.Completed, "", "", "")
	if got := d.recorded(t, "phases"); got != "implement\nrepair\nremediate\n" {
		t.Errorf("agent phases = %q; want the whole delivery after the check was added", got)
	}
}

// #182, J11.3, ADR-018 (R4-1): in a project that takes its contracts from
// another one, a develop-issue run blocked at its preflight on a cited ADR
// of that project is not offered Resume, which can't pass: its main action
// reviews the ADR in that project, for this run. That project's Contracts
// screen offers the same review, and approving it there continues the run,
// to completion.
func TestDevelopIssueContinuesAfterApprovalInTheHolder(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	home := d.envValue("PRODCAPTAIN_HOME")
	design, _ := gittest.Clone(t)
	design, err := filepath.EvalSymlinks(design)
	if err != nil {
		t.Fatal(err)
	}
	const adr = "docs/adr/ADR-001-old.md"
	write(t, filepath.Join(design, adr), "# ADR-001: an old decision\n", 0o644)
	gittest.Git(t, design, "add", "docs")
	gittest.Git(t, design, "commit", "-q", "-m", "an old ADR")
	dw, _ := json.Marshal(design)
	write(t, filepath.Join(home, "projects", "design.json"), `{"version": 1, "id": "design", "worktree": `+string(dw)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "adr_dir", "path": "docs/adr/"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`, 0o600)
	file := filepath.Join(home, "projects", "demo.json")
	profileDoc, _ := os.ReadFile(file)
	write(t, file, strings.Replace(string(profileDoc), `"docs": []`, `"docs": [], "contracts_project": "design"`, 1), 0o600)
	sum := sha256.Sum256([]byte("# ADR-001: an old decision\n"))
	issue, _ := json.Marshal(map[string]any{"number": 8, "title": "Add a thing", "url": "https://github.com/o/r/issues/8", "labels": []any{},
		"body": "Make a.txt say fixed.\n\n## Contract refs\n- adr_dir `" + adr + "` sha256:" + hex.EncodeToString(sum[:]) + "\n"})
	d.gh.On(t, "issue view 8 --repo o/r --json", ghtest.Reply{Stdout: string(issue)})
	d.phase(t, "implement", implementBroken+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "repair", repairFixed+handoffDone("Repaired the check.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=8", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "preflight", adr+" is not approved", "prodcaptain run approve-contracts for="+r.ID+"` there")
	n := d.nextStep(t, r.ID)
	if m := n.Main; m == nil || m.ID != "start" || m.Label != "Review and approve 1 document in design" || m.Workflow != "approve-contracts" ||
		m.Worktree != design || m.Values["for"] != r.ID || !strings.Contains(n.Line, "continues this run") {
		t.Fatalf("next step %+v (main %+v); want the review in design, for this run, which continues it", n, n.Main)
	}

	// design's Contracts screen offers the review for this run.
	there := d.project
	there.worktree = design
	var screen struct {
		Result struct {
			Main *struct {
				ID     string            `json:"id"`
				Params map[string]string `json:"params"`
			} `json:"main"`
		}
	}
	if out := there.prodcaptain(t, "contracts", "--json"); json.Unmarshal([]byte(out), &screen) != nil || screen.Result.Main == nil ||
		screen.Result.Main.ID != "review" || screen.Result.Main.Params["for"] != r.ID {
		t.Fatalf("design's contracts main %+v; want the review for %s", screen.Result.Main, r.ID)
	}
	a := there.result(t, "run", "approve-contracts", "for="+r.ID, "--wait")
	t.Cleanup(func() { there.prodcaptain(t, "stop", a.ID) })
	want(t, a, string(model.ParkApproval), "gate", "", "prodcaptain approve")
	listed, manifest := gateDocs(t, a)
	if !slices.Equal(listed, []string{adr}) {
		t.Errorf("the gate lists %v; want the blocking ADR alone", listed)
	}
	there.result(t, "approve", a.ID, "--sha256", manifest, "--wait")
	want(t, there.result(t, "status", a.ID), runs.Completed, "", "", "")
	c, ok, err := contract.ReadContinued(a.Dir)
	if err != nil || !ok || !c.Continued || c.For != r.ID {
		t.Fatalf("contract.continue recorded %+v (%v, %v); want run %s continued", c, ok, err, r.ID)
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if r = d.result(t, "status", r.ID); r.Status != runs.Running && r.Status != runs.Interrupted && r.Status != blocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s is still %s at %s after 2 minutes", r.ID, r.Status, r.Step)
		}
	}
	want(t, r, runs.Completed, "", "", "")
}

// P16 (J3.2): a second run on a claimed worktree is refused, naming the run
// that holds it, before it checks or changes anything.
func TestDevelopIssueSecondRunRefused(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	d.phase(t, "implement", `touch "$stub/working"
sleep 600
`)
	first := d.result(t, "run", "develop-issue", "issue=7")
	t.Cleanup(func() { d.prodcaptain(t, "stop", first.ID) })
	d.waitWorking(t, first)
	branch := strings.TrimSpace(d.git(t, "branch", "--show-current"))

	second := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", second.ID) })
	want(t, second, blocked, "claim", first.ID, "prodcaptain abandon "+first.ID)
	if owner := d.claimedBy(t); owner != first.ID {
		t.Errorf("the worktree is claimed by %q, want %s", owner, first.ID)
	}
	if got := d.recorded(t, "phases"); got != "implement\n" {
		t.Errorf("agent phases = %q, want only the first run's", got)
	}
	if got := strings.TrimSpace(d.git(t, "branch", "--show-current")); got != branch {
		t.Errorf("the refused run moved the worktree from %s to %s", branch, got)
	}
}

// P17: a required check that the repairs can't fix fails the run once the
// pinned budget (2) is spent, with the check unresolved and a next action,
// and nothing is committed or pushed.
func TestCheckRepairExhaustedFailsTheRun(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	d.phase(t, "implement", implementBroken+handoffDone("Tried.", "[]"))
	d.phase(t, "repair", "echo still broken > a.txt\n")

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Failed, "checks/repair-gate", review.CheckRepairExhausted, "prodcaptain abandon")
	if got := d.recorded(t, "phases"); got != "implement\nrepair\nrepair\n" {
		t.Errorf("agent phases = %q, want the implementation and two repairs", got)
	}
	s := d.result(t, "status", r.ID).Summary
	if s == nil || s.Outcome != "failed" || !slices.Equal(s.UnresolvedIDs, []string{"says-fixed"}) || s.Reason == nil || !strings.HasPrefix(*s.Reason, review.CheckRepairExhausted) {
		t.Errorf("summary = %+v, want failed with says-fixed unresolved", s)
	}
	if l := readLedger(t, r); len(l.Commits) != 0 || l.Pushed != "" {
		t.Errorf("ledger = %+v, want nothing committed or pushed", l)
	}
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "pr create") {
			t.Errorf("a pull request was opened: %v", c.Args)
		}
	}
}

// J4: an open pull request is checked out at its head, reviewed with the
// check results, remediated on its branch and reported ready.
func TestReviewPR(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	d.phase(t, "remediate", remediate)
	prHead := d.openPR(t)

	r := d.result(t, "run", "review-pr", "pr=12", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")
	if got := d.recorded(t, "phases"); got != "remediate\n" {
		t.Errorf("agent phases = %q, want one remediation", got)
	}
	l := readLedger(t, r)
	head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	if l.Branch != "feature" || len(l.Commits) != 1 || l.Pushed != head || l.PR == nil || l.PR.Number != 12 {
		t.Fatalf("ledger = %+v, want one remediation pushed to PR #12 on feature", l)
	}
	if got := strings.TrimSpace(d.git(t, "rev-parse", head+"^")); got != prHead {
		t.Errorf("the remediation's parent is %s, want the PR's head %s", got, prHead)
	}
	// The reviewer got the checks of the PR's head.
	table, err := os.ReadFile(filepath.Join(d.worktree, ".prodcaptain", "runs", r.ID, "review", "checks.json"))
	if err != nil || !strings.Contains(string(table), `"says-fixed"`) {
		t.Errorf("the reviewer's checks.json = %s (%v), want the profile's check", table, err)
	}
	if body, err := os.ReadFile(filepath.Join(d.worktree, ".prodcaptain", "runs", r.ID, "review", "pr-body.md")); err != nil || string(body) != "Their change." {
		t.Errorf("the reviewer's pr-body.md = %q (%v), want the PR's body", body, err)
	}
	if writes := d.writesOutsideBuiltins(t, r); len(writes) > 0 {
		t.Errorf("writes outside deliver.* and comment.post:\n%s", strings.Join(writes, "\n"))
	}
}

// openPR opens pull request #12 on origin's feature branch, whose one commit
// makes a.txt say fixed, and leaves the worktree on main. It returns the PR's
// head.
func (d delivery) openPR(t *testing.T) string {
	t.Helper()
	d.git(t, "switch", "-q", "-c", "feature")
	write(t, filepath.Join(d.worktree, "a.txt"), "fixed\n", 0o644)
	d.git(t, "commit", "-q", "-am", "theirs")
	prHead := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	d.git(t, "push", "-q", "origin", "feature")
	d.git(t, "switch", "-q", "main")
	view, _ := json.Marshal(map[string]any{"number": 12, "url": "https://github.com/o/r/pull/12", "baseRefName": "main", "headRefName": "feature",
		"headRefOid": prHead, "state": "OPEN", "isCrossRepository": false, "body": "Their change.", "closingIssuesReferences": []any{}})
	d.gh.On(t, "pr view 12 --repo o/r --json", ghtest.Reply{Stdout: string(view)})
	return prHead
}

// #251: a required check that fails for a cause outside the tree ends the
// review at readiness. Its next action names no internal step, and once the
// cause is fixed, following it brings the PR to readiness: a resume would
// read the same failed result again, as the checks ran at an earlier step.
func TestReviewPRAfterACheckFailedOutsideTheTree(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	// The check passes on the PR's tree only once the file outside the
	// worktree, and outside the sandbox's denied home, exists.
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(outside, "ready")
	command, _ := json.Marshal("grep -q fixed a.txt && test -e " + quote(ready))
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "says-fixed", "command": `+string(command)+`, "required": true, "timeout_s": 60}]}`, 0o600)
	// The challenger rejects the reviewer's finding, so no remediation runs
	// the checks again on a new tree.
	d.phase(t, "challenger", `answer=$(printf '%s' "$answer" | sed 's/"accepted"/"rejected"/')`+"\n")
	d.openPR(t)

	r := d.result(t, "run", "review-pr", "pr=12", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Failed, "readiness", "the required checks did not all pass on HEAD's tree", "prodcaptain rerun "+r.ID)
	for _, text := range []string{r.Reason, r.Next} {
		if strings.Contains(text, "checks.run") || strings.Contains(text, "prodcaptain resume") {
			t.Errorf("readiness said %q; want no internal step and no resume, which reads the same failed result", text)
		}
	}
	commands := regexp.MustCompile("`prodcaptain ([^`]+)`").FindAllStringSubmatch(r.Next, -1)
	if len(commands) != 1 {
		t.Fatalf("next action %q gives %d commands; want the one that brings the run to readiness", r.Next, len(commands))
	}

	write(t, ready, "", 0o644)
	again := d.result(t, append(strings.Fields(commands[0][1]), "--wait")...)
	t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
	want(t, again, runs.Completed, "", "", "")
	if again.ID == r.ID {
		t.Errorf("the next action went on in run %s; want a new run", r.ID)
	}
	var readiness review.Summary
	if data, err := os.ReadFile(filepath.Join(again.Dir, review.ReadinessFile)); err != nil || json.Unmarshal(data, &readiness) != nil || readiness.Outcome != "ready" {
		t.Errorf("the new run's %s = %s (%v), want the PR ready", review.ReadinessFile, data, err)
	}
}

// gitWrites are the git commands that change a branch, the index, the
// worktree's checkout or a remote. A fetch changes only remote-tracking refs.
var gitWrites = []string{"add", "am", "apply", "branch", "checkout", "cherry-pick", "commit", "commit-tree", "merge", "push",
	"rebase", "reset", "restore", "revert", "rm", "stash", "switch", "tag", "update-ref"}

// isWrite reports whether a recorded call writes, as "<program> <args>".
func isWrite(program string, args []string) (string, bool) {
	switch program {
	case "git":
		for i := 0; i < len(args); i++ {
			switch a := args[i]; {
			case a == "-c" || a == "-C" || a == "--git-dir" || a == "--work-tree":
				i++
			case strings.HasPrefix(a, "-"):
			default:
				if a == "branch" && (slices.Contains(args[i+1:], "--show-current") || slices.Contains(args[i+1:], "--list")) {
					return "", false
				}
				return "git " + strings.Join(args[i:], " "), slices.Contains(gitWrites, a)
			}
		}
	case "gh":
		text := "gh " + strings.Join(args, " ")
		if len(args) > 0 && args[0] == "api" {
			return text, apiWrites(args[1:])
		}
		if len(args) > 1 && (args[0] == "pr" || args[0] == "issue" || args[0] == "repo" || args[0] == "label" || args[0] == "release") {
			return text, !slices.Contains([]string{"view", "list", "status", "diff", "checks"}, args[1])
		}
		if len(args) > 1 && args[0] == "project" {
			return text, !slices.Contains([]string{"view", "list", "field-list", "item-list"}, args[1])
		}
	}
	return "", false
}

// The P6 detector counts every write: an index write such as git add, and
// a GitHub API request that is not a GET, however its method is given.
func TestIsWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		call  string
		write bool
	}{
		{"git add -A", true},
		{"git -C w add a.txt", true},
		{"git status --porcelain", false},
		{"git branch --show-current", false},
		{"gh api --method POST repos/o/r/issues/1/comments", true},
		{"gh api --method=PATCH repos/o/r/pulls/1", true},
		{"gh api -X DELETE repos/o/r/git/refs/heads/x", true},
		{"gh api -XPOST repos/o/r/issues", true},
		{"gh api repos/o/r/issues/1/comments -f body=x", true},
		{"gh api repos/o/r/issues/1/comments -fbody=x", true},
		{"gh api repos/o/r/issues -F title=x", true},
		{"gh api repos/o/r/issues --raw-field=title=x", true},
		{"gh api repos/o/r/issues --input -", true},
		{"gh api --method GET repos/o/r/issues -f state=open", false},
		{"gh api -X get repos/o/r/issues -F per_page=100", false},
		{"gh api --paginate --slurp repos/o/r/issues?per_page=100", false},
		{"gh pr create --title t", true},
		{"gh pr view 1 --json body", false},
		{"gh issue create --repo o/r --title t", true},
		{"gh issue edit 1 --repo o/r --body-file -", true},
		{"gh project item-add 3 --owner o --url u", true},
		{"gh project item-edit --id i", true},
		{"gh project item-list 3 --owner o", false},
		{"gh project field-list 3 --owner o", false},
	} {
		fields := strings.Fields(tc.call)
		if _, got := isWrite(fields[0], fields[1:]); got != tc.write {
			t.Errorf("isWrite(%q) = %v, want %v", tc.call, got, tc.write)
		}
	}
}

// apiWrites reports whether gh api's arguments make a request other than a
// GET: a method set to another (--method X, --method=X, -X X, -XX), or,
// with no method set, a field or a body, which gh sends as a POST.
func apiWrites(args []string) bool {
	method, body := "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch {
		case a == "--method" || a == "-X":
			method = next()
		case strings.HasPrefix(a, "--method="):
			method = strings.TrimPrefix(a, "--method=")
		case strings.HasPrefix(a, "-X"):
			method = strings.TrimPrefix(a, "-X")
		case a == "-f" || a == "-F" || a == "--field" || a == "--raw-field" || a == "--input":
			body = true
			next()
		case strings.HasPrefix(a, "--field=") || strings.HasPrefix(a, "--raw-field=") || strings.HasPrefix(a, "--input="),
			len(a) > 2 && (strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-F")):
			body = true
		}
	}
	if method != "" {
		return !strings.EqualFold(method, "GET")
	}
	return body
}

// writeBuiltin reports whether step is a built-in that may write to git and
// GitHub (P6): delivery's, publication's issues and Project placement, and
// project inception's repository setup, its labels and milestones, and
// publication's structure, the labels, milestones and Status option it
// creates where missing (#184), and the Milestone Runner's merges: of an
// issue's pull request (J3b.4), and of its round's (J3b.8), whose decision
// puts the worktree at origin/<base> first.
func writeBuiltin(step string) bool {
	return strings.HasPrefix(step, "deliver.") || step == "comment.post" || step == "publish.issues" || step == "publish.place" ||
		step == "inception.apply" || step == "publish.structure" || step == "milestone.merge" || step == "milestone.round" || step == "milestone.round_merge"
}

// writes maps each git and gh write the run r made to the step that was open
// in its event log then, as "<builtin>: <command>", and lists those made
// outside writeBuiltin's.
func (d delivery) writes(t *testing.T, r result) (writes, outside []string) {
	t.Helper()
	steps := openSteps(t, filepath.Join(r.Dir, audit.EventsFile))
	data, err := os.ReadFile(filepath.Join(d.stub, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\x1e"), "\x1e") {
		program, rest, _ := strings.Cut(line, " ")
		offsetsText, argText, _ := strings.Cut(rest, " ")
		offset, ok := runOffset(t, offsetsText, r.ID)
		if !ok {
			continue // before the run: the test's own setup
		}
		args := strings.Split(strings.TrimSuffix(argText, "\x00"), "\x00")
		command, write := isWrite(program, args)
		if !write {
			continue
		}
		step := steps(offset)
		writes = append(writes, step+": "+command)
		if !writeBuiltin(step) {
			outside = append(outside, step+": "+command)
		}
	}
	return writes, outside
}

// runOffset is the size of run id's event log when the call was recorded,
// from the recorder's "<run>=<size>," list; ok is false when the run had no
// log yet.
func runOffset(t *testing.T, offsets, id string) (offset int, ok bool) {
	t.Helper()
	for _, field := range strings.Split(strings.TrimSuffix(offsets, ","), ",") {
		run, size, _ := strings.Cut(field, "=")
		if run != id {
			continue
		}
		offset, err := strconv.Atoi(size)
		if err != nil {
			t.Fatalf("calls: offsets %q", offsets)
		}
		return offset, true
	}
	return 0, false
}

func (d delivery) writesOutsideBuiltins(t *testing.T, r result) []string {
	t.Helper()
	_, outside := d.writes(t, r)
	return outside
}

// openSteps reads an event log, and returns what was running at a byte
// offset of it: the innermost step started and not ended by then, as its
// built-in's name, "agent <path>" for another step, or "no step".
func openSteps(t *testing.T, path string) func(offset int) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	type event struct {
		end   int
		typ   string
		path  string
		label string
	}
	var events []event
	at := 0
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(nil, 1<<24)
	for scanner.Scan() {
		at += len(scanner.Bytes()) + 1
		var e struct {
			Type string         `json:"type"`
			Path []string       `json:"path"`
			Data map[string]any `json:"data"`
		}
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			continue
		}
		label := "agent " + strings.Join(e.Path, "/")
		if b, ok := e.Data["builtin"].(string); ok {
			label = b
		}
		events = append(events, event{end: at, typ: e.Type, path: strings.Join(e.Path, "/"), label: label})
	}
	return func(offset int) string {
		var open []event
		for _, e := range events {
			if e.end > offset {
				break
			}
			switch audit.EventType(e.typ) {
			case audit.EventStepStart:
				open = append(open, e)
			case audit.EventStepEnd:
				for i := len(open) - 1; i >= 0; i-- {
					if open[i].path == e.path {
						open = append(open[:i], open[i+1:]...)
						break
					}
				}
			}
		}
		if len(open) == 0 {
			return "no step"
		}
		return open[len(open)-1].label
	}
}

// J3.1: a check the issue lists under Required checks: that the profile
// doesn't have refuses the run at preflight, before any agent starts, naming
// it with its fix; once the profile has it, the resumed run requires it.
func TestDevelopIssueUnknownRequiredCheck(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	issue, _ := json.Marshal(map[string]any{"number": 8, "title": "Add a thing", "url": "https://github.com/o/r/issues/8", "labels": []any{},
		"body": "Make a.txt say fixed.\n\nRequired checks: sql\n"})
	d.gh.On(t, "issue view 8 --repo o/r --json", ghtest.Reply{Stdout: string(issue)})
	d.phase(t, "implement", "echo fixed > a.txt\n"+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=8", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "preflight", "requires the check sql (the profile has no such check)", "prodcaptain profile add-check")
	if d.recorded(t, "phases") != "" {
		t.Fatal("an agent ran before preflight passed")
	}
	d.prodcaptain(t, "profile", "add-check", "sql", "--command=grep -q fixed a.txt", "--optional")
	r = d.result(t, "resume", r.ID, "--wait")
	want(t, r, runs.Completed, "", "", "")
	tree := strings.TrimSpace(d.git(t, "rev-parse", "HEAD^{tree}"))
	if _, err := os.Stat(filepath.Join(r.Dir, "checks", tree, "sql.json")); err != nil {
		t.Errorf("the issue's sql check has no record on the delivered tree: %v", err)
	}
}

// J3.4 (ADR-024): the implementer runs a check through the run's check
// service, which its edit step gives it: it reads the check's output and
// exit status as the command prints them, and the record is the run's
// agent-checks/, never evidence.
func TestDevelopIssueAgentCheckThroughTheService(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	// The prompt offers the check command only where the seatbelt applies,
	// which a check's own sandbox can't nest; the service runs it anyway, with
	// the binary that checks the handoff.
	d.phase(t, "implement", `exe=$(printf '%s\n' "$args" | sed -n 's/.*check the handoff with exactly .\(.*\) handoff validate .*/\1/p' | head -1)
cmd="$exe check"
echo "${PRODCAPTAIN_CHECK_SOCKET:+socket}" > "$stub/service"
echo fixed > a.txt
eval "$cmd says-fixed" > "$stub/agent-check.out" 2>&1
echo "exit $?" >> "$stub/agent-check.out"
`+handoffDone("Made a.txt say it.", "[]"))
	d.phase(t, "remediate", remediate)

	r := d.result(t, "run", "develop-issue", "issue=7", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")
	if got := d.recorded(t, "service"); got != "socket\n" {
		t.Errorf("the implementer's environment names the check service: %q; want it given", got)
	}
	if out := d.recorded(t, "agent-check.out"); !strings.Contains(out, "check says-fixed: PASS, exit 0") || !strings.HasSuffix(out, "exit 0\n") {
		t.Errorf("the agent's check printed %q; want it passed through the service", out)
	}
	var rec map[string]any
	data, err := os.ReadFile(filepath.Join(r.Dir, "agent-checks", "says-fixed.json"))
	if err == nil {
		err = json.Unmarshal(data, &rec)
	}
	if err != nil || rec["status"] != "PASS" || rec["delivery_evidence"] != false {
		t.Errorf("the agent's record %s (%v); want PASS, never evidence", data, err)
	}
}
