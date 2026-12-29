package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/runs"
)

// Reviewing a run's secret-scan findings (J3.11, #322): checks.run parks the
// run on each hit of the scan, and the operator decides each finding here or
// on the Run screen's red panel, Positive threat or False positive. A
// decision clears nothing: only a scan that no longer finds the line does,
// which Rescan and resume runs, with the allow list of origin's base branch.

// The labels of the review's two decisions and its resume.
const (
	labelThreat        = "Positive threat"
	labelFalsePositive = "False positive"
	labelRescan        = "Rescan and resume"
	reviewTitle        = "Review secret-scan findings"
)

// secretReviewView is the review of the secret-scan findings a run waits on,
// or was set aside on, as a milestone run's child is: each finding by its
// place, never its value, with its decision and the actions that decide it.
type secretReviewView struct {
	Title string `json:"title"`
	Line  string `json:"line"`
	// Tree is the candidate tree the last scan found them on, and Base the
	// base branch whose allow list counts.
	Tree     string              `json:"tree"`
	Base     string              `json:"base,omitempty"`
	Findings []secretFindingView `json:"findings"`
	Footer   string              `json:"footer"`
}

// secretFindingView is one finding of a review. Open is "file" when the
// worktree holds its line as scanned, and File is that file; "tree" when only
// the scanned tree does, which OpenNote explains. Actions decide it: threat
// and false_positive, each as its command.
type secretFindingView struct {
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Place    string   `json:"place"`
	Decision string   `json:"decision,omitempty"`
	State    string   `json:"state"`
	Status   string   `json:"status"`
	Open     string   `json:"open"`
	File     string   `json:"file,omitempty"`
	OpenNote string   `json:"open_note,omitempty"`
	Actions  []action `json:"actions"`
}

// The ids of a finding's actions.
const (
	actionThreat        = "threat"
	actionFalsePositive = "false_positive"
)

// secretReviewOf is the review of the run's findings: for a run parked on
// them, or one that ended on them, as a milestone run's child set aside on
// them is; nil for any other run.
func secretReviewOf(info runs.Info) *secretReviewView {
	review, found, err := secretscan.ReadReview(info.Dir)
	if err != nil {
		return nil
	}
	parked := false
	var park secretscan.Park
	switch info.Status {
	case string(model.ParkBlocked):
		if info.Park == nil {
			return nil
		}
		p, ok := checks.SecretsPark(info.Dir, info.Park.Data)
		if !ok {
			return nil
		}
		park, parked = p, true
	case runs.Abandoned, runs.Failed:
		if !found || len(review.Findings) == 0 {
			return nil
		}
		park = review.Park()
	default:
		return nil
	}
	base := checks.BaseBranch(info.Dir)
	where := "the base branch"
	if base != "" {
		where = "origin/" + base
	}
	v := &secretReviewView{Title: reviewTitle, Tree: park.Tree, Base: base, Findings: []secretFindingView{},
		Footer: "Only each finding's path and line show here, never what it matched. No agent, and no entry " + where + " doesn't hold, clears a finding: commit and push stay refused until a scan passes on the exact tree."}
	n := plural(len(park.Findings), "possible secret", "possible secrets")
	if parked {
		v.Line = "The secret scan found " + n + " on the run's candidate tree, and the run stopped before any other check or repair. " +
			"Decide each one: " + labelThreat + ", then remove it, and replace it at its provider if it was ever committed; or " + labelFalsePositive +
			", which adds its entry to " + secretscan.AllowFile + ": it counts once " + where + " holds it. Then " + labelRescan + " scans the worktree again."
	} else {
		v.Line = "The run stopped on " + n + ", and its changes were saved in its folder. Decide each one; once the worktree is free, Re-run delivers the issue again, reusing its branch and pull request."
	}
	for _, p := range park.Findings {
		f, _ := review.Find(p.Place())
		if f.Path == "" {
			f = secretscan.Finding{Path: p.Path, Line: p.Line, Decision: p.Decision}
		}
		fv := secretFindingView{Path: p.Path, Line: p.Line, Place: p.Place(), Decision: p.Decision, State: p.State, Status: findingStatus(p.State, where), Actions: []action{}}
		if parked && secretscan.InWorktree(info.Worktree, f) {
			fv.Open, fv.File = "file", filepath.Join(info.Worktree, filepath.FromSlash(p.Path))
		} else {
			fv.Open = "tree"
			fv.OpenNote = "The worktree no longer holds this line as the scan found it: only the scanned tree does. See it with `git show " + park.Tree + ":" + p.Path + "` in " + info.Worktree + "."
		}
		for _, d := range []struct{ id, decision string }{{actionThreat, secretscan.Threat}, {actionFalsePositive, secretscan.FalsePositive}} {
			if d.decision == secretscan.FalsePositive && p.Line == 0 {
				continue // an env file: no entry accepts one
			}
			fv.Actions = append(fv.Actions, action{ID: d.id, Argv: []string{"secret-scan", "review", info.ID, d.decision, "--", p.Place()}})
		}
		v.Findings = append(v.Findings, fv)
	}
	return v
}

