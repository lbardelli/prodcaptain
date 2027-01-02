package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/doctor"
	engine "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

const runUsage = `usage:
  prodcaptain run <workflow> [<param>=<value>...] [--wait] [--foreground] [--json]
  prodcaptain runs [--status <status>[,<status>...]] [--json]
  prodcaptain status <run> [--follow] [--graph] [--json]
  prodcaptain criteria <run> <n> confirmed|not-met [--note=<text>] [--json]
  prodcaptain stop <run> [--json]
  prodcaptain resume <run> [--from <node>] [--role <role> [--provider <claude|codex>] [--model <model>]] [--account <n>] [--wait] [--foreground] [--json]
  prodcaptain resume <run> --fix-handoff [--wait] [--foreground] [--json]   (sends the invalid handoff the run is blocked at back to its agent step)
  prodcaptain resume <run> --attach [--json]   (in a terminal: runs the interactive step the run waits at)
  prodcaptain rerun <run> [--wait] [--foreground] [--json]
  prodcaptain recover <run> [--remove-stale] [--wait] [--foreground] [--json]   (saves the changes that block the run, cleans its checkout, then resumes it)
  prodcaptain abandon <run> [--json]
  prodcaptain delete <run> [--json]   (removes the folder of an abandoned or completed run)`

// runFlags are the arguments of a run command: its words and its options.
type runFlags struct {
	words                                   []string
	wait, foreground, follow, graph, attach bool
	fixHandoff                              bool
	// removeStale is recover's confirmation that the stale registration
	// holding the run's branch is removed (J5.10).
	removeStale bool
	// values are the options that take a value, by name: --from, --role,
	// --provider, --model and --account.
	values map[string]string
}

// valueFlags are the run options that take a value, as --name <value> or
// --name=<value>. Only runs takes --status.
var valueFlags = []string{"--from", "--role", "--provider", "--model", "--account", "--status", "--note"}

// parseRunFlags reads args, refusing an option the command doesn't take.
func parseRunFlags(cmd string, args []string, allowed ...string) (runFlags, error) {
	f := runFlags{values: map[string]string{}}
	for i := 0; i < len(args); i++ {
		s := args[i]
		name, value, hasValue := strings.Cut(s, "=")
		switch {
		case s == "--json":
		case slices.Contains(valueFlags, name) && slices.Contains(allowed, name):
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return f, errf(KindInvalidInput, "%s %s needs a value\n%s", cmd, name, runUsage)
				}
				i++
				value = args[i]
			}
			if _, twice := f.values[name]; twice {
				return f, errf(KindInvalidInput, "%s takes %s once\n%s", cmd, name, runUsage)
			}
			if strings.TrimSpace(value) == "" {
				return f, errf(KindInvalidInput, "%s %s needs a value\n%s", cmd, name, runUsage)
			}
			f.values[name] = value
		case strings.HasPrefix(s, "-") && !slices.Contains(allowed, s):
			return f, errf(KindInvalidInput, "%s does not take %s\n%s", cmd, s, runUsage)
		case s == "--wait":
			f.wait = true
		case s == "--foreground":
			f.foreground = true
		case s == "--follow":
			f.follow = true
		case s == "--graph":
			f.graph = true
		case s == "--attach":
			f.attach = true
		case s == "--fix-handoff":
			f.fixHandoff = true
		case s == "--remove-stale":
			f.removeStale = true
		default:
			f.words = append(f.words, s)
		}
	}
	return f, nil
}

