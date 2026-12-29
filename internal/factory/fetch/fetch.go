// Package fetch reads what a run works on from GitHub: fetch.issue reads the
// issue a delivery implements, and fetch.pr the pull request a review reads.
// Each writes what it read to the run folder, where later steps take it from;
// what GitHub holds is data, never part of a command.
package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	IssueName = "fetch.issue"
	PRName    = "fetch.pr"
)

// The files they write in the run folder.
const (
	IssueFile         = "issue.json"
	IssueMetaFile     = "issue-meta.json"
	PRFile            = "pr.json"
	PRBodyFile        = "pr-body.md"
	ClosingIssuesFile = "closing-issues.json"
)

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Fetcher{}).builtins() {
			steps.Register(name, fn)
		}
	})
}

// Fetcher runs the fetch built-ins. Its zero value is the process's own.
type Fetcher struct {
	Env []string // git's and gh's environment; nil is the process's
}

func (f Fetcher) builtins() map[string]steps.Func {
	return map[string]steps.Func{
		IssueName: f.step((*fetch).issue),
		PRName:    f.step((*fetch).pr),
	}
}

// fetch is one run of a built-in.
type fetch struct {
	in   steps.Input
	git  gitx.Repo
	gh   ghx.Client
	repo string // the profile's github.repo
}

// refusal stops the step for a person: it fails, and a resume tries again.
type refusal struct{ reason, next string }

func (r *refusal) Error() string { return r.reason + "; " + r.next }

func (f *fetch) refuse(fix, format string, a ...any) error {
	return &refusal{reason: fmt.Sprintf(format, a...), next: fix + ", then `prodcaptain resume " + f.in.RunID() + "`"}
}

// step makes op a built-in, and turns a refusal, or a git or gh command that
// failed, into a failed outcome with the next action.
func (f Fetcher) step(op func(*fetch, context.Context) (steps.Result, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		ft, err := f.open(in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(ft, ctx)
		if err == nil {
			return res, nil
		}
		var (
			refused *refusal
			denied  *ghx.PermissionError
			limited *ghx.RateLimitError
			gitErr  *gitx.Error
			ghErr   *ghx.CommandError
		)
		switch {
		case errors.As(err, &refused):
			return steps.Result{Outcome: steps.Failed(refused.reason, refused.next)}, nil
		case errors.As(err, &denied):
			return steps.Result{Outcome: steps.Failed("gh "+strings.Join(denied.Args, " ")+": permission denied: "+denied.Message, denied.Next)}, nil
		case errors.As(err, &limited):
			return steps.Result{Outcome: steps.Failed(err.Error(), limited.Next())}, nil
		case errors.As(err, &gitErr), errors.As(err, &ghErr):
			return steps.Result{Outcome: steps.Failed(err.Error(), "fix what it reports, such as the network or a sign-in, then `prodcaptain resume "+in.RunID()+"`")}, nil
		}
		return steps.Result{}, err
	}
}

func (f Fetcher) open(in steps.Input) (*fetch, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("a fetch needs a run and its worktree")
	}
	env := f.Env
	if env == nil {
		env = os.Environ()
	}
	getenv := func(name string) string {
		value := ""
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok && k == name {
				value = v // the last one wins, as exec does
			}
		}
		return value
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(getenv)
	if err != nil {
		return nil, err
	}
	p, err := profile.Load(home, run.Project)
	if err != nil {
		return nil, err
	}
	repo, _, err := p.GitHub()
	if err != nil {
		return nil, err
	}
	if repo == "" {
		return nil, fmt.Errorf("the profile %s has no github.repo: set it", p.Path)
	}
	env = append(slices.Clone(env), "LC_ALL=C")
	return &fetch{in: in, repo: repo,
		git: gitx.Repo{Dir: in.ProjectRoot, Env: env, NoHooks: true},
		gh:  ghx.Client{Dir: in.ProjectRoot, Env: env},
	}, nil
}

