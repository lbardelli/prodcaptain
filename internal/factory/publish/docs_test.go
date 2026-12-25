package publish

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/steps"
)

// docsSetup is the fixture for doc triage (J6): the profile's docs label is
// docs, which o/r has, and with max set, doc_triage_max_items is max.
func docsSetup(t *testing.T, max int) fixture {
	t.Helper()
	f := setup(t)
	f.docsProfile(t, max)
	return f.withViews(t, func(gh *ghtest.Stub) {
		gh.On(t, "api --include --paginate repos/o/r/labels", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[{"name":"core"},{"name":"docs"}]`})
	})
}

// docsProfile writes the project's profile: its docs label is docs, and with
// max set, doc_triage_max_items is max.
func (f fixture) docsProfile(t *testing.T, max int) {
	t.Helper()
	f.docsProfileWith(t, max, `, "docs_label": "docs"`)
}

// docsProfileWith writes the project's profile with these github fields
// after its repo and base branch.
func (f fixture) docsProfileWith(t *testing.T, max int, github string) {
	t.Helper()
	w, _ := json.Marshal(f.worktree)
	limit := ""
	if max > 0 {
		limit = fmt.Sprintf(`, "doc_triage_max_items": %d`, max)
	}
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"`+github+`}`+limit+`,
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
}

// docRun runs a publication built-in of doc triage, which publishes from
// the docs kind: with.kind docs, the drafter's step named.
func (f fixture) docRun(t *testing.T, name string) steps.Result {
	t.Helper()
	return f.run(t, name, "kind", KindDocs, "drafter", "drafter")
}

func (f fixture) docOK(t *testing.T, name string) map[string]string {
	t.Helper()
	res := f.docRun(t, name)
	if res.Outcome.Status != steps.StatusOK {
		t.Fatalf("%s: %+v; want ok", name, res.Outcome)
	}
	return res.Captures
}

// docItem is a documentation item, with its evidence, from refs.
func docItem(id, title string, refs ...string) draftItem {
	return draftItem{ItemID: id, Kind: KindDocs, Repo: "o/r", Title: title, Body: "## Context\nThe guide is stale.",
		Labels: []string{}, DependsOn: []string{}, SourceRefs: refs, Acceptance: []string{},
		Evidence: []string{"docs/user-guide.md:3 says one thing; cmd/x/main.go:9 does another."}, ContractRefs: []contractRef{}}
}

// docDrafts writes the drafter's answer: these items, from the source
// publish.prefetch captured.
func (f fixture) docDrafts(t *testing.T, captures map[string]string, items ...draftItem) {
	t.Helper()
	data, err := json.Marshal(drafts{Source: source{Kind: KindDocs, Path: captures["source_path"], SHA256: captures["source_sha256"]}, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.runDir, prompt.AnswersDir, DraftsFile), string(data))
}

// P15 (no repeated writes), J6.3: each finding is one issue with its
// factory-doc marker and the docs label. A later triage that finds the same
// document stale, under another item ID, with its title spaced or cased
// otherwise and its sources in another order, reuses that issue, open or
// closed, and creates none.
func TestDocMarkerDedup(t *testing.T) {
	t.Parallel()
	f := docsSetup(t, 0)
	f.issues(t)
	captures := f.docOK(t, PrefetchName)
	// The drafts' source is the GitHub state the drafter reads, hashed as
	// it reads it: a read-only drafter can't hash a file.
	state, err := os.ReadFile(filepath.Join(f.worktree, filepath.FromSlash(captures["source_path"])))
	if err != nil || !strings.HasSuffix(captures["source_path"], "/publish/github/o/r.json") || captures["source_sha256"] != contract.SHA256(state) {
		t.Fatalf("captures = %v (%v); want the source o/r's state with its sha256", captures, err)
	}
	guide := docItem("guide", "Update the guide's install steps", "docs/user-guide.md#install", "cmd/x/main.go")
	readme := docItem("readme", "README names a removed flag", "README.md")
	f.docDrafts(t, captures, guide, readme)
	f.docOK(t, ValidateName)
	for _, it := range f.record(t).Items {
		if !strings.HasPrefix(it.Marker, "<!-- factory-doc: ") || !strings.HasPrefix(it.Body, it.Marker+"\n") {
			t.Errorf("%s: marker %q, body %q; want a factory-doc marker first", it.ItemID, it.Marker, it.Body)
		}
		if strings.Join(it.Labels, ",") != "docs" {
			t.Errorf("%s: labels %v; want the profile's docs label", it.ItemID, it.Labels)
		}
	}
	f.listings(t, 2)
	f.creates(t, 101, 2)
	if got := f.docOK(t, IssuesName); got["created"] != "2" || got["reused"] != "0" {
		t.Fatalf("captures = %v; want both created", got)
	}
	var existing []issue
	for _, c := range f.writes(t) {
		if c.Args[1] != "create" {
			continue
		}
		n, state := 101+len(existing), "OPEN"
		if len(existing) == 1 {
			state = "CLOSED" // the README was fixed, and its issue closed
		}
		existing = append(existing, issue{Number: n, URL: fmt.Sprintf("https://github.com/o/r/issues/%d", n), State: state, Body: c.Stdin})
	}
	if len(existing) != 2 {
		t.Fatalf("created %d issues; want 2", len(existing))
	}
	created := len(f.created(t))

	g := f.newRun(t, "run-2")
	g.issues(t, existing...)
	captures = g.docOK(t, PrefetchName)
	again := docItem("install-steps", "update the guide's  INSTALL steps", "cmd/x/main.go", "docs/user-guide.md#install")
	readmeAgain := docItem("readme-flag", "README names a removed flag", "README.md")
	g.docDrafts(t, captures, again, readmeAgain)
	g.docOK(t, ValidateName)
	g.listings(t, 2, existing...)
	if got := g.docOK(t, IssuesName); got["created"] != "0" || got["reused"] != "2" {
		t.Errorf("captures = %v; want both found by their markers and reused", got)
	}
	if after := len(f.created(t)); after != created {
		t.Errorf("the later triage created %d issues; want none", after-created)
	}
}

// Doc triage adds the docs label to each docs item, so a repository without
// it gets it from publish.structure before the drafter, and the drafts then
// publish: no redraft could do without it. Doc triage places nothing on the
// Project, so the step asks nothing of it, even with one configured.
func TestDocTriageStructure(t *testing.T) {
	t.Parallel()
	f := setup(t)
	w, _ := json.Marshal(f.worktree)
	writeFile(t, filepath.Join(f.home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main", "docs_label": "docs", "project": {"owner": "o", "number": 3}},
  "checks": [{"id": "go-test", "command": "true", "required": true, "timeout_s": 60}]}`)
	f = f.withViews(t, func(gh *ghtest.Stub) {
		page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
		gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
		gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"docs"}]`))
		gh.Once(t, "label create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/labels/docs\n"})
	})
	if got := f.docOK(t, StructureName); got["created"] != "1" {
		t.Errorf("captures = %v; want the docs label created", got)
	}
	for _, c := range f.gh.Calls(t) {
		line := strings.Join(c.Args, " ")
		if strings.HasPrefix(line, "label create") && line != "label create --repo o/r --color ededed --description  -- docs" {
			t.Errorf("gh %s; want only the docs label created", line)
		}
		if strings.HasPrefix(line, "project") || strings.Contains(line, "graphql") {
			t.Errorf("gh %s; want nothing asked of the Project", line)
		}
	}
	f.issues(t)
	captures := f.docOK(t, PrefetchName)
	f.docDrafts(t, captures, docItem("guide", "Update the guide", "docs/user-guide.md"))
	f.docOK(t, ValidateName)
}

// J6.3: every documentation issue carries the profile's docs label, which
// Home counts by, so doc triage writes nothing while the profile names none.
// publish.structure refuses first, and a resume once the label is set
// creates it and goes on. publish.validate refuses too, for a label removed
// after publish.structure ran; its recovery, a new run, sets the label up
// and reads it again, and the drafts then publish.
func TestDocTriageNeedsDocsLabel(t *testing.T) {
	t.Parallel()
	f := docsSetup(t, 0)
	f.docsProfileWith(t, 0, "")
	writes := func() int {
		n := 0
		for _, c := range f.gh.Calls(t) {
			if line := strings.Join(c.Args, " "); strings.HasPrefix(line, "label create") || strings.HasPrefix(line, "issue create") || strings.Contains(line, "--method POST") {
				n++
			}
		}
		return n
	}
	profilePath := filepath.Join(f.home, "projects", "demo.json")
	res := f.docRun(t, StructureName)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "the profile names no docs label (github.docs_label)") ||
		res.Outcome.Next != "set github.docs_label in "+profilePath+", then `prodcaptain resume run-1`" {
		t.Fatalf("publish.structure: %+v; want refused, set the docs label then resume", res.Outcome)
	}
	if n := writes(); n != 0 {
		t.Errorf("%d writes; want none without a docs label", n)
	}
	// The recovery: set it, and resume, which runs the step again.
	f.docsProfile(t, 0)
	f.docOK(t, StructureName)
	f.issues(t)
	captures := f.docOK(t, PrefetchName)
	f.docDrafts(t, captures, docItem("guide", "Update the guide", "docs/user-guide.md"))

	// Removed before publish.validate: refused, with nothing written.
	f.docsProfileWith(t, 0, "")
	res = f.docRun(t, ValidateName)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "the profile names no docs label") ||
		res.Outcome.Next != "set github.docs_label in "+profilePath+", then end the run with `prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`" {
		t.Fatalf("publish.validate: %+v; want refused, set the docs label then a new run", res.Outcome)
	}
	if n := writes(); n != 0 {
		t.Errorf("%d writes; want none without a docs label", n)
	}
	// The recovery: set it, then a new run, whose steps go through.
	f.docsProfile(t, 0)
	f.docOK(t, StructureName)
	f.issues(t)
	captures = f.docOK(t, PrefetchName)
	f.docDrafts(t, captures, docItem("guide", "Update the guide", "docs/user-guide.md"))
	f.docOK(t, ValidateName)
}

// ProdCaptain adds the docs label, so no redraft clears its absence from what
// publish.prefetch read: a profile whose label changed after the prefetch is
// refused before the drafts are read, with a new run as the next action, not
// a resume from the drafter. The new run creates the label, reads it, and
// the drafts then publish.
func TestDocTriageChangedDocsLabel(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.docsProfile(t, 0)
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	f = f.withViews(t, func(gh *ghtest.Stub) {
		gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"docs"}]`))
		gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"docs"}]`))
		gh.Once(t, "label create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/labels/documentation\n"})
		gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"docs"},{"name":"documentation"}]`))
	})
	f.issues(t)
	captures := f.docOK(t, PrefetchName)
	f.docDrafts(t, captures, docItem("guide", "Update the guide", "docs/user-guide.md"))

	f.docsProfileWith(t, 0, `, "docs_label": "documentation"`)
	res := f.docRun(t, ValidateName)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, `o/r had no label "documentation", the profile's docs label, when publish.prefetch read it`) ||
		res.Outcome.Next != "end the run with `prodcaptain abandon run-1`, then run it again with `prodcaptain rerun run-1`" {
		t.Fatalf("publish.validate: %+v; want refused, with a new run as the next action", res.Outcome)
	}
	if _, err := os.Stat(filepath.Join(f.runDir, Dir, RefusalFile)); !os.IsNotExist(err) {
		t.Errorf("%s exists (%v); want no redraft for a label the drafter doesn't choose", RefusalFile, err)
	}
	for _, c := range f.gh.Calls(t) {
		if line := strings.Join(c.Args, " "); strings.HasPrefix(line, "label create") || strings.HasPrefix(line, "issue create") {
			t.Errorf("gh %s; want no write before the new run", line)
		}
	}

	// The recovery: a new run creates the label, reads it, and goes on.
	if got := f.docOK(t, StructureName); got["created"] != "1" {
		t.Errorf("publish.structure: created %s; want the new docs label", got["created"])
	}
	f.issues(t)
	captures = f.docOK(t, PrefetchName)
	f.docDrafts(t, captures, docItem("guide", "Update the guide", "docs/user-guide.md"))
	f.docOK(t, ValidateName)
}

