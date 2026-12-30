package app

import (
	"context"
	"fmt"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/handoff"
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
// now met. w records which check it is on, and the run it waits for (#350).
func (a *app) fixCommand(ctx context.Context, w *checks.Worker, home string, p *profile.Profile, worktree, forRun, runDir string) (any, error) {
	var block *checks.SetupBlock
	var blocked runs.Info
	if forRun != "" {
		// Fix setup for a blocked run (#357): its own files are diagnosed,
		// and it continues, with the same ID, once its cause is fixed.
		info, err := runs.Status(runDir)
		if err != nil {
			return nil, runError(err, "")
		}
		if block = checks.SetupBlockOf(home, info); block == nil {
			return nil, errf(KindInvalidInput, "run %s is %s, but not waiting for setup: `prodcaptain status %s` shows the action that fits", forRun, info.Status, forRun)
		}
		blocked = info
		a.text("Run %s is blocked on setup: %s", forRun, block.Reason)
	}
	err := checks.WaitIdle(ctx, home, worktree, fixWait.poll, fixWait.timeout, func(run string) {
		w.Waiting(run)
		a.text("Run %s is in progress in this project: the fix waits until it finishes.", run)
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, errf(KindRunActive, "%v", err)
	}
	rep, err := (checks.Runner{Getenv: a.env.getenv}).Fix(ctx, checks.DiagnoseOptions{Home: home, Profile: p, Worktree: worktree, For: forRun, RunDir: runDir, Progress: w.Progress})
	if err != nil {
		return nil, err
	}
	// The repairs and questions are made: what is left continues the
	// deliveries, and is no longer the fix's work to stop.
	w.Done()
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
	if block != nil && block.Kind != checks.BlockChecks {
		continued = append(continued, a.continueBlocked(blocked, *block, rep)...)
	} else if block != nil && len(continued) == 0 {
		continued = append(continued, fmt.Sprintf("Run %s stays blocked until what it waits for is provided: answer the question above, then run `prodcaptain setup --fix --for=%s` again.", forRun, forRun))
	}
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

// resumeRun continues the run with its own ID, from where it stopped.
func (a *app) resumeRun(id string) error {
	dir, err := a.runDir(id)
	if err != nil {
		return err
	}
	_, err = runs.ResumeWith(dir, runs.Changes{
		CheckRewind: func(runDir, worktree string, node *model.Step) error {
			return review.CheckRewind(context.Background(), runDir, worktree, a.runID, node)
		},
	}, runs.LaunchOptions{Out: a.errOut, Asking: a.asking()})
	return err
}

// continueBlocked continues the run a fix was made for when the block was at
// its preflight or its agent step (#357). A preflight blocked run resumes
// whatever the fix did, since resume checks again and parks again with the
// reason if the tool is still missing. An agent step runs again only once no
// check still needs a repair or the operator; it is told what changed, and
// its edits are kept.
func (a *app) continueBlocked(info runs.Info, b checks.SetupBlock, rep checks.FixReport) []string {
	if !b.Fixable(rep.Diagnosis, true) {
		return []string{fmt.Sprintf("Run %s stays blocked until what it waits for is provided: answer the question above, then run `prodcaptain setup --fix --for=%s` again.", info.ID, info.ID)}
	}
	wroteFixed := false
	if b.Kind == checks.BlockAgent {
		rerun, ok := handoff.RerunOf(info.Park)
		if !ok {
			return []string{fmt.Sprintf("Run %s has no agent step to run again; resume it with `prodcaptain resume %s`", info.ID, info.ID)}
		}
		if err := handoff.WriteFixed(info.Dir, handoff.Fixed{Agent: rerun.Agent, Reason: b.Reason, Changes: checks.FixedLines(rep)}); err != nil {
			return []string{fmt.Sprintf("Run %s could not be told what changed (%v); resume it with `prodcaptain resume %s`", info.ID, err, info.ID)}
		}
		wroteFixed = true
	}
	if err := a.resumeRun(info.ID); err != nil {
		if wroteFixed {
			_ = handoff.ClearFixed(info.Dir)
		}
		return []string{fmt.Sprintf("Run %s waited for setup and could not continue: %v; resume it with `prodcaptain resume %s`", info.ID, err, info.ID)}
	}
	return []string{fmt.Sprintf("Run %s continues, with the same ID, from where it stopped.", info.ID)}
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
			if err := a.resumeRun(d.Run); err != nil {
				out = append(out, fmt.Sprintf("Run %s waited for %q and could not continue: %v; resume it with `prodcaptain resume %s`", d.Run, q.Text, err, d.Run))
				continue
			}
			out = append(out, fmt.Sprintf("Run %s continues: what it waited for is met.", d.Run))
		}
	}
	return out
}
