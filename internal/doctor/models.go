package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/profile"
)

// ModelsCheck is the check of each role's model (#93, J1.2, J3.1): a model
// of another provider than the one its role runs, and a Codex role's model
// that Codex doesn't offer the account the run uses, are problems, so a run
// is refused before it is created. Every run start runs it, and doctor does.
const ModelsCheck = "models"

// CodexModelsArgs is the command that lists the models Codex offers the
// signed-in account, as JSON. It is a debugging command of Codex's, so its
// format may change: a list that can't be read refuses nothing.
var CodexModelsArgs = []string{"debug", "models"}

// codexModel is one model of CodexModelsArgs's list.
type codexModel struct {
	Slug       string `json:"slug"`
	Visibility string `json:"visibility"`
}

// codexOffer is the models Codex offers an account, or why they couldn't be
// read.
type codexOffer struct {
	account accounts.Account
	slugs   []string
	// listed are the slugs Codex lists for people, the ones a refusal names.
	listed []string
	err    error
}

// RunRoles are the roles a run start pins, for the models check (#93): the
// run's project, the profile layer and the settings its pins were resolved
// from, the Codex account it uses first and whether its project allows API
// billing. The check then reads no profile and no settings of its own, so it
// checks the roles the new run runs, and Codex as that run launches it.
type RunRoles struct {
	Project         string
	Layer, Settings profile.Layer
	Codex           accounts.Account
	AllowAPIBilling bool
}

// modelsTarget is a project whose next run's roles the models check reads,
// or the settings alone when id is "".
type modelsTarget struct {
	id    string
	layer profile.Layer
	// codex is the account a Codex role's model is checked for, and allow
	// whether the launch keeps the API-billing variables.
	codex accounts.Account
	allow bool
	// codexErr is why codex couldn't be found.
	codexErr error
}

// checkModels: under a run start, the roles the run pins (e.Roles); under
// doctor, those of every project's next run, or of the settings alone when
// there is no project.
func checkModels(ctx context.Context, e Env) Result {
	var settings profile.Layer
	var targets []modelsTarget
	if e.Roles != nil {
		settings = e.Roles.Settings
		targets = append(targets, modelsTarget{id: e.Roles.Project, layer: e.Roles.Layer, codex: e.Roles.Codex, allow: e.Roles.AllowAPIBilling})
	} else {
		var err error
		if settings, err = profile.LoadSettings(e.Home); err != nil {
			return problem(StatusProblem, err.Error(), "correct the settings file the error names")
		}
		codex, codexErr := firstCodexAccount(e.Home)
		var list []*profile.Profile
		if e.Worktree != "" {
			// The checkout's profile, or the settings alone for one no
			// profile names yet.
			p, err := profile.ForWorktree(e.Home, e.Worktree)
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				return Result{Status: StatusSkipped, Summary: "not run, as this checkout's profile can't be read: the profiles check reports it"}
			default:
				list = append(list, p)
			}
		} else {
			var stop *Result
			if list, stop = projectProfiles(e); stop != nil {
				return *stop
			}
		}
		for _, p := range list {
			// A profile whose billing can't be read is the profiles check's
			// to report; its models are checked without API billing.
			allow, _ := selection.AllowsAPIBilling(p)
			targets = append(targets, modelsTarget{id: p.ID, layer: p.Layer, codex: codex, codexErr: codexErr, allow: allow})
		}
		if len(targets) == 0 {
			targets = append(targets, modelsTarget{codex: codex, codexErr: codexErr})
		}
	}

	var problems, warnings []Problem
	// Each account and billing reads its own offer, once.
	type offerKey struct {
		n     int
		allow bool
	}
	offers := map[offerKey]codexOffer{}
	checked := 0
	for _, t := range targets {
		merged, sources, _ := profile.Explain(t.layer, settings)
		who := "your settings"
		if t.id != "" {
			who = "project " + t.id
		}
		for _, name := range slices.Sorted(maps.Keys(merged.Roles)) {
			r := merged.Roles[name]
			if r.Model == "" {
				continue
			}
			key := "roles." + name + ".model"
			from := sourceName(sources[key])
			fix := modelFix(sources[key], t.id, name)
			checked++
			if err := profile.CheckRole(merged.Models, name, r); err != nil {
				var me *profile.ModelError
				if errors.As(err, &me) {
					problems = append(problems, Problem{
						Message: fmt.Sprintf("%s: roles.%s runs %s, as %s sets it, but its model %s, from %s, is a %s model", who, name, r.CLI, sourceName(sources["roles."+name+".cli"]), r.Model, from, me.Of),
						Fix:     fix + ", with a " + r.CLI + " model or an empty value for " + r.CLI + "'s default; ProdCaptain never changes the provider or the model by itself",
					})
				} else {
					problems = append(problems, Problem{Message: who + ": " + err.Error(), Fix: fix})
				}
				continue
			}
			if r.CLI != accounts.Codex {
				continue
			}
			k := offerKey{t.codex.N, t.allow}
			offer, ok := offers[k]
			switch {
			case ok:
			case t.codexErr != nil:
				offer = codexOffer{account: t.codex, err: t.codexErr}
				offers[k] = offer
			default:
				offer = readCodexOffer(ctx, e, t.codex, t.allow)
				offers[k] = offer
			}
			account := fmt.Sprintf("codex account %d", offer.account.N)
			switch {
			case offer.err != nil:
				warnings = append(warnings, Problem{
					Message: fmt.Sprintf("%s: roles.%s.model %s, from %s, wasn't checked: the models Codex offers %s couldn't be read: %v", who, name, r.Model, from, account, offer.err),
					Fix:     "nothing is needed to start a run: the model is checked when the role's first step runs. To check it now, make `codex " + strings.Join(CodexModelsArgs, " ") + "` work, then run prodcaptain doctor",
				})
			case !slices.Contains(offer.slugs, r.Model):
				problems = append(problems, Problem{
					Message: fmt.Sprintf("%s: roles.%s.model %s, from %s, is not a model Codex offers %s; it offers %s", who, name, r.Model, from, account, strings.Join(offer.listed, ", ")),
					Fix:     fix + ", with one of the models Codex offers, or an empty value for Codex's default",
				})
			}
		}
	}
	switch {
	case len(problems) > 0:
		return Result{Status: StatusProblem, Summary: fmt.Sprintf("%d roles have a model their provider doesn't offer", len(problems)), Problems: problems}
	case len(warnings) > 0:
		return Result{Status: StatusWarning, Summary: "the models Codex offers couldn't be read: the Codex roles' models weren't checked", Problems: warnings}
	case checked == 0:
		return Result{Status: StatusSkipped, Summary: "no role sets a model: each CLI's default applies"}
	}
	return Result{Status: StatusOK, Summary: "each role's model is one its provider offers"}
}

