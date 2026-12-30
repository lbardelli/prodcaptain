package acceptance

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// Binary is the release build acceptance runs with: the exact bytes the
// release tool built, and the version, commit and repository it set.
type Binary struct {
	Path    string
	SHA256  string
	Version string
	Commit  string
	Repo    string
}

// ErrNotRelease refuses a build the release tool did not make: acceptance
// is evidence for the bytes a release ships.
var ErrNotRelease = errors.New("acceptance runs only with a release build: go run ./tools/release build <tag>, then dist/<tag>/prodcaptain acceptance")

// ReleaseBinary is the binary at path, built with version, commit and repo.
func ReleaseBinary(path, version, commit, repo string) (Binary, error) {
	if version == "" || commit == "" || repo == "" {
		return Binary{}, ErrNotRelease
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Binary{}, err
	}
	sum, err := fileSHA256(real)
	if err != nil {
		return Binary{}, fmt.Errorf("hash the binary: %w", err)
	}
	return Binary{Path: real, SHA256: sum, Version: version, Commit: commit, Repo: repo}, nil
}

// An acceptance folder holds ProdCaptain's home for the runs, the fresh clones
// and the ledger, side by side: a clone is never inside the home, where the
// check sandbox refuses a worktree (sandbox.ForCheck).
const (
	homeDir    = "home"
	clonesDir  = "clones"
	LedgerFile = "state.json"
)

// HomeOf is the ProdCaptain home, PRODCAPTAIN_HOME, of acceptance's runs in the
// acceptance folder dir.
func HomeOf(dir string) string { return filepath.Join(dir, homeDir) }

// cloneOf is the fresh clone of target t in the acceptance folder dir.
func cloneOf(dir string, t Target) string {
	return filepath.Join(dir, clonesDir, t.Owner(), t.Name())
}

// DefaultDir is the temporary acceptance folder acceptance uses when none is
// given: one per binary, so run, the operator's answers and verify all find
// the same one.
func DefaultDir(tmp string, b Binary) string {
	return filepath.Join(tmp, "prodcaptain-acceptance-"+b.SHA256[:12])
}

// CheckDir refuses an acceptance folder that is not a temporary one: a
// relative path; the operator's own ProdCaptain home, own, or a folder in it or
// holding it; or a folder in one of the checkouts, such as the release
// worktree (D14), which the release tool builds and verify reads.
func CheckDir(dir, own string, checkouts []string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("the acceptance folder %s is not an absolute path", dir)
	}
	if own != "" && (within(dir, own) || within(own, dir)) {
		return fmt.Errorf("the acceptance folder %s and your ProdCaptain home %s overlap: acceptance runs under a temporary home, never yours", dir, own)
	}
	for _, c := range checkouts {
		if c != "" && within(dir, c) {
			return fmt.Errorf("the acceptance folder %s is in the checkout %s: acceptance runs in fresh clones, never in the release worktree; give a folder outside it with --home", dir, c)
		}
	}
	return nil
}

