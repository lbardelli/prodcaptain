package milestone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// Promotion (J3b.11, ADR-028): promote-milestone promotes a milestone run's
// release-candidate branch to the base branch. milestone.promote opens one
// pull request from the branch to the base branch, or reuses the open one,
// with the run's overview and the exact changes it promotes, and parks the
// run as blocked until the operator merges it on GitHub, where the base
// branch's required checks and rules apply; milestone.promoted then closes
// each issue whose change it promoted, unless it has criteria not
// confirmed, and records the outcome in the milestone run's ledger. Neither
// takes a worktree claim or edits a file: git only fetches and compares.
const (
	PromoteName     = "milestone.promote"
	PromotedName    = "milestone.promoted"
	PromoteWorkflow = "promote-milestone"
)

// PromoteCommand is the command that promotes the release-candidate branch
// of the milestone run run.
func PromoteCommand(run string) string {
	return "prodcaptain run " + PromoteWorkflow + " run=" + run
}

// delivered reports whether an issue was merged into the release-candidate
// branch by this run.
func (l Ledger) delivered() bool {
	for _, it := range l.Items {
		if it.State == StateMerged {
			return true
		}
	}
	return false
}

// PromoteLabel is the label of the action that promotes a release-candidate
// branch to base.
func PromoteLabel(base string) string { return "Promote RC to " + base }

// Promotable says why the milestone run info's release-candidate branch
// can't be promoted now; "" when it can: the run has ended, records the
// branch, and its promotion isn't merged yet.
func Promotable(info runs.Info, led Ledger) string {
	switch {
	case info.Workflow != Workflow:
		return "run " + info.ID + " is not a milestone run"
	case led.RC == nil || led.RC.Branch == "":
		return "run " + info.ID + " records no release-candidate branch: it delivered to the base branch"
	case info.Status != runs.Completed && info.Status != runs.Failed && info.Status != runs.Abandoned:
		return "run " + info.ID + " has not ended: it is " + info.Status
	case !led.delivered():
		return "run " + info.ID + " delivered nothing to " + led.RC.Branch + ", so there is nothing to promote"
	case led.Promotion != nil && led.Promotion.State == PromotionMerged:
		return fmt.Sprintf("%s was promoted to %s already, in pull request #%d", led.RC.Branch, led.RC.Base, led.Promotion.PR.Number)
	}
	return ""
}

// promotion opens the milestone run with.run names, whose ledger the step
// then reads and writes, in place of its own.
func (m *milestoneRun) promotion() (runs.Info, error) {
	id := strings.TrimSpace(m.in.With["run"])
	if id == "" {
		return runs.Info{}, errors.New("with.run must name the milestone run to promote")
	}
	home, ok := runs.HomeOf(m.in.RunDir)
	if !ok {
		return runs.Info{}, fmt.Errorf("the run folder %s is not in a ProdCaptain home", m.in.RunDir)
	}
	dir, err := runs.Find(home, id)
	if err != nil {
		return runs.Info{}, &refusal{reason: fmt.Sprintf("there is no run %s to promote: %v", id, err), next: "pick a milestone run that has ended, with `prodcaptain runs`, then start this one again for it"}
	}
	info, err := runs.Status(dir)
	if err != nil {
		return runs.Info{}, err
	}
	if info.Project != m.run.Project {
		return runs.Info{}, &refusal{reason: fmt.Sprintf("run %s is of project %s, not %s", id, info.Project, m.run.Project), next: "start the promotion from that project's worktree"}
	}
	if m.ledger, err = ReadLedger(dir); err != nil {
		return runs.Info{}, err
	}
	m.ledger.Repo = m.settings.GitHub.Repo
	m.ledgerDir = dir
	return info, nil
}

