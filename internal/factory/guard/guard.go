// Package guard holds the guards around an edit step. guard.no_git_moves
// checks that an agent leaves git where it found it: its edits stay
// uncommitted, and ProdCaptain makes every commit, branch change and push itself
// (P6). guard.scope checks that it changed only paths in the profile's scope.
package guard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"prodcaptain/internal/steps"
)

// NoGitMovesName is the built-in that records, then checks, where git is.
const NoGitMovesName = "guard.no_git_moves"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(NoGitMovesName, noGitMoves)
		steps.Register(ScopeName, scope(os.Getenv))
	})
}

// Position is where git is in a worktree: the commit HEAD names, and the
// branch it is on ("" when HEAD is detached).
type Position struct {
	Head   string `json:"head"`
	Branch string `json:"branch"`
}

// HeadLog is the evidence of HEAD's updates: its reflog's entry count and the
// sha256 of its entries. Every update of HEAD, or of the branch it is on, adds
// an entry, even one that ends where it started. The zero HeadLog is no
// reflog, and so no evidence.
type HeadLog struct {
	Entries int    `json:"entries"`
	SHA256  string `json:"sha256"`
}

// record is what phase before writes: where git is, HEAD's reflog, and the
// sha256 of the index's entries.
type record struct {
	Position
	Log   HeadLog `json:"head_log"`
	Index string  `json:"index_sha256"`
}

// keyRe is a record's key: a plain name, as it becomes part of a file name.
var keyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// noGitMoves is guard.no_git_moves. Its inputs:
//
//   - phase: before, which records where git is, or after, which checks that
//     it is still there;
//   - key (optional, "edit" by default): which record, when a workflow
//     guards more than one edit step;
//   - rerun_at (optional): the ref a new run of the workflow starts from,
//     such as origin/main, when that run refuses the position recorded here.
//     A move's fix then brings the checkout there before the rerun, rather
//     than back to the recorded position. It is refused only when git's own
//     rule refuses refs/remotes/<rerun_at>, so any base branch git takes
//     passes.
//
// The record is <run>/guards/no_git_moves-<key>.json: where git is, HEAD's
// reflog and the index. Before an edit step it is written again on each run of
// the step, and a worktree whose HEAD has no commit or no reflog is refused, as
// its moves could not be told. After it, a moved HEAD, a changed branch, any
// update of HEAD during the step, even one that ends where it started, or a
// changed index fails the step (P6).
func noGitMoves(ctx context.Context, in steps.Input) (steps.Result, error) {
	key := in.With["key"]
	if key == "" {
		key = "edit"
	}
	if !keyRe.MatchString(key) {
		return steps.Result{}, fmt.Errorf("with.key %q must be a plain name", key)
	}
	rerunAt := in.With["rerun_at"]
	if rerunAt != "" {
		if _, err := git(ctx, in.ProjectRoot, "check-ref-format", "refs/remotes/"+rerunAt); err != nil {
			return steps.Result{}, fmt.Errorf("with.rerun_at %q is not a git ref name", rerunAt)
		}
	}
	if in.RunDir == "" {
		return steps.Result{}, errors.New("guard.no_git_moves needs a run folder for its record")
	}
	path := filepath.Join(in.RunDir, "guards", "no_git_moves-"+key+".json")
	position, err := Where(ctx, in.ProjectRoot)
	if err != nil {
		return steps.Result{}, err
	}
	now := record{Position: position}
	if now.Head != "" { // git lists no reflog of a HEAD without a commit
		if now.Log, err = ReadHeadLog(ctx, in.ProjectRoot); err != nil {
			return steps.Result{}, err
		}
	}
	if now.Index, err = readIndex(ctx, in.ProjectRoot); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"head": now.Head, "branch": now.Branch}

	switch phase := in.With["phase"]; phase {
	case "before":
		resume := ", then `prodcaptain resume " + in.RunID() + "`"
		if now.Head == "" {
			return steps.Result{Outcome: steps.Failed("the worktree has no commit yet, so a move of HEAD could not be told",
				"make the first commit"+resume), Output: position, Captures: captures}, nil
		}
		if now.Log == (HeadLog{}) {
			return steps.Result{Outcome: steps.Failed("HEAD has no reflog, so a move of HEAD that ends where it started could not be told",
				"run `git config core.logAllRefUpdates true` and `git reset --soft HEAD` in the worktree, which start one and change no file"+resume), Output: position, Captures: captures}, nil
		}
		if err := writeRecord(path, now); err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: steps.OK(), Output: position, Captures: captures}, nil
	case "after":
		was, err := readRecord(path)
		if errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, fmt.Errorf("no record of where git was before the edit step: run guard.no_git_moves with phase before first (key %q)", key)
		}
		if err != nil {
			return steps.Result{}, err
		}
		out := map[string]Position{"before": was.Position, "after": position}
		moves := Moves(was.Position, position)
		if len(moves) == 0 && now.Log != was.Log {
			moves = append(moves, fmt.Sprintf("HEAD was updated during the step (its reflog went from %d to %d entries), though it ended at %s", was.Log.Entries, now.Log.Entries, describe(position)))
		}
		if len(moves) > 0 {
			// The step's record of HEAD's reflog can't be restored, so running
			// this step again would fail again: the run starts over, once the
			// worktree is back, or at rerun_at, where the new run starts.
			back := "put the worktree back at " + describe(was.Position)
			if rerunAt != "" {
				back = "bring the checkout to " + rerunAt + ", where the new run starts: " + toRef(rerunAt)
			}
			return steps.Result{
				Outcome: steps.Failed("the agent moved git: "+strings.Join(moves, "; "),
					"agents leave their edits uncommitted: "+back+", then "+in.AbandonThenRerun()),
				Output: out, Captures: captures,
			}, nil
		}
		if now.Index != was.Index {
			// Only the index differs, and it can be put back: the step's edits
			// need not be lost.
			return steps.Result{
				Outcome: steps.Failed("the agent changed git's index: agents stage nothing",
					"put the index back as it was before the step (`git restore --staged .` in the worktree, when nothing was staged then), then `prodcaptain resume "+in.RunID()+"`; or "+in.AbandonThenRerun()),
				Output: out, Captures: captures,
			}, nil
		}
		return steps.Result{Outcome: steps.OK(), Output: out, Captures: captures}, nil
	default:
		return steps.Result{}, fmt.Errorf("with.phase must be before or after, not %q", phase)
	}
}

