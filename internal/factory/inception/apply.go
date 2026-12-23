package inception

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/textfmt"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// named is a label or a milestone as GitHub's list endpoints give it.
type named struct {
	Name  string `json:"name,omitempty"`
	Title string `json:"title,omitempty"`
}

// metadata is what a repository has: its labels by name in lower case, as
// GitHub compares them, with GitHub's own name; and its milestones' titles.
type metadata struct {
	labels     map[string]string
	milestones map[string]bool
}

// apply is inception.apply (J8.11), after the plan review passed: it sets the
// repository up from the project shape's setup block, at the sha256
// inception.check_shape validated, and nothing else. It checks that origin is
// the profile's repository, reads the labels and milestones the repository
// has, then creates each label and milestone of the block it lacks, one at a
// time through ghx; it never deletes or edits one. It then reads them again,
// requires every one of the block to exist, and writes them, by GitHub's own
// names, into the profile's github.labels (by family), docs_label and
// milestones, which publication reads. A resume, after a crash between two
// writes, reads what exists again, so nothing is created twice (P15).
// Captures: created, how many labels and milestones it created.
func (r *run) apply() (steps.Result, error) {
	s, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	if s.ShapeSHA256 == "" {
		return steps.Result{}, fmt.Errorf("the project shape's setup block was never checked: %s runs first", CheckShapeName)
	}
	block, text, err := r.setupBlock(s)
	if err == nil && contract.SHA256(text) != s.ShapeSHA256 {
		err = fail("the project shape "+s.Shape+" changed after its setup block was checked", "")
	}
	var stopped *stop
	if errors.As(err, &stopped) {
		// Whatever changed in the shape, or made it fail its check, the copy
		// the check kept puts it back.
		stopped.outcome.Next = r.resume("put back the project shape that was checked with `cp " +
			textfmt.ShellQuote(r.shapeCopy()) + " " + textfmt.ShellQuote(r.abs(s.Shape)) + "`")
	}
	if err != nil {
		return steps.Result{}, err
	}
	if origin := profile.OriginRepo(r.ctx, r.in.ProjectRoot); !strings.EqualFold(origin, s.Repo) {
		return steps.Result{}, fail(fmt.Sprintf("origin is %q, not the profile's repository %s", origin, s.Repo),
			r.resume(fmt.Sprintf("point origin at github.com/%s with `git remote set-url origin https://github.com/%s.git`", s.Repo, s.Repo)))
	}
	env := r.Env
	if env == nil {
		env = os.Environ()
	}
	gh := ghx.Client{Dir: r.in.ProjectRoot, Env: env, Pacer: r.Pacer}
	have, err := r.metadata(r.ctx, &gh, s.Repo)
	if err != nil {
		return steps.Result{}, err
	}
	created := []string{}
	for _, l := range block.Labels {
		if have.labels[strings.ToLower(l.Name)] != "" {
			continue
		}
		// The name goes after --, so one that begins with - is never a flag.
		if _, err := gh.Write(r.ctx, "label", "create", "--repo", s.Repo, "--color", l.Color, "--description", l.Description, "--", l.Name); err != nil {
			return steps.Result{}, err
		}
		r.written()
		created = append(created, "label "+l.Name)
	}
	for _, m := range block.Milestones {
		if have.milestones[m.Title] {
			continue
		}
		if _, err := gh.Write(r.ctx, "api", "--method", "POST", "repos/"+s.Repo+"/milestones", "-f", "title="+m.Title, "-f", "description="+m.Description); err != nil {
			return steps.Result{}, err
		}
		r.written()
		created = append(created, "milestone "+m.Title)
	}

	// Every item of the block must exist now, so the profile never names one
	// that publication would find missing.
	if have, err = r.metadata(r.ctx, &gh, s.Repo); err != nil {
		return steps.Result{}, err
	}
	var missing []string
	families := map[string][]string{}
	for _, l := range block.Labels {
		name := have.labels[strings.ToLower(l.Name)]
		if name == "" {
			missing = append(missing, "label "+l.Name)
			continue
		}
		families[l.Family] = append(families[l.Family], name)
	}
	var titles []string
	for _, m := range block.Milestones {
		if !have.milestones[m.Title] {
			missing = append(missing, "milestone "+m.Title)
			continue
		}
		titles = append(titles, m.Title)
	}
	if len(missing) > 0 {
		return steps.Result{}, fail(fmt.Sprintf("%s still lacks %s after the setup", s.Repo, strings.Join(missing, ", ")),
			r.resume("check that gh can create labels and milestones in "+s.Repo))
	}
	for f := range families {
		slices.Sort(families[f])
	}
	slices.Sort(titles)
	if titles == nil {
		titles = []string{}
	}
	if err := profile.SetGitHub(r.home, r.profile, families, have.labels[strings.ToLower(block.DocsLabel)], titles); err != nil {
		return steps.Result{}, err
	}
	s.Applied = &Applied{ShapeSHA256: s.ShapeSHA256, Created: created}
	if err := r.save(s); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"created": strconv.Itoa(len(created))}
	return steps.Result{Outcome: steps.OK(), Captures: captures,
		Output: map[string]any{"repo": s.Repo, "created": created, "profile": r.profile.Path}}, nil
}

// written marks the point right after a GitHub write.
func (r *run) written() {
	if r.wrote != nil {
		r.wrote()
	}
}

// metadata reads repo's labels and milestones, open and closed, afresh.
func (r *run) metadata(ctx context.Context, gh *ghx.Client, repo string) (metadata, error) {
	labels, err := list(ctx, gh, "repos/"+repo+"/labels?per_page=100", func(n named) bool { return n.Name != "" })
	if err != nil {
		return metadata{}, err
	}
	milestones, err := list(ctx, gh, "repos/"+repo+"/milestones?state=all&per_page=100", func(n named) bool { return n.Title != "" })
	if err != nil {
		return metadata{}, err
	}
	m := metadata{labels: map[string]string{}, milestones: map[string]bool{}}
	for _, l := range labels {
		m.labels[strings.ToLower(l.Name)] = l.Name
	}
	for _, t := range milestones {
		m.milestones[t.Title] = true
	}
	return m, nil
}

// list runs gh api --paginate --slurp on path and decodes every page. Even an
// empty list is one page, so anything less, or an item without want, is no
// answer: a step that went on would take a missing item for one to create.
func list(ctx context.Context, gh *ghx.Client, path string, want func(named) bool) ([]named, error) {
	out, err := gh.Read(ctx, "api", "--paginate", "--slurp", path)
	if err != nil {
		return nil, err
	}
	var pages [][]named
	if err := json.Unmarshal(out, &pages); err != nil || len(pages) == 0 {
		return nil, fail("gh printed no list for "+path+", so nothing was set up", "check `gh api "+path+"`")
	}
	var all []named
	for _, page := range pages {
		if page == nil {
			return nil, fail("gh printed no list for "+path+", so nothing was set up", "check `gh api "+path+"`")
		}
		for _, x := range page {
			if !want(x) {
				return nil, fail("gh printed no list for "+path+", so nothing was set up", "check `gh api "+path+"`")
			}
			all = append(all, x)
		}
	}
	return all, nil
}