// A repository has the docs label by one rule in every doc-triage step: the
// trimmed name, in any case, as GitHub matches label names, whoever wrote
// it. A repository whose label is Docs, with the profile naming "docs ", gets
// no second label from publish.structure, and passes publish.validate,
// whether ProdCaptain adds the label or the drafter wrote it as docs or "Docs ",
// on a docs item or an issue item; each issue carries the label once, as the
// repository spells it.
func TestDocTriageDocsLabelCase(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.docsProfileWith(t, 0, `, "docs_label": "docs "`)
	f = f.withViews(t, func(gh *ghtest.Stub) {
		gh.On(t, "api --include --paginate repos/o/r/labels", ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: `[{"name":"core"},{"name":"Docs"}]`})
	})
	if got := f.docOK(t, StructureName); got["created"] != "0" {
		t.Errorf("publish.structure: created %s; want none, as o/r has Docs", got["created"])
	}
	f.issues(t)
	captures := f.docOK(t, PrefetchName)
	added := docItem("guide", "Update the guide", "docs/user-guide.md")
	lower := docItem("readme", "README names a removed flag", "README.md")
	lower.Labels = []string{"docs"}
	spaced := docItem("api", "API docs are stale", "docs/api.md")
	spaced.Labels = []string{"Docs ", "core", "docs"}
	bug := docItem("bug", "The CLI contradicts J6", "cmd/x/main.go")
	bug.Kind, bug.Labels, bug.Acceptance = "issue", []string{"docs"}, []string{"The CLI does what J6 says"}
	f.docDrafts(t, captures, added, lower, spaced, bug)
	f.docOK(t, ValidateName)
	want := map[string]string{"guide": "Docs", "readme": "Docs", "api": "Docs,core", "bug": "Docs"}
	for _, it := range f.record(t).Items {
		if got := strings.Join(it.Labels, ","); got != want[it.ItemID] {
			t.Errorf("%s: labels %q; want %q: the docs label once, as o/r spells it", it.ItemID, got, want[it.ItemID])
		}
	}
	f.listings(t, 4)
	f.creates(t, 101, 4)
	if got := f.docOK(t, IssuesName); got["created"] != "4" {
		t.Fatalf("captures = %v; want the four issues created", got)
	}
	var creates []string
	for _, c := range f.writes(t) {
		line := strings.Join(c.Args, " ")
		creates = append(creates, line)
		var docs []string
		for i, a := range c.Args {
			if a == "--label" && i+1 < len(c.Args) && strings.EqualFold(strings.TrimSpace(c.Args[i+1]), "docs") {
				docs = append(docs, c.Args[i+1])
			}
		}
		if !strings.HasPrefix(line, "issue create --repo o/r") || !slices.Equal(docs, []string{"Docs"}) {
			t.Errorf("gh %q; want an issue created with the docs label once, as Docs", c.Args)
		}
	}
	if len(creates) != 4 {
		t.Errorf("writes %q; want the four issues created, and no label created", creates)
	}
}