// promote is milestone.promote (J3b.11): with.run is the milestone run whose
// release-candidate branch it promotes. It reads the promotion's pull
// request the milestone run recorded, else the open one from the branch to
// the base branch, else opens one; its description is the run's overview,
// the commits and files it promotes, and the conflict with the base branch
// when there is one, written again whenever the branch or the base branch
// moved. It closes no issue: the issues are named without a closing
// keyword, as ProdCaptain closes them after the merge, unless their
// criteria aren't confirmed. Until the pull request is merged, the run
// parks as blocked, and its resume reads it again; one closed without a
// merge fails the step with its next action. Captures: pr, url and merged.
func (m *milestoneRun) promote(ctx context.Context) (steps.Result, error) {
	info, err := m.promotion()
	if err != nil {
		return steps.Result{}, err
	}
	p := m.ledger.Promotion
	if p == nil || p.State != PromotionMerged {
		if why := Promotable(info, m.ledger); why != "" {
			return steps.Result{}, &refusal{reason: why, next: "promote a milestone run that has ended and delivered to a release-candidate branch"}
		}
	}
	rc, base := m.ledger.RC, m.ledger.RC.Base
	if p == nil {
		m.ledger.Promotion = &Promotion{State: PromotionOpen}
		p = m.ledger.Promotion
	}
	// Until it is merged, the promotion is this run's: the latest one that
	// took it over is the one its next action resumes.
	if p.State != PromotionMerged {
		p.Run = m.in.RunID()
	}
	result := func() steps.Result {
		captures := map[string]string{"merged": strconv.FormatBool(p.State == PromotionMerged), "pr": "", "url": ""}
		if p.PR != nil {
			captures["pr"], captures["url"] = strconv.Itoa(p.PR.Number), p.PR.URL
		}
		return steps.Result{Outcome: steps.OK(), Output: p, Captures: captures}
	}
	// One recorded merged without the head it merged is read again, to
	// record it.
	if p.State == PromotionMerged && (p.MergedHead != "" || p.PR == nil) {
		return result(), nil
	}
	var pr *livePR
	if p.PR != nil {
		live, err := m.viewPR(ctx, p.PR.Number)
		if err != nil {
			return steps.Result{}, err
		}
		pr = &live
	} else if pr, err = m.openPromotion(ctx, rc.Branch, base); err != nil {
		return steps.Result{}, err
	}
	if pr != nil {
		switch strings.ToUpper(pr.State) {
		case "MERGED":
			if res, ok, err := m.verifyPromotion(ctx, p, *pr); err != nil || !ok {
				return res, err
			}
			p.PR, p.State, p.Conflict = &PR{Number: pr.Number, URL: pr.URL}, PromotionMerged, ""
			p.MergedHead = pr.HeadRefOid
			if pr.MergeCommit != nil {
				p.Commit = pr.MergeCommit.Oid
			}
			return result(), m.save()
		case "CLOSED":
			p.PR, p.State = &PR{Number: pr.Number, URL: pr.URL}, PromotionClosed
			if err := m.save(); err != nil {
				return steps.Result{}, err
			}
			return steps.Result{Outcome: steps.Failed(
				fmt.Sprintf("pull request #%d, which promotes %s to %s, was closed without being merged", pr.Number, rc.Branch, base),
				"reopen it on GitHub, then `"+m.resume()+"`")}, nil
		}
		if why := notPromotion(*pr, rc.Branch, base); why != "" {
			return steps.Result{Outcome: steps.Failed(
				fmt.Sprintf("pull request #%d doesn't promote %s to %s: %s", pr.Number, rc.Branch, base, why),
				"set its base branch to "+base+" on GitHub, or close it, then `"+m.resume()+"`")}, nil
		}
	}
	ch, err := m.promoted(ctx, rc.Branch, base)
	if err != nil {
		return steps.Result{}, err
	}
	if pr == nil && ch.log == "" {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("%s holds nothing that %s lacks, so there is nothing to promote", rc.Branch, base),
			"nothing: the milestone's changes are on "+base+" already")}, nil
	}
	body := m.promotionBody(info, ch)
	title := "Promote " + rc.Branch + " to " + base
	if pr == nil {
		out, err := m.gh.Do(ctx, ghx.Request{
			Args:  []string{"pr", "create", "--repo", m.ledger.Repo, "--base", base, "--head", rc.Branch, "--title", title, "--body-file", "-"},
			Stdin: []byte(body), Write: true,
		})
		if err != nil {
			return steps.Result{}, err
		}
		mm := createdPR.FindStringSubmatch(string(out))
		if mm == nil {
			return steps.Result{}, &refusal{reason: "gh created a pull request but printed no URL", next: "check `gh pr list --repo " + m.ledger.Repo + " --head " + rc.Branch + "`, then `" + m.resume() + "`"}
		}
		n, _ := strconv.Atoi(mm[2])
		p.PR = &PR{Number: n, URL: mm[1]}
	} else {
		p.PR = &PR{Number: pr.Number, URL: pr.URL}
		// Written again when either branch moved, or on a pull request the
		// run didn't write yet.
		if p.Head != ch.head || p.BaseHead != ch.baseHead {
			if _, err := m.gh.Do(ctx, ghx.Request{
				Args:  []string{"pr", "edit", strconv.Itoa(pr.Number), "--repo", m.ledger.Repo, "--body-file", "-"},
				Stdin: []byte(body), Write: true,
			}); err != nil {
				return steps.Result{}, err
			}
		}
	}
	p.Head, p.BaseHead, p.Conflict, p.State = ch.head, ch.baseHead, ch.conflict, PromotionOpen
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	reason := fmt.Sprintf("pull request #%d promotes %s to %s; it waits for you to merge it on GitHub, where %s's required checks and rules apply", p.PR.Number, rc.Branch, base, base)
	next := "merge it on GitHub (" + p.PR.URL + ") once its checks pass, then `" + m.resume() + "`, which records it and closes the promoted issues"
	if ch.conflict != "" {
		reason += "; " + ch.conflict
		next = "resolve the conflict on " + rc.Branch + ", merge the pull request on GitHub (" + p.PR.URL + ") once its checks pass, then `" + m.resume() + "`"
	}
	res := result()
	res.Outcome = steps.Blocked(reason, next)
	return res, nil
}

