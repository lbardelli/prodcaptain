package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/gitx"
)

// Recovering the worktree (J5.10, #319): a run its checkout blocks, as a
// worktree that isn't clean at preflight, or an issue's branch another
// checkout is on, is recovered by `prodcaptain recover <run>`. It takes the
// worktree claim, saves each staged, unstaged and untracked change in the
// folder of the run that left them, cleans the checkout only once they are
// saved, frees the branch of a stale registration the operator confirmed
// removing, and resumes the run, which keeps its ID.

const (
	// ActionRecover recovers the worktree of a run it blocks (J5.10).
	ActionRecover = "recover"
	// ActionRemoveStale is ActionRecover once the operator confirmed removing
	// the stale registration that holds the run's branch.
	ActionRemoveStale = "remove_stale"
	// RecoveredDir is the folder of a run's recovered changes: one numbered
	// folder per save, recovered/<n>/.
	RecoveredDir = "recovered"
	// RecoveryFile is what one save holds, in recovered/<n>/.
	RecoveryFile = "recovery.json"
	// The patches of one save: the staged changes against HEAD, and the
	// unstaged and untracked ones against the staged.
	stagedPatch   = "staged.patch"
	unstagedPatch = "unstaged.patch"
)

// RecoverCommand is the command that recovers the worktree of run id.
func RecoverCommand(id string) string { return "prodcaptain recover " + id }

