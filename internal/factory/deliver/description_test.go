package deliver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/steps"
)

// #326: what a fix round of the review says besides its files reaches the
// pull request's description through ProdCaptain alone, in its block, and
// everything outside the block is kept byte for byte.

func delivered87() handoff.Handoff {
	return handoff.Handoff{Summary: "Lists one of the three mismatches.", GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded, Detail: "none"}}
}

func TestDescribedEditsOnlyItsBlock(t *testing.T) {
	t.Parallel()
	before, after := "A person's notes.\r\n\r\n", "\nSigned, a person\r\n"
	current := before + body(87, delivered87()) + after
	fixed := "Lists all three mismatches: a, b and c."

	// #87: the Summary the fix round gives replaces the block's; nothing
	// outside the block changes, and the same edit again writes nothing.
	got, changed := described(current, blockEdit{issue: 87, summary: &fixed})
	if !changed || !strings.HasPrefix(got, before+bodyStart+"\n") || !strings.HasSuffix(got, bodyEnd+"\n"+after) {
		t.Fatalf("described = %q (changed %v); want the block edited and the text around it kept", got, changed)
	}
	if !strings.Contains(got, "## Summary\n"+fixed+"\n") || strings.Contains(got, "one of the three") || !strings.Contains(got, "Closes #87\n") {
		t.Errorf("block = %q; want the new Summary, and still Closes #87", got)
	}
	if again, changed := described(got, blockEdit{issue: 87, summary: &fixed}); changed || again != got {
		t.Errorf("the same edit again changed the description to %q; want nothing written twice", again)
	}

	// A correction by hand inside the block is kept when a later round adds
	// its proof.
	hand := strings.Replace(got, "## Production evidence\nNone.\n", "## Production evidence\n- corrected by hand\n", 1)
	proved, changed := described(hand, blockEdit{issue: 87, proof: []string{"F-1 (fix round 2): `make verify` printed ok"}})
	if !changed || !strings.Contains(proved, "- corrected by hand\n") || !strings.Contains(proved, "## Review evidence\n- F-1 (fix round 2): `make verify` printed ok\n") {
		t.Errorf("described = %q; want the hand correction kept and the proof added", proved)
	}
}

// #289: a criterion not confirmed makes the block name the issue as Part of,
// in place of its closing keyword, and no closing keyword for the issue is
// left in it, the Summary's included.
func TestDescribedNamesTheIssueAsPartOf(t *testing.T) {
	t.Parallel()
	h := delivered87()
	h.Summary = "Done; it closes #87 once merged, and fixes #8."
	current := body(87, h)
	got, changed := described(current, blockEdit{issue: 87, criteria: []string{"Each step is seen on Android (finding F-2: an Android screenshot)"}})
	if !changed || !strings.HasPrefix(got, bodyStart+"\nPart of #87\n") {
		t.Fatalf("described = %q; want the block to start with Part of #87", got)
	}
	for _, m := range closingRef.FindAllStringSubmatch(got, -1) {
		if m[3] == "87" {
			t.Errorf("the block holds %q, a closing keyword for #87:\n%s", m[0], got)
		}
	}
	if !strings.Contains(got, "## Criteria not confirmed\n- Each step is seen on Android (finding F-2: an Android screenshot)\n") || !strings.Contains(got, "fixes #8") {
		t.Errorf("described = %q; want the criterion listed and #8 left alone", got)
	}
}

// A description with no block, a person's, is never overwritten: a block is
// appended only when a round has something to put in it.
func TestDescribedAppendsToAPersonsText(t *testing.T) {
	t.Parallel()
	person := "Fixes the login bug.\n\nSteps:\n1. log in\n"
	if got, changed := described(person, blockEdit{issue: 0}); changed || got != person {
		t.Errorf("an empty edit gave %q; want the description unchanged", got)
	}
	got, changed := described(person, blockEdit{proof: []string{"F-1 (fix round 1): the login test passed"}})
	if !changed || !strings.HasPrefix(got, strings.TrimRight(person, "\n")+"\n\n"+bodyStart+"\n") || !strings.Contains(got, "## Review evidence\n- F-1 (fix round 1): the login test passed\n") {
		t.Errorf("described = %q; want the person's text, then a block with the proof", got)
	}
}

