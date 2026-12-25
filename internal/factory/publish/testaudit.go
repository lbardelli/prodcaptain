package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/testaudit"
	"prodcaptain/internal/steps"
)

// The test audit's publication (J10, kind test-audit) runs the deterministic
// half of the audit-tests skill (`prodcaptain audit-tests`) in the publication
// built-ins, around a read-only review: publish.prefetch ranks the timing
// reports into a draft, publish.validate merges the review into the report,
// and publish.issues opens or updates one issue per actionable finding, by
// its test-audit-key marker.
const (
	// TestAuditDraft is the ranked draft, in Dir of the run folder and of the
	// agents' run folder of the worktree, which the review reads.
	TestAuditDraft = "test-audit-draft.json"
	// TestAuditReview is the review's answer, in the run's answers folder.
	TestAuditReview = "test-audit-review.json"
	// TestAuditReport is the merged report, in the run's answers folder, so
	// the run's summary shows it (J10.3).
	TestAuditReport = "test-audit.json"
	// TestAuditMarkdown is the report rendered, in Dir of the run folder.
	TestAuditMarkdown = "test-audit.md"
	// TestAuditIssues is what publish.issues did for each finding, in Dir of
	// the run folder.
	TestAuditIssues = "test-audit-issues.json"
)

// auditLabel is with.label, the label every test-audit issue carries, which
// publish.structure creates where missing and publish.issues finds the
// open issues by.
func (p *publication) auditLabel() (string, error) {
	label := strings.TrimSpace(p.in.With["label"])
	if label == "" {
		return "", p.newRun("the test audit names no label for its issues", "with label=<name>, or without label for the default")
	}
	return label, nil
}

// newRun refuses a run parameter's value: a rerun would repeat it, so the
// next action is a new run with the value it names.
func (p *publication) newRun(reason, with string) error {
	return &refusal{reason: reason, next: "end the run with `prodcaptain abandon " + p.in.RunID() + "`, then start a new run " + with}
}

// prefetchTestAudit is publish.prefetch for the test audit: `prodcaptain
// audit-tests rank` of with.reports, the timing reports or folders of them,
// separated by commas, each in the worktree or absolute. It writes the draft
// for the review, in the run folder and the agents' run folder.
// Captures: input, the draft for the review; candidates, how many the review
// may inspect, so the workflow skips the review when there are none;
// evidence, sufficient or insufficient; and refusal, where in the worktree
// publish.validate writes why it refused the last review, which the next
// one reads.
func (p *publication) prefetchTestAudit(ctx context.Context) (steps.Result, error) {
	var paths []string
	for _, r := range strings.Split(p.in.With["reports"], ",") {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		if !filepath.IsAbs(r) {
			r = p.abs(r)
		}
		paths = append(paths, r)
	}
	if len(paths) == 0 {
		return steps.Result{}, p.newRun("the test audit names no timing report", "with reports=<report.json or folder>,… naming timing reports that exist")
	}
	o := testaudit.DefaultOptions()
	o.Mode = "scheduled"
	draft, err := testaudit.Rank(paths, o)
	var usage *testaudit.UsageError
	if errors.As(err, &usage) {
		return steps.Result{}, p.newRun(usage.Message, "with reports=<report.json or folder>,… naming timing reports that exist")
	}
	if err != nil {
		return steps.Result{}, err
	}
	data, err := testaudit.Encode(draft)
	if err != nil {
		return steps.Result{}, err
	}
	if o, err := prompt.CheckWorkDir(ctx, p.in.ProjectRoot, p.in.RunID(), Dir); err != nil || o != nil {
		if o != nil {
			return steps.Result{Outcome: *o}, nil
		}
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(p.path(TestAuditDraft), data); err != nil {
		return steps.Result{}, err
	}
	rel := p.agentRel(TestAuditDraft)
	if err := stateio.WriteFileDurable(p.abs(rel), data); err != nil {
		return steps.Result{}, err
	}
	n := reviewable(draft)
	captures := map[string]string{"input": filepath.ToSlash(rel), "candidates": strconv.Itoa(n), "evidence": draft.Evidence.Status,
		"refusal": filepath.ToSlash(p.agentRel(RefusalFile))}
	return ok(captures, map[string]any{"draft": filepath.ToSlash(rel), "candidates": n, "evidence": draft.Evidence.Status}), nil
}

// agentRel is name in Dir of the agents' run folder of the worktree.
func (p *publication) agentRel(name string) string {
	return filepath.Join(filepath.Dir(handoff.Rel(p.in.RunID())), Dir, name)
}

// refuseReview refuses the review, as redraft refuses drafts, and writes why
// in the agents' run folder too, where the next review reads it: a resume
// from the review step runs it with the prompt it had.
func (p *publication) refuseReview(format string, a ...any) error {
	err := p.redraft(format, a...)
	refused, rerr := os.ReadFile(p.path(RefusalFile))
	if rerr != nil {
		return rerr
	}
	if werr := stateio.WriteFileDurable(p.abs(p.agentRel(RefusalFile)), refused); werr != nil {
		return werr
	}
	return err
}

// reviewable is how many of the draft's candidates the review may inspect.
func reviewable(a *testaudit.Audit) int {
	return max(0, min(a.Review.Limit, len(a.Candidates)))
}

// validateTestAudit is publish.validate for the test audit: `prodcaptain
// audit-tests merge` of the review's answer into the draft, which the result
// must pass schemas/test-audit.json with, and `render`. A draft with no
// candidate to review merges as not run. A missing or refused review is
// reviewed again by a resume from with.drafter, the review step, told why.
// Captures: report, the merged report, and actionable, how many findings
// publish.issues publishes.
func (p *publication) validateTestAudit(context.Context) (steps.Result, error) {
	data, err := os.ReadFile(p.path(TestAuditDraft))
	if err != nil {
		return steps.Result{}, p.again("there is no ranked draft of the test audit: run publish.prefetch first")
	}
	var draft testaudit.Audit
	if err := json.Unmarshal(data, &draft); err != nil {
		return steps.Result{}, fmt.Errorf("%s: %w", p.path(TestAuditDraft), err)
	}
	var report *testaudit.Audit
	if reviewable(&draft) == 0 {
		report, err = testaudit.Merge(p.schemas, data, testaudit.StatusNotRun, nil, "no candidates")
		if err != nil {
			return steps.Result{}, err
		}
	} else {
		file := filepath.Join(p.in.RunDir, prompt.AnswersDir, TestAuditReview)
		review, err := os.ReadFile(file) // #nosec G304 -- the run's own folder
		if errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, p.refuseReview("the review left no answer at %s", file)
		}
		if err != nil {
			return steps.Result{}, err
		}
		// The engine saved the answer once it met schemas/test-audit-review.json,
		// one finding for each inspected key included; a draft with candidates
		// to review needs at least one inspected.
		var r struct {
			Inspected []string `json:"inspected"`
		}
		if err := json.Unmarshal(review, &r); err != nil {
			return steps.Result{}, p.refuseReview("the review %s is not readable: %v", file, err)
		}
		if len(r.Inspected) == 0 {
			return steps.Result{}, p.refuseReview("the review inspected no candidate, and the draft has %d to review", reviewable(&draft))
		}
		if report, err = testaudit.Merge(p.schemas, data, testaudit.StatusDone, review, ""); err != nil {
			return steps.Result{}, p.refuseReview("the review can't be merged into the report: %v", err)
		}
	}
	if err := p.clearRefusal(); err != nil {
		return steps.Result{}, err
	}
	if err := os.Remove(p.abs(p.agentRel(RefusalFile))); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, err
	}
	out, err := testaudit.Encode(report)
	if err != nil {
		return steps.Result{}, err
	}
	path := filepath.Join(p.in.RunDir, prompt.AnswersDir, TestAuditReport)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(path, out); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(p.path(TestAuditMarkdown), []byte(testaudit.Render(report))); err != nil {
		return steps.Result{}, err
	}
	actionable := 0
	for _, f := range report.Findings {
		if f.Actionable {
			actionable++
		}
	}
	captures := map[string]string{"report": path, "actionable": strconv.Itoa(actionable), "review": report.Review.Status}
	return ok(captures, map[string]any{"report": path, "markdown": p.path(TestAuditMarkdown), "actionable": actionable, "review": report.Review.Status}), nil
}

