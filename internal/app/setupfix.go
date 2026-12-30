package app

import (
	"context"
	"fmt"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// fixWait is how `prodcaptain setup --fix` waits for a run in progress in
// the project to finish (#356).
var fixWait = struct{ poll, timeout time.Duration }{5 * time.Second, 30 * time.Minute}

// fixCommand is `prodcaptain setup --fix` (J1.7): once no run is in
// progress in the project, it makes every repair the permissions allow, asks
// one plain question for each outstanding requirement, runs the affected
// checks again, and continues the deliveries that waited for a requirement
// now met.
func (a *app) fixCommand(home string, p *profile.Profile, worktree string) (any, error) {
	err := checks.WaitIdle(context.Background(), worktree, fixWait.poll, fixWait.timeout, func(run string) {
		a.text("Run %s is in progress in this project: the fix waits until it finishes.", run)
	})
	if err != nil {
		return nil, errf(KindRunActive, "%v", err)
	}
	rep, err := (checks.Runner{Getenv: a.env.getenv}).Fix(context.Background(), checks.DiagnoseOptions{Home: home, Profile: p, Worktree: worktree})
	if err != nil {
		return nil, err
	}
	a.diagnosisText(rep.Diagnosis)
	for _, f := range rep.Fixed {
		a.text("Fixed: %s can run now (ProdCaptain's repair %s).", f.ID, f.Repair)
	}
	if len(rep.Fixed) == 0 {
		a.text("ProdCaptain repaired nothing: no check was made able to run by a repair.")
	}
	for _, q := range rep.Questions {
		a.text("Question: %s To answer: %s.", q.Text, q.Answer)
	}
	continued := a.continueDeliveries(rep.Met)
	for _, line := range continued {
		a.text("%s", line)
	}
	r, err := a.reviewOf(home, p, worktree, &rep.Diagnosis, "")
	if err != nil {
		return nil, err
	}
	sr := r.(setupReview)
	sr.Fix = &rep
	sr.Continued = continued
	return sr, nil
}

// continueDeliveries resumes each run that waited for a requirement that is
// now met, once, and says what happened to each.
func (a *app) continueDeliveries(met []checks.Requirement) []string {
	done := map[string]bool{}
	var out []string
	for _, q := range met {
		for _, d := range q.Deliveries {
			if done[d.Run] {
				continue
			}
			done[d.Run] = true
			dir, err := a.runDir(d.Run)
			if err == nil {
				_, err = runs.ResumeWith(dir, runs.Changes{
					CheckRewind: func(runDir, worktree string, node *model.Step) error {
						return review.CheckRewind(context.Background(), runDir, worktree, a.runID, node)
					},
				}, runs.LaunchOptions{Out: a.errOut, Asking: a.asking()})
			}
			if err != nil {
				out = append(out, fmt.Sprintf("Run %s waited for %q and could not continue: %v; resume it with `prodcaptain resume %s`", d.Run, q.Text, err, d.Run))
				continue
			}
			out = append(out, fmt.Sprintf("Run %s continues: what it waited for is met.", d.Run))
		}
	}
	return out
}
