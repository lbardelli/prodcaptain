package runs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/app"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// J5 from the CLI, end to end: the prodcaptain command and its detached driver,
// with real git, stub claude and codex, the recording gh stub, and the
// shipped workflows.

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

// multiAccountEnv makes prodcaptain take Claude Code's pinned version as
// qualified for several accounts (ADR-008), as no pinned version is yet.
const multiAccountEnv = "PRODCAPTAIN_TEST_MULTI_ACCOUNT"

func init() {
	runs.CLIMain = func(args []string) int {
		if os.Getenv(multiAccountEnv) != "" {
			pin := agentcli.Pins["claude"]
			pin.MultiAccount = true
			agentcli.Pins["claude"] = pin
		}
		// An edit run's preflight probes the check sandbox. Where the seatbelt
		// can't nest, it is taken to hold, so these runs still go end to end.
		if sandbox.Probe(context.Background(), sandbox.Exec) != nil {
			doctor.UseSandboxSelfTest(func(context.Context) ([]sandbox.Boundary, error) {
				return []sandbox.Boundary{{Name: "network", Held: true}}, nil
			})
		}
		if fake := os.Getenv(fakeSandboxEnv); fake != "" {
			checks.UseSandboxExec(fake)
		}
		// The run's check service binds its socket where a check's own
		// sandbox allows it, and no pinned Codex runs its socket probe.
		checks.UseSocketRoot(sandboxtest.SocketRoot())
		checks.UseCodexProbe(func(context.Context, string, string) error { return nil })
		return app.Main(args, os.Stdout, os.Stderr)
	}
}

// launchEnd ends each entry the stubs record in $stub/launches.
const launchEnd = "--- end of launch ---\n"

// claudeStub answers a read-only role with $stub/answer as its structured
// output, and otherwise runs $stub/work.sh in the worktree with $handoff set
// to where the prompt says the handoff goes. Each launch appends "launch
// claude" and its arguments, one a line, to $stub/launches, then launchEnd,
// and its CLAUDE_CONFIG_DIR, or "unset", to $stub/accounts;
// each sign-in status check appends "status claude" and "account " with its
// CLAUDE_CONFIG_DIR, or "unset", then launchEnd. It reports it signed out
// while $stub/signed-out exists, and an API key sign-in while the account's
// folder has an api-billed file. While $stub/quota
// exists, a launch prints it, and $stub/quota-stderr on stderr if it exists,
// and exits 1, as Claude does on a usage limit.
//
// An interactive session, as resume --attach starts it with no -p, runs
// $stub/work.sh, appends one turn to its transcript in its account's
// projects/ folder, and gives each $stub/statusline-*.json, in name order and
// with SESSION replaced by its session, to the status-line command its
// --settings name, as Claude's status line does. Then it ends the step as its
// prompt says, with the command it names, and runs its Stop hook,
// turn-committed; unless $stub/no-complete exists, when it just exits, or
// $stub/hang exists, when it makes $stub/hung and waits until it is ended.
const claudeStub = `#!/bin/sh
stub=%s
case "$1" in
--version) echo '2.1.332 (stub)'; exit ;;
auth) printf 'status claude\naccount %%s\n%%s' "${CLAUDE_CONFIG_DIR-unset}" %s >> "$stub/launches"
  if [ -e "$stub/signed-out" ]; then echo '{"loggedIn":false}'
  elif [ -n "${CLAUDE_CONFIG_DIR-}" ] && [ -e "$CLAUDE_CONFIG_DIR/api-billed" ]; then echo '{"loggedIn":true,"authMethod":"api_key"}'
  else echo '{"loggedIn":true,"authMethod":"claude.ai"}'; fi; exit ;;
esac
{ echo 'launch claude'; printf '%%s\n' "$@"; printf 'account %%s\n%%s' "${CLAUDE_CONFIG_DIR-unset}" %s; } >> "$stub/launches"
printf '%%s\n' "${CLAUDE_CONFIG_DIR-unset}" >> "$stub/accounts"
if [ -e "$stub/quota" ]; then cat "$stub/quota"; [ -e "$stub/quota-stderr" ] && cat "$stub/quota-stderr" >&2; exit 1; fi
args=$(printf '%%s\n' "$@")
if printf '%%s\n' "$args" | grep -qx -- --json-schema; then
  echo '{"type":"system","subtype":"init","session_id":"ro","tools":["Read","Grep","Glob","StructuredOutput"]}'
  echo '{"type":"result","subtype":"success","result":"done","structured_output":'"$(cat "$stub/answer")"'}'
  exit
fi
handoff=$(printf '%%s\n' "$args" | sed -n 's/^Output: write .\(.*\). as one JSON document.*/\1/p')
if ! printf '%%s\n' "$args" | grep -qx -- -p; then
  [ -e "$stub/work.sh" ] && . "$stub/work.sh"
  session=$(printf '%%s\n' "$args" | sed -n '/^--session-id$/{n;p;}')
  store=${CLAUDE_CONFIG_DIR:-$HOME/.claude}/projects/stub
  mkdir -p "$store"
  printf '%%s\n' '{"type":"user","promptId":"prompt","message":{"content":"work"}}' \
    '{"type":"assistant","timestamp":"2026-01-01T00:00:00Z","message":{"id":"m1","model":"opus","content":[],"usage":{"input_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"output_tokens":8}}}' >> "$store/$session.jsonl"
  statusline=$(printf '%%s\n' "$args" | sed -n 's/.*"statusLine":{"command":"\([^"]*\)".*/\1/p')
  for payload in "$stub"/statusline-*.json; do
    [ -e "$payload" ] && sed "s/SESSION/$session/" "$payload" | eval "$statusline"
  done
  [ -e "$stub/no-complete" ] && exit 0
  if [ -e "$stub/hang" ]; then : > "$stub/hung"; while :; do sleep 1; done; fi
  complete=$(printf '%%s\n' "$args" | sed -n 's/.*You MUST run the absolute path command .\(.*\). with your shell tool.*/\1/p')
  eval "$complete" && eval "${complete%% step complete} internal turn-committed"
  exit
fi
[ -e "$stub/work.sh" ] && . "$stub/work.sh"
echo '{"type":"result","subtype":"success","result":"done"}'
`

