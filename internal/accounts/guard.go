package accounts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The reads the path guard allows inside a sign-in folder, by provider: the
// ones the absorbed adapters need (change E5). A folder name is the whole
// subtree under it; a file name is that file only. Everything else inside a
// sign-in folder, credential files, config.toml and .claude.json included,
// is never read, and nothing inside one is ever written (P5), with one
// exception that doesn't go through this guard: prodcaptain skills link
// (ADR-013) makes ~/.claude/skills and ${CODEX_HOME:-~/.codex}/skills, with
// the sign-in folder itself when it is missing, and lstats, reads and makes
// links <name> in them. That exception is a deferred contract change of
// issue #80, for contract-doc-update.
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

func allowedList(provider string) string {
	a := allowedReads[provider]
	var names []string
	for _, t := range a.trees {
		names = append(names, t+"/")
	}
	return strings.Join(append(names, a.files...), ", ")
}

// allowedAt reports whether rel, a path inside a sign-in folder of provider,
// is one of the reads E5 allows there.
func allowedAt(provider, rel string) bool {
	allowed, ok := allowedReads[provider]
	if !ok || rel == "." {
		return false
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	return slices.Contains(allowed.trees, first) || slices.Contains(allowed.files, rel)
}

// Guard knows every sign-in folder of this machine: the CLIs' default ones,
// the ones CLAUDE_CONFIG_DIR and CODEX_HOME name, and ProdCaptain's account
// folders, each by its name and by where it resolves. It refuses any write
// inside them, and any read there that E5 doesn't allow.
type Guard struct {
	folders  []signIn
	accounts string // <prodcaptain home>/accounts, the folder of accounts 2 and 3
	// areas are the accounts folders guarded as a whole: this one, and those
	// of any guard merged in.
	areas []string
}

// Merge is a guard that knows the sign-in folders of both g and o, and makes
// account folders in g's ProdCaptain folder. A reader builds it from a child's
// environment and its own, so a folder the child's variables replace stays
// guarded.
func (g *Guard) Merge(o *Guard) *Guard {
	return &Guard{
		accounts: g.accounts,
		folders:  slices.Concat(g.folders, o.folders),
		areas:    slices.Concat(g.areas, o.areas),
	}
}

// signIn is one sign-in folder, or a sign-in file such as ~/.claude.json,
// whose provider "" allows no read.
type signIn struct {
	path, provider, why string
}

// absPath is path made absolute against the working directory, cleaned.
func absPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

// rawAbs is path made absolute against the working directory without any
// cleaning, so a .. after a link still applies where the link leads when
// realPath resolves it.
func rawAbs(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if wd, err := os.Getwd(); err == nil {
		return wd + string(filepath.Separator) + path
	}
	return path
}

// NewGuard is the guard for ProdCaptain's folder home, with the sign-in folders
// getenv gives. Relative paths are taken from the working directory, as the
// programs that use them take them.
func NewGuard(home string, getenv func(string) string) *Guard {
	g := &Guard{accounts: filepath.Join(absPath(home), "accounts")}
	g.areas = []string{g.accounts}
	add := func(path, provider, why string) {
		if path != "" {
			g.folders = append(g.folders, signIn{path: absPath(path), provider: provider, why: why})
		}
	}
	if h := getenv("HOME"); h != "" {
		add(filepath.Join(h, ".claude"), Claude, "Claude Code's sign-in folder")
		add(filepath.Join(h, ".claude.json"), "", "Claude Code's sign-in file")
		add(filepath.Join(h, ".codex"), Codex, "Codex's sign-in folder")
	}
	add(getenv(Variable(Claude)), Claude, "the sign-in folder CLAUDE_CONFIG_DIR names")
	add(getenv(Variable(Codex)), Codex, "the sign-in folder CODEX_HOME names")
	for _, p := range Providers {
		for n := 2; n <= MaxPerProvider; n++ {
			add(filepath.Join(g.accounts, p, strconv.Itoa(n)), p, fmt.Sprintf("%s account %d's sign-in folder", p, n))
		}
	}
	return g
}

// hit is a sign-in folder a path lies in, and where in it.
type hit struct {
	signIn
	rel string
}

// hits are every sign-in folder path lies in, by its name or where it
// resolves, each with path's place in it. Nested folders each count, so a
// sign-in folder inside another's allowed folder is still guarded. Anything
// under the accounts folder but outside an account's own folder counts as a
// sign-in place that allows nothing.
func (g *Guard) hits(path string) []hit {
	// The spelling, cleaned, for the folders path names; where it leads,
	// resolved from the path as given, for the folders it reaches.
	paths := []string{absPath(path), realPath(rawAbs(path))}
	ups := [][]step{ancestry(paths[0]), ancestry(paths[1])}
	var out []hit
	add := func(f signIn) bool {
		found := false
		for _, root := range []string{f.path, realPath(f.path)} {
			rootInfo := statOrNil(root)
			for i, p := range paths {
				if rel, ok := relIn(p, ups[i], root, rootInfo); ok {
					out = append(out, hit{signIn: f, rel: rel})
					found = true
				}
			}
		}
		return found
	}
	var inAccount []string
	for _, f := range g.folders {
		if add(f) {
			inAccount = append(inAccount, f.path)
		}
	}
	for _, area := range g.areas {
		if !slices.ContainsFunc(inAccount, func(p string) bool { return strings.HasPrefix(p, area+string(filepath.Separator)) }) {
			add(signIn{path: area, why: "ProdCaptain's account sign-in folders"})
		}
	}
	return out
}

// CheckRead refuses a read of path that is, or resolves, inside a sign-in
// folder anywhere E5 doesn't allow. A path outside every sign-in folder is
// not the guard's.
func (g *Guard) CheckRead(path string) error {
	for _, h := range g.hits(path) {
		if !allowedAt(h.provider, h.rel) {
			if h.provider == "" {
				return &GuardError{Op: "read", Path: path, Why: "it is in " + h.why + " " + h.path}
			}
			return &GuardError{Op: "read", Path: path, Why: fmt.Sprintf("it is, or leads to, %s in %s %s, outside the reads E5 allows (%s)", h.rel, h.why, h.path, allowedList(h.provider))}
		}
	}
	return nil
}

// CheckReadIn is CheckRead for a read named inside folder, the sign-in
// folder of provider that the reader uses, which this guard learns if it
// didn't know it: path must lie in folder.
func (g *Guard) CheckReadIn(provider, folder, path string) error {
	if _, ok := allowedReads[provider]; !ok {
		return &GuardError{Op: "read", Path: path, Why: fmt.Sprintf("unknown provider %q", provider)}
	}
	if !filepath.IsAbs(folder) || !filepath.IsAbs(path) {
		return &GuardError{Op: "read", Path: path, Why: fmt.Sprintf("the sign-in folder %q and the path must be absolute", folder)}
	}
	folder = filepath.Clean(folder)
	if !insideFS(filepath.Clean(path), folder) {
		return &GuardError{Op: "read", Path: path, Why: "it is not in the sign-in folder " + folder}
	}
	withFolder := &Guard{accounts: g.accounts, areas: g.areas, folders: append(slices.Clone(g.folders), signIn{path: folder, provider: provider, why: provider + "'s sign-in folder"})}
	return withFolder.CheckRead(path)
}

// ContainsSignIn reports a sign-in folder that lies inside dir, by its name
// or where it resolves, or is dir: reads confined to dir, as through os.Root,
// could reach it. It names the first one found.
func (g *Guard) ContainsSignIn(dir string) (string, bool) {
	dirs := []string{absPath(dir), realPath(rawAbs(dir))}
	all := slices.Clone(g.folders)
	for _, area := range g.areas {
		all = append(all, signIn{path: area})
	}
	for _, f := range all {
		if f.path == "" {
			continue
		}
		for _, p := range []string{f.path, realPath(f.path)} {
			for _, d := range dirs {
				if insideFS(p, d) {
					return f.path, true
				}
			}
		}
	}
	return "", false
}

// CheckWrite refuses a write of path that is, or resolves, inside a sign-in
// folder, or is a sign-in folder itself.
func (g *Guard) CheckWrite(path string) error {
	if hs := g.hits(path); len(hs) > 0 {
		return &GuardError{Op: "write", Path: path, Why: "it is in " + hs[0].why + " " + hs[0].path}
	}
	return nil
}

func knownProvider(p string) bool { _, ok := allowedReads[p]; return ok }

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
			if !sameFS(pair[0], pair[1]) && (insideFS(pair[0], pair[1]) || insideFS(pair[1], pair[0])) {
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

// realPath is where path leads on disk: its components are taken in order,
// as the system takes them, each link followed where it stands, and each ..
// applied to the folder reached so far, never to the spelling. The rest of
// the path, from the first entry that doesn't exist, is joined on as it is. A
// link whose target doesn't exist yet is followed too, so a write through it
// is placed where it would land.
func realPath(path string) string { return resolvePath(path, 0) }

// maxLinks bounds the links resolvePath follows, as the system's own limit
// on a loop of links.
const maxLinks = 40

func resolvePath(path string, links int) string {
	path = rawAbs(path)
	parts := strings.Split(path, string(filepath.Separator))
	cur := string(filepath.Separator)
	for i, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		if err != nil {
			return filepath.Join(append([]string{next}, parts[i+1:]...)...)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(next)
			if err != nil || links >= maxLinks {
				return filepath.Join(append([]string{next}, parts[i+1:]...)...)
			}
			if !filepath.IsAbs(target) {
				target = cur + string(filepath.Separator) + target
			}
			return resolvePath(target+string(filepath.Separator)+strings.Join(parts[i+1:], string(filepath.Separator)), links+1)
		}
		cur = next
	}
	return cur
}

// step is one existing folder or file on a path's way up, as the system
// finds it.
type step struct {
	info os.FileInfo
	at   string
}

// ancestry is every existing entry from path up to the file system's root,
// nearest first.
func ancestry(path string) []step {
	var out []step
	for dir := path; ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil {
			out = append(out, step{info: info, at: dir})
		}
		if filepath.Dir(dir) == dir {
			return out
		}
	}
}