// toRef is how the checkout gets to ref: for a branch of origin, a
// fast-forward pull on that branch too.
func toRef(ref string) string {
	cmd := "`git switch --detach " + ref + "`"
	if branch, ok := strings.CutPrefix(ref, "origin/"); ok {
		return "on " + branch + ", `git pull --ff-only`, or " + cmd
	}
	return cmd
}

// Moves lists how git moved from was to now; none is no move.
func Moves(was, now Position) []string {
	var moves []string
	if was.Head != now.Head {
		moves = append(moves, fmt.Sprintf("HEAD moved from %s to %s", orNone(was.Head), orNone(now.Head)))
	}
	if was.Branch != now.Branch {
		moves = append(moves, fmt.Sprintf("the branch changed from %s to %s", orDetached(was.Branch), orDetached(now.Branch)))
	}
	return moves
}

func describe(p Position) string {
	return fmt.Sprintf("%s on %s", orNone(p.Head), orDetached(p.Branch))
}

func orNone(head string) string {
	if head == "" {
		return "no commit"
	}
	return head
}

func orDetached(branch string) string {
	if branch == "" {
		return "a detached HEAD"
	}
	return branch
}

// Where reads where git is in the worktree at dir. A repository with no
// commit yet has an empty Head.
func Where(ctx context.Context, dir string) (Position, error) {
	if dir == "" {
		return Position{}, errors.New("no worktree to guard")
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 { // 1: no commit yet
			return Position{}, err
		}
		head = ""
	}
	branch, err := git(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 { // 1: a detached HEAD
			return Position{}, err
		}
		branch = ""
	}
	return Position{Head: head, Branch: branch}, nil
}

// ReadHeadLog reads HEAD's reflog in the worktree at dir, through git, as
// where it is stored depends on the repository's ref format. HEAD must name a
// commit. A HEAD with no reflog gives the zero HeadLog.
func ReadHeadLog(ctx context.Context, dir string) (HeadLog, error) {
	if _, err := git(ctx, dir, "reflog", "exists", "HEAD"); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 { // 1: no reflog
			return HeadLog{}, nil
		}
		return HeadLog{}, err
	}
	out, err := git(ctx, dir, "reflog", "show", "--no-show-signature", "--format=%H %gs", "HEAD", "--")
	if err != nil {
		return HeadLog{}, err
	}
	if out == "" { // an emptied reflog is no evidence either
		return HeadLog{}, nil
	}
	return HeadLog{Entries: strings.Count(out, "\n") + 1, SHA256: sha(out)}, nil
}

// Accept makes each no_git_moves record of the run, which a pending delivery
// (#332) left behind, hold the git state that delivery's own save and restore
// left: they clean the worktree and bring it back to its branch, which adds
// entries to HEAD's reflog, and move it to the base when the base moved, as
// no agent did. A record is changed only when the agent had moved nothing
// before the save: the HEAD, the branch and the reflog it recorded are those
// the delivery saved at (parked, parkedLog). Otherwise the record stays, and
// the guard after the step reports the move.
func Accept(ctx context.Context, runDir, root string, parked Position, parkedLog HeadLog) error {
	paths, err := filepath.Glob(filepath.Join(runDir, "guards", "no_git_moves-*.json"))
	if err != nil {
		return err
	}
	position, err := Where(ctx, root)
	if err != nil {
		return err
	}
	log, err := ReadHeadLog(ctx, root)
	if err != nil {
		return err
	}
	index, err := readIndex(ctx, root)
	if err != nil {
		return err
	}
	for _, path := range paths {
		rec, err := readRecord(path)
		if err != nil {
			return err
		}
		if rec.Position != parked || rec.Log != parkedLog {
			continue
		}
		if position != rec.Position {
			rec.Index = index
		}
		rec.Position, rec.Log = position, log
		if err := writeRecord(path, rec); err != nil {
			return err
		}
	}
	return nil
}

// readIndex is the sha256 of the index's entries in the worktree at dir: each
// path's mode, object and stage, and not the file times git refreshes.
func readIndex(ctx context.Context, dir string) (string, error) {
	out, err := git(ctx, dir, "ls-files", "--stage", "-z", "--full-name", ":/")
	if err != nil {
		return "", err
	}
	return sha(out), nil
}

func sha(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && stderr.Len() == 0 {
			return "", err
		}
		return "", fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), dir, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func writeRecord(path string, r record) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readRecord(path string) (record, error) {
	var r record
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}
