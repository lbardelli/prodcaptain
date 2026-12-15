// Package profile holds what feeds a run's pins: the project profiles, the user
// settings, and how a run override, a profile, the settings and the built-in
// defaults merge (SA, Settings and profiles).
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
	"path/filepath"
	"strings"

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
	entries, err := os.ReadDir(projectsDir(home))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		id, isProfile := strings.CutSuffix(e.Name(), ".json")
		if !isProfile || e.IsDir() {
			continue
		}
		path := filepath.Join(projectsDir(home), e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		// Only the worktree is read here, so another project's invalid profile
		// doesn't hide this one.
		var p struct {
			Worktree any `json:"worktree"`
		}
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, fmt.Errorf("profile %s: %w", path, err)
		}
		if w, ok := p.Worktree.(string); ok && realPath(w) == realPath(worktree) {
			ids = append(ids, id)
		}
	}
	switch len(ids) {
	case 0:
		return nil, fmt.Errorf("no profile names the worktree %s: %w", worktree, fs.ErrNotExist)
	case 1:
		return Load(home, ids[0])
	default:
		return nil, fmt.Errorf("the profiles %s all name the worktree %s: keep one", strings.Join(ids, ", "), worktree)
	}
}

// realPath resolves symbolic links, so that two names of one folder are equal.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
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
// nil when there is no file. The flock beside the file covers the read and the
// write, so no concurrent change is lost, and the rename leaves a reader the
// old document or the new one, never a part.
func update(path string, change func(old []byte) ([]byte, error)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	unlock, err := lockedfile.MutexAt(path + ".lock").Lock()
	if err != nil {
		return err
	}
	defer unlock()
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := change(old)
	if err != nil {
		return err
	}
	return stateio.WriteFileDurable(path, data)
}