// notPromotion says why pr isn't one from the release-candidate branch rc to
// base in the repository itself; "" when it is.
func notPromotion(pr livePR, rc, base string) string {
	switch {
	case pr.IsCrossRepository:
		return "it comes from another repository"
	case pr.HeadRefName != rc:
		return "it comes from " + pr.HeadRefName
	case pr.BaseRefName != base:
		return "it targets " + pr.BaseRefName
	}
	return ""
}

// verifyPromotion tells whether pr, which GitHub shows merged, is the
// promotion the run reviewed: from the release-candidate branch, into the
// base branch, whose history on origin holds its merge commit. One merged
// elsewhere is dropped, so a resume opens another. The operator merges on
// GitHub, where nothing holds the merge to the revisions its description was
// written for: when it merged others, the run parks once, saying what else it
// holds, and only the resume after it, with the same merge, is ok.
func (m *milestoneRun) verifyPromotion(ctx context.Context, p *Promotion, pr livePR) (steps.Result, bool, error) {
	rc, base := m.ledger.RC.Branch, m.ledger.RC.Base
	if why := notPromotion(pr, rc, base); why != "" {
		*p = Promotion{Run: p.Run, State: PromotionOpen}
		if err := m.save(); err != nil {
			return steps.Result{}, false, err
		}
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("pull request #%d was merged, but it didn't promote %s to %s: %s; no issue is closed", pr.Number, rc, base, why),
			"`"+m.resume()+"`, which opens a pull request from "+rc+" to "+base+"; restore "+rc+" on GitHub first if the merge deleted it")}, false, nil
	}
	if _, err := m.baseHead(ctx); err != nil {
		return steps.Result{}, false, err
	}
	commit := ""
	if pr.MergeCommit != nil {
		commit = pr.MergeCommit.Oid
	}
	in, err := m.holds(ctx, "refs/remotes/origin/"+base, commit)
	if err != nil {
		return steps.Result{}, false, err
	}
	if !in {
		return steps.Result{Outcome: steps.Failed(
			fmt.Sprintf("GitHub shows pull request #%d merged, but %s on origin doesn't hold its merge commit; no issue is closed", pr.Number, base),
			"check pull request #"+strconv.Itoa(pr.Number)+" and "+base+" on GitHub, then `"+m.resume()+"`")}, false, nil
	}
	if p.Moved == commit {
		return steps.Result{}, true, nil
	}
	if err := m.fetchPromoted(ctx, pr.Number, pr.HeadRefOid); err != nil {
		return steps.Result{}, false, err
	}
	what, err := m.movedSince(ctx, p, pr.HeadRefOid, commit)
	if err != nil || len(what) == 0 {
		return steps.Result{}, err == nil, err
	}
	p.PR, p.Moved, p.Conflict = &PR{Number: pr.Number, URL: pr.URL}, commit, ""
	if err := m.save(); err != nil {
		return steps.Result{}, false, err
	}
	return steps.Result{
		Outcome: steps.Blocked(
			fmt.Sprintf("pull request #%d was merged at other revisions than the ones this run showed: %s", pr.Number, strings.Join(what, "; ")),
			"check that "+base+" is as you want it ("+pr.URL+"), then `"+m.resume()+"`, which records the promotion and closes the promoted issues"),
		Output:   p,
		Captures: map[string]string{"merged": "false", "pr": strconv.Itoa(pr.Number), "url": pr.URL},
	}, false, nil
}

