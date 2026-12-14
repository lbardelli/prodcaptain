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
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	write(t, root, tracked)
	for path := range tracked {
		git("add", "--", path)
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
		"projects/prodcaptain.json": `{"id": "prodcaptain", "github": {"repo": "someowner/ProdCaptain"}}`,
	})
	tracked := map[string]string{
		"cmd/prodcaptain/main.go":  "package main\n\nimport \"prodcaptain/internal/app\"\n",
		"internal/app/about.go": "// ProdCaptain runs journeys.\npackage app\n",
	}
	r := LeakCheck(LeakSources{Dir: gitTree(t, tracked, nil), Homes: []string{home}})
	if r.Status != LeakPass || r.Terms != 2 || !reflect.DeepEqual(r.Dropped, []string{ProductName}) {
		t.Fatalf("got %+v, want PASS with 2 terms (owner, owner/name) and dropped [%s]", r, ProductName)
	}

	tracked["internal/app/owner.go"] = "package app\n\n// see someowner/ProdCaptain\n"
	r = LeakCheck(LeakSources{Dir: gitTree(t, tracked, nil), Homes: []string{home}})
	want := []LeakMatch{
		{Path: "internal/app/owner.go", Line: 3, Term: "someowner/ProdCaptain"},
		{Path: "internal/app/owner.go", Line: 3, Term: "someowner"},
	}
	if r.Status != LeakFail || !reflect.DeepEqual(r.Matches, want) {
		t.Fatalf("got %+v, want FAIL with matches %+v", r, want)
	}
}

// A planted term fails the check with its file, line and term, in a tracked
// or an untracked file under a scanned folder. Other folders, ignored and
// binary files, and the engine's licence notice are not read. A checkout whose
// folder name ends in a space is scanned itself, not its clean sibling.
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
		{Path: "cmd/x/new.go", Line: 1, Term: "planted-term"},
		{Path: "skills/x/SKILL.md", Line: 3, Term: "planted-term"},
	}
	if r.Status != LeakFail || r.Terms != 1 || !reflect.DeepEqual(r.Matches, want) {
		t.Fatalf("got %+v, want FAIL with 1 term and matches %+v", r, want)
	}

	parent := t.TempDir()
	spaced := filepath.Join(parent, "tree ")
	for path, text := range map[string]string{spaced: "// planted-term\n", filepath.Join(parent, "tree"): "package a\n"} {
		if err := os.Rename(gitTree(t, map[string]string{"cmd/a.go": text}, nil), path); err != nil {
			t.Fatal(err)
		}
	}
	r = LeakCheck(LeakSources{Dir: spaced, Homes: []string{home}})
	want = []LeakMatch{{Path: "cmd/a.go", Line: 1, Term: "planted-term"}}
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

// The check never passes without scanning: no terms is NOT RUN, and a
// folder outside a checkout or a profile that is not a JSON object is ERROR,
// naming the profile, even when another source has terms.
func TestLeakCheckFailsClosed(t *testing.T) {
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(outside))
	repo := gitTree(t, map[string]string{"cmd/a.go": "package a\n"}, nil)
	terms := func(files map[string]string) string {
		home := t.TempDir()
		write(t, home, files)
		return home
	}
	for _, c := range []struct {
		name, dir, home, want, names string
	}{
		{"no terms", repo, terms(nil), LeakNotRun, ""},
		{"only the product's name", repo, terms(map[string]string{"leak-terms.txt": "ProdCaptain\n"}), LeakNotRun, ""},
		{"outside a checkout", outside, terms(map[string]string{"leak-terms.txt": "some-term\n"}), LeakError, ""},
		{"profile is not JSON", repo, terms(map[string]string{"projects/p.json": "{"}), LeakError, "p.json"},
		{"profile is null", repo, terms(map[string]string{"projects/p.json": "null", "leak-terms.txt": "some-term\n"}), LeakError, "p.json"},
	} {
		r := LeakCheck(LeakSources{Dir: c.dir, Homes: []string{c.home}})
		if r.Status != c.want || (c.want == LeakError) != (r.Error != "") || !strings.Contains(r.Error, c.names) {
			t.Errorf("%s: got %+v, want %s naming %q", c.name, r, c.want, c.names)
		}
	}
}
