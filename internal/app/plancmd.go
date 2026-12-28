package app

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	"prodcaptain/internal/factory/publish"
)

// KindPlanInvalid is a plan that `prodcaptain plan check` checked and found
// invalid.
const KindPlanInvalid = "plan_invalid"

// planChecked is what `prodcaptain plan check` reports of a plan that passes.
type planChecked struct {
	Path  string `json:"path"`
	Valid bool   `json:"valid"`
}

// planCommand runs `prodcaptain plan check <path>`, which the agent of a
// plan step runs on the plan it wrote before it asks the operator to accept
// it (#260). It checks the plan's Production criteria sections exactly as
// design.plan, after the step, and publication do (publish.CriteriaProblems),
// and changes nothing. A plan that fails fails the command, naming each line.
func (a *app) planCommand(argv []string) (any, error) {
	rest := withoutJSON(argv)
	if len(rest) != 2 || rest[0] != "check" || rest[1] == "" || rest[1][0] == '-' {
		return nil, errf(KindInvalidInput, "usage: prodcaptain plan check <path> [--json]")
	}
	file := rest[1]
	path, err := a.resolve(file)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(path) // #nosec G304 -- the file the caller names, read only
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &Error{Kind: KindPlanInvalid, Message: "there is no plan at " + file + ": write it there"}
	}
	if err != nil {
		return nil, err
	}
	if problems := publish.CriteriaProblems(string(text)); len(problems) > 0 {
		return nil, &Error{Kind: KindPlanInvalid,
			Message: "the plan at " + file + " has production criteria the design run refuses: " + strings.Join(problems, "; "),
			Next:    publish.CriteriaFix(file) + ", then run this check again"}
	}
	a.text("the plan at %s passes the production criteria check", file)
	return planChecked{Path: file, Valid: true}, nil
}