// maxMoved bounds the commits movedSince names for each branch.
const maxMoved = 10

// movedSince says what the merge commit of the promotion merged besides the
// revisions its description was written for, p.Head and p.BaseHead: head,
// when it isn't p.Head, and each commit the base branch had gained. None when
// it merged exactly those.
func (m *milestoneRun) movedSince(ctx context.Context, p *Promotion, head, commit string) ([]string, error) {
	rc, base := m.ledger.RC.Branch, m.ledger.RC.Base
	// since is a branch's change from was, with the commits args list.
	since := func(branch, was string, skip string, args ...string) (string, error) {
		if was == "" {
			return branch + " was not reviewed", nil
		}
		if _, err := m.git.Run(ctx, "cat-file", "-e", was+"^{commit}"); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return branch + " no longer has the revision " + short(was), nil
		}
		out, err := m.git.Run(ctx, append([]string{"log", "--format=%H %h %s"}, args...)...)
		if err != nil {
			return "", err
		}
		var lines []string
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if sha, text, _ := strings.Cut(line, " "); sha != "" && sha != skip {
				lines = append(lines, text)
			}
		}
		if len(lines) == 0 {
			return "", nil
		}
		more := ""
		if len(lines) > maxMoved {
			lines, more = lines[:maxMoved], ", and more"
		}
		return branch + " gained " + strings.Join(lines, ", ") + more, nil
	}
	var what []string
	if head != p.Head {
		s, err := since(rc, p.Head, "", p.Head+".."+head)
		if err != nil {
			return nil, err
		}
		if s == "" {
			s = rc + " went back to " + short(head)
		}
		what = append(what, s)
	}
	// Whatever the merge method, what the merge holds besides the reviewed
	// base branch, the promoted commits, or their copies in a rebase, and the
	// merge commit itself is what the base branch gained.
	s, err := since(base, p.BaseHead, commit, "--cherry-pick", "--right-only", head+"..."+commit, "^"+p.BaseHead)
	if err != nil {
		return nil, err
	}
	if s != "" {
		what = append(what, s)
	}
	return what, nil
}

// createdPR is the URL gh pr create prints.
var createdPR = regexp.MustCompile(`(https?://\S+/pull/([0-9]+))\s*$`)

// openPromotion is the open pull request from branch to base in the
// repository itself; nil when there is none.
func (m *milestoneRun) openPromotion(ctx context.Context, branch, base string) (*livePR, error) {
	out, err := m.gh.Read(ctx, "pr", "list", "--repo", m.ledger.Repo, "--head", branch, "--base", base, "--state", "open", "--limit", "100",
		"--json", "number,url,state,headRefOid,headRefName,baseRefName,isCrossRepository,mergeCommit")
	if err != nil {
		return nil, err
	}
	var prs []livePR
	if err := json.Unmarshal(out, &prs); err != nil || prs == nil {
		return nil, fmt.Errorf("gh pr list --head %s printed no list of pull requests", branch)
	}
	for i := range prs {
		if !prs[i].IsCrossRepository && prs[i].BaseRefName == base {
			return &prs[i], nil
		}
	}
	return nil, nil
}