// number is the input name as a positive number; a leading # is dropped.
func (f *fetch) number(name string) (int, error) {
	text := strings.TrimPrefix(f.in.With[name], "#")
	n, err := strconv.Atoi(text)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("with.%s must be a positive number, not %q", name, f.in.With[name])
	}
	return n, nil
}

// Issue is an issue as fetch.issue reads it.
type Issue struct {
	Number int     `json:"number"`
	Title  string  `json:"title"`
	Body   string  `json:"body"`
	URL    string  `json:"url"`
	Labels []Label `json:"labels"`
}

// Label is one of an issue's labels.
type Label struct {
	Name string `json:"name"`
}

const issueFields = "number,title,body,url,labels"

// IssueMeta is what the contract check reads from the issue: its sha256, and
// any factory-item marker and Source: lines.
type IssueMeta struct {
	V           int      `json:"v"`
	Number      int      `json:"number"`
	SHA256      string   `json:"sha256"`
	FactoryItem *string  `json:"factory_item"`
	Sources     []string `json:"sources"`
}

var (
	itemRe   = regexp.MustCompile(`<!-- factory-item: (\S+) -->`)
	sourceRe = regexp.MustCompile(`^\s*(?:- )?Source: (.*)$`)
)

// Meta is the issue meta of an issue whose file, as fetched, is data.
func Meta(issue Issue, data []byte) IssueMeta {
	sum := sha256.Sum256(data)
	m := IssueMeta{V: 1, Number: issue.Number, SHA256: hex.EncodeToString(sum[:]), Sources: []string{}}
	if match := itemRe.FindStringSubmatch(issue.Body); match != nil {
		m.FactoryItem = &match[1]
	}
	for _, line := range strings.Split(issue.Body, "\n") {
		if match := sourceRe.FindStringSubmatch(strings.TrimSuffix(line, "\r")); match != nil {
			m.Sources = append(m.Sources, match[1])
		}
	}
	return m
}

// ReadIssue reads the issue fetch.issue wrote to the run folder.
func ReadIssue(runDir string) (Issue, error) {
	var issue Issue
	data, err := os.ReadFile(filepath.Join(runDir, IssueFile)) // #nosec G304 -- the run's own folder
	if err != nil {
		return issue, fmt.Errorf("read the run's issue (fetch.issue writes it): %w", err)
	}
	if err := json.Unmarshal(data, &issue); err != nil {
		return issue, fmt.Errorf("%s: %w", filepath.Join(runDir, IssueFile), err)
	}
	return issue, nil
}

// ReadClosingIssues reads the issues the run's pull request closes, as
// fetch.pr wrote them. ok is false when fetch.pr has not run.
func ReadClosingIssues(runDir string) (issues []Issue, ok bool, err error) {
	path := filepath.Join(runDir, ClosingIssuesFile)
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(data, &issues); err != nil {
		return nil, false, fmt.Errorf("%s: %w", path, err)
	}
	return issues, true, nil
}

// decodeIssue checks that data is an issue gh gave, with a number and a body.
func decodeIssue(data []byte) (Issue, bool) {
	var shape struct {
		Number *int    `json:"number"`
		Body   *string `json:"body"`
	}
	var issue Issue
	if json.Unmarshal(data, &shape) != nil || shape.Number == nil || shape.Body == nil || json.Unmarshal(data, &issue) != nil {
		return Issue{}, false
	}
	return issue, true
}

