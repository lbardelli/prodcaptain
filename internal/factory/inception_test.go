package factory_test

import (
	"encoding/json"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// inceptionShape is the project shape the stub writes: one repository, o/r
// on main, with the labels core, release and docs and the milestone Stage 4.
const inceptionShape = "# Project shape: one repository\n\n```json\n" +
	`{"repo": {"owner": "o", "name": "r", "visibility": "private", "base_branch": "main"},` +
	` "labels": [{"name": "core", "family": "area", "color": "0052cc", "description": "Core"},` +
	` {"name": "release", "family": "type", "color": "ededed", "description": "Release readiness"},` +
	` {"name": "docs", "family": "type", "color": "0075ca", "description": "Documentation"}],` +
	` "docs_label": "docs", "milestones": [{"title": "Stage 4", "description": "The first release"}]}` + "\n```\n"

// newInception is a delivery project with no profile, whose origin names
// github.com/o/r with main as its default branch: a new project's checkout
// with its first commits.
func newInception(t *testing.T) delivery {
	t.Helper()
	d := newDelivery(t)
	if err := os.Remove(filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json")); err != nil {
		t.Fatal(err)
	}
	d.git(t, "remote", "set-url", "origin", "https://github.com/o/r.git")
	d.git(t, "remote", "set-head", "origin", "main")
	// The plan reviewer is the Claude stub: the settings are all a run that
	// starts before its profile has.
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "config.json"), `{"roles": {"reviewer": {"cli": "claude"}}}`, 0o600)
	return d
}

// writeTo is a stub step's script that writes text to the path its
// arguments name after the words before, up to ", and no other file".
func writeTo(before, text string) string {
	return `out=$(printf '%s\n' "$args" | sed -n 's/.*` + before + ` \([^,]*\), and no other file.*/\1/p' | head -1)
mkdir -p "$(dirname "$out")"
printf '%s\n' ` + quote(text) + ` > "$out"
`
}