// codexStub is a reviewer with no finding. As an edit role it runs
// $stub/codex-work.sh in the worktree, with $args its arguments, one a line.
// It records its launches and sign-in status checks in $stub/launches, as
// claudeStub does, with CODEX_HOME as the account. An interactive session,
// with --no-alt-screen, runs $stub/codex-work.sh, ends the step as its prompt
// says, and runs the notify command its -c notify names. debug models, which
// every run start asks (#93), lists the model these tests pin to Codex, and
// is no launch.
const codexStub = `#!/bin/sh
stub=%s
# As codex does, a -c setting may come before the subcommand.
first=$1; [ "$first" = -c ] && first=$3
case "$first" in
--version) echo 'codex-cli 0.177.4'; exit ;;
login) printf 'status codex\naccount %%s\n%%s' "${CODEX_HOME-unset}" %s >> "$stub/launches"; echo 'Logged in using ChatGPT'; exit ;;
debug) echo '{"models":[{"slug":"gpt-5.2-codex","visibility":"list"}]}'; exit ;;
esac
{ echo 'launch codex'; printf '%%s\n' "$@"; printf 'account %%s\n%%s' "${CODEX_HOME-unset}" %s; } >> "$stub/launches"
args=$(printf '%%s\n' "$@")
if printf '%%s\n' "$args" | grep -qx -- --no-alt-screen; then
  [ -e "$stub/codex-work.sh" ] && . "$stub/codex-work.sh"
  complete=$(printf '%%s\n' "$args" | sed -n 's/.*You MUST run the absolute path command .\(.*\). with your shell tool.*/\1/p')
  notify=$(printf '%%s\n' "$args" | sed -n 's/^notify=\["\([^"]*\)","internal","turn-committed"\]$/\1/p')
  eval "$complete" && "$notify" internal turn-committed '{"type":"agent-turn-complete"}'
  exit
fi
out=
while [ $# -gt 0 ]; do
  if [ "$1" = -o ]; then out=$2; fi
  shift
done
if [ -n "$out" ]; then
  echo '{"reviewed":null,"findings":[],"assumptions":[],"follow_ups":[],"reported_problems":[]}' > "$out"
elif [ -e "$stub/codex-work.sh" ]; then
  . "$stub/codex-work.sh"
fi
echo '{"type":"thread.started","thread_id":"t-1"}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
`

// evidence is a done handoff's delivery evidence.
const evidence = `"guide_disposition":{"status":"not_needed","detail":"none"},"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":null`

// handoffJSON is a handoff with the given status and summary.
func handoffJSON(status, summary string) string {
	reason := "null"
	if status == "blocked" {
		reason = `"the inputs are missing"`
	}
	return `{"status":"` + status + `","reason":` + reason + `,"summary":"` + summary + `","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}`
}

// project is a checkout with its profile in a ProdCaptain home, stub agents, and
// the environment prodcaptain runs in.
type project struct {
	worktree, remote, home, stub string
	env                          []string
}