// changes are what a promotion promotes: the heads of the two branches, the
// commits on the release-candidate branch that the base branch lacks, one
// line each, the files they change, and the conflict with the base branch,
// "" when the merge applies cleanly.
type changes struct {
	head, baseHead, log, stat, conflict string
}

// maxLogLines bounds the commits a promotion's description lists.
const maxLogLines = 200

// promoted reads what promoting branch to base promotes, in git, without
// touching the worktree.
func (m *milestoneRun) promoted(ctx context.Context, branch, base string) (changes, error) {
	tracking, rcTracking := "refs/remotes/origin/"+base, "refs/remotes/origin/"+branch
	if _, err := m.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":"+tracking, "+refs/heads/"+branch+":"+rcTracking); err != nil {
		return changes{}, err
	}
	var c changes
	for _, x := range []struct {
		ref string
		to  *string
	}{{tracking, &c.baseHead}, {rcTracking, &c.head}} {
		sha, err := m.git.Run(ctx, "rev-parse", "--verify", x.ref+"^{commit}")
		if err != nil {
			return changes{}, err
		}
		*x.to = strings.TrimSpace(sha)
	}
	log, err := m.git.Run(ctx, "log", "--format=%h %s", "-n", strconv.Itoa(maxLogLines+1), c.baseHead+".."+c.head)
	if err != nil {
		return changes{}, err
	}
	c.log = strings.TrimRight(log, "\n")
	if c.log == "" {
		return c, nil
	}
	if c.stat, err = m.git.Run(ctx, "diff", "--stat", "--no-color", c.baseHead+"..."+c.head); err != nil {
		return changes{}, err
	}
	c.stat = strings.TrimRight(c.stat, "\n")
	if _, err := m.git.Run(ctx, "merge-tree", "--write-tree", "--no-messages", c.baseHead, c.head); err != nil {
		var gitErr *gitx.Error
		if !errors.As(err, &gitErr) || strings.TrimSpace(gitErr.Stderr) != "" {
			return changes{}, err
		}
		c.conflict = fmt.Sprintf("%s conflicts with %s at %s: the pull request can't be merged until the conflict is resolved on %s", branch, base, short(c.baseHead), branch)
	}
	return c, nil
}

// promotionBody is the promotion pull request's description: the milestone
// run's overview, then the exact changes it promotes. It names each issue
// without a closing keyword.
func (m *milestoneRun) promotionBody(info runs.Info, c changes) string {
	var b strings.Builder
	rc := m.ledger.RC
	fmt.Fprintf(&b, "Promotes the release-candidate branch `%s` of milestone %s to `%s` (J3b.11), as milestone run %s delivered it. ProdCaptain closes each promoted issue once this pull request is merged, unless its criteria aren't all confirmed.\n\n",
		rc.Branch, milestoneName(m.ledger.Milestone), rc.Base, info.ID)
	fmt.Fprintf(&b, "Compare: %s\n", rc.Compare)
	if c.conflict != "" {
		fmt.Fprintf(&b, "\n**Conflict:** %s.\n", c.conflict)
	}
	b.WriteString(Overview(m.ledger, info, m.allRuns()))
	commits := strings.Split(c.log, "\n")
	more := ""
	if len(commits) > maxLogLines {
		commits, more = commits[:maxLogLines], "\n…and more: see the compare link.\n"
	}
	fmt.Fprintf(&b, "\n## Changes promoted\n\nAt `%s`, onto `%s` at `%s`:\n\n```\n%s\n```\n%s\n```\n%s\n```\n", short(c.head), rc.Base, short(c.baseHead), strings.Join(commits, "\n"), more, c.stat)
	return unclose(b.String())
}

