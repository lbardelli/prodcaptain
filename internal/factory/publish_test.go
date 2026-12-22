package factory_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

// Plan to backlog (J7) end to end: the stub drafter answers with
// $stub/drafter.json, and the issues go to the recording gh.

const (
	e2ePlan   = "docs/plans/plan.md"
	e2eReview = "docs/plans/plan.review.md"
	e2eText   = "# A plan\n\n## User guide\n\n- Path: `docs/user-guide.md`\n"
)

// newPublication is a delivery project whose profile has a Project, with a
// reviewed plan, and labels, milestones, no issues and a Project that gh
// gives. The drafter drafts the items given.
func newPublication(t *testing.T, review string, items ...map[string]any) delivery {
	t.Helper()
	d := newDelivery(t)
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main", "project": {"owner": "o", "number": 3}},
  "checks": [{"id": "ok", "command": "true", "required": true, "timeout_s": 60}]}`, 0o600)
	sum := sha256.Sum256([]byte(e2eText))
	sha := hex.EncodeToString(sum[:])
	write(t, filepath.Join(d.worktree, e2ePlan), e2eText, 0o644)
	if review == "" {
		review = sha
	}
	write(t, filepath.Join(d.worktree, e2eReview), "---\nplan_sha256: "+review+"\nverdict: pass\n---\n", 0o644)
	answer, _ := json.Marshal(map[string]any{"source": map[string]string{"kind": "plan", "path": e2ePlan, "sha256": sha}, "items": items})
	d.designer(t, string(answer))

	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	d.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"release"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[{"title":"Stage 4"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/issues", page(`[]`))
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/21\n"})
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/22\n"})
	d.gh.On(t, "issue view", ghtest.Reply{Stdout: `{"body":"","state":"OPEN"}`})
	d.gh.On(t, "project item-list 3 --owner o", ghtest.Reply{Stdout: `{"items":[]}`})
	d.gh.On(t, "project item-add 3 --owner o", ghtest.Reply{Stdout: `{"id":"I1"}`})
	d.gh.On(t, "project view 3 --owner o", ghtest.Reply{Stdout: `{"id":"P1"}`})
	d.gh.On(t, "project field-list 3 --owner o", ghtest.Reply{Stdout: `{"fields":[{"id":"F1","name":"Status","options":[{"id":"O1","name":"Backlog"}]}]}`})
	return d
}

// e2eItem is a drafted item; a release-readiness one when release. Its body
// is one line: the stub echoes the answer, and sh's echo would turn \n into a
// line break.
func e2eItem(id string, release bool, deps ...string) map[string]any {
	labels, acceptance := []string{"core"}, []string{"It works.", publish.GuideCriterion("docs/user-guide.md") + "."}
	if release {
		labels, acceptance = []string{"release"}, []string{"The release owner approved the candidate."}
	}
	if deps == nil {
		deps = []string{}
	}
	return map[string]any{"item_id": id, "kind": "issue", "repo": "o/r", "title": "Do " + id, "body": "Work on " + id + ".",
		"labels": labels, "milestone": "Stage 4", "depends_on": deps, "source_refs": []string{e2ePlan},
		"acceptance": acceptance, "evidence": []string{}, "contract_refs": []any{}}
}

// J7.1–J7.3: a reviewed plan's drafts are validated, its issues created
// once each and linked, and placed in the Project; the drafter ran
// read-only, and only publish.issues and publish.place wrote to GitHub (P6).
func TestPlanToIssues(t *testing.T) {
	t.Parallel()
	d := newPublication(t, "", e2eItem("a", false), e2eItem("release-1-0", true, "a"))
	r := d.result(t, "run", "plan-to-issues", "plan="+e2ePlan, "review="+e2eReview, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")

	if launches := d.recorded(t, "launches"); strings.Count(launches, "--json-schema\n") != 1 || !strings.Contains(launches, "Skill: plan-to-issues") {
		t.Errorf("the drafter was not one read-only Claude launch of plan-to-issues:\n%s", launches)
	}
	var created []string
	for _, c := range d.gh.Calls(t) {
		if strings.HasPrefix(strings.Join(c.Args, " "), "issue create") {
			created = append(created, strings.SplitN(c.Stdin, "\n", 2)[0])
		}
	}
	if len(created) != 2 || !strings.HasSuffix(created[0], "/a -->") || !strings.HasSuffix(created[1], "/release-1-0 -->") {
		t.Errorf("created %q; want a, then the release-readiness issue", created)
	}
	l, err := publish.ReadLedger(r.Dir)
	if err != nil || l.Partial || len(l.Items) != 2 {
		t.Errorf("ledger = %+v (%v); want both items, complete", l, err)
	}
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside the write built-ins:\n%s", strings.Join(outside, "\n"))
	}
	for _, w := range []string{"publish.issues: gh issue create", "publish.issues: gh issue edit", "publish.place: gh project item-add", "publish.place: gh project item-edit"} {
		if !slices.ContainsFunc(writes, func(s string) bool { return strings.HasPrefix(s, w) }) {
			t.Errorf("no write %q was recorded; writes:\n%s", w, strings.Join(writes, "\n"))
		}
	}
}

// J7.1: a plan whose review names another revision parks the run as stale
// before the drafter runs, and nothing is written.
func TestPlanToIssuesStalePlan(t *testing.T) {
	t.Parallel()
	d := newPublication(t, strings.Repeat("0", 64), e2eItem("a", false), e2eItem("release-1-0", true, "a"))
	r := d.result(t, "run", "plan-to-issues", "plan="+e2ePlan, "review="+e2eReview, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, blocked, "prefetch", "the plan is stale", "prodcaptain resume")
	if launches := d.recorded(t, "launches"); strings.Contains(launches, "--json-schema") {
		t.Errorf("the drafter ran on a stale plan:\n%s", launches)
	}
	if writes, _ := d.writes(t, r); len(writes) > 0 {
		t.Errorf("a stale plan wrote:\n%s", strings.Join(writes, "\n"))
	}
}
