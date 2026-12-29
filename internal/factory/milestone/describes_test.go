package milestone

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/steps"
)

// archBase is the architecture on the base branch, as the project approved
// it, with a part a round marked to be filled in later.
const archBase = "# Architecture\n\n## Components\n\n### Cache\n\nThe cache keeps reads.\n\n<!-- prodcaptain:later timings -->\nTo be filled in by #3: the timings.\n<!-- prodcaptain:end timings -->\n\n## Technology set\n\n- Go: the core.\n\n## Production requirements\n\n| Requirement | Threshold |\n|---|---|\n| Reads | 10 ms |\n\n## Security\n\n- SEC-1: no secret in logs.\n"

// TestDescribes: an edit of the architecture merges under ADR-027's rule only
// when it adds lines, outside the Security, Technology set and Production
// requirements sections, none of them a # or ## heading, a prodcaptain:
// marker or a line that names a SEC-<n>; inside a marked part, any line may
// change. Anything else, or text it can't read, is refused, saying why.
func TestDescribes(t *testing.T) {
	t.Parallel()
	add := func(after, lines string) string { return strings.Replace(archBase, after, after+lines, 1) }
	for _, tt := range []struct {
		name, text, want string
	}{
		{"a paragraph added", add("The cache keeps reads.\n", "\nIt keeps them for an hour, as #3 delivers.\n"), ""},
		{"a ### heading added", add("The cache keeps reads.\n", "\n### Eviction\n\nThe oldest read goes first.\n"), ""},
		{"the marked part filled in", strings.Replace(archBase, "To be filled in by #3: the timings.", "Reads take 3 ms.", 1), ""},
		{"filled in and a line added", strings.Replace(add("The cache keeps reads.\n", "It is local.\n"), "To be filled in by #3: the timings.", "Reads take 3 ms.", 1), ""},
		{"nothing changed", archBase, ""},
		{"a line changed", strings.Replace(archBase, "The cache keeps reads.", "The cache keeps every read.", 1), "changes or removes a line"},
		{"a line removed", strings.Replace(archBase, "The cache keeps reads.\n\n", "", 1), "changes or removes a line"},
		{"a ## heading added", add("The cache keeps reads.\n", "\n## Caching\n"), "adds a # or ## heading"},
		{"a setext heading added", add("The cache keeps reads.\n", "Caching\n=======\n"), "adds a # or ## heading"},
		{"a line that names a SEC rule", add("The cache keeps reads.\n", "It meets SEC-1.\n"), "names a security rule"},
		{"a marker added", add("The cache keeps reads.\n", "<!-- prodcaptain:later more -->\nx\n<!-- prodcaptain:end more -->\n"), "marked part"},
		{"a marker line added in text", add("The cache keeps reads.\n", "<!-- prodcaptain:note -->\n"), "prodcaptain: marker"},
		{"a marked part removed", strings.Replace(strings.Replace(archBase, "<!-- prodcaptain:later timings -->\n", "", 1), "<!-- prodcaptain:end timings -->\n", "", 1), "marked part"},
		{"a technology added", add("- Go: the core.\n", "- Lima: the project runtime.\n"), "under the ## Technology set heading"},
		{"a requirement added", add("| Reads | 10 ms |\n", "| Writes | 20 ms |\n"), "under the ## Production requirements heading"},
		{"a security line added", archBase + "- Logs rotate daily.\n", "under the ## Security heading"},
		{"an unreadable marked part", strings.Replace(archBase, "<!-- prodcaptain:end timings -->\n", "", 1), "can't be read"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := Describes(archBase, tt.text)
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("Describes = %v, want nil: it only describes its issue", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("Describes = %v, want an error saying %q", err, tt.want)
			}
		})
	}
	// A heading in fenced code is not one: a line added after a fenced
	// "## Security" is still under Components, where the fence is.
	fenced := strings.Replace(archBase, "## Technology set\n", "```\n## Security\n```\n\n## Technology set\n", 1)
	if err := Describes(fenced, strings.Replace(fenced, "## Security\n```\n", "## Security\n```\nAdded.\n", 1)); err != nil {
		t.Errorf("Describes with a fenced heading = %v, want nil: a heading in fenced code is not one", err)
	}
}

