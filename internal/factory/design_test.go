package factory_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// J2.3, J2.5: feature intake on a design path runs the design under its own
// claim. The research pass (research-codebase, headless, as the designer)
// writes the design's research document, then the run parks for the
// operator at the first interactive step: solution-architecture on the
// architecture path, contract-doc-update on the standard path. Nothing is
// written to git or GitHub on the way.
func TestFeatureIntakeDesignPaths(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, step, skill string
	}{
		{"standard_design", "standard/contracts", "contract-doc-update"},
		{"architecture", "architecture/design/architecture/architect", "solution-architecture"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			d := newIntake(t, "", "")
			d.designer(t, intakeBrief("direct"))
			r := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run", "path="+tc.path, "--wait")
			t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
			want(t, r, string(model.ParkTerminal), tc.step, "is interactive", "prodcaptain resume "+r.ID+" --attach")

			launches := d.recorded(t, "launches")
			if strings.Count(launches, "Skill: research-codebase") != 1 || strings.Contains(launches, "Skill: "+tc.skill) {
				t.Errorf("want one research pass and no %s agent before the attach; launches:\n%s", tc.skill, launches)
			}
			research, _ := filepath.Glob(filepath.Join(d.worktree, "docs/research/*-export-summary-design.md"))
			if len(research) != 1 {
				t.Errorf("design research documents = %v; want one", research)
			}
			prompt, err := os.ReadFile(filepath.Join(r.Dir, "prompt.md"))
			if err != nil || !strings.Contains(string(prompt), "name: "+tc.skill) {
				t.Errorf("the parked step's prompt is not %s's: %v", tc.skill, err)
			}
			if writes, _ := d.writes(t, r); len(writes) > 0 {
				t.Errorf("the design wrote before the operator's step:\n%s", strings.Join(writes, "\n"))
			}
			if d.claimedBy(t) != r.ID {
				t.Errorf("the worktree's claim is %q's; want the run's, %s", d.claimedBy(t), r.ID)
			}
		})
	}
}

// J2.5–J2.8, D5, P6: each design path end to end, from a goal to
// published issues. The operator works through each interactive step with
// resume --attach, in a terminal, and approves the contracts gate; nothing
// else asks for them. The research pass runs headless; on the architecture
// path, solution-architecture writes the architecture; the contract-doc
// update writes its summary and edits the architecture document, the gate
// approves the manifest, and the plan, written against it, is reviewed by a
// fresh read-only reviewer: a passing review goes on to plan-to-issues with
// no pause. Its first drafts are refused, and a resume from its drafter
// drafts them again, keeping the design's work (#184); it then publishes
// the plan's issues. Only publish.issues wrote to
// GitHub, and nothing was committed. The architecture path runs its design
// two sub-workflows deep, and resumes there after each attach and the
// approval.
func TestDesignPathsEndToEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ path, at, phases string }{
		{"standard_design", "standard/", "implement\ninteractive contract-doc-update\ninteractive implementation-plan\n"},
		{"architecture", "architecture/design/", "implement\ninteractive solution-architecture\ninteractive contract-doc-update\ninteractive implementation-plan\n"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			designEndToEnd(t, tc.path, tc.at, tc.phases)
		})
	}
}

func designEndToEnd(t *testing.T, path, at, phases string) {
	t.Helper()
	d := newDelivery(t)
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}, {"role": "adr_dir", "path": "docs/adr/"}], "canonical_docs": ["docs/user-guide.md"], "plans_dir": "docs/plans", "research_dir": "docs/research"},
  "github": {"repo": "o/r", "base_branch": "main"}, "roles": {"reviewer": {"cli": "claude"}},
  "checks": [{"id": "ok", "command": "true", "required": true, "timeout_s": 60}]}`, 0o600)
	write(t, filepath.Join(d.worktree, "docs", "architecture.md"), "# Architecture\n", 0o644)
	write(t, filepath.Join(d.worktree, "docs", "adr", "ADR-001.md"), "# ADR-001\n", 0o644)
	d.git(t, "add", "docs/architecture.md", "docs/adr/ADR-001.md")
	d.git(t, "commit", "-q", "-m", "architecture")
	base := strings.TrimSpace(d.git(t, "rev-parse", "HEAD"))
	d.designer(t, intakeBrief("standard_design"))

	// The research pass writes the document its arguments name.
	d.phase(t, "implement", `out=$(printf '%s\n' "$args" | sed -n 's/.*write the research document to \([^,]*\), and no other file.*/\1/p' | head -1)
