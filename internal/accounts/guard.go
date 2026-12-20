package accounts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The reads the path guard allows inside a sign-in folder, by provider: the
// ones the absorbed adapters need (change E5). A folder name is the whole
// subtree under it; a file name is that file only. Everything else inside a
// sign-in folder, credential files, config.toml and .claude.json included,
// is never read, and nothing inside one is ever written (P5).
var allowedReads = map[string]struct{ trees, files []string }{
	Claude: {trees: []string{"projects"}, files: []string{"settings.json"}},
	Codex:  {trees: []string{"sessions"}},
}

// GuardError is a refused access to a sign-in folder.
type GuardError struct {
	Op, Path, Why string
}

func (e *GuardError) Error() string {
	return fmt.Sprintf("path guard: refused to %s %s: %s (P5: ProdCaptain never touches a sign-in folder, except the reads E5 names)", e.Op, e.Path, e.Why)
}

// CheckRead is the path guard for one read inside the sign-in folder of
// provider (E5), as far as that one folder goes: path, inside folder, must be
// under one of the provider's allowed folders or be one of its allowed files.
// Both the path as given and where it resolves are checked, so a link can't
// carry the read to another entry of the folder. An allowed folder or file
// may link out of the sign-in folder, as a projects store kept as persisted
// state does; Guard.CheckReadIn also refuses a read that then lands in
// another sign-in folder.
func CheckRead(provider, folder, path string) error {
	allowed, ok := allowedReads[provider]
	if !ok {
		return &GuardError{Op: "read", Path: path, Why: fmt.Sprintf("unknown provider %q", provider)}
	}
	if !filepath.IsAbs(folder) || !filepath.IsAbs(path) {
		return &GuardError{Op: "read", Path: path, Why: fmt.Sprintf("the sign-in folder %q and the path must be absolute", folder)}
	}
	folder, path = filepath.Clean(folder), filepath.Clean(path)
	if !within(path, folder) {
		return &GuardError{Op: "read", Path: path, Why: "it is not in the sign-in folder " + folder}
	}
	real, realFolder := realPath(path), realPath(folder)
	// Where the read lands: in the folder, only at the allowed entry it was
	// named by; outside it, wherever the allowed entry leads.
	for _, tree := range allowed.trees {
		root := filepath.Join(folder, tree)
		if !within(path, root) {
			continue
		}
		if within(real, realFolder) {
			if within(real, filepath.Join(realFolder, tree)) {
				return nil
			}
		} else if within(real, realPath(root)) {
			return nil
		}
	}
	for _, file := range allowed.files {
		if path == filepath.Join(folder, file) && (real == filepath.Join(realFolder, file) || !within(real, realFolder)) {
			return nil
		}
	}
	return &GuardError{Op: "read", Path: path, Why: fmt.Sprintf("it is in %s's sign-in folder %s, outside the reads E5 allows (%s)", provider, folder, allowedList(provider))}
}

func allowedList(provider string) string {
	a := allowedReads[provider]
	var names []string
	for _, t := range a.trees {
		names = append(names, t+"/")
	}
	return strings.Join(append(names, a.files...), ", ")
}

// Guard knows every sign-in folder of this machine: the CLIs' default ones,
// the ones CLAUDE_CONFIG_DIR and CODEX_HOME name, and ProdCaptain's account
// folders. It refuses any write inside them, and any read there that
// CheckRead doesn't allow.
type Guard struct {
	folders  []signIn
	accounts string // <prodcaptain home>/accounts, the folder of accounts 2 and 3
}

// signIn is one sign-in folder, or a sign-in file such as ~/.claude.json,
// whose provider "" allows no read.
type signIn struct {
	path, provider, why string
}

// NewGuard is the guard for ProdCaptain's folder home, with the sign-in folders
// getenv gives.
func NewGuard(home string, getenv func(string) string) *Guard {
	g := &Guard{accounts: filepath.Clean(filepath.Join(home, "accounts"))}
	add := func(path, provider, why string) {
		if path != "" && filepath.IsAbs(path) {
			g.folders = append(g.folders, signIn{path: filepath.Clean(path), provider: provider, why: why})
		}
	}
	if h := getenv("HOME"); h != "" {
		add(filepath.Join(h, ".claude"), Claude, "Claude Code's sign-in folder")
		add(filepath.Join(h, ".claude.json"), "", "Claude Code's sign-in file")
		add(filepath.Join(h, ".codex"), Codex, "Codex's sign-in folder")
	}
	add(getenv(Variable(Claude)), Claude, "the sign-in folder CLAUDE_CONFIG_DIR names")
	add(getenv(Variable(Codex)), Codex, "the sign-in folder CODEX_HOME names")
	return g
}