// within reports whether path is parent or a folder in it, once each is
// resolved through the links of the part of it that exists.
func within(path, parent string) bool {
	rel, err := filepath.Rel(resolved(parent), resolved(path))
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// resolved is p with the links of its longest existing part resolved, so a
// folder not made yet compares with one that exists, as /var and
// /private/var do on a Mac.
func resolved(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for dir := p; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		if filepath.Dir(dir) == dir {
			return p
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// Ledger is what acceptance has done in its home: by target, the fresh
// clone, the profile it imported and the run of each spec entry, so running
// it again goes on where it stopped and verify finds the runs.
type Ledger struct {
	BinarySHA256 string        `json:"binary_sha256"`
	SpecSHA256   string        `json:"spec_sha256"`
	Targets      []TargetState `json:"targets"`
}

// TargetState is what acceptance has done on one target.
type TargetState struct {
	Repo    string `json:"repo"`
	Clone   string `json:"clone,omitempty"`
	Profile string `json:"profile,omitempty"`
	// Runs are the run IDs by the spec's run index; "" is not started.
	Runs []string `json:"runs"`
}

// ErrNoLedger is a home acceptance has not run in.
var ErrNoLedger = errors.New("acceptance has not run in this home")

// ReadLedger reads the ledger of the acceptance folder dir.
func ReadLedger(dir string) (*Ledger, error) {
	data, err := os.ReadFile(filepath.Join(dir, LedgerFile)) // #nosec G304 -- the acceptance folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoLedger
	}
	if err != nil {
		return nil, err
	}
	var l Ledger
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("the acceptance ledger %s: %w", LedgerFile, err)
	}
	return &l, nil
}

// matches refuses a ledger another binary or another spec wrote.
func (l *Ledger) matches(b Binary, specSHA256 string, dir string) error {
	switch {
	case l.BinarySHA256 != b.SHA256:
		return fmt.Errorf("acceptance in %s ran with another binary (%s), not %s: run it with this one in a new folder (--home)", dir, short(l.BinarySHA256), short(b.SHA256))
	case l.SpecSHA256 != specSHA256:
		return fmt.Errorf("the spec changed since acceptance started in %s: give the spec it started with, or start again in a new folder (--home)", dir)
	}
	return nil
}

func (l *Ledger) write(dir string) error {
	file := filepath.Join(dir, LedgerFile)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return stateio.WriteJSONDurable(file, l)
}

// Runner is one acceptance run: it starts the spec's runs in its folder.
type Runner struct {
	// Dir is the acceptance folder: the runs' ProdCaptain home, the clones and
	// the ledger.
	Dir        string
	Binary     Binary
	Spec       *Spec
	SpecSHA256 string
	// Clone makes a fresh clone of repo in dir, which does not exist yet.
	Clone func(ctx context.Context, repo, dir string) error
	// Start starts a run of workflow with params in the worktree dir, under
	// the ProdCaptain home home, and returns its ID. It does not wait.
	Start func(ctx context.Context, home, dir, workflow string, params map[string]string) (string, error)
	// Wait waits for each run to end or park; Every is how often it looks.
	Wait  bool
	Every time.Duration
	// Say reports progress; nil says nothing.
	Say func(format string, args ...any)
}

// RunReport is where acceptance stands: each target's runs and what waits
// for the operator.
type RunReport struct {
	Dir     string         `json:"dir"`
	Home    string         `json:"home"`
	Targets []TargetReport `json:"targets"`
	Pending []Pending      `json:"pending"`
	// Done is set when every run has ended in the state its spec expects:
	// acceptance verify comes next.
	Done bool `json:"done"`
}

// TargetReport is one target's runs.
type TargetReport struct {
	Repo  string      `json:"repo"`
	Clone string      `json:"clone"`
	Runs  []RunStatus `json:"runs"`
}

// RunStatus is one spec run, as it stands.
type RunStatus struct {
	Journeys []string `json:"journeys"`
	Workflow string   `json:"workflow"`
	RunID    string   `json:"run_id,omitempty"`
	Status   string   `json:"status"`
	Expected string   `json:"expected"`
}

// Pending is a run that holds its target back until the operator acts: one
// that waits for a person, failed, or ended in another state than its spec
// expects. Next is its next action, to follow in Dir, the target's clone,
// with its prodcaptain commands under the acceptance home and this binary.
// Commands are what its status allows, run the same way.
type Pending struct {
	Repo     string   `json:"repo"`
	Dir      string   `json:"dir"`
	RunID    string   `json:"run_id"`
	Workflow string   `json:"workflow"`
	Status   string   `json:"status"`
	Expected string   `json:"expected"`
	Reason   string   `json:"reason,omitempty"`
	Next     string   `json:"next,omitempty"`
	Commands []string `json:"commands"`
}

// Not started, as a spec run's status.
const notStarted = "not started"

func (r *Runner) say(format string, args ...any) {
	if r.Say != nil {
		r.Say(format, args...)
	}
}

// Run takes each target, in the spec's order, as far as it can: it clones
// the target, imports its profile, and starts each of its runs once the one
// before ended as expected. A run that waits for the operator, or ended
// otherwise, holds back the target's later runs and is listed as pending.
// Running it again goes on from the ledger.
func (r *Runner) Run(ctx context.Context) (*RunReport, error) {
	if missing := r.Spec.Uncovered(); len(missing) > 0 {
		return nil, &SpecError{[]string{"no run covers " + strings.Join(missing, ", ") + ": every journey needs a run on some target"}}
	}
	ledger, err := ReadLedger(r.Dir)
	started := err == nil
	switch {
	case errors.Is(err, ErrNoLedger):
		ledger = &Ledger{BinarySHA256: r.Binary.SHA256, SpecSHA256: r.SpecSHA256}
	case err != nil:
		return nil, err
	default:
		if err := ledger.matches(r.Binary, r.SpecSHA256, r.Dir); err != nil {
			return nil, err
		}
	}
	for len(ledger.Targets) < len(r.Spec.Targets) {
		t := r.Spec.Targets[len(ledger.Targets)]
		ledger.Targets = append(ledger.Targets, TargetState{Repo: t.Repo, Runs: make([]string, len(t.Runs))})
	}
	if err := r.checkProfiles(ledger, started); err != nil {
		return nil, err
	}
	if err := ledger.write(r.Dir); err != nil {
		return nil, err
	}
	report := &RunReport{Dir: r.Dir, Home: HomeOf(r.Dir), Targets: []TargetReport{}, Pending: []Pending{}, Done: true}
	for i, t := range r.Spec.Targets {
		tr, pending, err := r.target(ctx, ledger, i, t)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t.Repo, err)
		}
		report.Targets = append(report.Targets, tr)
		if pending != nil {
			report.Pending = append(report.Pending, *pending)
		}
		for _, rs := range tr.Runs {
			report.Done = report.Done && rs.Status == rs.Expected
		}
	}
	return report, nil
}

