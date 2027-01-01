package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/runs"
)

// runCriteria is the record of the criteria the run in dir couldn't confirm
// (J3.10): its issue's record under the ProdCaptain home that holds dir,
// while the run is the one that wrote it. ok is false for a run with no
// issue, no record, or whose record a later delivery of the issue took over.
func runCriteria(dir, runID string) (criteria.Record, bool, error) {
	home, ok := runs.HomeOf(dir)
	if !ok {
		return criteria.Record{}, false, nil
	}
	run, err := runs.ReadRun(dir)
	if err != nil {
		return criteria.Record{}, false, err
	}
	issue, err := fetch.ReadIssue(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return criteria.Record{}, false, nil
	}
	if err != nil {
		return criteria.Record{}, false, err
	}
	return criteria.ForRun(home, run.Project, issue.Number, runID)
}

// criteriaResult is `prodcaptain criteria`'s result: the record with the
// outcome, the markers of the comments it posted on the issue now, and
// whether it closed the issue.
type criteriaResult struct {
	criteria.Record
	Posted      []string `json:"posted"`
	IssueClosed bool     `json:"issue_closed"`
}

// recordCriterion is `prodcaptain criteria <run> <n> confirmed|not-met
// [--note=<text>]` (J3.10): it records the outcome of criterion n of those
// the run couldn't confirm, which status then shows in place of not
// confirmed. It then posts each outcome recorded on the issue, as a comment
// found again by its marker, so a retry never posts one twice, and closes the
// issue once every criterion is confirmed, and its change promoted when a
// milestone staged it (stagedIn). A criterion not met leaves the issue open, for a new delivery. An outcome is input, never an approval.
func (a *app) recordCriterion(home string, args []string) (any, error) {
	f, err := parseRunFlags("criteria", args, "--note")
	if err != nil {
		return nil, err
	}
	if len(f.words) != 3 {
		return nil, errf(KindInvalidInput, "criteria needs a run ID, a criterion's number and its outcome, %s or %s\n%s", criteria.Confirmed, criteria.NotMet, runUsage)
	}
	a.runID = f.words[0]
	n, err := strconv.Atoi(f.words[1])
	if err != nil {
		return nil, errf(KindInvalidInput, "criteria takes a criterion's number, not %q\n%s", f.words[1], runUsage)
	}
	dir, err := runs.Find(home, a.runID)
	if err != nil {
		return nil, runError(err, "")
	}
	run, err := runs.ReadRun(dir)
	if err != nil {
		return nil, err
	}
	issue := 0
	if x, err := fetch.ReadIssue(dir); err == nil {
		issue = x.Number
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	note := f.values["--note"]
	r, err := criteria.SetOutcome(home, run.Project, issue, a.runID, n, f.words[2], note)
	if err != nil {
		return nil, errf(KindInvalidInput, "%v; see `prodcaptain status %s`", err, a.runID)
	}
	a.text("criterion %d of run %s: %s", n, a.runID, r.Criteria[n-1].Line())
	if open := len(r.Open()); open > 0 {
		a.text("%d criteria still not confirmed", open)
	}
	staged, err := a.stagedIn(home, dir, run.Project, r)
	if err != nil {
		return nil, err
	}
	result := criteriaResult{Record: r, Posted: []string{}}
	gh := &ghx.Client{Path: ghx.Executable(a.env.getenv), Dir: run.Worktree,
		Pacer: &ghx.Pacer{Gap: ghx.WriteGap, Clock: ghx.RealClock, Lock: ghx.WritesLock(a.env.getenv)}}
	if err := a.postOutcomes(context.Background(), gh, &result, staged); err != nil {
		words := []string{"prodcaptain", "criteria", a.runID, strconv.Itoa(n), f.words[2]}
		if strings.TrimSpace(note) != "" {
			words = append(words, contract.ShellWord("--note="+strings.TrimSpace(note)))
		}
		return nil, &Error{Kind: KindGitHubError, Detail: result,
			Message: fmt.Sprintf("the outcome of criterion %d is recorded, but GitHub was not updated: %v", n, err),
			Next:    "fix what it reports, such as the network or the gh sign-in, then run `" + strings.Join(words, " ") + "` again: it posts each outcome not posted yet, never one twice"}
	}
	return result, nil
}

// stagedIn is the release-candidate branch that holds the change of r, the
// record of the run in dir, until its promotion (J3b.9); "" when the run
// delivered to the base branch, or the change was promoted there.
func (a *app) stagedIn(home, dir, project string, r criteria.Record) (string, error) {
	if r.PR == 0 { // a closeout with no change: nothing is staged (#84)
		return "", nil
	}
	target, err := runs.ReadTarget(dir)
	if err != nil || target == nil {
		return "", err
	}
	all, err := runs.List(home)
	if err != nil {
		return "", err
	}
	if milestone.PromotedPR(all, project, target.Branch, r.Issue, r.PR) {
		return "", nil
	}
	return target.Branch, nil
}

// postOutcomes posts, on the record's issue, each outcome recorded that no
// comment carries yet, by its marker; then, once every criterion is
// confirmed, closes the issue when GitHub shows it open, unless its change is
// only on staged, a release-candidate branch: promotion then closes it
// (J3b.11). Without a readable list of the issue's comments nothing is posted.
func (a *app) postOutcomes(ctx context.Context, gh *ghx.Client, result *criteriaResult, staged string) error {
	r := result.Record
	if r.Repo == "" || r.Issue <= 0 {
		return fmt.Errorf("the record of the criteria names no repository or issue")
	}
	path := fmt.Sprintf("repos/%s/issues/%d/comments", r.Repo, r.Issue)
	out, err := gh.Read(ctx, "api", "--paginate", "--slurp", path+"?per_page=100")
	if err != nil {
		return err
	}
	var pages [][]struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal(out, &pages); err != nil || len(pages) == 0 {
		return fmt.Errorf("gh printed no list of the comments of issue #%d, so none is posted", r.Issue)
	}
	// A comment's marker is its first line.
	posted := map[string]bool{}
	for _, page := range pages {
		if page == nil {
			return fmt.Errorf("gh printed no readable list of the comments of issue #%d, so none is posted", r.Issue)
		}
		for _, c := range page {
			if c.ID == 0 {
				return fmt.Errorf("gh printed no readable list of the comments of issue #%d, so none is posted", r.Issue)
			}
			first, _, _ := strings.Cut(c.Body, "\n")
			posted[strings.TrimSpace(first)] = true
		}
	}
	for _, x := range r.Criteria {
		if x.Outcome == nil || posted[r.Marker(x)] {
			continue
		}
		body, err := json.Marshal(map[string]string{"body": r.Comment(x, staged)})
		if err != nil {
			return err
		}
		if _, err := gh.Do(ctx, ghx.Request{Args: []string{"api", "--method", "POST", path, "--input", "-"}, Stdin: body, Write: true}); err != nil {
			return err
		}
		result.Posted = append(result.Posted, r.Marker(x))
		a.text("posted the outcome of criterion %d on issue #%d", x.N, r.Issue)
	}
	if !r.AllConfirmed() {
		return nil
	}
	if staged != "" {
		a.text("every criterion is confirmed; issue #%d closes once %s is promoted", r.Issue, staged)
		return nil
	}
	out, err = gh.Read(ctx, "api", fmt.Sprintf("repos/%s/issues/%d", r.Repo, r.Issue))
	if err != nil {
		return err
	}
	var state struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(out, &state); err != nil || state.State == "" {
		return fmt.Errorf("gh printed no state of issue #%d, so it is not closed", r.Issue)
	}
	if !strings.EqualFold(state.State, "open") {
		a.text("every criterion is confirmed; issue #%d is already %s", r.Issue, state.State)
		return nil
	}
	if _, err := gh.Write(ctx, "issue", "close", strconv.Itoa(r.Issue), "--repo", r.Repo); err != nil {
		return err
	}
	result.IssueClosed = true
	a.text("every criterion is confirmed: issue #%d is closed", r.Issue)
	return nil
}