// Blocker is what a run's park records of the checkout that blocks it: the
// park's data, with recover set. A branch another checkout holds names the
// branch, the checkout and whether it is stale: its folder is gone.
type Blocker struct {
	Recover  bool   `json:"recover"`
	Branch   string `json:"branch,omitempty"`
	Checkout string `json:"checkout,omitempty"`
	Stale    bool   `json:"stale,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
}

// BlockerOf is what blocks the run, and whether its worktree does: a run
// parked as blocked whose park's data says so, or a failed run whose next
// action is to recover it, as a milestone run's worktree that can't be
// cleaned (J3b.2).
func BlockerOf(info Info) (Blocker, bool) {
	switch info.Status {
	case string(model.ParkBlocked):
		if info.Park == nil || info.Park.Data == nil {
			return Blocker{}, false
		}
		data, err := json.Marshal(info.Park.Data)
		if err != nil {
			return Blocker{}, false
		}
		var b Blocker
		if json.Unmarshal(data, &b) != nil || !b.Recover {
			return Blocker{}, false
		}
		return b, true
	case Failed:
		next := info.Next
		if info.Park != nil && next == "" {
			next = info.Park.Next
		}
		if strings.Contains(next, "`"+RecoverCommand(info.ID)+"`") {
			return Blocker{Recover: true}, true
		}
	}
	return Blocker{}, false
}

// RecoverOptions are what a recovery is given.
type RecoverOptions struct {
	// RemoveStale is the operator's confirmation that the stale registration
	// of a checkout whose folder is gone, which holds the run's branch, is
	// removed: only that one.
	RemoveStale bool
	// Owner is the folder of the run whose record says it left the changes,
	// as a milestone run's records the child it delivered; "" for none.
	Owner string
	// Launch is how the run resumes.
	Launch LaunchOptions
}

// Recovery is what a recovery did.
type Recovery struct {
	Info
	// Checkout is the worktree it recovered.
	Checkout string `json:"checkout"`
	// Saved are where the changes it cleaned are: the saves it made or
	// found from an earlier recovery.
	Saved []Saved `json:"saved"`
	// Removed is the stale registration it removed, the path git named it by.
	Removed string `json:"removed,omitempty"`
	// TookClaim is the run whose claim it took: one that is no longer live.
	TookClaim string `json:"took_claim,omitempty"`
}

// Saved is one save of a checkout's changes, in recovered/<n>/ of a run's
// folder.
type Saved struct {
	Dir string `json:"dir"`
	// Run is the run whose folder holds it.
	Run       string   `json:"run"`
	Staged    []string `json:"staged"`
	Unstaged  []string `json:"unstaged"`
	Untracked []string `json:"untracked"`
	// Restore are the commands that put the changes back, on a clean
	// checkout at Head.
	Restore []string `json:"restore"`
	// Earlier is true for a save an earlier recovery made, which this one
	// found and did not make again.
	Earlier bool `json:"earlier,omitempty"`
}

// recoveryRecord is recovery.json: one save, with what identifies each
// change, so a recovery run again finds the changes it already saved.
type recoveryRecord struct {
	// Run is the run recovered; Owner the run whose folder holds the save,
	// which left the changes, or the run recovered.
	Run      string    `json:"run"`
	Owner    string    `json:"owner"`
	Checkout string    `json:"checkout"`
	Head     string    `json:"head"`
	Branch   string    `json:"branch,omitempty"`
	SavedAt  time.Time `json:"saved_at"`
	// The paths of each kind of change.
	Staged    []string `json:"staged"`
	Unstaged  []string `json:"unstaged"`
	Untracked []string `json:"untracked"`
	// Index and Worktree are each changed path's mode and object ID against
	// HEAD, in the index and in the worktree, untracked files included.
	Index    map[string]string `json:"index"`
	Worktree map[string]string `json:"worktree"`
	Restore  []string          `json:"restore"`
}

// RecoverRefusal is a recovery that can't go on, with the operator's next
// action. Nothing it hadn't saved is cleaned.
type RecoverRefusal struct {
	Reason, Next string
	// Recovery is what it did before it stopped, when it saved or cleaned.
	Recovery *Recovery
}

func (e *RecoverRefusal) Error() string { return e.Reason }

// ErrRecovered refuses to resume a run whose changes a recovery of another
// run saved away: its incomplete step would go on without them.
var ErrRecovered = errors.New("the run's changes were saved away")

// Recover recovers the worktree of the run in dir (J5.10) and resumes it. It
// refuses a run its checkout doesn't block, one another live run's claim
// blocks, a live checkout on its branch, and a stale registration the
// operator didn't confirm removing: each with what to do. A resume that is
// refused is a *RecoverRefusal offering rerun, with what was saved.
func Recover(ctx context.Context, dir string, o RecoverOptions) (Recovery, error) {
	info, err := Status(dir)
	if err != nil {
		return Recovery{}, err
	}
	block, ok := BlockerOf(info)
	if !ok {
		return Recovery{Info: info}, &RecoverRefusal{
			Reason: fmt.Sprintf("run %s is %s, and its worktree doesn't block it: there is nothing to recover", info.ID, info.Status),
			Next:   "prodcaptain status " + info.ID}
	}
	rec, err := recoverLocked(ctx, info, block, o)
	if err != nil {
		var refused *RecoverRefusal
		if errors.As(err, &refused) && refused.Recovery == nil && (len(rec.Saved) > 0 || rec.Removed != "") {
			refused.Recovery = &rec
		}
		return rec, err
	}
	resumed, err := Resume(dir, o.Launch)
	if err != nil {
		why := err.Error()
		return rec, &RecoverRefusal{
			Reason:   fmt.Sprintf("the checkout %s is safe now, but run %s can't resume: %s", rec.Checkout, info.ID, why),
			Next:     fmt.Sprintf("prodcaptain rerun %s, which reuses the issue's branch, its commits and its pull request", info.ID),
			Recovery: &rec}
	}
	rec.Info = resumed
	return rec, nil
}

// recoverLocked is Recover up to the resume, under the run's lock, so no
// driver starts the run, and no other recovery of it runs, meanwhile.
func recoverLocked(ctx context.Context, info Info, block Blocker, o RecoverOptions) (Recovery, error) {
	rec := Recovery{Info: info, Saved: []Saved{}}
	active, err := runlock.Acquire(info.Dir)
	if err != nil {
		return rec, fmt.Errorf("lock the run: %w", err)
	}
	if active > 0 {
		return rec, fmt.Errorf("%w (PID %d)", ErrRunning, active)
	}
	defer runlock.Delete(info.Dir)
	// The run is as Status read it, under the lock.
	s, err := readSnapshot(info.Dir)
	if err != nil {
		return rec, err
	}
	if now := describe(info.Run, info.Dir, s); now.stamp != info.stamp {
		return rec, fmt.Errorf("run %s changed while the recovery started; run `%s` again", info.ID, RecoverCommand(info.ID))
	}
	git := gitx.Repo{Dir: info.Worktree, Env: append(os.Environ(), "LC_ALL=C"), NoHooks: true}
	top, err := git.Run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return rec, &RecoverRefusal{Reason: fmt.Sprintf("the worktree %s can't be read: %v", info.Worktree, err),
			Next: "make git work in " + info.Worktree + ", then `" + RecoverCommand(info.ID) + "`"}
	}
	rec.Checkout = strings.TrimSpace(top)
	git.Dir = rec.Checkout
	owner, took, err := takeClaim(info)
	if err != nil {
		return rec, err
	}
	rec.TookClaim = took
	if o.Owner != "" && owner == info.Dir {
		owner = o.Owner
	}
	if block.Branch != "" {
		removed, err := freeBranch(ctx, git, info, block.Branch, o.RemoveStale)
		if err != nil {
			return rec, err
		}
		rec.Removed = removed
	}
	saved, err := saveAndClean(ctx, git, info, owner)
	rec.Saved = saved
	if err == nil {
		// The checkout is clean: the claim taken over no longer says whose
		// changes it holds.
		err = forgetTook(info.Dir)
	}
	return rec, err
}

// tookFile, in recovered/ of the run recovered, records the run whose claim
// its recovery took over, and the folder its changes are saved in, until the
// checkout is clean: a recovery stopped and run again, which then holds the
// claim itself, still saves them in that folder.
const tookFile = "owner.json"

type tookRecord struct {
	Run   string `json:"run"`
	Owner string `json:"owner"`
}

func tookPath(dir string) string { return filepath.Join(dir, RecoveredDir, tookFile) }

// tookOver is the folder of the run whose changes the worktree holds, and
// that run, as the recovery of the run in dir recorded taking over its claim:
// dir and "" when it took none.
func tookOver(dir string) (owner, took string, err error) {
	data, err := os.ReadFile(tookPath(dir)) // #nosec G304 -- a run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return dir, "", nil
	}
	if err != nil {
		return "", "", err
	}
	var r tookRecord
	if err := json.Unmarshal(data, &r); err != nil || r.Run == "" || r.Owner == "" {
		return "", "", fmt.Errorf("%s doesn't name the run whose claim was taken over: %v", tookPath(dir), err)
	}
	return r.Owner, r.Run, nil
}

// forgetTook removes the record of a claim the recovery of the run in dir
// took over.
func forgetTook(dir string) error {
	if err := os.Remove(tookPath(dir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// takeClaim takes the worktree claim for the run info, and returns the folder
// of the run whose changes the worktree holds, by the claim: one that held it
// and is no longer live, whose claim it takes over, else info's own. It
// refuses while a live run holds it, or one that waits for the operator or
// that the operator stopped, naming it. A claim an earlier recovery of info
// took over, which stopped before the checkout was clean, keeps the run it
// took it from as the owner (tookOver).
func takeClaim(info Info) (owner, took string, err error) {
	gitDir, err := claim.GitDir(info.Worktree)
	if err != nil {
		return "", "", err
	}
	again := "`" + RecoverCommand(info.ID) + "`"
	held, err := claim.Holder(gitDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Free, as when an earlier recovery stopped between releasing the
		// claim it took over and taking it.
		if owner, took, err = tookOver(info.Dir); err != nil {
			return "", "", err
		}
		return owner, took, claim.Take(gitDir, info.ID)
	case err != nil:
		return "", "", err
	case held.Works(info.ID):
		return tookOver(info.Dir)
	}
	// Another run holds the claim: no claim an earlier recovery took over
	// describes the worktree now.
	if err := forgetTook(info.Dir); err != nil {
		return "", "", err
	}
	holder := held.RunID
	owner = info.Dir
	if home, ok := HomeOf(info.Dir); ok {
		if hDir, err := Find(home, holder); err == nil {
			h, err := Status(hDir)
			if err != nil {
				return "", "", err
			}
			switch h.Status {
			case Interrupted, Failed, Abandoned, Completed:
				owner = hDir
			case Running:
				return "", "", &RecoverRefusal{Reason: fmt.Sprintf("run %s, which is running, holds the worktree claim of %s", holder, info.Worktree),
					Next: fmt.Sprintf("wait for run %s to end, then %s", holder, again)}
			default:
				return "", "", &RecoverRefusal{Reason: fmt.Sprintf("run %s holds the worktree claim of %s, and is %s: its changes stay its own", holder, info.Worktree, h.Status),
					Next: fmt.Sprintf("resume run %s and let it end, or end it with `prodcaptain abandon %s`, then %s", holder, holder, again)}
			}
		} else if !errors.Is(err, ErrNotFound) {
			return "", "", err
		}
	}
	// A run that is no longer live: its claim is taken over once every
	// process it recorded has ended. Whose changes the worktree holds is
	// recorded first, so a recovery stopped from here on keeps saving them in
	// that run's folder.
	if err := os.MkdirAll(filepath.Join(info.Dir, RecoveredDir), 0o700); err != nil {
		return "", "", err
	}
	if err := stateio.WriteJSONDurable(tookPath(info.Dir), tookRecord{Run: holder, Owner: owner}); err != nil {
		return "", "", err
	}
	if _, err := claim.ReleaseEnded(gitDir, holder); err != nil {
		// Still the holder's: the record would name it as the owner of a
		// claim this recovery never took.
		if ferr := forgetTook(info.Dir); ferr != nil {
			return "", "", errors.Join(err, ferr)
		}
		if errors.Is(err, claim.ErrAlive) {
			return "", "", &RecoverRefusal{Reason: fmt.Sprintf("run %s holds the worktree claim of %s, and %v", holder, info.Worktree, err),
				Next: fmt.Sprintf("wait for those processes to end, or end them, then %s", again)}
		}
		return "", "", err
	}
	if err := claim.Take(gitDir, info.ID); err != nil {
		return "", "", err
	}
	return owner, holder, nil
}

// Registration is a checkout git has registered: its folder, the branch it is
// on, and whether its folder is gone (stale) or git keeps it locked.
type Registration struct {
	Path   string
	Branch string
	Stale  bool
	Locked bool
}

// Registrations are the checkouts of git's repository, as `git worktree
// list` gives them, the main one first.
func Registrations(ctx context.Context, git gitx.Repo) ([]Registration, error) {
	out, err := git.Run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var regs []Registration
	var cur *Registration
	for _, field := range strings.Split(out, "\x00") {
		switch {
		case field == "":
			cur = nil
		case strings.HasPrefix(field, "worktree "):
			regs = append(regs, Registration{Path: strings.TrimPrefix(field, "worktree ")})
			cur = &regs[len(regs)-1]
			if _, err := os.Stat(cur.Path); errors.Is(err, fs.ErrNotExist) {
				cur.Stale = true
			}
		case cur == nil:
		case strings.HasPrefix(field, "branch refs/heads/"):
			cur.Branch = strings.TrimPrefix(field, "branch refs/heads/")
		case field == "locked" || strings.HasPrefix(field, "locked "):
			cur.Locked = true
		}
	}
	return regs, nil
}

// HolderOf is the registration of a checkout other than self that is on
// branch, or nil.
func HolderOf(regs []Registration, branch, self string) *Registration {
	for i, r := range regs {
		if r.Branch == branch && !sameDir(r.Path, self) {
			return &regs[i]
		}
	}
	return nil
}

// sameDir reports whether a and b name one folder, through links too.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// BranchHeld is what the run's next action says of the checkout r, which is
// on branch: a live one, which only the operator moves, and a stale
// registration, which the recovery removes once the operator confirms it.
func BranchHeld(id, branch string, r Registration) (reason, next string) {
	switch {
	case r.Stale && r.Locked:
		return fmt.Sprintf("the branch %s is held by a stale registration of the checkout %s, whose folder is gone, and git keeps it locked", branch, r.Path),
			fmt.Sprintf("if that checkout is gone for good, unlock it with `git worktree unlock %s`, then `%s --remove-stale`, which removes that registration only; or bring the checkout's folder back", shellWord(r.Path), RecoverCommand(id))
	case r.Stale:
		return fmt.Sprintf("the branch %s is held by a stale registration of the checkout %s, whose folder is gone", branch, r.Path),
			fmt.Sprintf("Recover the worktree, removing that registration (`%s --remove-stale`): it removes that registration only, never another", RecoverCommand(id))
	}
	return fmt.Sprintf("another checkout, %s, which is live, is on the branch %s", r.Path, branch),
		fmt.Sprintf("move the checkout %s off the branch %s yourself, as with `git -C %s switch --detach` once its work is saved, then Recover the worktree (`%s`); ProdCaptain never moves another checkout", r.Path, branch, shellWord(r.Path), RecoverCommand(id))
}

// freeBranch checks that no other checkout is on branch, and removes the
// stale registration that holds it once the operator confirmed it
// (removeStale). A live checkout on it is refused, never moved. It returns
// the registration it removed.
func freeBranch(ctx context.Context, git gitx.Repo, info Info, branch string, removeStale bool) (string, error) {
	regs, err := Registrations(ctx, git)
	if err != nil {
		return "", err
	}
	r := HolderOf(regs, branch, git.Dir)
	if r == nil {
		return "", nil
	}
	reason, next := BranchHeld(info.ID, branch, *r)
	if !r.Stale || r.Locked || !removeStale {
		return "", &RecoverRefusal{Reason: reason, Next: next}
	}
	if _, err := git.Write(ctx, "worktree", "remove", r.Path); err != nil {
		return "", &RecoverRefusal{Reason: fmt.Sprintf("the stale registration of %s can't be removed: %v", r.Path, err),
			Next: "remove it with `git worktree remove " + shellWord(r.Path) + "`, then `" + RecoverCommand(info.ID) + "`"}
	}
	if regs, err = Registrations(ctx, git); err != nil {
		return "", err
	}
	if still := HolderOf(regs, branch, git.Dir); still != nil {
		reason, next := BranchHeld(info.ID, branch, *still)
		return r.Path, &RecoverRefusal{Reason: reason, Next: next}
	}
	return r.Path, nil
}

// changeSet is a checkout's changes: HEAD, the trees of its index and of its
// worktree, untracked files included and ignored ones left out, and each
// changed path's mode and object ID in each, against HEAD.
type changeSet struct {
	head, index, worktree string
	inIndex, inWorktree   map[string]string
}

// clean reports whether the checkout has no change git doesn't ignore.
func (s changeSet) clean() bool { return len(s.inIndex) == 0 && len(s.inWorktree) == 0 }

// readCheckout reads the checkout's changes. The index's tree is written from
// a copy of the index, so the checkout's own is left as it is.
func readCheckout(ctx context.Context, git gitx.Repo) (changeSet, error) {
	var s changeSet
	head, err := git.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return s, err
	}
	s.head = strings.TrimSpace(head)
	indexFile, err := git.Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return s, err
	}
	tmp, err := os.MkdirTemp("", "prodcaptain-recover-")
	if err != nil {
		return s, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	data, err := os.ReadFile(strings.TrimSpace(indexFile))
	if err != nil {
		return s, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "index"), data, 0o600); err != nil {
		return s, err
	}
	scratch := git
	scratch.Env = append(slices.Clone(git.Env), "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	index, err := scratch.Run(ctx, "write-tree")
	if err != nil {
		return s, fmt.Errorf("the index can't be read as a tree, as when it holds conflicts git hasn't resolved: %w", err)
	}
	s.index = strings.TrimSpace(index)
	if s.worktree, err = git.WorktreeTree(ctx); err != nil {
		return s, err
	}
	if s.inIndex, err = changes(ctx, git, s.head, s.index); err != nil {
		return s, err
	}
	s.inWorktree, err = changes(ctx, git, s.head, s.worktree)
	return s, err
}

