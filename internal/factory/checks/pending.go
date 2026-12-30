package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rogpeppe/go-internal/lockedfile"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// A pending delivery (#332; J3.5, J5.11): a required check that can't run
// commits nothing and opens no pull request. The run saves its patch in
// pending/ of its folder, cleans the worktree and releases its claim, so the
// project's next run isn't stopped, records an outstanding requirement in the
// project's setup file and parks as blocked. Once the requirement is met,
// resume runs checks.run again: it restores the patch first, on the base as
// it is now, and every required check runs again on that tree. Nothing is
// implemented again.

// The files of a run's pending delivery.
const (
	pendingDir    = "pending"
	pendingRecord = "pending.json"
	pendingPatch  = "patch.diff"
	pendingDone   = "restored.json"
)

// pending is pending/pending.json: what the run needs to continue.
type pending struct {
	Check    string    `json:"check"`
	Reason   string    `json:"reason"`
	Head     string    `json:"head"`
	Branch   string    `json:"branch,omitempty"`
	BaseHead string    `json:"base_head,omitempty"`
	Patch    bool      `json:"patch"`
	SavedAt  time.Time `json:"saved_at"`
	// Git is where git was, and HEAD's reflog, when the patch was saved: the
	// guard of the step that edited tells its own save and restore from an
	// agent's move of git by them.
	Git *parkedGit `json:"git,omitempty"`
}

// parkedGit is the git state a pending delivery was saved at.
type parkedGit struct {
	guard.Position
	Log guard.HeadLog `json:"head_log"`
}

// Requirement is one outstanding requirement of a project: something only
// the operator can provide, in one plain sentence, with the deliveries that
// wait for it. Permission is the permission it is about, a flat ID of
// profile.PermissionIDs: for a permission's failed trial, the permission
// tried, and for a need of a permission the profile doesn't give, the one it
// asks for; "" for any other.
type Requirement struct {
	Text       string     `json:"text"`
	Check      string     `json:"check"`
	Permission string     `json:"permission,omitempty"`
	Deliveries []Delivery `json:"deliveries"`
}

// Delivery is a pending delivery: a run whose patch is saved.
type Delivery struct {
	Run   string    `json:"run"`
	Issue string    `json:"issue,omitempty"`
	Since time.Time `json:"since"`
}

// setupFile is ~/.prodcaptain/setup/<project>.json. Its other keys, the
// repairs, are kept as they are.
type setupFile struct {
	Requirements []Requirement
	Other        map[string]json.RawMessage
}

// SetupPath is the setup file of a project.
func SetupPath(home, project string) string {
	return filepath.Join(home, "setup", project+".json")
}

// ReadRequirements are the outstanding requirements of the project, none
// when its setup file doesn't exist.
func ReadRequirements(home, project string) ([]Requirement, error) {
	f, err := readSetup(SetupPath(home, project))
	return f.Requirements, err
}

func readSetup(path string) (setupFile, error) {
	f := setupFile{Requirements: []Requirement{}, Other: map[string]json.RawMessage{}}
	data, err := os.ReadFile(path) // #nosec G304 -- ProdCaptain's own home
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(data, &f.Other); err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	if raw, ok := f.Other["requirements"]; ok {
		if err := json.Unmarshal(raw, &f.Requirements); err != nil {
			return f, fmt.Errorf("%s: %w", path, err)
		}
	}
	delete(f.Other, "version")
	delete(f.Other, "requirements")
	if f.Requirements == nil {
		f.Requirements = []Requirement{}
	}
	return f, nil
}

// updateSetup changes the project's setup file under a lock, atomically.
func updateSetup(home, project string, change func(*setupFile)) error {
	path := SetupPath(home, project)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	unlock, err := lockedfile.MutexAt(path + ".lock").Lock()
	if err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}
	defer unlock()
	f, err := readSetup(path)
	if err != nil {
		return err
	}
	change(&f)
	doc := map[string]any{}
	for k, v := range f.Other {
		doc[k] = v
	}
	doc["version"], doc["requirements"] = 1, f.Requirements
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return stateio.WriteFileDurable(path, append(data, '\n'))
}

