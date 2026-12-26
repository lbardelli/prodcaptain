package doctor

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// gitTree makes a git repository holding the tracked files, then writes the
// untracked ones beside them, and returns its root.
func gitTree(t *testing.T, tracked, untracked map[string]string) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q")
	write(t, root, tracked)
	for path := range tracked {
		git(t, root, "add", "--", path)
	}
	write(t, root, untracked)
	return root
}

// write creates each file under dir, with its folders.
func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for path, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func matchedTerms(r LeakReport) []string {
	seen := map[string]bool{}
	var terms []string
	for _, m := range r.Matches {
		if !seen[m.Term] {
			seen[m.Term] = true
			terms = append(terms, m.Term)
		}
	}
	sort.Strings(terms)
	return terms
}

// The product's own name is left out of the terms and reported, while the
// repository's owner and full name are still searched (ADR-012).
func TestLeakCheckIgnoresProductName(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	write(t, home, map[string]string{
		"projects/prodcaptain.json": `{"id": "prodcaptain", "github": {"repo": "someowner/prodcaptain"}}`,
	})
	tracked := map[string]string{
		"cmd/prodcaptain/main.go": "package main\n\nimport \"prodcaptain/internal/app\"\n",
		"internal/app/about.go":   "// ProdCaptain runs journeys.\npackage app\n",
	}
	r := LeakCheck(LeakSources{Dir: gitTree(t, tracked, nil), Homes: []string{home}})
	if r.Status != LeakPass || r.Terms != 2 || !reflect.DeepEqual(r.Dropped, []string{ProductName}) {
		t.Fatalf("got %+v, want PASS with 2 terms (owner, owner/name) and dropped [%s]", r, ProductName)
	}

	tracked["internal/app/owner.go"] = "package app\n\n// see someowner/prodcaptain\n"
	r = LeakCheck(LeakSources{Dir: gitTree(t, tracked, nil), Homes: []string{home}})
	want := []LeakMatch{
		{Path: "internal/app/owner.go", Line: 3, Term: "someowner/prodcaptain", Source: SourceStaged},
		{Path: "internal/app/owner.go", Line: 3, Term: "someowner", Source: SourceStaged},
		{Path: "internal/app/owner.go", Line: 3, Term: "someowner/prodcaptain", Source: SourceWorking},
		{Path: "internal/app/owner.go", Line: 3, Term: "someowner", Source: SourceWorking},
	}
	if r.Status != LeakFail || !reflect.DeepEqual(r.Matches, want) {
		t.Fatalf("got %+v, want FAIL with matches %+v", r, want)
	}
}

// A planted term fails the check with its file, line and term, in a tracked
// or an untracked file under a scanned folder. Other folders, ignored and
// binary files, and the engine's licence notice are not read. Staged content
// is read too, because a commit takes it, and each match names its source. A
// checkout whose folder name ends in a space is scanned itself, not its clean
// sibling.
func TestLeakCheckPlantedTermFails(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	write(t, home, map[string]string{"leak-terms.txt": "# a comment\n\n  planted-term  \n"})
	dir := gitTree(t,
		map[string]string{
			".gitignore":             "vscode/node_modules/\n",
			"skills/x/SKILL.md":      "line one\nline two\nuses Planted-Term here\n",
			"docs/notes.md":          "planted-term in docs\n",
			"internal/engine/NOTICE": "Copyright planted-term\n",
			"testdata/blob.bin":      "\x00planted-term\n",
		},
		map[string]string{
			"cmd/x/new.go":                   "// planted-term\npackage x\n",
			"vscode/node_modules/p/index.js": "planted-term\n",
		})
	r := LeakCheck(LeakSources{Dir: dir, Homes: []string{home}})
	want := []LeakMatch{
		{Path: "cmd/x/new.go", Line: 1, Term: "planted-term", Source: SourceWorking},
		{Path: "skills/x/SKILL.md", Line: 3, Term: "planted-term", Source: SourceStaged},
		{Path: "skills/x/SKILL.md", Line: 3, Term: "planted-term", Source: SourceWorking},
	}
	if r.Status != LeakFail || r.Terms != 1 || !reflect.DeepEqual(r.Matches, want) {
		t.Fatalf("got %+v, want FAIL with 1 term and matches %+v", r, want)
	}

	staged := gitTree(t, map[string]string{"cmd/edited.go": "// planted-term\n", "cmd/deleted.go": "package x\n// planted-term\n"}, nil)
	write(t, staged, map[string]string{"cmd/edited.go": "package x\n"})
	if err := os.Remove(filepath.Join(staged, "cmd", "deleted.go")); err != nil {
		t.Fatal(err)
	}
	r = LeakCheck(LeakSources{Dir: staged, Homes: []string{home}})
	want = []LeakMatch{
		{Path: "cmd/deleted.go", Line: 2, Term: "planted-term", Source: SourceStaged},
		{Path: "cmd/edited.go", Line: 1, Term: "planted-term", Source: SourceStaged},
	}
	if r.Status != LeakFail || !reflect.DeepEqual(r.Matches, want) {
		t.Fatalf("staged terms, edited or deleted in the working copy: got %+v, want FAIL with matches %+v", r, want)
	}

	parent := t.TempDir()
	spaced := filepath.Join(parent, "tree ")
	for path, text := range map[string]string{spaced: "// planted-term\n", filepath.Join(parent, "tree"): "package a\n"} {
		if err := os.Rename(gitTree(t, map[string]string{"cmd/a.go": text}, nil), path); err != nil {
			t.Fatal(err)
		}
	}
	r = LeakCheck(LeakSources{Dir: spaced, Homes: []string{home}})
	want = []LeakMatch{
		{Path: "cmd/a.go", Line: 1, Term: "planted-term", Source: SourceStaged},
		{Path: "cmd/a.go", Line: 1, Term: "planted-term", Source: SourceWorking},
	}
	if r.Status != LeakFail || !reflect.DeepEqual(r.Matches, want) {
		t.Fatalf("checkout named %q: got %+v, want FAIL with matches %+v", filepath.Base(spaced), r, want)
	}
}

