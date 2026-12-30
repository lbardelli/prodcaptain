// Package profile holds what feeds a run's pins: the project profiles, the user
// settings, and how a run override, a profile, the settings and the built-in
// defaults merge (architecture, Settings and profiles).
//
// Both kinds of file live under ProdCaptain's home. Every read is validated, and a
// file that fails is refused with the path of each fault.
package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/rogpeppe/go-internal/lockedfile"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/schema"
)

// Version is the profile format this build reads and writes.
const Version = 1

// Profile is one project's profile, format 1.
type Profile struct {
	ID       string `json:"id"`
	Worktree string `json:"worktree"`
	Layer

	Path string          `json:"-"`
	Doc  json.RawMessage `json:"-"` // the whole document, as the file holds it
}

// GitHub is the repository a project delivers to, as owner/name, and the branch
// its pull requests target. Either is "" while the profile doesn't set it, as
// before a new project has a repository.
func (p *Profile) GitHub() (repo, baseBranch string, err error) {
	var shape struct {
		GitHub struct {
			Repo       string `json:"repo"`
			BaseBranch string `json:"base_branch"`
		} `json:"github"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return "", "", fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return shape.GitHub.Repo, shape.GitHub.BaseBranch, nil
}

// AgentTimeout is timeouts.agent_s: how long one agent process may run. It
// is 0 when the profile doesn't set it.
func (p *Profile) AgentTimeout() (time.Duration, error) {
	var shape struct {
		Timeouts struct {
			AgentS int `json:"agent_s"`
		} `json:"timeouts"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return 0, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return time.Duration(shape.Timeouts.AgentS) * time.Second, nil
}

func projectsDir(home string) string { return filepath.Join(home, "projects") }

// Load reads the profile with the given id. One that doesn't exist is an
// fs.ErrNotExist.
func Load(home, id string) (*Profile, error) {
	path := filepath.Join(projectsDir(home), id+".json")
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no profile %q: %w", id, err)
	}
	if err != nil {
		return nil, err
	}
	p := &Profile{Path: path, Doc: data}
	if err := decode("profile-1", data, p); err != nil {
		return nil, fmt.Errorf("profile %s: %w", path, err)
	}
	if p.ID != id {
		return nil, fmt.Errorf("profile %s: $.id: must be %q, the file's name", path, id)
	}
	return p, nil
}

// ForWorktree reads the profile whose worktree is the given folder. None is an
// fs.ErrNotExist.
func ForWorktree(home, worktree string) (*Profile, error) {
	ids, skipped, err := naming(home, worktree)
	if err != nil {
		return nil, err
	}
	switch len(ids) {
	case 0:
		err := fmt.Errorf("no profile names the worktree %s: %w", worktree, fs.ErrNotExist)
		if len(skipped) > 0 {
			// One of these may be the profile looked for.
			err = fmt.Errorf("%w; skipped, because they can't be read: %s", err, strings.Join(skipped, "; "))
		}
		return nil, err
	case 1:
		return Load(home, ids[0])
	default:
		return nil, fmt.Errorf("the profiles %s all name the worktree %s: keep one", strings.Join(ids, ", "), worktree)
	}
}

// BFProfile is the file of the one profile in bfHome, the earlier factory's
// folder, that names worktree: the file `prodcaptain profile import` converts
// (D7). It is "" when no profile there names it, or more than one does.
func BFProfile(bfHome, worktree string) string {
	ids, _, err := naming(bfHome, worktree)
	if err != nil || len(ids) != 1 {
		return ""
	}
	return filepath.Join(projectsDir(bfHome), ids[0]+".json")
}

// naming lists the ids of the profiles whose worktree is the given folder. Only
// the worktree is read, and a file that can't be read or parsed is skipped, so
// another project's broken profile doesn't hide this one. skipped says which
// files those are, and why.
func naming(home, worktree string) (ids, skipped []string, err error) {
	entries, err := os.ReadDir(projectsDir(home))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	for _, e := range entries {
		id, isProfile := strings.CutSuffix(e.Name(), ".json")
		if !isProfile || e.IsDir() {
			continue
		}
		path := filepath.Join(projectsDir(home), e.Name())
		var p struct {
			Worktree any `json:"worktree"`
		}
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, &p)
		}
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%v)", path, err))
			continue
		}
		if w, ok := p.Worktree.(string); ok && SameFolder(w, worktree) {
			ids = append(ids, id)
		}
	}
	return ids, skipped, nil
}

// Toplevel is the root of the git checkout that holds dir.
func Toplevel(dir string) (string, error) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	out, err := cmd.Output()
	// Only git's newline ends the path: a folder's name can end in a space.
	return strings.TrimSuffix(string(out), "\n"), err
}

// SameFolder tells whether a and b name one folder. It asks the file system,
// because a symbolic link or, on most Macs, other capitals give a folder a
// second name. A folder that can't be read is known by its path only.
func SameFolder(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return os.SameFile(infoA, infoB)
}

// decode validates data as a document of the given kind and reads it into v.
func decode(kind string, data []byte, v any) error {
	if err := schema.Validate(nil, kind, data); err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// encode renders v as people edit it: indented, and with & < > as they are,
// because a check's command often holds them.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	return b.Bytes(), err
}

// update replaces the file at path with what change returns for its content,
// nil when there is no file. The flock on the file lock covers the read and the
// write, so no concurrent change is lost, and the rename leaves a reader the
// old document or the new one, never a part. A file that existed keeps its
// permissions; a new one is the owner's only.
func update(path, lock string, change func(old []byte) ([]byte, error)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	unlock, err := lockedfile.MutexAt(lock).Lock()
	if err != nil {
		return err
	}
	defer unlock()
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	info, statErr := os.Stat(path)
	data, err := change(old)
	if err != nil {
		return err
	}
	if err := stateio.WriteFileDurable(path, data); err != nil {
		return err
	}
	if statErr == nil && info.Mode().Perm() != 0o600 {
		// The rename left the temp file's 0600.
		return os.Chmod(path, info.Mode().Perm())
	}
	return nil
}