// changes are the paths whose mode or object ID differs from a to b, each
// with its mode and object ID in b.
func changes(ctx context.Context, git gitx.Repo, a, b string) (map[string]string, error) {
	out, err := git.Run(ctx, "diff-tree", "-r", "-z", "--no-renames", "--no-abbrev", a, b)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		// :<old mode> <new mode> <old oid> <new oid> <status>, then the path.
		meta := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(meta) < 4 {
			continue
		}
		m[fields[i+1]] = meta[1] + " " + meta[3]
	}
	return m, nil
}

// patch is the binary patch from tree a to tree b, as git apply takes it.
func patch(ctx context.Context, git gitx.Repo, a, b string) (string, error) {
	return git.Run(ctx, "diff-tree", "-r", "-p", "--binary", "--full-index", "--no-renames", "--no-color", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/", a, b)
}

// covered reports whether every change of s is in one of the saves: so
// cleaning loses nothing. A path whose change a save holds in its index or
// its worktree is covered, whichever it is in now.
func (s changeSet) covered(saves []recoveryRecord) bool {
	in := func(path, v string, worktree bool) bool {
		return slices.ContainsFunc(saves, func(r recoveryRecord) bool {
			return r.Index[path] == v || worktree && r.Worktree[path] == v
		})
	}
	for p, v := range s.inIndex {
		if !in(p, v, false) {
			return false
		}
	}
	for p, v := range s.inWorktree {
		if !in(p, v, true) {
			return false
		}
	}
	return true
}

// readSaves are the saves under the run folder dir, by number.
func readSaves(dir string) ([]recoveryRecord, []string, error) {
	entries, err := os.ReadDir(filepath.Join(dir, RecoveredDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var nums []int
	for _, e := range entries {
		if n, err := strconv.Atoi(e.Name()); err == nil && e.IsDir() && n > 0 {
			nums = append(nums, n)
		}
	}
	slices.Sort(nums)
	var recs []recoveryRecord
	var dirs []string
	for _, n := range nums {
		d := filepath.Join(dir, RecoveredDir, strconv.Itoa(n))
		data, err := os.ReadFile(filepath.Join(d, RecoveryFile)) // #nosec G304 -- a run's own folder
		if err != nil {
			return nil, nil, err
		}
		var r recoveryRecord
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", filepath.Join(d, RecoveryFile), err)
		}
		recs, dirs = append(recs, r), append(dirs, d)
	}
	return recs, dirs, nil
}

// saveAndClean saves the checkout's changes in recovered/<n>/ of the run
// folder owner, unless saves there already hold every one, as a recovery
// stopped or run again finds them, and only then cleans the checkout: it
// resets the index and the tracked files to HEAD, and removes the untracked
// files it saved, ignored ones left alone. A change made after the save
// stops it, unsaved and not cleaned.
func saveAndClean(ctx context.Context, git gitx.Repo, info Info, owner string) ([]Saved, error) {
	again := "`" + RecoverCommand(info.ID) + "`"
	s, err := readCheckout(ctx, git)
	if err != nil {
		return nil, &RecoverRefusal{Reason: fmt.Sprintf("the changes in %s can't be read: %v", git.Dir, err),
			Next: "fix what git reports in " + git.Dir + ", then " + again}
	}
	if s.clean() {
		return []Saved{}, nil
	}
	ownerID := filepath.Base(owner)
	saves, dirs, err := readSaves(owner)
	if err != nil {
		return nil, err
	}
	var used []Saved
	if s.covered(saves) {
		for i, r := range saves {
			if r.Checkout == git.Dir && touches(r, s) {
				used = append(used, savedOf(r, dirs[i], true))
			}
		}
	} else {
		r, d, err := save(ctx, git, info, owner, s, len(dirs))
		if err != nil {
			return nil, err
		}
		saves, used = append(saves, r), []Saved{savedOf(r, d, false)}
	}
	fail := func(err error) ([]Saved, error) {
		return used, &RecoverRefusal{Reason: fmt.Sprintf("the checkout %s can't be cleaned: %v; its changes are saved in %s", git.Dir, err, savedDirs(used)),
			Next: "fix what it reports, then " + again + ", which saves nothing twice"}
	}
	// Changed since the save: stop before anything is lost.
	if now, err := readCheckout(ctx, git); err != nil {
		return fail(err)
	} else if !now.covered(saves) {
		return used, &RecoverRefusal{Reason: fmt.Sprintf("the checkout %s changed while its changes were saved, in run %s's folder", git.Dir, ownerID),
			Next: "let whatever writes in it finish, then " + again}
	}
	if _, err := git.Write(ctx, "reset", "--hard", "--quiet", "HEAD"); err != nil {
		return fail(err)
	}
	// What is left are the untracked files: each is removed only while it
	// is what was saved.
	left, err := readCheckout(ctx, git)
	if err != nil {
		return fail(err)
	}
	if !left.covered(saves) {
		return used, &RecoverRefusal{Reason: fmt.Sprintf("the checkout %s changed while it was cleaned", git.Dir),
			Next: "let whatever writes in it finish, then " + again}
	}
	for _, p := range slices.Sorted(maps.Keys(left.inWorktree)) {
		path := filepath.Join(git.Dir, filepath.FromSlash(p))
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fail(err)
		}
		// Folders it emptied go too; one with an ignored file stays.
		for d := filepath.Dir(path); d != git.Dir && strings.HasPrefix(d, git.Dir+string(filepath.Separator)); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	status, err := git.Run(ctx, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return fail(err)
	}
	if strings.TrimSpace(status) != "" {
		return fail(fmt.Errorf("it still has changes:\n%s", strings.TrimRight(status, "\n")))
	}
	return used, nil
}

// touches reports whether the save r holds one of the changes of s.
func touches(r recoveryRecord, s changeSet) bool {
	for p, v := range s.inIndex {
		if r.Index[p] == v {
			return true
		}
	}
	for p, v := range s.inWorktree {
		if r.Worktree[p] == v || r.Index[p] == v {
			return true
		}
	}
	return false
}

// save writes the checkout's changes s as recovered/<n>/ of the run folder
// owner, n the first number after the last of its count saves: its patches
// first, then recovery.json, in a folder renamed into place whole, so a save
// that stopped half-way is never found.
func save(ctx context.Context, git gitx.Repo, info Info, owner string, s changeSet, count int) (recoveryRecord, string, error) {
	staged, err := patch(ctx, git, s.head, s.index)
	if err != nil {
		return recoveryRecord{}, "", err
	}
	unstaged, err := patch(ctx, git, s.index, s.worktree)
	if err != nil {
		return recoveryRecord{}, "", err
	}
	others, err := git.Run(ctx, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return recoveryRecord{}, "", err
	}
	untracked := []string{}
	for _, p := range strings.Split(others, "\x00") {
		if _, ok := s.inWorktree[p]; ok && p != "" {
			untracked = append(untracked, p)
		}
	}
	slices.Sort(untracked)
	inIndexWorktree, err := changes(ctx, git, s.index, s.worktree)
	if err != nil {
		return recoveryRecord{}, "", err
	}
	unstagedPaths := []string{}
	for p := range inIndexWorktree {
		if !slices.Contains(untracked, p) {
			unstagedPaths = append(unstagedPaths, p)
		}
	}
	slices.Sort(unstagedPaths)
	branch, _ := git.Run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	root := filepath.Join(owner, RecoveredDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return recoveryRecord{}, "", err
	}
	building, err := os.MkdirTemp(root, ".saving-")
	if err != nil {
		return recoveryRecord{}, "", err
	}
	defer func() { _ = os.RemoveAll(building) }()
	for n := count + 1; ; n++ {
		final := filepath.Join(root, strconv.Itoa(n))
		r := recoveryRecord{Run: info.ID, Owner: filepath.Base(owner), Checkout: git.Dir, Head: s.head, Branch: strings.TrimSpace(branch),
			SavedAt: time.Now().UTC(), Staged: slices.Sorted(maps.Keys(s.inIndex)), Unstaged: unstagedPaths, Untracked: untracked,
			Index: s.inIndex, Worktree: s.inWorktree, Restore: []string{}}
		for _, p := range []struct{ name, text, args string }{{stagedPatch, staged, "apply --index"}, {unstagedPatch, unstaged, "apply"}} {
			if p.text == "" {
				continue
			}
			if err := stateio.WriteFileDurable(filepath.Join(building, p.name), []byte(p.text)); err != nil {
				return recoveryRecord{}, "", err
			}
			r.Restore = append(r.Restore, fmt.Sprintf("git -C %s %s %s", shellWord(git.Dir), p.args, shellWord(filepath.Join(final, p.name))))
		}
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return recoveryRecord{}, "", err
		}
		if err := stateio.WriteFileDurable(filepath.Join(building, RecoveryFile), append(data, '\n')); err != nil {
			return recoveryRecord{}, "", err
		}
		if err := os.Rename(building, final); err == nil {
			return r, final, nil
		} else if _, statErr := os.Stat(final); statErr != nil {
			return recoveryRecord{}, "", err
		}
		// Another save took the number meanwhile: the next one.
	}
}

// savedOf is what a save says of itself.
func savedOf(r recoveryRecord, dir string, earlier bool) Saved {
	return Saved{Dir: dir, Run: r.Owner, Staged: nonNil(r.Staged), Unstaged: nonNil(r.Unstaged), Untracked: nonNil(r.Untracked), Restore: nonNil(r.Restore), Earlier: earlier}
}

// savedDirs are the folders of the saves, for a message.
func savedDirs(saved []Saved) string {
	var dirs []string
	for _, s := range saved {
		dirs = append(dirs, s.Dir)
	}
	return strings.Join(dirs, " and ")
}

// TakenFrom says why the run in dir can't resume when a recovery of another
// run saved away the changes it had left in its worktree, and took its
// claim: "" when none did.
func TakenFrom(dir, id string) (string, error) {
	recs, dirs, err := readSaves(dir)
	if err != nil {
		return "", err
	}
	for i, r := range recs {
		if r.Owner == id && r.Run != id {
			return fmt.Sprintf("the recovery of run %s saved the changes run %s left in %s in %s, so its incomplete step would go on without them", r.Run, id, r.Checkout, dirs[i]), nil
		}
	}
	return "", nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// shellWord is s as one word of a POSIX shell.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-=:@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