// issue is fetch.issue: with.issue, of the profile's repository, goes to
// <run>/issue.json as gh gave it, with its sha256 and any factory-item marker
// and Source: lines in <run>/issue-meta.json. A copy goes to the agents' run
// folder in the worktree, where an agent can read it. In a re-run, the
// accepted findings the run it re-runs left unresolved go beside it
// (UnresolvedFile, #326). Captures: number, title, url, sha256 and file, the
// copies' paths in the worktree, comma-separated as prompt.compose's inputs:
// the issue's, then the findings', when there are any.
func (f *fetch) issue(ctx context.Context) (steps.Result, error) {
	n, err := f.number("issue")
	if err != nil {
		return steps.Result{}, err
	}
	data, err := f.gh.Read(ctx, "issue", "view", strconv.Itoa(n), "--repo", f.repo, "--json", issueFields)
	if err != nil {
		return steps.Result{}, err
	}
	issue, ok := decodeIssue(data)
	if !ok {
		return steps.Result{}, f.refuse(fmt.Sprintf("check it with gh issue view %d --repo %s", n, f.repo), "gh gave no issue #%d of %s with a number and a body", n, f.repo)
	}
	meta := Meta(issue, data)
	if err := stateio.WriteFileDurable(filepath.Join(f.in.RunDir, IssueFile), data); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteJSONDurable(filepath.Join(f.in.RunDir, IssueMetaFile), meta); err != nil {
		return steps.Result{}, err
	}
	// The folder's checks come before the copy, so it never overwrites a file
	// git tracks.
	if o, err := prompt.CheckWorkDir(ctx, f.in.ProjectRoot, f.in.RunID(), ""); err != nil || o != nil {
		if err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: *o}, nil
	}
	rel := filepath.Dir(handoff.Rel(f.in.RunID()))
	// By rename: a link at the copy's path is replaced, never followed.
	if err := stateio.WriteFileDurable(filepath.Join(f.in.ProjectRoot, rel, IssueFile), data); err != nil {
		return steps.Result{}, err
	}
	files := []string{filepath.ToSlash(filepath.Join(rel, IssueFile))}
	// A re-run's implementer is given the accepted findings the run it
	// re-runs left unresolved (#326), so it doesn't repeat them.
	left, err := unresolvedBefore(f.in.RunDir, issue.Number)
	if err != nil {
		return steps.Result{}, err
	}
	if left != nil {
		doc, err := json.MarshalIndent(left, "", "  ")
		if err != nil {
			return steps.Result{}, err
		}
		if err := stateio.WriteFileDurable(filepath.Join(f.in.RunDir, UnresolvedFile), doc); err != nil {
			return steps.Result{}, err
		}
		if err := stateio.WriteFileDurable(filepath.Join(f.in.ProjectRoot, rel, UnresolvedFile), doc); err != nil {
			return steps.Result{}, err
		}
		files = append(files, filepath.ToSlash(filepath.Join(rel, UnresolvedFile)))
	}
	captures := map[string]string{"number": strconv.Itoa(issue.Number), "title": issue.Title, "url": issue.URL, "sha256": meta.SHA256,
		"file": strings.Join(files, ",")}
	return steps.Result{Outcome: steps.OK(), Output: meta, Captures: captures}, nil
}

// UnresolvedFile is, in a re-run, the accepted review findings the run it
// re-runs left unresolved (#326): in the run folder, and for the implementer
// in the agents' run folder of the worktree.
const UnresolvedFile = "unresolved-findings.json"

// Unresolved is UnresolvedFile: the run that left the findings, and each
// finding as its fix rounds were given it, with the remedy the challenge
// narrowed it to.
type Unresolved struct {
	About    string              `json:"about"`
	Run      string              `json:"run"`
	Findings []UnresolvedFinding `json:"findings"`
}

// UnresolvedFinding is one accepted finding a review cycle left unresolved.
type UnresolvedFinding struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Line      *int   `json:"line"`
	Severity  string `json:"severity"`
	Problem   string `json:"problem"`
	Remedy    string `json:"remedy"`
	Invariant string `json:"invariant"`
}

// The review cycle's records in a run folder that unresolvedBefore reads, as
// the review package names them (review.CycleFile, review.FindingsFile,
// review.DecisionsFile, review.LaterFindingsFile and
// review.LaterDecisionsFile, which take a cycle): it imports this package.
const (
	reviewCycleFile    = "review-cycle.json"
	findingsFile       = "findings.json"
	decisionsFile      = prompt.AnswersDir + "/decisions.json"
	laterFindingsFile  = "findings-%d.json"
	laterDecisionsFile = prompt.AnswersDir + "/decisions-%d.json"
)