// target takes one target as far as it can.
func (r *Runner) target(ctx context.Context, ledger *Ledger, i int, t Target) (TargetReport, *Pending, error) {
	ts := &ledger.Targets[i]
	if ts.Clone == "" {
		dir := cloneOf(r.Dir, t)
		if _, err := os.Lstat(dir); err == nil {
			return TargetReport{}, nil, fmt.Errorf("%s exists, and acceptance did not clone it: remove it, or start again in a new folder (--home)", dir)
		}
		partial := dir + ".cloning"
		if err := os.RemoveAll(partial); err != nil {
			return TargetReport{}, nil, err
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return TargetReport{}, nil, err
		}
		r.say("cloning %s into %s", t.Repo, dir)
		if err := r.Clone(ctx, t.Repo, partial); err != nil {
			return TargetReport{}, nil, fmt.Errorf("clone: %w", err)
		}
		if err := os.Rename(partial, dir); err != nil {
			return TargetReport{}, nil, err
		}
		ts.Clone = dir
		if err := ledger.write(r.Dir); err != nil {
			return TargetReport{}, nil, err
		}
	}
	if t.Profile != "" && ts.Profile == "" {
		id, err := importProfile(HomeOf(r.Dir), t, ts.Clone)
		if err != nil {
			return TargetReport{}, nil, err
		}
		r.say("imported the profile %s for %s", id, t.Repo)
		ts.Profile = id
		if err := ledger.write(r.Dir); err != nil {
			return TargetReport{}, nil, err
		}
	}
	tr := TargetReport{Repo: t.Repo, Clone: ts.Clone, Runs: []RunStatus{}}
	var pending *Pending
	for j, run := range t.Runs {
		rs := RunStatus{Journeys: run.Journeys, Workflow: run.Workflow, RunID: ts.Runs[j], Status: notStarted, Expected: run.Expected()}
		if pending == nil {
			info, err := r.advance(ctx, ledger, ts, j, run)
			if err != nil {
				return TargetReport{}, nil, err
			}
			rs.RunID, rs.Status = info.ID, info.Status
			if info.Status != run.Expected() {
				pending = r.pending(t, run, info)
			}
		}
		tr.Runs = append(tr.Runs, rs)
	}
	return tr, pending, nil
}