// deliver.description writes the block once from the round's handoff, and
// records the description as GitHub then has it for the verifier; resumed,
// it writes nothing again. A closing keyword outside the block, which it
// never edits, is refused with what the operator has to do, and a resume
// after that passes.
func TestDescriptionStep(t *testing.T) {
	t.Parallel()
	f := setup(t)
	text := "Lists all three mismatches."
	h := handoff.Handoff{Status: "done", Summary: "fixed the description", GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded, Detail: "none"},
		Review: &handoff.Review{Description: &text, Proof: []handoff.Proof{}, MissingEvidence: []handoff.MissingEvidence{}, OperatorNeeded: []handoff.OperatorNeed{}}}
	data, _ := json.Marshal(h)
	writeFile(t, filepath.Join(f.runDir, handoff.RoundRecord(1)), string(data))

	current := "Notes.\n\n" + body(7, delivered87())
	want, _ := described(current, blockEdit{issue: 7, summary: &text})
	view := func(body string) ghtest.Reply {
		out, _ := json.Marshal(map[string]string{"body": body, "state": "OPEN"})
		return ghtest.Reply{Stdout: string(out)}
	}
	// The stub answers each read in turn: before the write, after it, and
	// on the resume.
	for _, b := range []string{current, want, want} {
		f.gh.Once(t, "pr view 3 --repo o/r --json body,state", view(b))
	}
	in := f.input("remediation-description", "pr", "3", "issue", "7", "cycle", "1")
	f.ok(t, DescriptionName, in, "written")
	if n := f.count(t, "pr edit 3 --repo o/r --body-file -"); n != 1 {
		t.Fatalf("gh pr edit ran %d times; want once", n)
	}
	calls := f.gh.Calls(t)
	for _, c := range calls {
		if strings.HasPrefix(strings.Join(c.Args, " "), "pr edit") && c.Stdin != want {
			t.Errorf("the description written = %q; want %q", c.Stdin, want)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(f.runDir, fetch.PRBodyFile)); string(got) != want {
		t.Errorf("pr-body.md = %q; want the description as GitHub has it", got)
	}
	f.ok(t, DescriptionName, in, "unchanged")
	if n := f.count(t, "pr edit"); n != 1 {
		t.Errorf("gh pr edit ran %d times after the resume; want still once", n)
	}

	// The cycle's end, with a finding left as a criterion not confirmed, and
	// a person's closing keyword outside the block.
	writeFile(t, filepath.Join(f.runDir, ReviewCycleFile), `{"unconfirmed": [{"finding_id": "F-2", "criterion": "Seen on Android", "missing": "a screenshot"}]}`)
	outside := "Closes #7\n\n" + want
	parted, _ := described(outside, blockEdit{issue: 7, criteria: []string{"Seen on Android (finding F-2: a screenshot)"}})
	f.gh.Once(t, "pr view 3 --repo o/r --json body,state", view(outside))
	f.gh.Once(t, "pr view 3 --repo o/r --json body,state", view(parted))
	end := f.input("description", "pr", "3", "issue", "7")
	f.refused(t, DescriptionName, end, `"Closes #7" outside ProdCaptain's block`)
	// The operator removes it; the resume writes nothing again, and passes.
	cleared := strings.TrimPrefix(parted, "Closes #7\n\n")
	f.gh.Once(t, "pr view 3 --repo o/r --json body,state", view(cleared))
	f.ok(t, DescriptionName, end, "unchanged")
	if n := f.count(t, "pr edit"); n != 2 {
		t.Errorf("gh pr edit ran %d times; want twice: the round's, then the end's", n)
	}
}

// The readiness comment of a run whose review cycle left a finding as a
// criterion not confirmed first makes the description name the issue as
// Part of, as the comment then says; a comment in a run with no review cycle
// reads no description.
func TestCommentWritesTheCriteriaFirst(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.gh.On(t, listPrefix, answer("[]"))
	f.gh.On(t, postPrefix, answer(`{"id": 7, "html_url": "u7"}`))
	in := f.input("readiness", "pr", "12", "body", "Ready.")
	f.ok(t, CommentName, f.input("other", "pr", "12", "body", "Hello."), "posted")
	if n := f.count(t, "pr view"); n != 0 {
		t.Fatalf("a comment with no review cycle read the description %d times; want none", n)
	}

	writeFile(t, filepath.Join(f.runDir, fetch.IssueFile), `{"number": 7, "title": "Add a thing", "body": "", "url": "u", "labels": []}`)
	writeFile(t, filepath.Join(f.runDir, ReviewCycleFile), `{"unconfirmed": [{"finding_id": "F-2", "criterion": "Seen on Android", "missing": "a screenshot"}]}`)
	current := body(7, delivered87())
	want, _ := described(current, blockEdit{issue: 7, criteria: []string{"Seen on Android (finding F-2: a screenshot)"}})
	for _, b := range []string{current, want} {
		out, _ := json.Marshal(map[string]string{"body": b, "state": "OPEN"})
		f.gh.Once(t, "pr view 12 --repo o/r --json body,state", ghtest.Reply{Stdout: string(out)})
	}
	f.ok(t, CommentName, in, "posted")
	calls := f.gh.Calls(t)
	edit, post := -1, -1
	for i, c := range calls {
		switch args := strings.Join(c.Args, " "); {
		case strings.HasPrefix(args, "pr edit 12"):
			edit = i
			if !strings.Contains(c.Stdin, "Part of #7\n") || strings.Contains(c.Stdin, "Closes #7") {
				t.Errorf("the description written = %q; want Part of #7 and no closing keyword", c.Stdin)
			}
		case strings.HasPrefix(args, postPrefix):
			post = i
		}
	}
	if edit < 0 || edit > post {
		t.Errorf("the description was written at call %d and the comment posted at %d; want the description first", edit, post)
	}
}