// owner is the sign-in folder path lies in, by its name or where it
// resolves, and that folder's provider; ok is false outside every one.
func (g *Guard) owner(path string) (folder, provider, why string, ok bool) {
	path = filepath.Clean(path)
	real := realPath(path)
	for _, f := range g.folders {
		if within(path, f.path) || within(real, realPath(f.path)) {
			return f.path, f.provider, f.why, true
		}
	}
	for _, p := range []string{path, real} {
		for _, root := range []string{g.accounts, realPath(g.accounts)} {
			rel, err := filepath.Rel(root, p)
			if err != nil || !within(p, root) {
				continue
			}
			parts := strings.Split(rel, string(filepath.Separator))
			if len(parts) >= 2 && knownProvider(parts[0]) && validN(parts[1]) {
				return filepath.Join(root, parts[0], parts[1]), parts[0], "account " + parts[1] + "'s sign-in folder", true
			}
			return root, "", "ProdCaptain's account sign-in folders", true
		}
	}
	return "", "", "", false
}

func knownProvider(p string) bool { _, ok := allowedReads[p]; return ok }

func validN(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && strconv.Itoa(n) == s && n >= 2 && n <= MaxPerProvider
}

// CheckRead refuses a read of path inside a sign-in folder, unless E5 allows
// it there. A path outside every sign-in folder is not the guard's.
func (g *Guard) CheckRead(path string) error {
	folder, provider, why, ok := g.owner(path)
	if !ok {
		return nil
	}
	if provider == "" {
		return &GuardError{Op: "read", Path: path, Why: "it is in " + why}
	}
	return g.CheckReadIn(provider, folder, filepath.Join(folder, relTo(folder, path)))
}

// CheckReadIn is CheckRead for a read inside folder, the sign-in folder of
// provider, that also refuses a read landing, through a link, in any other
// sign-in folder this guard knows: ~/.claude, ~/.codex, the folders the
// variables name, or another account's folder.
func (g *Guard) CheckReadIn(provider, folder, path string) error {
	if err := CheckRead(provider, folder, path); err != nil {
		return err
	}
	real := realPath(path)
	if other, _, why, ok := g.owner(real); ok && realPath(other) != realPath(folder) {
		return &GuardError{Op: "read", Path: path, Why: fmt.Sprintf("it leads to %s, in %s", real, why)}
	}
	return nil
}

// CheckWrite refuses a write of path inside a sign-in folder, or of a
// sign-in folder itself.
func (g *Guard) CheckWrite(path string) error {
	if _, _, why, ok := g.owner(path); ok {
		return &GuardError{Op: "write", Path: path, Why: "it is in " + why}
	}
	return nil
}

// relTo is path relative to folder, where either path or its resolved form
// lies in folder.
func relTo(folder, path string) string {
	for _, p := range []string{filepath.Clean(path), realPath(path)} {
		for _, f := range []string{folder, realPath(folder)} {
			if within(p, f) {
				rel, _ := filepath.Rel(f, p)
				return rel
			}
		}
	}
	return "."
}

// MakeAccountFolder creates the sign-in folder of account n of provider,
// empty, with its parents. It is the one write the guard makes at a sign-in
// folder: the folder itself, never anything inside it. A folder already there
// is left as it is, sign-in and all. A link anywhere on the way is refused,
// so the folder can't be made elsewhere.
func (g *Guard) MakeAccountFolder(provider string, n int) (string, error) {
	if !knownProvider(provider) || n < 2 || n > MaxPerProvider {
		return "", fmt.Errorf("no sign-in folder for %s account %d: only accounts 2 to %d have one", provider, n, MaxPerProvider)
	}
	dir := filepath.Join(g.accounts, provider, strconv.Itoa(n))
	// A variable may already name this very folder; any other overlap would
	// put one sign-in folder inside another.
	for _, f := range g.folders {
		for _, pair := range [][2]string{{dir, f.path}, {realPath(dir), realPath(f.path)}} {
			if pair[0] != pair[1] && (within(pair[0], pair[1]) || within(pair[1], pair[0])) {
				return "", &GuardError{Op: "create", Path: dir, Why: "it overlaps " + f.why + " " + f.path}
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(g.accounts), 0o700); err != nil {
		return "", err
	}
	for _, p := range []string{g.accounts, filepath.Dir(dir), dir} {
		info, err := os.Lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(p, 0o700); err != nil {
				return "", err
			}
		case err != nil:
			return "", err
		case info.Mode()&fs.ModeSymlink != 0:
			return "", &GuardError{Op: "create", Path: dir, Why: p + " is a link; make it a plain folder"}
		case !info.IsDir():
			return "", &GuardError{Op: "create", Path: dir, Why: p + " is not a folder"}
		}
	}
	return dir, nil
}

// realPath is path, cleaned, with the links of its longest existing ancestor
// resolved; the rest is joined on as it is. A link whose target doesn't exist
// yet is followed by hand, so a write through it is placed where it would
// land.
func realPath(path string) string { return resolvePath(path, 0) }

// maxLinks bounds the links resolvePath follows by hand, as the system's own
// limit on a loop of links.
const maxLinks = 40

func resolvePath(path string, links int) string {
	path = filepath.Clean(path)
	rest := ""
	for dir := path; ; {
		if info, err := os.Lstat(dir); err == nil {
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				return filepath.Join(real, rest)
			}
			if info.Mode()&fs.ModeSymlink != 0 && links < maxLinks {
				if target, err := os.Readlink(dir); err == nil {
					if !filepath.IsAbs(target) {
						target = filepath.Join(filepath.Dir(dir), target)
					}
					return resolvePath(filepath.Join(target, rest), links+1)
				}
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
