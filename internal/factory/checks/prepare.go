package checks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/factory/prepare"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/steps"
)

// Preparation (#348; #332, J3.5): before the checks, the run works out the
// tools and versions they need from the repository's lockfiles, toolchain
// files, CI and docs, and prepares them in ProdCaptain's folders for the
// project: a step runs in the check sandbox with the network its downloads
// need, HOME at the project's check home, so what it fetches stays there.
// The checks keep their own network and sandbox limits. A step needs the
// project's downloads permission; a step that fails or is not allowed never
// stops the run here, since the check that needs it then reports its own
// result, and a check that didn't run is never a pass.

// prepareCheck is the Check of the requirements preparation records.
const prepareCheck = "prepare"

// prepareKey is the setup file's key for what was prepared.
const prepareKey = "prepared"

// prepareTimeoutS is how long one step may run.
const prepareTimeoutS = 1200

// prepared is one step's record: what it ran against, and for which run.
type prepared struct {
	Fingerprint string    `json:"fingerprint"`
	Versions    string    `json:"versions"`
	Run         string    `json:"run"`
	At          time.Time `json:"at"`
}

// PrepareReport is prepare/prepare.json of the run's folder.
type PrepareReport struct {
	Needs        []prepare.Need `json:"needs"`
	Steps        []StepReport   `json:"steps"`
	Requirements []string       `json:"requirements"`
}

// StepReport is how one step ended: "ran", "current" (already prepared),
// "failed", "not allowed" (no downloads permission) or "skipped".
type StepReport struct {
	ID      string `json:"id"`
	Command string `json:"command"`
	Status  string `json:"status"`
	Output  string `json:"output,omitempty"`
}

// prepare prepares the worktree for the checks. When ranAny is not nil, it
// says whether any step ran this time: a repair that changed something.
func (r Runner) prepare(ctx context.Context, in steps.Input, home string, p *profile.Profile, ranAny *bool) error {
	perm, err := p.Permissions()
	if err != nil {
		return err
	}
	worktree := in.ProjectRoot
	plan, err := prepare.Detect(worktree, prepare.Options{Ignored: func(rel string) bool {
		cmd := exec.CommandContext(ctx, "git", "check-ignore", "-q", "--", rel) // #nosec G204 -- fixed arguments
		cmd.Dir = worktree
		return cmd.Run() == nil
	}})
	if err != nil {
		return err
	}
	rep := PrepareReport{Needs: plan.Needs, Steps: []StepReport{}, Requirements: slices.Clone(plan.Requirements)}
	if rep.Needs == nil {
		rep.Needs = []prepare.Need{}
	}
	if rep.Requirements == nil {
		rep.Requirements = []string{}
	}
	versions := plan.Versions()
	setup, err := readSetup(SetupPath(home, p.ID))
	if err != nil {
		return err
	}
	var done map[string]prepared
	if raw, ok := setup.Other[prepareKey]; ok {
		_ = json.Unmarshal(raw, &done) // an unreadable record is worked out again
	}
	if done == nil {
		done = map[string]prepared{}
	}
	var spec sandbox.Spec
	specReady := false
	dir := filepath.Join(in.RunDir, "prepare")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	did := map[string]prepared{}
	for _, s := range plan.Steps {
		fp := prepare.Fingerprint(worktree, s, versions)
		sr := StepReport{ID: s.ID, Command: s.Command}
		if d, ok := done[s.ID]; ok && d.Fingerprint == fp && prepare.Current(worktree, s) {
			sr.Status = "current"
			rep.Steps = append(rep.Steps, sr)
			continue
		}
		if s.Download && !perm.Downloads {
			sr.Status = "not allowed"
			rep.Steps = append(rep.Steps, sr)
			rep.Requirements = append(rep.Requirements, "Allow downloads for "+p.ID+" (set permissions.downloads to true in its profile): "+
				"`"+s.Command+"` needs them, and nothing is downloaded without your permission.")
			continue
		}
		if !specReady {
			c := profile.Check{ID: "prepare", Network: true, TimeoutS: prepareTimeoutS}
			spec, err = r.specFor(ctx, home, p.ID, worktree, c, false)
			if errors.Is(err, ErrSandboxUnavailable) {
				// The checks report it, with its fix, as they always did.
				return r.recordPrepare(home, p.ID, rep, nil, in.RunDir)
			}
			if err != nil {
				return errors.Join(err, r.recordPrepare(home, p.ID, rep, did, in.RunDir))
			}
			specReady = true
		}
		out := filepath.Join(dir, s.ID+".out")
		got, err := r.runOne(ctx, spec, profile.Check{ID: "prepare-" + s.ID, Command: s.Command, Network: true, TimeoutS: prepareTimeoutS}, out)
		if err != nil {
			if ctx.Err() != nil {
				return errors.Join(ctx.Err(), r.recordPrepare(home, p.ID, rep, did, in.RunDir))
			}
			// A step that can't start has failed; the checks go on.
			_ = os.WriteFile(out, []byte(err.Error()+"\n"), 0o600)
			got = ran{status: StatusFail}
		}
		sr.Output = out
		if got.status != StatusPass {
			sr.Status = "failed"
			rep.Steps = append(rep.Steps, sr)
			continue
		}
		sr.Status = "ran"
		rep.Steps = append(rep.Steps, sr)
		did[s.ID] = prepared{Fingerprint: fp, Versions: versions, Run: in.RunID(), At: time.Now().UTC()}
	}
	if ranAny != nil {
		*ranAny = len(did) > 0
	}
	return r.recordPrepare(home, p.ID, rep, did, in.RunDir)
}