// parkData is the park's data, or nil with no park.
func parkData(p *model.Park) any {
	if p == nil {
		return nil
	}
	return p.Data
}

// findingStatus is a finding's state in words.
func findingStatus(state, where string) string {
	switch state {
	case secretscan.StateRemediate:
		return labelThreat + ": remove it, then " + labelRescan
	case secretscan.StatePending:
		return labelFalsePositive + ": pending until " + where + " holds its entry"
	}
	return "Not reviewed"
}

// showSecretReview prints the review, by place and state.
func (a *app) showSecretReview(v *secretReviewView) {
	a.text("  secret-scan findings on the tree %s, never their values:", v.Tree)
	for _, f := range v.Findings {
		a.text("    %s: %s", f.Place, f.Status)
	}
}

// secretsStep is the next step of a run parked on secret-scan findings: their
// review, then Rescan and resume.
func secretsStep(park secretscan.Park, main func(id, label, short string) *mainAction) nextStep {
	undecided := 0
	for _, f := range park.Findings {
		if f.State == secretscan.StateUndecided {
			undecided++
		}
	}
	line := "Decide each finding below: " + labelThreat + " or " + labelFalsePositive + ". Then " + labelRescan + " scans the worktree again; commit and push stay refused until a scan passes."
	if undecided > 0 {
		line = plural(undecided, "finding is", "findings are") + " not reviewed. " + line
	}
	return nextStep{Headline: "This run is blocked: the secret scan found " + plural(len(park.Findings), "possible secret", "possible secrets"),
		Line: line, Tone: toneProblem, Main: main("resume", labelRescan, "Rescan")}
}

// secretReviewResult is what `prodcaptain secret-scan review` answers: the
// finding and its decision, the allow list's entry of a false positive and
// whether it was added in the worktree, the review as it is now, and next.
type secretReviewResult struct {
	RunID    string            `json:"run_id"`
	Finding  secretFindingView `json:"finding"`
	Entry    string            `json:"entry,omitempty"`
	Allowed  string            `json:"allowed,omitempty"`
	Review   *secretReviewView `json:"review,omitempty"`
	Next     string            `json:"next"`
	Decision string            `json:"decision"`
}

const secretReviewUsage = "usage: prodcaptain secret-scan review <run> <path>:<line> " + secretscan.Threat + "|" + secretscan.FalsePositive + " [--json]"