// newProject makes a project whose origin is a bare repository, and whose
// profile has the given fields besides its version, id and worktree.
func newProject(t *testing.T, fields string) *project {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree, remote := gittest.Clone(t)
	p := &project{worktree: worktree, remote: remote, home: filepath.Join(root, "home"), stub: filepath.Join(root, "stub")}
	w, _ := json.Marshal(worktree)
	write(t, filepath.Join(p.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, `+fields+`}`, 0o600)
	doctortest.CurrentReleases(t, p.home) // run start asks no vendor
	write(t, filepath.Join(p.stub, "claude"), fmt.Sprintf(claudeStub, quote(p.stub), quote(launchEnd), quote(launchEnd)), 0o755)
	write(t, filepath.Join(p.stub, "codex"), fmt.Sprintf(codexStub, quote(p.stub), quote(launchEnd), quote(launchEnd)), 0o755)
	p.env = gittest.Env(append(selection.CleanEnv(os.Environ(), false),
		runs.CLIEnv+"=1", "HOME="+root, "PRODCAPTAIN_HOME="+p.home,
		"PRODCAPTAIN_CLAUDE="+filepath.Join(p.stub, "claude"), "PRODCAPTAIN_CODEX="+filepath.Join(p.stub, "codex"), "GH_TOKEN=secret"))
	if sandbox.Probe(context.Background(), sandbox.Exec) != nil {
		fake := filepath.Join(root, "sandbox-exec")
		write(t, fake, fakeSandbox, 0o755)
		p.env = append(p.env, fakeSandboxEnv+"="+fake)
	}
	write(t, filepath.Join(worktree, "a.txt"), "broken\n", 0o644)
	p.git(t, "add", "a.txt")
	p.git(t, "commit", "-q", "-m", "a")
	p.git(t, "push", "-q", "origin", "main")
	return p
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// quote is s in single quotes, for sh.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (p *project) git(t *testing.T, args ...string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, p.worktree, args...))
}

// envelope is a command's answer.
type envelope struct {
	Result struct {
		runs.Info
		Pins          profile.Pins `json:"pins"`
		ClaimReleased bool         `json:"claim_released"`
	} `json:"result"`
	Error *app.Error `json:"error"`
}

// prodcaptain runs one command in the worktree, in a process of its own, and
// returns its JSON envelope.
func (p *project) prodcaptain(t *testing.T, args ...string) envelope {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, append(args, "--json")...) // #nosec G204 -- this test binary, as prodcaptain
	cmd.Dir, cmd.Env = p.worktree, p.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var e envelope
	if jsonErr := json.Unmarshal(out, &e); jsonErr != nil {
		t.Fatalf("prodcaptain %v: %v, %v\n%s%s", args, err, jsonErr, out, stderr.String())
	}
	return e
}

// ok runs a command that must succeed.
func (p *project) ok(t *testing.T, args ...string) envelope {
	t.Helper()
	e := p.prodcaptain(t, args...)
	if e.Error != nil {
		t.Fatalf("prodcaptain %v: %+v", args, e.Error)
	}
	return e
}

// start starts a run, which the test stops when it ends.
func (p *project) start(t *testing.T, args ...string) runs.Info {
	t.Helper()
	info := p.ok(t, append([]string{"run"}, args...)...).Result.Info
	t.Cleanup(func() { p.prodcaptain(t, "stop", info.ID) })
	return info
}

// want checks a run's status and step, and that its reason, or its park's,
// holds reason.
func want(t *testing.T, info runs.Info, status, step, reason string) {
	t.Helper()
	got := info.Reason
	if info.Park != nil {
		got = info.Park.Reason
	}
	if info.Status != status || (step != "" && info.Step != step) || !strings.Contains(got, reason) {
		log, _ := os.ReadFile(filepath.Join(info.Dir, runs.DriverLog))
		t.Fatalf("run is %s at %q (%q); want %s at %q with %q\ndriver.log:\n%s", info.Status, info.Step, got, status, step, reason, log)
	}
}

// launches are the stub claude's launches so far, each its arguments, one a
// line.
func (p *project) launches(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.stub, "launches"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.SplitAfter(strings.TrimSuffix(string(data), launchEnd), launchEnd)
}

// agentLaunches are the launches of the stub provider's agents, in order.
func (p *project) agentLaunches(t *testing.T, provider string) []string {
	t.Helper()
	var out []string
	for _, l := range p.launches(t) {
		if strings.HasPrefix(l, "launch "+provider+"\n") {
			out = append(out, l)
		}
	}
	return out
}

// wantBillingChecked fails unless every agent launch so far came right after
// a sign-in status check on the provider that launched it, run under the
// launch's account (P9).
func (p *project) wantBillingChecked(t *testing.T) {
	t.Helper()
	log := p.launches(t)
	n := 0
	for i, l := range log {
		provider, ok := strings.CutPrefix(strings.SplitN(l, "\n", 2)[0], "launch ")
		if !ok {
			continue
		}
		n++
		if i == 0 || !strings.HasPrefix(log[i-1], "status "+provider+"\n") {
			t.Errorf("launch %d, on %s, came after %q; want it right after a sign-in status check on %s\nlog:\n%s",
				i, provider, strings.SplitN(log[max(i-1, 0)], "\n", 2)[0], provider, strings.Join(log, ""))
		} else if checked, launched := entryAccount(log[i-1]), entryAccount(l); checked != launched {
			t.Errorf("launch %d, on %s account %q, came after a sign-in status check on account %q; want the same account", i, provider, launched, checked)
		}
	}
	if n == 0 {
		t.Error("no agent launched")
	}
}

// entryAccount is the sign-in folder variable a stub launch or status check
// recorded, "unset" for none.
func entryAccount(entry string) string {
	lines := strings.Split(strings.TrimSuffix(entry, launchEnd), "\n")
	return strings.TrimPrefix(lines[len(lines)-2], "account ")
}

// readOnlyLaunches are the launches of a read-only role.
func (p *project) readOnlyLaunches(t *testing.T) []string {
	t.Helper()
	var ro []string
	for _, l := range p.launches(t) {
		if strings.Contains(l, "--json-schema\n") {
			ro = append(ro, l)
		}
	}
	return ro
}

// state is the run's state file, as it is now.
func state(t *testing.T, info runs.Info) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(info.Dir, runs.StateFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// readOnlyRun is a project's read-only run-skill, parked blocked: its drafter
// answers a blocked handoff until the test changes its answer. The profile
// pins the reviewer and the challenger to models of two families.
func readOnlyRun(t *testing.T) (*project, runs.Info) {
	t.Helper()
	p := newProject(t, `"lifecycle": "inception", "context": {"docs": []},
  "roles": {"reviewer": {"cli": "codex", "model": "gpt-5.2-codex"}, "challenger": {"cli": "claude", "model": "opus"}},
  "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]`)
	write(t, filepath.Join(p.stub, "answer"), handoffJSON("blocked", "Could not read it."), 0o600)
	r := p.start(t, "run-skill", "skill=research-codebase", "class=read-only", "--wait")
	want(t, r, string(model.ParkBlocked), "read-only/handoff", "the inputs are missing")
	return p, r
}

// J5.4, P20: resume --from a read-only node runs it again, and the steps
// after it, which read its output: the drafter answers anew, and the handoff
// that parked the run on its earlier answer passes. A plain resume runs only
// the step the run is at, and parks again on the old answer.
func TestResumeFromReadOnlyNode(t *testing.T) {
	t.Parallel()
	p, r := readOnlyRun(t)
	write(t, filepath.Join(p.stub, "answer"), handoffJSON("done", "Read the code."), 0o600)

	again := p.ok(t, "resume", r.ID, "--wait").Result.Info
	want(t, again, string(model.ParkBlocked), "read-only/handoff", "the inputs are missing")
	if n := len(p.readOnlyLaunches(t)); n != 1 {
		t.Fatalf("a plain resume launched the drafter again (%d launches); want it to resume at the handoff", n)
	}

	// A node the worktree can't run again (review.CheckRewind) is refused
	// before anything changes, a pin change with it included.
	before := state(t, r)
	var checked string
	_, err := runs.ResumeWith(r.Dir, runs.Changes{From: "draft", Role: "reviewer", Provider: "claude",
		CheckRewind: func(runDir, worktree string, node *model.Step) error {
			checked = runDir + " " + worktree + " " + node.ID
			return errors.New("stale inputs")
		}}, runs.LaunchOptions{})
	if !errors.Is(err, runs.ErrInvalidChange) || checked != r.Dir+" "+r.Worktree+" draft" {
		t.Fatalf("resume --from draft with a refusing check = %v, checked %q; want an invalid change, checked on the draft node", err, checked)
	}
	if pins, err := profile.ReadPins(r.Dir); err != nil || len(pins.Changes) != 0 || state(t, r) != before || len(p.readOnlyLaunches(t)) != 1 {
		t.Fatalf("a refused --from changed the pins (%+v, %v) or the state, or launched an agent", pins.Changes, err)
	}

	// The node's ID alone names it in the scope the run is in.
	done := p.ok(t, "resume", r.ID, "--from", "draft", "--wait").Result.Info
	want(t, done, runs.Completed, "", "")
	if n := len(p.readOnlyLaunches(t)); n != 2 {
		t.Fatalf("resume --from draft: %d drafter launches; want the node run again, once", n)
	}
	summary, err := os.ReadFile(filepath.Join(r.Dir, "summary.json"))
	if err != nil || !strings.Contains(string(summary), "Read the code.") {
		t.Fatalf("summary.json = %s (%v); want the drafter's new answer", summary, err)
	}

	// A completed run has no position to go back to.
	if e := p.prodcaptain(t, "resume", r.ID, "--from", "read-only/draft"); e.Error == nil || e.Error.Kind != app.KindRunCompleted {
		t.Fatalf("resume --from on a completed run = %+v; want it refused as completed", e.Error)
	}
}

// J5.4, P20: an edit node, a built-in, a node the run has not reached or has
// left, and an unknown one are refused, before anything changes or runs.
func TestResumeFromEditNodeRefused(t *testing.T) {
	t.Parallel()
	p := newProject(t, `"lifecycle": "inception", "context": {"docs": []},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]`)
	write(t, filepath.Join(p.stub, "work.sh"), "echo notes > notes.md\nprintf '%s' '"+handoffJSON("blocked", "Stuck.")+"' > \"$handoff\"\n", 0o600)
	r := p.start(t, "run-skill", "skill=research-codebase", "--wait")
	want(t, r, string(model.ParkBlocked), "edit/handoff", "the inputs are missing")
	launches, before := len(p.launches(t)), state(t, r)

	for from, says := range map[string]string{
		"edit/implement":           "only a read-only node can be re-run",
		"implement":                "only a read-only node can be re-run",
		"edit/claim":               "only a read-only node can be re-run",
		"edit/summary":             "has not reached edit/summary",
		"read-only/draft":          "has not reached read-only",
		"other-class/refuse-class": "has left other-class",
		"edit/nosuch":              `edit has no step "nosuch"`,
		"nosuch":                   `no step "nosuch"`,
	} {
		e := p.prodcaptain(t, "resume", r.ID, "--from", from)
		if e.Error == nil || e.Error.Kind != app.KindInvalidInput || !strings.Contains(e.Error.Message, says) {
			t.Errorf("resume --from %s = %+v; want an input error that says %q", from, e.Error, says)
		}
	}
	if len(p.launches(t)) != launches || state(t, r) != before {
		t.Fatal("a refused resume --from changed the run or launched an agent")
	}
	if info := p.ok(t, "status", r.ID).Result.Info; info.Status != string(model.ParkBlocked) {
		t.Errorf("after the refusals the run is %s; want it still blocked", info.Status)
	}
}

// A run that found no CLI for a provider its roles use records the one there is
// when it is resumed, as a preflight blocked on it asks (install-cli, then
// resume). A CLI it recorded already stays as it was.
func TestResumeRecordsAnInstalledCLI(t *testing.T) {
	t.Parallel()
	p, r := readOnlyRun(t)
	pins, err := profile.ReadPins(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	want := pins.CLIs["codex"]
	kept := profile.CLIPin{Path: pins.CLIs["claude"].Path, Version: "0.0.1", Source: "path_off_pin"}
	if want.Path == "" || kept.Path == "" {
		t.Fatalf("the run recorded %+v; want both CLIs", pins.CLIs)
	}
	pins.CLIs = map[string]profile.CLIPin{"claude": kept}
	data, err := json.Marshal(pins)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r.Dir, profile.PinsFile), string(data), 0o600)

	p.ok(t, "resume", r.ID, "--wait")
	after, err := profile.ReadPins(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if after.CLIs["codex"] != want || after.CLIs["claude"] != kept {
		t.Errorf("after the resume the run records %+v; want codex %+v added and claude %+v kept", after.CLIs, want, kept)
	}
}

// J5.3, P9: resume on another provider or model records each change in
// pins.json.changes[], with what it was, and a change of the reviewer or the
// challenger writes independence.json again. A provider change with no model
// leaves the model to the new provider. The changed role runs on its new pin.
// A change that can't be made is refused, and changes nothing.
func TestResumeOnOtherProviderRecorded(t *testing.T) {
	t.Parallel()
	p, r := readOnlyRun(t)
	independence := func() selection.Independence {
		t.Helper()
		var ind selection.Independence
		data, err := os.ReadFile(filepath.Join(r.Dir, selection.IndependenceFile))
		if err == nil {
			err = json.Unmarshal(data, &ind)
		}
		if err != nil {
			t.Fatal(err)
		}
		return ind
	}
	changes := func() []profile.PinChange {
		t.Helper()
		pins, err := profile.ReadPins(r.Dir)
		if err != nil {
			t.Fatal(err)
		}
		return pins.Changes
	}

	before := state(t, r)
	for _, refused := range [][]string{
		{"--role", "nobody", "--provider", "claude"},
		{"--role", "reviewer", "--provider", "copilot"},
		{"--provider", "claude"},
		{"--role", "reviewer"},
		// All or nothing: a valid pin change with a refused rewind.
		{"--role", "reviewer", "--provider", "claude", "--from", "read-only/handoff"},
	} {
		e := p.prodcaptain(t, append([]string{"resume", r.ID}, refused...)...)
		if e.Error == nil || e.Error.Kind != app.KindInvalidInput {
			t.Errorf("resume %v = %+v; want an input error", refused, e.Error)
		}
	}
	if c := changes(); len(c) != 0 || state(t, r) != before {
		t.Fatalf("refused resumes recorded %+v, or changed the state", c)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, selection.IndependenceFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused resume wrote %s (%v)", selection.IndependenceFile, err)
	}

	again := p.ok(t, "resume", r.ID, "--role", "reviewer", "--provider", "claude", "--wait").Result.Info
	want(t, again, string(model.ParkBlocked), "read-only/handoff", "")
	c := changes()
	if len(c) != 2 || c[0].Key != "roles.reviewer.provider" || c[0].From != "codex" || c[0].To != "claude" || c[0].At.IsZero() ||
		!strings.Contains(c[0].Reason, "--provider claude") || c[1].Key != "roles.reviewer.model" || c[1].From != "gpt-5.2-codex" || c[1].To != "" {
		t.Fatalf("changes = %+v; want the reviewer's provider codex -> claude, then its model left to claude", c)
	}
	if ind := independence(); ind.Status != selection.Reduced || ind.Reviewer.CLI != "claude" || ind.Reviewer.Model != nil || ind.Challenger.CLI != "claude" {
		t.Fatalf("independence = %+v; want it recomputed, with the reviewer on claude", ind)
	}
	p.ok(t, "resume", r.ID, "--role", "reviewer", "--model", "sonnet", "--wait")
	if ind := independence(); ind.Status != selection.Reduced || !strings.Contains(ind.Reason, "share the anthropic family") {
		t.Fatalf("independence = %+v; want it reduced, both on anthropic", ind)
	}
	p.ok(t, "resume", r.ID, "--role", "challenger", "--provider", "codex", "--model", "gpt-5.2-codex", "--wait")
	if ind := independence(); ind.Status != selection.Independent || ind.Challenger.CLI != "codex" {
		t.Fatalf("independence = %+v; want it independent once the challenger is on codex", ind)
	}

	// A retry of a resume whose pin change is recorded already, as after one
	// that failed once it had recorded it, writes independence.json again,
	// whether it is missing or stale.
	if err := os.Remove(filepath.Join(r.Dir, selection.IndependenceFile)); err != nil {
		t.Fatal(err)
	}
	p.ok(t, "resume", r.ID, "--role", "challenger", "--provider", "codex", "--model", "gpt-5.2-codex", "--wait")
	if ind := independence(); ind.Status != selection.Independent || ind.Challenger.CLI != "codex" || ind.Reviewer.CLI != "claude" {
		t.Fatalf("independence = %+v after a retry; want it written again from the pins", ind)
	}
	write(t, filepath.Join(r.Dir, selection.IndependenceFile), `{"v":1,"status":"reduced","reason":"stale"}`, 0o600)
	p.ok(t, "resume", r.ID, "--role", "reviewer", "--provider", "claude", "--wait")
	if ind := independence(); ind.Status != selection.Independent || ind.Reviewer.CLI != "claude" || ind.Challenger.CLI != "codex" {
		t.Fatalf("independence = %+v after a retry; want the stale one replaced from the pins", ind)
	}
	if c := changes(); len(c) != 5 {
		t.Fatalf("the retries recorded changes: %+v; want the five there were", c)
	}
	// So does a plain resume after such a failure: the driver writes it again
	// from the pins before any step reads it.
	write(t, filepath.Join(r.Dir, selection.IndependenceFile), `{"v":1,"status":"reduced","reason":"stale"}`, 0o600)
	p.ok(t, "resume", r.ID, "--wait")
	if ind := independence(); ind.Status != selection.Independent || ind.Reviewer.CLI != "claude" || ind.Challenger.CLI != "codex" {
		t.Fatalf("independence = %+v after a plain resume; want the stale one replaced from the pins", ind)
	}

	// --role alone runs the incomplete agent step as that role, on its pins:
	// the drafter's node, run again, as the reviewer, now on claude with
	// sonnet. A role of the other permission class is refused, and nothing
	// changes; so is a step that is not an agent step (above).
	before = state(t, r)
	if e := p.prodcaptain(t, "resume", r.ID, "--from", "read-only/draft", "--role", "implementer"); e.Error == nil ||
		e.Error.Kind != app.KindInvalidInput || !strings.Contains(e.Error.Message, "read-only") {
		t.Fatalf("resume --role implementer on a read-only step = %+v; want an input error naming its class", e.Error)
	}
	if c := changes(); len(c) != 5 || state(t, r) != before {
		t.Fatalf("a refused --role recorded %+v, or changed the state", c)
	}
	// A run between two steps, at the draft it completed, resumes at the step
	// after it: --role there is refused, and nothing changes. The run then
	// resumes as the refusal says.
	original := state(t, r)
	between, _, err := runner.Rewind(filepath.Join(r.Dir, runs.StateFile), "read-only/draft")
	if err != nil {
		t.Fatal(err)
	}
	deepest := between.CurrentStep.Nested
	for deepest.Child != nil {
		deepest = deepest.Child
	}
	deepest.StepID, deepest.Completed = "draft", true
	if err := stateio.WriteState(&between, r.Dir); err != nil {
		t.Fatal(err)
	}
	before = state(t, r)
	if e := p.prodcaptain(t, "resume", r.ID, "--role", "reviewer"); e.Error == nil || e.Error.Kind != app.KindInvalidInput ||
		!strings.Contains(e.Error.Message, "has completed read-only/draft") {
		t.Fatalf("resume --role at a completed step = %+v; want an input error naming it", e.Error)
	}
	if c := changes(); len(c) != 5 || state(t, r) != before {
		t.Fatalf("a refused --role recorded %+v, or changed the state", c)
	}
	write(t, filepath.Join(r.Dir, runs.StateFile), original, 0o600)

	// A resume of the draft as the reviewer that crashed between its writes:
	// resume.json records the step's role and the position moved back to the
	// draft, and only the pin change was made. The next resume finishes it,
	// records nothing twice, and moves the run back. Its billing check
	// refuses the reviewer's launch, so the role stays pending, and the
	// resume after it runs the draft as the reviewer.
	rewound, _, err := runner.Rewind(filepath.Join(r.Dir, runs.StateFile), "read-only/draft")
	if err != nil {
		t.Fatal(err)
	}
	roleChange := profile.PinChange{At: time.Now().UTC().Truncate(time.Second), Key: profile.StepRoleKey("read-only/draft"), From: "drafter", To: "reviewer",
		Reason: "prodcaptain resume --role reviewer: read-only/draft runs as reviewer"}
	if err := profile.AppendPinChanges(r.Dir, []profile.PinChange{roleChange}); err != nil {
		t.Fatal(err)
	}
	pending, _ := json.Marshal(map[string]any{"changes": []profile.PinChange{roleChange}, "position": rewound.CurrentStep})
	write(t, filepath.Join(r.Dir, runs.ResumeFile), string(pending), 0o600)
	write(t, filepath.Join(p.stub, "signed-out"), "", 0o600)
	p.prodcaptain(t, "resume", r.ID, "--wait")
	if _, err := os.Stat(filepath.Join(r.Dir, runs.ResumeFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s after a resume: %v; want it finished and removed", runs.ResumeFile, err)
	}
	if c := changes(); len(c) != 6 || len(p.readOnlyLaunches(t)) != 1 {
		t.Fatalf("after a refused launch: changes %+v, read-only launches %d; want the role recorded once, and no launch", c, len(p.readOnlyLaunches(t)))
	}
	if err := os.Remove(filepath.Join(p.stub, "signed-out")); err != nil {
		t.Fatal(err)
	}
	asReviewer := p.ok(t, "resume", r.ID, "--wait").Result.Info
	want(t, asReviewer, string(model.ParkBlocked), "read-only/handoff", "the inputs are missing")
	if ro := p.readOnlyLaunches(t); len(ro) != 2 || !strings.HasPrefix(ro[1], "launch claude\n") || !strings.Contains(ro[1], "--model\nsonnet\n") {
		t.Fatalf("read-only launches %q; want the second one the reviewer's: claude with --model sonnet", ro)
	}
	c = changes()
	if last := c[len(c)-1]; len(c) != 6 || last.Key != profile.StepRoleKey("read-only/draft") || last.From != "drafter" || last.To != "reviewer" ||
		last.At.IsZero() || !strings.Contains(last.Reason, "--role reviewer") {
		t.Fatalf("changes = %+v; want the draft step's role drafter -> reviewer recorded last", c)
	}

	// The role a step runs as gets its new pin: the drafter, run again.
	write(t, filepath.Join(p.stub, "answer"), handoffJSON("done", "Read the code."), 0o600)
	done := p.ok(t, "resume", r.ID, "--from", "read-only/draft", "--role", "drafter", "--model", "haiku", "--wait").Result.Info
	want(t, done, runs.Completed, "", "")
	launches := p.readOnlyLaunches(t)
	if len(launches) != 3 || !strings.Contains(launches[2], "--model\nhaiku\n") || strings.Contains(launches[0]+launches[1], "haiku") {
		t.Errorf("read-only launches %q; want the third one, the drafter's, with --model haiku", launches)
	}
	pins := p.ok(t, "status", r.ID).Result.Pins
	effective := pins.Effective()
	if len(pins.Changes) != 7 || pins.Roles["reviewer"].Provider != "codex" || effective.Roles["drafter"].Model != "haiku" ||
		effective.Roles["reviewer"] != (config.RolePin{Provider: "claude", Model: "sonnet"}) {
		t.Errorf("status pins = %+v; want the first pins kept, and the seven changes", pins)
	}

	// P9: every launch, the reviewer's on claude after its move included,
	// came right after the billing check on its provider.
	p.wantBillingChecked(t)
}

// J5.3, P9: develop-issue fails at the checks' repair, which continues the
// implementer's Claude session, and resumes with the implementer moved to
// Codex. The repair starts a new Codex session instead of giving Codex the
// Claude session, fixes the check, and the run completes. Every launch came
// right after the billing check on its provider.
func TestResumeRepairOnOtherProvider(t *testing.T) {
	t.Parallel()
	p := newProject(t, `"lifecycle": "active", "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}]`)
	// Claude implements without fixing a.txt, and its repair crashes.
	write(t, filepath.Join(p.stub, "work.sh"), "if printf '%s\\n' \"$args\" | grep -qx -- --resume; then exit 1; fi\n"+
		"printf '%s' '"+handoffJSON("done", "Wrote a.txt.")+"' > \"$handoff\"\n", 0o600)
	// Codex repairs: it fixes a.txt and writes the handoff again where the
	// repair prompt says.
	write(t, filepath.Join(p.stub, "codex-work.sh"), "echo fixed > a.txt\n"+
		"handoff=$(printf '%s\\n' \"$args\" | sed -n 's/^Then write your handoff again at \\(.*\\), as the first prompt asked.*/\\1/p')\n"+
		"mkdir -p \"$(dirname \"$handoff\")\"\nprintf '%s' '"+handoffJSON("done", "Made a.txt say fixed.")+"' > \"$handoff\"\n", 0o600)
	write(t, filepath.Join(p.stub, "answer"), `{"decisions":[]}`, 0o600)
	p.github(t, "[]", "[]")

	failed := p.start(t, "develop-issue", "issue=7", "--wait")
	want(t, failed, runs.Failed, "checks/repair", "")
	// The criteria check before the implementation (#68) is a Claude
	// launch too, the drafter's: these are the others.
	others := func() []string {
		var out []string
		for _, l := range p.agentLaunches(t, "claude") {
			if !strings.Contains(l, "Skill: criteria-commands") {
				out = append(out, l)
			}
		}
		return out
	}
	claude := others()
	if len(claude) != 2 || !strings.Contains(claude[1], "--resume\n") {
		t.Fatalf("claude launches %q; want the implementer, then its repair resuming its session", claude)
	}
	_, after, _ := strings.Cut(claude[0], "--session-id\n")
	session, _, _ := strings.Cut(after, "\n")
	if session == "" || !strings.Contains(claude[1], "--resume\n"+session+"\n") {
		t.Fatalf("the repair %q does not resume the implementer's session %s", claude[1], session)
	}

	done := p.ok(t, "resume", failed.ID, "--role", "implementer", "--provider", "codex", "--wait").Result.Info
	want(t, done, runs.Completed, "", "")
	var repair string
	for _, l := range p.agentLaunches(t, "codex") {
		if strings.Contains(l, "Then write your handoff again at ") {
			repair = l
		}
	}
	if repair == "" || strings.Contains(repair, "\nresume\n") || strings.Contains(repair, session) {
		t.Fatalf("the codex repair launch %q; want one that starts a new session, not Claude's %s", repair, session)
	}
	if n := len(others()); n != 3 {
		t.Errorf("%d claude launches besides the criteria check; want the two before the resume and the challenger's", n)
	}
	pins, err := profile.ReadPins(failed.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if c := pins.Changes; len(c) != 1 || c[0].Key != "roles.implementer.provider" || c[0].From != "claude" || c[0].To != "codex" {
		t.Errorf("changes = %+v; want the implementer moved from claude to codex", c)
	}
	p.wantBillingChecked(t)
}

// The profile's timeouts.agent_s limits an agent step, and a resume takes the
// value the profile has then: the run whose agent ran out of time completes
// once the limit is raised, on the files the first agent left.
func TestAgentTimeoutFromProfile(t *testing.T) {
	t.Parallel()
	const fields = `"lifecycle": "inception", "context": {"docs": []},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}], "timeouts": {"agent_s": 2}`
	p := newProject(t, fields)
	// The first agent edits, then works on past its limit. The next one ends
	// after more than that limit.
	write(t, filepath.Join(p.stub, "work.sh"), "if [ ! -e notes.md ]; then echo notes > notes.md; sleep 60; fi\nsleep 3\n"+
		"printf '%s' '"+handoffJSON("done", "Wrote notes.md.")+"' > \"$handoff\"\n", 0o600)

	failed := p.start(t, "run-skill", "skill=research-codebase", "--wait")
	want(t, failed, runs.Failed, "", "timed out after 2s")

	file := filepath.Join(p.home, "projects", "demo.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, strings.Replace(string(data), `"agent_s": 2`, `"agent_s": 60`, 1), 0o600)
	done := p.ok(t, "resume", failed.ID, "--wait").Result.Info
	want(t, done, runs.Completed, "", "")
	if notes, err := os.ReadFile(filepath.Join(p.worktree, "notes.md")); err != nil || string(notes) != "notes\n" {
		t.Errorf("notes.md = %q, %v; want the first agent's file kept", notes, err)
	}
}

// J5.5: the run folder of an edit run is lost while its agent edits. Its
// claim records its driver and the agent's process group, so abandon by the
// run's ID refuses to release the claim while they run, naming them. Once
// they have ended, as the refusal says, abandon releases it.
func TestAbandonLostRunWaitsForItsProcesses(t *testing.T) {
	t.Parallel()
	p := newProject(t, `"lifecycle": "inception", "context": {"docs": []},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]`)
	// The implementer edits, then works on, for at most a minute.
	write(t, filepath.Join(p.stub, "work.sh"), "echo notes > notes.md\ntouch \"$stub/editing\"\n"+
		"i=0\nwhile [ ! -e \"$stub/done\" ] && [ $i -lt 600 ]; do sleep 0.1; i=$((i+1)); done\n", 0o600)
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(p.stub, "done"), nil, 0o600) })
	r := p.start(t, "run-skill", "skill=research-codebase")
	gitDir, err := claim.GitDir(p.worktree)
	if err != nil {
		t.Fatal(err)
	}
	var owner claim.Owner
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		_, editing := os.Stat(filepath.Join(p.stub, "editing"))
		if owner, err = claim.Holder(gitDir); editing == nil && err == nil && len(owner.Processes) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(r.Dir, runs.DriverLog))
			t.Fatalf("the agent is not editing with its processes in the claim: %+v (%v)\ndriver.log:\n%s", owner, err, log)
		}
	}
	if owner.RunID != r.ID {
		t.Fatalf("the claim is %+v; want run %s's", owner, r.ID)
	}
	if err := os.RemoveAll(r.Dir); err != nil {
		t.Fatal(err)
	}

	e := p.prodcaptain(t, "abandon", r.ID)
	if e.Error == nil || e.Error.Kind != app.KindRunActive || !strings.Contains(e.Error.Next, "prodcaptain abandon "+r.ID) {
		t.Fatalf("abandon while the run's processes run = %+v; want %s, then abandon again", e.Error, app.KindRunActive)
	}
	for _, proc := range owner.Processes {
		if !strings.Contains(e.Error.Message, strconv.Itoa(proc.PID)) {
			t.Errorf("the refusal %q does not name PID %d", e.Error.Message, proc.PID)
		}
	}
	if held, err := claim.Holder(gitDir); err != nil || held.RunID != r.ID {
		t.Fatalf("after the refusal the claim is %+v (%v); want it still the run's", held, err)
	}

	// As the refusal says: end them, then abandon again.
	for _, proc := range owner.Processes {
		_ = syscall.Kill(proc.PID, syscall.SIGKILL)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		e = p.prodcaptain(t, "abandon", r.ID)
		if e.Error == nil {
			break
		}
		if e.Error.Kind != app.KindRunActive || time.Now().After(deadline) {
			t.Fatalf("abandon once the processes were ended = %+v; want the claim released", e.Error)
		}
	}
	if !e.Result.ClaimReleased || e.Result.Status != runs.Abandoned {
		t.Fatalf("abandon = %+v; want it abandoned with its claim released", e.Result)
	}
	if _, err := claim.Holder(gitDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the claim is still there (%v)", err)
	}
}