// describedRound is a fixture whose base branch has the architecture,
// approved at its revision there, and whose round changed nothing, approved
// on the lists the operator accepted, with no gate (J3b.8): an issue's pull
// request then edits it.
func describedRound(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, roundDocs, nil)
	f.schemas(t, "approval", "contract-manifest")
	files := map[string]string{"docs/architecture.md": archBase, "docs/journeys.md": "# Journeys\n\n## J1\n\n- J1.1: reads are fast\n", roundADR: adrTemplate}
	for p, text := range files {
		write(t, filepath.Join(f.worktree, filepath.FromSlash(p)), text)
	}
	gittest.Git(t, f.worktree, "add", "docs")
	gittest.Git(t, f.worktree, "commit", "-q", "-m", "the contracts")
	gittest.Git(t, f.worktree, "push", "-q", "origin", "main")
	// The project approved them at these revisions.
	schemas, err := handoff.Content(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	var docs []contract.FilledDoc
	for p, role := range map[string]string{"docs/architecture.md": "architecture", "docs/journeys.md": "user_journey", roundADR: "adr_dir"} {
		docs = append(docs, contract.FilledDoc{Role: role, Path: p, SHA256: contract.SHA256([]byte(files[p])), GitBlob: strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD:"+p))})
	}
	base := strings.TrimSpace(gittest.Git(t, f.worktree, "rev-parse", "HEAD"))
	if _, err := contract.RecordFilled(context.Background(), gitx.Repo{Dir: f.worktree}, schemas, f.home, "demo", contract.Filled{
		Round: "docs/plans/earlier.contracts.json", Round256: strings.Repeat("c", 64), RunID: "earlier", Base: base, Head: base, Docs: docs,
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

// approvalRecords counts the project's approval records.
func (f *fixture) approvalRecords(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(contract.ApprovalsDir(f.home, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "."+contract.Gate+".json") {
			n++
		}
	}
	return n
}

// TestMergeDescribes: with auto-merge on, a pull request whose one contract
// edit only adds lines that describe its issue to the approved architecture
// is merged with no other approval, and its ledger item lists the document;
// the architecture is then approved at its new revision, the record naming
// ADR-027's rule and the run (#288). An edit that changes a line, adds one
// under Security, Technology set or Production requirements or one that
// names a SEC-<n>, or edits the journeys, an ADR's decision or a new ADR,
// waits for Approve and merge, and so does one to an architecture whose text
// on the base branch the project never approved.
func TestMergeDescribes(t *testing.T) {
	const view = "pr view 5 --repo o/r"
	described := strings.Replace(archBase, "The cache keeps reads.\n", "The cache keeps reads.\n\nIt keeps them for an hour, as #12 delivers.\n", 1)
	t.Run("a paragraph added to the architecture", func(t *testing.T) {
		f := describedRound(t)
		at := f.prWith(t, map[string]string{"src.go": "package src\n", "docs/architecture.md": described})
		f.gh.Once(t, view, prView("OPEN", at))
		f.gh.On(t, view, prView("MERGED", at))
		f.gh.On(t, "api --include -X PUT", ok(`{"merged": true}`))
		before := f.approvalRecords(t)
		res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "true" {
			t.Fatalf("merge = %+v %v, %v; want merged under ADR-027's rule", res.Outcome, res.Captures, err)
		}
		if it := f.ledger(t).Items[0]; it.State != StateMerged || !slices.Equal(it.Described, []string{"docs/architecture.md"}) || len(it.Filled) != 0 {
			t.Errorf("ledger item = %+v, want merged, listing the architecture as described", it)
		}
		if got, want := f.merges(t), []string{"api --include -X PUT repos/o/r/pulls/5/merge -f sha=" + at + " -f merge_method=merge"}; !slices.Equal(got, want) {
			t.Errorf("merges = %q, want %q", got, want)
		}
		schemas, err := handoff.Content(f.dir)
		if err != nil {
			t.Fatal(err)
		}
		approved, err := contract.ReadApproved(context.Background(), gitx.Repo{Dir: f.worktree}, schemas, contract.ApprovalsDir(f.home, "demo"))
		if err != nil || approved.Record("docs/architecture.md", contract.SHA256([]byte(described))) == "" || f.approvalRecords(t) != before+1 {
			t.Fatalf("approvals = %v, %v; want the architecture approved at its new revision, in one record", approved, err)
		}
		record, err := os.ReadFile(approved.Record("docs/architecture.md", contract.SHA256([]byte(described))))
		if err != nil || !strings.Contains(string(record), "ADR-027") || !strings.Contains(string(record), "milestone run m-1") || !strings.Contains(string(record), RoundLists) {
			t.Errorf("the approval record = %s, %v; want its warning to name ADR-027's rule, the run, and the round's lists, which approved its round with no gate", record, err)
		}
	})

	const arch = "docs/architecture.md"
	for _, tt := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"a line changed", map[string]string{arch: strings.Replace(archBase, "The cache keeps reads.", "The cache keeps writes.", 1)}, "changes or removes a line"},
		{"a technology added", map[string]string{arch: strings.Replace(archBase, "- Go: the core.\n", "- Go: the core.\n- Lima: the runtime.\n", 1)}, "under the ## Technology set heading"},
		{"a line under Security", map[string]string{arch: archBase + "- Logs rotate daily.\n"}, "under the ## Security heading"},
		{"a line under Production", map[string]string{arch: strings.Replace(archBase, "| Reads | 10 ms |\n", "| Reads | 10 ms |\n| Writes | 20 ms |\n", 1)}, "under the ## Production requirements heading"},
		{"a line that names a SEC rule", map[string]string{arch: strings.Replace(described, "as #12 delivers.", "as SEC-1 asks.", 1)}, "names a security rule"},
		{"the journeys", map[string]string{"docs/journeys.md": "# Journeys\n\n## J1\n\n- J1.1: reads are fast\n- J1.2: and kept\n"}, "docs/journeys.md is not the architecture"},
		{"an ADR's decision", map[string]string{roundADR: strings.Replace(adrTemplate, "Cache them.", "Cache them for an hour.", 1)}, roundADR + " is not the architecture"},
		{"a new ADR", map[string]string{"docs/adr/ADR-030-new.md": "# ADR-030\n"}, "docs/adr/ADR-030-new.md is not the architecture"},
		{"a described edit with a new ADR", map[string]string{arch: described, "docs/adr/ADR-030-new.md": "# ADR-030\n"}, "docs/adr/ADR-030-new.md is not the architecture"},
		{"an architecture never approved", map[string]string{arch: described}, "is not at a revision the project approved"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := describedRound(t)
			if tt.name == "an architecture never approved" {
				// main's architecture moved on, with no approval.
				write(t, filepath.Join(f.worktree, "docs", "architecture.md"), archBase+"\n")
				gittest.Git(t, f.worktree, "commit", "-q", "-am", "unapproved")
				gittest.Git(t, f.worktree, "push", "-q", "origin", "main")
				tt.files["docs/architecture.md"] = strings.Replace(archBase+"\n", "The cache keeps reads.\n", "The cache keeps reads.\n\nIt keeps them for an hour.\n", 1)
			}
			before := f.approvalRecords(t)
			at := f.prWith(t, tt.files)
			f.gh.On(t, view, prView("OPEN", at))
			res, err := f.call(t, context.Background(), MergeName, map[string]string{"issue": "12"})
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["merged"] != "false" {
				t.Fatalf("merge = %+v %v, %v; want ok, not merged", res.Outcome, res.Captures, err)
			}
			it := f.ledger(t).Items[0]
			if it.State != StateWaitingApproval || !strings.Contains(it.Reason, tt.want) || it.Next != "Approve and merge: `prodcaptain run approve-contracts pr=5`" || len(it.Described) != 0 {
				t.Errorf("ledger item = %+v, want waiting for Approve and merge, saying %q", it, tt.want)
			}
			if got := f.merges(t); len(got) > 0 {
				t.Errorf("merges = %q, want none", got)
			}
			if n := f.approvalRecords(t); n != before {
				t.Errorf("approval records = %d, want %d: none recorded", n, before)
			}
		})
	}
}
