package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The project's checks (#198, J1b.3, J8.10, J1.4). A check is a command
// ProdCaptain runs, so only the operator puts one in a profile: the agent of a
// setup run writes the checks it found to a candidates file, Go validates the
// file and shows them, and checks.confirm parks the run until the operator
// confirms the list, which Go then writes to the profile. A candidate is never
// run, and never reaches the profile, before that.

// ConfirmName is the park step that confirms a setup run's checks.
const ConfirmName = "checks.confirm"

// FormKind is the kind of the form checks.confirm parks with.
const FormKind = "checks"

// ActionConfirm is the one action of the checks form's answer.
const ActionConfirm = "confirm"

// The files of the run folder checks.confirm writes: the candidates it showed,
// which Add a check is later prefilled from, and the operator's answer.
const (
	CandidatesFile = "checks-candidates.json"
	ConfirmedFile  = "answers/checks.json"
)

// The setup workflows whose last run's candidates prefill Add a check.
var setupWorkflows = []string{"onboard-project", "project-inception"}

// maxCandidates is the most candidates a file may list.
const maxCandidates = 50

// Candidate is one check a setup run found, or one the operator confirms: its
// ID, exact command, timeout, whether it is required and needs the network,
// and where it was found.
type Candidate struct {
	ID       string `json:"id"`
	Command  string `json:"command"`
	TimeoutS int    `json:"timeout_s"`
	Required bool   `json:"required"`
	Network  bool   `json:"network"`
	Source   string `json:"source,omitempty"`
}

// Check is the candidate as the profile holds it.
func (c Candidate) Check() profile.Check {
	return profile.Check{ID: c.ID, Command: c.Command, TimeoutS: c.TimeoutS, Required: c.Required, Network: c.Network}
}

// Candidates is the candidates file an agent writes, and the record of the
// ones checks.confirm showed. Problems are the entries Go refused, each with
// why: they are not shown as candidates.
type Candidates struct {
	V          int         `json:"v"`
	Candidates []Candidate `json:"candidates"`
	Problems   []string    `json:"problems,omitempty"`
}

// Form is what checks.confirm parks with, as the form park's data: the
// candidates, where they come from, and what was wrong with the file.
type Form struct {
	Kind       string      `json:"kind"`
	Step       string      `json:"step"`
	Source     string      `json:"source"`
	Candidates []Candidate `json:"candidates"`
	Problems   []string    `json:"problems"`
	// Tried is what trying the permissions the operator just gave found
	// (J1.8), when the run asked them.
	Tried []Trial `json:"tried,omitempty"`
}

// Confirmed is the operator's answer: the checks as they left the list, which
// may be none, and when.
type Confirmed struct {
	Step        string      `json:"step"`
	Checks      []Candidate `json:"checks"`
	ConfirmedAt string      `json:"confirmed_at"`
}

// ReadCandidates reads the candidates file an agent wrote at path. A missing
// file is no candidates. An entry that isn't a valid check is left out, with a
// problem that says why; a file that isn't a candidates file at all is no
// candidates, with that problem. Text from the repository only ever reaches
// the operator as text here.
func ReadCandidates(path string) Candidates {
	out := Candidates{V: 1, Candidates: []Candidate{}}
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own candidates file
	if errors.Is(err, fs.ErrNotExist) {
		return out
	}
	if err != nil {
		out.Problems = append(out.Problems, "the checks found can't be read: "+err.Error())
		return out
	}
	var file struct {
		V          int               `json:"v"`
		Candidates []json.RawMessage `json:"candidates"`
	}
	if err := json.Unmarshal(data, &file); err != nil || file.V != 1 {
		out.Problems = append(out.Problems, fmt.Sprintf("%s is not a candidates file {\"v\": 1, \"candidates\": […]}: %v", filepath.Base(path), err))
		return out
	}
	seen := map[string]bool{}
	for i, raw := range file.Candidates {
		if i == maxCandidates {
			out.Problems = append(out.Problems, fmt.Sprintf("only the first %d checks found are shown", maxCandidates))
			break
		}
		var c Candidate
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&c); err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("check %d found is not a check: %v", i+1, err))
			continue
		}
		if err := profile.ValidateCheck(c.Check()); err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("check %d found is left out: %v", i+1, err))
			continue
		}
		// In any letter case, as the profile takes them (profile.AddChecks).
		if seen[strings.ToLower(c.ID)] {
			out.Problems = append(out.Problems, fmt.Sprintf("check %d found is left out: the ID %s is taken by an earlier one", i+1, c.ID))
			continue
		}
		seen[strings.ToLower(c.ID)] = true
		out.Candidates = append(out.Candidates, c)
	}
	return out
}