// advance starts the spec run j of the target when it has not started, and
// returns its status: when Wait is set, once it no longer runs.
func (r *Runner) advance(ctx context.Context, ledger *Ledger, ts *TargetState, j int, run Run) (runs.Info, error) {
	if ts.Runs[j] == "" {
		r.say("starting %s in %s (%s)", run.Workflow, ts.Clone, strings.Join(run.Journeys, ", "))
		id, err := r.Start(ctx, HomeOf(r.Dir), ts.Clone, run.Workflow, run.Params)
		if id != "" {
			ts.Runs[j] = id
			if werr := ledger.write(r.Dir); werr != nil {
				return runs.Info{}, werr
			}
		}
		if err != nil && id == "" {
			return runs.Info{}, fmt.Errorf("start %s: %w", run.Workflow, err)
		}
	}
	dir, err := runs.Find(HomeOf(r.Dir), ts.Runs[j])
	if err != nil {
		return runs.Info{}, err
	}
	info, err := runs.Status(dir)
	if err != nil || !r.Wait || info.Status != runs.Running {
		return info, err
	}
	every := r.Every
	if every <= 0 {
		every = 5 * time.Second
	}
	return runs.Follow(dir, every, func(i runs.Info) {
		if i.Step != "" {
			r.say("  %s %s: %s at %s", i.ID, i.Workflow, i.Status, i.Step)
		} else {
			r.say("  %s %s: %s", i.ID, i.Workflow, i.Status)
		}
	})
}

// bareCommand is a prodcaptain command in a next action, which names no home
// and no binary, with the character before it; a path or name that ends in
// prodcaptain is none.
var bareCommand = regexp.MustCompile(`(^|[^\w./-])prodcaptain `)

// pending is the run info, which holds back its target, with the commands
// its status allows under the runs' ProdCaptain home.
func (r *Runner) pending(t Target, run Run, info runs.Info) *Pending {
	p := &Pending{Repo: t.Repo, Dir: cloneOf(r.Dir, t), RunID: info.ID, Workflow: run.Workflow, Status: info.Status,
		Expected: run.Expected(), Reason: info.Reason, Next: info.Next, Commands: []string{}}
	if info.Park != nil {
		if p.Reason == "" {
			p.Reason = info.Park.Reason
		}
		if p.Next == "" {
			p.Next = info.Park.Next
		}
	}
	attach := runs.NeedsAttach(info)
	gate, err := runs.Reopens(info.Dir)
	reopens := err == nil && gate != ""
	if reopens && (slices.Contains(info.Actions, runs.ActionFixHandoff) || info.Park != nil && info.Park.Kind == model.ParkTerminal || runs.StepQuestion(info.Park)) {
		// Its park names --fix-handoff or --attach, which are refused until
		// the changed contracts are approved again.
		p.Next = "prodcaptain resume " + info.ID + ", which opens the contracts gate again, as the contract documents changed since their approval"
	}
	prefix := "PRODCAPTAIN_HOME=" + shellQuote(HomeOf(r.Dir)) + " " + shellQuote(r.Binary.Path) + " "
	p.Next = bareCommand.ReplaceAllStringFunc(p.Next, func(m string) string {
		return strings.TrimSuffix(m, "prodcaptain ") + prefix
	})
	for _, a := range info.Actions {
		cmd := a + " " + info.ID
		switch a {
		case runs.ActionResume:
			if attach {
				cmd += " --attach"
			}
		case runs.ActionAnswer:
			cmd += " -- <answer>"
		case runs.ActionApprove:
			cmd += " --sha256 " + gateSHA256(info.Park)
		case runs.ActionFixHandoff:
			if reopens {
				continue
			}
			cmd = runs.ActionResume + " " + info.ID + " --fix-handoff"
		}
		p.Commands = append(p.Commands, prefix+cmd)
	}
	return p
}

