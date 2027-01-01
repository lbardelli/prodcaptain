package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The read-only roles' side of the review cycle. The
// reviewer, challenger and verifier get their inputs from ProdCaptain, never
// from a model: review.inputs writes them to the agents' run folder in the
// worktree, and prompt.compose lists them in the role's prompt. The engine
// saves each role's answer; review.bind binds the reviewer's to the reviewed
// range, the challenger's is decisions.json and the verifier's
// verification-<n>.json, which review.select and review.next check.
// review.remediation records a delivered remediation, which the verifier's
// inputs start from.
const (
	InputsName      = "review.inputs"
	BindName        = "review.bind"
	RemediationName = "review.remediation"
)

// The read-only roles review.inputs prepares for.
const (
	RoleReviewer   = "reviewer"
	RoleChallenger = "challenger"
	RoleVerifier   = "verifier"
)

// AnswerFile is the reviewer's answer, in the run's answers folder, for
// review.bind to bind.
const AnswerFile = "review.json"

// inputFile is one file of a role's inputs.
type inputFile struct {
	name string
	data []byte
}

// inputs is review.inputs. Its inputs are role (reviewer, challenger or
// verifier) and, for the verifier, the cycle (cycle, from 1, or index, a
// loop's index). The reviewer's base_sha (optional) is the commit the review
// starts from; by default HEAD's merge base with origin's base branch. Each
// role's files go to its folder of the agents' run folder in the worktree,
// replacing an earlier attempt's:
//
//   - reviewer: diff.patch (base..HEAD), changed-paths.json, checks.json
//     (HEAD's tree as the required checks found it), and those of issue.json,
//     pr-body.md, closing-issues.json and contracts.json (the run's
//     contract.json) the run has;
//   - challenger: findings.json (the bound review), diff.patch over the
//     reviewed range, and the reviewer's copies of the issue, PR and
//     contracts; HEAD must be the reviewed head;
//   - verifier: diff.patch (the reviewed head..HEAD), accepted.json (the
//     accepted findings, with the narrowed remedies and the invariant each
//     restores), rejected.json, unexpected.json (the changed paths no
//     accepted finding names) and checks.json; HEAD must be the commit cycle
//     n's remediation record names.
//
// With with.cycle, the reviewer's and challenger's are the later review's
// after that cycle (#338), in review-<n> and challenge-<n>: the reviewer's
// at the head the cycle ended on, with the problems with no outcome and those
// that have one (decided-problems.json); the challenger's with the later
// review's findings only.
//
// The reviewer and challenger read worktree files outside their diff, so the
// worktree must be clean. Captures: inputs (the files, relative to the
// worktree, separated by commas, for prompt.compose), note (what the inputs
// ask of the answer, also for prompt.compose), and the reviewer's base_sha
// and head_sha, for review.bind.
func (r *reviewRun) inputs() (steps.Result, error) {
	role := r.in.With["role"]
	// First, so git ignores the agents' run folder before the worktree's
	// cleanliness is judged.
	if o, err := prompt.CheckWorkDir(r.ctx, r.in.ProjectRoot, r.in.RunID(), ""); err != nil || o != nil {
		if o != nil {
			return steps.Result{Outcome: *o}, err
		}
		return steps.Result{}, err
	}
	captures := map[string]string{}
	var files []inputFile
	var note, sub string
	switch role {
	case RoleReviewer:
		if err := r.clean(); err != nil {
			return steps.Result{}, err
		}
		later, err := r.laterCycle()
		if err != nil {
			return steps.Result{}, err
		}
		head, err := r.commit("HEAD")
		if err != nil {
			return steps.Result{}, err
		}
		base, err := r.base(head)
		if err != nil {
			return steps.Result{}, err
		}
		if files, err = r.rangeFiles(base, head); err != nil {
			return steps.Result{}, err
		}
		table, err := r.checkTable(head)
		if err != nil {
			return steps.Result{}, err
		}
		files = append(append(files, table), r.copies()...)
		note = fmt.Sprintf("Review %s..%s. Return `reviewed: null` and `id: null` on every finding: ProdCaptain binds the reviewed range and assigns the IDs.", base, head)
		// Each problem a step reported and didn't fix, with no outcome yet,
		// goes to this review (J3.8).
		if ok, err := r.reportsProblems(); err != nil {
			return steps.Result{}, err
		} else if ok {
			s, err := gatherReported(r.in.RunDir)
			if err != nil {
				return steps.Result{}, err
			}
			file, ask, err := pendingInput(s)
			if err != nil {
				return steps.Result{}, err
			}
			if file != nil {
				files = append(files, *file)
			}
			note += ask
			// The problems that have an outcome already, so a reworded one
			// is known (#338).
			if file, ask, err = decidedInput(s); err != nil {
				return steps.Result{}, err
			} else if file != nil {
				files = append(files, *file)
				note += ask
			}
		}
		captures["base_sha"], captures["head_sha"], sub = base, head, "review"
		if later > 0 {
			note = fmt.Sprintf("This is the later review after fix round %d: the change was reviewed before, and its accepted findings are resolved. "+
				"Give each reported problem with no outcome its outcome, and return a finding only for a problem you make one. ", later) + note
			sub = fmt.Sprintf("review-%d", later)
		}
	case RoleChallenger:
		later, err := r.laterCycle()
		if err != nil {
			return steps.Result{}, err
		}
		name := FindingsFile
		sub = "challenge"
		if later > 0 {
			name, sub = LaterFindingsFile(later), fmt.Sprintf("challenge-%d", later)
		}
		f, err := r.findingsAt(name)
		if err != nil {
			return steps.Result{}, err
		}
		if err := r.atHead(f.Reviewed.HeadSHA); err != nil {
			return steps.Result{}, err
		}
		if err := r.clean(); err != nil {
			return steps.Result{}, err
		}
		data, err := os.ReadFile(r.path(name)) // #nosec G304 -- the run's own folder
		if err != nil {
			return steps.Result{}, err
		}
		diff, err := r.git.Run(r.ctx, "diff", "--no-ext-diff", f.Reviewed.BaseSHA, f.Reviewed.HeadSHA, "--")
		if err != nil {
			return steps.Result{}, err
		}
		files = append([]inputFile{{FindingsFile, data}, {"diff.patch", []byte(diff)}}, r.copies()...)
		note = "Return exactly one decision for each finding ID in findings.json, and no other ID."
	case RoleVerifier:
		n, err := cycle(r.in)
		if err != nil {
			return steps.Result{}, err
		}
		if files, note, err = r.verifierFiles(n); err != nil {
			return steps.Result{}, err
		}
		sub = fmt.Sprintf("verify-%d", n)
	default:
		return steps.Result{}, fmt.Errorf("with.role must be %s, %s or %s, not %q", RoleReviewer, RoleChallenger, RoleVerifier, role)
	}
	rels, o, err := r.writeInputs(sub, files)
	if err != nil || o != nil {
		if o != nil {
			return steps.Result{Outcome: *o}, err
		}
		return steps.Result{}, err
	}
	captures["inputs"], captures["note"] = strings.Join(rels, ","), note
	return steps.Result{Outcome: steps.OK(), Output: map[string]any{"role": role, "inputs": rels, "note": note}, Captures: captures}, nil
}

