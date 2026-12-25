package factory_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

// Doc triage (J6) end to end: the stub drafter answers with
// $stub/drafter.json, and the issues go to the recording gh.

// newDocTriage is a delivery project whose profile's docs label is docs,
// with labels and no issues that gh gives, and a drafter that drafts the
// items given.
func newDocTriage(t *testing.T, items ...map[string]any) delivery {
	t.Helper()
	d := newDelivery(t)
	w, _ := json.Marshal(d.worktree)
	write(t, filepath.Join(d.envValue("PRODCAPTAIN_HOME"), "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`, "lifecycle": "active",
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main", "docs_label": "docs"},
  "checks": [{"id": "ok", "command": "true", "required": true, "timeout_s": 60}]}`, 0o600)
	// The drafter can't know the run's folder: publish.validate takes any
	// docs source, and the prompt names the one prefetch read.
	answer, _ := json.Marshal(map[string]any{"source": map[string]string{"kind": "docs", "path": ".prodcaptain/runs/r/publish/github/o/r.json", "sha256": strings.Repeat("0", 64)},
		"items": items})
	d.designer(t, string(answer))
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	// The repository lacks the docs label until publish.structure creates it.
	d.gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
	d.gh.Once(t, "label create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/labels/docs\n"})
	d.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"docs"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[]`))
	d.gh.On(t, "api --include --paginate repos/o/r/issues", page(`[]`))
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/31\n"})
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/32\n"})
	d.gh.On(t, "issue view", ghtest.Reply{Stdout: `{"body":"","state":"OPEN"}`})
	return d
}

// docItem is a drafted documentation item, with its evidence.
func docItem(id, title, ref string) map[string]any {
	return map[string]any{"item_id": id, "kind": "docs", "repo": "o/r", "title": title, "body": "The document is stale.",
		"labels": []string{}, "milestone": nil, "depends_on": []string{}, "source_refs": []string{ref},
		"acceptance": []string{}, "evidence": []string{ref + " says one thing; a.txt says another."}, "contract_refs": []any{}}
}

// J6.1–J6.3: doc triage runs while another run holds the worktree's claim,
// and takes none. Its drafter reads, told the source and the limit, and
// each finding is one issue, with its factory-doc marker and the docs label,
// which publish.structure created first. Only those write built-ins wrote to
// GitHub (P6), and the worktree is unchanged.
func TestDocTriage(t *testing.T) {
	t.Parallel()
	d := newDocTriage(t, docItem("guide", "Update the install steps", "docs/user-guide.md"), docItem("readme", "README names a removed flag", "README.md"))
	gitDir := filepath.Join(d.worktree, ".git")
	if err := claim.Take(gitDir, "edit-run", claim.Self()); err != nil {
		t.Fatal(err)
	}
	head := d.git(t, "rev-parse", "HEAD")
	r := d.result(t, "run", "doc-triage", "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")
	if owner := d.claimedBy(t); owner != "edit-run" {
		t.Errorf("the claim is %q's; want the edit run's still", owner)
	}
	if _, err := claim.Release(gitDir, "edit-run"); err != nil {
		t.Fatal(err)
	}

	launches := d.recorded(t, "launches")
	for _, w := range []string{"Skill: project-status-doc-triage", "Role: drafter\nPermission class: read-only\n",
		"{kind: docs, path: .prodcaptain/runs/" + r.ID + "/publish/github/o/r.json, sha256: ", "Draft at most 20 items",
		// Each rule publish.validate applies per kind reaches the drafter.
		"An item of kind issue, for code that contradicts an approved journey, needs at least one acceptance criterion"} {
		if !strings.Contains(launches, w) {
			t.Errorf("the drafter's launch lacks %q:\n%s", w, launches)
		}
	}
	var created []string
	for _, c := range d.gh.Calls(t) {
		if args := strings.Join(c.Args, " "); strings.HasPrefix(args, "issue create") {
			created = append(created, strings.SplitN(c.Stdin, "\n", 2)[0])
			if !strings.HasSuffix(args, "--label docs") {
				t.Errorf("gh %s; want the docs label", args)
			}
		}
	}
	if len(created) != 2 || !strings.HasPrefix(created[0], "<!-- factory-doc: ") || !strings.HasPrefix(created[1], "<!-- factory-doc: ") {
		t.Errorf("created %q; want two issues, each with its factory-doc marker", created)
	}
	if l, err := publish.ReadLedger(r.Dir); err != nil || l.Partial || len(l.Items) != 2 {
		t.Errorf("ledger = %+v (%v); want both items, complete", l, err)
	}
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside the write built-ins:\n%s", strings.Join(outside, "\n"))
	}
	wantWrites := []string{"publish.structure: gh label create --repo o/r --color ededed --description  -- docs",
		"publish.issues: gh issue create", "publish.issues: gh issue create"}
	if len(writes) != len(wantWrites) || slices.ContainsFunc(wantWrites, func(w string) bool {
		return !slices.ContainsFunc(writes, func(s string) bool { return strings.HasPrefix(s, w) })
	}) {
		t.Errorf("writes:\n%s\nwant the docs label publish.structure created, and publish.issues' two creates", strings.Join(writes, "\n"))
	}
	if got := d.git(t, "status", "--porcelain", "--untracked-files=all"); got != "" || d.git(t, "rev-parse", "HEAD") != head {
		t.Errorf("git status = %q, HEAD %s; want the worktree unchanged at %s", got, d.git(t, "rev-parse", "HEAD"), head)
	}
}

// P6: the doc triage role runs read-only, as the drafter's read-only
// launch, and one that writes the worktree fails the run before anything is
// published.
func TestDocTriageRoleReadOnly(t *testing.T) {
	t.Parallel()
	t.Run("launches the drafter read-only", func(t *testing.T) {
		t.Parallel()
		d := newDocTriage(t, docItem("guide", "Update the install steps", "docs/user-guide.md"))
		r := d.result(t, "run", "doc-triage", "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
		want(t, r, runs.Completed, "", "", "")
		launches := d.recorded(t, "launches")
		if n := strings.Count(launches, "--json-schema\n"); n != 1 {
			t.Errorf("%d read-only launches; want the drafter's one:\n%s", n, launches)
		}
		for _, w := range []string{"--tools\nRead,Grep,Glob\n", "--no-session-persistence\n", "Write no file."} {
			if !strings.Contains(launches, w) {
				t.Errorf("the drafter's command line lacks %q:\n%s", w, launches)
			}
		}
		if strings.Contains(launches, "acceptEdits") {
			t.Errorf("the drafter may edit:\n%s", launches)
		}
	})

	t.Run("fails a drafter that writes", func(t *testing.T) {
		t.Parallel()
		d := newDocTriage(t, docItem("guide", "Update the install steps", "docs/user-guide.md"))
		// The stub drafter writes a.txt before it answers.
		stub := filepath.Join(d.stub, "claude")
		if err := os.Rename(stub, stub+"-reads"); err != nil {
			t.Fatal(err)
		}
		write(t, stub, "#!/bin/sh\nif printf '%s\\n' \"$@\" | grep -qx -- --json-schema; then echo wrote > a.txt; fi\nexec "+quote(stub+"-reads")+" \"$@\"\n", 0o755)
		r := d.result(t, "run", "doc-triage", "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
		want(t, r, runs.Failed, "drafter", "permission_violation", "")
		writes, _ := d.writes(t, r)
		if slices.ContainsFunc(writes, func(w string) bool { return strings.Contains(w, "issue create") }) {
			t.Errorf("a drafter that wrote led to issues:\n%s", strings.Join(writes, "\n"))
		}
	})
}
