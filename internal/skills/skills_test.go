package skills

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// content is a binary's content with two skills and a folder that is not
// one.
func content() fstest.MapFS {
	return fstest.MapFS{
		"skills/alpha/SKILL.md":        {Data: []byte("alpha")},
		"skills/alpha/references/x.md": {Data: []byte("x")},
		"skills/beta/SKILL.md":         {Data: []byte("beta")},
		"skills/notes/README.md":       {Data: []byte("not a skill")},
		"workflows/w.yaml":             {Data: []byte("w")},
	}
}

// linker links content's skills under a new home into two new targets.
func linker(t *testing.T) *Linker {
	t.Helper()
	return &Linker{Home: t.TempDir(), Version: "v1.0.0", Content: content(), Targets: []string{t.TempDir(), t.TempDir()}}
}

func run(t *testing.T, l *Linker) Result {
	t.Helper()
	res, err := l.Run()
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	return res
}

// statuses are the links' states by path.
func statuses(res Result) map[string]string {
	out := map[string]string{}
	for _, lk := range res.Links {
		out[lk.Path] = lk.Status
	}
	return out
}

// want is every skill of names in every target of l, in status.
func want(l *Linker, status string, names ...string) map[string]string {
	out := map[string]string{}
	for _, dir := range l.Targets {
		for _, n := range names {
			out[filepath.Join(dir, n)] = status
		}
	}
	return out
}

func readlink(t *testing.T, p string) string {
	t.Helper()
	to, err := os.Readlink(p)
	if err != nil {
		t.Fatalf("%s is not a link: %v", p, err)
	}
	return to
}

func read(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// noScratch fails t when the skills folder holds a scratch entry.
func noScratch(t *testing.T, l *Linker) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(l.Home, "skills"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("%s is left in the skills folder", e.Name())
		}
	}
}

// Link extracts the binary's skills into <home>/skills/<version>, points
// current at that folder, and links each skill, and only skills, into every
// target through current. A second run changes nothing.
func TestLinkExtractsAndLinks(t *testing.T) {
	t.Parallel()
	l := linker(t)
	res := run(t, l)
	version := filepath.Join(l.Home, "skills", "v1.0.0")
	current := filepath.Join(l.Home, "skills", "current")
	if res.Source != version || res.Current != current || readlink(t, current) != version {
		t.Errorf("source %s, current %s -> %s; want current -> %s", res.Source, res.Current, readlink(t, current), version)
	}
	if got := read(t, filepath.Join(version, "alpha", "references", "x.md")); got != "x" {
		t.Errorf("extracted references/x.md holds %q, want %q", got, "x")
	}
	if got, w := statuses(res), want(l, Linked, "alpha", "beta"); !reflect.DeepEqual(got, w) {
		t.Errorf("links %v, want %v", got, w)
	}
	for _, dir := range l.Targets {
		if to := readlink(t, filepath.Join(dir, "alpha")); to != filepath.Join(current, "alpha") {
			t.Errorf("%s/alpha -> %s, want current/alpha", dir, to)
		}
		if got := read(t, filepath.Join(dir, "beta", "SKILL.md")); got != "beta" {
			t.Errorf("beta/SKILL.md through the link holds %q", got)
		}
	}
	info, err := os.Stat(version)
	if err != nil {
		t.Fatal(err)
	}
	again := run(t, l)
	if got, w := statuses(again), want(l, AlreadyLinked, "alpha", "beta"); !reflect.DeepEqual(got, w) {
		t.Errorf("second run's links %v, want %v", got, w)
	}
	if after, err := os.Stat(version); err != nil || !os.SameFile(info, after) {
		t.Errorf("the second run replaced %s, which already held the skills (%v)", version, err)
	}
	noScratch(t, l)
}