// laterCycle is the cycle a later review follows (#338), with.cycle, or 0
// for the first review. The later review is made at the head that cycle, the
// last one review.next recorded, ended on.
func (r *reviewRun) laterCycle() (int, error) {
	if r.in.With["cycle"] == "" {
		return 0, nil
	}
	n, err := cycle(r.in)
	if err != nil {
		return 0, err
	}
	c, err := r.state()
	if err != nil {
		return 0, err
	}
	if len(c.Cycles) == 0 || c.Cycles[len(c.Cycles)-1].Cycle != n {
		return 0, r.refuse(r.resumeAfter(fmt.Sprintf("run review.next for cycle %d", n)),
			"no later review follows cycle %d: it is not the last cycle %s records", n, CycleFile)
	}
	return n, r.atHead(c.Cycles[len(c.Cycles)-1].Head)
}

// writeInputs replaces the role's folder sub of the agents' run folder with
// files, and returns their paths relative to the worktree.
func (r *reviewRun) writeInputs(sub string, files []inputFile) ([]string, *steps.Outcome, error) {
	runID := r.in.RunID()
	// The checks come first: no folder on the way may be a link, so the
	// removal below stays in the run folder.
	if o, err := prompt.CheckWorkDir(r.ctx, r.in.ProjectRoot, runID, sub); err != nil || o != nil {
		return nil, o, err
	}
	rel := filepath.Join(filepath.Dir(handoff.Rel(runID)), sub)
	dir := filepath.Join(r.in.ProjectRoot, rel)
	if err := os.RemoveAll(dir); err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	rels := make([]string, 0, len(files))
	for _, f := range files {
		if err := stateio.WriteFileDurable(filepath.Join(dir, f.name), f.data); err != nil {
			return nil, nil, err
		}
		rels = append(rels, filepath.ToSlash(filepath.Join(rel, f.name)))
	}
	return rels, nil, nil
}

