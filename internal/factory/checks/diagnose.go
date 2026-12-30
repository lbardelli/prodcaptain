package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/factory/prepare"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// Diagnose (#349; #332, J1.7): `prodcaptain setup --diagnose` runs each check
// on a separate copy of the code, in the environment a run uses (the check
// sandbox, the project's check home and its saved repairs), so uncommitted
// work isn't touched. For a blocked run, the copy holds the run's own files:
// its saved patch is applied on the copy. A setup failure is called
// repairable only when its repair, tried on the copy, makes the check pass.
// Diagnose never changes the profile or the project's saved repairs.

// The states of a diagnosed check.
const (
	StateReady      = "ready"
	StateRepairable = "repairable"
	StateOperator   = "operator"
	StateCode       = "code"
)

// diagnosisKey is the setup file's key for the last diagnosis.
const diagnosisKey = "diagnosis"

// CheckDiagnosis is one check's diagnosis.
type CheckDiagnosis struct {
	ID       string `json:"id"`
	Required bool   `json:"required"`
	State    string `json:"state"`
	// Reason is one plain sentence, and Next what resolves it.
	Reason string `json:"reason"`
	Next   string `json:"next,omitempty"`
	// Repair is the ProdCaptain repair that makes a repairable check pass.
	Repair string `json:"repair,omitempty"`
}

// Diagnosis is what `setup --diagnose` found, and what `setup --review`
// shows until the next diagnosis.
type Diagnosis struct {
	At time.Time `json:"at"`
	// For is the blocked run whose own files were diagnosed, or "".
	For    string           `json:"for,omitempty"`
	Checks []CheckDiagnosis `json:"checks"`
	// Uncovered are the project's tests, CI and setup docs that no check
	// covers, each as a check to confirm once.
	Uncovered []ProposedCheck `json:"uncovered"`
}

// copyWorktree copies the files git knows of in worktree (tracked, and
// untracked but not ignored) into a new folder under ProdCaptain's home, and
// applies patch (the blocked run's saved patch) when it names one.
func copyWorktree(ctx context.Context, home, project, worktree, patch string) (string, error) {
	// Outside ProdCaptain's home: a check may not write a worktree that holds
	// the run state.
	dst, err := os.MkdirTemp("", lima.DiagnosisPrefix(project))
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(dst); err == nil {
		dst = real
	}
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard") // #nosec G204 -- fixed arguments
	cmd.Dir = worktree
	out, err := cmd.Output()
	if err != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("list the files of %s: %w", worktree, err)
	}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" {
			continue
		}
		if err := copyOne(filepath.Join(worktree, rel), filepath.Join(dst, rel)); err != nil {
			_ = os.RemoveAll(dst)
			return "", err
		}
	}
	// The check sandbox protects the checkout's Git metadata, so the copy has
	// some of its own, with the git state a run's worktree has: the files in
	// the index and a HEAD commit of them. A check that reads git state sees
	// the project's files, not an empty repository.
	gitIn := func(args ...string) error {
		c := exec.CommandContext(ctx, "git", append([]string{"-c", "user.name=prodcaptain", "-c", "user.email=prodcaptain@localhost",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...) // #nosec G204 -- fixed arguments
		c.Dir = dst
		if b, err := c.CombinedOutput(); err != nil {
			return fmt.Errorf("prepare the copy: %s", strings.TrimSpace(string(b)))
		}
		return nil
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "--allow-empty", "--no-verify", "-m", "the code as it is"}} {
		if err := gitIn(args...); err != nil {
			_ = os.RemoveAll(dst)
			return "", err
		}
	}
	if patch != "" {
		apply := exec.CommandContext(ctx, "git", "apply", "--whitespace=nowarn", patch) // #nosec G204 -- the run's own patch
		apply.Dir = dst
		if b, err := apply.CombinedOutput(); err != nil {
			_ = os.RemoveAll(dst)
			return "", fmt.Errorf("apply the run's saved patch on the copy: %s", strings.TrimSpace(string(b)))
		}
		// The run's files are in its index too.
		if err := gitIn("add", "-A"); err != nil {
			_ = os.RemoveAll(dst)
			return "", err
		}
	}
	return dst, nil
}

