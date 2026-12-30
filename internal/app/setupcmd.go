package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

const setupUsage = "usage: prodcaptain setup [--review] [--json], prodcaptain setup --diagnose [--for=<run>] [--json], " +
	"prodcaptain setup --fix [--for=<run>] [--json], " +
	"prodcaptain setup --confirm=<check> [--optional] [--json], prodcaptain setup --allow=downloads|--deny=downloads [--json], " +
	"or prodcaptain setup --undo=<repair> [--json]"

// permissionIDs are the permissions the operator can change here.
var permissionIDs = []string{"downloads"}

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
	// waiting for it.
	Missing   []checks.Requirement `json:"missing"`
	Proposals []checks.Proposal    `json:"proposals"`
	Diagnosis *checks.Diagnosis    `json:"diagnosis"`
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
	var optional bool
	var forRun string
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
		case s == "--review", s == "--diagnose", s == "--fix":
			err = set(strings.TrimPrefix(s, "--"), "")
		case s == "--optional":
			optional = true
		case strings.HasPrefix(s, "--for="):
			forRun = strings.TrimPrefix(s, "--for=")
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
	if form == "" {
		form = "review"
	}
	if forRun != "" && form != "diagnose" && form != "fix" {
		return nil, errf(KindInvalidInput, "--for=<run> goes with --diagnose or --fix: %s", setupUsage)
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
		return a.fixCommand(home, p, worktree, forRun, runDir)
	case "diagnose":
		d, err := (checks.Runner{Getenv: a.env.getenv}).Diagnose(context.Background(), checks.DiagnoseOptions{
			Home: home, Profile: p, Worktree: worktree, For: forRun, RunDir: runDir})
		if err != nil {
			return nil, err
		}
		a.diagnosisText(d)
		return a.reviewOf(home, p, worktree, &d, "")
	case "allow", "deny":
		if value != "downloads" {
			return nil, errf(KindInvalidInput, "the permissions are: %s", strings.Join(permissionIDs, ", "))
		}
		if err := profile.SetDownloads(home, p, form == "allow"); err != nil {
			return nil, profileError(err)
		}
		changed = "downloads " + map[string]string{"allow": "allowed", "deny": "no longer allowed"}[form]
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

// reviewOf builds the review, and prints it. fresh is the diagnosis just
// made, when there is one; else the last known one shows.
func (a *app) reviewOf(home string, p *profile.Profile, worktree string, fresh *checks.Diagnosis, changed string) (any, error) {
	perm, err := p.Permissions()
	if err != nil {
		return nil, profileError(err)
	}
	r := setupReview{Project: p.ID, Changed: changed}
	r.Permissions = []permissionView{{ID: "downloads", Allowed: perm.Downloads,
		Text: map[bool]string{true: "ProdCaptain may download tools, packages and dependencies into its own folders for this project.",
			false: "ProdCaptain downloads nothing for this project until you allow it."}[perm.Downloads]}}
	if r.WorkedOut, err = checks.WorkedOut(worktree); err != nil {
		return nil, err
	}
	r.Repairs = checks.ReadRepairs(home, p.ID)
	if r.Missing, err = checks.ReadRequirements(home, p.ID); err != nil {
		return nil, err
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

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

func (a *app) reviewText(r setupReview) {
	a.text("Setup of %s", r.Project)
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
