package secretscan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Reviewing the findings of a run's scan (J3.11, #322): a scan with hits
// parks the run, and the operator decides each finding, Threat or
// FalsePositive. The decisions are in the run folder's ReviewFile, each by its
// path, line and the line's SHA-256, never its value, so a line that changed
// is a new finding, reviewed again. No decision clears a finding: only a scan
// that no longer finds it does, with the allow list of the base branch.

// ReviewFile is the run folder's record of its findings and the operator's
// decision on each.
const ReviewFile = "secret-review.json"

// ParkKind is the kind of the data of a run parked on findings.
const ParkKind = "secret-scan"

// Findings is the start of the reason of a run parked on findings.
const Findings = "secret_scan_findings"

// The operator's decisions on a finding.
const (
	// Threat is a real secret: the operator removes it, and replaces it at
	// its provider when it was ever committed.
	Threat = "threat"
	// FalsePositive is a line the operator accepts: its entry in AllowFile
	// counts once the base branch holds it.
	FalsePositive = "false-positive"
)

// The states a finding shows.
const (
	StateUndecided = "undecided"
	// StateRemediate is a threat, until a scan no longer finds it.
	StateRemediate = "remediate"
	// StatePending is a false positive, until the base branch holds its
	// entry and a scan accepts it.
	StatePending = "pending"
)

// Finding is one place the run's last scan found, with the operator's
// decision on it.
type Finding struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	// SHA256 is the line's, with its newline, as AllowFile names it: absent
	// for an env file, which is a finding by its name.
	SHA256    string `json:"sha256,omitempty"`
	Decision  string `json:"decision,omitempty"`
	DecidedAt string `json:"decided_at,omitempty"`
}

// Place is the finding as the scan prints it: path:line, or the path of an
// env file.
func (f Finding) Place() string { return Hit{Path: f.Path, Line: f.Line}.String() }

// State is the finding's state, by its decision.
func (f Finding) State() string {
	switch f.Decision {
	case Threat:
		return StateRemediate
	case FalsePositive:
		return StatePending
	}
	return StateUndecided
}

// Entry is the finding's line of AllowFile, or "" for an env file, which no
// entry accepts.
func (f Finding) Entry() string {
	if f.SHA256 == "" || f.Line == 0 {
		return ""
	}
	return f.SHA256 + " " + f.Path
}

// Review is ReviewFile: the findings of the run's last scan with hits, on
// Tree, each with its decision.
type Review struct {
	Tree     string    `json:"tree"`
	Findings []Finding `json:"findings"`
	// BaseNow is set once the operator decided a finding a false positive,
	// and stays set: the run's scan then takes the allow list of origin's
	// base branch as it is now, which holds the entry once it is merged there.
	BaseNow bool `json:"base_now,omitempty"`
}

// Decided reports whether a finding has the decision.
func (r Review) Decided(decision string) bool {
	for _, f := range r.Findings {
		if f.Decision == decision {
			return true
		}
	}
	return false
}

// Find is the finding at place, as the scan prints it.
func (r Review) Find(place string) (Finding, bool) {
	for _, f := range r.Findings {
		if f.Place() == place {
			return f, true
		}
	}
	return Finding{}, false
}

// ReadReview reads the review of the run in runDir: ok is false when it has
// none.
func ReadReview(runDir string) (r Review, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, ReviewFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return Review{}, false, nil
	}
	if err != nil {
		return Review{}, false, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return Review{}, false, fmt.Errorf("%s: %w", ReviewFile, err)
	}
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	return r, true, nil
}

// writeReview writes the review of the run in runDir, whole or not at all.
func writeReview(runDir string, r Review) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(runDir, ReviewFile+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(runDir, ReviewFile))
}

// Record records hits, the ones a scan of tree didn't accept, as the run's
// findings. Each keeps the decision made on the same line of the same file,
// wherever it moved in it; a line that changed is undecided, and a decision
// whose line no scan finds any more is dropped.
func Record(runDir, tree string, hits []Hit) (Review, error) {
	old, _, err := ReadReview(runDir)
	if err != nil {
		return Review{}, err
	}
	r := Review{Tree: tree, Findings: make([]Finding, 0, len(hits)), BaseNow: old.BaseNow}
	for _, h := range hits {
		f := Finding{Path: h.Path, Line: h.Line, SHA256: h.sum}
		for _, was := range old.Findings {
			if was.Path == f.Path && was.SHA256 == f.SHA256 && was.Decision != "" {
				f.Decision, f.DecidedAt = was.Decision, was.DecidedAt
				break
			}
		}
		r.Findings = append(r.Findings, f)
	}
	return r, writeReview(runDir, r)
}