// allRuns are the runs of the home, for Approve and merge's merges; nil when
// they can't be read.
func (m *milestoneRun) allRuns() []runs.Info {
	home, ok := runs.HomeOf(m.in.RunDir)
	if !ok {
		return nil
	}
	all, _ := runs.List(home)
	return all
}

// milestoneName is a milestone's title, or its number.
func milestoneName(ms Milestone) string {
	if ms.Title != "" {
		return ms.Title
	}
	return "#" + strconv.Itoa(ms.Number)
}

// closing is a closing keyword GitHub reads, before an issue reference.
var closing = regexp.MustCompile(`(?i)\b(close[sd]?|fix(?:e[sd])?|resolve[sd]?)(\s*:?\s+)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#([0-9]+)\b`)

// unclose writes each closing keyword before an issue reference so GitHub
// doesn't read it, as a quoted commit subject may hold one: the promotion
// closes no issue itself.
func unclose(text string) string {
	return closing.ReplaceAllString(text, "${1}${2}issue ${3}${4}")
}

// Overview is the Markdown overview of the milestone run info, with its
// ledger led: its release-candidate branch, the round's pull request, and
// each issue merged there, waiting or set aside, with its pull request,
// reason and next action; then the issues that wait. all are the home's
// runs, for the merges Approve and merge made.
func Overview(led Ledger, info runs.Info, all []runs.Info) string {
	var b strings.Builder
	if r, ok, err := ReadRound(info.Dir); err == nil && ok && r.PR != nil {
		state := "not merged"
		if r.Merged() {
			state = "merged"
		}
		fmt.Fprintf(&b, "\nContract round: pull request #%d, %s.\n", r.PR.Number, state)
	}
	b.WriteString("\n## Issues\n\n")
	items := Settled(led.Items, all, info.Project)
	if len(items) == 0 {
		b.WriteString("None.\n")
	}
	for _, it := range items {
		fmt.Fprintf(&b, "- #%d %s: %s", it.Issue, it.Title, StateWords(it.State))
		if it.PR != nil {
			fmt.Fprintf(&b, ", pull request #%d", it.PR.Number)
		}
		if it.State != StateMerged && it.Reason != "" {
			fmt.Fprintf(&b, ". Why: %s", strings.TrimSuffix(it.Reason, "."))
		}
		if it.State != StateMerged && it.Next != "" {
			fmt.Fprintf(&b, ". Next: %s", strings.TrimSuffix(it.Next, "."))
		}
		b.WriteString("\n")
	}
	if len(led.Waiting) > 0 {
		b.WriteString("\n## Issues that wait\n\n")
		for _, w := range led.Waiting {
			if led.item(w.Issue) == nil {
				fmt.Fprintf(&b, "- #%d %s: %s\n", w.Issue, w.Title, w.Reason)
			}
		}
	}
	return b.String()
}

// StateWords are an item's state in plain words, for the overview.
func StateWords(state string) string {
	switch state {
	case StateMerged:
		return "merged into the release-candidate branch"
	case StateReady:
		return "ready, not merged"
	case StateClosed:
		return "closed with its report, with no change to make"
	case StateWaitingApproval:
		return "waits for the approval of its contract changes"
	case StateSetAside:
		return "set aside"
	case StateSkipped:
		return "skipped"
	case StateDelivering:
		return "not delivered"
	}
	return state
}

