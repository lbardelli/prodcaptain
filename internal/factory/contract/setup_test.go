package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/factory/fetch"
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
	says(t, "unapproved in design", res, steps.StatusBlocked, "the cited contract "+arch+" is not approved", "design", "run approve-contracts documents="+arch+"` there")
	if strings.Contains(res.Outcome.Next, "for=run-1") {
		t.Errorf("next %q; want no approve-contracts run of this project", res.Outcome.Next)
	}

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

	profileAt(t, x.home, "design", design.worktree, `{"docs": []}`)
	res = x.run(t, RolesName)
	says(t, "the holder maps none", res, steps.StatusBlocked, "design, which holds the contracts of demo, maps no contract documents")
	if park, _ := res.Output.(SetupPark); park.ContractSetup == nil || !park.ContractSetup.Linked || park.ContractSetup.Worktree != design.worktree {
		t.Errorf("output %#v; want the setup in design's checkout", res.Output)
	}
}