// runCommand runs one of the run commands (journeys J5 and J10).
func (a *app) runCommand(cmd string, args []string) (any, error) {
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	switch cmd {
	case "run":
		f, err := parseRunFlags(cmd, args, "--wait", "--foreground")
		if err != nil {
			return nil, err
		}
		return a.runStart(home, f)
	case "runs":
		f, err := parseRunFlags(cmd, args, "--status")
		if err != nil {
			return nil, err
		}
		if len(f.words) != 0 {
			return nil, errf(KindInvalidInput, "runs takes no arguments")
		}
		statuses, err := statusFilter(f.values["--status"])
		if err != nil {
			return nil, err
		}
		return a.runList(home, statuses)
	case "delete":
		f, err := parseRunFlags(cmd, args)
		if err != nil {
			return nil, err
		}
		if len(f.words) != 1 {
			return nil, errf(KindInvalidInput, "delete needs one run ID\n%s", runUsage)
		}
		a.runID = f.words[0]
		info, err := runs.Delete(home, a.runID)
		if err != nil {
			return nil, runError(err, a.runID)
		}
		a.text("run %s (%s, %s) is deleted: its folder %s is removed", info.ID, info.Workflow, info.Status, info.Dir)
		return deletedRun{RunID: info.ID, Workflow: info.Workflow, Status: info.Status, Dir: info.Dir, Deleted: true}, nil
	case "criteria":
		return a.recordCriterion(home, args)
	}

	allowed := map[string][]string{
		"status": {"--follow", "--graph"}, "stop": nil, "abandon": nil,
		"resume": {"--wait", "--foreground", "--attach", "--fix-handoff", "--from", "--role", "--provider", "--model", "--account"}, "rerun": {"--wait", "--foreground"},
		"recover": {"--wait", "--foreground", "--remove-stale"},
	}[cmd]
	f, err := parseRunFlags(cmd, args, allowed...)
	if err != nil {
		return nil, err
	}
	if len(f.words) != 1 {
		return nil, errf(KindInvalidInput, "%s needs one run ID\n%s", cmd, runUsage)
	}
	a.runID = f.words[0]
	dir, err := runs.Find(home, a.runID)
	if cmd == "abandon" && errors.Is(err, runs.ErrNotFound) {
		if r, released, lostErr := a.abandonLost(a.runID); lostErr != nil || released {
			if lostErr != nil {
				return nil, lostErr
			}
			a.text("run %s has no run folder; the worktree claim it held is released", a.runID)
			return r, nil
		}
	}
	if err != nil {
		return nil, runError(err, "")
	}
	launch := runs.LaunchOptions{Wait: f.wait, Foreground: f.foreground, Out: a.errOut, Asking: a.asking()}
	var info runs.Info
	switch cmd {
	case "status":
		if f.follow {
			info, err = runs.Follow(dir, 500*time.Millisecond, func(i runs.Info) {
				a.text("%s %s%s", time.Now().Format(time.TimeOnly), i.Status, atStep(i))
			})
		}
		// The status, its actions and the graph come from one observation
		// of the run, a journey builder's journey graph included: a run that
		// --follow saw end is observed once more.
		var state model.RunState
		var journeyG *journeys.Graph
		var journeyErr error
		read := func() error { return nil }
		if f.graph {
			read = func() error {
				journeyG, journeyErr = journeyGraph(dir)
				return nil
			}
		}
		if err == nil && (f.graph || !f.follow) {
			info, state, err = runs.ObserveWith(dir, read)
		}
		if err != nil {
			return nil, runError(err, a.runID)
		}
		if journeyErr != nil {
			return nil, journeyErr
		}
		view, err := a.showRun(info, dir)
		switch {
		case err != nil:
			return nil, err
		case !f.graph:
			return view, nil
		}
		return a.graphView(view, dir, state, journeyG)
	case "stop":
		info, err = runs.Stop(dir)
	case "resume":
		if f.attach {
			// The interactive step runs in this terminal: it changes nothing
			// else, and waits for nothing but its step.
			if f.wait || f.foreground || f.fixHandoff || len(f.values) > 0 {
				return nil, errf(KindInvalidInput, "resume --attach takes no other option\n%s", runUsage)
			}
			info, err = runs.Attach(dir, a.errOut)
			break
		}
		if f.fixHandoff && len(f.values) > 0 {
			return nil, errf(KindInvalidInput, "resume --fix-handoff takes no --from, --role, --provider, --model or --account\n%s", runUsage)
		}
		if spec, ok, err := a.attachTerminal(dir, f); ok || err != nil {
			return spec, err
		}
		account := 0
		if v, ok := f.values["--account"]; ok {
			if account, err = strconv.Atoi(v); err != nil || account < 1 || account > accounts.MaxPerProvider {
				return nil, errf(KindInvalidInput, "resume --account takes an account number from 1 to %d, not %q\n%s", accounts.MaxPerProvider, v, runUsage)
			}
		}
		info, err = runs.ResumeWith(dir, runs.Changes{
			From: f.values["--from"], Role: f.values["--role"], Provider: f.values["--provider"], Model: f.values["--model"], Account: account,
			FixHandoff: f.fixHandoff,
			CheckRewind: func(runDir, worktree string, node *model.Step) error {
				return review.CheckRewind(context.Background(), runDir, worktree, a.runID, node)
			},
		}, launch)
	case "rerun":
		info, err = a.rerun(home, dir, launch)
	case "recover":
		return a.recoverRun(home, dir, f.removeStale, launch)
	case "abandon":
		var r runs.AbandonResult
		r, err = runs.Abandon(dir)
		if err != nil {
			return nil, runError(err, a.runID)
		}
		a.report(r.Info)
		if r.ClaimReleased {
			a.text("  the worktree claim is released")
		}
		return r, nil
	}
	if err != nil {
		return nil, runError(err, a.runID)
	}
	a.report(info)
	if cmd == "rerun" {
		return a.started(info), nil
	}
	return info, nil
}

// abandonLost is abandon for a run whose folder is lost (J5.5): when the
// checkout the command runs in is claimed by that run, the claim is released,
// so a new run can take the worktree, once every process the claim records
// for the run has ended. It reports whether it released one.
func (a *app) abandonLost(id string) (runs.AbandonResult, bool, error) {
	gitDir, err := claim.GitDir(a.path("."))
	if errors.Is(err, claim.ErrNoCheckout) {
		return runs.AbandonResult{}, false, nil // no checkout here: no claim to release
	}
	if err != nil {
		// git could not say whether this checkout holds the lost run's claim.
		return runs.AbandonResult{}, false, &Error{Kind: KindControlError,
			Message: fmt.Sprintf("run %s has no run folder, and whether this checkout holds its claim could not be read: %v", id, err),
			Next:    "make git work in this checkout, then prodcaptain abandon " + id}
	}
	released, err := claim.ReleaseEnded(gitDir, id)
	if errors.Is(err, claim.ErrAlive) {
		return runs.AbandonResult{}, false, &Error{Kind: KindRunActive,
			Message: fmt.Sprintf("run %s has no run folder, but %v; it may still edit the worktree, so its claim stays", id, err),
			Next:    "wait for those processes to end, or end them, then prodcaptain abandon " + id}
	}
	if err != nil || !released {
		return runs.AbandonResult{}, false, err
	}
	info := runs.Info{Run: runs.Run{ID: id}, Status: runs.Abandoned, Actions: []string{}}
	return runs.AbandonResult{Info: info, ClaimReleased: true}, true, nil
}