// The terms come from every profile and terms file in both homes: the id,
// github.repo and github.repos[].repo with their parts, and identity_terms.
func TestLeakCheckReadsBFProfiles(t *testing.T) {
	t.Parallel()
	prodcaptainHome, bfHome := t.TempDir(), t.TempDir()
	write(t, bfHome, map[string]string{
		"projects/projid.json": `{"id": "projid", "github": {"repo": "ownr/reponame",
			"repos": [{"repo": "ownr/otherrepo", "purpose": "x"}]}, "identity_terms": ["ident-term"]}`,
		"projects/notes.txt": "not-a-profile",
		"leak-terms.txt":     "file-term\n",
	})
	write(t, prodcaptainHome, map[string]string{"leak-terms.txt": "home-term\n"})
	dir := gitTree(t, map[string]string{
		"skills/x/SKILL.md": "projid\nident-term\nfile-term\nhome-term\nownr/otherrepo\nownr/reponame\nnot-a-profile\n",
	}, nil)
	r := LeakCheck(LeakSources{Dir: dir, Homes: []string{prodcaptainHome, bfHome}})
	want := []string{"file-term", "home-term", "ident-term", "otherrepo", "ownr", "ownr/otherrepo", "ownr/reponame", "projid", "reponame"}
	if got := matchedTerms(r); r.Status != LeakFail || r.Terms != len(want) || !reflect.DeepEqual(got, want) {
		t.Fatalf("got status %s, %d terms, matched %v; want FAIL, %d terms, matched %v", r.Status, r.Terms, got, len(want), want)
	}
}

// A file named acceptance.json under a scanned folder fails the check,
// tracked or untracked, whatever it holds and even with no terms: the
// acceptance spec names private repositories (D14). A file whose name only
// ends in it, or one outside the scanned folders, does not. Moving the spec
// out, as the fix says, makes the check pass.
func TestLeakCheckFailsOnAcceptanceSpec(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	write(t, home, map[string]string{"leak-terms.txt": "some-term\n"})
	tracked := map[string]string{
		"testdata/acceptance.json":                    "{}\n",
		"internal/x/feature-brief.no-acceptance.json": "{}\n",
		"docs/acceptance.json":                        "{}\n",
	}
	dir := gitTree(t, tracked, map[string]string{"tools/acceptance.json": "{}\n"})
	want := []LeakMatch{
		{Path: "testdata/acceptance.json", Line: 0, Term: AcceptanceSpecName, Source: SourceStaged},
		{Path: "tools/acceptance.json", Line: 0, Term: AcceptanceSpecName, Source: SourceWorking},
	}
	for name, homes := range map[string][]string{"with terms": {home}, "with no terms": {t.TempDir()}} {
		r := LeakCheck(LeakSources{Dir: dir, Homes: homes})
		if r.Status != LeakFail || !reflect.DeepEqual(r.Matches, want) {
			t.Errorf("%s: got %+v, want FAIL with matches %+v", name, r, want)
		}
	}

	if err := os.Remove(filepath.Join(dir, "tools", "acceptance.json")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "rm", "-q", "--cached", "testdata/acceptance.json")
	if err := os.Remove(filepath.Join(dir, "testdata", "acceptance.json")); err != nil {
		t.Fatal(err)
	}
	if r := LeakCheck(LeakSources{Dir: dir, Homes: []string{home}}); r.Status != LeakPass {
		t.Fatalf("after moving the spec out: got %+v, want PASS", r)
	}
}

// git runs one git command in dir.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSuffix(string(out), "\n")
}

