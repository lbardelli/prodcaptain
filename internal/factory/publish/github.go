package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/steps"
)

// issue is one of a repository's issues, as GitHub's issues endpoint gives
// it. A pull request is one too, with pull_request set.
type issue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	URL         string          `json:"html_url"`
	State       string          `json:"state"`
	Labels      []named         `json:"labels"`
	PullRequest json.RawMessage `json:"pull_request,omitempty"`
}

func (i issue) closed() bool { return strings.EqualFold(i.State, "closed") }

type named struct {
	Name  string `json:"name,omitempty"`
	Title string `json:"title,omitempty"`
}

// pages is List of path, with a gh list that printed no list as a refusal.
func pages[T any](ctx context.Context, p *publication, path string, want func(T) bool) ([]T, error) {
	all, err := List(ctx, &p.gh, path, want)
	var none *NoListError
	if errors.As(err, &none) {
		return nil, p.refuse("check `gh api "+path+"`", "gh printed no list for %s, so nothing is published", path)
	}
	return all, err
}

// issuesOf lists every issue of repo, open and closed, afresh: the list
// endpoint is consistent, unlike search, and pages to the end.
func (p *publication) issuesOf(ctx context.Context, repo string) ([]issue, error) {
	all, err := pages(ctx, p, "repos/"+repo+"/issues?state=all&per_page=100", func(i issue) bool { return i.Number > 0 && i.URL != "" })
	if err != nil {
		return nil, err
	}
	var issues []issue
	for _, i := range all {
		if len(i.PullRequest) == 0 || string(i.PullRequest) == "null" {
			issues = append(issues, i)
		}
	}
	return issues, nil
}

// github is what a repository has, as publish.prefetch read it.
type github struct {
	Labels     []string `json:"labels"`
	Milestones []string `json:"milestones"`
	Issues     []issue  `json:"issues"`
}

// githubFile is where publish.prefetch keeps what repo has, under Dir.
func githubFile(repo string) string {
	return filepath.Join("github", filepath.FromSlash(repo)+".json")
}

// prefetch is publish.prefetch: before the drafter runs, it checks the
// source (for a plan, bind), then reads each profile repository's labels,
// milestones and issues. It keeps them in the run folder, which
// publish.validate reads, and copies them, with the source, into the agents'
// run folder of the worktree for the drafter, which has no network; with
// them, the problems of drafts publish.validate refused (RefusalFile). A
// plan's production criteria must each have their own **P<n>
// (bindNumbered).
// With: kind, and plan and review for a plan. Captures: input, the drafter's
// inputs as prompt.compose takes them; plan_sha256 for a plan; and for doc
// triage, source_path and source_sha256, the drafts' source: the GitHub
// state of the profile's first repository, as the drafter reads it, and
// max_items, the most items doc_triage_max_items lets the drafts hold. The
// test audit's (kind test-audit) reads no GitHub state: it ranks the timing
// reports (prefetchTestAudit).
func (p *publication) prefetch(ctx context.Context) (steps.Result, error) {
	kind, err := p.kind()
	if err != nil {
		return steps.Result{}, err
	}
	if kind == KindTestAudit {
		return p.prefetchTestAudit(ctx)
	}
	repos := p.github.repos()
	if len(repos) == 0 {
		return steps.Result{}, p.refuse("set github.repo in "+p.profile.Path, "the profile names no repository to publish to")
	}
	var inputs []string
	captures := map[string]string{}
	if kind == KindPlan {
		b, err := p.bindNumbered()
		if err != nil {
			return steps.Result{}, err
		}
		inputs = append(inputs, b.Plan)
		if b.Manifest != nil {
			inputs = append(inputs, *b.Manifest)
		}
		captures["plan_sha256"] = b.SHA256
	}
	if o, err := prompt.CheckWorkDir(ctx, p.in.ProjectRoot, p.in.RunID(), filepath.Join(Dir, "github")); err != nil || o != nil {
		if o != nil {
			return steps.Result{Outcome: *o}, nil
		}
		return steps.Result{}, err
	}
	agentDir := filepath.Join(filepath.Dir(handoff.Rel(p.in.RunID())), Dir)
	for _, repo := range repos {
		var g github
		labels, err := pages(ctx, p, "repos/"+repo+"/labels?per_page=100", func(l named) bool { return l.Name != "" })
		if err != nil {
			return steps.Result{}, err
		}
		for _, l := range labels {
			g.Labels = append(g.Labels, l.Name)
		}
		milestones, err := pages(ctx, p, "repos/"+repo+"/milestones?state=all&per_page=100", func(m named) bool { return m.Title != "" })
		if err != nil {
			return steps.Result{}, err
		}
		for _, m := range milestones {
			g.Milestones = append(g.Milestones, m.Title)
		}
		if g.Issues, err = p.issuesOf(ctx, repo); err != nil {
			return steps.Result{}, err
		}
		g.Labels, g.Milestones, g.Issues = nonNil(g.Labels), nonNil(g.Milestones), nonNil(g.Issues)
		if err := stateio.WriteJSONDurable(p.path(githubFile(repo)), g); err != nil {
			return steps.Result{}, err
		}
		rel := filepath.Join(agentDir, githubFile(repo))
		if err := stateio.WriteJSONAtomic(p.abs(rel), g); err != nil {
			return steps.Result{}, err
		}
		inputs = append(inputs, filepath.ToSlash(rel))
		if kind == KindDocs && captures["source_path"] == "" {
			// Doc triage drafts from the worktree and what GitHub has: its
			// source is this state, which a read-only drafter can't hash.
			data, err := os.ReadFile(p.abs(rel)) // #nosec G304 -- the file just written
			if err != nil {
				return steps.Result{}, err
			}
			captures["source_path"], captures["source_sha256"] = filepath.ToSlash(rel), contract.SHA256(data)
		}
	}
	if kind == KindDocs {
		limit, err := p.docTriageMaxItems()
		if err != nil {
			return steps.Result{}, err
		}
		captures["max_items"] = fmt.Sprint(limit)
	}
	// Drafts this run's validation refused: the drafter that drafts again
	// reads why (#184).
	refused, err := os.ReadFile(p.path(RefusalFile))
	switch {
	case err == nil:
		rel := filepath.Join(agentDir, RefusalFile)
		if err := stateio.WriteFileDurable(p.abs(rel), refused); err != nil {
			return steps.Result{}, err
		}
		inputs = append(inputs, filepath.ToSlash(rel))
	case !errors.Is(err, fs.ErrNotExist):
		return steps.Result{}, err
	}
	captures["input"] = strings.Join(inputs, ",")
	captures["repos"] = fmt.Sprint(len(repos))
	return ok(captures, nil), nil
}

// prefetched is what publish.prefetch read of repo.
func (p *publication) prefetched(repo string) (github, error) {
	var g github
	if err := readJSON(p.path(githubFile(repo)), &g); err != nil {
		return g, p.again("there is no prefetched state of %s: run publish.prefetch first", repo)
	}
	return g, nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
