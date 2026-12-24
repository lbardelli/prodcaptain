package intake

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// request is intake.request, the run's first intake step (J2.1). With: goal,
// the goal typed in the launch form, or issue, an open issue of the
// profile's repository picked there (exactly one of them), and path, the
// path the launch form preset, or auto. For an issue, fromIssue reads it
// and the brief will record its number. It writes the request, which the
// drafter reads, in the agents' run folder, and starts the intake record;
// a resume keeps the record's research and brief. Captures: source (goal or
// issue), number (the issue's, or "") and request (its worktree path).
func (n *intake) request() (steps.Result, error) {
	goal, issue := strings.TrimSpace(n.in.With["goal"]), strings.TrimPrefix(strings.TrimSpace(n.in.With["issue"]), "#")
	preset := strings.TrimSpace(n.in.With["path"])
	if preset == "" {
		preset = PathAuto
	}
	again := "end the run with `prodcaptain abandon " + n.in.RunID() + "`, then start feature-intake with "
	switch {
	case (goal == "") == (issue == ""):
		return steps.Result{}, fail("feature intake starts from a goal or an issue, and was given "+map[bool]string{true: "both", false: "neither"}[goal != ""],
			again+"goal=<text> or issue=<number>")
	case !slices.Contains(Presets, preset):
		return steps.Result{}, fail(fmt.Sprintf("path %q is not a path the launch form presets: use %s", preset, strings.Join(Presets, ", ")),
			again+"one of them")
	}
	s, found, err := ReadState(n.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if !found {
		s = State{V: 1, Written: map[string]string{}, Research: []string{}}
	}
	s.Preset = preset
	var text string
	if issue != "" {
		number, err := strconv.Atoi(issue)
		if err != nil || number <= 0 {
			return steps.Result{}, fail(fmt.Sprintf("issue %q is not an issue number", n.in.With["issue"]), again+"issue=<number>")
		}
		var is Issue
		if is, text, err = n.fromIssue(number); err != nil {
			return steps.Result{}, err
		}
		ref := is.Repo + "#" + strconv.Itoa(is.Number)
		s.Source = Source{Kind: "issue", Ref: &ref, Number: is.Number, URL: is.URL}
	} else {
		s.Source = Source{Kind: "goal"}
		text = "# Feature intake request\n\n## Goal\n\n" + goal + "\n"
	}
	if o, err := prompt.CheckWorkDir(n.ctx, n.in.ProjectRoot, n.in.RunID(), Dir); err != nil || o != nil {
		if o != nil {
			return steps.Result{Outcome: *o}, nil
		}
		return steps.Result{}, err
	}
	rel := n.agentRel(RequestFile)
	if err := stateio.WriteFileDurable(n.abs(rel), []byte(text)); err != nil {
		return steps.Result{}, err
	}
	if err := n.save(s); err != nil {
		return steps.Result{}, err
	}
	number := ""
	if s.Source.Number > 0 {
		number = strconv.Itoa(s.Source.Number)
	}
	return ok(map[string]string{"source": s.Source.Kind, "number": number, "request": rel}, nil), nil
}

// Issue is the issue a feature intake starts from, as fromIssue read it.
type Issue struct {
	Repo     string    `json:"repo"`
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	Body     string    `json:"body"`
	URL      string    `json:"url"`
	State    string    `json:"state"`
	Comments []Comment `json:"comments"`
}

// Comment is one of an issue's comments.
type Comment struct {
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

// fromIssue is intake.fromIssue: it reads the issue's title, body and
// comments through gh, keeps them in the run folder, and gives the request
// the drafter reads. The issue must be open (J2's trigger). What GitHub
// holds is data: it goes to a file, never into a command.
func (n *intake) fromIssue(number int) (Issue, string, error) {
	repo, err := n.repo()
	if err != nil {
		return Issue{}, "", err
	}
	out, err := n.gh.Read(n.ctx, "issue", "view", strconv.Itoa(number), "--repo", repo, "--json", "number,title,body,url,state,comments")
	if err != nil {
		return Issue{}, "", err
	}
	is := Issue{Repo: repo}
	var shape struct {
		Number *int    `json:"number"`
		Body   *string `json:"body"`
	}
	if json.Unmarshal(out, &shape) != nil || shape.Number == nil || shape.Body == nil || json.Unmarshal(out, &is) != nil || is.Number != number {
		return Issue{}, "", fail(fmt.Sprintf("gh gave no issue #%d of %s", number, repo), n.resume("check `gh issue view "+strconv.Itoa(number)+" --repo "+repo+"`"))
	}
	is.Repo = repo
	if !strings.EqualFold(is.State, "open") {
		return Issue{}, "", fail(fmt.Sprintf("issue #%d of %s is %s: feature intake starts from an open issue", number, repo, strings.ToLower(is.State)),
			"end the run with `prodcaptain abandon "+n.in.RunID()+"`, then start feature-intake from an open issue, or from a goal")
	}
	is.Comments = nonNil(is.Comments)
	if err := stateio.WriteJSONDurable(n.runFile(IssueFile), is); err != nil {
		return Issue{}, "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Feature intake request\n\n## Issue %s#%d: %s\n\nURL: %s\n\n%s\n", repo, is.Number, oneLine(is.Title), is.URL, strings.TrimSpace(is.Body))
	if len(is.Comments) > 0 {
		b.WriteString("\n## Comments\n")
		for _, c := range is.Comments {
			fmt.Fprintf(&b, "\n### %s, %s\n\n%s\n", c.Author.Login, c.CreatedAt, strings.TrimSpace(c.Body))
		}
	}
	return is, b.String(), nil
}

// runFile is name in this package's folder of the run folder.
func (n *intake) runFile(name string) string {
	return filepath.Join(n.in.RunDir, Dir, name)
}

// inputs is intake.inputs, the first step of each draft: the drafter's
// inputs, as prompt.compose takes them. They are the request, the brief
// the run last wrote, and the research recorded so far; the contract
// documents come with the contract block. Captures: input and request.
func (n *intake) inputs() (steps.Result, error) {
	s, err := n.state()
	if err != nil {
		return steps.Result{}, err
	}
	request := n.agentRel(RequestFile)
	list := []string{request}
	if s.Brief != "" {
		list = append(list, s.Brief)
	}
	list = append(list, s.Research...)
	return ok(map[string]string{"input": strings.Join(list, ","), "request": request}, nil), nil
}

// Goal is the goal run runDir's intake started from, as text another
// project's feature intake can start from (#182): the operator's goal, or,
// for an issue, its repository, number and title, which name it in any
// project, where a bare number would name that project's own issue.
func Goal(runDir string) (string, error) {
	s, ok, err := ReadState(runDir)
	if err != nil || !ok {
		return "", err
	}
	if s.Source.Kind == "issue" {
		var is Issue
		data, err := os.ReadFile(filepath.Join(runDir, Dir, IssueFile)) // #nosec G304 -- the run's own folder
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(data, &is); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s#%d: %s (%s)", is.Repo, is.Number, oneLine(is.Title), is.URL), nil
	}
	run, err := runs.ReadRun(runDir)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(run.Params["goal"]), nil
}