// clean refuses a worktree with uncommitted or untracked changes: a role that
// reads files outside its diff must read the commit's.
func (r *reviewRun) clean() error {
	out, err := r.git.Run(r.ctx, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return err
	}
	if out = strings.TrimSpace(out); out != "" {
		var paths []string
		for _, line := range strings.Split(out, "\n") {
			if len(line) > 3 {
				paths = append(paths, line[3:])
			}
		}
		return r.refuse(r.resumeAfter("commit, stash or remove them"), "the worktree has uncommitted changes: %s", strings.Join(paths, " "))
	}
	return nil
}

// commit resolves rev to a commit's full SHA.
func (r *reviewRun) commit(rev string) (string, error) {
	out, err := r.git.Run(r.ctx, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", r.refuse(r.resumeAfter("give a commit the repository has"), "%s is not a commit here", rev)
	}
	return strings.TrimSpace(out), nil
}

// atHead refuses a HEAD other than want.
func (r *reviewRun) atHead(want string) error {
	head, err := r.head()
	if err != nil {
		return err
	}
	if head != want {
		return r.refuse(r.resumeAfter("restore HEAD to "+want)+"; or "+r.reviewAgain(), "HEAD %s is not %s", head, want)
	}
	return nil
}

// base is the commit the review of head starts from: with.base_sha, or
// head's merge base with origin's base branch, the run's delivery branch's
// base or else the profile's.
func (r *reviewRun) base(head string) (string, error) {
	if given := r.in.With["base_sha"]; given != "" {
		return r.commit(given)
	}
	ledger, err := deliver.ReadLedger(r.in.RunDir)
	if err != nil {
		return "", err
	}
	branch := ledger.Base
	if branch == "" {
		if branch, err = r.profileBase(); err != nil {
			return "", err
		}
	}
	out, err := r.git.Run(r.ctx, "merge-base", head, "refs/remotes/origin/"+branch)
	if err != nil {
		return "", r.refuse(r.resumeAfter("fetch origin's "+branch+" with `git fetch origin "+branch+"`"),
			"HEAD has no merge base with origin/%s, so there is no range to review", branch)
	}
	return strings.TrimSpace(out), nil
}

