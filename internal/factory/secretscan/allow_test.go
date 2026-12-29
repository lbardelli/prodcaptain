package secretscan

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
)

func commitAll(t *testing.T, root, message string) string {
	t.Helper()
	gittest.Git(t, root, "add", "-A")
	gittest.Git(t, root, "commit", "-q", "-m", message)
	return strings.TrimSpace(gittest.Git(t, root, "rev-parse", "HEAD"))
}

func treeOf(t *testing.T, root string) string {
	t.Helper()
	tree, err := gitx.Repo{Dir: root}.WorktreeTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// An AWS access key ID is upper case: the same letters in any case, as in
// Base64 text, are no hit, and the other rules still ignore case.
func TestAWSKeyMatchesCase(t *testing.T) {
	t.Parallel()
	root, _ := gittest.Clone(t)
	write(t, root, "image.html", "data:image/jpeg;base64,x"+"ak"+"IA"+strings.Repeat("zQ", 8)+"/9\n")
	write(t, root, "key.txt", aws+"\n")
	write(t, root, "both.txt", "PASSWORD = '"+aws+"'\n")
	want := []string{"both.txt:1", "key.txt:1"}
	res, err := Worktree(context.Background(), root)
	if err != nil || !slices.Equal(lines(res.Hits), want) {
		t.Errorf("Worktree: %q, %v; want %q, a line two rules match once", lines(res.Hits), err, want)
	}
	res, err = Tree(context.Background(), root, treeOf(t, root), "")
	if err != nil || !slices.Equal(lines(res.Hits), want) {
		t.Errorf("Tree: %q, %v; want %q", lines(res.Hits), err, want)
	}
}

// An entry accepts its line, wherever it is in its file, once it is committed
// at the revision the scan reads the list from, and only while the line is
// unchanged. It accepts the line in no other file.
func TestAllowList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, _ := gittest.Clone(t)
	line := "password = '" + value + "'"
	write(t, root, "dev.txt", "a\n"+line+"\n")
	base := commitAll(t, root, "the hit")

	hit, added, err := Allow(ctx, root, "dev.txt:2")
	if err != nil || !added || hit.String() != "dev.txt:2" {
		t.Fatalf("Allow: %v, %v, %v; want dev.txt:2 added", hit, added, err)
	}
	if _, added, err := Allow(ctx, root, "dev.txt:2"); err != nil || added {
		t.Errorf("Allow again: added %v, %v; want it there already", added, err)
	}
	data, err := os.ReadFile(filepath.Join(root, AllowFile))
	if err != nil || strings.Contains(string(data), value) || strings.Count(string(data), "\n") != 1 {
		t.Fatalf("the list is %q, %v; want one entry, without the value", data, err)
	}
	// The format of secret-scan.sh, whose hash is the one of the whole line
	// with its newline.
	if want := lineSum(line) + " dev.txt\n"; string(data) != want {
		t.Errorf("the list is %q; want %q", data, want)
	}

	// Not committed, it has no effect, and the scan says so.
	res, err := Worktree(ctx, root)
	if err != nil || !slices.Equal(lines(res.Hits), []string{"dev.txt:2"}) || !res.Uncommitted {
		t.Errorf("uncommitted: %+v, %v; want the hit, and Uncommitted", res, err)
	}
	// Nor from the tree a run would commit, or with no list.
	for _, from := range []string{"", base} {
		if res, err := Tree(ctx, root, treeOf(t, root), from); err != nil || len(res.Hits) != 1 || len(res.Accepted) != 0 {
			t.Errorf("Tree with the list of %q: %+v, %v; want the hit", from, res, err)
		}
	}

	accepted := commitAll(t, root, "accept it")
	write(t, root, "dev.txt", "a\nb\n"+line+"\n")
	res, err = Worktree(ctx, root)
	if err != nil || len(res.Hits) != 0 || !slices.Equal(lines(res.Accepted), []string{"dev.txt:3"}) || res.Uncommitted {
		t.Errorf("committed, and the line moved: %+v, %v; want dev.txt:3 accepted", res, err)
	}
	if res, err := Tree(ctx, root, treeOf(t, root), accepted); err != nil || len(res.Hits) != 0 || len(res.Accepted) != 1 {
		t.Errorf("Tree with the committed list: %+v, %v; want the line accepted", res, err)
	}

	write(t, root, "dev.txt", line+" # changed\n")
	write(t, root, "other.txt", line+"\n")
	res, err = Worktree(ctx, root)
	if want := []string{"dev.txt:1", "other.txt:1"}; err != nil || !slices.Equal(lines(res.Hits), want) || len(res.Accepted) != 0 {
		t.Errorf("the line changed, and copied to another file: %+v, %v; want %q", res, err, want)
	}
}

