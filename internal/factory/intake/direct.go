package intake

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

type profileDoc = profile.Doc

// briefToIssue is intake.briefToIssue, the direct path (J2.4; ports OldFactory
// intake.go:840-883, with OldFactory #125): it drafts one issue from the brief, as
// a schemas/backlog.json document of a feature-brief source, which
// publish.validate and publish.issues then publish. Its acceptance criteria
// are the brief's, then each line of its check plan (#329), then the
// guide-review criterion for the profile's user guide. When the intake started from an issue, the new issue links to it.
// The brief must be as the run wrote it, with acceptance criteria. The
// drafts go to the run's answers folder. Captures: drafts, their file name.
func (n *intake) briefToIssue() (steps.Result, error) {
	s, err := n.state()
	if err != nil {
		return steps.Result{}, err
	}
	b, data, err := n.readBrief(s.Brief)
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, fail("the brief "+s.Brief+" is gone", n.afresh(n.in.AbandonThenRerun()))
	}
	if err != nil {
		return steps.Result{}, err
	}
	sum := contract.SHA256(data)
	if sum != s.Written[s.Brief] {
		return steps.Result{}, fail("the brief "+s.Brief+" changed after the run wrote it", n.resume("restore "+s.Brief))
	}
	if len(b.Acceptance) == 0 {
		return steps.Result{}, fail("the brief "+s.Brief+" has no acceptance criteria, which the direct path's issue needs", n.afresh(n.noAcceptanceNext(s)))
	}
	guide, err := n.guide()
	if err != nil {
		return steps.Result{}, err
	}
	repo, err := n.repo()
	if err != nil {
		return steps.Result{}, err
	}
	var body strings.Builder
	fmt.Fprintf(&body, "%s\n", oneLine(b.Goal))
	if len(b.Personas) > 0 {
		personas := make([]string, len(b.Personas))
		for i, p := range b.Personas {
			personas[i] = oneLine(p)
		}
		fmt.Fprintf(&body, "\nPersonas: %s.\n", strings.Join(personas, ", "))
	}
	if len(b.NonGoals) > 0 {
		body.WriteString("\nNon-goals:\n")
		for _, g := range b.NonGoals {
			fmt.Fprintf(&body, "- %s\n", oneLine(g))
		}
	}
	refs := []string{s.Brief}
	if s.Source.Kind == "issue" && s.Source.Ref != nil {
		fmt.Fprintf(&body, "\nSource issue: %s\n", s.Source.URL)
		refs = append(refs, *s.Source.Ref)
	}
	fmt.Fprintf(&body, "\nFeature brief: `%s`.\n", s.Brief)
	acceptance := make([]string, 0, len(b.Acceptance)+len(b.CheckPlan)+1)
	for _, a := range b.Acceptance {
		acceptance = append(acceptance, oneLine(a))
	}
	// #329: each testing criterion's check plan, which publish.validate
	// checks against the brief and publication turns into the issue's
	// Required checks.
	for _, c := range b.CheckPlan {
		acceptance = append(acceptance, c.Line())
	}
	acceptance = append(acceptance, publish.GuideCriterion(guide)+".")
	doc := map[string]any{
		"source": map[string]any{"kind": publish.KindFeatureBrief, "path": s.Brief, "sha256": sum},
		"items": []map[string]any{{
			"item_id": "intake-" + short(sum), "kind": "issue", "repo": repo, "title": oneLine(b.Goal), "body": body.String(),
			"labels": []string{}, "milestone": nil, "depends_on": []string{}, "source_refs": refs,
			"acceptance": acceptance, "evidence": []string{}, "contract_refs": []any{},
		}},
	}
	if err := stateio.WriteJSONDurable(filepath.Join(n.in.RunDir, prompt.AnswersDir, DraftsFile), doc); err != nil {
		return steps.Result{}, err
	}
	return ok(map[string]string{"drafts": DraftsFile}, map[string]any{"drafts": DraftsFile, "item_id": "intake-" + short(sum), "title": oneLine(b.Goal)}), nil
}

// noAcceptanceNext is how a brief without acceptance criteria goes on,
// from the run's source: a new run, as a rerun keeps the old goal and the
// preset path, from a goal that says what done means or with another path;
// or, for an issue, its acceptance criteria written in the issue, which a
// rerun reads again.
func (n *intake) noAcceptanceNext(s State) string {
	abandon := "end the run with `prodcaptain abandon " + n.in.RunID() + "`, then start "
	another := " path=<architecture, standard_design or stop>"
	if s.Source.Kind == "issue" && s.Source.Ref != nil {
		return "write the acceptance criteria in issue " + *s.Source.Ref + ", then " + n.in.AbandonThenRerun() +
			"; or " + abandon + "`prodcaptain run feature-intake issue=" + strconv.Itoa(s.Source.Number) + another + "` to take another path"
	}
	return abandon + "`prodcaptain run feature-intake goal=\"<the goal, with what done means>\"`, or the same goal with" + another + " to take another path"
}

// guide is the user guide's path, for the guide-review criterion: the one
// file of the profile's context.canonical_docs whose name says guide, as
// implementation-plan registers it (OldFactory #125). Without exactly one, the run
// fails before anything is drafted.
func (n *intake) guide() (string, error) {
	var found []string
	for _, p := range n.ctxDocs.CanonicalDocs {
		if strings.Contains(strings.ToLower(path.Base(p)), "guide") {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		reason := "the profile's context.canonical_docs names no user guide, which the direct path's issue must cite"
		if len(found) > 1 {
			reason = "the profile's context.canonical_docs names " + strings.Join(found, " and ") + ", so the user guide the direct path's issue cites is ambiguous"
		}
		return "", fail(reason, n.resume("list exactly one user guide, a file whose name holds \"guide\", in context.canonical_docs of "+n.profile.Path))
	}
	return found[0], nil
}