// settle is the step that handles a check that failed with a setup class
// (#354, #355): within RepairRounds of its own, never the check-repair
// budget, it repairs the environment (ProdCaptain's repairs, then preparing
// again), runs the check again, and keeps the setup class only when the
// repair changed the result. A repair that worked is saved for the project.
// Without a repair that did something, or when the check fails the same way
// after it, the failure is a code failure and the coding agent gets it.
func (r Runner) settle(ctx context.Context, in steps.Input, home string, p *profile.Profile, tr taskRunner, c profile.Check,
	tasks []profile.Task, spec sandbox.Spec, outPath string, first ran) (ran, error) {
	versions := versionsOf(ctx, in.ProjectRoot)
	env := repairEnv{worktree: in.ProjectRoot, checkHome: spec.CheckHome, check: c, ignored: ignoredIn(ctx, in.ProjectRoot)}
	cur := first
	var applied []string
	reran := false
	for round := 0; round < RepairRounds && cur.status == StatusFail && cur.class.Class == ClassSetup; round++ {
		output := tail(outPath)
		var did []string
		for _, d := range repairDefs {
			if slices.Contains(applied, d.id) || !d.match(output) {
				continue
			}
			if d.id == freshEnvironment && (len(did) > 0 || len(applied) > 0) {
				continue // the last resort, when nothing more specific applies
			}
			res, err := d.apply(env)
			if err != nil {
				return cur, err
			}
			if res.proposal != "" {
				if err := recordProposal(home, p.ID, Proposal{Check: c.ID, Text: res.proposal, From: c.Command, Command: res.command}); err != nil {
					return cur, err
				}
			}
			if !res.changed {
				continue
			}
			did = append(did, d.id)
			spec.Env = append(slices.Clone(spec.Env), res.env...)
			if d.id == freshEnvironment {
				// What was prepared in the check home is prepared again.
				if err := updateSetup(home, p.ID, func(f *setupFile) { delete(f.Other, prepareKey) }); err != nil {
					return cur, err
				}
			}
		}
		var prepared bool
		if err := r.prepare(ctx, in, home, p, &prepared); err != nil {
			return cur, err
		}
		if len(did) == 0 && !prepared {
			break
		}
		applied = append(applied, did...)
		before := cur.class
		reran = true
		again, err := r.certifyOne(ctx, tr, c, tasks, spec, outPath)
		if err != nil {
			return again, err
		}
		if again.status != StatusFail {
			save := slices.DeleteFunc(slices.Clone(applied), func(id string) bool { return id == freshEnvironment })
			if len(save) == 0 {
				return again, nil
			}
			err := updateRepairs(home, p.ID, func(m map[string]savedRepair) {
				for _, id := range save {
					m[id] = savedRepair{Versions: versions, Run: in.RunID(), At: time.Now().UTC()}
				}
			})
			return again, err
		}
		cur = again
		after := classifyOutput(tail(outPath), c.Network)
		if after.Class == ClassSetup && after.Why != before.Why {
			cur.class = after // another setup failure: the next round
			continue
		}
		cur.class = Classification{Class: ClassCode, Why: "the check failed after the repair with nothing new in its environment, so it is a code failure"}
	}
	if !reran {
		// Nothing was repaired: no diagnosis stands.
		cur.class = Stands(first.class, false, "", c.Network)
	}
	switch {
	case cur.status != StatusFail || cur.class.Class == ClassSetup:
	case !c.Network && networkFailure(tail(outPath)):
		// Only the operator can give the check the network: no repair here
		// can, and the generic action below would hide that.
		cur.next = NetworkHint
	default:
		cur.next = "read the check's output in " + outPath + " and fix what it reports"
	}
	return cur, nil
}

// recordPrepare writes the run's report and updates the project's setup
// file: each step that ran, and the requirements preparation found, each
// once and none left over from an earlier run.
func (r Runner) recordPrepare(home, project string, rep PrepareReport, did map[string]prepared, runDir string) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(runDir, "prepare", "prepare.json"), data); err != nil {
		return err
	}
	return updateSetup(home, project, func(f *setupFile) {
		done := map[string]prepared{}
		if raw, ok := f.Other[prepareKey]; ok {
			_ = json.Unmarshal(raw, &done)
		}
		for id, d := range did {
			done[id] = d
		}
		if raw, err := json.Marshal(done); err == nil {
			f.Other[prepareKey] = raw
		}
		kept := slices.DeleteFunc(slices.Clone(f.Requirements), func(q Requirement) bool { return q.Check == prepareCheck })
		for _, text := range rep.Requirements {
			text = strings.TrimSpace(text)
			kept = append(kept, Requirement{Text: text, Check: prepareCheck, Deliveries: []Delivery{}})
		}
		f.Requirements = kept
	})
}
