package factory_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/runs"
)

// The test audit (J10) end to end: the timing reports are written outside
// the worktree, the stub drafter answers with $stub/drafter.json, and the
// issues go to the recording gh.

// auditReview is the stub drafter's review of the one candidate the reports
// rank, scenario:slow, as one actionable finding.
// The stub answers with it on one line.
const auditReview = `{"inspected": ["scenario:slow"], "findings": [{"key": "scenario:slow", "actionable": true, "effort": "code", ` +
	`"timing_evidence": "median 3000 ms over 1 run", "simplification": "Share the fixture repository across the cases of the slow test.", ` +
	`"preserve": "Every case of the slow test stays asserted.", "verify": "Time the slow test before and after on the same runner."}]}`

// newAuditTests is a delivery project whose profile publishes to o/r, with
// one timing report, outside the worktree, in which one scenario is slow,
// and a drafter that answers with review. GitHub has no label and no issue;
// each issue create answers with the next of issues.
func newAuditTests(t *testing.T, review string) (delivery, string) {
	t.Helper()
	d := newDelivery(t)
	reports := t.TempDir()
	report, _ := json.Marshal(map[string]any{"version": 1, "commit": strings.Repeat("c", 40), "dirty": false, "timestamp": "2026-12-20T10:00:00Z",
		"groups": []string{"real"}, "runner": map[string]any{"os": "Darwin", "arch": "arm64", "image": "macos", "ci": false, "name": nil},
		"complete": true, "elapsed_ms": 3010, "scenarios": []map[string]any{
			{"id": "slow", "group": "real", "phase": "1", "outcome": "PASS", "note": "", "duration_ms": 3000},
			{"id": "fast", "group": "real", "phase": "1", "outcome": "PASS", "note": "", "duration_ms": 10}}})
	write(t, filepath.Join(reports, "run-1.json"), string(report), 0o600)
	d.designer(t, review)
	page := func(text string) ghtest.Reply { return ghtest.Reply{Header: ghtest.Head("200 OK"), Stdout: text} }
	// The repository lacks the test-audit label until publish.structure
	// creates it.
	d.gh.Once(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"}]`))
	d.gh.Once(t, "label create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/labels/test-audit\n"})
	d.gh.On(t, "api --include --paginate repos/o/r/labels", page(`[{"name":"core"},{"name":"test-audit"}]`))
	d.gh.On(t, "api --include --paginate repos/o/r/milestones", page(`[]`))
	return d, reports
}

// created is the stdin of each issue create the recording gh saw, from the
// call at index from on.
func (d delivery) created(t *testing.T, from int) []string {
	t.Helper()
	var bodies []string
	for _, c := range d.gh.Calls(t)[from:] {
		if args := strings.Join(c.Args, " "); strings.HasPrefix(args, "issue create") {
			if !strings.Contains(args, "--label test-audit") {
				t.Errorf("gh %s; want the test-audit label", args)
			}
			bodies = append(bodies, c.Stdin)
		}
	}
	return bodies
}