// Confirm is checks.confirm (#198). Its inputs: candidates, the candidates
// file the setup run's agent wrote, relative to the worktree; source, where
// they were found, such as "the assessment". A profile that already requires
// a check keeps its checks, and the step passes without asking. Once the
// operator's answer is recorded, it adds the confirmed checks to the profile
// (again, which changes nothing) and passes; until then it parks the run at
// the checks form. Captures: asked (whether it asked), required (the
// profile's required checks after it, as a number).
//
// In a setup run on a profile at lifecycle inception, it first asks the
// project's permissions (J1.8), at a form of their own, and tries each one
// given; the outputs then carry what the trial found (permissions, and
// permissions_line, as its ok note says).
func (r Runner) Confirm(ctx context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return steps.Result{}, errors.New("checks.confirm needs a run and its worktree")
	}
	home, err := r.home()
	if err != nil {
		return steps.Result{}, err
	}
	p, list, err := project(home, in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	park, tried, err := r.permissionsFirst(ctx, in, home, p)
	if err != nil {
		return steps.Result{}, err
	}
	if park != nil {
		return *park, nil
	}
	res, err := r.confirmChecks(in, home, p, list, tried)
	if err != nil || tried == nil {
		return res, err
	}
	// What the trial found, in the run: its outputs and the step's note.
	if out, ok := res.Output.(map[string]any); ok {
		out["permissions"], out["permissions_line"] = tried, TriedLine(tried)
	}
	if res.Outcome.Status == steps.StatusOK {
		res.Outcome.Reason = TriedLine(tried)
	}
	return res, nil
}

// confirmChecks is the checks part of checks.confirm; tried is what the
// permissions' trial found, which the checks form shows, nil when the run
// asked none.
func (r Runner) confirmChecks(in steps.Input, home string, p *profile.Profile, list []profile.Check, tried []Trial) (steps.Result, error) {
	if c, ok, err := ReadConfirmed(in.RunDir); err != nil {
		return steps.Result{}, err
	} else if ok {
		add := make([]profile.Check, 0, len(c.Checks))
		for _, x := range c.Checks {
			add = append(add, x.Check())
		}
		if _, err := profile.AddChecks(home, p, add); err != nil {
			return steps.Result{Outcome: steps.Blocked("the confirmed checks can't be added to "+p.Path+": "+err.Error(),
				"correct the profile, then `prodcaptain resume "+in.RunID()+"`")}, nil
		}
		list, err = p.Checks()
		if err != nil {
			return steps.Result{}, err
		}
		required := countRequired(list)
		line := fmt.Sprintf("The profile holds the %d checks you confirmed.", len(c.Checks))
		if required == 0 {
			line = NoRequiredLine
		}
		out := map[string]any{"asked": true, "confirmed": c.Checks, "required": required, "line": line}
		return steps.Result{Outcome: steps.OK(), Output: out, Captures: map[string]string{"asked": "true", "required": strconv.Itoa(required)}}, nil
	}
	// Not asked: a profile that requires a check keeps its checks, as on a
	// reassessment.
	if required := countRequired(list); required > 0 {
		out := map[string]any{"asked": false, "required": required, "line": "The profile already requires a check, so it keeps its checks."}
		return steps.Result{Outcome: steps.OK(), Output: out, Captures: map[string]string{"asked": "false", "required": strconv.Itoa(required)}}, nil
	}
	path := in.With["candidates"]
	if path == "" || filepath.IsAbs(path) || !filepath.IsLocal(path) {
		return steps.Result{}, fmt.Errorf("with.candidates must be the candidates file's path in the worktree, not %q", path)
	}
	found := ReadCandidates(filepath.Join(in.ProjectRoot, path))
	if err := stateio.WriteJSONDurable(filepath.Join(in.RunDir, CandidatesFile), found); err != nil {
		return steps.Result{}, err
	}
	source := strings.TrimSpace(in.With["source"])
	if source == "" {
		source = "the setup run"
	}
	form := Form{Kind: FormKind, Step: in.Path, Source: source, Candidates: found.Candidates, Problems: found.Problems, Tried: tried}
	if form.Problems == nil {
		form.Problems = []string{}
	}
	o := steps.Blocked(fmt.Sprintf("the project's checks wait for you: %s found %d; confirm the ones ProdCaptain runs", source, len(found.Candidates)),
		"confirm them with `prodcaptain answer "+in.RunID()+` -- '{"action": "confirm", "checks": […]}'`+"`, each check as {\"id\", \"command\", \"timeout_s\", \"required\", \"network\"}")
	o.ParkKind = steps.ParkForm
	return steps.Result{Outcome: o, Output: form}, nil
}