// Allow refuses what is no hit and an env file, and no entry accepts one.
func TestAllowRefuses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, _ := gittest.Clone(t)
	write(t, root, ".env", "A=1\n")
	write(t, root, "a.txt", "ok\npassword = '"+value+"'\n")
	write(t, root, AllowFile, "# the env file\n\n"+lineSum("")+" .env\n"+lineSum("A=1")+" .env\n")
	commitAll(t, root, "files")
	for _, place := range []string{"a.txt:1", "a.txt:9", "b.txt:2", ".env", ".env:1", "a.txt", "a.txt:0", "a.txt:x", ":2", ""} {
		var refused *Refusal
		if _, _, err := Allow(ctx, root, place); !errors.As(err, &refused) {
			t.Errorf("Allow %q: %v; want a refusal", place, err)
		}
	}
	res, err := Worktree(ctx, root)
	if want := []string{".env", "a.txt:2"}; err != nil || !slices.Equal(lines(res.Hits), want) {
		t.Errorf("Worktree: %q, %v; want %q", lines(res.Hits), err, want)
	}
}

// A list the scan can't read fails it, naming the line and not its text.
func TestAllowListMalformed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, text := range map[string]string{
		"a value": "# note\n" + value + "\n",
		"no path": "\n" + lineSum("x") + "\n",
		"short":   "\n" + lineSum("x")[:63] + " a.txt\n",
	} {
		root, _ := gittest.Clone(t)
		write(t, root, AllowFile, text)
		commit := commitAll(t, root, "list")
		_, onDisk := Worktree(ctx, root)
		_, inTree := Tree(ctx, root, commit, commit)
		for _, err := range []error{onDisk, inTree} {
			if err == nil || !strings.Contains(err.Error(), AllowFile+" line 2") || strings.Contains(err.Error(), value) {
				t.Errorf("%s: %v; want a failure naming line 2, without its text", name, err)
			}
		}
	}

	root, _ := gittest.Clone(t)
	write(t, root, "list", "")
	if err := os.Symlink("list", filepath.Join(root, AllowFile)); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "link")
	if _, err := Worktree(ctx, root); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a symbolic link: %v; want a failure", err)
	}
}

