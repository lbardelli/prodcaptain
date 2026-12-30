package factory_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// newOnboarding is a delivery project whose origin is github.com/o/r, with
// main as its default branch, as profile.init and profile.verify read it.
// Its git wrapper fetches from the bare repository in its place, as the
// network is not the test's: only a fetch gets the URL rewrite, so every
// other git command sees origin's own URL.
func newOnboarding(t *testing.T) delivery {
	t.Helper()
	d := newDelivery(t)
	bin := filepath.Dir(d.envValue(ghx.EnvGH))
	if err := os.Rename(filepath.Join(bin, "git"), filepath.Join(bin, "git-recorded")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(bin, "git"), `#!/bin/sh
for a in "$@"; do
  if [ "$a" = fetch ]; then exec `+quote(filepath.Join(bin, "git-recorded"))+` -c `+quote("url."+d.remote+".insteadOf=https://github.com/o/r.git")+` "$@"; fi
done
exec `+quote(filepath.Join(bin, "git-recorded"))+` "$@"
`, 0o755)
	// gh pr view answers deliver.pr@2's read-back as GitHub does: a save's
	// pull request shows origin's branch, against main as origin has it.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(bin, "gh"), filepath.Join(bin, "gh-recorded")); err != nil {
		t.Fatal(err)
	}
	origin := quote(realGit) + " --git-dir=" + quote(d.remote)
	write(t, filepath.Join(bin, "gh"), `#!/bin/sh
if [ "$1 $2" = "pr view" ]; then
  case "$*" in
  *baseRefOid*)
    `+quote(filepath.Join(bin, "gh-recorded"))+` "$@" > /dev/null
    branch=$(`+origin+` for-each-ref --count=1 --format='%(refname)' 'refs/heads/docs/contracts-*')
    printf '{"headRefOid": "%s", "baseRefName": "main", "baseRefOid": "%s", "isCrossRepository": false}\n' \
      "$(`+origin+` rev-parse "$branch")" "$(`+origin+` rev-parse refs/heads/main)"
    exit 0 ;;
  esac
fi
exec `+quote(filepath.Join(bin, "gh-recorded"))+` "$@"
`, 0o755)
	d.git(t, "remote", "set-url", "origin", "https://github.com/o/r.git")
	d.git(t, "remote", "set-head", "origin", "main")
	// The repository lacks the release label, which publish.structure
	// creates (#184), and has the milestone a reassessed profile names.
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	d.gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"release"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Stage 1"}]`))
	d.gh.On(t, "label create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/labels/release\n"})
	return d
}

// onlyStructure fails t unless the run r's one git or GitHub write is
// publish.structure's creation of the missing release label (J1b.7, #184).
func (d delivery) onlyStructure(t *testing.T, r result) {
	t.Helper()
	writes, _ := d.writes(t, r)
	if len(writes) != 1 || !strings.HasPrefix(writes[0], "publish.structure: gh label create --repo o/r") || !strings.HasSuffix(writes[0], "-- release") {
		t.Errorf("onboarding wrote to git or GitHub:\n%s\nwant only publish.structure's release label", strings.Join(writes, "\n"))
	}
}

// The onboard-project skill's two steps: the assessment, which names the
// repository and the base commit, writes the checks it found ($stub/
// candidates.json, else none; #198), and, when its arguments ask for the
// contract setup, records the operator's choice to create them (#182); and
// the hand-off, here issue 9 with one stale document and one contract
// change.
const onboardStub = `case "$args" in
*"Arguments: assess:"*)
  out=$(printf '%s\n' "$args" | sed -n 's/.*Write the assessment to \([^,]*\), the checks you found to .*/\1/p' | head -1)
  printf '# Onboarding assessment — demo\n\nRepository: o/r\nBase: main @ %s\n' "$(git rev-parse HEAD)" > "$out"
  checks=$(printf '%s\n' "$args" | sed -n 's/.*the checks you found to \([^,]*\), and no other file.*/\1/p' | head -1)
  if [ -f "$stub/candidates.json" ]; then cp "$stub/candidates.json" "$checks"; else printf '%s' '{"v": 1, "candidates": []}' > "$checks"; fi
  setup=$(printf '%s\n' "$args" | sed -n 's/.*and write it to \([^ ]*\) as Factory Mode.s contract setup says.*/\1/p' | head -1)
  if [ -n "$setup" ]; then printf '%s' '{"choice":"create"}' > "$setup"; fi ;;
*"Arguments: handoff:"*)
  out=$(printf '%s\n' "$args" | sed -n 's/.*write the hand-off to \([^,]*\), and no other file.*/\1/p' | head -1)
  printf '%s' '{"choice":{"kind":"issue","issue":9},"stale_documents":[{"path":"README.md","reason":"old install steps"}],"contract_changes":[{"summary":"Approve the technology set","technology_set":true}]}' > "$out" ;;
esac
`

// handoffFromPrompt is an agent that knows the handoff only from its prompt
// (#175), as on a project that isn't ProdCaptain: it writes the done example the
// prompt shows, then checks it with the command the prompt gives, and records
// that command's exit status in $stub/handoff-checks.
const handoffFromPrompt = `printf '%s\n' "$args" | awk '/^A minimal valid done handoff:$/ {f=1; next} f && /^` + "```" + `json$/ {g=1; next} g && /^` + "```" + `$/ {exit} g' > "$handoff"
check=$(printf '%s\n' "$args" | sed -n 's/^Before you end, check the handoff with exactly .\(.*\). from$/\1/p' | head -1)
if [ -z "$check" ]; then echo none >> "$stub/handoff-checks"; else eval "$check" >> "$stub/handoff-check.log" 2>&1; echo $? >> "$stub/handoff-checks"; fi
`

// onboardingPhases makes the agents of an onboarding do their work: the
// research headless, then the interactive steps. Each writes the handoff its
// prompt shows, with no schemas/ folder in the worktree.
func (d delivery) onboardingPhases(t *testing.T) {
	t.Helper()
	d.phase(t, "implement", writeTo("Write the research document to", "# Research: the existing CLI")+handoffFromPrompt)
	d.phase(t, "onboard-project", onboardStub+handoffFromPrompt)
	d.phase(t, "security-baseline", writeTo("write the report to", "# Security baseline\n\nscanned_sha: base")+handoffFromPrompt)
	d.phase(t, "project-intake", writeTo("to", "# Brief: the existing CLI")+handoffFromPrompt)
	d.phase(t, "contract-doc-update", `out=$(printf '%s\n' "$args" | sed -n 's/.*Write the summary of what changed and why to \([^ ]*\)\.$/\1/p' | head -1)
mkdir -p docs/adr "$(dirname "$out")"
echo '# Architecture: the existing CLI' > docs/architecture.md
echo '# ADR-001: one CLI' > docs/adr/ADR-001-one-cli.md
echo '# Contract changes: drafted' > "$out"
`+handoffFromPrompt)
	d.designer(t, `{"question": "Who uses the product?", "suggestions": ["Operator: runs the tool"], "draft": null, "uncovered": []}`)
	d.citing(t)
}