// An extracted folder that no longer matches the binary's skills is
// extracted again.
func TestLinkRepairsChangedExtraction(t *testing.T) {
	t.Parallel()
	l := linker(t)
	run(t, l)
	x := filepath.Join(l.Home, "skills", "v1.0.0", "alpha", "references", "x.md")
	if err := os.WriteFile(x, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(l.Home, "skills", "v1.0.0", "beta", "extra.md")
	if err := os.WriteFile(extra, []byte("extra"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, l)
	if got := read(t, x); got != "x" {
		t.Errorf("x.md holds %q after a run, want the binary's %q", got, "x")
	}
	if _, err := os.Stat(extra); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file the binary doesn't have is still there (stat: %v)", err)
	}
	noScratch(t, l)
}

// A foreign entry, such as a folder or a link to another checkout, is left
// untouched and reported. Once the operator removes it, as the report says,
// the next run links it.
func TestLinkLeavesForeignEntriesUntouched(t *testing.T) {
	t.Parallel()
	l := linker(t)
	dir := l.Targets[0]
	if err := os.MkdirAll(filepath.Join(dir, "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(dir, "alpha", "SKILL.md")
	if err := os.WriteFile(own, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "beta")
	if err := os.Symlink(elsewhere, filepath.Join(dir, "beta")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got := statuses(run(t, l))
		w := want(l, Linked, "alpha", "beta")
		w[filepath.Join(dir, "alpha")] = Foreign
		w[filepath.Join(dir, "beta")] = Foreign
		for p, s := range got {
			if s == AlreadyLinked {
				got[p] = Linked // the second run finds the first run's links
			}
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("links %v, want %v", got, w)
		}
		if read(t, own) != "mine" || readlink(t, filepath.Join(dir, "beta")) != elsewhere {
			t.Errorf("a foreign entry was changed")
		}
	}
	for _, n := range []string{"alpha", "beta"} {
		if err := os.RemoveAll(filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	got := statuses(run(t, l))
	if got[filepath.Join(dir, "alpha")] != Linked || got[filepath.Join(dir, "beta")] != Linked {
		t.Errorf("after removing the foreign entries: %v, want both linked", got)
	}
}

// --from links a checkout's skills: current points at its skills folder,
// and nothing is extracted. Linking the binary's skills afterwards only
// moves current; the links stay.
func TestLinkFromCheckout(t *testing.T) {
	t.Parallel()
	checkout := t.TempDir()
	for _, n := range []string{"alpha", "beta"} {
		p := filepath.Join(checkout, "skills", n, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("checkout "+n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	l := linker(t)
	l.From = checkout
	res := run(t, l)
	current := filepath.Join(l.Home, "skills", "current")
	if src := filepath.Join(checkout, "skills"); res.Source != src || readlink(t, current) != src {
		t.Errorf("current -> %s, want %s", readlink(t, current), src)
	}
	if got, w := statuses(res), want(l, Linked, "alpha", "beta"); !reflect.DeepEqual(got, w) {
		t.Errorf("links %v, want %v", got, w)
	}
	if got := read(t, filepath.Join(l.Targets[1], "alpha", "SKILL.md")); got != "checkout alpha" {
		t.Errorf("alpha through the link holds %q, want the checkout's", got)
	}
	if _, err := os.Stat(filepath.Join(l.Home, "skills", "v1.0.0")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("--from extracted the binary's skills (stat: %v)", err)
	}
	l.From = ""
	res = run(t, l)
	if got, w := statuses(res), want(l, AlreadyLinked, "alpha", "beta"); !reflect.DeepEqual(got, w) {
		t.Errorf("links after switching to the binary %v, want %v", got, w)
	}
	if got := read(t, filepath.Join(l.Targets[1], "alpha", "SKILL.md")); got != "alpha" {
		t.Errorf("alpha through the link holds %q, want the binary's", got)
	}
	noScratch(t, l)
}

// A --from folder without skills, whether it has no skills/ folder or one
// in which no folder holds a SKILL.md, is refused before anything is
// written.
func TestLinkRefusesCheckoutWithoutSkills(t *testing.T) {
	t.Parallel()
	for name, files := range map[string][]string{
		"no skills folder":        nil,
		"skills folder, no skill": {"skills/notes/README.md", "skills/SKILL.md"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := linker(t)
			l.From = t.TempDir()
			for _, f := range files {
				p := filepath.Join(l.From, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := l.Run()
			var r *Refusal
			if !errors.As(err, &r) || !strings.Contains(r.Message, "not a folder of skills") {
				t.Fatalf("got %v, want a refusal", err)
			}
			if _, err := os.Stat(filepath.Join(l.Home, "skills")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused link wrote the skills folder (stat: %v)", err)
			}
			for _, dir := range l.Targets {
				if entries, _ := os.ReadDir(dir); len(entries) != 0 {
					t.Errorf("a refused link wrote into %s", dir)
				}
			}
		})
	}
}

// current that is not a link is refused before anything is written, and
// left as it is; once moved away, as the refusal says, the link goes
// through.
func TestLinkRefusesCurrentThatIsNotALink(t *testing.T) {
	t.Parallel()
	l := linker(t)
	current := filepath.Join(l.Home, "skills", "current")
	if err := os.MkdirAll(current, 0o755); err != nil {
		t.Fatal(err)
	}
	version := filepath.Join(l.Home, "skills", "v1.0.0")
	_, err := l.Run()
	var r *Refusal
	if !errors.As(err, &r) || !strings.Contains(r.Message, "is not a link") {
		t.Fatalf("got %v, want a refusal", err)
	}
	if info, err := os.Lstat(current); err != nil || !info.IsDir() {
		t.Errorf("current was changed (%v)", err)
	}
	if _, err := os.Lstat(version); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused link extracted %s (lstat: %v)", version, err)
	}
	for _, dir := range l.Targets {
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("the refused link wrote into %s", dir)
		}
	}
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	run(t, l)
	if readlink(t, current) != version {
		t.Errorf("after moving current away, current -> %s, want %s", readlink(t, current), version)
	}
}

// When the new folder can't be renamed into place, extract puts the
// earlier folder back as it was, and leaves no scratch folder.
func TestExtractKeepsEarlierFolderOnFailedRename(t *testing.T) {
	t.Parallel()
	l := linker(t)
	run(t, l)
	root := filepath.Join(l.Home, "skills")
	dir := filepath.Join(root, "v1.0.0")
	x := filepath.Join(dir, "alpha", "references", "x.md")
	if err := os.WriteFile(x, []byte("earlier"), 0o644); err != nil {
		t.Fatal(err)
	}
	content, err := fs.Sub(content(), "skills")
	if err != nil {
		t.Fatal(err)
	}
	failNew := func(from, to string) error {
		if strings.HasPrefix(filepath.Base(from), ".extract-") {
			return errors.New("rename refused")
		}
		return os.Rename(from, to)
	}
	if err := extract(content, root, dir, failNew); err == nil || !strings.Contains(err.Error(), "rename refused") {
		t.Fatalf("extract with a failing rename: %v, want its error", err)
	}
	if got := read(t, x); got != "earlier" {
		t.Errorf("x.md holds %q after the failed extract, want the earlier folder's %q", got, "earlier")
	}
	noScratch(t, l)
}