// oneSentence is the requirement's text: one plain sentence.
func oneSentence(reason, next string) string {
	reason = strings.TrimRight(strings.Join(strings.Fields(reason), " "), ".;: ")
	next = strings.TrimRight(strings.Join(strings.Fields(next), " "), ".;: ")
	if next == "" {
		return reason + "."
	}
	return reason + "; " + next + "."
}

// record notes the delivery of a run under the requirement, once.
func record(home, project string, req Requirement, d Delivery) error {
	return updateSetup(home, project, func(f *setupFile) {
		i := slices.IndexFunc(f.Requirements, func(r Requirement) bool { return r.Text == req.Text && r.Check == req.Check })
		if i < 0 {
			req.Deliveries = nil
			f.Requirements = append(f.Requirements, req)
			i = len(f.Requirements) - 1
		}
		r := &f.Requirements[i]
		if !slices.ContainsFunc(r.Deliveries, func(x Delivery) bool { return x.Run == d.Run }) {
			r.Deliveries = append(r.Deliveries, d)
		}
	})
}

// RecordNeed records that the run of d waits for q, an outstanding
// requirement of the project, once.
func RecordNeed(home, project string, q Requirement, d Delivery) error {
	return record(home, project, q, d)
}

// ForgetNeed removes the run's delivery from the project's requirements of
// check, and such a requirement nothing waits for any more. It writes
// nothing when none of them holds the run.
func ForgetNeed(home, project, check, run string) error {
	list, err := ReadRequirements(home, project)
	if err != nil {
		return err
	}
	holds := func(q Requirement) bool {
		return q.Check == check && slices.ContainsFunc(q.Deliveries, func(d Delivery) bool { return d.Run == run })
	}
	if !slices.ContainsFunc(list, holds) {
		return nil
	}
	return updateSetup(home, project, func(f *setupFile) {
		kept := []Requirement{}
		for _, q := range f.Requirements {
			if holds(q) {
				q.Deliveries = slices.DeleteFunc(slices.Clone(q.Deliveries), func(d Delivery) bool { return d.Run == run })
				if len(q.Deliveries) == 0 {
					continue
				}
			}
			kept = append(kept, q)
		}
		f.Requirements = kept
	})
}

// forget removes the run's delivery from every requirement, and a
// requirement nothing waits for.
func forget(home, project, run string) error {
	return updateSetup(home, project, func(f *setupFile) {
		kept := []Requirement{}
		for _, r := range f.Requirements {
			r.Deliveries = slices.DeleteFunc(slices.Clone(r.Deliveries), func(d Delivery) bool { return d.Run == run })
			if len(r.Deliveries) > 0 || r.Check == prepareCheck || r.Check == permissionsCheck {
				kept = append(kept, r)
			}
		}
		f.Requirements = kept
	})
}

func gitIn(dir string, env ...string) gitx.Repo {
	r := gitx.Repo{Dir: dir, NoHooks: true}
	if len(env) > 0 {
		r.Env = append(os.Environ(), env...)
	}
	return r
}

// parkPending parks the run on the required check that can't run, keeping
// its patch. A patch it can't save safely stays in the worktree, as the park
// did before, and the reason says so.
func (r Runner) parkPending(ctx context.Context, in steps.Input, home, project, check string, ref *lima.Refusal) (steps.Result, error) {
	park := func(extra string) steps.Result {
		return steps.Result{Outcome: steps.Blocked(ref.Reason+extra, ref.Next+"; then `prodcaptain resume "+in.RunID()+"`")}
	}
	dir := filepath.Join(in.RunDir, pendingDir)
	saved, err := savePatch(ctx, in, dir, check, ref.Reason)
	if err != nil {
		return park("; its patch could not be saved away (" + err.Error() + "), so it stays in the worktree"), nil
	}
	d := Delivery{Run: in.RunID(), Since: time.Now().UTC()}
	if run, err := runs.ReadRun(in.RunDir); err == nil {
		d.Issue = run.Params["issue"]
	}
	if err := record(home, project, Requirement{Text: oneSentence(ref.Reason, ref.Next), Check: check}, d); err != nil {
		return steps.Result{}, err
	}
	if saved {
		if _, err := claim.ReleaseFor(in); err != nil {
			return steps.Result{}, err
		}
	}
	return park("; the delivery is pending: nothing is committed and no pull request opens, and the patch is kept"), nil
}

