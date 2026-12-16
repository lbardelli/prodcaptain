// Package guard holds the guards around an edit step. guard.no_git_moves
// checks that an agent leaves git where it found it: its edits stay
// uncommitted, and ProdCaptain makes every commit, branch change and push itself
// (P6).
package guard

import (
	"bytes"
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
	})
}

// Position is where git is in a worktree: the commit HEAD names, and the
// branch it is on ("" when HEAD is detached).
type Position struct {
	Head   string `json:"head"`
	Branch string `json:"branch"`
}

// HeadLog is the evidence of HEAD's updates: its reflog's entry count and the
// sha256 of the whole reflog. Every update of HEAD, or of the branch it is on,
// adds an entry, even one that ends where it started.
type HeadLog struct {
	Entries int    `json:"entries"`
	SHA256  string `json:"sha256"`
}

// record is what phase before writes: where git is, and HEAD's reflog.
type record struct {
	Position
	Log HeadLog `json:"head_log"`
}

// keyRe is a record's key: a plain name, as it becomes part of a file name.
var keyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// noGitMoves is guard.no_git_moves. Its inputs:
//
//   - phase: before, which records where git is, or after, which checks that
//     it is still there;
//   - key (optional, "edit" by default): which record, when a workflow
//     guards more than one edit step.
//
// The record is <run>/guards/no_git_moves-<key>.json: where git is, and HEAD's
// reflog. Before an edit step it is written again on each run of the step;
// after it, a moved HEAD, a changed branch or any update of HEAD during the
// step fails the step, even one that ends where it started (P6).
func noGitMoves(ctx context.Context, in steps.Input) (steps.Result, error) {
	key := in.With["key"]
	if key == "" {
		key = "edit"
	}
	if !keyRe.MatchString(key) {
		return steps.Result{}, fmt.Errorf("with.key %q must be a plain name", key)
	}
	if in.RunDir == "" {
		return steps.Result{}, errors.New("guard.no_git_moves needs a run folder for its record")
	}
	record := filepath.Join(in.RunDir, "guards", "no_git_moves-"+key+".json")
	now, err := Where(ctx, in.ProjectRoot)
	if err != nil {
		return steps.Result{}, err
	}
	log, err := ReadHeadLog(ctx, in.ProjectRoot)
	if err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"head": now.Head, "branch": now.Branch}

	switch phase := in.With["phase"]; phase {
	case "before":
		if err := writeRecord(record, now, log); err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: steps.OK(), Output: now, Captures: captures}, nil
	case "after":
		was, err := readRecord(record)
		if errors.Is(err, fs.ErrNotExist) {
			return steps.Result{}, fmt.Errorf("no record of where git was before the edit step: run guard.no_git_moves with phase before first (key %q)", key)
		}
		if err != nil {
			return steps.Result{}, err
		}
		out := map[string]Position{"before": was.Position, "after": now}
		moves := Moves(was.Position, now)
		if len(moves) == 0 && log != was.Log {
			moves = append(moves, fmt.Sprintf("HEAD was updated during the step (its reflog went from %d to %d entries), though it ended at %s", was.Log.Entries, log.Entries, describe(now)))
		}
		if len(moves) > 0 {
			// The step's record of HEAD's reflog can't be restored, so running
			// this step again would fail again: the run starts over, once the
			// worktree is back.
			return steps.Result{
				Outcome: steps.Failed("the agent moved git: "+strings.Join(moves, "; "),
					"agents leave their edits uncommitted: put the worktree back at "+describe(was.Position)+", then "+in.AbandonThenRerun()),
				Output: out, Captures: captures,
			}, nil
		}
		return steps.Result{Outcome: steps.OK(), Output: out, Captures: captures}, nil
	default:
		return steps.Result{}, fmt.Errorf("with.phase must be before or after, not %q", phase)
	}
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

// ReadHeadLog reads HEAD's reflog in the worktree at dir. A worktree whose
// HEAD has no reflog yet has none of its entries.
func ReadHeadLog(ctx context.Context, dir string) (HeadLog, error) {
	path, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "logs/HEAD")
	if err != nil {
		return HeadLog{}, err
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the worktree's own reflog
	if errors.Is(err, fs.ErrNotExist) {
		return HeadLog{}, nil
	}
	if err != nil {
		return HeadLog{}, fmt.Errorf("read HEAD's reflog: %w", err)
	}
	sum := sha256.Sum256(data)
	return HeadLog{Entries: bytes.Count(data, []byte("\n")), SHA256: hex.EncodeToString(sum[:])}, nil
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

func writeRecord(path string, p Position, log HeadLog) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(record{Position: p, Log: log}, "", "  ")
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
