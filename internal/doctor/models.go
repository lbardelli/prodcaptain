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

// checkModels: under a run start, the roles of the run's next pins, as the
// checkout's profile and the settings merge them, or the settings alone for a
// checkout no profile names yet; under doctor, those of every project's next
// run, or of the settings alone when there is no project.
func checkModels(ctx context.Context, e Env) Result {
	settings, err := profile.LoadSettings(e.Home)
	if err != nil {
		return problem(StatusProblem, err.Error(), "correct the settings file the error names")
	}
	type target struct {
		id    string // "" for the settings alone
		layer profile.Layer
	}
	var targets []target
	if e.Worktree != "" {
		p, err := profile.ForWorktree(e.Home, e.Worktree)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			targets = append(targets, target{})
		case err != nil:
			return Result{Status: StatusSkipped, Summary: "not run, as this checkout's profile can't be read: the profiles check reports it"}
		default:
			targets = append(targets, target{id: p.ID, layer: p.Layer})
		}
	} else {
		list, stop := projectProfiles(e)
		if stop != nil {
			return *stop
		}
		for _, p := range list {
			targets = append(targets, target{id: p.ID, layer: p.Layer})
		}
		if len(targets) == 0 {
			targets = append(targets, target{})
		}
	}

	var problems, warnings []Problem
	var offer *codexOffer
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
			if offer == nil {
				o := readCodexOffer(ctx, e)
				offer = &o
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

// readCodexOffer reads the models Codex offers the account a run uses first:
// the first Codex account in the registry's order, as the run's pins list
// them. The CLI runs as a run launches it, on that account's sign-in.
func readCodexOffer(ctx context.Context, e Env) codexOffer {
	o := codexOffer{account: accounts.Default(accounts.Codex)}
	all, err := accounts.Load(e.Home)
	if err != nil {
		o.err = fmt.Errorf("the account registry can't be read: %w", err)
		return o
	}
	if mine := accounts.Of(all, accounts.Codex); len(mine) > 0 {
		o.account = mine[0]
	}
	resolved, err := agentcli.Resolve(ctx, accounts.Codex, e.Getenv)
	if err != nil {
		o.err = err
		return o
	}
	env := environ(e)
	if o.account.Billing != accounts.BillingAPI {
		env = selection.CleanEnv(env, false)
	}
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