// parkedGitOf is where git is in root, for the pending record.
func parkedGitOf(ctx context.Context, root string) (*parkedGit, error) {
	position, err := guard.Where(ctx, root)
	if err != nil {
		return nil, err
	}
	log, err := guard.ReadHeadLog(ctx, root)
	if err != nil {
		return nil, err
	}
	return &parkedGit{Position: position, Log: log}, nil
}

// savePatch saves the worktree's changes in dir, checks the patch applies to
// HEAD, and only then cleans the worktree. It reports whether it cleaned it.
func savePatch(ctx context.Context, in steps.Input, dir, check, reason string) (bool, error) {
	repo := gitIn(in.ProjectRoot)
	head, err := repo.Run(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false, err
	}
	head = strings.TrimSpace(head)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	idx := filepath.Join(dir, "index.tmp")
	defer func() { _ = os.Remove(idx) }()
	tmp := gitIn(in.ProjectRoot, "GIT_INDEX_FILE="+idx)
	for _, args := range [][]string{{"read-tree", "HEAD"}, {"add", "-A"}} {
		if _, err := tmp.Run(ctx, args...); err != nil {
			return false, err
		}
	}
	patch, err := tmp.Run(ctx, "diff", "--cached", "--binary", "--full-index", "--no-ext-diff", "HEAD")
	if err != nil {
		return false, err
	}
	rec := pending{Check: check, Reason: reason, Head: head, Patch: patch != "", SavedAt: time.Now().UTC()}
	if b, err := repo.Run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		rec.Branch = strings.TrimSpace(b)
	}
	if base := BaseBranch(in.RunDir); base != "" {
		if b, err := repo.Run(ctx, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base+"^{commit}"); err == nil {
			rec.BaseHead = strings.TrimSpace(b)
		}
	}
	if rec.Patch {
		if rec.Git, err = parkedGitOf(ctx, in.ProjectRoot); err != nil {
			return false, err
		}
		if err := stateio.WriteFileDurable(filepath.Join(dir, pendingPatch), []byte(patch)); err != nil {
			return false, err
		}
		// It must apply to HEAD as it is, before anything is cleaned.
		if _, err := tmp.Run(ctx, "read-tree", "HEAD"); err != nil {
			return false, err
		}
		if _, err := tmp.Run(ctx, "apply", "--cached", "--check", filepath.Join(dir, pendingPatch)); err != nil {
			return false, fmt.Errorf("the saved patch does not apply: %w", err)
		}
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return false, err
	}
	_ = os.Remove(filepath.Join(dir, pendingDone))
	if err := stateio.WriteFileDurable(filepath.Join(dir, pendingRecord), append(data, '\n')); err != nil {
		return false, err
	}
	if !rec.Patch {
		return false, nil
	}
	if _, err := repo.Write(ctx, "reset", "--hard", "--quiet", "HEAD"); err != nil {
		return false, err
	}
	// Untracked files only; ignored ones stay.
	if _, err := repo.Write(ctx, "clean", "-fdq"); err != nil {
		return false, err
	}
	return true, nil
}

