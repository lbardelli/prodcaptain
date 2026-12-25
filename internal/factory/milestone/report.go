package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// ReportFile is a milestone run's report on its issues (J3b.5), or why there
// is none, in its run folder.
const ReportFile = "issue-report.json"

// The files of the report's agent step: its input, in the agents' run folder
// of the worktree, which git ignores, and its answer, in the run folder's
// answers (prompt.AnswersDir).
const (
	ReportInput  = "milestone-issues.json"
	ReportAnswer = "issue-report.json"
)

// The results the report gives an issue.
var ReportResults = []string{"ready", "contract_approval", "unclear", "hidden_dependency"}

// Report is ReportFile: for each open issue of the milestone, what the
// report step found, or, with Warning, why the report is missing or partial.
// It is only a warning: nothing reads it to decide anything.
type Report struct {
	V         int           `json:"v"`
	At        string        `json:"at"`
	Milestone Milestone     `json:"milestone"`
	Issues    []ReportIssue `json:"issues"`
	Warning   string        `json:"warning,omitempty"`
}

// ReportIssue is one issue of the report.
type ReportIssue struct {
	Issue  int    `json:"issue"`
	Title  string `json:"title"`
	Result string `json:"result"`
	Why    string `json:"why"`
}

// ReadReport reads the report of the milestone run in runDir; ok is false
// when it has none yet.
func ReadReport(runDir string) (r Report, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, ReportFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, false, fmt.Errorf("%s: %w", filepath.Join(runDir, ReportFile), err)
	}
	return r, true, nil
}

// reportInput is ReportInput: what the report step reads.
type reportInput struct {
	Repo      string       `json:"repo"`
	Milestone Milestone    `json:"milestone"`
	Issues    []inputIssue `json:"issues"`
}

type inputIssue struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	URL    string   `json:"url"`
	Labels []string `json:"labels"`
	Body   string   `json:"body"`
}

// inputPath is ReportInput's path in the worktree.
func (m *milestoneRun) inputPath() string {
	return filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(m.in.RunID())), ReportInput))
}

// writeReport writes ReportFile.
func (m *milestoneRun) writeReport(r Report) error {
	r.V, r.At, r.Milestone = 1, m.clock.Now().UTC().Format(time.RFC3339), m.ledger.Milestone
	if r.Issues == nil {
		r.Issues = []ReportIssue{}
	}
	return stateio.WriteJSONDurable(filepath.Join(m.in.RunDir, ReportFile), r)
}

// issues is milestone.issues (J3b.5): it reads the milestone's open issues
// for the report step, a read-only drafter, into ReportInput, which the
// step's prompt lists. It never fails the run: when they can't be read, the
// report records why, and ok is false, which skips the report step. With:
// milestone. Captures: ok (true when the report step has issues to read),
// input (ReportInput's path in the worktree) and issues, their number.
func (m *milestoneRun) issues(ctx context.Context) (steps.Result, error) {
	none := func(warning string) (steps.Result, error) {
		if err := m.writeReport(Report{Warning: warning}); err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: steps.OK(), Captures: map[string]string{"ok": "false", "input": "", "issues": "0"}}, nil
	}
	number, err := m.number("milestone")
	if err != nil {
		return none(err.Error())
	}
	if err := m.readMilestone(ctx, number); err != nil {
		return none("the milestone can't be read: " + err.Error())
	}
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	open, err := m.openIssues(ctx, number)
	if err != nil {
		return none("the milestone's open issues can't be read: " + err.Error())
	}
	if len(open) == 0 {
		return none("")
	}
	in := reportInput{Repo: m.ledger.Repo, Milestone: m.ledger.Milestone, Issues: []inputIssue{}}
	for _, i := range open {
		labels := []string{}
		for _, l := range i.Labels {
			labels = append(labels, l.Name)
		}
		in.Issues = append(in.Issues, inputIssue{Number: i.Number, Title: i.Title, URL: i.URL, Labels: labels, Body: i.Body})
	}
	if o, err := prompt.CheckWorkDir(ctx, m.in.ProjectRoot, m.in.RunID(), ""); err != nil || o != nil {
		if err == nil {
			err = errors.New(o.Reason)
		}
		return none("the report's input can't be written in the worktree: " + err.Error())
	}
	rel := m.inputPath()
	if err := stateio.WriteJSONDurable(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(rel)), in); err != nil {
		return none("the report's input can't be written: " + err.Error())
	}
	return steps.Result{Outcome: steps.OK(), Output: map[string]any{"input": rel, "issues": len(in.Issues)},
		Captures: map[string]string{"ok": "true", "input": rel, "issues": strconv.Itoa(len(in.Issues))}}, nil
}

