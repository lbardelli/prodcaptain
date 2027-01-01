package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	engexec "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

const setupUsage = "usage: prodcaptain setup [--review] [--profile=<id>] [--json], prodcaptain setup --diagnose [--for=<run>] [--json], " +
	"prodcaptain setup --fix [--for=<run>] [--json], prodcaptain setup --stop [--json], " +
	"prodcaptain setup --confirm=<check> [--optional] [--json], prodcaptain setup --allow=<permission>|--deny=<permission> [--profile=<id>] [--json], " +
	"prodcaptain setup --allow=<permission> --fix [--for=<run>] [--json], or prodcaptain setup --undo=<repair> [--json]; " +
	"a permission is downloads, runtime, hosted_ci or <ios|android>.<simulator|device|hosted_ci|person>"

// stopWait is how long `setup --stop` waits for the stopped work to end.
var stopWait = struct{ poll, timeout time.Duration }{100 * time.Millisecond, 10 * time.Second}

// setupButton is one of the setup view's buttons (#350; J1.7): Diagnose,
// Fix, and Stop while one of them works. A button that isn't available says
// when it will be.
type setupButton struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Argv      []string `json:"argv"`
	Available bool     `json:"available"`
	When      string   `json:"when,omitempty"`
}

// setupAnswer is one answer button of an outstanding requirement's
// question: the command it runs, with its params.
type setupAnswer struct {
	ID        string            `json:"id"`
	Label     string            `json:"label"`
	Argv      []string          `json:"argv"`
	Params    map[string]string `json:"params,omitempty"`
	Available bool              `json:"available"`
	When      string            `json:"when,omitempty"`
}

// requirementView is an outstanding requirement as the review shows it: its
// question, the deliveries waiting for it, and its answer buttons.
type requirementView struct {
	checks.Requirement
	Answers []setupAnswer `json:"answers"`
}

// permissionView is one permission, in plain words.
type permissionView struct {
	ID      string `json:"id"`
	Allowed bool   `json:"allowed"`
	Text    string `json:"text"`
}

// setupReview is `prodcaptain setup --review` and what the other forms
// report after they change something (J1.7): what the operator allowed, what
// ProdCaptain worked out and from where, what it repaired and in which run,
// and what is missing with the deliveries waiting for it, beside the last
// known results of the checks. It runs no check.
type setupReview struct {
	Project     string               `json:"project"`
	Permissions []permissionView     `json:"permissions"`
	WorkedOut   []checks.Worked      `json:"worked_out"`
	Repairs     []checks.SavedRepair `json:"repairs"`
	// Missing are the outstanding requirements, each with the deliveries
	// waiting for it and its answer buttons.
	Missing   []requirementView `json:"missing"`
	Proposals []checks.Proposal `json:"proposals"`
	Diagnosis *checks.Diagnosis `json:"diagnosis"`
	// Working is the diagnosis or fix at work for the project, with the
	// check it is on, or null (#350).
	Working *checks.Work `json:"working"`
	// RunInProgress is the run in progress in the project, which a fix
	// waits for, or "".
	RunInProgress string `json:"run_in_progress,omitempty"`
	// Buttons are the view's Diagnose and Fix, and Stop while one works.
	Buttons []setupButton `json:"buttons"`
	// Changed says what this command did, when it changed something.
	Changed string `json:"changed,omitempty"`
	// Fix is what `--fix` did, and Continued the deliveries it resumed.
	Fix       *checks.FixReport `json:"fix,omitempty"`
	Continued []string          `json:"continued,omitempty"`
}