// runStart runs `prodcaptain run`: it creates the run folder for the profile of
// the current checkout, then starts the driver.
func (a *app) runStart(home string, f runFlags) (any, error) {
	if len(f.words) == 0 {
		return nil, errf(KindInvalidInput, "run needs a workflow\n%s", runUsage)
	}
	params := map[string]string{}
	for _, w := range f.words[1:] {
		name, value, ok := strings.Cut(w, "=")
		if !ok || name == "" {
			return nil, errf(KindInvalidInput, "a workflow parameter is <name>=<value>, not %q", w)
		}
		params[name] = value
	}
	spec, err := a.runSpec(home, "")
	if missing := (*Error)(nil); errors.As(err, &missing) && missing.Kind == KindProfileNotFound && isSetup(f.words[0]) {
		// A setup workflow makes the profile: profile.init is its first step.
		spec, err = a.setupSpec(home, "", params["id"])
	}
	if err != nil {
		return nil, err
	}
	if err := a.readFiles(f.words[0], params); err != nil {
		return nil, err
	}
	spec.Workflow, spec.Params = f.words[0], params
	if err := a.refuseWorkflow(home, spec, ""); err != nil {
		return nil, err
	}
	dir, run, err := runs.Create(spec)
	a.runID = run.ID // set even on an error, once the run's folder exists
	if err != nil && run.ID != "" {
		return nil, runError(err, run.ID)
	}
	var refused *Error
	if errors.As(err, &refused) {
		return nil, refused
	}
	if err != nil {
		return nil, errf(KindInvalidInput, "%v", err)
	}
	info, err := runs.Launch(dir, runs.LaunchOptions{Wait: f.wait, Foreground: f.foreground, Out: a.errOut, Asking: a.asking()})
	if err != nil {
		return nil, runError(err, run.ID)
	}
	a.report(info)
	return a.started(info), nil
}

// refuseWorkflow refuses to start a run of spec's workflow that its state
// rules out before anything is written: approve-contracts, in the cases the
// app doesn't offer it (J9.7, J11). replaces is the run a rerun replaces,
// which runs.Rerun abandons, so it is no other run under way; "" for a new
// run.
func (a *app) refuseWorkflow(home string, spec runs.Spec, replaces string) error {
	if spec.Workflow != approveContracts {
		return nil
	}
	p, err := profile.Load(home, spec.Project)
	if err != nil {
		return profileError(err)
	}
	return a.refuseApproveContracts(home, p, spec.Params, replaces)
}

// startedRun is the result of run and rerun: the new run, and the warnings
// its prerequisites gave, which text output showed before it started.
type startedRun struct {
	runs.Info
	PrerequisiteWarnings []doctor.Result `json:"prerequisite_warnings,omitempty"`
}

func (a *app) started(info runs.Info) startedRun {
	return startedRun{Info: info, PrerequisiteWarnings: a.warnings}
}

// rerun starts a new run of the run in dir, pinned from its project's profile
// and the settings as they are now. Once the new run exists, the envelope
// names it, whether or not its launch succeeds.
func (a *app) rerun(home, dir string, launch runs.LaunchOptions) (runs.Info, error) {
	old, err := runs.ReadRun(dir)
	if err != nil {
		return runs.Info{}, err
	}
	spec, err := a.runSpec(home, old.Project)
	if missing := (*Error)(nil); errors.As(err, &missing) && missing.Kind == KindProfileNotFound && isSetup(old.Workflow) {
		// The setup run it re-runs stopped before its profile.init.
		spec, err = a.setupSpec(home, old.Worktree, old.Project)
	}
	if err != nil {
		return runs.Info{}, err
	}
	if isSetup(old.Workflow) && !profile.SameFolder(spec.Worktree, old.Worktree) {
		// Another checkout's profile took the id since: the new run would be
		// that project's, on its Home, in this run's checkout.
		return runs.Info{}, errf(KindInvalidInput, "the project id %q is now the profile of the checkout %s, not of this run's checkout %s: start %s again in %s with another id=<project id>", old.Project, spec.Worktree, old.Worktree, old.Workflow, old.Worktree)
	}
	spec.Workflow, spec.Params = old.Workflow, old.Params
	if err := a.refuseWorkflow(home, spec, old.ID); err != nil {
		return runs.Info{}, err
	}
	info, err := runs.Rerun(dir, spec, launch)
	if info.ID != "" {
		a.runID = info.ID
	}
	return info, err
}