// gateSHA256 is the manifest sha256 of the contracts gate the run waits at,
// which approve binds to; a placeholder when the park doesn't give it.
func gateSHA256(p *model.Park) string {
	if p != nil {
		if data, ok := p.Data.(map[string]any); ok {
			if sum, ok := data["manifest_sha256"].(string); ok && sum != "" {
				return sum
			}
		}
	}
	return "<manifest-sha256>"
}

// ProfileError is a target's profile acceptance can't import, with the one
// action that fixes it.
type ProfileError struct {
	Repo, File string
	Err        error
	Next       string
}

func (e *ProfileError) Error() string {
	return fmt.Sprintf("the profile %s of %s can't be imported: %v", e.File, e.Repo, e.Err)
}

func (e *ProfileError) Unwrap() error { return e.Err }

// correctFile is the next action for a target's profile that can't be
// imported once acceptance started: a changed spec needs a new folder.
func correctFile(t Target) string {
	return "correct " + t.Profile + ", then run acceptance run again; to change the spec instead, start again in a new folder (--home)"
}

// checkProfiles refuses, with a *ProfileError, a profile the ledger's targets
// have yet to import and can't, before anything is cloned or started: until
// the ledger is written, the operator may still correct the spec too. started
// says that an earlier acceptance run wrote it.
func (r *Runner) checkProfiles(ledger *Ledger, started bool) error {
	owner := map[string]string{}
	for i, t := range r.Spec.Targets {
		if id := ledger.Targets[i].Profile; id != "" {
			owner[id] = t.Repo
		}
	}
	for i, t := range r.Spec.Targets {
		if t.Profile == "" || ledger.Targets[i].Profile != "" {
			continue
		}
		data, err := os.ReadFile(t.Profile) // #nosec G304 -- a profile the operator's spec names
		var id string
		if err == nil {
			id, err = profile.CheckFor(data, cloneOf(r.Dir, t), t.Network)
		}
		if err == nil && owner[id] != "" {
			err = fmt.Errorf("$.id: %q is also the ID of the profile of %s, and each target needs its own", id, owner[id])
		}
		if err != nil {
			next := "correct " + t.Profile + ", or the target's profile and network in the spec, then run acceptance run again"
			if started {
				next = correctFile(t)
			}
			return &ProfileError{Repo: t.Repo, File: t.Profile, Err: err, Next: next}
		}
		owner[id] = t.Repo
	}
	return nil
}

// importProfile imports the target's profile, in ProdCaptain's format or
// the earlier one, into home, with its worktree set to the clone, and
// returns its ID.
func importProfile(home string, t Target, clone string) (string, error) {
	data, err := os.ReadFile(t.Profile) // #nosec G304 -- a profile the operator's spec names
	if err != nil {
		return "", &ProfileError{Repo: t.Repo, File: t.Profile, Err: err, Next: correctFile(t)}
	}
	imported, err := profile.ImportFor(home, data, clone, t.Network)
	if err != nil {
		next := correctFile(t)
		if errors.Is(err, fs.ErrExist) {
			// Another target's run made a profile with this ID, or an
			// interrupted acceptance run imported this one.
			next = "give the profile another id in " + t.Profile + ", or delete the one that exists if an interrupted acceptance run imported it, then run acceptance run again"
		}
		return "", &ProfileError{Repo: t.Repo, File: t.Profile, Err: err, Next: next}
	}
	return imported.ID, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- a file acceptance hashes
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func short(sum string) string {
	if len(sum) > 12 {
		return sum[:12]
	}
	return sum
}

// shellQuote quotes s for a shell when it needs it.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
