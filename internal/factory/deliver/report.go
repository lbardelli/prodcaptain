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

	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
)

// closeoutRe is the item ID of a closeout whose deliverable may be no change:
// the documentation reconciliation and the test audit. The overview always
// commits a file.
var closeoutRe = regexp.MustCompile(`(?:^|/)closeout-[a-z0-9-]+-(?:docs|tests)$`)

// closeoutNoChange reports whether the run's issue is a docs or tests
// closeout and its handoff is a done one that leaves nothing open: the
// correct result of such an issue may be no change (#71).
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
	return h.Status == "done" && len(h.CriteriaNotConfirmed) == 0 && len(h.UnfixedProblems) == 0, nil
}

// report is deliver.commit's end for a closeout with no change: with.issue
// gets the run's handoff summary as a comment and is closed, so the issues
// that depend on it are unblocked. An issue that is already closed is left as
// it is. The workflow skips the push, the pull request and the review after it
// (skip_if on the commit's result, nochange).
func (d *delivery) report(ctx context.Context) error {
	n, err := d.number("issue")
	if err != nil || n == 0 {
		return errors.Join(err, errors.New("a closeout with no change needs with.issue, to report on"))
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
	h, err := handoff.Read(d.in.RunDir)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("<!-- factory:%s:report -->\nRun %s found no change to make, so it opened no pull request. Its report:\n\n%s\n",
		d.in.RunID(), d.in.RunID(), strings.TrimSpace(h.Summary))
	if _, err := d.gh.Do(ctx, ghx.Request{Args: []string{"issue", "close", strconv.Itoa(n), "--repo", d.repo, "--comment", body}, Write: true}); err != nil {
		return err
	}
	d.written()
	return nil
}
