package secretscan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

func TestInherited(t *testing.T) {
	t.Parallel()
	old, moved := Hit{"a", 1, "s1"}, Hit{"a", 7, "s1"}
	for _, c := range []struct {
		name       string
		hits, base []Hit
		want       bool
	}{
		{"no hit", nil, []Hit{old}, false},
		{"moved", []Hit{moved}, []Hit{old}, true},
		{"one is new", []Hit{old, {"b", 1, "s1"}}, []Hit{old}, false},
		{"changed", []Hit{{"a", 1, "s2"}}, []Hit{old}, false},
		{"env file", []Hit{{Path: ".env"}}, []Hit{{Path: ".env"}}, true},
	} {
		if got := Inherited(c.hits, c.base); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
