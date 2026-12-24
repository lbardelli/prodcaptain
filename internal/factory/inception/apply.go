package inception

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/textfmt"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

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
		if have.Labels[strings.ToLower(l.Name)] != "" {
			continue
		}
		if err := publish.CreateLabel(r.ctx, &gh, s.Repo, l.Name, l.Color, l.Description); err != nil {
			return steps.Result{}, err
		}
		created = append(created, "label "+l.Name)
		if err := r.recordCreated(&s, "label "+l.Name); err != nil {
			return steps.Result{}, err
		}
		r.written()
	}
	for _, m := range block.Milestones {
		if have.Milestones[m.Title] {
			continue
		}
		if err := publish.CreateMilestone(r.ctx, &gh, s.Repo, m.Title, m.Description); err != nil {
			return steps.Result{}, err
		}
		created = append(created, "milestone "+m.Title)
		if err := r.recordCreated(&s, "milestone "+m.Title); err != nil {
			return steps.Result{}, err
		}
		r.written()
	}

	// Every item of the block must exist now, so the profile never names one
	// that publication would find missing.
	if have, err = r.metadata(r.ctx, &gh, s.Repo); err != nil {
		return steps.Result{}, err
	}
	var missing []string
	families := map[string][]string{}
	for _, l := range block.Labels {
		name := have.Labels[strings.ToLower(l.Name)]
		if name == "" {
			missing = append(missing, "label "+l.Name)
			continue
		}
		families[l.Family] = append(families[l.Family], name)
	}
	var titles []string
	for _, m := range block.Milestones {
		if !have.Milestones[m.Title] {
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
	if err := profile.SetGitHub(r.home, r.profile, families, have.Labels[strings.ToLower(block.DocsLabel)], titles); err != nil {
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
// recordCreated adds item, which GitHub just created, to the run's record
// of what every attempt created, before anything else can fail: the run's
// output lists it even when this attempt then stops (J7.4, J8.11).
func (r *run) recordCreated(s *State, item string) error {
	if !slices.Contains(s.Created, item) {
		s.Created = append(s.Created, item)
	}
	return r.save(*s)
}

func (r *run) written() {
	if r.wrote != nil {
		r.wrote()
	}
}

// metadata reads repo's labels and milestones, open and closed, afresh. A
// gh list that printed no list stops the step: one that went on would take
// a missing item for one to create.
func (r *run) metadata(ctx context.Context, gh *ghx.Client, repo string) (publish.Metadata, error) {
	m, err := publish.ReadMetadata(ctx, gh, repo)
	var none *publish.NoListError
	if errors.As(err, &none) {
		return m, fail("gh printed no list for "+none.Path+", so nothing was set up", "check `gh api "+none.Path+"`")
	}
	return m, err
}
