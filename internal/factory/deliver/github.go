package deliver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/steps"
)

// pullRequest is one of gh pr list's.
type pullRequest struct {
	Number      int    `json:"number"`
	URL         string `json:"url"`
	State       string `json:"state"`
	BaseRefName string `json:"baseRefName"`
	HeadRefOid  string `json:"headRefOid"` // deliver.pr@2 asks for it
	Body        string `json:"body"`
	// gh matches --head by the branch's name in any repository, forks
	// included.
	IsCrossRepository bool `json:"isCrossRepository"`
}

func (p pullRequest) open() bool { return strings.EqualFold(p.State, "open") }

var createdRE = regexp.MustCompile(`(https?://\S+/pull/([0-9]+))\s*$`)

// pr is deliver.pr: the branch's open pull request on the base is reused, an
// open one on another base is refused, and otherwise one is created. A closed
// or merged one counts for nothing: the branch name is the issue's, so every
// delivery of the issue has it, and GitHub keeps a closed pull request's head
// name after its branch is deleted (#217). An origin that
// isn't github.repo is refused first: a branch of that name there would be
// another one.
// Its inputs: title; issue (optional), which the pull request closes; and
// branch (optional), the run's by default. Its body is the run's handoff,
// between bodyStart and bodyEnd: a reused one whose block differs, as after a
// rerun with a new handoff, gets the run's block, and everything outside it is
// kept; one with no block gets it appended; one that has it is not written to.
// Captures: number, url and result (created or reused).
func (d *delivery) pr(ctx context.Context) (steps.Result, error) {
	title := oneLine(d.in.With["title"])
	if title == "" {
		return steps.Result{}, errors.New("deliver.pr needs with.title")
	}
	issue, err := d.number("issue")
	if err != nil {
		return steps.Result{}, err
	}
	branch, err := d.onBranch(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	if err := d.originIsRepo(ctx); err != nil {
		return steps.Result{}, err
	}
	fields, checked, base := "number,url,state,baseRefName,isCrossRepository,body", "", ""
	if d.listed {
		if checked, base, err = d.compared(ctx, branch); err != nil {
			return steps.Result{}, err
		}
		fields += ",headRefOid"
	}
	h, err := handoff.Read(d.in.RunDir)
	if err != nil {
		return steps.Result{}, fmt.Errorf("the pull request's body needs the run's validated handoff: %w", err)
	}
	text := body(issue, h)
	out, err := d.gh.Read(ctx, "pr", "list", "--repo", d.repo, "--head", branch, "--state", "open", "--limit", "1000",
		"--json", fields)
	if err != nil {
		return steps.Result{}, err
	}
	var prs []pullRequest
	if err := json.Unmarshal(out, &prs); err != nil || prs == nil {
		return steps.Result{}, d.refuse("check `gh pr list --repo "+d.repo+"`", "gh printed no list of pull requests, so none is created")
	}
	var elsewhere *pullRequest
	for i, p := range prs {
		switch {
		case p.IsCrossRepository, !p.open():
		case p.BaseRefName == d.base:
			if checked != "" && p.HeadRefOid != checked {
				return steps.Result{}, d.notChecked(branch, p.Number, fmt.Sprintf("shows %q, not the commit %s this run checked against the setup run's record", p.HeadRefOid, checked))
			}
			next, changed := reconciled(p.Body, text)
			if changed {
				if _, err := d.gh.Do(ctx, ghx.Request{
					Args:  []string{"pr", "edit", strconv.Itoa(p.Number), "--repo", d.repo, "--body-file", "-"},
					Stdin: []byte(next), Write: true,
				}); err != nil {
					return steps.Result{}, err
				}
				d.written()
			}
			if checked != "" {
				if err := d.readBack(ctx, branch, p.Number, checked, base); err != nil {
					return steps.Result{}, err
				}
			}
			return d.delivered(PR{Number: p.Number, URL: p.URL}, "reused", next, issue, h)
		default:
			elsewhere = &prs[i]
		}
	}
	if elsewhere != nil {
		return steps.Result{}, d.refuse("retarget or close it", "pull request #%d of %s targets %s, not %s", elsewhere.Number, branch, elsewhere.BaseRefName, d.base)
	}

	out, err = d.gh.Do(ctx, ghx.Request{
		Args:  []string{"pr", "create", "--repo", d.repo, "--base", d.base, "--head", branch, "--title", title, "--body-file", "-"},
		Stdin: []byte(text), Write: true,
	})
	if err != nil {
		return steps.Result{}, err
	}
	d.written()
	m := createdRE.FindStringSubmatch(string(out))
	if m == nil {
		return steps.Result{}, d.refuse("check `gh pr list --repo "+d.repo+"`", "gh created a pull request but printed no URL")
	}
	number, err := strconv.Atoi(m[2])
	if err != nil {
		return steps.Result{}, err
	}
	if checked != "" {
		// Origin may have moved between the check and the creation.
		if err := d.readBack(ctx, branch, number, checked, base); err != nil {
			return steps.Result{}, err
		}
	}
	return d.delivered(PR{Number: number, URL: m[1]}, "created", text, issue, h)
}

// readBack refuses pull request number unless GitHub shows it as the
// comparison this run checked against the setup run's record: the commit head
// of the branch of github.repo, against d.base where it forks from head at
// base. What a pull request shows is head against that merge-base, so d.base
// moved on since, or not yet seen moved by GitHub, changes nothing.
func (d *delivery) readBack(ctx context.Context, branch string, number int, head, base string) error {
	out, err := d.gh.Read(ctx, "pr", "view", strconv.Itoa(number), "--repo", d.repo, "--json", "headRefOid,baseRefName,baseRefOid,isCrossRepository")
	if err != nil {
		return err
	}
	var got struct {
		HeadRefOid        string `json:"headRefOid"`
		BaseRefName       string `json:"baseRefName"`
		BaseRefOid        string `json:"baseRefOid"`
		IsCrossRepository bool   `json:"isCrossRepository"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		return d.refuse("check `gh pr view "+strconv.Itoa(number)+" --repo "+d.repo+"`", "gh printed no pull request #%d, so what it shows is unknown", number)
	}
	if got.HeadRefOid == head && got.BaseRefName == d.base && !got.IsCrossRepository {
		same := got.BaseRefOid == base
		if !same {
			if same, err = d.sameFork(ctx, got.BaseRefOid, base, head); err != nil {
				return err
			}
		}
		if same {
			return nil
		}
	}
	shows := fmt.Sprintf("%s against %s at %s", got.HeadRefOid, got.BaseRefName, got.BaseRefOid)
	if got.IsCrossRepository {
		shows += ", from another repository"
	}
	return d.notChecked(branch, number, fmt.Sprintf("shows %s, not %s against %s at %s, the comparison this run checked against the setup run's record", shows, head, d.base, base))
}

// sameFork tells whether head forks from shown, the commit of d.base GitHub
// compares it with, where it forks from base. Git fetches d.base again when it
// doesn't hold shown, which origin may have got since the check.
func (d *delivery) sameFork(ctx context.Context, shown, base, head string) (bool, error) {
	if !objectID.MatchString(shown) {
		return false, nil
	}
	// cat-file -e answers no with exit status 1.
	held, err := d.holds(ctx, "cat-file", "-e", shown)
	if err == nil && !held {
		if _, err = d.run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+d.base+":refs/remotes/origin/"+d.base); err == nil {
			held, err = d.holds(ctx, "cat-file", "-e", shown)
		}
	}
	if err != nil || !held {
		return false, err
	}
	if kind, err := d.run(ctx, "cat-file", "-t", shown); err != nil || kind != "commit" {
		return false, err
	}
	want, err := d.run(ctx, "merge-base", base, head)
	if err != nil {
		return false, err
	}
	// merge-base answers none with exit status 1.
	fork, err := d.run(ctx, "merge-base", shown, head)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil && fork == want, err
}

// objectID is a git object ID, as gh prints one.
var objectID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// notChecked refuses pull request number, which shows what this run didn't
// check against the setup run's record, as why says.
func (d *delivery) notChecked(branch string, number int, why string) error {
	return &refusal{reason: fmt.Sprintf("pull request #%d %s", number, why), next: d.redo(branch, fmt.Sprintf("close pull request #%d", number))}
}

// redo is the next action of a refusal of deliver.pr@2, which comes after
// the save's commit: steps, then the commit undone, its files kept as they
// are, uncommitted, which the save, run again, finds and saves; then origin's
// branch deleted, and the save run again.
func (d *delivery) redo(branch string, steps ...string) string {
	commit := "HEAD"
	if n := len(d.ledger.Commits); n > 0 {
		commit = d.ledger.Commits[n-1].SHA
	}
	steps = append(steps,
		"undo the save's commit, keeping its files uncommitted, with `git reset --quiet "+commit+"^`",
		"delete origin's branch with `git push --quiet origin --delete "+shellQuote(branch)+"`, once you have kept any commit of yours on it")
	return strings.Join(steps, "; then ") + "; then " + d.in.AbandonThenRerun()
}

// pr2 is deliver.pr@2: deliver.pr, but the pull request it creates or reuses
// must compare the branch's head with origin/<base> as fetched now, and show
// only what deliver.commit@2 lets a commit hold: with.carry and with.only are
// that step's.
func (d *delivery) pr2(ctx context.Context) (steps.Result, error) {
	d.listed = true
	return d.pr(ctx)
}

// compared is the comparison the pull request must show: head, HEAD, which
// this run pushed and origin's branch is at, against base, origin/<base> as
// origin has it now. It refuses one origin's branch moved off, and one whose
// comparison is not the record: origin/<base> may have moved back since the
// commit.
func (d *delivery) compared(ctx context.Context, branch string) (head, base string, err error) {
	d.publishing = true
	tracking := "refs/remotes/origin/" + branch
	if _, err := d.run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+d.base+":refs/remotes/origin/"+d.base, "+refs/heads/"+branch+":"+tracking); err != nil {
		return "", "", err
	}
	if head, err = d.run(ctx, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return "", "", err
	}
	if base, err = d.run(ctx, "rev-parse", "--verify", "refs/remotes/origin/"+d.base+"^{commit}"); err != nil {
		return "", "", err
	}
	at, err := d.run(ctx, "rev-parse", "--verify", tracking+"^{commit}")
	if err != nil {
		return "", "", err
	}
	if at != head || d.ledger.Pushed != head {
		return "", "", &refusal{
			reason: fmt.Sprintf("origin/%s is at %s, not at %s, the commit this run checked and pushed", branch, at, head),
			next:   d.redo(branch, "see what moved it"),
		}
	}
	tree, err := d.run(ctx, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return "", "", err
	}
	return head, base, d.recorded(ctx, tree)
}

// delivered records pull request p, and its body, the one it has now, in the
// run folder (fetch.PRBodyFile), where the review cycle's roles read it. The
// criteria the handoff h lists as not confirmed go to issue's record under
// the ProdCaptain home, which outlives the run (J3.10): the issue stays open,
// and a milestone run doesn't deliver it again, until each has its outcome.
func (d *delivery) delivered(p PR, result, body string, issue int, h handoff.Handoff) (steps.Result, error) {
	if err := stateio.WriteFileDurable(filepath.Join(d.in.RunDir, fetch.PRBodyFile), []byte(body)); err != nil {
		return steps.Result{}, err
	}
	if _, err := criteria.Save(d.home, d.project, d.repo, issue, p.Number, d.in.RunID(), h.CriteriaNotConfirmed); err != nil {
		return steps.Result{}, err
	}
	d.ledger.PR = &p
	return d.done(map[string]string{"number": strconv.Itoa(p.Number), "url": p.URL, "result": result})
}

// body is the marked block of a pull request's body, from the agent's handoff: its summary, what
// happened to the user guide, the evidence of each production requirement, the
// database changes, the operator's actions and the assumptions the agent made.
// The reviewer reads the evidence here.
func body(issue int, h handoff.Handoff) string {
	var b strings.Builder
	// A criterion the run couldn't confirm keeps the issue open: the merge
	// doesn't close it, and its outcome is recorded later (J3.7, J3.10).
	switch {
	case issue != 0 && len(h.CriteriaNotConfirmed) > 0:
		fmt.Fprintf(&b, "Part of #%d\n\n", issue)
	case issue != 0:
		fmt.Fprintf(&b, "Closes #%d\n\n", issue)
	}
	fmt.Fprintf(&b, "## Summary\n%s\n", h.Summary)
	if len(h.CriteriaNotConfirmed) > 0 {
		b.WriteString("\n## Criteria not confirmed\n")
		// One line each, with the spaces of a command a criterion names
		// kept (#68).
		for _, c := range h.CriteriaNotConfirmed {
			fmt.Fprintf(&b, "- %s\n", criteria.JoinLines(c))
		}
	}
	fmt.Fprintf(&b, "\n## User guide\n%s\n", h.GuideDisposition.Line())
	var evidence, assumptions []string
	for _, e := range h.ProductionEvidence {
		evidence = append(evidence, e.Line())
	}
	for _, a := range h.Assumptions {
		assumptions = append(assumptions, a.Line())
	}
	for _, section := range []struct {
		title string
		items []string
	}{{"Production evidence", evidence}, {"DB changes", h.DBChanges}, {"Operator actions", h.OperatorActions}, {"Assumptions", assumptions}} {
		fmt.Fprintf(&b, "\n## %s\n", section.title)
		for _, item := range section.items {
			fmt.Fprintf(&b, "- %s\n", item)
		}
		if len(section.items) == 0 {
			b.WriteString("None.\n")
		}
	}
	text := b.String()
	if issue != 0 && len(h.CriteriaNotConfirmed) > 0 {
		text = unclosing(text, issue)
	}
	// A marker quoted in the handoff's text would cut the block short, so
	// it is written escaped: the block is always found whole.
	return bodyStart + "\n" + quoteMarkers.Replace(text) + bodyEnd + "\n"
}

// closingRef is a closing keyword GitHub reads, followed by an issue number.
var closingRef = regexp.MustCompile(`(?i)\b(close[sd]?|fix(?:e[sd])?|resolve[sd]?)(\s*:?\s+)#([0-9]+)\b`)

// unclosing writes each closing keyword the handoff's text quotes before
// #issue as `issue <n>`, so a body that says `Part of #<n>` never closes the
// issue all the same: GitHub closes it on any such line (J3.7).
func unclosing(text string, issue int) string {
	n := strconv.Itoa(issue)
	return closingRef.ReplaceAllStringFunc(text, func(m string) string {
		sub := closingRef.FindStringSubmatch(m)
		if sub[3] != n {
			return m
		}
		return sub[1] + sub[2] + "issue " + n
	})
}

// The markers around the part of a pull request's body that deliver.pr writes.
// Anything outside them, such as an operator's notes, is never changed.
const (
	bodyStart = "<!-- prodcaptain:handoff -->"
	bodyEnd   = "<!-- /prodcaptain:handoff -->"
)

// quoteMarkers escapes each marker in the handoff's text, as <!-\-, which
// Markdown shows as <!-- outside code.
var quoteMarkers = strings.NewReplacer(
	bodyStart, strings.Replace(bodyStart, "<!--", "<!-\\-", 1),
	bodyEnd, strings.Replace(bodyEnd, "<!--", "<!-\\-", 1))

// HandoffBlock is where the marked block deliver.pr writes sits in a pull
// request's body, markers included: the last start marker before the first
// end marker. ok is false when the body has none.
func HandoffBlock(text string) (start, end int, ok bool) {
	j := strings.Index(text, bodyEnd)
	if j < 0 {
		return 0, 0, false
	}
	i := strings.LastIndex(text[:j], bodyStart)
	if i < 0 {
		return 0, 0, false
	}
	return i, j + len(bodyEnd), true
}

// reconciled is current with its marked block replaced by block, or with
// block appended when it has none, and whether that changes it.
func reconciled(current, block string) (string, bool) {
	if i, end, ok := HandoffBlock(current); ok {
		if normalized(current[i:end]) == normalized(block) {
			return current, false
		}
		return current[:i] + strings.TrimSpace(block) + current[end:], true
	}
	if strings.TrimSpace(current) == "" {
		return block, true
	}
	return strings.TrimRight(current, "\r\n") + "\n\n" + block, true
}

// normalized is a pull request's body as compared: GitHub may store it with
// CRLF line ends and without the trailing newline.
func normalized(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
}

// comment is comment.post: it posts with.body on a pull request, with.pr or
// else the run's, once for each attempt of the step (see key). The comment
// starts with the marker <!-- factory:<run>:<step>:<attempt> -->, by which a
// comment posted before the run was stopped is found again. One that another
// run posted for the same step and attempt, as before a rerun, is edited to be
// this run's, so the pull request never gets a second one and never keeps an
// old one's content. Without a readable list of the comments nothing is posted.
// Captures: id, url and result (posted, found or updated).
func (d *delivery) comment(ctx context.Context) (steps.Result, error) {
	key, err := d.key(":")
	if err != nil {
		return steps.Result{}, err
	}
	marker := "<!-- factory:" + key + " -->"
	ofAnyRun := regexp.MustCompile(`^<!-- factory:[^:\s]+` + regexp.QuoteMeta(strings.TrimPrefix(key, d.in.RunID())+" -->"))
	text := d.in.With["body"]
	if strings.TrimSpace(text) == "" {
		return steps.Result{}, errors.New("comment.post needs with.body")
	}
	for _, c := range d.ledger.Comments {
		if c.Marker == marker {
			return d.commented(c, "found")
		}
	}
	number, err := d.number("pr")
	if err != nil {
		return steps.Result{}, err
	}
	if number == 0 {
		if d.ledger.PR == nil {
			return steps.Result{}, errors.New("no pull request to comment on: run deliver.pr first, or give with.pr")
		}
		number = d.ledger.PR.Number
	}
	// In a run with a review cycle, ProdCaptain's block of the description
	// first agrees with the fix rounds and the findings the cycle left as
	// criteria not confirmed, as the readiness comment then says (#326).
	if d.inReview() {
		if _, err := d.syncDescription(ctx, number, 0, 0); err != nil {
			return steps.Result{}, err
		}
	}

	comments, err := d.comments(ctx, number, "pull request")
	if err != nil {
		return steps.Result{}, err
	}
	var earlier int64 // the newest comment of another run
	for _, c := range comments {
		if strings.HasPrefix(c.Body, marker) {
			return d.commented(Comment{Marker: marker, ID: c.ID, URL: c.URL}, "found")
		} else if ofAnyRun.MatchString(c.Body) {
			earlier = c.ID
		}
	}

	path := fmt.Sprintf("repos/%s/issues/%d/comments", d.repo, number)
	method, result := "POST", "posted"
	if earlier != 0 {
		method, path, result = "PATCH", fmt.Sprintf("repos/%s/issues/comments/%d", d.repo, earlier), "updated"
	}
	posted, err := d.postComment(ctx, method, path, marker+"\n"+text, "pull request #"+strconv.Itoa(number))
	if err != nil {
		return steps.Result{}, err
	}
	return d.commented(Comment{Marker: marker, ID: posted.ID, URL: posted.URL}, result)
}

// ghComment is a comment of an issue or a pull request, as GitHub's API
// gives it.
type ghComment struct {
	ID   int64  `json:"id"`
	URL  string `json:"html_url"`
	Body string `json:"body"`
}

// comments are the comments of issue or pull request number, what names which
// of the two it is. Without a readable list, nothing is to be posted: the
// delivery refuses.
func (d *delivery) comments(ctx context.Context, number int, what string) ([]ghComment, error) {
	path := fmt.Sprintf("repos/%s/issues/%d/comments", d.repo, number)
	out, err := d.gh.Read(ctx, "api", "--paginate", "--slurp", path+"?per_page=100")
	if err != nil {
		return nil, err
	}
	// Even with no comment there is one page, an empty list. Anything less is
	// no answer.
	var pages [][]ghComment
	var all []ghComment
	unreadable := json.Unmarshal(out, &pages) != nil || len(pages) == 0
	for _, page := range pages {
		unreadable = unreadable || page == nil
		for _, c := range page {
			unreadable = unreadable || c.ID == 0
			all = append(all, c)
		}
	}
	if unreadable {
		return nil, d.refuse("check `gh api "+path+"`", "gh printed no list of the comments of %s #%d, so none is posted", what, number)
	}
	return all, nil
}

// postComment posts body with method (POST a new comment, or PATCH one) at
// the API path, and is the comment GitHub gives back; on is what it is on, for
// the refusal when GitHub gives no ID.
func (d *delivery) postComment(ctx context.Context, method, path, body, on string) (ghComment, error) {
	var posted ghComment
	request, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return posted, err
	}
	out, err := d.gh.Do(ctx, ghx.Request{Args: []string{"api", "--method", method, path, "--input", "-"}, Stdin: request, Write: true})
	if err != nil {
		return posted, err
	}
	d.written()
	if err := json.Unmarshal(out, &posted); err != nil || posted.ID == 0 {
		return posted, d.refuse("check the comments of "+on, "GitHub took the comment but gave no ID for it")
	}
	return posted, nil
}

func (d *delivery) commented(c Comment, result string) (steps.Result, error) {
	known := false
	for _, have := range d.ledger.Comments {
		known = known || have.Marker == c.Marker
	}
	if !known {
		d.ledger.Comments = append(d.ledger.Comments, c)
	}
	return d.done(map[string]string{"id": strconv.FormatInt(c.ID, 10), "url": c.URL, "result": result})
}
