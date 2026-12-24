package publish

import (
	"path/filepath"
	"slices"
	"testing"
)

// #190: a run's result is read from the files it already has, those of runs
// completed before PlacementFile existed included: each item with its status
// in the ledger, the ones still missing, the release-readiness item as the
// operator's, what publish.structure created by repository or Project, and
// publish.place's result from its step output, wherever the workflow nests it.
func TestReadResult(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, ok, err := ReadResult(dir); ok || err != nil {
		t.Fatalf("an empty run folder: ok %v, %v; want no result", ok, err)
	}
	writeFile(t, filepath.Join(dir, Dir, PublicationFile), `{"source": {"kind": "plan", "path": "p.md", "sha256": "x"}, "binding": null, "items": [
		{"item_id": "api", "repo": "o/r", "marker": "<!-- factory-item: a/api -->", "title": "Build the API", "body": "", "labels": ["feature"], "milestone": null, "depends_on": []},
		{"item_id": "docs", "repo": "o/d", "marker": "<!-- factory-item: a/docs -->", "title": "Write the docs", "body": "", "labels": [], "milestone": null, "depends_on": []},
		{"item_id": "release-p", "repo": "o/r", "marker": "<!-- factory-item: a/release-p -->", "title": "Verify release readiness", "body": "", "labels": ["release"], "milestone": null, "depends_on": ["api"]}]}`)
	writeFile(t, filepath.Join(dir, Dir, LedgerFile), `{"partial": true, "warnings": ["w"], "items": [
		{"item_id": "api", "marker": "<!-- factory-item: a/api -->", "status": "created", "url": "https://github.com/o/r/issues/5", "missing": []},
		{"item_id": "docs", "marker": "<!-- factory-item: a/docs -->", "status": "reused", "url": "https://github.com/o/d/issues/2", "missing": []},
		{"item_id": "release-p", "marker": "<!-- factory-item: a/release-p -->", "status": "failed", "url": null, "missing": ["api"]}]}`)
	writeFile(t, filepath.Join(dir, Dir, StructureFile), `{"created": ["label \"release\" in o/r", "milestone \"Phase \\\"1\\\"\" in o/d",
		"label \"x\" in o/r", "Status option \"Backlog\" in Project 3 of o", "something else"]}`)
	writeFile(t, filepath.Join(dir, "steps", "architecture", "publication", "place", "output.json"), `{"added": "2", "result": "placed", "status_set": "2"}`)

	r, ok, err := ReadResult(dir)
	if err != nil || !ok {
		t.Fatalf("ok %v, %v", ok, err)
	}
	if r.Kind != KindPlan || r.Created != 1 || r.Reused != 1 || r.Failed != 1 || r.Pending != 0 {
		t.Errorf("kind %q, counts %d/%d/%d/%d; want plan, 1 created, 1 reused, 1 failed", r.Kind, r.Created, r.Reused, r.Failed, r.Pending)
	}
	if got := r.Issues[1]; got.Number != 2 || got.Repo != "o/d" || got.Title != "Write the docs" || got.Operator {
		t.Errorf("docs issue %+v", got)
	}
	missing := r.Missing()
	if len(missing) != 1 || missing[0].ItemID != "release-p" || !slices.Equal(missing[0].Missing, []string{"api"}) {
		t.Errorf("missing %+v; want the release item, with its unlinked dependency", missing)
	}
	if mine := r.Operator(); len(mine) != 1 || mine[0].ItemID != "release-p" {
		t.Errorf("the operator's %+v; want the release-readiness item", mine)
	}
	want := []ResultSetup{
		{Where: "o/r", Labels: []string{"release", "x"}, Milestones: []string{}, StatusOptions: []string{}},
		{Where: "o/d", Labels: []string{}, Milestones: []string{`Phase "1"`}, StatusOptions: []string{}},
		{Where: "Project 3 of o", Labels: []string{}, Milestones: []string{}, StatusOptions: []string{"Backlog"}},
	}
	if !slices.EqualFunc(r.Setup, want, func(a, b ResultSetup) bool {
		return a.Where == b.Where && slices.Equal(a.Labels, b.Labels) && slices.Equal(a.Milestones, b.Milestones) && slices.Equal(a.StatusOptions, b.StatusOptions)
	}) {
		t.Errorf("setup %+v; want %+v", r.Setup, want)
	}
	if r.Placed != "placed" || r.Project != nil {
		t.Errorf("placed %q, project %+v; want placed from the step's output, with no Project recorded", r.Placed, r.Project)
	}
	if !slices.Equal(r.Warnings, []string{"w"}) {
		t.Errorf("warnings %v", r.Warnings)
	}
	if got := IssueRef(r.Issues[0], "o/r") + " " + IssueRef(r.Issues[1], "o/r") + " " + IssueRef(r.Issues[2], "o/r"); got != "#5 o/d#2 release-p" {
		t.Errorf("refs %q", got)
	}
}