// setupCommand runs `prodcaptain setup`. It is the operator's: no agent step
// is told of it or granted it (J1.7).
func (a *app) setupCommand(args []string) (any, error) {
	var form, value string
	var optional, fix bool
	var forRun, profileID string
	set := func(name, v string) error {
		if form != "" && form != name {
			return errf(KindInvalidInput, "%s", setupUsage)
		}
		form, value = name, v
		return nil
	}
	for _, s := range args {
		var err error
		switch {
		case s == "--json":
		case s == "--fix":
			// Alone, or after an answer: --allow=downloads --fix (#350).
			fix = true
		case s == "--review", s == "--diagnose", s == "--stop":
			err = set(strings.TrimPrefix(s, "--"), "")
		case s == "--optional":
			optional = true
		case strings.HasPrefix(s, "--for="):
			forRun = strings.TrimPrefix(s, "--for=")
		case strings.HasPrefix(s, "--profile="):
			// Another project's permission, as Settings' Local CI setup
			// allows hosted_ci for each project it lists (#81).
			// An empty ID names no profile: it never falls back to the open one.
			if profileID = strings.TrimPrefix(s, "--profile="); profileID == "" {
				return nil, errf(KindInvalidInput, "--profile= names no profile: give its id, as in --profile=<id>\n%s", setupUsage)
			}
		case strings.HasPrefix(s, "--confirm="):
			err = set("confirm", strings.TrimPrefix(s, "--confirm="))
		case strings.HasPrefix(s, "--allow="):
			err = set("allow", strings.TrimPrefix(s, "--allow="))
		case strings.HasPrefix(s, "--deny="):
			err = set("deny", strings.TrimPrefix(s, "--deny="))
		case strings.HasPrefix(s, "--undo="):
			err = set("undo", strings.TrimPrefix(s, "--undo="))
		default:
			return nil, errf(KindInvalidInput, "%s", setupUsage)
		}
		if err != nil {
			return nil, err
		}
	}
	// thenFix: an answer, then the fix that continues what waited for it.
	thenFix := false
	switch {
	case fix && form == "":
		form = "fix"
	case fix && form == "allow":
		thenFix = true
	case fix:
		return nil, errf(KindInvalidInput, "%s", setupUsage)
	case form == "":
		form = "review"
	}
	if forRun != "" && form != "diagnose" && form != "fix" && !thenFix {
		return nil, errf(KindInvalidInput, "--for=<run> goes with --diagnose or --fix: %s", setupUsage)
	}
	if profileID != "" && (thenFix || (form != "allow" && form != "deny" && form != "review")) {
		return nil, errf(KindInvalidInput, "--profile=<id> goes with --allow, --deny or --review, without --fix: %s", setupUsage)
	}
	if optional && form != "confirm" {
		return nil, errf(KindInvalidInput, "--optional goes with --confirm: %s", setupUsage)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	var p *profile.Profile
	runDir, worktree := "", ""
	if forRun != "" {
		if runDir, err = a.runDir(forRun); err != nil {
			return nil, err
		}
		run, err := runs.ReadRun(runDir)
		if err != nil {
			return nil, runError(err, "")
		}
		if p, err = profile.Load(home, run.Project); err != nil {
			return nil, profileError(err)
		}
		worktree = run.Worktree
	} else if profileID != "" {
		if p, err = profile.Load(home, profileID); err != nil {
			return nil, profileError(err)
		}
		worktree = p.Worktree
	} else {
		top, err := profile.Toplevel(a.env.dir)
		if err != nil {
			return nil, errf(KindInvalidInput, "the current folder is not in a git checkout: open a project's folder")
		}
		if p, err = profile.ForWorktree(home, top); err != nil {
			return nil, profileError(err)
		}
		worktree = top
	}
	changed := ""
	switch form {
	case "fix":
		return a.workingFix(home, p, worktree, forRun, runDir, "")
	case "diagnose":
		ctx, stop := engexec.ShutdownSignalContext()
		defer stop()
		w, err := startWork(home, p.ID, checks.FormDiagnose, forRun)
		if err != nil {
			return nil, err
		}
		defer w.Done()
		d, err := (checks.Runner{Getenv: a.env.getenv}).Diagnose(ctx, checks.DiagnoseOptions{
			Home: home, Profile: p, Worktree: worktree, For: forRun, RunDir: runDir, Progress: w.Progress})
		w.Done()
		if err != nil && ctx.Err() != nil {
			return a.stopped(home, p, worktree, checks.FormDiagnose)
		}
		if err != nil {
			return nil, err
		}
		a.diagnosisText(d)
		return a.reviewOf(home, p, worktree, &d, "")
	case "stop":
		return a.stopCommand(home, p, worktree)
	case "allow", "deny":
		if !slices.Contains(profile.PermissionIDs(), value) {
			return nil, errf(KindInvalidInput, "the permissions are: %s", strings.Join(profile.PermissionIDs(), ", "))
		}
		if err := profile.SetPermission(home, p, value, form == "allow"); err != nil {
			return nil, profileError(err)
		}
		if form == "deny" {
			// A permission no longer allowed isn't tried: its failed trial is
			// no longer outstanding (J1.7).
			if err := checks.DropTrial(home, p.ID, value); err != nil {
				return nil, err
			}
		}
		changed = value + " " + map[string]string{"allow": "allowed", "deny": "no longer allowed"}[form]
		if thenFix {
			a.text("%s", changed)
			return a.workingFix(home, p, worktree, forRun, runDir, changed)
		}
	case "undo":
		had, err := checks.UndoRepair(home, p.ID, value)
		if err != nil {
			return nil, err
		}
		if !had {
			return nil, errf(KindInvalidInput, "the project has no saved repair %q: `prodcaptain setup --review` lists them", value)
		}
		changed = "repair " + value + " undone: the next run works it out again"
	case "confirm":
		// A command change a run proposed for a check the profile has: only
		// this confirmation changes the check (#356).
		switch cp, err := checks.ConfirmProposal(home, p, value); {
		case err == nil:
			changed = fmt.Sprintf("check %s now runs `%s`", cp.Check, cp.Command)
			a.text("%s", changed)
			return a.reviewOf(home, p, worktree, nil, changed)
		case errors.Is(err, profile.ErrCheckChanged):
			return nil, errf(KindInvalidInput, "check %s changed since the run proposed a new command for it, so the proposal is dropped: `prodcaptain setup --fix` or a run proposes it again if it still applies", value)
		case !errors.Is(err, checks.ErrNoCommandProposal):
			return nil, profileError(err)
		}
		prop, err := checks.ProposalByID(home, p.ID, value)
		if err != nil {
			return nil, errf(KindInvalidInput, "%v", err)
		}
		c := profile.Check{ID: prop.ID, Command: prop.Command, Required: !optional, TimeoutS: profile.DefaultTimeoutS, Network: prop.Network,
			Setup: prop.Setup, Devices: prop.Devices, Runner: prop.Runner, Services: prop.Services, Seed: prop.Seed}
		added, err := profile.AddChecks(home, p, []profile.Check{c})
		if err != nil {
			return nil, profileError(err)
		}
		changed = fmt.Sprintf("check %s saved in the profile", prop.ID)
		if len(added) == 0 {
			changed = fmt.Sprintf("check %s is already in the profile", prop.ID)
		}
	}
	if changed != "" {
		a.text("%s", changed)
	}
	return a.reviewOf(home, p, worktree, nil, changed)
}

// startWork records the diagnosis or fix this process starts, or refuses
// while another works for the project (#350).
func startWork(home, project, form, forRun string) (*checks.Worker, error) {
	w, err := checks.StartWork(home, project, form, forRun)
	if errors.Is(err, checks.ErrWorking) {
		return nil, errf(KindRunActive, "%v: wait until it ends, or stop it with `prodcaptain setup --stop`", err)
	}
	return w, err
}

// workingFix is `setup --fix`, recorded as the work at hand so the view
// shows which check it is on and Stop can stop it. changed is the answer
// given just before, when there is one.
func (a *app) workingFix(home string, p *profile.Profile, worktree, forRun, runDir, changed string) (any, error) {
	ctx, stop := engexec.ShutdownSignalContext()
	defer stop()
	w, err := startWork(home, p.ID, checks.FormFix, forRun)
	if err != nil {
		return nil, err
	}
	defer w.Done()
	r, err := a.fixCommand(ctx, w, home, p, worktree, forRun, runDir)
	w.Done()
	if err != nil && ctx.Err() != nil {
		return a.stopped(home, p, worktree, checks.FormFix)
	}
	if err != nil {
		return nil, err
	}
	sr := r.(setupReview)
	if changed != "" {
		sr.Changed = changed
	}
	return sr, nil
}

// formWords name a form at work.
var formWords = map[string]string{checks.FormDiagnose: "diagnosis", checks.FormFix: "fix"}

// stopped is the review after `setup --stop` stopped this process's work:
// the last known results stay as they were.
func (a *app) stopped(home string, p *profile.Profile, worktree, form string) (any, error) {
	changed := fmt.Sprintf("the %s was stopped before it finished: the last known results stay as they were", formWords[form])
	a.text("%s", changed)
	return a.reviewOf(home, p, worktree, nil, changed)
}

// stopCommand is `setup --stop` (#350): it stops the diagnosis or fix at
// work for the project, waits a moment for it to end, and answers with the
// review.
func (a *app) stopCommand(home string, p *profile.Profile, worktree string) (any, error) {
	w, err := checks.StopWork(home, p.ID)
	if err != nil {
		return nil, err
	}
	changed := "nothing to stop: no diagnosis or fix is at work for this project"
	if w != nil {
		changed = fmt.Sprintf("the %s was stopped: the last known results stay as they were", formWords[w.Form])
		for deadline := time.Now().Add(stopWait.timeout); ; {
			if still, err := checks.ReadWork(home, p.ID); err != nil || still == nil {
				break
			}
			if time.Now().After(deadline) {
				changed = fmt.Sprintf("the %s was asked to stop: it ends once its current command does", formWords[w.Form])
				break
			}
			time.Sleep(stopWait.poll)
		}
	}
	a.text("%s", changed)
	return a.reviewOf(home, p, worktree, nil, changed)
}

// buttonsOf are the setup view's buttons, each available or saying when it
// will be: none starts while a diagnosis or fix works, which Stop stops;
// a fix also waits while a run is in progress in the project.
func buttonsOf(working *checks.Work, run string) []setupButton {
	diagnose := setupButton{ID: "diagnose", Label: "Diagnose", Argv: []string{"setup", "--diagnose"}, Available: true}
	fix := setupButton{ID: "fix", Label: "Fix", Argv: []string{"setup", "--fix"}, Available: true}
	if working != nil {
		when := fmt.Sprintf("When the %s at work ends, or once you stop it.", formWords[working.Form])
		diagnose.Available, diagnose.When = false, when
		fix.Available, fix.When = false, when
		return []setupButton{diagnose, fix, {ID: "stop", Label: "Stop", Argv: []string{"setup", "--stop"}, Available: true}}
	}
	if run != "" {
		fix.Available, fix.When = false, fmt.Sprintf("When run %s finishes: a fix waits while a run is in progress in the project.", run)
	}
	return []setupButton{diagnose, fix}
}

// answersOf are a requirement's answer buttons. Each ends with the fix that
// continues the deliveries waiting for it: of its one delivery's own files
// when it has one, else of the project's code. Allow <permission> answers
// yes to a requirement that asks for a permission the project doesn't give,
// such as downloads or runtime; Check again says the operator provided what
// it asks for. They are available when Fix is.
func answersOf(q checks.Requirement, perm profile.Permissions, fix setupButton) []setupAnswer {
	var params map[string]string
	// A run that needs hosted CI waits after its checks, with no files of its
	// own to fix: the project's fix continues it.
	if len(q.Deliveries) == 1 && q.Check != checks.HostedCICheck {
		params = map[string]string{"for": q.Deliveries[0].Run}
	}
	again := setupAnswer{ID: "check_again", Label: "Done: check again", Argv: []string{"setup", "--fix"}, Params: params, Available: fix.Available, When: fix.When}
	if id := checks.AllowAsked(q.Text); id != "" && !perm.Allows(id) {
		allow := setupAnswer{ID: "allow_" + id, Label: "Allow " + id, Argv: []string{"setup", "--allow=" + id, "--fix"}, Params: params, Available: fix.Available, When: fix.When}
		again.Label = "Check again"
		return []setupAnswer{allow, again}
	}
	return []setupAnswer{again}
}

// reviewOf builds the review, and prints it. fresh is the diagnosis just
// made, when there is one; else the last known one shows.
func (a *app) reviewOf(home string, p *profile.Profile, worktree string, fresh *checks.Diagnosis, changed string) (any, error) {
	perm, err := p.Permissions()
	if err != nil {
		return nil, profileError(err)
	}
	r := setupReview{Project: p.ID, Changed: changed}
	// Every permission, allowed or not (J1.8): downloads first.
	for _, id := range profile.PermissionIDs() {
		v := permissionView{ID: id, Allowed: perm.Allows(id), Text: profile.PermissionText(id)}
		if id == profile.PermDownloads && !v.Allowed {
			v.Text = "ProdCaptain downloads nothing for this project until you allow it."
		}
		r.Permissions = append(r.Permissions, v)
	}
	if r.WorkedOut, err = checks.WorkedOut(worktree); err != nil {
		return nil, err
	}
	// Every list is a list, never null: the setup view reads each (#350).
	if r.Repairs = checks.ReadRepairs(home, p.ID); r.Repairs == nil {
		r.Repairs = []checks.SavedRepair{}
	}
	if r.Working, err = checks.ReadWork(home, p.ID); err != nil {
		return nil, err
	}
	// A worktree that can't be read for its claim has no run in progress to
	// wait for: the fix itself says so if it can't start.
	r.RunInProgress, _ = checks.RunInProgress(home, worktree)
	r.Buttons = buttonsOf(r.Working, r.RunInProgress)
	missing, err := checks.ReadRequirements(home, p.ID)
	if err != nil {
		return nil, err
	}
	r.Missing = []requirementView{}
	for _, q := range missing {
		if q.Deliveries == nil {
			q.Deliveries = []checks.Delivery{}
		}
		r.Missing = append(r.Missing, requirementView{Requirement: q, Answers: answersOf(q, perm, r.Buttons[1])})
	}
	if r.Proposals, err = checks.ReadProposals(home, p.ID); err != nil {
		return nil, err
	}
	if r.Proposals == nil {
		r.Proposals = []checks.Proposal{}
	}
	r.Diagnosis = fresh
	if fresh == nil {
		if r.Diagnosis, err = checks.ReadDiagnosis(home, p.ID); err != nil {
			return nil, err
		}
	}
	// What no check covers is worked out against the profile as it is now, so
	// a check the operator confirmed is no longer listed.
	if r.Diagnosis != nil {
		if cur, err := profile.Load(home, p.ID); err == nil {
			if have, err := cur.Checks(); err == nil {
				d := *r.Diagnosis
				d.Uncovered = checks.Uncovered(worktree, have, tasksOfProfile(cur))
				r.Diagnosis = &d
			}
		}
	}
	if r.Diagnosis != nil && (r.Diagnosis.Checks == nil || r.Diagnosis.Uncovered == nil) {
		d := *r.Diagnosis
		if d.Checks == nil {
			d.Checks = []checks.CheckDiagnosis{}
		}
		if d.Uncovered == nil {
			d.Uncovered = []checks.ProposedCheck{}
		}
		r.Diagnosis = &d
	}
	if fresh == nil {
		a.reviewText(r)
	}
	return r, nil
}

// tasksOfProfile are the profile's tasks, none when it can't be read.
func tasksOfProfile(p *profile.Profile) []profile.Task {
	tasks, err := p.Tasks()
	if err != nil {
		return nil
	}
	return tasks
}

// stateWords say each state in plain words.
var stateWords = map[string]string{
	checks.StateReady:      "ready",
	checks.StateRepairable: "repairable by ProdCaptain",
	checks.StateOperator:   "needs you",
	checks.StateCode:       "failing because of the project's code",
}

func (a *app) diagnosisText(d checks.Diagnosis) {
	if d.For != "" {
		a.text("Diagnosed the files of run %s, on a separate copy.", d.For)
	} else {
		a.text("Diagnosed the code as it is, on a separate copy; your uncommitted work wasn't touched.")
	}
	if len(d.Checks) == 0 {
		a.text("The profile has no check to diagnose.")
	}
	for _, c := range d.Checks {
		a.text("  %s (%s): %s: %s", c.ID, requiredWord(c.Required), stateWords[c.State], c.Reason)
		if c.Next != "" {
			a.text("      next: %s", c.Next)
		}
	}
	a.uncoveredText(d.Uncovered)
}

func requiredWord(r bool) string {
	if r {
		return "required"
	}
	return "optional"
}

func (a *app) uncoveredText(list []checks.ProposedCheck) {
	if len(list) == 0 {
		a.text("Every test command the project's CI, scripts and docs name is covered by a check.")
		return
	}
	a.text("No check covers:")
	for _, u := range list {
		a.text("  %s: `%s` (found in %s)", u.ID, u.Command, u.Source)
		a.text("      %s", u.Why)
		a.text("      runner: %s; services: %s; setup tasks: %s; seed data: %s; devices: %s; network: %s",
			u.Runner, orNone(u.Services), orNone(u.Setup), orNone(u.Seed), orNone(u.Devices), map[bool]string{true: "yes", false: "no"}[u.Network])
		a.text("      to add it as a check: prodcaptain setup --confirm=%s", u.ID)
	}
}

// forFlag is an answer's --for, as the terminal takes it.
func forFlag(params map[string]string) string {
	if run := params["for"]; run != "" {
		return " --for=" + run
	}
	return ""
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

func (a *app) reviewText(r setupReview) {
	a.text("Setup of %s", r.Project)
	if w := r.Working; w != nil {
		switch {
		case w.WaitingFor != "":
			a.text("Now: the %s waits for run %s to finish (stop it: prodcaptain setup --stop)", formWords[w.Form], w.WaitingFor)
		case w.Check != "":
			a.text("Now: the %s is on check %s, %d of %d (stop it: prodcaptain setup --stop)", formWords[w.Form], w.Check, w.N, w.Of)
		default:
			a.text("Now: the %s is starting (stop it: prodcaptain setup --stop)", formWords[w.Form])
		}
	}
	a.text("\nWhat you allowed:")
	for _, p := range r.Permissions {
		word := "not allowed"
		change := "prodcaptain setup --allow=" + p.ID
		if p.Allowed {
			word, change = "allowed", "prodcaptain setup --deny="+p.ID
		}
		a.text("  %s: %s. %s (change it: %s)", p.ID, word, p.Text, change)
	}
	a.text("\nWhat ProdCaptain worked out, and from where:")
	if len(r.WorkedOut) == 0 {
		a.text("  nothing the checks need beyond the code")
	}
	for _, w := range r.WorkedOut {
		a.text("  %s (from %s)", w.Text, w.Source)
	}
	a.text("\nWhat ProdCaptain repaired:")
	if len(r.Repairs) == 0 {
		a.text("  nothing")
	}
	for _, rep := range r.Repairs {
		a.text("  %s: %s, in run %s on %s (undo it: prodcaptain setup --undo=%s)", rep.ID, rep.Text, rep.Run, rep.At.Format(time.DateOnly), rep.ID)
	}
	a.text("\nWhat is missing:")
	if len(r.Missing) == 0 {
		a.text("  nothing")
	}
	for _, m := range r.Missing {
		a.text("  %s", m.Text)
		for _, d := range m.Deliveries {
			who := "run " + d.Run
			if d.Issue != "" {
				who += " (issue " + d.Issue + ")"
			}
			a.text("      waiting: %s since %s", who, d.Since.Format(time.DateOnly))
		}
		for _, ans := range m.Answers {
			a.text("      %s: prodcaptain %s%s", ans.Label, strings.Join(ans.Argv, " "), forFlag(ans.Params))
		}
	}
	if len(r.Proposals) > 0 {
		a.text("\nChanges to a check's command that would repair it (ProdCaptain makes one only when you confirm it):")
		for _, p := range r.Proposals {
			a.text("  %s: %s", p.Check, p.Text)
			if p.Command != "" {
				a.text("      now: %s", p.From)
				a.text("      new: %s", p.Command)
				a.text("      to confirm it: prodcaptain setup --confirm=%s", p.Check)
			}
		}
	}
	a.text("\nLast known results of the checks (no check ran now):")
	switch {
	case r.Diagnosis == nil:
		a.text("  none yet: run prodcaptain setup --diagnose")
	default:
		a.text("  diagnosed %s", r.Diagnosis.At.Local().Format(time.DateTime))
		for _, c := range r.Diagnosis.Checks {
			a.text("  %s (%s): %s: %s", c.ID, requiredWord(c.Required), stateWords[c.State], c.Reason)
		}
		a.uncoveredText(r.Diagnosis.Uncovered)
	}
}