// runSpec is what a new run of the project starts from: the profile with the
// given id, else the one of the current checkout, merged with the settings
// into the run's pins.
func (a *app) runSpec(home, id string) (runs.Spec, error) {
	var p *profile.Profile
	var err error
	if id != "" {
		p, err = profile.Load(home, id)
	} else {
		top, gitErr := profile.Toplevel(a.env.dir)
		if gitErr != nil {
			return runs.Spec{}, errf(KindInvalidInput, "the current folder is not in a git checkout: run prodcaptain run in the project's checkout")
		}
		p, err = profile.ForWorktree(home, top)
	}
	if err != nil {
		return runs.Spec{}, profileError(err)
	}
	return a.specFor(home, p.ID, p.Worktree, p)
}

// setupSpec is what a setup run starts from in a checkout no profile names
// yet (J8.2, J1b.2): the checkout at worktree, else the current one, as the
// project id, else profile.DefaultID's, and the settings alone as its pins.
// profile.init then writes the profile under that id, which no profile may
// hold yet.
func (a *app) setupSpec(home, worktree, id string) (runs.Spec, error) {
	if worktree == "" {
		top, err := profile.Toplevel(a.env.dir)
		if err != nil {
			return runs.Spec{}, errf(KindInvalidInput, "the current folder is not in a git checkout: run prodcaptain run in the project's checkout")
		}
		worktree = top
	}
	if id == "" {
		id = profile.DefaultID(worktree)
	}
	if !profile.ValidID(id) {
		return runs.Spec{}, errf(KindInvalidInput, "the project id %q is not 1 to 63 lower-case letters, digits and hyphens: give one with id=<project id>", id)
	}
	// An id another profile holds would file the run under that project,
	// whose Home would show it, and profile.init would refuse it anyway.
	switch other, err := profile.Load(home, id); {
	case err == nil:
		return runs.Spec{}, errf(KindInvalidInput, "the project id %q is the profile of the checkout %s: give this project another with id=<project id>", id, other.Worktree)
	case !errors.Is(err, fs.ErrNotExist):
		return runs.Spec{}, errf(KindInvalidInput, "the project id %q has a profile that can't be read (%v): give this project another with id=<project id>", id, err)
	}
	return a.specFor(home, id, worktree, nil)
}

// specFor is a new run's spec for the project id in worktree, its profile p's
// layer and document merged with the settings into the run's pins; p is nil
// for a project with no profile yet. The models check the start runs reads
// those same roles, and the Codex account the pins name first (#93).
func (a *app) specFor(home, id, worktree string, p *profile.Profile) (runs.Spec, error) {
	var layer profile.Layer
	var doc []byte
	if p != nil {
		layer, doc = p.Layer, p.Doc
	}
	allow, err := selection.AllowsAPIBilling(p)
	if err != nil {
		return runs.Spec{}, profileError(err)
	}
	settings, err := profile.LoadSettings(home)
	if err != nil {
		return runs.Spec{}, profileError(err)
	}
	resolved, err := profile.Resolve(profile.Layer{}, layer, settings)
	if err != nil {
		return runs.Spec{}, modelRefusal(err, id, layer, settings)
	}
	pins := profile.NewPins(resolved, doc)
	pins.CLIs = a.resolveCLIs()
	if pins.Accounts, err = a.accountPins(home, pins.CLIs); err != nil {
		return runs.Spec{}, profileError(err)
	}
	codex := accounts.Default(accounts.Codex)
	if first := pins.Accounts[accounts.Codex]; len(first) > 0 {
		codex = accounts.Account{Provider: accounts.Codex, N: first[0].N, Billing: first[0].Billing}
		if codex.N > 1 {
			codex.Dir = accounts.Folder(home, accounts.Codex, codex.N)
		}
	}
	roles := &doctor.RunRoles{Project: id, Layer: layer, Settings: settings, Codex: codex, AllowAPIBilling: allow}
	return runs.Spec{
		Home: home, Content: a.env.content, Project: id, Worktree: worktree,
		Pins: pins, Version: binaryVersion(), Commit: binaryCommit(),
		Prerequisites: a.prerequisites(home, roles),
	}, nil
}

// modelRefusal is the refusal of a run that Resolve refused: for a role whose
// model belongs to another provider (#93), it names where the role's CLI and
// model come from and the command that changes the model, in the layer it
// comes from. No run is created. ProdCaptain never changes either by itself
// (P9).
func modelRefusal(err error, id string, layer, settings profile.Layer) error {
	var me *profile.ModelError
	if !errors.As(err, &me) {
		return profileError(err)
	}
	_, sources, _ := profile.Explain(layer, settings)
	key := "roles." + me.Role + ".model"
	next := "prodcaptain config set " + key + " <model>"
	if sources[key] == profile.FromProject {
		next = "prodcaptain profile set --profile " + id + " " + key + " <model>"
	}
	return &Error{Kind: KindInvalidInput,
		Message: fmt.Sprintf("project %s: no run was started: roles.%s runs %s, as %s sets it, but its model %s, from %s, is a %s model; give the role a %s model, or an empty value for %s's default",
			id, me.Role, me.Runs, sourceWords[sources["roles."+me.Role+".cli"]], me.Model, sourceWords[sources[key]], me.Of, me.Runs, me.Runs),
		Next: next}
}