// Decide records decision on the finding at place, as the scan prints it, in
// the review of the run in runDir. A finding it doesn't hold, and an env
// file decided a false positive, which no entry accepts, are a *Refusal.
func Decide(runDir, place, decision string, now time.Time) (Review, Finding, error) {
	if decision != Threat && decision != FalsePositive {
		return Review{}, Finding{}, &Refusal{fmt.Sprintf("a finding is decided %s or %s, not %q", Threat, FalsePositive, decision)}
	}
	r, ok, err := ReadReview(runDir)
	if err != nil {
		return Review{}, Finding{}, err
	}
	if !ok {
		return Review{}, Finding{}, &Refusal{"the run has no secret-scan findings to review"}
	}
	for i, f := range r.Findings {
		if f.Place() != place {
			continue
		}
		if decision == FalsePositive && f.Entry() == "" {
			return Review{}, Finding{}, &Refusal{f.Place() + " is an env file, which no entry of " + AllowFile + " accepts: remove it from the repository, and decide it " + Threat}
		}
		r.Findings[i].Decision, r.Findings[i].DecidedAt = decision, now.UTC().Format(time.RFC3339)
		r.BaseNow = r.BaseNow || decision == FalsePositive
		return r, r.Findings[i], writeReview(runDir, r)
	}
	return Review{}, Finding{}, &Refusal{"the run's last scan found nothing at " + place + ": name a finding as the review lists it, path:line"}
}

// Park is the data of a run parked on findings: the tree the scan found them
// on, and each one by its place and decision, never its value or its line's
// SHA-256.
type Park struct {
	Kind     string        `json:"kind"`
	Tree     string        `json:"tree"`
	Findings []ParkFinding `json:"findings"`
}

// ParkFinding is one finding of a Park.
type ParkFinding struct {
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Decision string `json:"decision,omitempty"`
	State    string `json:"state"`
}

// Place is the finding as the scan prints it.
func (f ParkFinding) Place() string { return Hit{Path: f.Path, Line: f.Line}.String() }

// Park is the data a run parked on the review's findings records.
func (r Review) Park() Park {
	p := Park{Kind: ParkKind, Tree: r.Tree, Findings: make([]ParkFinding, 0, len(r.Findings))}
	for _, f := range r.Findings {
		p.Findings = append(p.Findings, ParkFinding{Path: f.Path, Line: f.Line, Decision: f.Decision, State: f.State()})
	}
	return p
}

// ParkOf is the data of a park on findings, from a park's data as a run's
// status reads it back: ok is false for any other.
func ParkOf(data any) (Park, bool) {
	if data == nil {
		return Park{}, false
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return Park{}, false
	}
	var p Park
	if json.Unmarshal(raw, &p) != nil || p.Kind != ParkKind {
		return Park{}, false
	}
	return p, true
}

// Places are the findings' places, separated by commas.
func (p Park) Places() string {
	places := make([]string, 0, len(p.Findings))
	for _, f := range p.Findings {
		places = append(places, f.Place())
	}
	return strings.Join(places, ", ")
}

// ReviewCommand is the command that decides a finding of run.
func ReviewCommand(run string) string {
	return "prodcaptain secret-scan review " + run + " <path>:<line> " + Threat + "|" + FalsePositive
}

// InWorktree reports whether the file at f's path in the worktree top holds
// f's line, unchanged, at its line number: an env file only has to be there.
// It reads the line only to hash it.
func InWorktree(top string, f Finding) bool {
	if !filepath.IsLocal(f.Path) {
		return false
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(f.Path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if f.Line == 0 {
		return true
	}
	data, err := root.ReadFile(f.Path)
	if err != nil {
		return false
	}
	lines := strings.Split(string(data), "\n")
	return f.Line <= len(lines) && lineSum(lines[f.Line-1]) == f.SHA256
}
