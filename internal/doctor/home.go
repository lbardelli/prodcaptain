package doctor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"prodcaptain/internal/accounts"
)

// HomeCheck is the check of ProdCaptain's home and the folder variables it is
// resolved with (P5): commands refuse to start on its problems, and doctor
// reports them.
const HomeCheck = "home"

// FolderVariables are the variables that name a folder ProdCaptain resolves:
// its home, and the sign-in folders the path guard knows.
var FolderVariables = []string{"HOME", "PRODCAPTAIN_HOME", accounts.Variable(accounts.Claude), accounts.Variable(accounts.Codex)}

// HomeProblems are what is wrong with ProdCaptain's home, home, as getenv
// resolves it: a folder variable that is set but not absolute, so it names a
// different folder from each working directory, and a home at or under a
// sign-in folder, where ProdCaptain never writes (P5). Each names the variable
// and the folder, and says what to change.
func HomeProblems(home string, getenv func(string) string) []Problem {
	var out []Problem
	for _, v := range FolderVariables {
		if p := getenv(v); p != "" && !filepath.IsAbs(p) {
			out = append(out, Problem{
				Message: fmt.Sprintf("%s is %q, which is not absolute, so it names a different folder from each working directory", v, p),
				Fix:     fmt.Sprintf("set %s to an absolute path, such as %q, or unset it", v, absOr(p)),
			})
		}
	}
	var ge *accounts.GuardError
	if err := accounts.NewGuard(home, getenv).CheckWrite(home); errors.As(err, &ge) {
		from, fix := "PRODCAPTAIN_HOME", "set PRODCAPTAIN_HOME to a folder outside every sign-in folder, or unset it to use ~/.prodcaptain"
		if getenv("PRODCAPTAIN_HOME") == "" {
			from, fix = "HOME", "set CLAUDE_CONFIG_DIR or CODEX_HOME to a folder that doesn't hold "+home+", or set PRODCAPTAIN_HOME to a folder outside every sign-in folder"
		}
		out = append(out, Problem{
			Message: fmt.Sprintf("ProdCaptain's home %s, from %s, is %s, where ProdCaptain never writes (P5)", home, from, strings.TrimPrefix(ge.Why, "it is ")),
			Fix:     fix,
		})
	}
	return out
}

// absOr is p made absolute against the working directory, else p.
func absOr(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// checkHome is HomeCheck in the registry.
func checkHome(_ context.Context, e Env) Result {
	ps := HomeProblems(e.Home, e.Getenv)
	if len(ps) == 0 {
		return Result{Status: StatusOK, Summary: "ProdCaptain's home " + e.Home + " is absolute and outside every sign-in folder"}
	}
	res := Result{Status: StatusProblem, Problems: ps, Summary: ps[0].Message}
	if len(ps) > 1 {
		res.Summary = fmt.Sprintf("%d problems with ProdCaptain's home and its folder variables", len(ps))
	}
	return res
}