// promotedIssues is milestone.promoted (J3b.11), once the promotion's pull
// request is merged: it closes, each with a comment, every open issue whose
// change it promoted, the ones whose pull request, merged into the
// release-candidate branch by this run, Approve and merge or an earlier run
// of the milestone, has its merge commit in the head the promotion merged;
// except one with criteria not confirmed, which stays open (J3.10). It
// records in the milestone run's ledger the issues it closed, the ones it
// left open, and the ones the promotion left out, each with why: one merged
// into the branch after that head, or with no merge commit to tell, is left
// out too. A resume closes only the ones left. With: run. Captures: closed,
// left_open and left_out, their numbers.
func (m *milestoneRun) promotedIssues(ctx context.Context) (steps.Result, error) {
	info, err := m.promotion()
	if err != nil {
		return steps.Result{}, err
	}
	p := m.ledger.Promotion
	if p == nil || p.State != PromotionMerged || p.PR == nil || p.MergedHead == "" {
		return steps.Result{}, errors.New("the promotion's pull request is not recorded as merged, with the head it merged: milestone.promote comes first")
	}
	rc := m.ledger.RC
	if err := m.fetchPromoted(ctx, p.PR.Number, p.MergedHead); err != nil {
		return steps.Result{}, err
	}
	inRC, err := m.mergedInto(ctx, rc.Branch)
	if err != nil {
		return steps.Result{}, err
	}
	all := m.allRuns()
	items := Settled(m.ledger.Items, all, info.Project)
	merged := map[int]int{}     // issue → its pull request merged into the branch
	commits := map[int]string{} // issue → that pull request's merge commit
	titles := map[int]string{}
	for issue, pr := range inRC {
		merged[issue] = pr.Number
		if pr.MergeCommit != nil {
			commits[issue] = *pr.MergeCommit
		}
	}
	for _, w := range m.ledger.Waiting {
		titles[w.Issue] = w.Title
	}
	p.Out = []Waiting{}
	for _, it := range items {
		titles[it.Issue] = it.Title
		switch {
		case it.State == StateMerged && it.PR != nil:
			commit := ""
			if it.Merge != nil {
				commit = it.Merge.Commit
			}
			if commit == "" { // merged by Approve and merge
				_, approved := approvedMerge(all, info.Project, it.PR.Number)
				commit = approved.Commit
			}
			if pr, ok := inRC[it.Issue]; commit == "" && ok && pr.Number == it.PR.Number && pr.MergeCommit != nil {
				commit = *pr.MergeCommit
			}
			merged[it.Issue], commits[it.Issue] = it.PR.Number, commit
		case it.State == StateClosed:
			// Closed with its report, with no change to promote (#71).
		case merged[it.Issue] == 0:
			why := StateWords(it.State)
			if it.Reason != "" {
				why += ": " + it.Reason
			}
			p.Out = append(p.Out, Waiting{Issue: it.Issue, Title: it.Title, Reason: why})
		}
	}
	for _, w := range m.ledger.Waiting {
		if m.ledger.item(w.Issue) == nil && merged[w.Issue] == 0 {
			p.Out = append(p.Out, w)
		}
	}
	// Promoted are the merged ones whose change the promotion's head holds.
	promoted := map[int]int{} // issue → its pull request
	for _, issue := range slices.Sorted(maps.Keys(merged)) {
		pr, commit := merged[issue], commits[issue]
		var why string
		switch in, err := m.holds(ctx, p.MergedHead, commit); {
		case err != nil:
			return steps.Result{}, err
		case commit == "":
			why = fmt.Sprintf("pull request #%d records no merge commit, so whether pull request #%d promoted its change can't be told", pr, p.PR.Number)
		case !in:
			why = fmt.Sprintf("pull request #%d was merged into %s at %s, which the head %s that pull request #%d promoted doesn't hold: its change is not on %s",
				pr, rc.Branch, short(commit), short(p.MergedHead), p.PR.Number, rc.Base)
		default:
			promoted[issue] = pr
			continue
		}
		p.Out = append(p.Out, Waiting{Issue: issue, Title: titles[issue], Reason: why})
	}
	slices.SortStableFunc(p.Out, func(a, b Waiting) int { return a.Issue - b.Issue })
	records, err := criteria.List(m.home, m.run.Project)
	if err != nil {
		return steps.Result{}, err
	}
	p.Open = []Waiting{}
	for _, issue := range slices.Sorted(maps.Keys(promoted)) {
		if slices.Contains(p.Closed, issue) {
			continue
		}
		if i := slices.IndexFunc(records, func(r criteria.Record) bool {
			// A record an earlier pull request left is not the promoted one's.
			return r.Issue == issue && strings.EqualFold(r.Repo, m.ledger.Repo) && r.PR >= promoted[issue] && !r.AllConfirmed()
		}); i >= 0 {
			r := records[i]
			why := fmt.Sprintf("criteria not confirmed: record each outcome with `prodcaptain criteria %s <n> %s|%s`, which closes it once all are confirmed", r.Run, criteria.Confirmed, criteria.NotMet)
			if len(r.Open()) == 0 {
				why = "a criterion is not met: a new run delivers it again"
			}
			p.Open = append(p.Open, Waiting{Issue: issue, Title: titles[issue], Reason: why, PR: promoted[issue]})
			continue
		}
		state, err := m.issueState(ctx, m.ledger.Repo, issue)
		if err != nil {
			return steps.Result{}, err
		}
		if state == "open" {
			comment := fmt.Sprintf("Promoted to %s in pull request #%d, with milestone %s's release-candidate branch %s, where pull request #%d delivered it.",
				rc.Base, p.PR.Number, milestoneName(m.ledger.Milestone), rc.Branch, promoted[issue])
			if _, err := m.gh.Write(ctx, "issue", "close", strconv.Itoa(issue), "--repo", m.ledger.Repo, "--comment", comment); err != nil {
				return steps.Result{}, err
			}
		}
		p.Closed = append(p.Closed, issue)
		if err := m.save(); err != nil {
			return steps.Result{}, err
		}
	}
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	numbers := func(ws []Waiting) string {
		out := make([]string, len(ws))
		for i, w := range ws {
			out[i] = "#" + strconv.Itoa(w.Issue)
		}
		return strings.Join(out, ", ")
	}
	closed := make([]string, len(p.Closed))
	for i, n := range p.Closed {
		closed[i] = "#" + strconv.Itoa(n)
	}
	return steps.Result{Outcome: steps.OK(), Output: p, Captures: map[string]string{
		"closed": strings.Join(closed, ", "), "left_open": numbers(p.Open), "left_out": numbers(p.Out)}}, nil
}