mkdir -p "$(dirname "$out")"
echo '# Research: the summary is in the run folder' > "$out"
`+handoffDone("Wrote the research.", "[]"))
	// The solution architecture writes the document its arguments name.
	d.phase(t, "solution-architecture", `out=$(printf '%s\n' "$args" | sed -n 's/.*and write it to \([^,]*\), and no other file.*/\1/p' | head -1)
echo '# Solution architecture: no new boundary, no ADR' > "$out"
`+handoffDone("Wrote the architecture.", "[]"))
	// The contract-doc update edits the architecture and writes its summary;
	// on the architecture path, it also writes the ADR the operator agreed to.
	adr := ""
	if path == "architecture" {
		adr = "echo '# ADR-002: export the summary' > docs/adr/ADR-002-export.md\n"
	}
	d.phase(t, "contract-doc-update", `out=$(printf '%s\n' "$args" | sed -n 's/.*write the summary of what changed and why to \([^ ]*\)\.$/\1/p' | head -1)
echo 'Export writes the summary.' >> docs/architecture.md
`+adr+`echo '# Contract changes: the architecture names the export' > "$out"
`+handoffDone("Updated the architecture.", "[]"))
	// The plan cites the approved manifest and names the user guide; the
	// drafter then drafts its issues, from its sha256, and the reviewer
	// passes it. Its first drafts leave out the release-readiness item, which
	// publish.validate refuses (#184).
	backlog, _ := json.Marshal(map[string]any{"source": map[string]string{"kind": "plan", "path": "PLAN_PATH", "sha256": "PLAN_SHA"},
		"items": []any{designItem("a", false)}})
	write(t, filepath.Join(d.stub, "backlog.json"), string(backlog), 0o600)
	write(t, filepath.Join(d.stub, "plan-review.json"), `{"verdict": "pass", "blockers": [], "review": "No Blocker."}`, 0o600)
	d.phase(t, "implementation-plan", `plan=$(printf '%s\n' "$args" | sed -n 's/.*Write the implementation plan for the feature brief [^ ]* to \([^,]*\), and no other file.*/\1/p' | head -1)