// copyOne copies the file or symbolic link src to dst; a path that is gone
// (a tracked file the worktree deleted) is skipped.
func copyOne(src, dst string) error {
	info, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	case info.IsDir():
		return nil // a submodule's folder: not copied
	}
	data, err := os.ReadFile(src) // #nosec G304 -- the project's own file
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, info.Mode().Perm()|0o600)
}

// DiagnoseOptions is what Diagnose needs beyond the profile.
type DiagnoseOptions struct {
	Home    string
	Profile *profile.Profile
	// Worktree is the project's checkout.
	Worktree string
	// For and RunDir name a blocked run whose own files are diagnosed: its
	// saved patch, when it has one, is applied on the copy.
	For    string
	RunDir string
	// Progress, when set, is told each check before it runs: its ID, and
	// that it is the n-th of of (#350).
	Progress func(check string, n, of int)
}

// Diagnose runs each check of the profile on a copy of the code and says
// what each needs. It saves the diagnosis as the last known one.
func (r Runner) Diagnose(ctx context.Context, o DiagnoseOptions) (Diagnosis, error) {
	d, err := r.diagnoseSome(ctx, o, nil)
	if err != nil {
		return Diagnosis{}, err
	}
	return d, saveDiagnosis(o.Home, o.Profile.ID, d)
}

func saveDiagnosis(home, project string, d Diagnosis) error {
	return updateSetup(home, project, func(f *setupFile) {
		if raw, err := json.Marshal(d); err == nil {
			f.Other[diagnosisKey] = raw
		}
	})
}