// J5.5: a run whose folder was lost while it held the worktree claim is
// abandoned by its ID from its checkout, which releases the claim, so a new
// run takes the worktree. An ID that names neither a run nor the claim is not
// found, and leaves the claim.
func TestAbandonLostRunReleasesItsClaim(t *testing.T) {
	t.Parallel()
	p := newProject(t, `"lifecycle": "inception", "context": {"docs": []},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]`)
	gitDir, err := claim.GitDir(p.worktree)
	if err != nil {
		t.Fatal(err)
	}
	const lost = "20261219-120000-abcdef"
	if err := claim.Take(gitDir, lost); err != nil {
		t.Fatal(err)
	}
	if e := p.prodcaptain(t, "abandon", "20261219-120000-000000"); e.Error == nil || e.Error.Kind != app.KindRunNotFound {
		t.Fatalf("abandon of an unknown run = %+v; want %s", e.Error, app.KindRunNotFound)
	}
	if owner, err := claim.Holder(gitDir); err != nil || owner.RunID != lost {
		t.Fatalf("the claim is %+v (%v); want it still the lost run's", owner, err)
	}
	// git failing is not a checkout that is not there: the claim stays, and
	// the refusal says to make git work, then abandon again (below).
	noGit := *p
	noGit.env = append(slices.Clone(p.env), "PATH="+t.TempDir()) // the last one wins
	if e := noGit.prodcaptain(t, "abandon", lost); e.Error == nil || e.Error.Kind != app.KindControlError || !strings.Contains(e.Error.Next, "prodcaptain abandon "+lost) {
		t.Fatalf("abandon of the lost run without git = %+v; want %s, naming abandon as the next step", e.Error, app.KindControlError)
	}
	if owner, err := claim.Holder(gitDir); err != nil || owner.RunID != lost {
		t.Fatalf("the claim is %+v (%v); want it still the lost run's", owner, err)
	}

	if e := p.ok(t, "abandon", lost); !e.Result.ClaimReleased || e.Result.ID != lost || e.Result.Status != runs.Abandoned {
		t.Fatalf("abandon of the lost run = %+v; want it abandoned with its claim released", e.Result)
	}
	if _, err := claim.Holder(gitDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the claim is still there (%v)", err)
	}
	write(t, filepath.Join(p.stub, "work.sh"), "printf '%s' '"+handoffJSON("done", "Done.")+"' > \"$handoff\"\n", 0o600)
	want(t, p.start(t, "run-skill", "skill=research-codebase", "--wait"), runs.Completed, "", "")
}