// unresolvedBefore is what the run in runDir, a re-run delivering issue, is
// given of the run it re-runs (its parent): the accepted findings that run's
// review cycle left unresolved, its last fix round's, or every accepted one
// when no round ended, but those it left as criteria not confirmed. A parent
// whose review never selected any is given what it was given itself, so a
// re-run of a re-run still has them. nil for none, for a run that is no
// re-run, and for a parent that delivered another issue.
func unresolvedBefore(runDir string, issue int) (*Unresolved, error) {
	run, err := runs.ReadRun(runDir)
	if err != nil {
		return nil, err
	}
	if run.Parent == "" || filepath.Base(run.Parent) != run.Parent {
		return nil, nil
	}
	parent := filepath.Join(filepath.Dir(runDir), run.Parent)
	if earlier, err := ReadIssue(parent); err != nil || earlier.Number != issue {
		return nil, nil
	}
	var cycle struct {
		Accepted []string `json:"accepted"`
		Cycles   []struct {
			Unresolved []string `json:"unresolved_ids"`
		} `json:"cycles"`
		Unconfirmed []struct {
			FindingID string `json:"finding_id"`
		} `json:"unconfirmed"`
		// The later reviews (#338), whose findings and decisions are records
		// of their own.
		Later []struct {
			Cycle int `json:"cycle"`
		} `json:"later"`
	}
	if ok, err := readRecord(filepath.Join(parent, reviewCycleFile), &cycle); err != nil {
		return nil, err
	} else if !ok {
		var given Unresolved
		if ok, err := readRecord(filepath.Join(parent, UnresolvedFile), &given); err != nil || !ok {
			return nil, err
		}
		return &given, nil
	}
	ids := cycle.Accepted
	if len(cycle.Cycles) > 0 {
		ids = cycle.Cycles[len(cycle.Cycles)-1].Unresolved
	}
	moved := map[string]bool{}
	for _, u := range cycle.Unconfirmed {
		moved[u.FindingID] = true
	}
	ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return moved[id] })
	if len(ids) == 0 {
		return nil, nil
	}
	var findings struct {
		Findings []struct {
			ID       *string `json:"id"`
			Path     string  `json:"path"`
			Line     *int    `json:"line"`
			Severity string  `json:"severity"`
			Problem  string  `json:"problem"`
			Remedy   string  `json:"remedy"`
		} `json:"findings"`
	}
	var decisions struct {
		Decisions []struct {
			FindingID      string  `json:"finding_id"`
			Invariant      string  `json:"invariant"`
			NarrowedRemedy *string `json:"narrowed_remedy"`
		} `json:"decisions"`
	}
	if _, err := readRecord(filepath.Join(parent, findingsFile), &findings); err != nil {
		return nil, err
	}
	if _, err := readRecord(filepath.Join(parent, decisionsFile), &decisions); err != nil {
		return nil, err
	}
	for _, l := range cycle.Later {
		more, moreDecisions := findings, decisions
		more.Findings, moreDecisions.Decisions = nil, nil
		if _, err := readRecord(filepath.Join(parent, fmt.Sprintf(laterFindingsFile, l.Cycle)), &more); err != nil {
			return nil, err
		}
		if _, err := readRecord(filepath.Join(parent, fmt.Sprintf(laterDecisionsFile, l.Cycle)), &moreDecisions); err != nil {
			return nil, err
		}
		findings.Findings = append(findings.Findings, more.Findings...)
		decisions.Decisions = append(decisions.Decisions, moreDecisions.Decisions...)
	}
	u := &Unresolved{Run: run.Parent, Findings: []UnresolvedFinding{},
		About: "The accepted review findings run " + run.Parent + ", which this run re-runs, left unresolved on this issue. " +
			"Its pull request did not get them fixed: fix each one in this implementation, as its remedy says, " +
			"and keep its invariant on every path."}
	for _, x := range findings.Findings {
		if x.ID == nil || !slices.Contains(ids, *x.ID) {
			continue
		}
		e := UnresolvedFinding{ID: *x.ID, Path: x.Path, Line: x.Line, Severity: x.Severity, Problem: x.Problem, Remedy: x.Remedy}
		for _, d := range decisions.Decisions {
			if d.FindingID != *x.ID {
				continue
			}
			e.Invariant = d.Invariant
			if d.NarrowedRemedy != nil && strings.TrimSpace(*d.NarrowedRemedy) != "" {
				e.Remedy = *d.NarrowedRemedy
			}
		}
		u.Findings = append(u.Findings, e)
	}
	if len(u.Findings) == 0 {
		return nil, nil
	}
	return u, nil
}