// restorePending restores the patch a pending delivery saved, when the run
// has one: it takes the worktree claim, goes back to the run's branch, brings
// the branch up to the base as it is now when the base moved, and applies the
// patch. done is true with a blocked result when it can't; the patch is kept.
func (r Runner) restorePending(ctx context.Context, in steps.Input, home, project string) (res steps.Result, done bool, err error) {
	dir := filepath.Join(in.RunDir, pendingDir)
	data, err := os.ReadFile(filepath.Join(dir, pendingRecord)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{}, false, nil
	}
	if err != nil {
		return steps.Result{}, false, err
	}
	var rec pending
	if err := json.Unmarshal(data, &rec); err != nil {
		return steps.Result{}, false, fmt.Errorf("%s: %w", filepath.Join(dir, pendingRecord), err)
	}
	stop := func(reason, next string) (steps.Result, bool, error) {
		return steps.Result{Outcome: steps.Blocked(reason, next+"; then `prodcaptain resume "+in.RunID()+"`")}, true, nil
	}
	if rec.Patch {
		taken, err := claim.TakeFor(ctx, in)
		if err != nil || taken.Outcome.Status != steps.StatusOK {
			return taken, err == nil, err
		}
		repo := gitIn(in.ProjectRoot)
		status, err := repo.Run(ctx, "status", "--porcelain", "--untracked-files=all")
		if err != nil {
			return steps.Result{}, false, err
		}
		if strings.TrimSpace(status) != "" {
			return stop("the pending delivery's patch can't be restored: the worktree has changes of its own",
				"save or discard them (`prodcaptain recover "+in.RunID()+"` saves them); the patch stays in "+dir)
		}
		if err := r.switchTo(ctx, in, repo, rec); err != nil {
			return stop("the pending delivery's branch can't be restored: "+err.Error(), "fix what git reports in "+in.ProjectRoot+"; the patch stays in "+dir)
		}
		patch := filepath.Join(dir, pendingPatch)
		if _, err := repo.Run(ctx, "apply", "--check", patch); err != nil {
			// The base moved: apply it with a three-way merge.
			if _, err := repo.Write(ctx, "apply", "--3way", patch); err != nil {
				_, _ = repo.Write(ctx, "reset", "--hard", "--quiet", "HEAD")
				_, _ = repo.Write(ctx, "clean", "-fdq")
				return stop("the pending delivery's patch conflicts with the base branch as it is now: "+err.Error(),
					"apply "+patch+" by hand and resolve it, or discard the run; the patch stays in "+dir)
			}
			_, _ = repo.Write(ctx, "reset", "--quiet")
		} else if _, err := repo.Write(ctx, "apply", patch); err != nil {
			return steps.Result{}, false, err
		}
		if rec.Git != nil {
			// The save and this restore are ProdCaptain's own moves of git.
			if err := guard.Accept(ctx, in.RunDir, in.ProjectRoot, rec.Git.Position, rec.Git.Log); err != nil {
				return steps.Result{}, false, err
			}
		}
	}
	if err := os.Rename(filepath.Join(dir, pendingRecord), filepath.Join(dir, pendingDone)); err != nil {
		return steps.Result{}, false, err
	}
	return steps.Result{}, false, forget(home, project, in.RunID())
}

// switchTo goes back to the run's branch, and, when the base moved and the
// branch holds no commit of its own, to the base as it is now.
func (r Runner) switchTo(ctx context.Context, in steps.Input, repo gitx.Repo, rec pending) error {
	cur, _ := repo.Run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	switch {
	case rec.Branch != "" && strings.TrimSpace(cur) != rec.Branch:
		if _, err := repo.Write(ctx, "switch", "--quiet", rec.Branch); err != nil {
			return err
		}
	case rec.Branch == "":
		if _, err := repo.Write(ctx, "switch", "--quiet", "--detach", rec.Head); err != nil {
			return err
		}
	}
	base := BaseBranch(in.RunDir)
	if base == "" || rec.BaseHead == "" {
		return nil
	}
	tracking := "refs/remotes/origin/" + base
	// A fetch that fails leaves the base as it was last fetched.
	_, _ = repo.Write(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":"+tracking)
	now, err := repo.Run(ctx, "rev-parse", "--verify", "--quiet", tracking+"^{commit}")
	if err != nil {
		return nil
	}
	now = strings.TrimSpace(now)
	head, err := repo.Run(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if now == rec.BaseHead || strings.TrimSpace(head) != rec.Head {
		return nil
	}
	if rec.Head != rec.BaseHead {
		// The branch holds commits of its own: a reset would drop them.
		return fmt.Errorf("the base branch moved and the run's branch holds commits of its own, which a move to the new base would drop; rebase or merge %s into %s by hand", base, rec.Branch)
	}
	_, err = repo.Write(ctx, "reset", "--hard", "--quiet", now)
	return err
}
