package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/steps"
)

// issue is an open issue of the milestone, as GitHub's REST API lists it.
type issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"html_url"`
	State  string `json:"state"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest *json.RawMessage `json:"pull_request"`
}

// next is milestone.next (J3b.1, J3b.2): the milestone's first eligible open
// issue, by number, which the ledger then records as delivering. An issue
// waits when the run already picked it, when it has an excluded label, the
// release label always among them, when its Project Status is not one of
// milestone_runner.ready_statuses, when a pull request from an earlier run
// is still open on its delivery branch (J3b.1), when an earlier run's merged
// pull request left criteria not confirmed, until their outcomes are
// recorded (J3b.1, J3.10), or while a "Blocked by"
// issue of its Dependencies section is open. The
// ledger records why each one waits.
//
// An issue the ledger records as delivering is picked again, so a resumed run
// carries on with it. No issue is picked before the run has its round, nor
// while the round's contract changes are not approved and merged (J3b.8,
// ADR-027). The round holds no issue for a manual step; Round.NotYet and
// Round.ByHand are read only for rounds saved by older runs.
// Once the run has picked budgets.milestone_issues
// issues, an eligible issue left fails the step, naming each one.
//
// With: milestone, its number or its title (milestoneNumber). Captures: done
// (true when no issue is eligible), issue, title, picked (the issues picked
// so far) and waiting.
func (m *milestoneRun) next(ctx context.Context) (steps.Result, error) {
	// No issue starts without the round, nor while a change of the round isn't
	// approved and merged (J3b.8, ADR-027): nothing skips it.
	round, ok, err := ReadRound(m.in.RunDir)
	switch {
	case err != nil:
		return steps.Result{}, err
	case !ok:
		return steps.Result{}, &refusal{
			reason: "the run has no round, and no issue starts before its round, which needs a valid report on the issues",
			next:   "end this run with `prodcaptain abandon " + m.in.RunID() + "`, then start a new one, which reports on the issues and asks the round first: `prodcaptain run deliver-milestone milestone=" + strconv.Itoa(m.ledger.Milestone.Number) + "`",
		}
	case !round.Done():
		return steps.Result{}, &refusal{
			reason: "the round's contract changes are not approved and merged, and no issue starts before they are",
			next:   "end this run with `prodcaptain abandon " + m.in.RunID() + "`, then start a new one, whose round asks for their approval first: `prodcaptain run deliver-milestone milestone=" + strconv.Itoa(m.ledger.Milestone.Number) + "`",
		}
	}
	if n := len(m.ledger.Items); n > 0 && m.ledger.Items[n-1].State == StateDelivering {
		return m.pick(&m.ledger.Items[n-1]), nil
	}
	number, err := m.milestoneNumber(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	issues, err := m.openIssues(ctx, number)
	if err != nil {
		return steps.Result{}, err
	}
	statuses, err := m.boardStatuses(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	earlier, err := m.earlierWork(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	states := map[string]string{}
	for _, i := range issues {
		states[m.ledger.Repo+"#"+strconv.Itoa(i.Number)] = "open"
	}
	var eligible []issue
	m.ledger.Waiting = []Waiting{}
	for _, i := range issues {
		reason, err := m.waits(ctx, i, round, statuses, states, earlier)
		if err != nil {
			return steps.Result{}, err
		}
		// Eligible only since a round that had nothing to deliver, and so
		// staged no release-candidate branch: it would deliver to the base
		// branch, with no round (J3b.8, J3b.9).
		if reason == "" && (m.ledger.RC == nil || m.ledger.RC.Branch == "") {
			reason = "eligible only since this run's round, which staged no release-candidate branch: a new run delivers it"
			m.ledger.Waiting = append(m.ledger.Waiting, Waiting{Issue: i.Number, Title: i.Title, Reason: reason})
			continue
		}
		if reason == "" && len(eligible) > 0 {
			reason = "eligible, after #" + strconv.Itoa(eligible[0].Number)
		}
		if reason == "" || strings.HasPrefix(reason, "eligible") {
			eligible = append(eligible, i)
		}
		if reason != "" {
			m.ledger.Waiting = append(m.ledger.Waiting, Waiting{Issue: i.Number, Title: i.Title, Reason: reason})
		}
	}
	budget, err := m.budget("milestone_issues")
	if err != nil {
		return steps.Result{}, err
	}
	if len(eligible) > 0 && len(m.ledger.Items) >= budget {
		if err := m.save(); err != nil {
			return steps.Result{}, err
		}
		left := make([]string, len(eligible))
		for i, e := range eligible {
			left[i] = "#" + strconv.Itoa(e.Number)
		}
		return steps.Result{
			Outcome: steps.Failed(
				fmt.Sprintf("milestone_issues_exhausted: the run picked %d issues, its budgets.milestone_issues, and these are still eligible: %s", len(m.ledger.Items), strings.Join(left, ", ")),
				m.exhaustedNext(number)),
			Output:   map[string]any{"unresolved": left, "waiting": m.ledger.Waiting},
			Captures: map[string]string{"done": "false"},
		}, nil
	}
	if len(eligible) == 0 {
		if err := m.save(); err != nil {
			return steps.Result{}, err
		}
		return steps.Result{
			Outcome: steps.OK(),
			Output:  map[string]any{"done": true, "picked": len(m.ledger.Items), "waiting": m.ledger.Waiting},
			Captures: map[string]string{"done": "true", "picked": strconv.Itoa(len(m.ledger.Items)),
				"waiting": strconv.Itoa(len(m.ledger.Waiting))},
		}, nil
	}
	first := eligible[0]
	m.ledger.Items = append(m.ledger.Items, Item{Issue: first.Number, Title: first.Title, State: StateDelivering})
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return m.pick(&m.ledger.Items[len(m.ledger.Items)-1]), nil
}

// pick is next's result for the item it picked.
func (m *milestoneRun) pick(it *Item) steps.Result {
	return steps.Result{
		Outcome: steps.OK(),
		Output:  map[string]any{"done": false, "issue": it.Issue, "title": it.Title, "picked": len(m.ledger.Items), "waiting": m.ledger.Waiting},
		Captures: map[string]string{"done": "false", "issue": strconv.Itoa(it.Issue), "title": it.Title,
			"picked": strconv.Itoa(len(m.ledger.Items)), "waiting": strconv.Itoa(len(m.ledger.Waiting))},
	}
}

// milestoneNumber is the number of the milestone with.milestone names, by
// its number or its title (#203), which the ledger records when the run first
// finds it: from then on, the run uses that number, so a milestone renamed
// during the run is the same one. A value of digits, with or without a
// leading #, is a number, even when a milestone has it as its title; any
// other is the whole title of an open milestone, its case included, with the
// spaces around it ignored.
func (m *milestoneRun) milestoneNumber(ctx context.Context) (int, error) {
	if n := m.ledger.Milestone.Number; n > 0 {
		return n, nil
	}
	value := strings.TrimSpace(m.in.With["milestone"])
	if value == "" {
		return 0, errors.New("with.milestone must name a milestone, by its number or its title")
	}
	if digits.MatchString(value) {
		number, err := m.number("milestone")
		if err != nil {
			return 0, err
		}
		if err := m.readMilestone(ctx, number); err != nil {
			return 0, err
		}
	} else if err := m.titled(ctx, value); err != nil {
		return 0, err
	}
	if err := m.save(); err != nil {
		return 0, err
	}
	return m.ledger.Milestone.Number, nil
}

// digits is a milestone named by its number.
var digits = regexp.MustCompile(`^#?[0-9]+$`)

// openMilestone is an open milestone, as GitHub's REST API lists it.
type openMilestone struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"html_url"`
}

// titled records the open milestone whose whole title is title. When none
// is, the step fails, listing the repository's open milestones with their
// numbers.
func (m *milestoneRun) titled(ctx context.Context, title string) error {
	out, err := m.gh.Read(ctx, "api", "--paginate", "--slurp", "repos/"+m.ledger.Repo+"/milestones?state=open&per_page=100")
	if err != nil {
		return err
	}
	var pages [][]openMilestone
	if err := json.Unmarshal(out, &pages); err != nil {
		return fmt.Errorf("gh api open milestones: %w", err)
	}
	var open []openMilestone
	for _, p := range pages {
		open = append(open, p...)
	}
	sort.Slice(open, func(a, b int) bool { return open[a].Number < open[b].Number })
	for _, ms := range open {
		if ms.Title == title {
			m.ledger.Milestone = Milestone(ms)
			return nil
		}
	}
	list := "it has none"
	if len(open) > 0 {
		names := make([]string, len(open))
		for i, ms := range open {
			names[i] = fmt.Sprintf("#%d %s", ms.Number, ms.Title)
		}
		list = "they are " + strings.Join(names, ", ")
	}
	// A resume, or a rerun, asks for the same title again.
	return &refusal{
		reason: fmt.Sprintf("%s has no open milestone titled %q: %s", m.ledger.Repo, title, list),
		next:   "end the run with `prodcaptain abandon " + m.in.RunID() + "`, then start one for an open milestone of " + m.ledger.Repo + ", by its number or its whole title: `prodcaptain run deliver-milestone milestone=<number>`",
	}
}

// readMilestone records the milestone number names: a milestone GitHub
// doesn't have, or one that is closed, is refused.
func (m *milestoneRun) readMilestone(ctx context.Context, number int) error {
	out, err := m.gh.Read(ctx, "api", "repos/"+m.ledger.Repo+"/milestones/"+strconv.Itoa(number))
	var ce *ghx.CommandError
	if errors.As(err, &ce) && strings.Contains(ce.Output(), "404") {
		// A resume, or a rerun, asks for the same milestone again.
		return &refusal{
			reason: fmt.Sprintf("%s has no milestone %d", m.ledger.Repo, number),
			next:   "end the run with `prodcaptain abandon " + m.in.RunID() + "`, then start one for an open milestone of " + m.ledger.Repo + ", by its number or its whole title, which `prodcaptain pick milestones` lists: `prodcaptain run deliver-milestone milestone=<number>`",
		}
	}
	if err != nil {
		return err
	}
	var ms struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		URL    string `json:"html_url"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(out, &ms); err != nil || ms.Number != number {
		return fmt.Errorf("gh api milestones/%d printed no milestone", number)
	}
	if !strings.EqualFold(ms.State, "open") {
		return &refusal{
			reason: fmt.Sprintf("milestone %d, %q, is %s", number, ms.Title, ms.State),
			next:   "reopen it on GitHub, then `" + m.resume() + "`; or end the run with `prodcaptain abandon " + m.in.RunID() + "`, then start one for an open milestone: `prodcaptain run deliver-milestone milestone=<number>`",
		}
	}
	m.ledger.Milestone = Milestone{Number: ms.Number, Title: ms.Title, URL: ms.URL}
	return nil
}

// openIssues are the milestone's open issues, by number, through every page;
// pull requests are left out.
func (m *milestoneRun) openIssues(ctx context.Context, number int) ([]issue, error) {
	out, err := m.gh.Read(ctx, "api", "--paginate", "--slurp",
		"repos/"+m.ledger.Repo+"/issues?milestone="+strconv.Itoa(number)+"&state=open&per_page=100")
	if err != nil {
		return nil, err
	}
	var pages [][]issue
	if err := json.Unmarshal(out, &pages); err != nil {
		return nil, fmt.Errorf("gh api issues of milestone %d: %w", number, err)
	}
	var issues []issue
	for _, page := range pages {
		for _, i := range page {
			if i.PullRequest == nil {
				issues = append(issues, i)
			}
		}
	}
	sort.Slice(issues, func(a, b int) bool { return issues[a].Number < issues[b].Number })
	return issues, nil
}

// excluded are the labels whose issues the runner never picks: the profile's
// milestone_runner.exclude_labels, and the release label always.
func (m *milestoneRun) excluded() []string {
	return append([]string{ReleaseLabel}, m.settings.Runner.ExcludeLabels...)
}

// waits says why the open issue i is not eligible now, or "" when it is.
// round is the run's round (J3b.8). Nothing now reads Round.NotYet; it and
// Round.ByHand are kept only so rounds saved by older runs still load. statuses are the
// Project Status of each issue, by URL, or nil when the profile selects by
// none; states are the issues' states by "<owner>/<repo>#<n>", which it adds
// to; earlier is what earlier runs left on the issues (earlierWork).
func (m *milestoneRun) waits(ctx context.Context, i issue, round Round, statuses map[string]string, states map[string]string, earlier earlierWork) (string, error) {
	if it := m.ledger.item(i.Number); it != nil {
		switch {
		case it.State == StateSkipped:
			return "skipped by this run: " + it.Reason, nil
		case it.PR != nil:
			return fmt.Sprintf("delivered by this run: pull request #%d", it.PR.Number), nil
		}
		return "delivered by this run", nil
	}
	if reason := m.outOfRun(i, statuses, earlier); reason != "" {
		return reason, nil
	}
	var open []string
	for _, b := range Blockers(i.Body, m.ledger.Repo) {
		key := b.Repo + "#" + strconv.Itoa(b.Number)
		state, known := states[key]
		if !known {
			var err error
			if state, err = m.issueState(ctx, b.Repo, b.Number); err != nil {
				return "", err
			}
			states[key] = state
		}
		// An issue merged into the milestone's release-candidate branch, by
		// this run or an earlier one, is delivered: the issues it blocks go
		// on from that branch, and it closes at promotion (J3b.2, J3b.9). So is
		// a closeout with no change that waits for its criteria (#84).
		if state == "open" && b.Repo == m.ledger.Repo && (m.inRC(b.Number, earlier) || m.reported(b.Number, earlier)) {
			continue
		}
		if state != "closed" {
			if b.Repo == m.ledger.Repo {
				key = "#" + strconv.Itoa(b.Number)
			}
			if state != "open" {
				key += " (" + state + ")"
			}
			open = append(open, key)
		}
	}
	if len(open) > 0 {
		return "blocked by " + strings.Join(open, ", "), nil
	}
	return "", nil
}

// outOfRun says why the open issue i is not one this run delivers, whatever
// the issues blocking it do, or "" when it is: it has an excluded label, the
// release label always among them; its Project Status is not one of
// milestone_runner.ready_statuses; a pull request from an earlier run is
// still open on its delivery branch; or an earlier run's merged pull request
// left criteria not confirmed, which wait for their outcomes (J3b.1, J3.10).
// statuses and earlier are as waits takes them.
func (m *milestoneRun) outOfRun(i issue, statuses map[string]string, earlier earlierWork) string {
	for _, l := range i.Labels {
		if slices.ContainsFunc(m.excluded(), func(x string) bool { return strings.EqualFold(x, l.Name) }) {
			return "label " + l.Name
		}
	}
	if statuses != nil {
		s, ok := statuses[i.URL]
		if !ok {
			return "not on the Project"
		}
		if !slices.ContainsFunc(m.settings.Runner.ReadyStatuses, func(x string) bool { return strings.EqualFold(x, s) }) {
			if s == "" {
				s = "empty"
			}
			return "Project Status " + s
		}
	}
	if pr, ok := earlier.inRC[i.Number]; ok {
		return fmt.Sprintf("delivered: its pull request #%d is merged into %s, and it closes once %s is promoted to %s", pr.Number, m.target(), m.target(), m.settings.GitHub.BaseBranch)
	}
	if pr, ok := earlier.open[i.Number]; ok {
		return fmt.Sprintf("pull request #%d from an earlier run is still open: merge or close it, and a new run delivers #%d only once it is closed", pr.Number, i.Number)
	}
	if r, ok := earlier.unconfirmed[i.Number]; ok {
		open := r.Open()
		lines := make([]string, len(open))
		for k, x := range open {
			lines[k] = x.Line()
		}
		if r.PR == 0 {
			return fmt.Sprintf("its closeout with no change left criteria not confirmed (%s): record each outcome with `prodcaptain criteria %s <n> %s|%s`: once every criterion has an outcome, #%d is closed when all are confirmed, and a new run delivers it again when one is not met",
				strings.Join(lines, "; "), r.Run, criteria.Confirmed, criteria.NotMet, i.Number)
		}
		return fmt.Sprintf("merged pull request #%d left criteria not confirmed (%s): record each outcome with `prodcaptain criteria %s <n> %s|%s`: once every criterion has an outcome, #%d is closed when all are confirmed, and a new run delivers it again when one is not met",
			r.PR, strings.Join(lines, "; "), r.Run, criteria.Confirmed, criteria.NotMet, i.Number)
	}
	return ""
}

// earlierWork is what earlier runs left on the milestone's issues, which a
// new run never delivers again (J3b.1): the open pull requests on their
// delivery branches (openPRs), and the merged pull requests whose criteria
// not confirmed wait for their outcomes (J3.10), by issue.
type earlierWork struct {
	open        map[int]openPR
	unconfirmed map[int]criteria.Record
	// inRC are the pull requests on the issues' delivery branches merged
	// into the milestone's release-candidate branch, by issue (J3b.9).
	inRC map[int]openPR
}

// inRC tells whether issue's pull request is merged into the milestone's
// release-candidate branch: by this run, as its ledger records, or by an
// earlier one.
func (m *milestoneRun) inRC(issue int, earlier earlierWork) bool {
	if m.ledger.RC == nil {
		return false
	}
	if it := m.ledger.item(issue); it != nil && it.State == StateMerged {
		return true
	}
	_, ok := earlier.inRC[issue]
	return ok
}

// reported tells whether issue is a docs or tests closeout that changed
// nothing and left criteria not confirmed, in this run or an earlier one: its
// issue stays open for their outcomes, with nothing left to deliver (#84).
func (m *milestoneRun) reported(issue int, earlier earlierWork) bool {
	if it := m.ledger.item(issue); it != nil {
		return it.State == StateClosed && it.Criteria
	}
	r, ok := earlier.unconfirmed[issue]
	return ok && r.PR == 0
}

// earlierWork reads what earlier runs left on the issues: the open pull
// requests from GitHub, and each record of criteria with no outcome yet
// whose pull request GitHub shows as merged. A record whose pull request is
// still open waits for it already; one whose pull request was closed without
// a merge left nothing on the base branch.
func (m *milestoneRun) earlierWork(ctx context.Context) (earlierWork, error) {
	open, err := m.openPRs(ctx)
	if err != nil {
		return earlierWork{}, err
	}
	w := earlierWork{open: open, unconfirmed: map[int]criteria.Record{}, inRC: map[int]openPR{}}
	if m.ledger.RC != nil {
		if w.inRC, err = m.deliveredInto(ctx, m.ledger.RC.Branch); err != nil {
			return earlierWork{}, err
		}
	}
	records, err := criteria.List(m.home, m.run.Project)
	if err != nil {
		return earlierWork{}, err
	}
	for _, r := range records {
		if len(r.Open()) == 0 || r.PR < 0 || !strings.EqualFold(r.Repo, m.ledger.Repo) {
			continue
		}
		if _, ok := open[r.Issue]; ok {
			continue
		}
		if r.PR == 0 {
			// A closeout with no change left them (#84): no pull request to
			// wait for, so they wait for their outcomes at once.
			w.unconfirmed[r.Issue] = r
			continue
		}
		out, err := m.gh.Read(ctx, "api", "repos/"+m.ledger.Repo+"/pulls/"+strconv.Itoa(r.PR))
		if err != nil {
			return earlierWork{}, err
		}
		var pr struct {
			Number int  `json:"number"`
			Merged bool `json:"merged"`
		}
		if err := json.Unmarshal(out, &pr); err != nil || pr.Number != r.PR {
			return earlierWork{}, fmt.Errorf("gh api pull request #%d: no pull request in its answer", r.PR)
		}
		if pr.Merged {
			w.unconfirmed[r.Issue] = r
		}
	}
	return w, nil
}

// openPR is a pull request on an issue's delivery branch: open, or merged
// with its merge commit.
type openPR struct {
	Number      int     `json:"number"`
	URL         string  `json:"html_url"`
	MergedAt    *string `json:"merged_at"`
	MergeCommit *string `json:"merge_commit_sha"`
	Head        struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
}

// deliveryBranch matches the delivery branch of issue n,
// feat/issue-<n>[-<slug>] (deliver.IssueBranch), whatever its title is now.
var deliveryBranch = regexp.MustCompile(`^feat/issue-([0-9]+)(-|$)`)

// openPRs are the repository's open pull requests whose head is the
// delivery branch of an issue, in the repository itself, by issue: the work
// of an earlier run, which a new run never delivers again (J3b.1). The
// pull requests this run opened are its ledger's, which waits reads first.
func (m *milestoneRun) openPRs(ctx context.Context) (map[int]openPR, error) {
	return m.deliveryPRs(ctx, "state=open", false)
}

// mergedInto are the pull requests on the issues' delivery branches, in the
// repository itself, merged into branch, by issue.
func (m *milestoneRun) mergedInto(ctx context.Context, branch string) (map[int]openPR, error) {
	return m.deliveryPRs(ctx, "state=closed&base="+url.QueryEscape(branch), true)
}

// deliveredInto is mergedInto without the issues to deliver again: the ones
// whose criteria that pull request left all have an outcome, one of them not
// met (J3.10).
func (m *milestoneRun) deliveredInto(ctx context.Context, branch string) (map[int]openPR, error) {
	prs, err := m.mergedInto(ctx, branch)
	if err != nil || len(prs) == 0 {
		return prs, err
	}
	records, err := criteria.List(m.home, m.run.Project)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		if pr, ok := prs[r.Issue]; ok && pr.Number == r.PR && strings.EqualFold(r.Repo, m.ledger.Repo) && len(r.Open()) == 0 && !r.AllConfirmed() {
			delete(prs, r.Issue)
		}
	}
	return prs, nil
}

// deliveryPRs are the repository's pull requests that query selects whose
// head is the delivery branch of an issue, in the repository itself, by
// issue, the first one for each; with merged, only the merged ones, the
// latest for each.
func (m *milestoneRun) deliveryPRs(ctx context.Context, query string, merged bool) (map[int]openPR, error) {
	out, err := m.gh.Read(ctx, "api", "--paginate", "--slurp", "repos/"+m.ledger.Repo+"/pulls?"+query+"&per_page=100")
	if err != nil {
		return nil, err
	}
	var pages [][]openPR
	if err := json.Unmarshal(out, &pages); err != nil {
		return nil, fmt.Errorf("gh api pull requests (%s): %w", query, err)
	}
	byIssue := map[int]openPR{}
	for _, page := range pages {
		for _, pr := range page {
			if merged && pr.MergedAt == nil {
				continue
			}
			mm := deliveryBranch.FindStringSubmatch(pr.Head.Ref)
			if mm == nil || pr.Head.Repo == nil || !strings.EqualFold(pr.Head.Repo.FullName, m.ledger.Repo) {
				continue
			}
			n, err := strconv.Atoi(mm[1])
			if err != nil {
				continue
			}
			// Of merged ones, the latest delivered the issue: an earlier one
			// left a criterion not met (J3.10).
			if was, ok := byIssue[n]; !ok || (pr.Number > was.Number) == merged {
				byIssue[n] = pr
			}
		}
	}
	return byIssue, nil
}

// issueState is the state of issue number of repo: open, closed, or, when
// GitHub won't say, such as for an issue that doesn't exist, "state unknown".
// A rate limit or a refused permission is an error.
func (m *milestoneRun) issueState(ctx context.Context, repo string, number int) (string, error) {
	out, err := m.gh.Read(ctx, "api", "repos/"+repo+"/issues/"+strconv.Itoa(number))
	var ce *ghx.CommandError
	if errors.As(err, &ce) {
		return "state unknown", nil
	}
	if err != nil {
		return "", err
	}
	var i struct {
		State string `json:"state"`
	}
	if json.Unmarshal(out, &i) != nil || i.State == "" {
		return "state unknown", nil
	}
	return strings.ToLower(i.State), nil
}

// boardStatuses maps each item of the profile's Project to its Status, by
// URL, or is nil when the profile sets no milestone_runner.ready_statuses.
func (m *milestoneRun) boardStatuses(ctx context.Context) (map[string]string, error) {
	if len(m.settings.Runner.ReadyStatuses) == 0 {
		return nil, nil
	}
	p := m.settings.GitHub.Project
	if p == nil || p.Owner == "" || p.Number < 1 {
		return nil, m.refuse("set github.project in the profile, or remove milestone_runner.ready_statuses", "milestone_runner.ready_statuses selects issues by their Project Status, and the profile names no github.project")
	}
	number := strconv.Itoa(p.Number)
	out, err := m.gh.Read(ctx, "project", "item-list", number, "--owner", p.Owner, "--format", "json", "--limit", "10000")
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []struct {
			Status  string `json:"status"`
			Content struct {
				URL string `json:"url"`
			} `json:"content"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil || list.Items == nil {
		return nil, m.refuse("check `gh project item-list "+number+" --owner "+p.Owner+"`", "gh printed no list of the Project's items")
	}
	statuses := make(map[string]string, len(list.Items))
	for _, it := range list.Items {
		statuses[it.Content.URL] = it.Status
	}
	return statuses, nil
}

// Blocker is an issue another one is blocked by.
type Blocker struct {
	Repo   string
	Number int
}

var (
	dependencyHeading = regexp.MustCompile(`^#{2,3}\s+Dependencies`)
	anyHeading        = regexp.MustCompile(`^#{1,6}\s`)
	blockedByRef      = regexp.MustCompile(`(?i)\bblocked by\s+([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#([0-9]+)`)
)

// Blockers are the "Blocked by [owner/repo]#N" references of an issue body's
// Dependencies section, as plan-to-issues writes it; a reference without a
// repository is to repo. Fenced code is skipped, as publish reads the section:
// a heading or a reference quoted in a fence is not one.
func Blockers(body, repo string) []Blocker {
	var out []Blocker
	in := false
	lines := strings.Split(body, "\n")
	fenced, _ := publish.FencedLines(lines)
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		switch {
		case fenced[i]:
		case dependencyHeading.MatchString(line):
			in = true
		case anyHeading.MatchString(line):
			in = false
		case in:
			for _, mm := range blockedByRef.FindAllStringSubmatch(line, -1) {
				n, err := strconv.Atoi(mm[2])
				if err != nil {
					continue
				}
				r := mm[1]
				if r == "" {
					r = repo
				}
				out = append(out, Blocker{Repo: r, Number: n})
			}
		}
	}
	return out
}

// exhaustedNext is the next action of a run that spent its
// budgets.milestone_issues: a new run delivers the issues left, once this
// one, which holds the worktree, has ended, and once readyNext is done.
func (m *milestoneRun) exhaustedNext(number int) string {
	return "end this run with `prodcaptain abandon " + m.in.RunID() + "`; " + m.readyNext() +
		"then deliver the rest with a new run: `prodcaptain run deliver-milestone milestone=" + strconv.Itoa(number) + "`"
}

// readyNext is what a next action that starts a new milestone run says first
// about the pull requests this run left at readiness, ending in "; ". A new
// run's ledger starts empty, and it picks again each issue still open. With
// auto-merge off, merging a pull request closes its issue; an issue whose
// pull request is only closed stays open, and its new child delivers it again
// with a new pull request (#217). With auto-merge on, this run merged each
// pull request it left at readiness, and readyNext is empty.
func (m *milestoneRun) readyNext() string {
	if m.run.Params["auto_merge"] == "true" {
		return ""
	}
	return "merge the pull requests this run left at readiness, which " + LedgerFile +
		" in its run folder lists, or close the issue of each one you don't merge, which a new run would deliver again; "
}