// A fix round that changed no file commits nothing and isn't refused: HEAD,
// the head the checks passed on, is the round's commit, and the push skips.
// A commit for an issue with nothing to add is still refused.
func TestCommitOfARoundWithNoChange(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	f.ok(t, CommitName, f.commitInput(), "committed")
	head := git(t, f.worktree, "rev-parse", "HEAD")
	f.ok(t, PushName, f.input("push"), "pushed")

	// The round only corrects the description: its commit writes it once,
	// and the resumed commit reads it again and writes nothing.
	text := "Lists all three mismatches."
	h := handoff.Handoff{Status: "done", Summary: "fixed the description", GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded, Detail: "none"},
		Review: &handoff.Review{Description: &text, Proof: []handoff.Proof{}, MissingEvidence: []handoff.MissingEvidence{}, OperatorNeeded: []handoff.OperatorNeed{}}}
	data, _ := json.Marshal(h)
	writeFile(t, filepath.Join(f.runDir, handoff.RoundRecord(1)), string(data))
	current := body(7, delivered87())
	want, _ := described(current, blockEdit{issue: 7, summary: &text})
	for _, b := range []string{current, want, want} {
		out, _ := json.Marshal(map[string]string{"body": b, "state": "OPEN"})
		f.gh.Once(t, "pr view 3 --repo o/r --json body,state", ghtest.Reply{Stdout: string(out)})
	}

	round := f.input("remediation-commit", "pr", "3", "subject", "fix: address accepted review feedback", "attempt", "1")
	got := f.ok(t, CommitName, round, Unchanged)
	if n := f.count(t, "pr edit 3 --repo o/r --body-file -"); n != 1 {
		t.Errorf("gh pr edit ran %d times after the round's commit; want once", n)
	}
	if got["sha"] != head || git(t, f.worktree, "rev-parse", "HEAD") != head {
		t.Errorf("captures = %v, HEAD %s; want HEAD %s kept", got, git(t, f.worktree, "rev-parse", "HEAD"), head)
	}
	if l := f.ledger(t); l.Commits[len(l.Commits)-1].SHA != head || l.Commits[len(l.Commits)-1].Step != "run-1/remediation-commit/1" {
		t.Errorf("ledger commits = %+v; want the round's, at HEAD", l.Commits)
	}
	f.ok(t, CommitName, round, Unchanged)
	if n := f.count(t, "pr edit"); n != 1 {
		t.Errorf("gh pr edit ran %d times after the resumed commit; want still once", n)
	}
	f.ok(t, PushName, f.input("push"), "skipped")

	f.refused(t, CommitName, f.input("commit-again", "issue", "7", "title", "Add a thing!"), "nothing to commit")
}

// A fix round whose handoff gives nothing for the block still records the
// description as GitHub has it then, so a correction the operator made there
// reaches the verifier; ProdCaptain writes nothing.
func TestRoundRecordsADescriptionEditedOnGitHub(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.changed(t)
	f.ok(t, CommitName, f.commitInput(), "committed")
	f.ok(t, PushName, f.input("push"), "pushed")

	h := handoff.Handoff{Status: "done", Summary: "the operator removed the keyword", GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded, Detail: "none"}}
	data, _ := json.Marshal(h)
	writeFile(t, filepath.Join(f.runDir, handoff.RoundRecord(1)), string(data))
	writeFile(t, filepath.Join(f.runDir, fetch.PRBodyFile), "Closes #7\n\nThe description as the PR opened.\n")
	edited := "The description as the operator corrected it on GitHub.\n"
	out, _ := json.Marshal(map[string]string{"body": edited, "state": "OPEN"})
	f.gh.Once(t, "pr view 3 --repo o/r --json body,state", ghtest.Reply{Stdout: string(out)})

	f.ok(t, CommitName, f.input("remediation-commit", "pr", "3", "subject", "fix: address accepted review feedback", "attempt", "1"), Unchanged)
	if got, _ := os.ReadFile(filepath.Join(f.runDir, fetch.PRBodyFile)); string(got) != edited {
		t.Errorf("pr-body.md = %q; want %q, the description as GitHub has it", got, edited)
	}
	if n := f.count(t, "pr edit"); n != 0 {
		t.Errorf("gh pr edit ran %d times; want none, as the round gives nothing for the block", n)
	}
}

// R1-6 (#68): a fix round's criterion not confirmed reaches the rebuilt
// description on one line, with the spaces of the command it names kept.
func TestEditsKeepTheCriteriaSpaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := delivered87()
	h.Status = "done"
	h.CriteriaNotConfirmed = []string{"The DB test passes.: needs `grep -q \"a  b\" out.txt`,\n  which no step runs."}
	data, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(handoff.RoundRecord(1))), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, handoff.RoundRecord(1)), data, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &delivery{in: steps.Input{RunDir: dir}}
	e, err := d.edits(1, 87)
	if want := []string{"The DB test passes.: needs `grep -q \"a  b\" out.txt`, which no step runs."}; err != nil || !slices.Equal(e.criteria, want) {
		t.Errorf("edits = %q, %v; want %q", e.criteria, err, want)
	}
}