// accountPins are the accounts a run may use, by provider, in the
// registry's order (ADR-008): every account of a provider whose pinned CLI is
// qualified for several (P31), when the run launches that pinned version;
// else its account 1 alone, so a quota on it never switches.
func (a *app) accountPins(home string, clis map[string]profile.CLIPin) (map[string][]profile.AccountPin, error) {
	all, err := accounts.Load(home)
	if err != nil {
		return nil, err
	}
	out := map[string][]profile.AccountPin{}
	for _, provider := range accounts.Providers {
		qualified := a.multiAccount(provider) && clis[provider].Version == agentcli.Pins[provider].Version
		for _, acct := range accounts.Of(all, provider) {
			if acct.N == 1 || qualified {
				out[provider] = append(out[provider], profile.AccountPin{N: acct.N, Billing: acct.Billing})
			}
		}
	}
	return out, nil
}

// resolveCLIs finds the agent CLI of each provider the run may launch, in the
// pinned order (ADR-015), for its pins. A provider with none is left out: its
// launch then fails, and doctor names the fix.
func (a *app) resolveCLIs() map[string]profile.CLIPin {
	clis := map[string]profile.CLIPin{}
	for _, provider := range agentcli.Providers {
		r, err := agentcli.Resolve(context.Background(), provider, a.env.getenv)
		if err != nil {
			continue
		}
		clis[provider] = profile.CLIPin{Path: r.Path, Version: r.Version, Source: r.Source}
	}
	return clis
}

// prerequisites runs a workflow's prerequisites when a run of the project in
// worktree starts, from the registry doctor runs, and the checks every run
// start runs: the newer-release check (SEC-2) and the roles' models (#93).
// Each warning and problem is shown with its fix. A problem refuses the
// start, with the findings as the error's detail, and no run is created; a
// warning refuses nothing, and the run records those two checks' in its
// events.jsonl, such as a model that wasn't checked. The models check reads
// roles, the roles the run pins, never the profile and settings again.
func (a *app) prerequisites(home string, roles *doctor.RunRoles) func(string, string, []string) ([]runs.Warning, error) {
	return func(workflow, worktree string, ids []string) ([]runs.Warning, error) {
		for _, id := range []string{doctor.NewerReleaseCheck, doctor.ModelsCheck} {
			if !slices.Contains(ids, id) {
				ids = append(slices.Clone(ids), id)
			}
		}
		env := a.doctorEnv(home, worktree)
		env.Roles = roles
		rep, err := doctor.Default.Prerequisites(context.Background(), env, ids)
		if err != nil {
			return nil, errf(KindInvalidInput, "workflow %s: %v", workflow, err)
		}
		var recorded []runs.Warning
		for _, c := range rep.Checks {
			if c.Status == doctor.StatusWarning || c.Status == doctor.StatusProblem {
				a.checkResult(c)
			}
			if c.Status == doctor.StatusWarning {
				a.warnings = append(a.warnings, c)
			}
			if c.Status == doctor.StatusWarning && (c.ID == doctor.NewerReleaseCheck || c.ID == doctor.ModelsCheck) {
				for _, p := range c.Problems {
					recorded = append(recorded, runs.Warning{Check: c.ID, Message: p.Message, Fix: p.Fix})
				}
			}
		}
		if rep.Problems > 0 {
			return nil, &Error{Kind: KindSetupProblem, Detail: rep,
				Message: fmt.Sprintf("%s did not start: its prerequisites have %d problems; follow the fix under each, then start it again", workflow, rep.Problems)}
		}
		return recorded, nil
	}
}

// listedRun is a run as `prodcaptain runs` lists it: what the run shows, with
// its title, its display status, the sentence that says what it is doing and
// its next step, as Home's rows give them (rowOf).
type listedRun struct {
	runs.Info
	Title         string   `json:"title"`
	DisplayStatus string   `json:"display_status"`
	State         string   `json:"state"`
	NextStep      nextStep `json:"next_step"`
}

// runList runs `prodcaptain runs`.
func (a *app) runList(home string, statuses []string) (any, error) {
	all, err := runs.List(home)
	if err != nil {
		return nil, err
	}
	list := all
	if statuses != nil {
		list = []runs.Info{}
		for _, i := range all {
			if slices.Contains(statuses, i.Status) {
				list = append(list, i)
			}
		}
	}
	switch {
	case len(all) == 0:
		a.text("no runs yet")
	case len(list) == 0:
		a.text("no run is %s", strings.Join(statuses, " or "))
	}
	out := make([]listedRun, 0, len(list))
	for _, i := range list {
		a.text("%s  %-11s %s (%s)%s", i.ID, i.Status, i.Workflow, i.Project, atStep(i))
		f := a.facts(rowFacts(i), i)
		f.lead = leadOf(i, f.approve, all)
		row := rowOf(i, f)
		out = append(out, listedRun{Info: i, Title: row.Title, DisplayStatus: row.DisplayStatus, State: row.State, NextStep: row.NextStep})
	}
	return out, nil
}