const issueJSON = `{"number":7,"title":"Add a thing","body":"Make a.txt say fixed.","url":"https://github.com/o/r/issues/7","labels":[]}`

// github makes a new gh stub for the project's next run: the pull requests
// gh pr list gives and the comments of #12, as JSON lists. With none open, it
// creates #12; with no comment, it posts comment 101; it edits 101.
func (p *project) github(t *testing.T, prs, comments string) *ghtest.Stub {
	t.Helper()
	gh := ghtest.New(t)
	view, _ := json.Marshal(map[string]string{"url": p.remote, "sshUrl": "git@example.invalid:o/r.git"})
	for _, rule := range []struct{ prefix, stdout string }{
		{"--version", "gh version 2.107.0 (2026-12-01)\n"},
		{"auth status", "  - Token scopes: 'project', 'repo'\n"},
		{"repo view o/r --json url,sshUrl", string(view)},
		{"issue view 7 --repo o/r --json", issueJSON},
		{"pr list --repo o/r", prs},
		{"pr create --repo o/r", "https://github.com/o/r/pull/12\n"},
	} {
		gh.On(t, rule.prefix, ghtest.Reply{Stdout: rule.stdout})
	}
	gh.On(t, "api --include --paginate repos/o/r/issues/12/comments", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: comments})
	gh.On(t, "api --include --method POST repos/o/r/issues/12/comments",
		ghtest.Reply{Header: ghtest.Head("201 Created"), Stdout: `{"id":101,"html_url":"https://github.com/o/r/pull/12#issuecomment-101"}`})
	gh.On(t, "api --include --method PATCH repos/o/r/issues/comments/101",
		ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `{"id":101,"html_url":"https://github.com/o/r/pull/12#issuecomment-101"}`})
	p.env = append(p.env, ghx.EnvGH+"="+gh.Path) // the last one wins
	return gh
}