// secretScanReview is `prodcaptain secret-scan review <run> <path>:<line>
// threat|false-positive` (J3.11): the operator's decision on one finding of a
// run parked on them, or of a run set aside on them. A false positive of a
// parked run whose worktree holds its line unchanged also gets its entry in
// the worktree's allow list, as `secret-scan allow` adds it; one whose
// worktree doesn't, as a child the milestone run cleaned up after, only gets
// the entry to merge. An agent step can't decide one.
func (a *app) secretScanReview(args []string) (any, error) {
	if a.env.getenv("PRODCAPTAIN_EXECUTABLE") != "" {
		return nil, &Error{Kind: KindSecretAllowRefused, exit: secretscan.ExitFailed,
			Message: "an agent step can't review a finding of the secret scan: report it in the handoff for the operator to decide"}
	}
	var words []string
	for i, s := range args {
		if s == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		if strings.HasPrefix(s, "-") {
			return nil, errf(KindInvalidInput, "secret-scan review does not take %s\n%s", s, secretReviewUsage)
		}
		words = append(words, s)
	}
	if len(words) != 3 {
		return nil, errf(KindInvalidInput, "secret-scan review needs a run ID, a finding as path:line and a decision\n%s", secretReviewUsage)
	}
	a.runID = words[0]
	place, decision := words[1], words[2]
	decisions := []string{secretscan.Threat, secretscan.FalsePositive}
	if slices.Contains(decisions, place) && !slices.Contains(decisions, decision) {
		place, decision = decision, place // as the extension sends them
	}
	if !slices.Contains(decisions, decision) {
		return nil, errf(KindInvalidInput, "a finding is decided %s or %s, not %q\n%s", secretscan.Threat, secretscan.FalsePositive, decision, secretReviewUsage)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	dir, err := runs.Find(home, a.runID)
	if err != nil {
		return nil, runError(err, "")
	}
	info, err := runs.Status(dir)
	if err != nil {
		return nil, runError(err, a.runID)
	}
	if secretReviewOf(info) == nil {
		return nil, &Error{Kind: KindInvalidInput, Next: "prodcaptain status " + a.runID,
			Message: fmt.Sprintf("run %s is %s, and has no secret-scan findings to review", a.runID, info.Status)}
	}
	parked := info.Status == string(model.ParkBlocked)
	res := secretReviewResult{RunID: a.runID, Decision: decision}
	if err := a.decideFinding(info, parked, place, decision, &res); err != nil {
		return nil, err
	}
	if after, err := runs.Status(dir); err == nil {
		res.Review = secretReviewOf(after)
	}
	if res.Review != nil {
		for _, f := range res.Review.Findings {
			if f.Place == place {
				res.Finding = f
			}
		}
	}
	base := checks.BaseBranch(dir)
	where := "the base branch"
	if base != "" {
		where = "origin/" + base
	}
	then := "`prodcaptain resume " + a.runID + "`, which scans the worktree again"
	if !parked {
		then = "once the worktree is free, `prodcaptain rerun " + a.runID + "`"
	}
	switch decision {
	case secretscan.Threat:
		a.text("%s: %s, recorded: it needs remediation", place, strings.ToLower(labelThreat))
		res.Next = "remove the secret at " + place + ", and replace it at its provider if it was ever committed; then " + then
	default:
		switch res.Allowed {
		case "added":
			a.text("%s: %s, recorded; its entry is added to %s in the worktree", place, strings.ToLower(labelFalsePositive), secretscan.AllowFile)
		case "already":
			a.text("%s: %s, recorded; the worktree's %s already has its entry", place, strings.ToLower(labelFalsePositive), secretscan.AllowFile)
		default:
			a.text("%s: %s, recorded", place, strings.ToLower(labelFalsePositive))
		}
		a.text("It is pending until %s holds this line of %s:\n  %s", where, secretscan.AllowFile, res.Entry)
		res.Next = "merge the line `" + res.Entry + "` of " + secretscan.AllowFile + " into " + where + ", through a pull request; then " + then
	}
	a.text("next: %s", res.Next)
	return res, nil
}

// decideFinding records the decision under the run's lock, so no driver
// starts the run meanwhile, adding a parked run's false positive to its
// worktree's allow list first.
func (a *app) decideFinding(info runs.Info, parked bool, place, decision string, res *secretReviewResult) error {
	active, err := runlock.Acquire(info.Dir)
	if err != nil {
		return fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return runError(fmt.Errorf("%w (PID %d)", runs.ErrRunning, active), a.runID)
	}
	defer runlock.Delete(info.Dir)
	review, _, err := secretscan.ReadReview(info.Dir)
	if err != nil {
		return err
	}
	f, ok := review.Find(place)
	if !ok {
		return &Error{Kind: KindInvalidInput, Next: "prodcaptain status " + a.runID,
			Message: fmt.Sprintf("the run's last scan found nothing at %s: name a finding as the review lists it, path:line", place)}
	}
	if decision == secretscan.FalsePositive {
		if f.Entry() == "" {
			return &Error{Kind: KindSecretAllowRefused, Message: place + " is an env file, which no entry of " + secretscan.AllowFile + " accepts: remove it from the repository, and decide it " + secretscan.Threat}
		}
		res.Entry = f.Entry()
		if parked && secretscan.InWorktree(info.Worktree, f) {
			added, err := secretscan.AllowFinding(context.Background(), info.Worktree, f)
			var refused *secretscan.Refusal
			switch {
			case errors.As(err, &refused):
				return &Error{Kind: KindSecretAllowRefused, Message: refused.Reason}
			case err != nil:
				return scanError(err)
			case added:
				res.Allowed = "added"
			default:
				res.Allowed = "already"
			}
		}
	}
	if _, _, err := secretscan.Decide(info.Dir, place, decision, time.Now()); err != nil {
		var refused *secretscan.Refusal
		if errors.As(err, &refused) {
			return &Error{Kind: KindInvalidInput, Message: refused.Reason, Next: "prodcaptain status " + a.runID}
		}
		return err
	}
	return nil
}