// A run's review keeps each decision on its line, wherever the line moves in
// its file; a line that changed is a new finding, undecided, and a decision
// whose line is gone is dropped. Nothing it records holds a value.
func TestReviewKeepsDecisionsByLine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	runDir := t.TempDir()
	root, _ := gittest.Clone(t)
	line := "password = '" + value + "'"
	write(t, root, "a.txt", line+"\n")
	write(t, root, "b.txt", "x\n"+line+"\n")
	write(t, root, ".env", "A=1\n")
	commitAll(t, root, "the hits") // an env file is a hit once git tracks it
	scan := func(name string) Review {
		t.Helper()
		res, err := Worktree(ctx, root)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r, err := Record(runDir, "tree-"+name, res.Hits)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return r
	}
	states := func(r Review) []string {
		var out []string
		for _, f := range r.Findings {
			out = append(out, f.Place()+" "+f.State())
		}
		return out
	}

	r := scan("first")
	// An env file, a finding by its name, comes after the lines.
	if want := []string{"a.txt:1 undecided", "b.txt:2 undecided", ".env undecided"}; !slices.Equal(states(r), want) {
		t.Fatalf("first: %q; want %q", states(r), want)
	}
	if _, _, err := Decide(runDir, "a.txt:1", Threat, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Decide(runDir, "b.txt:2", FalsePositive, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ place, decision string }{{"c.txt:1", Threat}, {".env", FalsePositive}, {"a.txt:1", "maybe"}} {
		var refused *Refusal
		if _, _, err := Decide(runDir, c.place, c.decision, time.Now()); !errors.As(err, &refused) {
			t.Errorf("Decide %s %s: %v; want a refusal", c.place, c.decision, err)
		}
	}

	// b.txt's line moves and keeps its decision; a.txt's changes, and is
	// undecided again.
	write(t, root, "b.txt", "x\ny\n"+line+"\n")
	write(t, root, "a.txt", line+" # changed\n")
	r = scan("second")
	if want := []string{"a.txt:1 undecided", "b.txt:3 pending", ".env undecided"}; !slices.Equal(states(r), want) {
		t.Errorf("second: %q; want %q", states(r), want)
	}
	if p := r.Park(); p.Kind != ParkKind || p.Tree != "tree-second" || p.Places() != "a.txt:1, b.txt:3, .env" {
		t.Errorf("park: %+v", p)
	}
	if _, _, err := Decide(runDir, "a.txt:1", Threat, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Removed, a.txt's decision goes with it.
	if err := os.Remove(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}
	r = scan("third")
	if want := []string{"b.txt:3 pending", ".env undecided"}; !slices.Equal(states(r), want) || r.Decided(Threat) || !r.Decided(FalsePositive) || !r.BaseNow {
		t.Errorf("third: %q; want %q, with no threat left", states(r), want)
	}
	data, err := os.ReadFile(filepath.Join(runDir, ReviewFile))
	if err != nil || strings.Contains(string(data), value) {
		t.Errorf("the review is %s, %v; want no value in it", data, err)
	}
}

// A finding is accepted only as the line its review recorded: once the line
// changes in the worktree, AllowFinding refuses it and writes nothing.
func TestAllowFinding(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, _ := gittest.Clone(t)
	line := "password = '" + value + "'"
	write(t, root, "a.txt", line+"\n")
	res, err := Worktree(ctx, root)
	if err != nil || len(res.Hits) != 1 {
		t.Fatalf("Worktree: %+v, %v", res, err)
	}
	f := Finding{Path: "a.txt", Line: 1, SHA256: res.Hits[0].sum}
	if !InWorktree(root, f) || InWorktree(root, Finding{Path: "a.txt", Line: 2, SHA256: f.SHA256}) || InWorktree(root, Finding{Path: "../a.txt", Line: 1, SHA256: f.SHA256}) {
		t.Errorf("InWorktree: want only the line as recorded")
	}

	write(t, root, "a.txt", "y\n"+line+" # changed\n")
	var refused *Refusal
	if _, err := AllowFinding(ctx, root, f); !errors.As(err, &refused) || InWorktree(root, f) {
		t.Errorf("a changed line: %v; want a refusal", err)
	}
	if _, err := os.Lstat(filepath.Join(root, AllowFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refusal wrote %s: %v", AllowFile, err)
	}

	write(t, root, "a.txt", "y\n"+line+"\n")
	if added, err := AllowFinding(ctx, root, f); err != nil || !added {
		t.Errorf("the line, moved: %v, %v; want it added", added, err)
	}
	if _, err := AllowFinding(ctx, root, Finding{Path: ".env"}); !errors.As(err, &refused) {
		t.Errorf("an env file: %v; want a refusal", err)
	}
}