// calls are the stub's calls whose arguments begin with prefix.
func calls(t *testing.T, gh *ghtest.Stub, prefix string) []ghtest.Call {
	t.Helper()
	var out []ghtest.Call
	for _, c := range gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), prefix) {
			out = append(out, c)
		}
	}
	return out
}

// J5.5, P19: the run folder of a delivered issue is lost, and develop-issue
// runs again. The new run reuses the branch and the pull request, takes the
// commit the lost run left, pushes nothing, and makes the lost run's
// readiness comment its own instead of posting a second one.
func TestLostRunFolderReusesBranchAndPR(t *testing.T) {
	t.Parallel()
	p := newProject(t, `"lifecycle": "active", "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}]`)
	gittest.Git(t, p.remote, "config", "core.logAllRefUpdates", "always")
	write(t, filepath.Join(p.stub, "work.sh"), "echo fixed > a.txt\nprintf '%s' '"+handoffJSON("done", "Made a.txt say fixed.")+"' > \"$handoff\"\n", 0o600)
	write(t, filepath.Join(p.stub, "answer"), `{"decisions":[]}`, 0o600)

	first := p.github(t, "[]", "[]")
	lost := p.start(t, "develop-issue", "issue=7", "--wait")
	want(t, lost, runs.Completed, "", "")
	delivered, err := deliver.ReadLedger(lost.Dir)
	if err != nil {
		t.Fatal(err)
	}
	created, posted := calls(t, first, "pr create"), calls(t, first, "api --include --method POST")
	if len(created) != 1 || len(posted) != 1 || len(delivered.Commits) != 1 || delivered.PR == nil || delivered.PR.Number != 12 {
		t.Fatalf("the first run: %d pull requests, %d comments, ledger %+v; want one commit, PR #12 and its readiness comment", len(created), len(posted), delivered)
	}
	var comment struct{ Body string }
	if err := json.Unmarshal([]byte(posted[0].Stdin), &comment); err != nil || !strings.HasPrefix(comment.Body, "<!-- factory:"+lost.ID+":ready-comment:1 -->") {
		t.Fatalf("the readiness comment %q (%v); want the lost run's marker", posted[0].Stdin, err)
	}
	if err := os.RemoveAll(lost.Dir); err != nil {
		t.Fatal(err)
	}

	open, _ := json.Marshal([]map[string]any{{"number": 12, "url": "https://github.com/o/r/pull/12", "state": "OPEN",
		"baseRefName": "main", "isCrossRepository": false, "body": created[0].Stdin}})
	onPR, _ := json.Marshal([]map[string]any{{"id": 101, "html_url": "https://github.com/o/r/pull/12#issuecomment-101", "body": comment.Body}})
	second := p.github(t, string(open), string(onPR))
	again := p.start(t, "develop-issue", "issue=7", "--wait")
	want(t, again, runs.Completed, "", "")
	if again.ID == lost.ID {
		t.Fatalf("the run again has the lost run's ID %s", lost.ID)
	}

	l, err := deliver.ReadLedger(again.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if l.Branch != delivered.Branch || l.PR == nil || l.PR.Number != 12 || len(l.Commits) != 1 || l.Commits[0].SHA != delivered.Commits[0].SHA {
		t.Errorf("ledger %+v; want branch %s, PR #12 and the lost run's commit %s", l, delivered.Branch, delivered.Commits[0].SHA)
	}
	if n := p.git(t, "rev-list", "--count", "origin/main..HEAD"); n != "1" {
		t.Errorf("%s commits on the branch; want the lost run's one", n)
	}
	if pushes := strings.Fields(gittest.Git(t, p.remote, "reflog", "show", "--format=%H", "refs/heads/"+delivered.Branch)); len(pushes) != 1 {
		t.Errorf("origin's %s was updated %d times; want the one push", delivered.Branch, len(pushes))
	}
	if n, m := len(calls(t, second, "pr create")), len(calls(t, second, "api --include --method POST")); n != 0 || m != 0 {
		t.Errorf("the run again created %d pull requests and posted %d comments; want none", n, m)
	}
	edited := calls(t, second, "api --include --method PATCH repos/o/r/issues/comments/101")
	var readiness struct{ Body string }
	if len(edited) == 1 {
		if err := json.Unmarshal([]byte(edited[0].Stdin), &readiness); err != nil {
			t.Fatal(err)
		}
	}
	if len(edited) != 1 || !strings.HasPrefix(readiness.Body, "<!-- factory:"+again.ID+":ready-comment:1 -->") {
		t.Errorf("edits of comment 101: %+v; want one, to the new run's readiness comment", edited)
	}
}