// The check never passes without scanning: no terms is NOT RUN, and a check
// that cannot scan is ERROR, even when another source has terms. Each ERROR
// gives the fix for its cause, and following that fix makes the check pass.
func TestLeakCheckFailsClosed(t *testing.T) {
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	clean := map[string]string{"cmd/a.go": "package a\n"}
	repo := gitTree(t, clean, nil)
	terms := func(files map[string]string) string {
		home := t.TempDir()
		write(t, home, files)
		return home
	}
	withTerm := map[string]string{"leak-terms.txt": "some-term\n"}
	for _, c := range []struct {
		name, dir, home, want string
	}{
		{"no terms", repo, terms(nil), LeakNotRun},
		{"only the product's name", repo, terms(map[string]string{"leak-terms.txt": "Prodcaptain\n"}), LeakNotRun},
	} {
		if r := LeakCheck(LeakSources{Dir: c.dir, Homes: []string{c.home}}); r.Status != c.want || r.Error != "" {
			t.Errorf("%s: got %+v, want %s", c.name, r, c.want)
		}
	}

	// Each case returns the folder to scan, the terms home, what the error
	// names, and the fix as the operator follows it, which gives the folder
	// to scan again.
	type setup func() (dir, home, names string, follow func() string)
	badProfile := func(text string) setup {
		return func() (string, string, string, func() string) {
			home := terms(map[string]string{"projects/p.json": text, "leak-terms.txt": "some-term\n"})
			return repo, home, "p.json", func() string {
				write(t, home, map[string]string{"projects/p.json": `{"id": "projid"}`})
				return repo
			}
		}
	}
	// unreadable makes a file unreadable; the fix gives its access back.
	unreadable := func(dir, file string) func() string {
		if err := os.Chmod(file, 0); err != nil {
			t.Fatal(err)
		}
		return func() string {
			if err := os.Chmod(file, 0o644); err != nil {
				t.Fatal(err)
			}
			return dir
		}
	}
	repairIndex := func(dir string) func() string {
		return func() string {
			index := git(t, dir, "rev-parse", "--git-path", "index")
			if !filepath.IsAbs(index) {
				index = filepath.Join(dir, index)
			}
			if err := os.Rename(index, index+".bak"); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "reset", "-q")
			git(t, dir, "add", "cmd/a.go")
			return dir
		}
	}
	for _, c := range []struct {
		name  string
		setup setup
		fix   string
	}{
		{"outside a checkout", func() (string, string, string, func() string) {
			return outside, terms(withTerm), "", func() string { return repo }
		}, fixCheckout},
		{"profile is not JSON", badProfile("{"), fixTerms},
		{"profile is null", badProfile("null"), fixTerms},
		{"damaged index", func() (string, string, string, func() string) {
			dir := gitTree(t, clean, nil)
			write(t, dir, map[string]string{".git/index": "damaged"})
			return dir, terms(withTerm), "index", repairIndex(dir)
		}, fixIndex},
		{"staged object missing", func() (string, string, string, func() string) {
			dir := gitTree(t, clean, nil)
			object := git(t, dir, "rev-parse", ":cmd/a.go")
			if err := os.Remove(filepath.Join(dir, ".git", "objects", object[:2], object[2:])); err != nil {
				t.Fatal(err)
			}
			return dir, terms(withTerm), object, repairIndex(dir)
		}, fixIndex},
		{"unreadable index", func() (string, string, string, func() string) {
			dir := gitTree(t, clean, nil)
			return dir, terms(withTerm), "index", unreadable(dir, filepath.Join(dir, ".git", "index"))
		}, fixAccess},
		{"unreadable staged object", func() (string, string, string, func() string) {
			dir := gitTree(t, clean, nil)
			object := git(t, dir, "rev-parse", ":cmd/a.go")
			return dir, terms(withTerm), object, unreadable(dir, filepath.Join(dir, ".git", "objects", object[:2], object[2:]))
		}, fixAccess},
		{"unreadable file", func() (string, string, string, func() string) {
			dir := gitTree(t, clean, nil)
			return dir, terms(withTerm), "a.go", unreadable(dir, filepath.Join(dir, "cmd", "a.go"))
		}, fixFile},
	} {
		if strings.HasPrefix(c.name, "unreadable") && os.Geteuid() == 0 {
			continue // root reads any file
		}
		dir, home, names, follow := c.setup()
		r := LeakCheck(LeakSources{Dir: dir, Homes: []string{home}})
		if r.Status != LeakError || r.Error == "" || !strings.Contains(r.Error, names) || r.Fix != c.fix {
			t.Errorf("%s: got %+v, want ERROR naming %q with fix %q", c.name, r, names, c.fix)
			continue
		}
		if r := LeakCheck(LeakSources{Dir: follow(), Homes: []string{home}}); r.Status != LeakPass {
			t.Errorf("%s: after the fix (%s), got %+v, want PASS", c.name, c.fix, r)
		}
	}
}