// statusFilter reads runs' --status: statuses separated by commas, each one
// a run shows. No --status is nil, every run.
func statusFilter(value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	valid := runs.Statuses()
	var out []string
	for _, s := range strings.Split(value, ",") {
		s = strings.TrimSpace(s)
		if !slices.Contains(valid, s) {
			return nil, errf(KindInvalidInput, "runs --status takes %s, not %q", strings.Join(valid, ", "), s)
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// deletedRun is what delete answers: the run it deleted, as it was.
type deletedRun struct {
	RunID    string `json:"run_id"`
	Workflow string `json:"workflow"`
	Status   string `json:"status"`
	Dir      string `json:"dir"`
	Deleted  bool   `json:"deleted"`
}

// runView is what status shows: the run, its pins, its snapshot's manifest
// and, once it has one, its summary with the skill's output.
type runView struct {
	runs.Info
	Pins     profile.Pins      `json:"pins"`
	Snapshot map[string]string `json:"snapshot"`
	Summary  *review.Summary   `json:"summary,omitempty"`
	// Publication is what the run published on GitHub, and Approved the
	// contract documents it approved at its gate, from the files of its
	// folder (#190).
	Publication *publish.Result `json:"publication,omitempty"`
	Approved    []approvedDoc   `json:"approved,omitempty"`
	// Continued is what an approve-contracts run's contract.continue did for
	// the blocked run it named (J11.3).
	Continued *contract.Continued `json:"continued,omitempty"`
	// Milestone is a milestone run's issues, warnings and report (J3b).
	Milestone *milestoneOutput `json:"milestone,omitempty"`
	// Checks are the checks of the run's last certification, on CheckTree,
	// each with its result and its skipped tests (J3.5, #289).
	CheckTree string            `json:"check_tree,omitempty"`
	Checks    []checks.Recorded `json:"checks,omitempty"`
	// Criteria are the criteria the run couldn't confirm, each with its
	// outcome once recorded: listed after the merge too (J3.10, #289).
	Criteria []criteria.Criterion `json:"criteria,omitempty"`
	// SecretReview is the review of the secret-scan findings the run waits
	// on, or was set aside on (J3.11, #322).
	SecretReview *secretReviewView `json:"secret_review,omitempty"`
	// CriteriaCommands are the acceptance criteria the run found, before the
	// implementation, to need a command the implementer can't execute, or
	// why it couldn't check them (#68): a warning, shown while the run goes
	// on and after it. Absent in a run that didn't check them.
	CriteriaCommands *criteria.Commands `json:"criteria_commands,omitempty"`
}

// showCriteriaCommands adds to view, and prints as a warning, the criteria the
// run found before the implementation to need a command the implementer
// can't execute, and what kept it from checking them (#68). It prints
// nothing for a run that found none.
func (a *app) showCriteriaCommands(view *runView, dir string) error {
	c, ok, err := criteria.ReadCommands(dir)
	if err != nil || !ok {
		return err
	}
	view.CriteriaCommands = &c
	if n := len(c.Criteria); n > 0 {
		a.text("  warning: %s", c.Lines()[0])
		for _, u := range c.Criteria {
			a.text("    %s", u.Line())
		}
	}
	if c.Warning != "" {
		a.text("  warning: %s", c.Warning)
	}
	return nil
}

// showDelivered adds to view, and prints, what the run's delivery proved and
// didn't: the checks of its last certification, each with its skipped tests
// (J3.5), and the criteria it couldn't confirm, after the merge too, until
// each has its outcome (J3.10).
func (a *app) showDelivered(view *runView, runID, dir string) error {
	if view.CheckTree, view.Checks = checks.LastCertified(dir); len(view.Checks) > 0 {
		a.text("  checks on the tree %s:", view.CheckTree)
		for _, c := range view.Checks {
			a.text("    %s", c.Line())
		}
	}
	record, ok, err := runCriteria(dir, runID)
	if err != nil || !ok || len(record.Criteria) == 0 {
		return err
	}
	view.Criteria = record.Criteria
	if open := len(record.Open()); open > 0 {
		a.text("  %d criteria not confirmed: record each outcome with `prodcaptain criteria %s <n> %s|%s [--note=<text>]`", open, runID, criteria.Confirmed, criteria.NotMet)
	} else {
		a.text("  criteria the run couldn't confirm, each with its outcome:")
	}
	for _, x := range record.Criteria {
		a.text("    %s", x.Line())
	}
	return nil
}

func (a *app) showRun(info runs.Info, dir string) (runView, error) {
	pins, err := profile.ReadPins(dir)
	if err != nil {
		return runView{}, err
	}
	manifest, err := runs.ReadManifest(dir)
	if err != nil {
		return runView{}, err
	}
	a.report(info)
	a.text("  workflow %s, created %s by prodcaptain %s", info.WorkflowFile, info.CreatedAt.Local().Format(time.DateTime), info.Version)
	if info.Parent != "" {
		a.text("  re-run of %s", info.Parent)
	}
	if info.Within != "" {
		a.text("  within %s, which runs it", info.Within)
	}
	effective := pins.Effective()
	for _, role := range slices.Sorted(maps.Keys(effective.Roles)) {
		pin := effective.Roles[role]
		a.text("  %s: %s %s %s", role, pin.Provider, orDefault(pin.Model), orDefault(pin.Effort))
	}
	for _, c := range pins.Changes {
		a.text("  changed %s: %s -> %s (%s)", c.Key, c.From, c.To, c.At.Local().Format(time.DateTime))
	}
	a.text("  snapshot: %d files, listed in %s", len(manifest.Files), dir+"/snapshot/"+runs.ManifestFile)
	view := runView{Info: info, Pins: pins, Snapshot: manifest.Files}
	out := outputOf(info)
	view.Publication, view.Approved, view.Continued, view.Milestone = out.publication, out.approved, out.continued, out.milestone
	if home, err := a.home(); err == nil {
		withProject(view.Publication, home, info.Project)
	}
	contracts := a.runContracts(info)
	if contracts != nil && info.Status == runs.Completed {
		// The last onboarding screen's contract list, in the CLI (#182).
		if len(contracts.list) == 0 && !contracts.mapped {
			a.text("  contracts: none mapped")
		}
		for _, c := range contracts.list {
			state := c.State
			if c.Missing {
				state = "missing"
			}
			a.text("  contract %-12s %-12s %s (%s)", state, c.Role, c.Path, c.Project)
		}
	}
	if next := withContracts(runFacts{next: runNext(info)}, contracts).next; len(next) > 0 {
		for _, n := range next {
			switch {
			case n.Workflow == "" && n.URL != "":
				a.text("  next: %s, at %s. %s", n.Label, n.URL, n.Why)
			case n.Workflow == "":
				a.text("  next: %s. %s", n.Label, n.Why)
			case runs.Ships(a.env.content, n.Workflow):
				a.text("  next: %s, with `%s`. %s", n.Label, n.command(), n.Why)
			default:
				a.text("  next: %s, which this build of prodcaptain doesn't ship: no %s workflow. %s", n.Label, n.Workflow, n.Why)
			}
		}
	}
	if m := view.Milestone; m != nil && info.Status == runs.Completed {
		// What the run delivered, as its headline says it (#203).
		done := milestoneDone(info, m, nil)
		a.text("  %s. %s", done.Headline, done.Line)
	}
	if err := a.showCriteriaCommands(&view, dir); err != nil {
		return view, err
	}
	a.printOutput(view)
	if view.SecretReview = secretReviewOf(info); view.SecretReview != nil {
		a.showSecretReview(view.SecretReview)
	}
	if err := a.showDelivered(&view, info.ID, dir); err != nil {
		return view, err
	}
	summary, err := review.Read(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return view, nil
	}
	if err != nil {
		return runView{}, err
	}
	view.Summary = &summary
	if pr := summary.PR; pr != nil {
		merged := ""
		if prMerged(info) {
			merged = " (merged)"
		}
		a.text("  pull request: #%d %s%s", pr.Number, pr.URL, merged)
	}
	if h := summary.Handoff; h != nil {
		a.text("  output: %s", h.Summary)
		for _, c := range h.DBChanges {
			a.text("  database change: %s", c)
		}
		for _, o := range h.OperatorActions {
			a.text("  for you to do: %s", o)
		}
	}
	if ans := summary.Answer; ans != nil {
		var doc bytes.Buffer
		if json.Compact(&doc, ans.Document) != nil {
			doc.Reset()
			doc.Write(ans.Document)
		}
		a.text("  output: %s in the run folder: %s", ans.Path, doc.String())
	}
	return view, nil
}

func orDefault(s string) string {
	if s == "" {
		return "(the CLI's default)"
	}
	return s
}

// report prints a run's status and what it allows.
func (a *app) report(i runs.Info) {
	a.text("run %s: %s%s", i.ID, i.Status, atStep(i))
	if i.Park != nil {
		a.text("  parked: %s", i.Park.Reason)
		if next := a.parkNext(i); next != "" {
			a.text("  next: %s", next)
		}
	}
	if i.Reason != "" {
		a.text("  %s", i.Reason)
	}
	if i.Next != "" {
		a.text("  next: %s", i.Next)
	}
	if i.PID > 0 {
		a.text("  driver PID %d; its output is in %s", i.PID, i.Dir+"/"+runs.DriverLog)
	}
	if len(i.Actions) > 0 {
		a.text("  allowed: %s", strings.Join(i.Actions, ", "))
	}
}

// parkNext is the next action a parked run prints, as its main action in
// the app gives it (J11.2, J11.3). For a run blocked on contract documents:
// with none that still needs approval, Resume, in place of an approval that
// would now be refused; while another run already approves one of them,
// that run's gate, then a resume unless that run continues this one; else
// the approval for this run.
func (a *app) parkNext(i runs.Info) string {
	if parent, w := waitedOnBy(i); parent != "" {
		return w.childNext(parent)
	}
	next := i.Park.Next
	if len(approvable(i)) == 0 {
		return next
	}
	other := otherActions(i)
	pending := a.pendingApprovals(i)
	if len(pending) == 0 {
		return strings.Join(append(other, "resume it with `prodcaptain resume "+i.ID+"`, which checks its contracts again"), "; ")
	}
	var all []runs.Info
	if home, err := a.home(); err == nil {
		all, _ = runs.List(home)
	}
	lead := leadOf(i, pending, all)
	if lead == nil {
		return next
	}
	there := "approve them at the gate of run " + lead.ID + " (`prodcaptain status " + lead.ID + "`)"
	if continuesRun(i, lead) {
		there += ", which then continues this run"
	} else {
		there += ", then `prodcaptain resume " + i.ID + "`"
	}
	return strings.Join(append([]string{there}, withoutLead(other, lead)...), "; ")
}

func atStep(i runs.Info) string {
	if i.Step == "" {
		return ""
	}
	return " at " + i.Step
}

// runError gives a run package error its kind and the command that resolves
// it.
func runError(err error, id string) error {
	switch {
	case errors.Is(err, runs.ErrNotFound):
		return &Error{Kind: KindRunNotFound, Message: err.Error(), Next: "prodcaptain runs"}
	case errors.Is(err, runs.ErrRunning), errors.Is(err, runs.ErrActive), errors.Is(err, runs.ErrProcessesLeft):
		return &Error{Kind: KindRunActive, Message: err.Error(), Next: "prodcaptain stop " + id}
	case errors.Is(err, runs.ErrNotClosed):
		return &Error{Kind: KindRunActive, Message: err.Error(), Next: "prodcaptain abandon " + id}
	case errors.Is(err, runs.ErrClaimHeld):
		return &Error{Kind: KindRunActive, Message: err.Error(), Next: "wait for those processes to end, or end them, then prodcaptain delete " + id}
	case errors.Is(err, runs.ErrClosed):
		return &Error{Kind: KindRunClosed, Message: err.Error(), Next: "prodcaptain rerun " + id}
	case errors.Is(err, runs.ErrCompleted):
		return &Error{Kind: KindRunCompleted, Message: err.Error(), Next: "prodcaptain rerun " + id}
	case errors.Is(err, runs.ErrRecovered):
		// Its incomplete step can't go on safely (J5.3, J5.10).
		return &Error{Kind: KindInvalidInput, Message: err.Error() + "; a re-run reuses the issue's branch, its commits and its pull request", Next: "prodcaptain rerun " + id}
	case errors.Is(err, runs.ErrInvalidChange):
		return &Error{Kind: KindInvalidInput, Message: err.Error(), Next: "prodcaptain status " + id}
	case errors.Is(err, runs.ErrSnapshotUnsupported):
		// The other way out is the version that started the run, which the
		// message names (J5.3).
		return &Error{Kind: KindInvalidInput, Message: err.Error(), Next: "prodcaptain abandon " + id}
	case errors.Is(err, runs.ErrAttach):
		return &Error{Kind: KindInvalidInput, Message: err.Error() + ": it runs in a terminal", Next: "prodcaptain resume " + id + " --attach"}
	case errors.Is(err, runs.ErrNoTerminal):
		return &Error{Kind: KindInvalidInput, Message: err.Error(), Next: "prodcaptain resume " + id + " --attach"}
	case errors.Is(err, runs.ErrStepNotRun):
		return &Error{Kind: KindInvalidInput, Message: err.Error(), Next: "prodcaptain resume " + id + " --attach"}
	case errors.Is(err, runs.ErrNotAtTerminal), errors.Is(err, runs.ErrStepPassed):
		return &Error{Kind: KindInvalidInput, Message: err.Error(), Next: "prodcaptain resume " + id}
	case errors.Is(err, fs.ErrNotExist):
		return &Error{Kind: KindRunNotFound, Message: err.Error(), Next: "prodcaptain runs"}
	default:
		return err
	}
}

// internalDrive runs `prodcaptain internal drive <run-dir> <state>`, the detached
// driver that run, resume and rerun start, with the stamp of the run's state
// the command saw. A shutdown signal stops the run.
func (a *app) internalDrive(args []string) (any, error) {
	if len(args) != 2 {
		return nil, errf(KindInvalidInput, "usage: prodcaptain internal drive <run-dir> <state>")
	}
	ctx, stop := engine.ShutdownSignalContext()
	defer stop()
	if err := runs.Drive(ctx, a.path(args[0]), args[1], a.out); err != nil {
		return nil, runError(err, "")
	}
	return map[string]string{}, nil
}

// binaryCommit is the commit the binary was built from, when the go command
// stamped it.
func binaryCommit() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}

// AskEnv is the variable the extension sets on every command it runs
// (ADR-006), to AskInBox: a run it starts or resumes asks in its box.
const (
	AskEnv   = "PRODCAPTAIN_ASK"
	AskInBox = "box"
)

// asking is where the interactive steps of a run this command starts or
// resumes ask (ADR-019): in the box when the extension runs it, and in a
// terminal when a person runs it at the command line, as before (ADR-009).
func (a *app) asking() string {
	if a.env.getenv(AskEnv) == AskInBox {
		return runs.InBox
	}
	return runs.InTerminal
}