// CandidatesFormat tells a setup run's agent how to write the checks it found
// (#198): ProdCaptain shows them to the operator, who decides which it runs.
const CandidatesFormat = "The checks file is JSON, {\"v\": 1, \"candidates\": [{\"id\", \"command\", \"timeout_s\", \"required\", \"network\", \"source\"}]}: " +
	"each command that tests or builds the project, exactly as it is typed in the project's folder, with a short ID, a timeout in seconds, " +
	"whether a delivery must pass it, whether it needs the network, and where you found it in source (a file and line, or the CI job); " +
	"[] when you found none. Never run a command you list: the operator confirms each one first, and ProdCaptain runs only those."

// NoRequiredLine is what a setup run says when it ends with no required check.
const NoRequiredLine = "No check is required, so no issue can be developed yet: add one with Add a check, or `prodcaptain profile add-check <id> --command=<command>`."

func countRequired(list []profile.Check) int {
	n := 0
	for _, c := range list {
		if c.Required {
			n++
		}
	}
	return n
}

// ReadConfirmed reads the operator's answer to the checks form of the run in
// runDir, if there is one.
func ReadConfirmed(runDir string) (Confirmed, bool, error) {
	var c Confirmed
	data, err := os.ReadFile(filepath.Join(runDir, ConfirmedFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, false, fmt.Errorf("%s: %w", filepath.Join(runDir, ConfirmedFile), err)
	}
	return c, true, nil
}

// Waiting tells whether the run waits at the checks form.
func Waiting(info runs.Info) bool {
	_, ok := FormOf(info.Park)
	return ok && info.Status == string(model.ParkForm)
}

// FormOf is the checks form a park shows, if it is one.
func FormOf(p *model.Park) (Form, bool) {
	var f Form
	if p == nil || p.Kind != model.ParkForm || p.Data == nil {
		return f, false
	}
	data, err := json.Marshal(p.Data)
	if err != nil || json.Unmarshal(data, &f) != nil || f.Kind != FormKind {
		return Form{}, false
	}
	return f, true
}

// ErrNotWaiting refuses a confirmation for a run that doesn't wait at the
// checks form.
var ErrNotWaiting = errors.New("the run is not waiting at its checks")

// RecordConfirm records the operator's answer to the checks form the run in
// runDir waits at, given as {"action": "confirm", "checks": […]}: it
// validates every check, writes them to the profile, and records the answer,
// under the run lock and only while the run still waits there, so a second
// answer is refused. An invalid check is refused, the profile is unchanged,
// and the run keeps waiting. It returns the run at the state the answer left;
// starting the driver from it (runs.ResumeAt) is the caller's.
func RecordConfirm(home, runDir string, reply []byte) (Confirmed, string, runs.Info, error) {
	var r struct {
		Action string      `json:"action"`
		Checks []Candidate `json:"checks"`
	}
	dec := json.NewDecoder(strings.NewReader(string(reply)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Confirmed{}, "", runs.Info{}, fmt.Errorf(`the answer must be a JSON object {"action": "confirm", "checks": [{"id", "command", "timeout_s", "required", "network"}, …]}: %w`, err)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return Confirmed{}, "", runs.Info{}, errors.New("the answer must be one JSON object, with nothing after it")
	}
	if r.Action != ActionConfirm {
		return Confirmed{}, "", runs.Info{}, fmt.Errorf("the checks take the action confirm, not %q", r.Action)
	}
	if r.Checks == nil {
		return Confirmed{}, "", runs.Info{}, errors.New(`confirm needs "checks": the list as you leave it, [] for none`)
	}
	info, err := runs.Status(runDir)
	if err != nil {
		return Confirmed{}, "", info, err
	}
	form, ok := FormOf(info.Park)
	if !ok || info.Status != string(model.ParkForm) {
		return Confirmed{}, "", info, fmt.Errorf("%w: run %s is %s", ErrNotWaiting, info.ID, info.Status)
	}
	p, err := profile.Load(home, info.Project)
	if err != nil {
		return Confirmed{}, "", info, err
	}
	add := make([]profile.Check, 0, len(r.Checks))
	for i := range r.Checks {
		// Where a check was found is the candidate's; the profile has no room for it.
		r.Checks[i].Source = ""
		add = append(add, r.Checks[i].Check())
	}
	c := Confirmed{Step: form.Step, Checks: r.Checks, ConfirmedAt: time.Now().UTC().Format(time.RFC3339)}
	path := filepath.Join(runDir, ConfirmedFile)
	info, err = runs.Record(info, func() error {
		if _, err := profile.AddChecks(home, p, add); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return stateio.WriteJSONDurable(path, c)
	})
	if err != nil {
		return Confirmed{}, "", info, err
	}
	return c, path, info, nil
}

// LastCandidate is the check Add a check is prefilled with for the project
// (J1.4): the first required candidate the project's last setup run found.
// An optional one never is, as the form and the printed command would make
// it required. The last setup run is the newest that asked for its
// checks, as checks.confirm records its candidates every time it asks: when
// that run found no required one, or its file can't be read, nothing is
// prefilled, and an older run's candidate, which the operator may have
// refused, never is. ok is false then, and when no setup run of the project
// asked. A candidate whose ID the profile's checks have already, in any
// letter case, is skipped: adding it would be refused as taken (J1.4), as
// when setup confirmed it as optional.
func LastCandidate(home, project string, have []profile.Check) (Candidate, bool) {
	all, err := runs.List(home)
	if err != nil {
		return Candidate{}, false
	}
	for _, info := range all {
		if info.Project != project || !isSetup(info.Workflow) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(info.Dir, CandidatesFile)) // #nosec G304 -- a run's own folder
		if errors.Is(err, fs.ErrNotExist) {
			continue // this run never asked
		}
		var c Candidates
		if err != nil || json.Unmarshal(data, &c) != nil || len(c.Candidates) == 0 {
			return Candidate{}, false
		}
		for _, x := range c.Candidates {
			taken := slices.ContainsFunc(have, func(h profile.Check) bool { return strings.EqualFold(h.ID, x.ID) })
			if x.Required && !taken {
				return x, true
			}
		}
		return Candidate{}, false
	}
	return Candidate{}, false
}

func isSetup(workflow string) bool {
	for _, w := range setupWorkflows {
		if w == workflow {
			return true
		}
	}
	return false
}

// NeedsCheck tells whether a blocked run's park records that it needs a
// required check (J1.4), as preflight's checks.required writes it, apart
// from the other blockers.
func NeedsCheck(p *model.Park) bool {
	if p == nil || p.Kind != model.ParkBlocked || p.Data == nil {
		return false
	}
	data, err := json.Marshal(p.Data)
	if err != nil {
		return false
	}
	var d struct {
		AddCheck bool `json:"add_check"`
	}
	return json.Unmarshal(data, &d) == nil && d.AddCheck
}