func statOrNil(path string) os.FileInfo {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	return info
}

// relIn is path's place inside root, by its spelling, else by the entries
// on disk: an entry on path's way up (up, from ancestry) that is root itself
// puts path inside it. So another spelling of a folder, such as ~/.CODEX on a
// volume that ignores case, still counts as that folder.
func relIn(path string, up []step, root string, rootInfo os.FileInfo) (string, bool) {
	if within(path, root) {
		rel, _ := filepath.Rel(root, path)
		return rel, true
	}
	if rootInfo == nil {
		return "", false
	}
	for _, s := range up {
		if os.SameFile(s.info, rootInfo) {
			rel, _ := filepath.Rel(s.at, path)
			return rel, true
		}
	}
	return "", false
}

// insideFS reports whether path is root or inside it, by spelling or by the
// entries on disk.
func insideFS(path, root string) bool {
	_, ok := relIn(path, ancestry(path), root, statOrNil(root))
	return ok
}

// sameFS reports whether a and b are the same entry, by spelling or on disk.
func sameFS(a, b string) bool {
	if a == b {
		return true
	}
	ai, bi := statOrNil(a), statOrNil(b)
	return ai != nil && bi != nil && os.SameFile(ai, bi)
}

// within reports whether path is root or inside it, by spelling.
func within(path, root string) bool {
	if root == string(filepath.Separator) {
		return true
	}
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}
