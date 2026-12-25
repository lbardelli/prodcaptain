package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"prodcaptain/internal/ghx"
)

// KindGitHubError is a picker's read of GitHub that failed.
const KindGitHubError = "github_error"

// pickIssue, pickPR and pickMilestone are what the launch form's pickers
// show: the open issues, pull requests and milestones of the checkout's
// repository.
type pickIssue struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Labels    []string `json:"labels"`
	Milestone string   `json:"milestone,omitempty"`
}

type pickPR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Head   string `json:"head"`
	Draft  bool   `json:"draft"`
}

type pickMilestone struct {
	Number       int    `json:"number"`
	Title        string `json:"title"`
	URL          string `json:"url"`
	OpenIssues   int    `json:"open_issues"`
	ClosedIssues int    `json:"closed_issues"`
	DueOn        string `json:"due_on,omitempty"`
}

// pick runs `prodcaptain pick issues|prs|milestones`: it reads GitHub through
// gh each time, every page, with no cache.
func (a *app) pick(args []string) (any, error) {
	var words []string
	for _, s := range args {
		if s != "--json" {
			words = append(words, s)
		}
	}
	if len(words) != 1 {
		return nil, errf(KindInvalidInput, "usage: prodcaptain pick issues|prs|milestones [--json]")
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	p, setup, err := a.checkoutProfile(home)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, &Error{Kind: KindProfileNotFound, Message: setup.Message, Next: setup.Fix}
	}
	repo, _, err := p.GitHub()
	if err != nil {
		return nil, profileError(err)
	}
	if repo == "" {
		return nil, &Error{Kind: KindInvalidInput, Message: fmt.Sprintf("profile %s names no GitHub repository (github.repo)", p.ID), Next: "prodcaptain profile show " + p.ID}
	}
	gh := ghx.Client{Path: ghx.Executable(a.env.getenv), Dir: p.Worktree}
	switch words[0] {
	case "issues":
		var raw []struct {
			Number    int                     `json:"number"`
			Title     string                  `json:"title"`
			URL       string                  `json:"html_url"`
			Labels    []struct{ Name string } `json:"labels"`
			Milestone *struct{ Title string } `json:"milestone"`
			PR        json.RawMessage         `json:"pull_request"`
		}
		if err := pages(&gh, &raw, "repos/"+repo+"/issues?state=open&per_page=100"); err != nil {
			return nil, err
		}
		out := []pickIssue{}
		for _, r := range raw {
			if r.PR != nil { // the issues API lists pull requests too
				continue
			}
			i := pickIssue{Number: r.Number, Title: r.Title, URL: r.URL, Labels: []string{}}
			for _, l := range r.Labels {
				i.Labels = append(i.Labels, l.Name)
			}
			if r.Milestone != nil {
				i.Milestone = r.Milestone.Title
			}
			a.text("#%d %s", i.Number, i.Title)
			out = append(out, i)
		}
		return out, nil
	case "prs":
		var raw []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
			URL    string `json:"html_url"`
			Draft  bool   `json:"draft"`
			Head   struct {
				Ref string `json:"ref"`
			} `json:"head"`
		}
		if err := pages(&gh, &raw, "repos/"+repo+"/pulls?state=open&per_page=100"); err != nil {
			return nil, err
		}
		out := []pickPR{}
		for _, r := range raw {
			a.text("#%d %s (%s)", r.Number, r.Title, r.Head.Ref)
			out = append(out, pickPR{Number: r.Number, Title: r.Title, URL: r.URL, Head: r.Head.Ref, Draft: r.Draft})
		}
		return out, nil
	default: // milestones: checkSubcommand allows no other word
		var raw []struct {
			Number       int    `json:"number"`
			Title        string `json:"title"`
			URL          string `json:"html_url"`
			OpenIssues   int    `json:"open_issues"`
			ClosedIssues int    `json:"closed_issues"`
			DueOn        string `json:"due_on"`
		}
		if err := pages(&gh, &raw, "repos/"+repo+"/milestones?state=open&per_page=100"); err != nil {
			return nil, err
		}
		out := []pickMilestone{}
		for _, r := range raw {
			a.text("#%d %s: %d open, %d closed", r.Number, r.Title, r.OpenIssues, r.ClosedIssues)
			out = append(out, pickMilestone(r))
		}
		return out, nil
	}
}

// pages reads every page of a gh api list into list.
func pages[T any](gh *ghx.Client, list *[]T, endpoint string) error {
	out, err := gh.Read(context.Background(), "api", "--paginate", "--slurp", endpoint)
	if err != nil {
		e := &Error{Kind: KindGitHubError, Message: fmt.Sprintf("gh could not read %s: %v", endpoint, err)}
		var rl *ghx.RateLimitError
		var pe *ghx.PermissionError
		switch {
		case errors.As(err, &rl):
			e.Next = rl.Next()
		case errors.As(err, &pe):
			e.Next = pe.Next
		}
		return e
	}
	var pageList [][]T
	if err := json.Unmarshal(out, &pageList); err != nil {
		return fmt.Errorf("gh api %s: %w", endpoint, err)
	}
	for _, p := range pageList {
		*list = append(*list, p...)
	}
	return nil
}