// citing makes issue 9 cite paths, each at its current revision, in its
// Contract refs section, as contract.check reads it. The first call wins:
// call it before onboardingPhases to cite something.
func (d delivery) citing(t *testing.T, paths ...string) {
	t.Helper()
	body := "Export the list as CSV.\n"
	if len(paths) > 0 {
		body += "\n## Contract refs\n"
		for _, p := range paths {
			data, err := os.ReadFile(filepath.Join(d.worktree, p))
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(data)
			body += "- adr_dir `" + p + "` sha256:" + hex.EncodeToString(sum[:]) + "\n"
		}
	}
	issue, _ := json.Marshal(map[string]any{"number": 9, "title": "Export as CSV", "state": "OPEN", "body": body, "url": "https://github.com/o/r/issues/9", "labels": []any{}})
	d.gh.On(t, "issue view 9 --repo o/r", ghtest.Reply{Stdout: string(issue)})
}

// approvals are the project's recorded approvals of the contracts gate.
func (d delivery) approvals(t *testing.T) []string {
	t.Helper()
	records, err := filepath.Glob(filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "approvals", "demo", "*.contracts.json"))
	if err != nil {
		t.Fatal(err)
	}
	return records
}

// gateDocs are the paths the contracts gate run r waits at lists, and its
// manifest's sha256.
func gateDocs(t *testing.T, r result) ([]string, string) {
	t.Helper()
	data, _ := json.Marshal(r.Park.Data)
	var park struct {
		ManifestSHA256 string `json:"manifest_sha256"`
		Docs           []struct {
			Path string `json:"path"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(data, &park); err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, doc := range park.Docs {
		listed = append(listed, doc.Path)
	}
	return listed, park.ManifestSHA256
}

// handoffsFromPrompts checks that n agents wrote their handoff from their
// prompt alone, each checked with the prompt's command, which passed, and
// that every one passed the run's own check, on a worktree with no schemas/.
func (d delivery) handoffsFromPrompts(t *testing.T, n int) {
	t.Helper()
	if got, want := d.recorded(t, "handoff-checks"), strings.Repeat("0\n", n); got != want {
		log, _ := os.ReadFile(filepath.Join(d.stub, "handoff-check.log"))
		t.Errorf("the agents' handoff checks exited %q; want %q\n%s", got, want, log)
	}
	if _, err := os.Stat(filepath.Join(d.worktree, "schemas")); !os.IsNotExist(err) {
		t.Errorf("the worktree has a schemas/ folder: %v", err)
	}
}

// confirmChecks answers the checks form run r waits at with the checks given,
// as the extension's Confirm sends them (#198), and returns the run after.
// On a project's first run, the permissions come first (J1.8): they are
// given as none, unless the test gave them already.
func (d delivery) confirmChecks(t *testing.T, r result, checks string) result {
	t.Helper()
	if r.Park != nil && strings.Contains(r.Park.Reason, "the project's permissions wait for you") {
		r = d.givePermissions(t, r, `[]`)
	}
	want(t, r, string(model.ParkForm), "checks", "the project's checks wait for you", `"action": "confirm"`)
	d.prodcaptain(t, "answer", r.ID, "--wait", "--json", "--", `{"action": "confirm", "checks": `+checks+`}`)
	return d.result(t, "status", r.ID)
}

// givePermissions answers the permissions form run r waits at with the
// permissions given, as the extension's Give sends them (#332), and returns
// the run after.
func (d delivery) givePermissions(t *testing.T, r result, allowed string) result {
	t.Helper()
	want(t, r, string(model.ParkForm), "checks", "the project's permissions wait for you", `"action": "allow"`)
	d.prodcaptain(t, "answer", r.ID, "--wait", "--json", "--", `{"action": "allow", "allowed": `+allowed+`}`)
	return d.result(t, "status", r.ID)
}

// nextActions are the next actions run r ended with, each as
// "<workflow> <values>".
func nextActions(t *testing.T, r result) []string {
	t.Helper()
	n, ok, err := onboarding.ReadNext(r.Dir)
	if err != nil || !ok {
		t.Fatalf("the run recorded no next actions: %v", err)
	}
	var out []string
	for _, a := range n.Actions {
		values, _ := json.Marshal(a.Values)
		out = append(out, a.Workflow+" "+string(values))
	}
	return out
}

// J1b, D4, P6: onboarding end to end, from a checkout of an existing
// project with no profile to a verified, active profile, approved contract
// documents and a hand-off to one issue. The operator works through each
// interactive step with resume --attach, answers the journey builder and
// approves the contracts gate once, which lists the journeys too. Nothing is
// written to git or GitHub, and the evidence stays in the folder git ignores.
func TestOnboarding(t *testing.T) {
	t.Parallel()
	d := newOnboarding(t)
	if err := os.Remove(filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json")); err != nil {
		t.Fatal(err)
	}
	home := d.envValue("PRODCAPTAIN_HOME")
	write(t, filepath.Join(home, "config.json"), `{"roles": {"reviewer": {"cli": "claude"}}}`, 0o600)
	// An ADR the project already had, which no draft changes, and which the
	// chosen issue cites (J1b.6, J1b.8).
	write(t, filepath.Join(d.worktree, "docs/adr/ADR-000-old.md"), "# ADR-000: an old decision\n", 0o644)
	d.git(t, "add", "docs")
	d.git(t, "commit", "-q", "-m", "an old ADR")
	d.git(t, "push", "-q", d.remote, "main")
	base := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	d.citing(t, "docs/adr/ADR-000-old.md")
	d.onboardingPhases(t)
	// The assessment found the project's test and a lint (#198).
	write(t, filepath.Join(d.stub, "candidates.json"), `{"v": 1, "candidates": [
  {"id": "says-fixed", "command": "grep -q fixed a.txt", "timeout_s": 60, "required": true, "network": false, "source": "README.md:3"},
  {"id": "lint", "command": "make lint", "timeout_s": 120, "required": false, "network": false, "source": "Makefile:7"}]}`, 0o600)

	r := d.result(t, "run", "onboard-project", "id=demo", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, string(model.ParkTerminal), "assess", "is interactive", "--attach")
	p, err := profile.Load(home, "demo")
	if err != nil {
		t.Fatalf("profile.init wrote no profile demo: %v", err)
	}
	if pr, _ := p.Project(); pr.Lifecycle != profile.LifecycleInception {
		t.Errorf("the new profile is %s; want inception (J1b.2)", pr.Lifecycle)
	}
	folder := filepath.Join(d.worktree, ".prodcaptain", "runs", filepath.Base(r.Dir), onboarding.Dir)
	for _, f := range []string{"research.md", "github.md", "scan.txt"} {
		if _, err := os.Stat(filepath.Join(folder, f)); err != nil {
			t.Errorf("the run's evidence lacks %s: %v", f, err)
		}
	}
	r = d.attach(t, r)
	// The project's first run asks its permissions before its checks (J1.8,
	// #332): none is allowed before the answer, an unknown one is refused,
	// and the run keeps waiting. Those given are in the profile, and each is
	// tried in the run: downloads, with nothing to download yet, and a
	// person as iOS's evidence both work.
	if c, _ := profile.Load(home, "demo"); c == nil {
		t.Fatal("no profile demo")
	} else if perm, _ := c.Permissions(); perm.Granted() != nil {
		t.Fatalf("the profile allows %v before the operator gave anything", perm.Granted())
	}
	bad, err := d.prodcaptainErr(t, "answer", r.ID, "--json", "--", `{"action": "allow", "allowed": ["cloud"]}`)
	if err == nil || !strings.Contains(bad, "unknown permission") || !strings.Contains(bad, "the run keeps waiting for the permissions") {
		t.Errorf("an unknown permission: %s (%v); want it refused, the run still waiting", bad, err)
	}
	r = d.givePermissions(t, r, `["ios.person", "downloads"]`)
	if c, _ := profile.Load(home, "demo"); c == nil {
		t.Fatal("no profile demo")
	} else if perm, _ := c.Permissions(); !slices.Equal(perm.Granted(), []string{"downloads", "ios.person"}) {
		t.Errorf("the profile allows %v; want downloads and ios.person, as given", perm.Granted())
	}
	var tried []struct {
		ID    string `json:"id"`
		Works bool   `json:"works"`
		Text  string `json:"text"`
	}
	data, err := os.ReadFile(filepath.Join(r.Dir, "permissions-tried.json"))
	if err == nil {
		err = json.Unmarshal(data, &tried)
	}
	if err != nil || len(tried) != 2 || tried[0].ID != "downloads" || !tried[0].Works || !strings.HasPrefix(tried[0].Text, "nothing to download yet") ||
		tried[1].ID != "ios.person" || !tried[1].Works {
		t.Errorf("the run tried %s (%v); want both permissions tried, and working", data, err)
	}
	// The checks it found wait for the operator, and none is in the profile
	// before they confirm it. A check with no command is refused, and the
	// run keeps waiting; they keep the test, with a longer timeout, and
	// refuse the lint (#198).
	if c, _ := profile.Load(home, "demo"); c == nil {
		t.Fatal("no profile demo")
	} else if list, _ := c.Checks(); len(list) != 0 {
		t.Fatalf("the profile has checks %+v before the operator confirmed any", list)
	}
	bad, err = d.prodcaptainErr(t, "answer", r.ID, "--json", "--", `{"action": "confirm", "checks": [{"id": "says-fixed", "command": " ", "timeout_s": 60, "required": true}]}`)
	if err == nil || !strings.Contains(bad, "has no command") || !strings.Contains(bad, "the run keeps waiting for the checks") {
		t.Errorf("a check with no command: %s (%v); want it refused, the run still waiting", bad, err)
	}
	r = d.confirmChecks(t, r, `[{"id": "says-fixed", "command": "grep -q fixed a.txt", "timeout_s": 90, "required": true, "network": false}]`)
	want(t, r, string(model.ParkTerminal), "security", "is interactive", "--attach")
	if p, _ = profile.Load(home, "demo"); p == nil {
		t.Fatal("no profile demo")
	} else if list, _ := p.Checks(); !reflect.DeepEqual(list, []profile.Check{{ID: "says-fixed", Command: "grep -q fixed a.txt", Required: true, TimeoutS: 90}}) {
		t.Errorf("the profile has checks %+v; want the test the operator confirmed, and no lint", list)
	}
	r = d.attach(t, r)
	question(t, r)
	r = d.answer(t, r, "answer", "Operator: runs the tool")
	r = d.finish(t, r)
	// The review comes before the brief, so it reads the run's research and
	// assessment for what no journey covers (J9.5).
	rel, _ := filepath.Rel(d.worktree, folder)
	if got, want := reviewResearch(t, d.worktree), []string{filepath.ToSlash(filepath.Join(rel, "research.md")), filepath.ToSlash(filepath.Join(rel, "assessment.md"))}; !slices.Equal(got, want) {
		t.Errorf("the journeys review reads research %q; want %q", got, want)
	}
	want(t, r, string(model.ParkTerminal), "brief/intake", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, string(model.ParkTerminal), "drafts/contracts", "is interactive", "--attach")
	r = d.attach(t, r)

	// The one gate lists the contract documents, the journeys and the old
	// ADR included.
	want(t, r, string(model.ParkApproval), "approval/gate", "", "prodcaptain approve")
	listed, sum := gateDocs(t, r)
	for _, p := range []string{"docs/brief.md", "docs/journeys.md", "docs/architecture.md", "docs/adr/ADR-001-one-cli.md", "docs/adr/ADR-000-old.md"} {
		if !slices.Contains(listed, p) {
			t.Errorf("the gate lists %v; want %s among them", listed, p)
		}
	}
	d.result(t, "approve", r.ID, "--sha256", sum, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, string(model.ParkTerminal), "handoff", "is interactive", "--attach")
	// The issue cites the old ADR, which the setup's gate approved: the
	// hand-off opens no second gate, and the setup has one approval.
	r = d.attach(t, r)
	want(t, r, runs.Completed, "", "", "")
	if got := d.approvals(t); len(got) != 1 {
		t.Errorf("the setup recorded %d approvals (%v); want one", len(got), got)
	}

	const phases = "implement\ninteractive onboard-project\ninteractive security-baseline\ninteractive project-intake\ninteractive contract-doc-update\ninteractive onboard-project\n"
	if got := d.recorded(t, "phases"); got != phases {
		t.Errorf("phases:\n%s\nwant:\n%s", got, phases)
	}
	d.handoffsFromPrompts(t, 6)
	// The documents stay uncommitted: saving them comes first (#191).
	if got, want := nextActions(t, r), []string{`save-contracts {"run":"` + r.ID + `"}`, `develop-issue {"issue":"9"}`, `doc-triage {}`, `feature-intake {"goal":"Approve the technology set"}`}; !slices.Equal(got, want) {
		t.Errorf("next actions %v; want %v", got, want)
	}
	d.onlyStructure(t, r)
	if p, err = profile.Load(home, "demo"); err != nil {
		t.Fatal(err)
	}
	if pr, _ := p.Project(); pr.Lifecycle != profile.LifecycleActive {
		t.Errorf("the onboarded profile is %s; want it verified and active", pr.Lifecycle)
	}
	if head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD")); head != base {
		t.Errorf("HEAD moved from %s to %s; want nothing committed", base, head)
	}
	if out := d.git(t, "status", "--porcelain", "--ignored", "--", ".prodcaptain"); !strings.HasPrefix(out, "!! ") {
		t.Errorf("git status of the run's folder:\n%s\nwant it ignored", out)
	}
	if d.claimedBy(t) != "" {
		t.Error("the run kept the worktree's claim")
	}

	// #198, end to end: with no file edited by hand, the contracts are saved
	// and merged, and Develop issue passes its preflight on the check the
	// operator confirmed (R1-2). Delivery reaches origin itself, the bare
	// repository gh says o/r is, as in TestOnboardingWithNoADRSavesItsContracts.
	d.git(t, "remote", "set-url", "origin", d.remote)
	s := d.result(t, "run", "save-contracts", "run="+r.ID, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", s.ID) })
	want(t, s, runs.Completed, "", "", "")
	saved := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	gittest.Git(t, d.remote, "update-ref", "refs/heads/main", saved)
	d.git(t, "fetch", "-q", "origin")
	d.git(t, "switch", "-q", "main")
	d.git(t, "merge", "-q", "--ff-only", "origin/main")
	dev := d.result(t, "run", "develop-issue", "issue=9", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", dev.ID) })
	// Stopped at any of these steps, blocked or failed, it didn't pass its
	// preflight (S1).
	if slices.Contains([]string{"claim", "preflight", "pins", "issue", "contract"}, dev.Step) {
		why := dev.Reason
		if dev.Park != nil {
			why = dev.Park.Reason
		}
		t.Errorf("Develop issue is %s at %s (%s); want it past its preflight, on the confirmed check", dev.Status, dev.Step, why)
	}
}

// J1b.6, J1b.8, #182: Onboard existing project on an active profile whose
// context.docs is empty, and which names no project that holds them, lists
// the existing profiles for the assessment, which records the operator's
// choice to create the contracts. The run maps them, drafts each from the
// project's own assessment, research and security report, and stops at the
// contracts gate; once they are approved, the hand-off ends the run with
// the chosen issue first and every contract approved.
func TestOnboardingActiveProfileWithoutContracts(t *testing.T) {
	t.Parallel()
	d := newOnboarding(t)
	home := d.envValue("PRODCAPTAIN_HOME")
	w, _ := json.Marshal(d.worktree)
	// No check is required: the run asks, the operator confirms none, and
	// the hand-off offers Add a check before Develop issue (#198).
	write(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []},
  "github": {"repo": "o/r", "base_branch": "main"}}`, 0o600)
	// Another project on this machine, which the assessment is shown.
	write(t, filepath.Join(home, "projects", "design.json"), `{"version": 1, "id": "design", "worktree": "/w/design", "lifecycle": "inception",
  "context": {"docs": []}, "github": {"repo": "o/design", "base_branch": "main"}}`, 0o600)
	d.onboardingPhases(t)

	r := d.result(t, "run", "onboard-project", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, string(model.ParkTerminal), "assess", "is interactive", "--attach")
	folder := filepath.Join(d.worktree, ".prodcaptain", "runs", filepath.Base(r.Dir), onboarding.Dir)
	if profiles, err := os.ReadFile(filepath.Join(folder, onboarding.ProfilesFile)); err != nil ||
		!strings.Contains(string(profiles), "\n| design | o/design | ") || strings.Contains(string(profiles), "\n| demo |") {
		t.Errorf("the run listed the profiles as %q, %v; want design's row, and none for demo", profiles, err)
	}
	r = d.attach(t, r)
	r = d.confirmChecks(t, r, `[]`)
	want(t, r, string(model.ParkTerminal), "security", "is interactive", "--attach")
	p, err := profile.Load(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	pr, _ := p.Project()
	var mapped []string
	for _, doc := range pr.Docs {
		mapped = append(mapped, doc.Role+" "+doc.Path)
	}
	if want := []string{"brief docs/brief.md", "user_journey docs/journeys.md", "architecture docs/architecture.md", "adr_dir docs/adr/", "roadmap docs/roadmap.md"}; !slices.Equal(mapped, want) {
		t.Errorf("the contract setup mapped %v; want %v", mapped, want)
	}
	r = d.attach(t, r)
	question(t, r)
	r = d.answer(t, r, "answer", "Operator: runs the tool")
	r = d.finish(t, r)
	want(t, r, string(model.ParkTerminal), "brief/intake", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, string(model.ParkTerminal), "drafts/contracts", "is interactive", "--attach")
	prompt, err := os.ReadFile(filepath.Join(r.Dir, "prompt.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"assessment.md", "research.md", "security.md"} {
		if !strings.Contains(string(prompt), from) {
			t.Errorf("the contracts' draft prompt names no %s:\n%s", from, prompt)
		}
	}
	r = d.attach(t, r)
	want(t, r, string(model.ParkApproval), "approval/gate", "", "prodcaptain approve")
	listed, sum := gateDocs(t, r)
	for _, path := range []string{"docs/brief.md", "docs/journeys.md", "docs/architecture.md", "docs/roadmap.md", "docs/adr/ADR-001-one-cli.md"} {
		if !slices.Contains(listed, path) {
			t.Errorf("the gate lists %v; want %s among them", listed, path)
		}
	}
	d.result(t, "approve", r.ID, "--sha256", sum, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, string(model.ParkTerminal), "handoff", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, runs.Completed, "", "", "")
	if got := nextActions(t, r); len(got) < 2 || got[0] != `save-contracts {"run":"`+r.ID+`"}` || got[1] != `develop-issue {"issue":"9"}` ||
		slices.ContainsFunc(got, func(a string) bool { return strings.HasPrefix(a, "approve-contracts") }) {
		t.Errorf("next actions %v; want Save the contracts, then Develop issue #9, and no review left", got)
	}
	// What the screens show: Add a check before Develop issue, which waits
	// for it, while the profile requires no check (#198).
	var screen struct {
		Result struct {
			NextActions []onboarding.Action `json:"next_actions"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(d.prodcaptain(t, "status", r.ID, "--graph", "--json")), &screen); err != nil {
		t.Fatal(err)
	}
	shown := screen.Result.NextActions
	if len(shown) < 3 || shown[0].ID != onboarding.SaveID || shown[1].ID != onboarding.AddCheckID || !strings.Contains(shown[1].Why, "No check is required") ||
		!strings.Contains(shown[1].Why, "prodcaptain profile add-check <id> --command=<command>") || shown[2].Workflow != onboarding.DevelopIssue ||
		!strings.Contains(shown[2].Why, "It waits for a required check") {
		t.Errorf("the Run screen's next actions %+v; want Save the contracts, Add a check, saying why and how, then Develop issue, which waits for it", shown)
	}
	n, _, _ := onboarding.ReadNext(r.Dir)
	for _, c := range n.Contracts {
		if c.State != "approved" || c.Missing {
			t.Errorf("the run ends with %s %s %s; want every contract approved", c.Role, c.Path, c.State)
		}
	}
	if status := d.prodcaptain(t, "status", r.ID); !strings.Contains(status, "contract approved     brief        docs/brief.md (demo)") {
		t.Errorf("prodcaptain status:\n%s\nwant the approved brief listed", status)
	}
}

// J1b.2, J1b.6, J1b.8: Onboard existing project on an active profile with
// every contract document reassesses it: no profile.init, no journey
// builder, no drafts and no gate; the profile and the contract documents stay
// as they were, and the run ends with the hand-off, the review of the
// contracts, none of them approved, Doc triage and Feature intake as next
// actions. Feature intake is offered only once every document is approved
// (#182).
func TestOnboardingReassessesActiveProject(t *testing.T) {
	t.Parallel()
	d := newOnboarding(t)
	home := d.envValue("PRODCAPTAIN_HOME")
	file := filepath.Join(home, "projects", "demo.json")
	w, _ := json.Marshal(d.worktree)
	write(t, file, `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}, {"role": "user_journey", "path": "docs/journeys.md"},
    {"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}]},
  "github": {"repo": "o/r", "base_branch": "main", "milestones": ["Stage 1"]},
  "checks": [{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}]}`, 0o600)
	docs := map[string]string{"docs/brief.md": "# Brief\n", "docs/journeys.md": "# Journeys\n", "docs/architecture.md": "# Architecture\n", "docs/adr/ADR-001-go.md": "# ADR-001\n"}
	for p, text := range docs {
		write(t, filepath.Join(d.worktree, p), text, 0o644)
	}
	d.git(t, "add", "-A")
	d.git(t, "commit", "-q", "-m", "docs")
	d.git(t, "push", "-q", d.remote, "main")
	before, _ := os.ReadFile(file)
	base := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	d.onboardingPhases(t)

	r := d.result(t, "run", "onboard-project", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, string(model.ParkTerminal), "assess", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, string(model.ParkTerminal), "security", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, string(model.ParkTerminal), "handoff", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, runs.Completed, "", "", "")

	const phases = "implement\ninteractive onboard-project\ninteractive security-baseline\ninteractive onboard-project\n"
	if got := d.recorded(t, "phases"); got != phases {
		t.Errorf("phases:\n%s\nwant:\n%s", got, phases)
	}
	d.handoffsFromPrompts(t, 4)
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Errorf("the reassessment changed the profile:\n%s\nwant:\n%s", after, before)
	}
	if out := d.git(t, "status", "--porcelain"); out != "" {
		t.Errorf("the reassessment changed the worktree:\n%s", out)
	}
	if head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD")); head != base {
		t.Errorf("HEAD moved from %s to %s", base, head)
	}
	const review = `approve-contracts {"documents":"docs/brief.md,docs/journeys.md,docs/architecture.md,docs/adr/ADR-001-go.md"}`
	if got, want := nextActions(t, r), []string{`develop-issue {"issue":"9"}`, review, `doc-triage {}`, `feature-intake {"goal":"Approve the technology set"}`}; !slices.Equal(got, want) {
		t.Errorf("next actions %v; want %v", got, want)
	}
	n, _, _ := onboarding.ReadNext(r.Dir)
	if !n.Reassess || n.BaseGitSHA != base {
		t.Errorf("next = %+v; want a reassessment pinned to %s", n, base)
	}
	// prodcaptain status gives the state of each contract document and the
	// command of each next action, approve-contracts, hidden from Start a
	// run, and Doc triage (J6) included. Feature intake waits for the
	// approval.
	const intake = "next: Feature intake, with `prodcaptain run feature-intake 'goal=Approve the technology set'`."
	status := d.prodcaptain(t, "status", r.ID)
	for _, line := range []string{
		"contract not_approved user_journey docs/journeys.md (demo)",
		"next: Develop issue #9, with `prodcaptain run develop-issue issue=9`.",
		"next: Review and approve the contracts, with `prodcaptain run approve-contracts documents=docs/brief.md,docs/journeys.md,docs/architecture.md,docs/adr/ADR-001-go.md`.",
		"next: Doc triage, with `prodcaptain run doc-triage`.",
	} {
		if !strings.Contains(status, line) {
			t.Errorf("prodcaptain status:\n%s\nwant the line %q", status, line)
		}
	}
	if strings.Contains(status, "doesn't ship") || strings.Contains(status, "Feature intake") {
		t.Errorf("prodcaptain status:\n%s\nwant a command for each next action, and no Feature intake before the approval", status)
	}
	d.onlyStructure(t, r)

	// Once the operator approves them, the run offers Feature intake, and no
	// review.
	approval := d.result(t, "run", "approve-contracts", "documents=docs/brief.md,docs/journeys.md,docs/architecture.md,docs/adr/ADR-001-go.md", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", approval.ID) })
	want(t, approval, string(model.ParkApproval), "gate", "", "prodcaptain approve")
	_, sum := gateDocs(t, approval)
	d.result(t, "approve", approval.ID, "--sha256", sum, "--wait")
	if status := d.prodcaptain(t, "status", r.ID); !strings.Contains(status, intake) || strings.Contains(status, "Review and approve") ||
		!strings.Contains(status, "contract approved     user_journey docs/journeys.md (demo)") {
		t.Errorf("prodcaptain status once the contracts are approved:\n%s\nwant them approved, and the line %q", status, intake)
	}
}

// J1b.8, J11.2: a reassessment whose chosen issue cites an ADR never
// approved, unchanged since the base branch, waits for a review of it
// already at its gate, with no second gate, then opens the contracts gate
// with that ADR alone before it ends, and offers Develop issue only once it is
// approved; it edits no contract document. develop-issue then passes its
// preflight. A second reassessment, everything it cites approved, opens no
// gate.
func TestOnboardingHandoffApprovesCitedContracts(t *testing.T) {
	t.Parallel()
	d := newOnboarding(t)
	home := d.envValue("PRODCAPTAIN_HOME")
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}, {"role": "user_journey", "path": "docs/journeys.md"},
    {"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}]},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "says-fixed", "command": "grep -q fixed a.txt", "required": true, "timeout_s": 60}]}`, 0o600)
	for p, text := range map[string]string{"docs/brief.md": "# Brief\n", "docs/journeys.md": "# Journeys\n", "docs/architecture.md": "# Architecture\n",
		"docs/adr/ADR-001-go.md": "# ADR-001\n", "docs/adr/ADR-002-cli.md": "# ADR-002\n"} {
		write(t, filepath.Join(d.worktree, p), text, 0o644)
	}
	d.git(t, "add", "-A")
	d.git(t, "commit", "-q", "-m", "docs")
	d.git(t, "push", "-q", d.remote, "main")
	base := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	d.citing(t, "docs/adr/ADR-001-go.md")
	d.onboardingPhases(t)

	reassess := func() result {
		t.Helper()
		r := d.result(t, "run", "onboard-project", "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
		for _, step := range []string{"assess", "security", "handoff"} {
			want(t, r, string(model.ParkTerminal), step, "is interactive", "--attach")
			r = d.attach(t, r)
		}
		return r
	}
	// A review of the cited ADR already waits at its gate: the hand-off
	// opens no second gate, and waits blocked, leading there; once that
	// review is gone, a resume checks again and opens the gate (J11.2).
	review := d.result(t, "run", "approve-contracts", "documents=docs/adr/ADR-001-go.md", "--wait")
	want(t, review, string(model.ParkApproval), "gate", "", "prodcaptain approve")
	r := reassess()
	want(t, r, string(model.ParkBlocked), "cited/check", "docs/adr/ADR-001-go.md is not approved at its current revision", "")
	if _, ok, _ := onboarding.ReadNext(r.Dir); ok {
		t.Error("the run offered its next actions while another run approves the cited ADR")
	}
	// The next action follows that review while it waits, and not after
	// (R2-1).
	if out := d.prodcaptain(t, "status", r.ID); !strings.Contains(out, "`prodcaptain status "+review.ID+"`") || strings.Contains(out, "for="+r.ID) {
		t.Errorf("prodcaptain status %s while %s waits:\n%s\nwant that review as the next action", r.ID, review.ID, out)
	}
	d.prodcaptain(t, "abandon", review.ID)
	if out := d.prodcaptain(t, "status", r.ID); strings.Contains(out, review.ID) || !strings.Contains(out, "`prodcaptain run approve-contracts for="+r.ID+"`") {
		t.Errorf("prodcaptain status %s once %s is abandoned:\n%s\nwant this run's approval as the next action, and no abandoned run", r.ID, review.ID, out)
	}
	var screen struct {
		Result struct {
			NextStep struct {
				Line string `json:"line"`
				Main struct {
					ID string `json:"id"`
				} `json:"main"`
			} `json:"next_step"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(d.prodcaptain(t, "status", r.ID, "--graph", "--json")), &screen); err != nil || screen.Result.NextStep.Main.ID != "approve_contracts" ||
		strings.Contains(screen.Result.NextStep.Line, review.ID) {
		t.Errorf("the Run screen's next step once %s is abandoned: %+v (%v); want Review and approve, naming no abandoned run", review.ID, screen.Result.NextStep, err)
	}
	r = d.result(t, "resume", r.ID, "--wait")
	want(t, r, string(model.ParkApproval), "cited/approval/gate", "", "prodcaptain approve")
	listed, sum := gateDocs(t, r)
	if !slices.Equal(listed, []string{"docs/adr/ADR-001-go.md"}) {
		t.Errorf("the hand-off's gate lists %v; want the cited ADR alone", listed)
	}
	if _, ok, _ := onboarding.ReadNext(r.Dir); ok {
		t.Error("the run offered its next actions before the cited ADR was approved")
	}
	d.result(t, "approve", r.ID, "--sha256", sum, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, runs.Completed, "", "", "")
	if got := nextActions(t, r); len(got) == 0 || got[0] != `develop-issue {"issue":"9"}` {
		t.Errorf("next actions %v; want Develop issue #9 first", got)
	}
	if out := d.git(t, "status", "--porcelain"); out != "" {
		t.Errorf("the reassessment changed the worktree:\n%s", out)
	}
	if head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD")); head != base {
		t.Errorf("HEAD moved from %s to %s", base, head)
	}

	// develop-issue passes its preflight, and its contract check, on the
	// approval: the run goes on to its branch, which this origin's URL
	// can't reach.
	dev := d.result(t, "run", "develop-issue", "issue=9", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", dev.ID) })
	if dev.Step != "branch" {
		t.Errorf("develop-issue stopped at %s (%s: %s); want it past its preflight and contract check, at its branch", dev.Step, dev.Status, dev.Reason)
	}
	d.prodcaptain(t, "abandon", dev.ID)

	// Everything the issue cites approved: no gate.
	if r = reassess(); r.Status != runs.Completed {
		want(t, r, runs.Completed, "", "", "")
	}
	if got := d.approvals(t); len(got) != 1 {
		t.Errorf("%d approvals (%v); want the hand-off's one", len(got), got)
	}
}

// #191, J1b.7, J1b.8: onboarding a project whose profile maps no contract
// documents, with create and no architecture decision, so no ADR and no ADR
// folder, completes with nothing done by hand. It ends with Save the
// contracts first, listing exactly the files the run wrote, and Develop
// issue waiting for it. A run started meanwhile blocks on those files and
// names them as the run's, offering to save them, never to remove them.
// Saving them, with one more uncommitted file, blocks on that file alone;
// without it, the pull request holds exactly the run's files and their
// approval stays. The blocked run is never abandoned: the save takes the
// worktree while it waits, it can't resume beside the save, and once the pull
// request is merged and the checkout is up to date, it goes on (#242).
func TestOnboardingWithNoADRSavesItsContracts(t *testing.T) {
	t.Parallel()
	d := newOnboarding(t)
	home := d.envValue("PRODCAPTAIN_HOME")
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []},
  "github": {"repo": "o/r", "base_branch": "main"}}`, 0o600)
	// The profile requires no check: the operator confirms the test the
	// assessment found, which fails on a.txt as it is, and the contracts are
	// saved all the same: save-contracts requires the secret scan alone
	// (#198).
	write(t, filepath.Join(d.stub, "candidates.json"), `{"v": 1, "candidates": [
  {"id": "says-fixed", "command": "grep -q fixed a.txt", "timeout_s": 60, "required": true, "network": false, "source": "README.md:3"}]}`, 0o600)
	d.onboardingPhases(t)
	// The drafts agree to no architecture decision: no ADR, and no folder.
	d.phase(t, "contract-doc-update", `out=$(printf '%s\n' "$args" | sed -n 's/.*Write the summary of what changed and why to \([^ ]*\)\.$/\1/p' | head -1)
mkdir -p "$(dirname "$out")"
echo '# Architecture: the existing CLI' > docs/architecture.md
echo '# Contract changes: drafted, no ADR was created' > "$out"
`+handoffFromPrompt)

	r := d.result(t, "run", "onboard-project", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, string(model.ParkTerminal), "assess", "is interactive", "--attach")
	r = d.attach(t, r)
	r = d.confirmChecks(t, r, `[{"id": "says-fixed", "command": "grep -q fixed a.txt", "timeout_s": 60, "required": true, "network": false}]`)
	want(t, r, string(model.ParkTerminal), "security", "is interactive", "--attach")
	r = d.attach(t, r)
	question(t, r)
	r = d.answer(t, r, "answer", "Operator: runs the tool")
	r = d.finish(t, r)
	for _, step := range []string{"brief/intake", "drafts/contracts"} {
		want(t, r, string(model.ParkTerminal), step, "is interactive", "--attach")
		r = d.attach(t, r)
	}
	want(t, r, string(model.ParkApproval), "approval/gate", "", "prodcaptain approve")
	_, sum := gateDocs(t, r)
	d.result(t, "approve", r.ID, "--sha256", sum, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, string(model.ParkTerminal), "handoff", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, runs.Completed, "", "", "")
	if _, err := os.Stat(filepath.Join(d.worktree, "docs", "adr")); !os.IsNotExist(err) {
		t.Fatalf("the ADR folder exists (%v); want none, as no ADR was written", err)
	}

	// Saving the run's files is first, with them listed; Develop issue waits.
	n, _, _ := onboarding.ReadNext(r.Dir)
	var dirty []string
	for _, line := range strings.Split(strings.TrimRight(d.git(t, "status", "--porcelain", "--untracked-files=all"), "\n"), "\n") {
		dirty = append(dirty, line[3:])
	}
	slices.Sort(dirty)
	if !slices.Equal(n.Files, dirty) || !slices.Contains(n.Files, "docs/brief.md") || !slices.Contains(n.Files, "docs/journeys.json") {
		t.Fatalf("the run recorded the files %v; want the ones it left uncommitted, %v", n.Files, dirty)
	}
	save := `save-contracts {"run":"` + r.ID + `"}`
	if got := nextActions(t, r); len(got) < 2 || got[0] != save || got[1] != `develop-issue {"issue":"9"}` {
		t.Errorf("next actions %v; want Save the contracts, then Develop issue #9", got)
	}
	if !strings.Contains(n.Actions[0].Why, "docs/brief.md") || !strings.Contains(n.Actions[1].Why, "waits for the contracts to be saved") {
		t.Errorf("next = %+v; want the files listed, and Develop issue waiting", n.Actions)
	}
	status := d.prodcaptain(t, "status", r.ID)
	if !strings.Contains(status, "next: Save the contracts, with `prodcaptain run save-contracts run="+r.ID+"`") ||
		!strings.Contains(status, "contract approved     brief        docs/brief.md (demo)") {
		t.Errorf("prodcaptain status:\n%s\nwant Save the contracts first, and the brief approved", status)
	}

	// A run started now blocks on the run's files, named as its own, with
	// the save as the fix, and no word of stashing or removing them.
	dev := d.result(t, "run", "develop-issue", "issue=9", "--wait")
	want(t, dev, string(model.ParkBlocked), "preflight", "wrote and left uncommitted, the contracts approved at its gate among them", "save-contracts run="+r.ID)
	if next := dev.Park.Next; strings.Contains(next, "stash") || !strings.Contains(dev.Park.Reason, "docs/brief.md") {
		t.Errorf("the block says %q, %q; want the run's files named, and no stash", dev.Park.Reason, next)
	}
	// It stays blocked, and lets go of the worktree, so the save its next
	// action names can take it (#242).
	blocked := dev
	t.Cleanup(func() { d.prodcaptain(t, "stop", blocked.ID) })
	// An onboarding of an older build recorded no files: the approved
	// contracts among them are still named as such, never to be removed.
	recorded := filepath.Join(r.Dir, onboarding.Dir, onboarding.FilesFile)
	if err := os.Rename(recorded, recorded+".away"); err != nil {
		t.Fatal(err)
	}
	dev = d.result(t, "run", "develop-issue", "issue=9", "--wait")
	want(t, dev, string(model.ParkBlocked), "preflight", "docs/brief.md, docs/journeys.md, docs/architecture.md, docs/roadmap.md are approved contract documents, not committed yet",
		"commit docs/brief.md, docs/journeys.md, docs/architecture.md, docs/roadmap.md as approved, unchanged: their approval stays; don't remove them")
	d.prodcaptain(t, "abandon", dev.ID)
	if err := os.Rename(recorded+".away", recorded); err != nil {
		t.Fatal(err)
	}
	// One approved contract the record doesn't hold, the save offered for
	// the others: a commit of it on main would keep the checkout from coming
	// up to date once the save is merged.
	whole, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatal(err)
	}
	var rec onboarding.Files
	if err := json.Unmarshal(whole, &rec); err != nil {
		t.Fatal(err)
	}
	rec.Files = slices.DeleteFunc(rec.Files, func(f onboarding.File) bool { return f.Path == "docs/roadmap.md" })
	part, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	write(t, recorded, string(part), 0o600)
	dev = d.result(t, "run", "develop-issue", "issue=9", "--wait")
	want(t, dev, string(model.ParkBlocked), "preflight", "docs/roadmap.md are approved contract documents, not committed yet",
		"commit docs/roadmap.md as approved, unchanged, on a branch of their own, never on main, open a pull request with them, and come back here with `git switch -`")
	d.prodcaptain(t, "abandon", dev.ID)
	write(t, recorded, string(whole), 0o600)

	// Saving, with another uncommitted file: that file blocks it, and is
	// never added. Delivery reaches origin itself, as the bare repository
	// gh says o/r is, as in the journey builder's docs pull request.
	d.git(t, "remote", "set-url", "origin", d.remote)
	write(t, filepath.Join(d.worktree, "notes.txt"), "mine\n", 0o644)
	// One of the run's files edited too: the blocked run's next action puts
	// back that file and clears the other change before the save, which
	// refuses both.
	brief := filepath.Join(d.worktree, "docs", "brief.md")
	was, err := os.ReadFile(brief)
	if err != nil {
		t.Fatal(err)
	}
	write(t, brief, "edited\n", 0o644)
	blocked = d.result(t, "resume", blocked.ID, "--wait")
	want(t, blocked, string(model.ParkBlocked), "preflight", "left uncommitted too, changed since it wrote them", "save-contracts run="+r.ID)
	next := blocked.Park.Next
	if back, other, saving := strings.Index(next, "put back run "+r.ID+"'s version of docs/brief.md"), strings.Index(next, "the other changes, notes.txt"), strings.Index(next, "Save the contracts"); back < 0 || other < back || saving < other {
		t.Errorf("the block's next action is %q; want the edited file put back, then notes.txt cleared, then the save", next)
	}
	// A commit of it on main would keep the checkout from coming up to date
	// once the save is merged.
	if !strings.Contains(next, "notes.txt, on a branch of their own, never on main") {
		t.Errorf("the block's next action is %q; want notes.txt committed on a branch of its own, if at all", next)
	}
	write(t, brief, string(was), 0o644)
	s := d.result(t, "run", "save-contracts", "run="+r.ID, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", s.ID) })
	want(t, s, runs.Failed, "branch", "notes.txt", "commit them on a branch of their own, never on main")
	// The save holds the worktree until it ends: the blocked run, resumed
	// meanwhile, is refused, naming it.
	blocked = d.result(t, "resume", blocked.ID, "--wait")
	want(t, blocked, string(model.ParkBlocked), "preflight", "is claimed by run "+s.ID, "wait for run "+s.ID+" to end")
	if err := os.Remove(filepath.Join(d.worktree, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	// A branch of its name that holds any other change is refused: the pull
	// request holds exactly the run's files.
	other := filepath.Join(t.TempDir(), "other")
	d.git(t, "worktree", "add", "-q", "-b", "docs/contracts-"+r.ID, other, "origin/main")
	write(t, filepath.Join(other, "mine.txt"), "mine\n", 0o644)
	gittest.Git(t, other, "add", "mine.txt")
	gittest.Git(t, other, "commit", "-q", "-m", "mine")
	d.git(t, "worktree", "remove", other)
	s = d.result(t, "resume", s.ID, "--wait")
	want(t, s, runs.Failed, "branch", "which the pull request would hold too: mine.txt", "git branch -D docs/contracts-"+r.ID)
	d.git(t, "branch", "-q", "-D", "docs/contracts-"+r.ID)
	// One of the files edited after onboarding.save checked them: the tree to
	// commit is checked against the record too, and the save refused. Its
	// next action puts the file back and starts the save again.
	write(t, brief, "edited after the check\n", 0o644)
	s = d.result(t, "resume", s.ID, "--wait")
	want(t, s, runs.Failed, "commit", "docs/brief.md changed since", "prodcaptain rerun "+s.ID)
	_, command, _ := strings.Cut(s.Next, "with `")
	command, _, _ = strings.Cut(command, "`")
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = d.worktree
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s, of the next action %q: %v\n%s", command, s.Next, err, out)
	}
	d.prodcaptain(t, "abandon", s.ID)
	s = d.result(t, "rerun", s.ID, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", s.ID) })
	want(t, s, runs.Completed, "", "", "")
	head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	files := strings.Fields(d.git(t, "diff", "--name-only", "origin/main", head))
	if !slices.Equal(files, n.Files) {
		t.Errorf("the pull request's commit changes %v; want exactly the run's files %v", files, n.Files)
	}
	if l := readLedger(t, s); l.PR == nil || l.Branch != "docs/contracts-"+r.ID || l.Pushed != head {
		t.Errorf("ledger = %+v; want the pull request of docs/contracts-%s, pushed at %s", l, r.ID, head)
	}
	if out := d.git(t, "status", "--porcelain"); out != "" {
		t.Errorf("after the save, git status:\n%s\nwant a clean checkout", out)
	}
	// The approval stays, and the next action leads to the pull request.
	if status := d.prodcaptain(t, "status", r.ID); !strings.Contains(status, "contract approved     brief        docs/brief.md (demo)") ||
		!strings.Contains(status, "next: Merge the contracts' pull request, at https://github.com/o/r/pull/12.") {
		t.Errorf("prodcaptain status after the save:\n%s\nwant the brief still approved, and the pull request to merge", status)
	}
	// The checkout back on main before the merge, with the files gone from
	// it: the pull request still comes first, from the branch here and then
	// from origin's alone (R1-1).
	d.git(t, "switch", "-q", "main")
	for _, where := range []string{"the branch here", "origin's branch alone"} {
		if where == "origin's branch alone" {
			d.git(t, "branch", "-q", "-D", "docs/contracts-"+r.ID)
		}
		status := d.prodcaptain(t, "status", r.ID)
		if _, after, _ := strings.Cut(status, "\n  next: "); !strings.HasPrefix(after, "Merge the contracts' pull request, at https://github.com/o/r/pull/12.") ||
			!strings.Contains(status, "waits for the contracts to be saved: Merge the contracts' pull request first.") || strings.Contains(status, "Set up contracts") {
			t.Errorf("prodcaptain status on main before the merge, with %s:\n%s\nwant the pull request first, Develop issue waiting for it, and no setup drafting the documents again", where, status)
		}
	}

	// Merged, and the checkout up to date: Develop issue is first, and the run
	// blocked since before the save goes on, holding the worktree again.
	gittest.Git(t, d.remote, "update-ref", "refs/heads/main", head)
	d.git(t, "fetch", "-q", "origin")
	d.git(t, "switch", "-q", "main")
	d.git(t, "merge", "-q", "--ff-only", "origin/main")
	if status := d.prodcaptain(t, "status", r.ID); strings.Contains(status, "Save the contracts") || strings.Contains(status, "waits for the contracts") ||
		!strings.Contains(status, "next: Develop issue #9") {
		t.Errorf("prodcaptain status after the merge:\n%s\nwant Develop issue #9 first, waiting for nothing", status)
	}
	blocked = d.result(t, "resume", blocked.ID, "--wait")
	if slices.Contains([]string{"claim", "preflight", "pins", "issue", "contract"}, blocked.Step) {
		why := blocked.Reason
		if blocked.Park != nil {
			why = blocked.Park.Reason
		}
		t.Errorf("the blocked Develop issue is %s at %s (%s); want it past its preflight and contract check", blocked.Status, blocked.Step, why)
	}
	if owner, err := claim.Holder(filepath.Join(d.worktree, ".git")); err != nil || owner.RunID != blocked.ID {
		t.Errorf("the worktree's claim: %+v, %v; want the resumed run %s to hold it", owner, err, blocked.ID)
	}
}

// reviewResearch is the research the journey builder's review turn gave the
// designer, from its input in the worktree.
func reviewResearch(t *testing.T, worktree string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(worktree, ".prodcaptain", "runs", "*", journeys.Dir, "turn-*.json"))
	for _, f := range files {
		var in journeys.Input
		data, err := os.ReadFile(f) // #nosec G304 -- a test's worktree
		if err == nil {
			err = json.Unmarshal(data, &in)
		}
		if err != nil {
			t.Fatalf("the designer's input %s: %v", f, err)
		}
		if in.Slot.Kind == journeys.KindReview {
			return in.Research
		}
	}
	t.Fatalf("no review turn among %q", files)
	return nil
}