ref=$(printf '%s\n' "$args" | sed -n 's/.*contract_manifest: \([^ ]*\)\.$/\1/p' | head -1)
printf -- '---\ncontract_manifest: %s\n---\n# Plan: export the summary\n\n## User guide\n\n- Path: `+"`docs/user-guide.md`"+`\n' "$ref" > "$plan"
sha=$(shasum -a 256 "$plan" | cut -d' ' -f1)
sed -e "s|PLAN_PATH|$plan|g" -e "s|PLAN_SHA|$sha|" "$stub/backlog.json" > "$stub/drafter.json"
`+handoffDone("Wrote the plan.", "[]"))
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	d.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"release"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Stage 4"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/issues", page(`[]`))
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/21\n"})
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/22\n"})
	d.gh.On(t, "issue view", ghtest.Reply{Stdout: `{"body":"","state":"OPEN"}`})

	r := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run", "path="+path, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	if path == "architecture" {
		want(t, r, string(model.ParkTerminal), at+"architecture/architect", "is interactive", "--attach")
		r = d.attach(t, r)
	}
	want(t, r, string(model.ParkTerminal), at+"contracts", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, string(model.ParkApproval), at+"gate", "", "prodcaptain approve")
	data, _ := json.Marshal(r.Park.Data)
	var park struct {
		ManifestSHA256 string `json:"manifest_sha256"`
		Docs           []struct {
			Path    string `json:"path"`
			Changed bool   `json:"changed"`
		} `json:"docs"`
	}
	// The gate lists the changed architecture and, on the architecture path,
	// the new ADR; the unchanged ADR-001 is no contract change.
	wantDocs := []string{"docs/architecture.md"}
	if adr != "" {
		wantDocs = append(wantDocs, "docs/adr/ADR-002-export.md")
	}
	if err := json.Unmarshal(data, &park); err != nil || len(park.Docs) != len(wantDocs) {
		t.Fatalf("the gate waits on %s (%v); want %v, changed", data, err, wantDocs)
	}
	for i, doc := range park.Docs {
		if doc.Path != wantDocs[i] || !doc.Changed {
			t.Errorf("the gate lists %s (changed %v); want %s, changed", doc.Path, doc.Changed, wantDocs[i])
		}
	}
	d.result(t, "approve", r.ID, "--sha256", park.ManifestSHA256, "--wait")
	// The approved manifest records each of them at its sha256.
	manifest, err := os.ReadFile(filepath.Join(d.worktree, "docs", "plans", "export-summary.contracts.json"))
	if err != nil || contract.SHA256(manifest) != park.ManifestSHA256 {
		t.Fatalf("the manifest (%v) is not the one approved, %s", err, park.ManifestSHA256)
	}
	var approved contract.Manifest
	if err := json.Unmarshal(manifest, &approved); err != nil {
		t.Fatal(err)
	}
	for _, p := range wantDocs {
		text, _ := os.ReadFile(filepath.Join(d.worktree, filepath.FromSlash(p)))
		if !slices.ContainsFunc(approved.Docs, func(m contract.ManifestDoc) bool {
			return m.Path == p && m.SHA256 == contract.SHA256(text) && m.Changed
		}) {
			t.Errorf("the approved manifest %s doesn't record %s at its sha256, changed", manifest, p)
		}
	}
	r = d.result(t, "status", r.ID)
	want(t, r, string(model.ParkTerminal), at+"plans/plan", "is interactive", "--attach")
	r = d.attach(t, r)

	// #184: the refused drafts fail the run at its validation, nested in the
	// design, with a resume from the drafter as the next action, never
	// abandon. That resume, with drafts that pass, publishes: only
	// plan-to-issues' steps from prefetch run again, and the design keeps
	// its research, architecture, contracts, plan and plan review.
	redraft := "prodcaptain resume " + r.ID + " --from " + at + "plan-to-issues/drafter"
	want(t, r, runs.Failed, at+"plan-to-issues/validate", "a plan publishes one release-readiness item", redraft)
	if strings.Contains(r.Next, "abandon") {
		t.Errorf("next %q suggests abandon", r.Next)
	}
	plans, _ := filepath.Glob(filepath.Join(d.worktree, "docs/plans/*-export-summary.review.md"))
	if len(plans) != 1 {
		t.Fatalf("reviews = %v; want one", plans)
	}
	planPath := strings.TrimSuffix(plans[0], ".review.md") + ".md"
	planText, _ := os.ReadFile(planPath)
	rel, _ := filepath.Rel(d.worktree, planPath)
	drafts, _ := json.Marshal(map[string]any{"source": map[string]string{"kind": "plan", "path": filepath.ToSlash(rel), "sha256": contract.SHA256(planText)},
		"items": []any{designItem("a", false), designItem("release-1-0", true, "a")}})
	d.designer(t, string(drafts))
	d.result(t, append(strings.Fields(redraft)[1:], "--wait")...)
	r = d.result(t, "status", r.ID)
	want(t, r, runs.Completed, "", "", "")

	if got := d.recorded(t, "phases"); got != phases {
		t.Errorf("phases:\n%s\nwant the research pass, then the interactive steps, each once:\n%s", got, phases)
	}
	launches := d.recorded(t, "launches")
	if strings.Count(launches, "Skill: implementation-plan-review") != 1 || strings.Count(launches, "--json-schema\n") != 4 ||
		strings.Count(launches, "/publish/refused-drafts.md") != 1 {
		t.Errorf("want the intake drafter, one read-only plan review and the backlog drafter twice, the second told the refused drafts' problems; launches:\n%s", launches)
	}
	text, _ := os.ReadFile(plans[0])
	if !strings.HasPrefix(string(text), "---\nplan_sha256: "+contract.SHA256(planText)+"\nverdict: pass\n---\n") {
		t.Errorf("the review is %q; want it bound to the plan's sha256 with verdict pass", text)
	}
	var created []string
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "issue create") {
			created = append(created, strings.SplitN(c.Stdin, "\n", 2)[0])
		}
	}
	if len(created) != 2 || !strings.HasSuffix(created[0], "/a -->") || !strings.HasSuffix(created[1], "/release-1-0 -->") {
		t.Errorf("created %q; want the plan's item, then its release-readiness issue", created)
	}
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside the write built-ins:\n%s", strings.Join(outside, "\n"))
	}
	for _, w := range writes {
		if !strings.HasPrefix(w, "publish.issues: gh issue ") {
			t.Errorf("write %q; want only publish.issues' issue writes", w)
		}
	}
	if head := strings.TrimSpace(d.git(t, "rev-parse", "HEAD")); head != base {
		t.Errorf("HEAD moved from %s to %s; want nothing committed", base, head)
	}
	if d.claimedBy(t) != "" {
		t.Error("the run kept the worktree's claim")
	}
}

// #182: a design whose contract-doc update blocks on a role the profile
// doesn't map continues from its contracts step once the role is mapped,
// with no file edited by hand: resume composes the step's prompt again, with
// the role, and its agent runs again. The run keeps its brief, its research
// and its claim: the research pass and the intake drafter ran once.
func TestDesignRerunsContractsOnceRolesAreMapped(t *testing.T) {
	t.Parallel()
	d := newDelivery(t)
	home := d.envValue("PRODCAPTAIN_HOME")
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}], "canonical_docs": ["docs/user-guide.md"], "plans_dir": "docs/plans", "research_dir": "docs/research"},
  "github": {"repo": "o/r", "base_branch": "main"},
  "checks": [{"id": "ok", "command": "true", "required": true, "timeout_s": 60}]}`, 0o600)
	write(t, filepath.Join(d.worktree, "docs", "architecture.md"), "# Architecture\n", 0o644)
	write(t, filepath.Join(d.worktree, "docs", "journeys.md"), "# Journeys\n", 0o644)
	d.git(t, "add", "docs")
	d.git(t, "commit", "-q", "-m", "docs")
	d.designer(t, intakeBrief("standard_design"))
	d.phase(t, "implement", `out=$(printf '%s\n' "$args" | sed -n 's/.*write the research document to \([^,]*\), and no other file.*/\1/p' | head -1)
mkdir -p "$(dirname "$out")"
echo '# Research: the summary is in the run folder' > "$out"
`+handoffDone("Wrote the research.", "[]"))
	// The update needs the journeys: without the role in its prompt, it
	// blocks; with it, it edits them and writes its summary.
	d.phase(t, "contract-doc-update", `case "$args" in
*"docs/journeys.md"*)
  out=$(printf '%s\n' "$args" | sed -n 's/.*write the summary of what changed and why to \([^ ]*\)\.$/\1/p' | head -1)
  echo 'Operators export the summary.' >> docs/journeys.md
  echo '# Contract changes: the journeys name the export' > "$out"
  `+handoffDone("Updated the journeys.", "[]")+`;;
*)
  printf '%s' '{"status":"blocked","reason":"missing role: user_journey","summary":"no journeys document","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],`+evidence+`}' > "$handoff" ;;
esac
`)

	r := d.result(t, "run", "feature-intake", "goal=Let operators export the summary of a run", "path=standard_design", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, string(model.ParkTerminal), "standard/contracts", "is interactive", "--attach")
	r = d.attach(t, r)
	want(t, r, blocked, "standard/contracts-handoff", "missing role: user_journey", "`prodcaptain resume "+r.ID+"`: step standard/contracts runs again")
	brief, _ := filepath.Glob(filepath.Join(d.worktree, "docs/plans/*.brief.json"))
	research, _ := filepath.Glob(filepath.Join(d.worktree, "docs/research/*-export-summary-design.md"))
	if len(brief) != 1 || len(research) != 1 {
		t.Fatalf("brief %v, research %v; want one each before the block", brief, research)
	}

	// Linked instead, to the project that holds the contracts, the run is
	// offered planning it there with its goal, not Resume, which would run
	// the update again only to be refused here (R2-2).
	holder := t.TempDir()
	hw, _ := json.Marshal(holder)
	write(t, filepath.Join(home, "projects", "design.json"), `{"version": 1, "id": "design", "worktree": `+string(hw)+`, "lifecycle": "active",
  "context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "github": {"repo": "o/design", "base_branch": "main"}}`, 0o600)
	setContracts := func(docs []profile.Doc, link string) {
		t.Helper()
		p, err := profile.Load(home, "demo")
		if err != nil {
			t.Fatal(err)
		}
		if err := profile.SetContracts(home, p, docs, link); err != nil {
			t.Fatal(err)
		}
	}
	setContracts(nil, "design")
	var screen struct {
		Result struct {
			NextStep struct {
				Main struct {
					ID       string            `json:"id"`
					Label    string            `json:"label"`
					Workflow string            `json:"workflow"`
					Values   map[string]string `json:"values"`
					Worktree string            `json:"worktree"`
				} `json:"main"`
			} `json:"next_step"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(d.prodcaptain(t, "status", r.ID, "--graph", "--json")), &screen); err != nil {
		t.Fatal(err)
	}
	if m := screen.Result.NextStep.Main; m.ID != "start" || m.Label != "Plan it in design" || m.Workflow != "feature-intake" || m.Worktree != holder ||
		m.Values["goal"] != "Let operators export the summary of a run" {
		t.Errorf("linked to design, the blocked run's main action is %+v; want Plan it in design with the run's goal", m)
	}

	// The operator maps the role, as onboarding's contract setup does, and
	// resumes: the update runs again with it, and the run goes on to the
	// gate.
	setContracts([]profile.Doc{{Role: "architecture", Path: "docs/architecture.md"}, {Role: "user_journey", Path: "docs/journeys.md"}}, "")
	r = d.result(t, "resume", r.ID, "--wait")
	want(t, r, string(model.ParkTerminal), "standard/contracts", "is interactive", "--attach")
	prompt, err := os.ReadFile(filepath.Join(r.Dir, "prompt.md"))
	if err != nil || !strings.Contains(string(prompt), "docs/journeys.md") {
		t.Fatalf("the update's prompt after the resume (%v) doesn't name the journeys:\n%s", err, prompt)
	}
	r = d.attach(t, r)
	want(t, r, string(model.ParkApproval), "standard/gate", "", "prodcaptain approve")

	if phases := d.recorded(t, "phases"); phases != "implement\ninteractive contract-doc-update\ninteractive contract-doc-update\n" {
		t.Errorf("phases:\n%s\nwant one research pass, and the update twice", phases)
	}
	if launches := d.recorded(t, "launches"); strings.Count(launches, "--json-schema\n") != 1 {
		t.Errorf("want one intake draft; launches:\n%s", launches)
	}
	if again, _ := filepath.Glob(filepath.Join(d.worktree, "docs/plans/*.brief.json")); !slices.Equal(again, brief) {
		t.Errorf("briefs %v after the resume; want %v kept", again, brief)
	}
	if d.claimedBy(t) != r.ID {
		t.Errorf("the worktree's claim is %q's; want the run's, %s", d.claimedBy(t), r.ID)
	}
}

// designItem is a drafted item of the design's plan, PLAN_PATH, as e2eItem.
func designItem(id string, release bool, deps ...string) map[string]any {
	item := e2eItem(id, release, deps...)
	item["source_refs"] = []string{"PLAN_PATH"}
	return item
}

// attach runs prodcaptain resume <id> --attach as a terminal runs it, in a
// session of its own whose controlling terminal is a new pseudo-terminal,
// and gives the run's status once no driver runs it.
func (d delivery) attach(t *testing.T, r result) result {
	t.Helper()
	controller, terminal := openPTY(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := osexec.Command(self, "resume", r.ID, "--attach") // #nosec G204 -- this test binary, as prodcaptain
	cmd.Dir, cmd.Env = d.worktree, d.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, terminal, terminal
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	var out bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, _ = io.Copy(&out, controller)
	}()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = terminal.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err = <-exited:
	case <-time.After(2 * time.Minute):
		_ = cmd.Process.Kill()
		<-exited
		t.Fatal("resume --attach did not exit within 2 minutes")
	}
	select {
	case <-read:
	case <-time.After(2 * time.Second): // a process of the session may hold the terminal
	}
	_ = controller.Close()
	<-read
	if err != nil {
		t.Fatalf("resume --attach: %v\n%s", err, out.String())
	}
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		info, err := runs.Status(r.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Status != runs.Running {
			return d.result(t, "status", r.ID)
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s still runs a minute after the attach", r.ID)
		}
	}
}

// openPTY opens a pseudo-terminal: its controller, which the test reads, and
// its terminal, which the attach process gets.
func openPTY(t *testing.T) (controller, terminal *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	controller = os.NewFile(uintptr(fd), "/dev/ptmx")
	t.Cleanup(func() { _ = controller.Close() })
	for _, req := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(fd, req, 0); err != nil {
			t.Fatal(err)
		}
	}
	var name [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
		t.Fatal(errno)
	}
	terminal, err = os.OpenFile(string(name[:bytes.IndexByte(name[:], 0)]), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return controller, terminal
}