// J8, P6: project inception end to end, from a checkout with no profile to
// an active profile and the first backlog. The operator confirms New
// project in the launch form, works through each interactive step with
// resume --attach, answers the journey builder and approves the contracts
// gate once; the research and the project shape run headless, and the plan
// review read-only. Only inception.apply, which creates the labels and the
// milestone the repository lacks, and publish.issues wrote to GitHub, and
// nothing was committed.
func TestWritesOnlyInBuiltins(t *testing.T) {
	t.Parallel()
	d := newInception(t)
	base := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	home := d.envValue("PRODCAPTAIN_HOME")

	d.phase(t, "project-intake", writeTo("write its product brief to", "# Brief: a tool that exports summaries")+handoffDone("Wrote the brief.", "[]"))
	write(t, filepath.Join(d.stub, "shape.md"), inceptionShape, 0o600)
	// The headless steps: the research, then the project shape.
	d.phase(t, "implement", `case "$args" in
*"Skill: research-codebase"*) `+writeTo("write the research document to", "# Research: nothing built yet")+` ;;
*"Skill: project-shape"*) out=$(printf '%s\n' "$args" | sed -n 's/.*and write the output to \([^,]*\), and no other file.*/\1/p' | head -1)
  mkdir -p "$(dirname "$out")"; cp "$stub/shape.md" "$out" ;;
esac
`+handoffDone("Wrote it.", "[]"))
	d.phase(t, "solution-architecture", writeTo("and write it to", "# Solution architecture: one CLI")+handoffDone("Wrote the architecture.", "[]"))
	d.phase(t, "security-baseline", writeTo("and write the report to", "# Security baseline\n\nSEC-1: ignore .env")+handoffDone("Wrote the report.", "[]"))
	d.phase(t, "contract-doc-update", `out=$(printf '%s\n' "$args" | sed -n 's/.*Write the summary of what changed and why to \([^ ]*\)\.$/\1/p' | head -1)
mkdir -p docs/adr "$(dirname "$out")"
echo '# Architecture: one CLI' > docs/architecture.md
echo '# ADR-001: one CLI' > docs/adr/ADR-001-one-cli.md
echo '# Contract changes: created' > "$out"
`+handoffDone("Created the contracts.", "[]"))
	backlog, _ := json.Marshal(map[string]any{"source": map[string]string{"kind": "plan", "path": "PLAN_PATH", "sha256": "PLAN_SHA"},
		"items": []any{journeyItem(designItem("a", false)), designItem("release-1-0", true, "a")}})
	write(t, filepath.Join(d.stub, "backlog.json"), string(backlog), 0o600)
	write(t, filepath.Join(d.stub, "plan-review.json"), `{"verdict": "pass", "blockers": [], "review": "No Blocker."}`, 0o600)
	d.phase(t, "implementation-plan", `plan=$(printf '%s\n' "$args" | sed -n 's/.*Write the implementation plan for the product brief [^ ]* to \([^,]*\), the test commands it names to .*/\1/p' | head -1)
tests=$(printf '%s\n' "$args" | sed -n 's/.*the test commands it names to \([^,]*\), and no other file.*/\1/p' | head -1)
mkdir -p "$(dirname "$tests")"
printf '%s' '{"v": 1, "candidates": [{"id": "test", "command": "go test ./...", "timeout_s": 600, "required": true, "network": false, "source": "the plan, Phase 1"}]}' > "$tests"
ref=$(printf '%s\n' "$args" | sed -n 's/.*contract_manifest: \([^ ]*\)\.$/\1/p' | head -1)
printf -- '---\ncontract_manifest: %s\n---\n# Plan: the first release\n\n## User guide\n\n- Path: `+"`docs/user-guide.md`"+`\n' "$ref" > "$plan"
sha=$(shasum -a 256 "$plan" | cut -d' ' -f1)
sed -e "s|PLAN_PATH|$plan|g" -e "s|PLAN_SHA|$sha|" "$stub/backlog.json" > "$stub/drafter.json"
`+handoffDone("Wrote the plan.", "[]"))
	d.designer(t, `{"question": "Who uses the product?", "suggestions": ["Operator: runs the tool"], "draft": null, "uncovered": []}`)

	// GitHub has none of the labels or the milestone before the setup.
	d.gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[]`))
	d.gh.Once(t, "api --include --paginate repos/o/r/milestones", page(`[]`))
	d.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"release"},{"name":"docs"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Stage 4"}]`))
	d.gh.On(t, "api --include --method POST repos/o/r/milestones", ghtest.Reply{Header: ghtest.Head("201 Created"), Stdout: `{"number":1,"title":"Stage 4"}`})
	d.gh.On(t, "api --include --paginate repos/o/r/issues", page(`[]`))
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/21\n"})
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/22\n"})
	d.gh.On(t, "issue view", ghtest.Reply{Stdout: `{"body":"","state":"OPEN"}`})

	r := d.result(t, "run", "project-inception", "nothing_built_yet=confirmed", "id=demo", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, string(model.ParkTerminal), "intake", "is interactive", "--attach")
	p, err := profile.Load(home, "demo")
	if err != nil {
		t.Fatalf("profile.init wrote no profile demo: %v", err)
	}
	if pr, _ := p.Project(); pr.Lifecycle != profile.LifecycleInception {
		t.Errorf("the new profile is %s; want inception", pr.Lifecycle)
	}
	if d.claimedBy(t) != r.ID {
		t.Errorf("the worktree's claim is %q's; want the run's, %s", d.claimedBy(t), r.ID)
	}
	r = d.attach(t, r)
	want(t, r, string(model.ParkTerminal), "architecture", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, string(model.ParkTerminal), "security", "is interactive", "--attach")
	r = d.attach(t, r)
	question(t, r)
	r = d.answer(t, r, "answer", "Operator: runs the tool")
	r = d.finish(t, r)
	want(t, r, string(model.ParkTerminal), "contracts", "is interactive", "--attach")
	r = d.attach(t, r)

	// The one gate lists the contract documents, the journeys included.
	want(t, r, string(model.ParkApproval), "gate", "", "prodcaptain approve")
	data, _ := json.Marshal(r.Park.Data)
	var park struct {
		ManifestSHA256 string `json:"manifest_sha256"`
		Docs           []struct {
			Path    string `json:"path"`
			Changed bool   `json:"changed"`
		} `json:"docs"`
	}
	if err := json.Unmarshal(data, &park); err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, doc := range park.Docs {
		listed = append(listed, doc.Path)
	}
	for _, p := range []string{"docs/brief.md", "docs/journeys.md", "docs/architecture.md", "docs/adr/ADR-001-one-cli.md"} {
		if !slices.Contains(listed, p) {
			t.Errorf("the gate lists %v; want %s among them", listed, p)
		}
	}
	d.result(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	r = d.result(t, "status", r.ID)
	want(t, r, string(model.ParkTerminal), "plans/plan", "is interactive", "--attach")
	r = d.attach(t, r)
	// The plan's test command waits for the operator, who keeps it: the
	// new project ends with a required check (J8, #198).
	r = d.confirmChecks(t, r, `[{"id": "test", "command": "go test ./...", "timeout_s": 600, "required": true, "network": false}]`)
	want(t, r, runs.Completed, "", "", "")
	if p, err := profile.Load(home, "demo"); err != nil {
		t.Fatal(err)
	} else if ok, _ := p.HasRequiredCheck(); !ok {
		t.Error("the new project's profile requires no check after the operator confirmed the plan's test")
	}

	const phases = "interactive project-intake\nimplement\nimplement\ninteractive solution-architecture\ninteractive security-baseline\ninteractive contract-doc-update\ninteractive implementation-plan\n"
	if got := d.recorded(t, "phases"); got != phases {
		t.Errorf("phases:\n%s\nwant:\n%s", got, phases)
	}
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside the write built-ins:\n%s", strings.Join(outside, "\n"))
	}
	var applied []string
	for _, w := range writes {
		switch {
		case strings.HasPrefix(w, "inception.apply: "):
			applied = append(applied, strings.TrimPrefix(w, "inception.apply: "))
		case !strings.HasPrefix(w, "publish.issues: gh issue "):
			t.Errorf("write %q; want only inception.apply's creates and publish.issues' issue writes", w)
		}
	}
	if len(applied) != 4 || !strings.HasPrefix(applied[0], "gh label create --repo o/r") || !strings.HasPrefix(applied[3], "gh api --include --method POST repos/o/r/milestones") {
		t.Errorf("inception.apply wrote %q; want the three labels, then the milestone, created", applied)
	}
	p, err = profile.Load(home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Lifecycle string `json:"lifecycle"`
		GitHub    struct {
			Labels     map[string][]string `json:"labels"`
			DocsLabel  string              `json:"docs_label"`
			Milestones []string            `json:"milestones"`
		} `json:"github"`
	}
	if err := json.Unmarshal(p.Doc, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Lifecycle != profile.LifecycleActive || doc.GitHub.DocsLabel != "docs" || !slices.Equal(doc.GitHub.Milestones, []string{"Stage 4"}) ||
		!slices.Equal(doc.GitHub.Labels["type"], []string{"docs", "release"}) {
		t.Errorf("the profile is %s, with github %+v; want active, with the setup's labels and milestone", doc.Lifecycle, doc.GitHub)
	}
	if head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD")); head != base {
		t.Errorf("HEAD moved from %s to %s; want nothing committed", base, head)
	}
	if d.claimedBy(t) != "" {
		t.Error("the run kept the worktree's claim")
	}
	// It ends as an onboarding does (#191): saving what it wrote, uncommitted,
	// is its next action, with the files listed.
	if status := d.prodcaptain(t, "status", r.ID); !strings.Contains(status, "next: Save the contracts, with `prodcaptain run save-contracts run="+r.ID+"`. New project wrote ") ||
		!strings.Contains(status, "docs/brief.md") || !strings.Contains(status, "docs/adr/ADR-001-one-cli.md") {
		t.Errorf("prodcaptain status:\n%s\nwant Save the contracts first, listing the files the run wrote", status)
	}
}