// readRecord reads the JSON record at path into v; ok is false when there is
// none.
func readRecord(path string, v any) (ok bool, err error) {
	data, err := os.ReadFile(path) // #nosec G304 -- a run folder of the project
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return true, nil
}

// PR is a pull request as fetch.pr records it: head_sha is its head commit,
// base_sha the merge base of origin/<base> and the head (the review diff's
// base), and target_sha origin/<base> itself.
type PR struct {
	V          int    `json:"v"`
	Number     int    `json:"number"`
	URL        string `json:"url"`
	State      string `json:"state"`
	Base       string `json:"base"`
	HeadBranch string `json:"head_branch"`
	BaseSHA    string `json:"base_sha"`
	TargetSHA  string `json:"target_sha"`
	HeadSHA    string `json:"head_sha"`
}

const prFields = "number,url,baseRefName,headRefName,headRefOid,state,isCrossRepository,body,closingIssuesReferences"

// prView is gh pr view's answer for prFields. Pointers tell a missing field.
type prView struct {
	Number        *int    `json:"number"`
	URL           *string `json:"url"`
	BaseRefName   *string `json:"baseRefName"`
	HeadRefName   *string `json:"headRefName"`
	HeadRefOid    *string `json:"headRefOid"`
	State         *string `json:"state"`
	IsCrossRepo   *bool   `json:"isCrossRepository"`
	Body          *string `json:"body"`
	ClosingIssues *[]ref  `json:"closingIssuesReferences"`
}

