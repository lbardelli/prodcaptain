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

// planCommand runs `prodcaptain plan check <path> [--brief <brief>]`, which
// the agent of a plan step runs on the plan it wrote before it asks the
// operator to accept it (#260). It checks the plan's Production criteria
// sections exactly as design.plan, after the step, and publication do
// (publish.CriteriaProblems), and, with the feature brief the plan is for,
// that its Check plan section carries the brief's check plan word for word
// (publish.BriefCheckPlanProblems, #329). It changes nothing. A plan that
// fails fails the command, naming each line.
func (a *app) planCommand(argv []string) (any, error) {
	const usage = "usage: prodcaptain plan check <path> [--brief <brief>] [--json]"
	rest := withoutJSON(argv)
	brief, briefGiven := "", false
	switch {
	case len(rest) == 3 && strings.HasPrefix(rest[2], "--brief="):
		brief, briefGiven, rest = strings.TrimPrefix(rest[2], "--brief="), true, rest[:2]
	case len(rest) == 4 && rest[2] == "--brief":
		brief, briefGiven, rest = rest[3], true, rest[:2]
	}
	if len(rest) != 2 || rest[0] != "check" || rest[1] == "" || rest[1][0] == '-' || (briefGiven && (brief == "" || brief[0] == '-')) {
		return nil, errf(KindInvalidInput, "%s", usage)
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
	if brief != "" {
		at, err := a.resolve(brief)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(at) // #nosec G304 -- the file the caller names, read only
		if errors.Is(err, fs.ErrNotExist) {
			return nil, &Error{Kind: KindPlanInvalid, Message: "there is no feature brief at " + brief + ": name the brief the plan is for"}
		}
		if err != nil {
			return nil, err
		}
		problems, err := publish.BriefCheckPlanProblems(string(text), data)
		if err != nil {
			return nil, &Error{Kind: KindPlanInvalid, Message: "the feature brief at " + brief + " is not JSON: " + err.Error()}
		}
		if len(problems) > 0 {
			return nil, &Error{Kind: KindPlanInvalid,
				Message: "the plan at " + file + " doesn't carry the check plan of " + brief + ", which the design run refuses: " + strings.Join(problems, "; "),
				Next:    publish.CheckPlanFix(file, brief) + ", then run this check again"}
		}
		a.text("the plan at %s passes the production criteria check and carries the check plan of %s", file, brief)
		return planChecked{Path: file, Valid: true}, nil
	}
	a.text("the plan at %s passes the production criteria check", file)
	return planChecked{Path: file, Valid: true}, nil
}
