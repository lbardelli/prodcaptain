package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// profileAt writes the profile id at home, at worktree, with the context given.
func profileAt(t *testing.T, home, id, worktree, context string) {
	t.Helper()
	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", id+".json"), `{"version": 1, "id": "`+id+`", "worktree": `+string(w)+`,
  "context": `+context+`, "github": {"repo": "o/`+id+`", "base_branch": "main"}}`)
}

// #182, J2.1: contract.roles blocks a run whose profile maps no contract
// role and links no project, with Set up contracts, by onboard-project, as
// its action, and the resume that keeps the run. Once the roles are mapped,
// it passes, and so does the resume it named.
func TestRolesBlockUntilMapped(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	profileAt(t, x.home, "demo", x.worktree, `{"docs": []}`)
	res := x.run(t, RolesName)
	says(t, "no roles", res, steps.StatusBlocked, "maps no contract documents", "context.contracts_project", SetupLabel, "`prodcaptain run onboard-project`", "`prodcaptain resume run-1`")
	park, ok := res.Output.(SetupPark)
	if !ok || park.ContractSetup == nil || park.ContractSetup.Workflow != OnboardWorkflow || park.ContractSetup.Linked {
		t.Fatalf("output %#v; want the setup by onboard-project, in this project", res.Output)
	}

	profileAt(t, x.home, "demo", x.worktree, `{"docs": [{"role": "architecture", "path": "`+arch+`"}]}`)
	res = x.run(t, RolesName)
	if res.Outcome.Status != steps.StatusOK || res.Captures["project"] != "demo" || res.Captures["linked"] != "false" {
		t.Fatalf("once mapped: %+v, %v; want ok, in demo, not linked", res.Outcome, res.Captures)
	}
}

// #182: a project whose profile links the one holding its contracts reads
// them there: contract.roles passes on the holder's roles, and contract.check
// reads the cited document in the holder's checkout, approved by the
// holder's approvals. One not approved there is approved in that project,
// never by an approve-contracts run of this one. A holder that maps no role
// blocks the run, its setup in the holder.
func TestLinkedContracts(t *testing.T) {
	t.Parallel()
	x := setup(t, false)
	design := setup(t, false)
	profileAt(t, x.home, "design", design.worktree, `{"docs": [{"role": "architecture", "path": "`+arch+`"}]}`)
	profileAt(t, x.home, "demo", x.worktree, `{"docs": [], "contracts_project": "design"}`)
	if res := x.run(t, RolesName); res.Outcome.Status != steps.StatusOK || res.Captures["project"] != "design" || res.Captures["linked"] != "true" {
		t.Fatalf("linked: %+v, %v; want ok, from design", res.Outcome, res.Captures)
	}

	// The design checkout's architecture differs from the code checkout's:
	// the cite is checked against design's.
	design.write(t, arch, "the design's architecture\n")
	body := "## Contract refs\n- architecture `" + arch + "` sha256:" + design.sha(t, arch) + "\n"
	data, _ := json.Marshal(fetch.Issue{Number: 7, Title: "t", Body: body, URL: "u", Labels: []fetch.Label{}})
	writeFile(t, filepath.Join(x.runDir, fetch.IssueFile), string(data))
	res := x.run(t, CheckName)
	says(t, "unapproved in design", res, steps.StatusBlocked, "the cited contract "+arch+" is not approved", "design",
		"`prodcaptain run approve-contracts for=run-1` there, which then continues this run")
	// R4-1: the park keeps design's document apart, for design's review of
	// it for run-1, which no approve-contracts run of demo approves.
	if out := res.Output.(*CheckOutput); len(out.Approve) != 0 || !slices.Equal(out.Linked, []string{arch}) {
		t.Errorf("approve %v, linked %v; want design's architecture linked, none to approve here", out.Approve, out.Linked)
	}
	var parkData any
	text, _ := json.Marshal(res.Output)
	_ = json.Unmarshal(text, &parkData)
	park := &model.Park{Kind: model.ParkBlocked, Step: "contract", Reason: res.Outcome.Reason, Next: res.Outcome.Next, Data: parkData}
	if len(Approvable(park)) != 0 || !slices.Equal(Linked(park), []string{arch}) {
		t.Fatalf("Approvable %v, Linked %v; want design's architecture linked", Approvable(park), Linked(park))
	}
	x.park(t, park)
	y := x
	y.worktree, y.runDir = design.worktree, filepath.Join(x.home, "runs", "design", "run-2")
	run, _ := json.Marshal(runs.Run{ID: "run-2", Workflow: ApproveWorkflow, Project: "design", Worktree: design.worktree})
	writeFile(t, filepath.Join(y.runDir, runs.RunFile), string(run))
	for _, name := range []string{"approval", "contract-manifest"} {
		schema, err := os.ReadFile(filepath.Join(x.runDir, stateio.SnapshotDir, "schemas", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(y.runDir, stateio.SnapshotDir, "schemas", name+".json"), string(schema))
	}
	if m := y.run(t, ManifestName, "chosen", "true", "for", "run-1"); m.Outcome.Status != steps.StatusOK || m.Captures["documents"] != arch {
		t.Fatalf("design's manifest for=run-1: %+v; want design's architecture", m)
	}
	// A run of a project whose contracts design doesn't hold is refused.
	profileAt(t, x.home, "demo", x.worktree, `{"docs": []}`)
	says(t, "for= a run of an unlinked project", y.run(t, ManifestName, "chosen", "true", "for", "run-1"), steps.StatusFailed, "whose contracts design doesn't hold")
	profileAt(t, x.home, "demo", x.worktree, `{"docs": [], "contracts_project": "design"}`)

	// Approved in design's approvals, it passes; an approval in this
	// project's own approvals counts for nothing.
	x.write(t, arch, "the design's architecture\n")
	rec := x.approval(t, false, nil, arch)
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("approved only in demo: %+v; want blocked", res.Outcome)
	}
	there := ApprovalsDir(x.home, "design")
	for _, f := range []string{rec, strings.TrimSuffix(rec, ".json") + ".artifact"} {
		if err := os.MkdirAll(there, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(f, filepath.Join(there, filepath.Base(f))); err != nil {
			t.Fatal(err)
		}
	}
	if res := x.run(t, CheckName); res.Outcome.Status != steps.StatusOK {
		t.Fatalf("approved in design: %+v; want ok", res.Outcome)
	}
	// R4-1: changed in design while the implementer worked, the document goes
	// back to its revision. Approving the new one there wouldn't let the
	// commit through, so its approval isn't offered.
	design.write(t, arch, "the design's architecture, v2\n")
	res = x.run(t, CheckName, "implemented", "true")
	says(t, "changed in design", res, steps.StatusBlocked, "the contract "+arch+" changed while the implementer worked")
	if out := res.Output.(*CheckOutput); len(out.Linked) != 0 || strings.Contains(res.Outcome.Next, "for=run-1") {
		t.Errorf("linked %v, next %q; want no approval offered for the drifted document", out.Linked, res.Outcome.Next)
	}
	design.write(t, arch, "the design's architecture\n")

	profileAt(t, x.home, "design", design.worktree, `{"docs": []}`)
	res = x.run(t, RolesName)
	says(t, "the holder maps none", res, steps.StatusBlocked, "design, which holds the contracts of demo, maps no contract documents")
	if park, _ := res.Output.(SetupPark); park.ContractSetup == nil || !park.ContractSetup.Linked || park.ContractSetup.Worktree != design.worktree {
		t.Errorf("output %#v; want the setup in design's checkout", res.Output)
	}
}
