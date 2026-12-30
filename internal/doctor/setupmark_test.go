package doctor

import "testing"

// #357: a problem of a tool or the platform is the environment's, so the
// blocked run's park carries the setup mark and offers Fix setup; a problem
// of the project's own files, or a warning, doesn't.
func TestReportMarksSetupProblems(t *testing.T) {
	t.Parallel()
	problem := func(id string, status string) Result {
		return Result{ID: id, Status: status, Problems: []Problem{{Message: "m", Fix: "f"}}}
	}
	for _, c := range []struct {
		res  Result
		want bool
	}{
		{problem("tool.claude", StatusProblem), true},
		{problem("platform", StatusProblem), true},
		{problem("worktree.clean", StatusProblem), false},
		{problem("contracts.approved", StatusProblem), false},
		{problem("tool.claude", StatusWarning), false},
	} {
		if got := newReport([]Result{c.res}).Setup; got != c.want {
			t.Errorf("%s as %s: setup = %v; want %v", c.res.ID, c.res.Status, got, c.want)
		}
	}
}
