package checks

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// Fix (#356; #332, J1.7): `prodcaptain setup --fix` diagnoses the checks
// with the code of `--diagnose`, makes every repair its permissions allow
// (it saves each repair that, tried on the copy, made its check pass, as a
// run does), runs the affected checks again, and reports a fix only for a
// check that could then run. What only the operator can provide is an
// outstanding requirement, recorded once per project with one plain
// question. A requirement whose check can run is met: the deliveries waiting
// for it are returned for the caller to continue. A fix never removes a
// check, makes it optional or widens a permission.

// FixedCheck is a check a repair made able to run.
type FixedCheck struct {
	ID     string `json:"id"`
	Repair string `json:"repair"`
	// State is the check's state after the repair: ready, or code when it
	// runs and fails because of the project's code.
	State string `json:"state"`
}

// Question is one plain question for an outstanding requirement, and how it
// is answered.
type Question struct {
	Checks []string `json:"checks"`
	Text   string   `json:"text"`
	Answer string   `json:"answer"`
}

// FixReport is what `setup --fix` did.
type FixReport struct {
	// Diagnosis is the checks' state after the repairs.
	Diagnosis Diagnosis    `json:"diagnosis"`
	Fixed     []FixedCheck `json:"fixed"`
	// Questions are the outstanding requirements, one question each.
	Questions []Question `json:"questions"`
	// Met are the requirements the checks that can now run no longer need,
	// with the deliveries that waited for them.
	Met []Requirement `json:"met"`
}

// couldRun says a diagnosed check ran, whatever its result.
func couldRun(state string) bool { return state == StateReady || state == StateCode }