// issuesTestAudit is publish.issues for the test audit: `prodcaptain
// audit-tests publish` of the merged report to the profile's github.repo,
// under the publish lock, with with.label. An open issue with the label and
// the finding's marker is updated, and left alone when it already says the
// same; only a finding with none gets a new issue, so a resumed or repeated
// run never opens one twice (P15).
// Captures: created, updated and unchanged.
func (p *publication) issuesTestAudit(ctx context.Context) (steps.Result, error) {
	label, err := p.auditLabel()
	if err != nil {
		return steps.Result{}, err
	}
	repo := p.github.Repo
	if repo == "" {
		return steps.Result{}, p.refuse("set github.repo in "+p.profile.Path, "the profile names no repository to publish to")
	}
	unlock, err := p.lock()
	if err != nil {
		return steps.Result{}, err
	}
	defer unlock()
	path := filepath.Join(p.in.RunDir, prompt.AnswersDir, TestAuditReport)
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if err != nil {
		return steps.Result{}, p.again("there is no merged test-audit report at %s: run publish.validate first", path)
	}
	report, err := testaudit.Read(p.schemas, data, path)
	if err != nil {
		return steps.Result{}, err
	}
	lines, err := testaudit.Publish(ctx, &p.gh, report, testaudit.PublishOptions{Repo: repo, Label: label})
	if werr := stateio.WriteJSONDurable(p.path(TestAuditIssues), map[string]any{"repo": repo, "label": label, "lines": nonNil(lines), "partial": err != nil}); werr != nil && err == nil {
		err = werr
	}
	if err != nil {
		return steps.Result{}, err
	}
	counts := map[string]int{}
	for _, l := range lines {
		word, _, _ := strings.Cut(l, " ")
		counts[strings.ToLower(word)]++
	}
	captures := map[string]string{"created": strconv.Itoa(counts["created"]), "updated": strconv.Itoa(counts["updated"]), "unchanged": strconv.Itoa(counts["unchanged"])}
	return ok(captures, map[string]any{"repo": repo, "label": label, "lines": nonNil(lines)}), nil
}