// doc_triage_max_items bounds one triage's writes (J6.3): drafts over it are
// refused before any write, with a resume from the drafter as the next
// action, and the drafter is told the limit. Without the setting it is 20.
func TestDocTriageMaxItems(t *testing.T) {
	t.Parallel()
	f := docsSetup(t, 2)
	f.issues(t)
	captures := f.docOK(t, PrefetchName)
	if captures["max_items"] != "2" {
		t.Errorf("max_items = %q; want the profile's 2", captures["max_items"])
	}
	items := []draftItem{docItem("a", "Doc a", "a.md"), docItem("b", "Doc b", "b.md"), docItem("c", "Doc c", "c.md")}
	f.docDrafts(t, captures, items...)
	res := f.docRun(t, ValidateName)
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "3 documentation items exceed doc_triage_max_items 2") {
		t.Fatalf("validate: %+v; want the limit refused", res.Outcome)
	}
	// A doc triage has no plan: the resume drafts again from the drafter.
	if next := res.Outcome.Next; !strings.Contains(next, "prodcaptain resume run-1 --from drafter") || strings.Contains(next, "plan") {
		t.Errorf("next = %q; want a resume from the drafter, with no word of a plan", next)
	}
	if res := f.docRun(t, IssuesName); res.Outcome.Status != steps.StatusFailed {
		t.Errorf("issues after a refusal: %+v; want no publication", res.Outcome)
	}
	if w := f.writes(t); len(w) > 0 {
		t.Errorf("refused drafts wrote to GitHub: %+v", w)
	}
	// An item with no evidence is refused too (J6.2).
	bare := docItem("b", "Doc b", "b.md")
	bare.Evidence = []string{}
	f.docDrafts(t, captures, items[0], bare)
	if res := f.docRun(t, ValidateName); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "$.items[1].evidence: must not be empty for a docs item") {
		t.Errorf("validate: %+v; want the item without evidence refused", res.Outcome)
	}
	// Either recovery the refusal names clears it: drafts within the limit,
	// or the limit raised in the profile, validated again by the resume.
	f.docDrafts(t, captures, items[:2]...)
	f.docOK(t, ValidateName)
	f.docsProfile(t, 3)
	f.docDrafts(t, captures, items...)
	f.docOK(t, ValidateName)

	// Without doc_triage_max_items, 20.
	d := docsSetup(t, 0)
	d.issues(t)
	captures = d.docOK(t, PrefetchName)
	if captures["max_items"] != fmt.Sprint(DefaultDocTriageMaxItems) {
		t.Errorf("max_items = %q; want %d", captures["max_items"], DefaultDocTriageMaxItems)
	}
	var many []draftItem
	for i := range DefaultDocTriageMaxItems + 1 {
		many = append(many, docItem(fmt.Sprintf("d%d", i), fmt.Sprintf("Doc %d", i), fmt.Sprintf("d%d.md", i)))
	}
	d.docDrafts(t, captures, many...)
	if res := d.docRun(t, ValidateName); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "21 documentation items exceed doc_triage_max_items 20") {
		t.Errorf("validate: %+v; want 21 items refused", res.Outcome)
	}
	d.docDrafts(t, captures, many[:DefaultDocTriageMaxItems]...)
	d.docOK(t, ValidateName)
}