// sourceName is the layer a value comes from, as people read it.
func sourceName(source string) string {
	switch source {
	case profile.FromProject:
		return "the project"
	case profile.FromSettings:
		return "your settings"
	}
	return "the default"
}

// modelFix is the command that sets role's model in the layer its value
// comes from: the project's profile, else the settings.
func modelFix(source, project, role string) string {
	if source == profile.FromProject && project != "" {
		return "prodcaptain profile set --profile " + project + " roles." + role + ".model <model>"
	}
	return "prodcaptain config set roles." + role + ".model <model>"
}

// firstCodexAccount is the Codex account a project's next run uses first:
// the first in the registry's order.
func firstCodexAccount(home string) (accounts.Account, error) {
	all, err := accounts.Load(home)
	if err != nil {
		return accounts.Default(accounts.Codex), fmt.Errorf("the account registry can't be read: %w", err)
	}
	if mine := accounts.Of(all, accounts.Codex); len(mine) > 0 {
		return mine[0], nil
	}
	return accounts.Default(accounts.Codex), nil
}

// readCodexOffer reads the models Codex offers account, with the environment
// a run's launch gives Codex: the account's sign-in, and the API-billing
// variables only when the project allows API billing (allow), as the launch
// keeps them (P6).
func readCodexOffer(ctx context.Context, e Env, account accounts.Account, allow bool) codexOffer {
	o := codexOffer{account: account}
	resolved, err := agentcli.Resolve(ctx, accounts.Codex, e.Getenv)
	if err != nil {
		o.err = err
		return o
	}
	env := selection.CleanEnv(environ(e), allow)
	env = append(env, "PATH="+e.Getenv("PATH"), "HOME="+e.Getenv("HOME"))
	env = append(env, o.account.Env()...)
	status := selection.RunStatusWith(map[string]string{accounts.Codex: resolved.Path})
	exit, stdout, stderr, err := status(ctx, env, accounts.Codex, CodexModelsArgs...)
	switch {
	case err != nil:
		o.err = err
		return o
	case exit != 0:
		o.err = fmt.Errorf("codex %s exited %d", strings.Join(CodexModelsArgs, " "), exit)
		if line := firstLine(stderr+"\n"+stdout, o.err); line != o.err.Error() {
			o.err = fmt.Errorf("%w: %s", o.err, line)
		}
		return o
	}
	var list struct {
		Models []codexModel `json:"models"`
	}
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		o.err = fmt.Errorf("codex %s gave no model list: %v", strings.Join(CodexModelsArgs, " "), err)
		return o
	}
	for _, m := range list.Models {
		if m.Slug == "" {
			continue
		}
		o.slugs = append(o.slugs, m.Slug)
		if m.Visibility != "hide" {
			o.listed = append(o.listed, m.Slug)
		}
	}
	if len(o.slugs) == 0 {
		o.err = fmt.Errorf("codex %s listed no model", strings.Join(CodexModelsArgs, " "))
	}
	return o
}