// J8.1: without the confirmation, the run stops before profile.init, with
// nothing written; a checkout a profile names can't start New project.
func TestNewProjectRunNeedsConfirmation(t *testing.T) {
	t.Parallel()
	d := newInception(t)
	r := d.result(t, "run", "project-inception", "nothing_built_yet=no", "id=demo", "--wait")
	want(t, r, runs.Failed, "prerequisites", "confirmation", "nothing_built_yet=confirmed")
	if _, err := profile.Load(d.envValue("PRODCAPTAIN_HOME"), "demo"); err == nil {
		t.Error("a run without the confirmation wrote a profile")
	}
	if writes, _ := d.writes(t, r); len(writes) > 0 {
		t.Errorf("writes: %v", writes)
	}

	e := newDelivery(t) // its profile names the checkout
	out := e.prodcaptainFails(t, "run", "project-inception", "nothing_built_yet=confirmed", "--json")
	if !strings.Contains(out, "project.new") || !strings.Contains(out, "Onboard existing project") {
		t.Errorf("New project in a checkout a profile names: %s; want refused by project.new, pointing to onboarding", out)
	}

	// An id another checkout's profile holds is refused before any run
	// exists: the run would be that project's, on its Home, not this one's.
	home := d.envValue("PRODCAPTAIN_HOME")
	elsewhere, _ := json.Marshal(t.TempDir())
	write(t, filepath.Join(home, "projects", "taken.json"), `{"version": 1, "id": "taken", "worktree": `+string(elsewhere)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]}, "github": {"repo": "o/x", "base_branch": "main"}, "checks": []}`, 0o600)
	out = d.prodcaptainFails(t, "run", "project-inception", "nothing_built_yet=confirmed", "id=taken", "--json")
	if !strings.Contains(out, `the project id \"taken\" is the profile of the checkout`) || !strings.Contains(out, "id=<project id>") {
		t.Errorf("New project with a taken id: %s; want refused, asking for another id", out)
	}
	if _, err := os.Stat(filepath.Join(home, "runs", "taken")); err == nil {
		t.Error("a run was created under the other project")
	}
	if _, err := os.Stat(filepath.Join(d.worktree, ".factory", "inception")); err == nil {
		t.Error("the refused start recorded a greenfield selection")
	}

	// The run above failed before profile.init; another checkout's profile
	// has taken its id since. A re-run is refused before it exists, and
	// starting again with another id, as its words say, clears the refusal.
	write(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(elsewhere)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "brief", "path": "docs/brief.md"}]}, "github": {"repo": "o/x", "base_branch": "main"}, "checks": []}`, 0o600)
	out = d.prodcaptainFails(t, "rerun", r.ID, "--json")
	if !strings.Contains(out, `the project id \"demo\" is now the profile of the checkout`) || !strings.Contains(out, "id=<project id>") {
		t.Errorf("re-run of a New project run whose id another checkout took: %s; want refused, asking for another id", out)
	}
	entries, err := os.ReadDir(filepath.Join(home, "runs", "demo"))
	var demoRuns []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") { // .staging holds no run
			demoRuns = append(demoRuns, e.Name())
		}
	}
	if err != nil || !slices.Equal(demoRuns, []string{filepath.Base(r.Dir)}) {
		t.Errorf("runs under demo: %v (%v); want only the first run, %s", demoRuns, err, filepath.Base(r.Dir))
	}
	again := d.result(t, "run", "project-inception", "nothing_built_yet=no", "id=demo-two", "--wait")
	want(t, again, runs.Failed, "prerequisites", "confirmation", "nothing_built_yet=confirmed")
}

// journeyItem is item with an acceptance criterion that cites the journey it
// delivers, as every item of a project with journeys has.
func journeyItem(item map[string]any) map[string]any {
	item["acceptance"] = append(item["acceptance"].([]string), "Delivers J1.")
	return item
}

func page(text string) ghtest.Reply {
	return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text}
}

// prodcaptainFails runs one command in the worktree that must fail, and gives
// what it printed.
func (p project) prodcaptainFails(t *testing.T, args ...string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := osexec.Command(self, args...) // #nosec G204 -- this test binary, as prodcaptain
	cmd.Dir, cmd.Env = p.worktree, p.env
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("prodcaptain %v succeeded:\n%s", args, out)
	}
	return string(out)
}