// diagnoseSome diagnoses the checks named in only, or every check when it is
// nil, without saving the result.
func (r Runner) diagnoseSome(ctx context.Context, o DiagnoseOptions, only []string) (d Diagnosis, err error) {
	list, err := o.Profile.Checks()
	if err != nil {
		return Diagnosis{}, err
	}
	perm, err := o.Profile.Permissions()
	if err != nil {
		return Diagnosis{}, err
	}
	patch := ""
	if o.RunDir != "" {
		p := filepath.Join(o.RunDir, pendingDir, pendingPatch)
		if _, err := os.Stat(p); err == nil {
			patch = p
		}
	}
	dir, err := copyWorktree(ctx, o.Home, o.Profile.ID, o.Worktree, patch)
	if err != nil {
		return Diagnosis{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	plan, err := prepare.Detect(dir, prepare.Options{})
	if err != nil {
		return Diagnosis{}, err
	}
	selected := func(c profile.Check) bool {
		return c.NotApplicableReason == nil && (only == nil || slices.Contains(only, c.ID))
	}
	env, closeEnv, err := r.openDiagEnv(o, dir, list, selected)
	if err != nil {
		return Diagnosis{}, err
	}
	defer func() {
		if closeErr := closeEnv(); closeErr != nil {
			d, err = Diagnosis{}, errors.Join(err, closeErr)
		}
	}()
	d = Diagnosis{At: time.Now().UTC(), For: o.For, Checks: []CheckDiagnosis{}}
	of := 0
	for _, c := range list {
		if selected(c) {
			of++
		}
	}
	for _, c := range list {
		if !selected(c) {
			continue
		}
		// Stopped (`setup --stop`): no check counts, and nothing is saved.
		if err := ctx.Err(); err != nil {
			return Diagnosis{}, err
		}
		if o.Progress != nil {
			o.Progress(c.ID, len(d.Checks)+1, of)
		}
		cd, err := r.diagnoseOne(ctx, o, dir, plan, perm, env, c)
		if err != nil {
			return Diagnosis{}, err
		}
		if cd.State != StateCode {
			// The kept output is only ever what a code failure reported.
			_ = os.Remove(outputPath(o.Home, o.Profile.ID, c.ID))
		}
		d.Checks = append(d.Checks, cd)
	}
	if err := ctx.Err(); err != nil {
		return Diagnosis{}, err
	}
	d.Uncovered = Uncovered(o.Worktree, list, tasksOf(o.Profile))
	return d, nil
}

// tasksOf are the profile's tasks, none when it can't be read.
func tasksOf(p *profile.Profile) []profile.Task {
	tasks, err := p.Tasks()
	if err != nil {
		return nil
	}
	return tasks
}

// outputPath is where a diagnosis keeps the output of a check that fails
// because of the project's code, so the operator can read what it reports.
// The last diagnosis of a check that found anything else removes it.
func outputPath(home, project, check string) string {
	return filepath.Join(home, "setup", "output", project, check+".out")
}

// keepOutput copies a check's output from the diagnosis's scratch folder to
// its outputPath, in place of the last one, and returns that path, or ""
// when it can't be kept.
func keepOutput(o DiagnoseOptions, check, from string) string {
	to := outputPath(o.Home, o.Profile.ID, check)
	data, err := os.ReadFile(from) // #nosec G304 -- the diagnosis's own file
	if err != nil || os.MkdirAll(filepath.Dir(to), 0o700) != nil || os.WriteFile(to, data, 0o600) != nil {
		_ = os.Remove(to) // never an earlier diagnosis's output in its place
		return ""
	}
	return to
}

// fixReported is the next action of a check that fails because of the
// project's code, whose output is kept at path.
func fixReported(path string) string {
	if path == "" {
		return "fix what the check reports; a run's repair turn does it"
	}
	return "fix what the check reports in " + path + "; a run's repair turn does it"
}

// diagnoseOne diagnoses check c on the copy in dir.
func (r Runner) diagnoseOne(ctx context.Context, o DiagnoseOptions, dir string, plan prepare.Plan, perm profile.Permissions, env *diagEnv, c profile.Check) (CheckDiagnosis, error) {
	cd := CheckDiagnosis{ID: c.ID, Required: c.Required}
	if ref := permissionRefusal(perm, c); ref != nil {
		// What the project doesn't allow is never used, nor tried (J1.8).
		cd.State, cd.Reason, cd.Next = StateOperator, ref.Reason, ref.Next
		return cd, nil
	}
	if c.Runtime || len(c.Devices) > 0 {
		return r.diagnoseInRunEnvironment(ctx, o, dir, env, c, cd)
	}
	spec, err := r.specFor(ctx, o.Home, o.Profile.ID, dir, c, false)
	if errors.Is(err, ErrSandboxUnavailable) {
		cd.State = StateOperator
		cd.Reason = "the check sandbox can't run here, so no check can"
		cd.Next = sandbox.UnavailableFix
		return cd, nil
	}
	if err != nil {
		return cd, err
	}
	spec = applySaved(ctx, o.Home, o.Profile.ID, c, spec)
	out, err := os.CreateTemp(filepath.Dir(dir), "diagnose-*.out")
	if err != nil {
		return cd, err
	}
	outPath := out.Name()
	_ = out.Close()
	defer func() { _ = os.Remove(outPath) }()
	got, err := r.runOne(ctx, spec, c, outPath)
	if err != nil {
		if ctx.Err() != nil {
			return cd, ctx.Err()
		}
		cd.State = StateOperator
		cd.Reason = "the check couldn't start: " + err.Error()
		cd.Next = "run `prodcaptain doctor`"
		return cd, nil
	}
	if got.status == StatusPass {
		cd.State = StateReady
		cd.Reason = "it passes on the code as it is"
		return cd, nil
	}
	output := tail(outPath)
	if got.class.Class != ClassSetup {
		return codeFailure(o, c, outPath, cd, got.class.Why), nil
	}
	return r.setupFailure(ctx, o, dir, plan, perm, c, spec, outPath, output, got, cd)
}

// codeFailure is check c failing because of the project's code, for why,
// with its output in outPath kept for the operator.
func codeFailure(o DiagnoseOptions, c profile.Check, outPath string, cd CheckDiagnosis, why string) CheckDiagnosis {
	cd.State = StateCode
	cd.Reason = "it fails because of the project's code: " + why
	cd.Next = fixReported(keepOutput(o, c.ID, outPath))
	return cd
}

// setupFailure says what a check that failed with a setup class needs: a
// repair of ProdCaptain's only when the repair, tried on the copy, makes the
// check pass; else the operator.
func (r Runner) setupFailure(ctx context.Context, o DiagnoseOptions, dir string, plan prepare.Plan, perm profile.Permissions, c profile.Check,
	spec sandbox.Spec, outPath, output string, got ran, cd CheckDiagnosis) (CheckDiagnosis, error) {
	env := repairEnv{worktree: dir, checkHome: spec.CheckHome, check: c, ignored: ignoredIn(ctx, dir)}
	for _, d := range repairDefs {
		if d.id == freshEnvironment || !d.match(output) {
			continue
		}
		res, err := d.apply(env)
		if err != nil || !res.changed {
			continue
		}
		again := spec
		again.Env = append(slices.Clone(spec.Env), res.env...)
		second, err := r.runOne(ctx, again, c, outPath)
		if err == nil && second.status == StatusPass {
			cd.State = StateRepairable
			cd.Repair = d.id
			cd.Reason = got.class.Why + "; ProdCaptain's repair " + d.id + " makes it pass"
			cd.Next = "`prodcaptain setup --fix` makes the repair"
			return cd, nil
		}
	}
	network := networkFailure(output) && !c.Network
	if network && !slices.ContainsFunc(strings.Split(strings.ToLower(output), "\n"), networkRefused) {
		// As a run settles it: only a network the sandbox refused the check
		// itself is the operator's; a quoted network error is the code's.
		return codeFailure(o, c, outPath, cd, "its output shows a network error, but nothing the sandbox refused it, and no repair made it pass"), nil
	}
	cd.State = StateOperator
	cd.Reason = "it couldn't run properly because of its environment: " + got.class.Why
	switch {
	case len(plan.Requirements) > 0:
		cd.Reason = plan.Requirements[0]
	case network:
		cd.Next = NetworkHint
	case !perm.Downloads && hasDownloadStep(plan):
		cd.Reason = "it needs a download, which this project doesn't allow yet"
		cd.Next = "allow downloads with `prodcaptain setup --allow=downloads`"
	}
	if cd.Next == "" {
		cd.Next = "ProdCaptain has no repair for it: " + got.next
	}
	return cd, nil
}

func hasDownloadStep(p prepare.Plan) bool {
	return slices.ContainsFunc(p.Steps, func(s prepare.Step) bool { return s.Download })
}

// ReadDiagnosis is the project's last diagnosis, nil when none was made.
func ReadDiagnosis(home, project string) (*Diagnosis, error) {
	f, err := readSetup(SetupPath(home, project))
	if err != nil {
		return nil, err
	}
	raw, ok := f.Other[diagnosisKey]
	if !ok {
		return nil, nil
	}
	var d Diagnosis
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, nil // an unreadable record is no last result
	}
	return &d, nil
}

// SavedRepair is a repair that worked, as the review shows it.
type SavedRepair struct {
	ID       string    `json:"id"`
	Run      string    `json:"run"`
	At       time.Time `json:"at"`
	Versions string    `json:"versions,omitempty"`
	Text     string    `json:"text"`
}

// repairText says in plain words what each shipped repair does.
var repairText = map[string]string{
	"stale-build-files": "removed build files git ignores that were made for another folder",
	"temp-folder":       "pointed the tools' temporary files at the project's check home",
}

// ReadRepairs are the repairs saved for the project, by ID.
func ReadRepairs(home, project string) []SavedRepair {
	var out []SavedRepair
	for id, s := range readSaved(home, project) {
		text := repairText[id]
		if text == "" {
			text = "repaired its environment"
		}
		out = append(out, SavedRepair{ID: id, Run: s.Run, At: s.At, Versions: s.Versions, Text: text})
	}
	slices.SortFunc(out, func(a, b SavedRepair) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// UndoRepair forgets a saved repair: the next run works it out again. It
// reports whether the project had it.
func UndoRepair(home, project, id string) (bool, error) {
	had := false
	err := updateRepairs(home, project, func(m map[string]savedRepair) {
		_, had = m[id]
		delete(m, id)
	})
	return had, err
}

// Worked is something ProdCaptain worked out, and from where.
type Worked struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

// WorkedOut is what ProdCaptain worked out the project's checks need, from
// the repository's own files. It reads files only and runs nothing.
func WorkedOut(worktree string) ([]Worked, error) {
	plan, err := prepare.Detect(worktree, prepare.Options{})
	if err != nil {
		return nil, err
	}
	out := []Worked{}
	for _, n := range plan.Needs {
		t := n.Tool
		if n.Version != "" {
			t += " " + n.Version
		}
		out = append(out, Worked{Text: t, Source: n.Source})
	}
	for _, s := range plan.Steps {
		out = append(out, Worked{Text: "prepare with `" + s.Command + "`", Source: "the project's own documented command"})
	}
	return out, nil
}