// J10.1–J10.3, P6, P15: the test audit ranks the reports, its read-only
// drafter reviews the one candidate, and the run publishes the actionable
// finding once, as one issue with its test-audit-key marker and the label
// publish.structure created; the summary shows the report. Only those write
// built-ins wrote to GitHub, and the worktree is unchanged. A re-run of the
// same reports, which finds that issue open by its marker, publishes none.
func TestAuditTests(t *testing.T) {
	t.Parallel()
	d, reports := newAuditTests(t, auditReview)
	d.gh.Once(t, "issue list --repo o/r --label test-audit", ghtest.Reply{Stdout: "[]"})
	d.gh.Once(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/41\n"})
	head := d.git(t, "rev-parse", "HEAD")
	r := d.result(t, "run", "audit-tests", "reports="+reports, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
	want(t, r, runs.Completed, "", "", "")

	launches := d.recorded(t, "launches")
	for _, w := range []string{"Skill: audit-tests", "Role: drafter\nPermission class: read-only\n",
		".prodcaptain/runs/" + r.ID + "/publish/" + publish.TestAuditDraft, "Review the first 1 candidates of the ranked draft"} {
		if !strings.Contains(launches, w) {
			t.Errorf("the drafter's launch lacks %q:\n%s", w, launches)
		}
	}
	bodies := d.created(t, 0)
	if len(bodies) != 1 || !strings.HasPrefix(bodies[0], "<!-- test-audit-key: scenario:slow -->\n") ||
		!strings.Contains(bodies[0], "- **Simplification:** Share the fixture repository across the cases of the slow test.\n") {
		t.Fatalf("created %q; want one issue for scenario:slow, with its marker and the review's simplification", bodies)
	}
	writes, outside := d.writes(t, r)
	if len(outside) > 0 {
		t.Errorf("writes outside the write built-ins:\n%s", strings.Join(outside, "\n"))
	}
	wantWrites := []string{"publish.structure: gh label create --repo o/r --color ededed --description Test audit findings -- test-audit",
		"publish.issues: gh issue create --repo o/r --label test-audit"}
	if len(writes) != len(wantWrites) || slices.ContainsFunc(wantWrites, func(w string) bool {
		return !slices.ContainsFunc(writes, func(s string) bool { return strings.HasPrefix(s, w) })
	}) {
		t.Errorf("writes:\n%s\nwant the label publish.structure created, and publish.issues' one create", strings.Join(writes, "\n"))
	}
	if got := d.git(t, "status", "--porcelain", "--untracked-files=all"); got != "" || d.git(t, "rev-parse", "HEAD") != head {
		t.Errorf("git status = %q, HEAD %s; want the worktree unchanged at %s", got, d.git(t, "rev-parse", "HEAD"), head)
	}
	var summary struct {
		Answer struct {
			Path     string `json:"path"`
			Document struct {
				Review   struct{ Status string } `json:"review"`
				Findings []struct{ Key string }  `json:"findings"`
			} `json:"document"`
		} `json:"answer"`
	}
	data, err := os.ReadFile(filepath.Join(r.Dir, "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	if a := summary.Answer; a.Path != "answers/"+publish.TestAuditReport || a.Document.Review.Status != "done" ||
		len(a.Document.Findings) != 1 || a.Document.Findings[0].Key != "scenario:slow" {
		t.Errorf("summary answer = %+v; want the merged report, its review done, with the scenario:slow finding", a)
	}

	// The re-run: the issue is open, with the label and the body the first
	// run gave it.
	open, _ := json.Marshal([]map[string]any{{"number": 41, "title": "Test audit: simplify slow", "body": bodies[0]}})
	d.gh.On(t, "issue list --repo o/r --label test-audit", ghtest.Reply{Stdout: string(open)})
	from := len(d.gh.Calls(t))
	again := d.result(t, "rerun", r.ID, "--wait")
	t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
	want(t, again, runs.Completed, "", "", "")
	if bodies := d.created(t, from); len(bodies) != 0 {
		t.Errorf("the re-run created %d issues; want none: its finding's issue is open", len(bodies))
	}
	if _, outside := d.writes(t, again); len(outside) > 0 {
		t.Errorf("the re-run wrote outside the write built-ins:\n%s", strings.Join(outside, "\n"))
	}
}

// P6: the audit-tests role runs read-only, as the drafter's read-only
// launch, and one that writes the worktree fails the run before anything is
// published.
func TestAuditTestsRoleReadOnly(t *testing.T) {
	t.Parallel()
	t.Run("launches the drafter read-only", func(t *testing.T) {
		t.Parallel()
		d, reports := newAuditTests(t, auditReview)
		d.gh.On(t, "issue list --repo o/r --label test-audit", ghtest.Reply{Stdout: "[]"})
		d.gh.On(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/41\n"})
		r := d.result(t, "run", "audit-tests", "reports="+reports, "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
		want(t, r, runs.Completed, "", "", "")
		launches := d.recorded(t, "launches")
		if n := strings.Count(launches, "--json-schema\n"); n != 1 {
			t.Errorf("%d read-only launches; want the drafter's one:\n%s", n, launches)
		}
		for _, w := range []string{"--tools\nRead,Grep,Glob\n", "--no-session-persistence\n", "Write no file.", "Run no project code or check"} {
			if !strings.Contains(launches, w) {
				t.Errorf("the drafter's command line lacks %q:\n%s", w, launches)
			}
		}
		if strings.Contains(launches, "acceptEdits") {
			t.Errorf("the drafter may edit:\n%s", launches)
		}
		// Codex reads files only through its shell.
		if strings.Contains(launches, "Run no command") {
			t.Errorf("the drafter may run no command, not even to read a file:\n%s", launches)
		}
	})

	t.Run("fails a drafter that writes", func(t *testing.T) {
		t.Parallel()
		d, reports := newAuditTests(t, auditReview)
		// The stub drafter writes a.txt before it answers.
		stub := filepath.Join(d.stub, "claude")
		if err := os.Rename(stub, stub+"-reads"); err != nil {
			t.Fatal(err)
		}
		write(t, stub, "#!/bin/sh\nif printf '%s\\n' \"$@\" | grep -qx -- --json-schema; then echo wrote > a.txt; fi\nexec "+quote(stub+"-reads")+" \"$@\"\n", 0o755)
		r := d.result(t, "run", "audit-tests", "reports="+reports, "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
		want(t, r, runs.Failed, "audit", "permission_violation", "")
		writes, _ := d.writes(t, r)
		if slices.ContainsFunc(writes, func(w string) bool { return strings.Contains(w, "issue create") }) {
			t.Errorf("a drafter that wrote led to issues:\n%s", strings.Join(writes, "\n"))
		}
	})
}

// A review that fails the report's checks, as one of a key the draft didn't
// rank or one that inspected nothing, publishes nothing: the run stops at
// the merge, whose next action is a resume from the review step, which
// reviews again, told why; a corrected review then publishes. No reports is
// refused with a new run as its next action. Reports with no candidate need
// no review, and publish nothing.
func TestAuditTestsReviewRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, review, why string }{
		// The review meets its schema, but inspected a key the draft ranks
		// no candidate under.
		{"a key the draft didn't rank", strings.ReplaceAll(auditReview, "scenario:slow", "scenario:other"), "must be the key of a candidate within the limit"},
		// The review meets its schema, but inspected nothing of the one
		// candidate the draft has to review.
		{"no candidate inspected", `{"inspected": [], "findings": []}`, "the review inspected no candidate, and the draft has 1 to review"},
	} {
		t.Run(c.name+" is reviewed again", func(t *testing.T) {
			t.Parallel()
			d, reports := newAuditTests(t, c.review)
			r := d.result(t, "run", "audit-tests", "reports="+reports, "--wait")
			t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
			want(t, r, runs.Failed, "merge", c.why, "--from audit")
			// The next review reads why, in the agents' run folder.
			refused := filepath.Join(d.worktree, ".prodcaptain", "runs", r.ID, "publish", publish.RefusalFile)
			if data, err := os.ReadFile(refused); err != nil || !strings.Contains(string(data), c.why) {
				t.Errorf("%s = %q (%v); want why the review was refused", refused, data, err)
			}
			if bodies := d.created(t, 0); len(bodies) != 0 {
				t.Errorf("a refused review created %d issues", len(bodies))
			}
			d.designer(t, auditReview)
			d.gh.On(t, "issue list --repo o/r --label test-audit", ghtest.Reply{Stdout: "[]"})
			d.gh.On(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/41\n"})
			r = d.result(t, "resume", r.ID, "--from", "audit", "--wait")
			want(t, r, runs.Completed, "", "", "")
			if launches := d.recorded(t, "launches"); !strings.Contains(launches, "When .prodcaptain/runs/"+r.ID+"/publish/"+publish.RefusalFile+" exists") {
				t.Errorf("the review was not told where to read why a review was refused:\n%s", launches)
			}
			if _, err := os.Stat(refused); err == nil {
				t.Errorf("%s is still there after the review was accepted", refused)
			}
			if bodies := d.created(t, 0); len(bodies) != 1 {
				t.Errorf("created %d issues after the corrected review; want 1", len(bodies))
			}
		})
	}

	// An empty reports parameter is refused before any review, with a new
	// run as the next action: a rerun would repeat it. The new run, with
	// reports, completes.
	t.Run("no reports names a new run", func(t *testing.T) {
		t.Parallel()
		d, reports := newAuditTests(t, auditReview)
		r := d.result(t, "run", "audit-tests", "reports=", "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
		want(t, r, runs.Failed, "rank", "the test audit names no timing report", "then start a new run with reports=")
		if strings.Contains(r.Next, "rerun") {
			t.Errorf("next %q; want a new run, not a rerun of the same reports", r.Next)
		}
		d.prodcaptain(t, "abandon", r.ID)
		d.gh.On(t, "issue list --repo o/r --label test-audit", ghtest.Reply{Stdout: "[]"})
		d.gh.On(t, "issue create --repo o/r", ghtest.Reply{Stdout: "https://github.com/o/r/issues/41\n"})
		again := d.result(t, "run", "audit-tests", "reports="+reports, "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", again.ID) })
		want(t, again, runs.Completed, "", "", "")
	})

	t.Run("no candidate needs no review", func(t *testing.T) {
		t.Parallel()
		d, _ := newAuditTests(t, auditReview)
		empty := t.TempDir()
		r := d.result(t, "run", "audit-tests", "reports="+empty, "--wait")
		t.Cleanup(func() { d.prodcaptain(t, "stop", r.ID) })
		want(t, r, runs.Completed, "", "", "")
		if launches := d.recorded(t, "launches"); strings.Contains(launches, "--json-schema\n") {
			t.Errorf("a review ran with no candidate:\n%s", launches)
		}
		if calls := d.gh.Calls(t); slices.ContainsFunc(calls, func(c ghtest.Call) bool { return len(c.Args) > 1 && c.Args[0] == "issue" }) {
			t.Errorf("gh issue calls with no actionable finding: %+v", calls)
		}
	})
}
