package deliver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
)

// closeoutRe is the item ID of a closeout whose deliverable may be no change:
// the documentation reconciliation and the test audit. The overview always
// commits a file.
var closeoutRe = regexp.MustCompile(`(?:^|/)closeout-[a-z0-9-]+-(?:docs|tests)$`)

// closeoutNoChange reports whether the run's issue is a docs or tests
// closeout and its handoff is a done one: the correct result of such an issue
// may be no change (#71). What the handoff leaves open, criteria not
// confirmed and unfixed problems, never fails it (#84): the report lists it.
func (d *delivery) closeoutNoChange() (bool, error) {
	data, err := os.ReadFile(filepath.Join(d.in.RunDir, fetch.IssueMetaFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var meta fetch.IssueMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return false, fmt.Errorf("%s: %w", fetch.IssueMetaFile, err)
	}
	if meta.FactoryItem == nil || !closeoutRe.MatchString(*meta.FactoryItem) {
		return false, nil
	}
	h, err := handoff.Read(d.in.RunDir)
	if err != nil {
		return false, nil // no valid handoff: the commit refuses as before
	}
	return h.Status == "done", nil
}

// openPoints lists the handoff's criteria not confirmed and unfixed problems
// for the report, one line each, never as met; "" when it lists none.
func openPoints(h handoff.Handoff) string {
	var b strings.Builder
	if len(h.CriteriaNotConfirmed) > 0 {
		b.WriteString("\nCriteria not confirmed (the issue stays open: record each outcome with `prodcaptain criteria`):\n")
		for _, c := range h.CriteriaNotConfirmed {
			b.WriteString("- " + strings.Join(strings.Fields(c), " ") + "\n")
		}
	}
	if len(h.UnfixedProblems) > 0 {
		b.WriteString("\nProblems not fixed:\n")
		for _, p := range h.UnfixedProblems {
			b.WriteString("- " + strings.Join(strings.Fields(p), " ") + "\n")
		}
	}
	return b.String()
}

// report is deliver.commit's end for a closeout with no change: with.issue
// gets the run's handoff summary as a comment, once, with the open points the
// handoff lists, and is closed, so the issues that depend on it are unblocked;
// the ledger records both (Closed). With a criterion not confirmed the issue
// stays open and the criterion waits for its outcome, recorded with no pull
// request by `prodcaptain criteria` (J3.10, #84).
// The comment starts with the marker <!-- factory:<run>:report -->, by which a
// resume finds it again and posts no other. An issue already closed, as by
// hand, still gets the report, and is not closed again. The workflow skips the
// push, the pull request and the review after it (skip_if on the commit's
// result, nochange).
func (d *delivery) report(ctx context.Context) error {
	n, err := d.number("issue")
	if err != nil || n == 0 {
		return errors.Join(err, errors.New("a closeout with no change needs with.issue, to report on"))
	}
	marker := "<!-- factory:" + d.in.RunID() + ":report -->"
	report, found := Comment{}, false
	if c := d.ledger.Closed; c != nil && c.Issue == n && c.Report.Marker == marker {
		report, found = c.Report, true
	}
	if !found {
		comments, err := d.comments(ctx, n, "issue")
		if err != nil {
			return err
		}
		for _, c := range comments {
			if strings.HasPrefix(c.Body, marker) {
				report, found = Comment{Marker: marker, ID: c.ID, URL: c.URL}, true
				break
			}
		}
	}
	if !found {
		h, err := handoff.Read(d.in.RunDir)
		if err != nil {
			return err
		}
		body := fmt.Sprintf("%s\nRun %s found no change to make, so it opened no pull request. Its report:\n\n%s\n",
			marker, d.in.RunID(), strings.TrimSpace(h.Summary))
		body += openPoints(h)
		posted, err := d.postComment(ctx, "POST", fmt.Sprintf("repos/%s/issues/%d/comments", d.repo, n), body, "issue #"+strconv.Itoa(n))
		if err != nil {
			return err
		}
		report = Comment{Marker: marker, ID: posted.ID, URL: posted.URL}
	}
	h, err := handoff.Read(d.in.RunDir)
	if err != nil {
		return err
	}
	// The criteria go to the issue's record with no pull request (0); with
	// none, a record this run left is removed and the issue closes.
	if _, err := criteria.Save(d.home, d.project, d.repo, n, 0, d.in.RunID(), h.CriteriaNotConfirmed); err != nil {
		return err
	}
	waiting := len(h.CriteriaNotConfirmed) > 0
	d.ledger.Closed = &Closed{Issue: n, Report: report, Waiting: waiting}
	if err := d.record(); err != nil {
		return err
	}
	if waiting {
		return nil // the issue stays open: each criterion waits for its outcome
	}

	out, err := d.gh.Read(ctx, "issue", "view", strconv.Itoa(n), "--repo", d.repo, "--json", "state")
	if err != nil {
		return err
	}
	var state struct {
		State string `json:"state"`
	}
	if json.Unmarshal(out, &state) != nil || state.State == "" {
		return d.refuse(fmt.Sprintf("check `gh issue view %d --repo %s`", n, d.repo), "gh gave no state for issue #%d", n)
	}
	if strings.EqualFold(state.State, "closed") {
		return nil
	}
	if _, err := d.gh.Do(ctx, ghx.Request{Args: []string{"issue", "close", strconv.Itoa(n), "--repo", d.repo}, Write: true}); err != nil {
		return err
	}
	d.written()
	return nil
}
