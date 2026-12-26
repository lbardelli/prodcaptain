// Package skills is prodcaptain skills link (ADR-013): it puts the skills
// where Claude Code and Codex find them, for native use without a run. It
// extracts the binary's skills into <home>/skills/<version>/, or takes a
// checkout's skills/ folder, and points <home>/skills/current at that
// folder. Each skill is then linked as <target>/<name> to current/<name>,
// so a later link of another version or checkout only moves current. An
// entry that is not such a link is foreign, and is left untouched.
package skills

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// The states of one skill's link.
const (
	Linked        = "linked"         // made now
	AlreadyLinked = "already_linked" // there already
	Foreign       = "foreign"        // another entry has the name: left untouched
)

// Link is one skill's entry in one target folder.
type Link struct {
	Path   string `json:"path"`
	Target string `json:"target"`
	Status string `json:"status"`
}

// Result is what Run did: the folder current points at, and each link.
type Result struct {
	Source  string `json:"source"`
	Current string `json:"current"`
	Links   []Link `json:"links"`
}

// Refusal is a link that changed nothing, with the action that resolves it.
type Refusal struct {
	Message string
	Next    string
}

func (r *Refusal) Error() string { return r.Message }

// Linker links one set of skills.
type Linker struct {
	// Home is ProdCaptain's folder; the skills go under Home/skills.
	Home string
	// Version names the folder the binary's skills are extracted into.
	Version string
	// Content is the binary's content, with the skills under skills/<name>/.
	Content fs.FS
	// From is a checkout whose skills/ folder is linked in place of the
	// binary's skills; empty means the binary's.
	From string
	// Targets are the folders each skill is linked into.
	Targets []string
}

// Run extracts or finds the skills, points current at them and links each
// one into every target. Running it again changes nothing.
func (l *Linker) Run() (Result, error) {
	root := filepath.Join(l.Home, "skills")
	current := filepath.Join(root, "current")
	if err := checkCurrent(current); err != nil {
		return Result{}, err
	}
	var source string
	var names []string
	var err error
	if l.From != "" {
		source = filepath.Join(l.From, "skills")
		names, err = skillNames(os.DirFS(source))
		if err == nil && len(names) == 0 {
			err = errors.New("it holds no skill")
		}
		if err != nil {
			return Result{}, &Refusal{
				Message: fmt.Sprintf("%s is not a folder of skills: %v", source, err),
				Next:    "name with --from a checkout of ProdCaptain, whose skills/ folder holds a SKILL.md in each skill's folder",
			}
		}
	} else {
		if err := checkVersion(l.Version); err != nil {
			return Result{}, err
		}
		content, err := fs.Sub(l.Content, "skills")
		if err != nil {
			return Result{}, err
		}
		if names, err = skillNames(content); err != nil {
			return Result{}, err
		}
		source = filepath.Join(root, l.Version)
		if err := extract(content, root, source, os.Rename); err != nil {
			return Result{}, err
		}
	}
	if err := pointAt(root, current, source); err != nil {
		return Result{}, err
	}
	res := Result{Source: source, Current: current}
	for _, dir := range l.Targets {
		for _, name := range names {
			lk, err := link(filepath.Join(dir, name), filepath.Join(current, name))
			if err != nil {
				return Result{}, err
			}
			res.Links = append(res.Links, lk)
		}
	}
	return res, nil
}

// checkVersion refuses a version that can't name a folder of its own under
// Home/skills.
func checkVersion(v string) error {
	if v == "" || v == "." || v == ".." || v == "current" || strings.HasPrefix(v, ".") || strings.ContainsAny(v, `/\`) {
		return fmt.Errorf("the binary's version %q can't name a skills folder", v)
	}
	return nil
}

// skillNames are the folders of fsys that hold a SKILL.md, in order.
func skillNames(fsys fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if info, err := fs.Stat(fsys, path.Join(e.Name(), "SKILL.md")); err == nil && info.Mode().IsRegular() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// extract writes content into dir, unless dir already holds exactly it. It
// writes a new folder beside dir and renames it into place with rename, so
// dir is never left half written; when that rename fails, the earlier dir
// is put back.
func extract(content fs.FS, root, dir string, rename func(from, to string) error) error {
	want, err := tree(content)
	if err != nil {
		return err
	}
	if have, err := tree(os.DirFS(dir)); err == nil && maps.Equal(have, want) {
		return nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(root, ".extract-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, p := range slices.Sorted(maps.Keys(want)) {
		dst := filepath.Join(tmp, filepath.FromSlash(p))
		if want[p] == dirEntry {
			err = os.MkdirAll(dst, 0o755)
		} else {
			err = os.WriteFile(dst, []byte(want[p]), 0o644)
		}
		if err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err != nil {
		return rename(tmp, dir)
	}
	old := filepath.Join(root, ".old-"+random())
	if err := rename(dir, old); err != nil {
		return err
	}
	if err := rename(tmp, dir); err != nil {
		return errors.Join(err, rename(old, dir))
	}
	_ = os.RemoveAll(old) // a folder left behind holds nothing current names
	return nil
}

// dirEntry marks a folder in a tree.
const dirEntry = "\x00dir"

// tree is every entry under fsys's root, by its slash path: a file as its
// bytes, a folder as dirEntry, anything else as a mark that equals no file.
func tree(fsys fs.FS) (map[string]string, error) {
	out := map[string]string{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case p == ".":
		case d.IsDir():
			out[p] = dirEntry
		case d.Type().IsRegular():
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			out[p] = string(data)
		default:
			out[p] = "\x00" + d.Type().String()
		}
		return nil
	})
	return out, err
}

// checkCurrent refuses anything at current but a link, before Run writes
// anything.
func checkCurrent(current string) error {
	info, err := os.Lstat(current)
	switch {
	case err == nil && info.Mode()&fs.ModeSymlink == 0:
		return &Refusal{
			Message: fmt.Sprintf("%s is not a link", current),
			Next:    fmt.Sprintf("move %s out of the way, then run prodcaptain skills link again", current),
		}
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	return nil
}

// pointAt makes current, which checkCurrent has passed, a link to source,
// replacing an earlier link by rename so current always names a folder.
func pointAt(root, current, source string) error {
	if to, err := os.Readlink(current); err == nil && to == source {
		return nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(root, ".current-"+random())
	if err := os.Symlink(source, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, current); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// link makes p a link to target when nothing is at p, and leaves anything
// else at p as it is.
func link(p, target string) (Link, error) {
	lk := Link{Path: p, Target: target}
	_, err := os.Lstat(p)
	switch {
	case err == nil:
		if to, err := os.Readlink(p); err == nil && to == target {
			lk.Status = AlreadyLinked
		} else {
			lk.Status = Foreign
		}
		return lk, nil
	case !errors.Is(err, fs.ErrNotExist):
		return lk, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return lk, err
	}
	if err := os.Symlink(target, p); err != nil {
		return lk, err
	}
	lk.Status = Linked
	return lk, nil
}

// random is a short name part no other run of link uses.
func random() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