// Fix repairs what ProdCaptain may repair, records what it can't, and says
// both. It saves the diagnosis it ends with as the last known one.
func (r Runner) Fix(ctx context.Context, o DiagnoseOptions) (FixReport, error) {
	d, err := r.diagnoseSome(ctx, o, nil)
	if err != nil {
		return FixReport{}, err
	}
	rep := FixReport{Fixed: []FixedCheck{}, Questions: []Question{}, Met: []Requirement{}}
	var repaired []string
	repairOf := map[string]string{}
	versions := versionsOf(ctx, o.Worktree)
	for _, c := range d.Checks {
		if c.State != StateRepairable || c.Repair == "" {
			continue
		}
		repairOf[c.ID] = c.Repair
		repaired = append(repaired, c.ID)
	}
	if len(repaired) > 0 {
		// Save the repairs, all at once, remembering what each replaced: a
		// fix that doesn't finish (Stop included) puts the saved repairs back
		// as they were, so none stays saved that wasn't shown to work.
		type before struct {
			saved savedRepair
			had   bool
		}
		prior := map[string]before{}
		if err := updateRepairs(o.Home, o.Profile.ID, func(m map[string]savedRepair) {
			prior = map[string]before{}
			for _, cid := range repaired {
				id := repairOf[cid]
				if _, seen := prior[id]; !seen {
					s, had := m[id]
					prior[id] = before{saved: s, had: had}
				}
				m[id] = savedRepair{Versions: versions, Run: "setup", At: time.Now().UTC()}
			}
		}); err != nil {
			return FixReport{}, err
		}
		undo := func(cause error) error {
			if err := updateRepairs(o.Home, o.Profile.ID, func(m map[string]savedRepair) {
				for id, b := range prior {
					if b.had {
						m[id] = b.saved
					} else {
						delete(m, id)
					}
				}
			}); err != nil {
				return errors.Join(cause, fmt.Errorf("put back the saved repairs: %w", err))
			}
			return cause
		}
		// Run the affected checks again, with the repairs saved.
		again, err := r.diagnoseSome(ctx, o, repaired)
		if err != nil {
			return FixReport{}, undo(err)
		}
		worked := map[string]bool{}
		for _, c := range again.Checks {
			i := slices.IndexFunc(d.Checks, func(x CheckDiagnosis) bool { return x.ID == c.ID })
			if i >= 0 {
				d.Checks[i] = c
			}
			if couldRun(c.State) {
				worked[repairOf[c.ID]] = true
				rep.Fixed = append(rep.Fixed, FixedCheck{ID: c.ID, Repair: repairOf[c.ID], State: c.State})
			}
		}
		// A repair is kept when at least one check that uses it could run;
		// one that made no check run isn't kept.
		for _, c := range again.Checks {
			id := repairOf[c.ID]
			if worked[id] {
				continue
			}
			if err := updateRepairs(o.Home, o.Profile.ID, func(m map[string]savedRepair) { delete(m, id) }); err != nil {
				return FixReport{}, undo(err)
			}
		}
	}
	rep.Diagnosis = d
	if err := saveDiagnosis(o.Home, o.Profile.ID, d); err != nil {
		return FixReport{}, err
	}
	// The permissions the operator gave are tried again (J1.8): one whose
	// trial works now meets its requirement; one that fails again keeps it,
	// with what this trial found; one no longer allowed isn't tried, and its
	// requirement is dropped, never met.
	tried := r.TryPermissions(ctx, o.Home, o.Profile, o.Worktree)
	perm, err := o.Profile.Permissions()
	if err != nil {
		return FixReport{}, err
	}
	works := func(q Requirement) bool {
		return q.Permission != "" && slices.ContainsFunc(tried, func(t Trial) bool { return t.ID == q.Permission && t.Works })
	}
	var needs []Requirement
	err = updateSetup(o.Home, o.Profile.ID, func(f *setupFile) {
		kept := []Requirement{}
		needs = nil
		for _, q := range f.Requirements {
			if q.Check == permissionsCheck {
				if works(q) {
					rep.Met = append(rep.Met, q)
				}
				continue
			}
			if q.Check == HostedCICheck {
				// A run that needs GitHub-hosted CI continues once it is allowed.
				if perm.Allows(profile.UseHostedCI) {
					rep.Met = append(rep.Met, q)
				} else {
					kept, needs = append(kept, q), append(needs, q)
				}
				continue
			}
			ci := slices.IndexFunc(d.Checks, func(c CheckDiagnosis) bool { return c.ID == q.Check })
			if ci >= 0 && couldRun(d.Checks[ci].State) {
				// Its check can run: the requirement is met.
				rep.Met = append(rep.Met, q)
				continue
			}
			kept = append(kept, q)
		}
		for _, c := range d.Checks {
			if c.State != StateOperator {
				continue
			}
			text := oneSentence(c.Reason, c.Next)
			i := slices.IndexFunc(kept, func(q Requirement) bool { return q.Check == c.ID })
			if i < 0 {
				kept = append(kept, Requirement{Text: text, Check: c.ID, Deliveries: []Delivery{}})
				continue
			}
			kept[i].Text = text
		}
		f.Requirements = withTrials(kept, tried)
	})
	if err != nil {
		return FixReport{}, err
	}
	for _, t := range tried {
		if !t.Works {
			rep.Questions = append(rep.Questions, Question{Checks: []string{}, Text: oneSentence(t.Text, ""),
				Answer: "do it, then run `prodcaptain setup --fix` again, or no longer allow " + t.ID + " with `prodcaptain setup --deny=" + t.ID + "`"})
		}
	}
	for _, q := range needs {
		rep.Questions = append(rep.Questions, Question{Checks: []string{}, Text: q.Text, Answer: allowAnswer(q.Permission)})
	}
	// One question for each distinct requirement of the diagnosis.
	for _, c := range d.Checks {
		if c.State != StateOperator {
			continue
		}
		text := oneSentence(c.Reason, c.Next)
		if i := slices.IndexFunc(rep.Questions, func(q Question) bool { return q.Text == text }); i >= 0 {
			rep.Questions[i].Checks = append(rep.Questions[i].Checks, c.ID)
			continue
		}
		answer := "do it, then run `prodcaptain setup --fix` again"
		if id := AllowAsked(c.Next); id != "" {
			answer = allowAnswer(id)
		}
		rep.Questions = append(rep.Questions, Question{Checks: []string{c.ID}, Text: text, Answer: answer})
	}
	return rep, nil
}

// allowAnswer is how the operator answers a question that asks for the
// permission id.
func allowAnswer(id string) string {
	return "answer yes with `prodcaptain setup --allow=" + id + "`, or no by leaving it"
}

// RunInProgress is the run that holds the project's worktree and may still
// be editing it, or "" when none does.
//
// A blocked run holds the claim without editing: it doesn't count (#357), so
// its own fix, and every other, never waits for it.
func RunInProgress(home, worktree string) (string, error) {
	gitDir, err := claim.GitDir(worktree)
	if err != nil {
		return "", err
	}
	owner, err := claim.Holder(gitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !owner.Running() {
		return "", nil
	}
	if dir, err := runs.Find(home, owner.RunID); err == nil {
		if info, err := runs.Status(dir); err == nil && info.Status != runs.Running {
			return "", nil
		}
	}
	return owner.RunID, nil
}

// WaitIdle returns once no run is in progress in the project's worktree
// (#356): a fix never works while a run does. It polls every poll, calls
// waiting once for the run it waits for, and gives up after timeout.
func WaitIdle(ctx context.Context, home, worktree string, poll, timeout time.Duration, waiting func(run string)) error {
	deadline := time.Now().Add(timeout)
	told := ""
	for {
		run, err := RunInProgress(home, worktree)
		if err != nil {
			return err
		}
		if run == "" {
			return nil
		}
		if run != told && waiting != nil {
			waiting(run)
			told = run
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("run %s is still in progress in this project: fixes wait until it finishes", run)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}
