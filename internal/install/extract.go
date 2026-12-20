package install

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// extract unpacks the gzipped tar at archive into dest. It refuses an entry
// with an absolute path or a .. element, a link whose target is absolute or
// outside dest, an entry that would be written through a link, and anything
// that isn't a file, a folder or a link. Every write goes through the guard.
// Once every entry is out, each link must resolve inside dest (linksInside).
func extract(g *guard, archive, dest string) error {
	if err := unpack(g, archive, dest); err != nil {
		return err
	}
	return linksInside(dest)
}

// linksInside refuses a link under dest that, followed through any chain of
// links, leaves dest at any step, even to come back in by dest's own name, or
// leads to nothing. A link's text can stay inside dest while a link it passes
// through takes it out (a/b -> .., a/c -> b/../x), and a link can name an
// entry later in the archive, so this runs on the result. dest is renamed
// into place afterwards, so a route through its name would break there.
// os.Root follows each path one step at a time and refuses any step out.
func linksInside(dest string) error {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink == 0 {
			return err
		}
		rel, _ := filepath.Rel(dest, path)
		_, err = root.Stat(rel)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("link %q leads nowhere it can be followed: %w", filepath.ToSlash(rel), err)
		case err != nil:
			return fmt.Errorf("link %q points outside the folder on its way: %w", filepath.ToSlash(rel), err)
		}
		return nil
	})
}

// unpack writes every entry of the archive into dest.
func unpack(g *guard, archive, dest string) error {
	f, err := os.Open(archive) // #nosec G304 -- the archive in the temp folder, its sha256 checked
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name, err := entryName(hdr.Name)
		if err != nil {
			return err
		}
		if name == "." {
			if hdr.Typeflag == tar.TypeDir {
				continue
			}
			return fmt.Errorf("entry %q has no name", hdr.Name)
		}
		if err := noLinkOnTheWay(dest, name); err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if err := g.mkdirAll(filepath.Dir(target)); err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = g.mkdirAll(target)
		case tar.TypeReg, tar.TypeRegA: //nolint:staticcheck // TypeRegA: old archives' regular files
			mode := os.FileMode(0o644)
			if hdr.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755
			}
			err = g.writeFile(target, tr, mode)
		case tar.TypeSymlink:
			if err = linkInside(name, hdr.Linkname, true); err == nil {
				err = g.symlink(hdr.Linkname, target)
			}
		case tar.TypeLink:
			if err = linkInside(name, hdr.Linkname, false); err == nil {
				err = noLinkOnTheWay(dest, path.Clean(hdr.Linkname))
			}
			if err == nil {
				err = g.link(filepath.Join(dest, filepath.FromSlash(path.Clean(hdr.Linkname))), target)
			}
		default:
			err = fmt.Errorf("entry %q is not a file, folder or link (type %q)", hdr.Name, hdr.Typeflag)
		}
		if err != nil {
			return err
		}
	}
}

// entryName is an archive entry's name, cleaned and relative. An absolute
// name, or one with a .. element, is refused.
func entryName(name string) (string, error) {
	if name == "" {
		return "", errors.New("an entry has no name")
	}
	if strings.HasPrefix(name, "/") || filepath.IsAbs(name) {
		return "", fmt.Errorf("entry %q has an absolute path", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", fmt.Errorf("entry %q leaves the folder", name)
		}
	}
	return path.Clean(name), nil
}

// linkInside refuses a link entry called name whose target is absolute or
// outside the folder. A symlink's target is relative to the link's own
// folder, a hard link's to the archive's root.
func linkInside(name, target string, symlink bool) error {
	if target == "" || strings.HasPrefix(target, "/") || filepath.IsAbs(target) {
		return fmt.Errorf("link %q points to the absolute path %q", name, target)
	}
	resolved := path.Clean(target)
	if symlink {
		resolved = path.Join(path.Dir(name), target)
	}
	if resolved == ".." || strings.HasPrefix(resolved, "../") {
		return fmt.Errorf("link %q points outside the folder, to %q", name, target)
	}
	return nil
}

// noLinkOnTheWay refuses an entry called name when a folder on its way, or
// the entry itself, is already a link: writing through it could land outside
// dest.
func noLinkOnTheWay(dest, name string) error {
	at := dest
	for _, part := range strings.Split(name, "/") {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("entry %q would be written through the link %s", name, at)
		}
	}
	return nil
}