// PromotedPR tells whether a promotion of the release-candidate branch rc of
// one of the project's milestone runs, of all, is recorded as merged with
// issue's pull request pr, leaving the issue open for its criteria.
func PromotedPR(all []runs.Info, project, rc string, issue, pr int) bool {
	for _, r := range all {
		if r.Project != project || r.Workflow != Workflow {
			continue
		}
		led, err := ReadLedger(r.Dir)
		if err != nil || led.RC == nil || led.RC.Branch != rc || led.Promotion == nil || led.Promotion.State != PromotionMerged {
			continue
		}
		if slices.ContainsFunc(led.Promotion.Open, func(w Waiting) bool { return w.Issue == issue && w.PR >= pr }) {
			return true
		}
	}
	return false
}

// fetchPromoted fetches head, the one the promotion's pull request pr merged, with
// its history, from the pull request's own ref, which GitHub keeps after
// the release-candidate branch is deleted or moves on.
func (m *milestoneRun) fetchPromoted(ctx context.Context, pr int, head string) error {
	if _, err := m.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "refs/pull/"+strconv.Itoa(pr)+"/head"); err != nil {
		return err
	}
	if _, err := m.git.Run(ctx, "cat-file", "-e", head+"^{commit}"); err != nil {
		return &refusal{reason: fmt.Sprintf("the head %s that pull request #%d merged is not on origin", short(head), pr),
			next: "check pull request #" + strconv.Itoa(pr) + " on GitHub, then `" + m.resume() + "`"}
	}
	return nil
}

// holds tells whether head's history holds commit; false for no commit, or
// one git doesn't have, which the fetched head therefore doesn't hold.
func (m *milestoneRun) holds(ctx context.Context, head, commit string) (bool, error) {
	if commit == "" {
		return false, nil
	}
	if _, err := m.git.Run(ctx, "cat-file", "-e", commit+"^{commit}"); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil
	}
	_, err := m.git.Run(ctx, "merge-base", "--is-ancestor", commit, head)
	var gitErr *gitx.Error
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &gitErr) && strings.TrimSpace(gitErr.Stderr) == "" && ctx.Err() == nil:
		return false, nil // exit 1: not an ancestor
	}
	return false, err
}
