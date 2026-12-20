package install

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/agentcli"
)

// guard is the path guard every install-cli write goes through (ADR-015): a
// write lands only under ProdCaptain's cli/ and tmp/ folders, and never in a
// sign-in folder or a PATH folder, however those folders nest. Paths are
// compared after symlinks resolve, so a link can't carry a write elsewhere.
type guard struct {
	allowed   []string // where a write may land
	forbidden []forbiddenDir
}

type forbiddenDir struct{ path, why string }

// newGuard is the guard for ProdCaptain's folder home, with the sign-in folders
// and PATH that getenv gives.
func newGuard(home string, getenv func(string) string) (*guard, error) {
	if !filepath.IsAbs(home) {
		return nil, fmt.Errorf("ProdCaptain's folder %q is not an absolute path", home)
	}
	// cli/ and tmp/ must be ProdCaptain's own: a link that takes either out of
	// its folder would carry every write, and --prune's and the crash
	// cleanup's deletes, into another program's folder.
	realHome := realPath(home)
	g := &guard{}
	for _, dir := range []string{agentcli.CLIDir(home), tmpDir(home)} {
		real := realPath(dir)
		if !within(real, realHome) || real == realHome {
			return nil, fmt.Errorf("refused: %s leads to %s, outside ProdCaptain's folder %s; make it a plain folder there", dir, real, realHome)
		}
		g.allowed = append(g.allowed, real)
	}
	add := func(path, why string) {
		if path != "" && filepath.IsAbs(path) {
			g.forbidden = append(g.forbidden, forbiddenDir{path: realPath(path), why: why})
		}
	}
	if h := getenv("HOME"); h != "" {
		add(filepath.Join(h, ".claude"), "Claude Code's sign-in folder")
		add(filepath.Join(h, ".claude.json"), "Claude Code's sign-in file")
		add(filepath.Join(h, ".codex"), "Codex's sign-in folder")
	}
	add(getenv("CLAUDE_CONFIG_DIR"), "the sign-in folder CLAUDE_CONFIG_DIR names")
	add(getenv("CODEX_HOME"), "the sign-in folder CODEX_HOME names")
	add(filepath.Join(home, "accounts"), "ProdCaptain's account sign-in folders")
	for _, dir := range filepath.SplitList(getenv("PATH")) {
		add(dir, "a PATH folder")
	}
	return g, nil
}

// check refuses a write to path outside cli/ and tmp/, or in a sign-in or
// PATH folder.
func (g *guard) check(path string) error {
	real := realPath(path)
	for _, f := range g.forbidden {
		if within(real, f.path) {
			return fmt.Errorf("refused to write %s: it is in %s (%s)", path, f.why, f.path)
		}
	}
	for _, a := range g.allowed {
		if within(real, a) {
			return nil
		}
	}
	return fmt.Errorf("refused to write %s: install-cli writes only under %s", path, strings.Join(g.allowed, " and "))
}

func (g *guard) mkdirAll(path string) error {
	if err := g.check(path); err != nil {
		return err
	}
	return os.MkdirAll(path, 0o755)
}

func (g *guard) mkdir(path string) error {
	if err := g.check(path); err != nil {
		return err
	}
	return os.Mkdir(path, 0o700)
}

// create makes a new file at path, never through a link and never over an
// existing file.
func (g *guard) create(path string, mode os.FileMode) (*os.File, error) {
	if err := g.check(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, mode) // #nosec G304 -- a path the guard allowed
}

func (g *guard) writeFile(path string, r io.Reader, mode os.FileMode) error {
	f, err := g.create(path, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// checkTree is check for an operation on everything under path: a delete,
// or a rename, whose source it takes away and whose destination it fills. It
// also refuses when a sign-in or PATH folder lies inside path.
func (g *guard) checkTree(path string) error {
	if err := g.check(path); err != nil {
		return err
	}
	real := realPath(path)
	for _, f := range g.forbidden {
		if within(f.path, real) {
			return fmt.Errorf("refused to remove, move or fill %s: %s inside it is %s", path, f.path, f.why)
		}
	}
	return nil
}

func (g *guard) rename(from, to string) error {
	if err := errors.Join(g.checkTree(from), g.checkTree(to)); err != nil {
		return err
	}
	return os.Rename(from, to)
}

func (g *guard) removeAll(path string) error {
	if err := g.checkTree(path); err != nil {
		return err
	}
	return os.RemoveAll(path)
}

func (g *guard) symlink(target, path string) error {
	if err := g.check(path); err != nil {
		return err
	}
	return os.Symlink(target, path)
}

func (g *guard) link(from, to string) error {
	if err := errors.Join(g.check(from), g.check(to)); err != nil {
		return err
	}
	return os.Link(from, to)
}

// realPath is path, cleaned and absolute, with the symlinks of its longest
// existing ancestor resolved; the rest is joined on as it is.
func realPath(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for dir := path; ; {
		if _, err := os.Lstat(dir); err == nil {
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				return filepath.Join(real, rest)
			}
			return path
		} else if !errors.Is(err, fs.ErrNotExist) {
			return path
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// within reports whether path is root or inside it.
func within(path, root string) bool {
	if root == string(filepath.Separator) {
		return true
	}
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}