// report is milestone.report (J3b.5): it checks the report step's answer,
// each open issue of the input once, with one of ReportResults and why, and
// writes ReportFile. Any failure, a missing answer or an invalid one
// included, is recorded there as a warning, and the run goes on: the report
// never decides anything. Captures: issues, the number reported, and
// warning, true or false.
func (m *milestoneRun) report(_ context.Context) (steps.Result, error) {
	r, ok, err := ReadReport(m.in.RunDir)
	if err != nil {
		r, ok = Report{}, false
	}
	data, inErr := os.ReadFile(filepath.Join(m.in.ProjectRoot, filepath.FromSlash(m.inputPath()))) // #nosec G304 -- the run's agents' folder
	switch {
	case ok && inErr != nil:
		// milestone.issues recorded why there is nothing to report.
	case inErr != nil:
		r = Report{Warning: "the milestone's open issues were not read for the report"}
	default:
		r = m.checkAnswer(data)
	}
	if err := m.writeReport(r); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK(), Output: r,
		Captures: map[string]string{"issues": strconv.Itoa(len(r.Issues)), "warning": strconv.FormatBool(r.Warning != "")}}, nil
}

// checkAnswer is the report of the input data, from the report step's
// answer.
func (m *milestoneRun) checkAnswer(data []byte) Report {
	var in reportInput
	if err := json.Unmarshal(data, &in); err != nil {
		return Report{Warning: "the report's input can't be read: " + err.Error()}
	}
	answer, err := os.ReadFile(filepath.Join(m.in.RunDir, prompt.AnswersDir, ReportAnswer)) // #nosec G304 -- the run's own folder
	if err != nil {
		return Report{Warning: "the report step gave no answer, such as when it failed or hit a usage limit: see its step in the run"}
	}
	content, err := handoff.Content(m.in.RunDir)
	if err != nil {
		return Report{Warning: "the report's answer can't be checked: " + err.Error()}
	}
	if err := schema.Validate(content, "issue-report", answer); err != nil {
		return Report{Warning: "the report's answer is not valid: " + err.Error()}
	}
	var got struct {
		Issues []ReportIssue `json:"issues"`
	}
	if err := json.Unmarshal(answer, &got); err != nil {
		return Report{Warning: "the report's answer can't be read: " + err.Error()}
	}
	titles := map[int]string{}
	for _, i := range in.Issues {
		titles[i.Number] = i.Title
	}
	var problems []string
	var out []ReportIssue
	for _, g := range got.Issues {
		title, known := titles[g.Issue]
		switch {
		case !known:
			problems = append(problems, fmt.Sprintf("#%d is not an open issue of the milestone", g.Issue))
		case !slices.Contains(ReportResults, g.Result):
			problems = append(problems, fmt.Sprintf("#%d has the result %q", g.Issue, g.Result))
		default:
			g.Title = title
			out = append(out, g)
		}
	}
	for _, i := range in.Issues {
		if !slices.ContainsFunc(got.Issues, func(g ReportIssue) bool { return g.Issue == i.Number }) {
			problems = append(problems, fmt.Sprintf("#%d is missing", i.Number))
		}
	}
	if len(problems) > 0 {
		return Report{Warning: "the report's answer is not valid: " + strings.Join(problems, "; ")}
	}
	return Report{Issues: out}
}
