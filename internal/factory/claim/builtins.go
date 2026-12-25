package claim

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	TakeName    = "claim.take"
	ReleaseName = "claim.release"
)

var registerOnce sync.Once

// Register adds claim.take and claim.release to the step registry. It is
// safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(TakeName, take)
		steps.Register(ReleaseName, release)
	})
}

// take is claim.take: the run claims its worktree (P16). A claim another run
// holds parks the run as blocked, naming that run, so a resume tries again
// once it has ended. Taking a claim the run holds already is ok, so the step
// can re-run on resume, and so is one its holder lent the run (Lend), as a
// milestone run lends its claim to each child run.
func take(_ context.Context, in steps.Input) (steps.Result, error) {
	gitDir, runID, err := where(in)
	if err != nil {
		return steps.Result{}, err
	}
	// The step runs in the run's driver, which holds the claim from now on.
	err = Take(gitDir, runID, Self())
	var held *HeldError
	if errors.As(err, &held) {
		return steps.Result{
			Outcome: steps.Blocked(
				fmt.Sprintf("the worktree %s is claimed by run %s", in.ProjectRoot, held.Owner.RunID),
				fmt.Sprintf("wait for run %s to end, or abandon it with `prodcaptain abandon %s`, then `prodcaptain resume %s`", held.Owner.RunID, held.Owner.RunID, runID)),
			Output:   map[string]string{"owner": held.Owner.RunID},
			Captures: map[string]string{"owner": held.Owner.RunID},
		}, nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	return steps.Result{
		Outcome:  steps.OK(),
		Output:   map[string]string{"owner": runID, "dir": Dir(gitDir)},
		Captures: map[string]string{"owner": runID},
	}, nil
}

// release is claim.release: the run lets go of its worktree. A claim the run
// doesn't hold, or none, is ok, so the step can re-run on resume.
func release(_ context.Context, in steps.Input) (steps.Result, error) {
	gitDir, runID, err := where(in)
	if err != nil {
		return steps.Result{}, err
	}
	released, err := Release(gitDir, runID)
	if err != nil {
		return steps.Result{}, err
	}
	return steps.Result{
		Outcome:  steps.OK(),
		Output:   map[string]bool{"released": released},
		Captures: map[string]string{"released": strconv.FormatBool(released)},
	}, nil
}

// where is the git folder of the run's worktree, and the run's ID.
func where(in steps.Input) (gitDir, runID string, err error) {
	if runID = in.RunID(); runID == "" {
		return "", "", errors.New("the worktree claim needs a run: no run folder")
	}
	if in.ProjectRoot == "" {
		return "", "", errors.New("the worktree claim needs the run's worktree")
	}
	gitDir, err = GitDir(in.ProjectRoot)
	return gitDir, runID, err
}