// ref is an issue a pull request closes, in its own repository.
type ref struct {
	Number     *int `json:"number"`
	Repository struct {
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"repository"`
}

func (v prView) complete() bool {
	if v.Number == nil || v.URL == nil || v.BaseRefName == nil || v.HeadRefName == nil || v.HeadRefOid == nil ||
		v.State == nil || v.IsCrossRepo == nil || v.Body == nil || v.ClosingIssues == nil {
		return false
	}
	for _, r := range *v.ClosingIssues {
		if r.Number == nil {
			return false
		}
	}
	return true
}

// pr is fetch.pr: the open pull request with.pr, of the profile's
// repository, for review. It writes <run>/pr.json (PR), its body to
// <run>/pr-body.md for the reviewer, and each issue it closes, from that
// issue's own repository, to <run>/closing-issues.json. It refuses a merged
// or closed pull request, one from another repository (a fork: remediation
// pushes to origin), and one whose branch in origin, fetched by name with
// the base, is not at the head GitHub gave.
// Captures: number, url, base, head_branch, base_sha, target_sha and
// head_sha.
func (f *fetch) pr(ctx context.Context) (steps.Result, error) {
	n, err := f.number("pr")
	if err != nil {
		return steps.Result{}, err
	}
	data, err := f.gh.Read(ctx, "pr", "view", strconv.Itoa(n), "--repo", f.repo, "--json", prFields)
	if err != nil {
		return steps.Result{}, err
	}
	var v prView
	if json.Unmarshal(data, &v) != nil || !v.complete() {
		return steps.Result{}, f.refuse(fmt.Sprintf("check with gh pr view %d --repo %s --json closingIssuesReferences, and upgrade gh if it rejects the field", n, f.repo),
			"cannot read pull request #%d of %s (closingIssuesReferences needs gh 2.72.0 or later)", n, f.repo)
	}
	if !strings.EqualFold(*v.State, "open") {
		return steps.Result{}, f.refuse("review an open pull request", "pull request #%d is %s, not open", n, strings.ToLower(*v.State))
	}
	if *v.IsCrossRepo {
		return steps.Result{}, f.refuse("review a pull request whose branch is in "+f.repo,
			"pull request #%d comes from another repository (a fork), and remediation pushes to origin", n)
	}
	base, head := *v.BaseRefName, *v.HeadRefOid
	// Each branch through its own refspec, whatever origin's fetch config
	// says, and read by its full name, which no tag or local branch called
	// origin/<branch> can stand in for. A branch origin no longer has fails
	// its fetch, so no stale tracking ref passes for it.
	fetchBranch := func(branch string) (string, error) {
		ref := "refs/remotes/origin/" + branch
		_, err := f.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+branch+":"+ref)
		return ref, err
	}
	baseRef, err := fetchBranch(base)
	if err != nil {
		return steps.Result{}, f.refuse("check the pull request's base branch "+base, "cannot fetch origin's base branch %s: %v", base, err)
	}
	// origin's branch must be at the head GitHub gave: a commit only cached
	// here, a branch that moved since, or one origin no longer has, is not the
	// pull request's head.
	notHead := func(why string) error {
		return f.refuse("check that origin's branch "+*v.HeadRefName+" is the pull request's head",
			"origin/%s is not at the head %s of pull request #%d after the fetch%s", *v.HeadRefName, head, n, why)
	}
	headRef, err := fetchBranch(*v.HeadRefName)
	if err != nil {
		return steps.Result{}, notHead(": " + err.Error())
	}
	if at, err := f.git.Run(ctx, "rev-parse", "--verify", "--quiet", headRef+"^{commit}"); err != nil || strings.TrimSpace(at) != head {
		return steps.Result{}, notHead("")
	}
	baseSHA, err := f.git.Run(ctx, "merge-base", baseRef, head)
	if err != nil {
		return steps.Result{}, f.refuse("check the pull request's base branch "+base, "no merge base of origin/%s and %s", base, head)
	}
	target, err := f.git.Run(ctx, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		return steps.Result{}, err
	}
	closing := []json.RawMessage{}
	for _, r := range *v.ClosingIssues {
		repo := f.repo
		if r.Repository.Owner.Login != "" && r.Repository.Name != "" {
			repo = r.Repository.Owner.Login + "/" + r.Repository.Name
		}
		data, err := f.gh.Read(ctx, "issue", "view", strconv.Itoa(*r.Number), "--repo", repo, "--json", issueFields)
		if err != nil {
			return steps.Result{}, err
		}
		if _, ok := decodeIssue(data); !ok {
			return steps.Result{}, f.refuse(fmt.Sprintf("check it with gh issue view %d --repo %s", *r.Number, repo),
				"cannot read issue #%d of %s, which pull request #%d closes", *r.Number, repo, n)
		}
		closing = append(closing, json.RawMessage(data))
	}
	pr := PR{V: 1, Number: *v.Number, URL: *v.URL, State: *v.State, Base: base, HeadBranch: *v.HeadRefName,
		BaseSHA: strings.TrimSpace(baseSHA), TargetSHA: strings.TrimSpace(target), HeadSHA: head}
	if err := stateio.WriteJSONDurable(filepath.Join(f.in.RunDir, ClosingIssuesFile), closing); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(filepath.Join(f.in.RunDir, PRBodyFile), []byte(*v.Body)); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteJSONDurable(filepath.Join(f.in.RunDir, PRFile), pr); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"number": strconv.Itoa(pr.Number), "url": pr.URL, "base": pr.Base, "head_branch": pr.HeadBranch,
		"base_sha": pr.BaseSHA, "target_sha": pr.TargetSHA, "head_sha": pr.HeadSHA}
	return steps.Result{Outcome: steps.OK(), Output: pr, Captures: captures}, nil
}