// profileBase is the github.base_branch of the run's profile.
func (r *reviewRun) profileBase() (string, error) {
	run, err := runs.ReadRun(r.in.RunDir)
	if err != nil {
		return "", fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(os.Getenv)
	if err != nil {
		return "", err
	}
	p, err := profile.Load(home, run.Project)
	if err != nil {
		return "", err
	}
	_, base, err := p.GitHub()
	if err == nil && base == "" {
		err = fmt.Errorf("the profile %s has no github.base_branch", p.Path)
	}
	if err != nil {
		return "", err
	}
	// A milestone's child reviews against its release-candidate branch
	// (J3b.9, ADR-028).
	return runs.TargetBranch(r.in.RunDir, base)
}

// rangeFiles are the diff from base to head and the paths it changes.
func (r *reviewRun) rangeFiles(base, head string) ([]inputFile, error) {
	diff, err := r.git.Run(r.ctx, "diff", "--no-ext-diff", base, head, "--")
	if err != nil {
		return nil, err
	}
	names, err := r.git.Run(r.ctx, "diff", "--no-renames", "--name-only", "-z", base, head, "--")
	if err != nil {
		return nil, err
	}
	changed := []string{}
	for _, p := range strings.Split(names, "\x00") {
		if p != "" {
			changed = append(changed, p)
		}
	}
	list, err := json.MarshalIndent(changed, "", "  ")
	if err != nil {
		return nil, err
	}
	return []inputFile{{"diff.patch", []byte(diff)}, {"changed-paths.json", list}}, nil
}

// checkRow is one check of checks.json: as the required checks' rule found
// it on the tree.
type checkRow struct {
	ID       string `json:"id"`
	Required bool   `json:"required"`
	State    string `json:"state"`
	Status   string `json:"status,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// checkTable is checks.json: every check of the profile, and the secret
// scan, on the tree of commit.
func (r *reviewRun) checkTable(commit string) (inputFile, error) {
	tree, err := r.git.Run(r.ctx, "rev-parse", "--verify", commit+"^{tree}")
	if err != nil {
		return inputFile{}, err
	}
	tree = strings.TrimSpace(tree)
	found, _, err := checks.Runner{}.Certify(r.in.RunDir, tree)
	if err != nil {
		return inputFile{}, err
	}
	rows := make([]checkRow, 0, len(found))
	for _, f := range found {
		rows = append(rows, checkRow{ID: f.ID, Required: !f.Optional, State: f.State, Status: f.Status, Detail: f.Detail})
	}
	data, err := json.MarshalIndent(map[string]any{"tree_sha": tree, "checks": rows}, "", "  ")
	return inputFile{"checks.json", data}, err
}

// copies are the run's records of the issue, the PR and the contracts that
// exist, as a role reads them.
func (r *reviewRun) copies() []inputFile {
	var out []inputFile
	for _, c := range []struct{ from, to string }{
		{"issue.json", "issue.json"}, {"pr-body.md", "pr-body.md"}, {"closing-issues.json", "closing-issues.json"}, {"contract.json", "contracts.json"},
	} {
		if data, err := os.ReadFile(r.path(c.from)); err == nil { // #nosec G304 -- the run's own folder
			out = append(out, inputFile{c.to, data})
		}
	}
	return out
}

// remediation reads cycle n's remediation record.
func (r *reviewRun) remediation(n int) (*Remediation, error) {
	var rem Remediation
	err := r.read(RemediationFile(n), "remediation", &rem, r.resumeAfter(fmt.Sprintf("run review.remediation for cycle %d", n)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, r.refuse(r.resumeAfter(fmt.Sprintf("deliver cycle %d's remediation and record it with review.remediation", n)),
			"cycle %d delivered no remediation (%s is missing)", n, RemediationFile(n))
	}
	return &rem, err
}

// verifierFiles are cycle n's verification inputs, and the note on them.
func (r *reviewRun) verifierFiles(n int) ([]inputFile, string, error) {
	c, err := r.state()
	if err != nil {
		return nil, "", err
	}
	f, d, err := r.all(c)
	if err != nil {
		return nil, "", err
	}
	rem, err := r.remediation(n)
	if err != nil {
		return nil, "", err
	}
	if err := r.atHead(rem.Commit); err != nil {
		return nil, "", err
	}
	reviewed := c.Reviewed.HeadSHA
	diff, err := r.git.Run(r.ctx, "diff", "--no-ext-diff", reviewed, rem.Commit, "--")
	if err != nil {
		return nil, "", err
	}
	type entry struct {
		ID        string `json:"id"`
		Path      string `json:"path"`
		Line      *int   `json:"line"`
		Severity  string `json:"severity,omitempty"`
		Problem   string `json:"problem"`
		Remedy    string `json:"remedy"`
		Invariant string `json:"invariant,omitempty"`
	}
	narrowed, invariant := map[string]string{}, map[string]string{}
	for _, x := range d.Decisions {
		invariant[x.FindingID] = x.Invariant
		if x.Decision == Accepted && x.NarrowedRemedy != nil && strings.TrimSpace(*x.NarrowedRemedy) != "" {
			narrowed[x.FindingID] = *x.NarrowedRemedy
		}
	}
	accepted, rejected := []entry{}, []entry{}
	named := map[string]bool{}
	for _, x := range f.Findings {
		if x.ID == nil {
			continue
		}
		e := entry{ID: *x.ID, Path: x.Path, Line: x.Line, Problem: x.Problem, Remedy: x.Remedy}
		switch {
		case moved(c, *x.ID):
			// Left as a criterion not confirmed: verified no more.
		case slices.Contains(c.Accepted, *x.ID):
			e.Severity, e.Invariant = x.Severity, invariant[*x.ID]
			if s, ok := narrowed[*x.ID]; ok {
				e.Remedy = s
			}
			accepted = append(accepted, e)
			named[x.Path] = true
		case slices.Contains(c.Rejected, *x.ID):
			rejected = append(rejected, e)
		}
	}
	names, err := r.git.Run(r.ctx, "diff", "--no-renames", "--name-only", "-z", reviewed, rem.Commit, "--")
	if err != nil {
		return nil, "", err
	}
	unexpected := []string{}
	for _, p := range strings.Split(names, "\x00") {
		if p != "" && !named[p] {
			unexpected = append(unexpected, p)
		}
	}
	files := []inputFile{{"diff.patch", []byte(diff)}}
	for _, j := range []struct {
		name string
		v    any
	}{{"accepted.json", accepted}, {"rejected.json", rejected}, {"unexpected.json", unexpected}} {
		data, err := json.MarshalIndent(j.v, "", "  ")
		if err != nil {
			return nil, "", err
		}
		files = append(files, inputFile{j.name, data})
	}
	table, err := r.checkTable(rem.Commit)
	if err != nil {
		return nil, "", err
	}
	files = append(files, table)
	note := fmt.Sprintf("Return baseline_sha %s, head_sha %s, exactly one result per accepted finding ID in accepted.json, "+
		"only rejected IDs in rejected_acted_on, and an explanation for each path of unexpected.json that an accepted fix required. "+
		"A result is resolved only when its invariant holds on every path the new head can reach, not only the reported one; its evidence names the paths checked.",
		reviewed, rem.Commit)
	// What the fix round said besides its files, and the description as
	// GitHub has it after ProdCaptain wrote it (#326).
	if data, err := os.ReadFile(r.path(RemediationHandoffFile(n))); err == nil { // #nosec G304 -- the run's own folder
		files = append(files, inputFile{"fix-handoff.json", data})
	}
	if data, err := os.ReadFile(r.path(fetch.PRBodyFile)); err == nil { // #nosec G304 -- the run's own folder
		files = append(files, inputFile{fetch.PRBodyFile, data})
	}
	if data, err := os.ReadFile(r.path(deliver.SkippedFile)); err == nil { // #nosec G304 -- the run's own folder
		files = append(files, inputFile{deliver.SkippedFile, data})
		note += " A correction listed in " + deliver.SkippedFile + " was left alone by ProdCaptain: its finding stays unresolved unless pr-body.md shows its remedy."
	}
	if criterion, err := r.declaresCriterion(); err != nil {
		return nil, "", err
	} else if criterion {
		note += " A finding about the pull request's description is resolved only when pr-body.md, the description as GitHub has it now, shows its remedy;" +
			" a finding whose remedy is evidence, only when the proof in fix-handoff.json's review.proof shows it." +
			" Give the verdict not_confirmable, with criterion naming the issue's acceptance criterion it leaves unproven, only when fix-handoff.json's review.missing_evidence lists the finding," +
			" no file edit is left to make, and no step of the run, a registered check of checks.json included, can produce the evidence; otherwise criterion is null."
		found, _, err := criteria.ReadCommands(r.in.RunDir)
		if err != nil {
			return nil, "", err
		}
		if extra := found.VerifyNote(); extra != "" {
			note += " " + extra
		}
	}
	return files, note, nil
}

// declaresCriterion tells whether the run's verification schema has the
// criterion of #326: a snapshot from an earlier build has none.
func (r *reviewRun) declaresCriterion() (bool, error) {
	data, err := fs.ReadFile(r.schemas, "schemas/verification.json")
	if err != nil {
		return false, fmt.Errorf("read the verification schema: %w", err)
	}
	return bytes.Contains(data, []byte(`"criterion"`)), nil
}

// findingID is the ID review.bind gives the n-th finding (from 1) of a review
// of head.
func findingID(head string, n int) string { return "F-" + head[:7] + "-" + strconv.Itoa(n) }

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// bind is review.bind: it binds the reviewer's answer (with.answer, a file of
// the run's answers folder; review.json by default) to the reviewed range (with.base_sha and
// with.head_sha, as review.inputs captured them) and gives each finding its ID,
// F-<head7>-<n>, then writes it as findings.json, the bound review. HEAD must
// still be the reviewed head. A new review starts a new selection: the
// earlier one's decisions, cycle state, independence and evidence are
// removed first. Captures: findings (their number) and head_sha.
//
// With with.cycle, it binds the later review after that cycle (#338) as
// LaterFindingsFile, and removes only an earlier answer's decisions on it:
// the selection, its findings, decisions and evidence stay, and
// review.select adds the later review to them and records its problem
// outcomes, which the binding only checks. Its findings' IDs are new to the
// run.
func (r *reviewRun) bind() (steps.Result, error) {
	name := r.in.With["answer"]
	if name == "" {
		name = AnswerFile
	}
	base, head := r.in.With["base_sha"], r.in.With["head_sha"]
	switch {
	case name != filepath.Base(name) || !filepath.IsLocal(name):
		return steps.Result{}, fmt.Errorf("with.answer %q must be a file name in the run's %s folder", name, prompt.AnswersDir)
	case !shaRe.MatchString(base) || !shaRe.MatchString(head):
		return steps.Result{}, fmt.Errorf("with.base_sha %q and with.head_sha %q must be commit SHAs", base, head)
	}
	later, err := r.laterCycle()
	if err != nil {
		return steps.Result{}, err
	}
	if err := r.atHead(head); err != nil {
		return steps.Result{}, err
	}
	// The IDs the run's reviews gave already.
	taken := map[string]bool{}
	if later > 0 {
		c, err := r.state()
		if err != nil {
			return steps.Result{}, err
		}
		if laterAt(c, later) != nil {
			return steps.Result{}, r.refuse("read "+r.byHand(), "the later review after cycle %d is selected already", later)
		}
		f, _, err := r.all(c)
		if err != nil {
			return steps.Result{}, err
		}
		for _, x := range f.Findings {
			if x.ID != nil {
				taken[*x.ID] = true
			}
		}
	}
	again := "run the review again: " + r.reviewAgain()
	if later > 0 {
		again = "run the later review again: " + r.reviewAgain()
	}
	name = filepath.Join(prompt.AnswersDir, name)
	data, err := os.ReadFile(r.path(name)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, r.refuse(again, "the reviewer gave no answer: %s is missing", name)
	}
	if err != nil {
		return steps.Result{}, err
	}
	if err := r.validate("findings", data, again); err != nil {
		return steps.Result{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // a line number stays as it was written
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return steps.Result{}, r.refuse(again, "the reviewer's answer %s: %v", name, err)
	}
	doc["reviewed"] = map[string]string{"base_sha": base, "head_sha": head}
	list, _ := doc["findings"].([]any)
	k := 0
	for _, x := range list {
		if finding, ok := x.(map[string]any); ok {
			k++
			for taken[findingID(head, k)] {
				k++
			}
			finding["id"] = findingID(head, k)
		}
	}
	bound, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return steps.Result{}, err
	}
	if err := r.validate("findings", bound, again); err != nil {
		return steps.Result{}, err
	}
	// Each reported problem with no outcome gets the reviewer's, before the
	// remediation handoffs that reported them are removed below (J3.8).
	if ok, err := r.reportsProblems(); err != nil {
		return steps.Result{}, err
	} else if ok {
		s, err := gatherReported(r.in.RunDir)
		if err != nil {
			return steps.Result{}, err
		}
		var answer Findings
		if err := json.Unmarshal(bound, &answer); err != nil {
			return steps.Result{}, r.refuse(again, "the reviewer's answer %s: %v", name, err)
		}
		// A later review's outcomes are recorded by its selection: until then,
		// review.next, which a rewind to the later review runs again first,
		// still finds the problems waiting for it.
		record := recordOutcomes
		if later > 0 {
			record = func(_ string, s Reports, given []ProblemOutcome) error {
				_, err := checkOutcomes(s, given)
				return err
			}
		}
		if err := record(r.in.RunDir, s, answer.ReportedProblems); err != nil {
			return steps.Result{}, r.refuse(again, "%v", err)
		}
	}
	captures := map[string]string{"findings": strconv.Itoa(len(list)), "head_sha": head}
	output := map[string]any{"findings": len(list), "reviewed": doc["reviewed"]}
	if later > 0 {
		if err := os.Remove(r.path(LaterDecisionsFile(later))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, err
		}
		if err := stateio.WriteFileDurable(r.path(LaterFindingsFile(later)), bound); err != nil {
			return steps.Result{}, err
		}
		captures["cycle"] = strconv.Itoa(later)
		return steps.Result{Outcome: steps.OK(), Output: output, Captures: captures}, nil
	}
	for _, stale := range []string{DecisionsFile, CycleFile, selection.IndependenceFile} {
		if err := os.Remove(r.path(stale)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, err
		}
	}
	if err := r.removeEvidence(); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(r.path(FindingsFile), bound); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK(), Output: output, Captures: captures}, nil
}

// validate checks data against the run's schema kind; a document that isn't
// valid is a stop with next.
func (r *reviewRun) validate(kind string, data []byte, next string) error {
	if err := schema.Validate(r.schemas, kind, data); err != nil {
		var faults schema.Errors
		if !errors.As(err, &faults) {
			return err
		}
		return r.refuse(next, "the answer is not a valid %s document: %v", kind, faults)
	}
	return nil
}

// Remediation is cycle n's delivered remediation, remediation-<n>.json.
type Remediation struct {
	Cycle           int      `json:"cycle"`
	AddressedIDs    []string `json:"addressed_ids"`
	Commit          string   `json:"commit"`
	ChecksRef       string   `json:"checks_ref"`
	OperatorActions []string `json:"operator_actions"`
}

// remediationRecord is review.remediation: it records cycle n's delivered
// remediation (with.cycle, or with.index, a loop's index) as
// remediation-<n>.json, once its commit is HEAD and pushed to the PR: the
// commit, the check records of its tree, and the addressed IDs and operator
// actions of its handoff, which handoff.validate recorded as
// remediate-<n>/handoff.json. A cycle whose HEAD is still where it started
// changed no file, as one that only corrects the description or proves a
// finding: it is recorded too (#326). Captures: commit.
func (r *reviewRun) remediationRecord() (steps.Result, error) {
	n, err := cycle(r.in)
	if err != nil {
		return steps.Result{}, err
	}
	c, err := r.state()
	if err != nil {
		return steps.Result{}, err
	}
	if n > budgetOf(c) {
		return steps.Result{}, r.refuse(r.resumeAfter(fmt.Sprintf("record a cycle from 1 to %d", budgetOf(c))),
			"cycle %d is beyond the remediation budget of %d cycles", n, budgetOf(c))
	}
	// A cycle that changed no file records HEAD as it started (#326):
	// review.next decides what such a round resolved.
	if _, err := r.cycleStart(c, n); err != nil {
		return steps.Result{}, err
	}
	head, err := r.head()
	if err != nil {
		return steps.Result{}, err
	}
	ledger, err := deliver.ReadLedger(r.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	if ledger.Pushed != head {
		return steps.Result{}, r.refuse(r.resumeAfter("push HEAD to the PR"), "HEAD %s is not the head pushed to the PR (%s)", head, pushedOrNone(ledger.Pushed))
	}
	var h handoff.Handoff
	if !readJSON(r.path(RemediationHandoffFile(n)), &h) {
		return steps.Result{}, r.refuse(r.resumeAfter("validate cycle "+strconv.Itoa(n)+"'s handoff with handoff.validate"),
			"cycle %d's remediation has no validated handoff at %s", n, RemediationHandoffFile(n))
	}
	tree, err := r.git.Run(r.ctx, "rev-parse", "--verify", head+"^{tree}")
	if err != nil {
		return steps.Result{}, err
	}
	rec := Remediation{
		Cycle: n, AddressedIDs: nonNil(h.AddressedIDs), Commit: head,
		ChecksRef: filepath.ToSlash(filepath.Join(checks.CertDir, strings.TrimSpace(tree))), OperatorActions: nonNil(h.OperatorActions),
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return steps.Result{}, err
	}
	if err := schema.Validate(r.schemas, "remediation", data); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(r.path(RemediationFile(n)), data); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK(), Output: rec, Captures: map[string]string{"commit": head, "cycle": strconv.Itoa(n)}}, nil
}

// pushedOrNone names the pushed head, or none.
func pushedOrNone(sha string) string {
	if sha == "" {
		return "nothing pushed yet"
	}
	return sha
}

// LaterChallengeStep is the review cycle's step that challenges the later
// review (#338): the later review of the last cycle review-cycle.json
// records.
const LaterChallengeStep = "later-challenge"

// CheckRewind refuses `prodcaptain resume <runID> --from` of a challenge, node,
// while the review it reads, bound in the run folder runDir, is of a head
// other than the worktree's HEAD, as after a commit made outside the run (a
// remediation's edits refuse the rewind itself): review.inputs could
// not make its inputs, and would park the run. The challenge reads
// findings.json; LaterChallengeStep reads the later review of the last cycle
// review-cycle.json records. Only a re-run of the review reviews HEAD first.
// Any other node, or a challenge with no bound review, which review.inputs
// refuses itself, passes.
func CheckRewind(ctx context.Context, runDir, worktree, runID string, node *model.Step) error {
	if node == nil || node.Agent != RoleChallenger {
		return nil
	}
	name := FindingsFile
	if node.ID == LaterChallengeStep {
		var c Cycle
		if !readJSON(filepath.Join(runDir, CycleFile), &c) || len(c.Cycles) == 0 {
			return nil
		}
		name = LaterFindingsFile(c.Cycles[len(c.Cycles)-1].Cycle)
	}
	data, err := os.ReadFile(filepath.Join(runDir, name)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f Findings
	if json.Unmarshal(data, &f) != nil || f.Reviewed == nil {
		return nil
	}
	out, err := gitx.Repo{Dir: worktree}.Run(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if head := strings.TrimSpace(out); head != f.Reviewed.HeadSHA {
		return fmt.Errorf("the challenge reads the review of %s, and HEAD is %s now, so it can't run again alone; run prodcaptain resume %s --from review, which reviews HEAD, then challenges that review",
			f.Reviewed.HeadSHA, head, runID)
	}
	return nil
}
