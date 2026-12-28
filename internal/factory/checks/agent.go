package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// Agent runs the check id for the agent of the run that holds the claim of
// the worktree holding dir: `prodcaptain check <id>` (J3.4). It runs in the
// check sandbox, always with no network (brief, Security), and its record,
// <run>/agent-checks/<id>.json, says delivery_evidence: false, as only
// checks.run certifies. It returns the record and its path.
//
// It refuses inside the check sandbox, which can't nest, where no run holds
// the worktree, and where the check's own profile can't be applied, with an
// error wrapping ErrSandboxUnavailable: that is never the check's failure.
// The check can't read the checkout's git metadata.
func (r Runner) Agent(ctx context.Context, dir, id string) (AgentRecord, string, error) {
	if r.getenv(sandbox.EnvInSandbox) != "" {
		return AgentRecord{}, "", errors.New("prodcaptain check can't run inside the check sandbox, as the sandbox can't nest")
	}
	home, err := r.home()
	if err != nil {
		return AgentRecord{}, "", err
	}
	top, err := profile.Toplevel(dir)
	if err != nil {
		return AgentRecord{}, "", fmt.Errorf("prodcaptain check runs in a run's worktree, and %s is in no git checkout: %w", dir, err)
	}
	gitDir, err := claim.GitDir(top)
	if err != nil {
		return AgentRecord{}, "", err
	}
	owner, err := claim.Holder(gitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return AgentRecord{}, "", fmt.Errorf("no run holds the worktree %s: prodcaptain check runs only during a run's edit step", top)
	}
	if err != nil {
		return AgentRecord{}, "", err
	}
	// A milestone run edits nothing itself: the edit step is its child's,
	// which works under the claim the milestone run lent it (claim.Lend).
	worker := owner.RunID
	if owner.Child != "" {
		worker = owner.Child
	}
	runDir, err := runs.Find(home, worker)
	if err != nil {
		return AgentRecord{}, "", fmt.Errorf("the run %s that works in the worktree %s: %w", worker, top, err)
	}
	p, list, err := project(home, runDir)
	if err != nil {
		return AgentRecord{}, "", err
	}
	c, err := checkByID(list, id)
	if err != nil {
		return AgentRecord{}, "", err
	}
	if c.Runtime {
		return AgentRecord{}, "", fmt.Errorf("the check %s runs in the project's VM, which only the run's check service reaches: %w", c.ID, ErrNoService)
	}
	if len(c.Devices) > 0 {
		return AgentRecord{}, "", fmt.Errorf("the check %s uses test devices, which only the run's check service reaches: %w", c.ID, ErrNoService)
	}
	folder := filepath.Join(runDir, AgentDir)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return AgentRecord{}, "", err
	}
	rec := AgentRecord{ID: c.ID, Command: c.Command, Status: StatusNotApplicable, RanAt: time.Now().UTC()}
	if c.NotApplicableReason == nil {
		c.Network = false
		spec, err := r.specFor(ctx, home, p.ID, top, c, true)
		if errors.Is(err, ErrSandboxUnavailable) {
			return AgentRecord{}, "", fmt.Errorf("%w; %s", err, sandbox.UnavailableFix)
		}
		if err != nil {
			return AgentRecord{}, "", err
		}
		outPath := filepath.Join(folder, c.ID+".out")
		got, err := r.runOne(ctx, spec, c, outPath)
		if err != nil {
			return AgentRecord{}, "", err
		}
		rec.Status, rec.Exit, rec.DurationMS, rec.OutputPath, rec.Next = got.status, got.exit, got.duration, &outPath, got.next
		if rec.Next == NetworkHint {
			rec.Next += "; an agent's check never has the network, so leave this check to the factory's checks"
		}
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return AgentRecord{}, "", err
	}
	path := filepath.Join(folder, c.ID+".json")
	return rec, path, writeJSON(path, append(data, '\n'))
}
