package secretscan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
)

// The planted values are put together here, so that this file is no hit.
var (
	value   = "hunter2" + "hunter2"
	aws     = "AK" + "IA" + strings.Repeat("Z", 16)
	github  = "gh" + "p_" + strings.Repeat("a1", 18)
	slack   = "xo" + "xb-" + strings.Repeat("9", 12)
	pemHead = "-----BEGIN RSA " + "PRIVATE KEY-----"
)

func write(t *testing.T, root, path, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hitsOf is a scan's hits, for the tests with no allow list.
func hitsOf(res Result, err error) ([]Hit, error) { return res.Hits, err }

// lines are hits as they are printed, sorted.
func lines(hits []Hit) []string {
	out := []string{}
	for _, h := range hits {
		out = append(out, h.String())
	}
	slices.Sort(out)
	return out
}

// Each pattern of secret-scan.sh hits, and what it leaves out doesn't, in a
// scan of the files on disk and in one of their tree. A hit is a path and a
// line, whatever the path holds, and never the value.
func TestSecretScanPatterns(t *testing.T) {
	t.Parallel()
	root, _ := gittest.Clone(t)
	for path, text := range map[string]string{
		"quoted.go":       "package x\n\nvar apiKey = \"" + value + "\"\n",
		"conf.yaml":       "a: 1\ndb_password: " + value + "\n",
		"run.sh":          "export AUTH_TOKEN=" + value + "\n",
		"aws.txt":         aws + "\n",
		"github.txt":      "x " + github + " y\n",
		"slack.txt":       slack + "\n",
		"key.txt":         pemHead + "\n",
		"with:colon 1.md": "\nsecret = '" + value + "'\n",
		"new\nline.md":    "secret = '" + value + "'\n",
		"latin1.txt":      "password = '\xe9" + value + "'\n",

		"reference.sh":  "password=$DB_PASSWORD\nexport TOKEN=\n",
		"template.yaml": "password: \"{{ .Password }}\"\nsecret: <your-secret>\n",
		"short.txt":     "password = 'abc'\n",
		"call.go":       "secret := load(name)\n",
		"yarn.lock":     "secret = '" + value + "'\n",
		"image.bin":     "\x00secret = '" + value + "'\n",
	} {
		write(t, root, path, text)
	}
	want := []string{
		`"new\nline.md":1`, "aws.txt:1", "conf.yaml:2", "github.txt:1", "key.txt:1", "latin1.txt:1",
		"quoted.go:3", "run.sh:1", "slack.txt:1", "with:colon 1.md:2",
	}

	// From a subfolder too, the whole worktree is scanned.
	write(t, root, "sub/ok.txt", "ok\n")
	onDisk, err := hitsOf(Worktree(context.Background(), filepath.Join(root, "sub")))
	if err != nil || !slices.Equal(lines(onDisk), want) {
		t.Errorf("Worktree: %q, %v; want %q", lines(onDisk), err, want)
	}
	tree, err := gitx.Repo{Dir: root}.WorktreeTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	inTree, err := hitsOf(Tree(context.Background(), root, tree, ""))
	if err != nil || !slices.Equal(lines(inTree), want) {
		t.Errorf("Tree: %q, %v; want %q", lines(inTree), err, want)
	}
	for _, v := range []string{value, aws, github, slack} {
		if strings.Contains(fmt.Sprintf("%+v %+v", onDisk, inTree), v) {
			t.Errorf("a hit holds the planted value %q", v)
		}
	}
}

// An env file in the repository is a hit by its bare path; its examples are
// not. On disk only a tracked one is, as an untracked one may be the
// operator's own; a tree holds what a commit would take.
func TestSecretScanEnvFiles(t *testing.T) {
	t.Parallel()
	root, _ := gittest.Clone(t)
	for _, path := range []string{".env", "app/.env.local", ".env.example", ".env.sample", ".env.template", "my.env"} {
		write(t, root, path, "A=1\n")
	}
	gittest.Git(t, root, "add", ".")
	gittest.Git(t, root, "commit", "-q", "-m", "env")
	write(t, root, "new/.env", "A=1\n")

	hits, err := hitsOf(Worktree(context.Background(), root))
	if want := []string{".env", "app/.env.local"}; err != nil || !slices.Equal(lines(hits), want) {
		t.Errorf("Worktree: %q, %v; want %q", lines(hits), err, want)
	}
	tree, err := gitx.Repo{Dir: root}.WorktreeTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	hits, err = hitsOf(Tree(context.Background(), root, tree, ""))
	if want := []string{".env", "app/.env.local", "new/.env"}; err != nil || !slices.Equal(lines(hits), want) {
		t.Errorf("Tree: %q, %v; want %q", lines(hits), err, want)
	}
}

// A scan that can't cover everything is an error, never a clean result: one
// with staged changes, one outside a checkout, and one that can't read a file.
func TestSecretScanFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if hits, err := hitsOf(Worktree(ctx, t.TempDir())); err == nil || errors.Is(err, ErrStaged) {
		t.Errorf("outside a checkout: %v, %v; want a failure", hits, err)
	}

	root, _ := gittest.Clone(t)
	write(t, root, "staged.txt", "ok\n")
	gittest.Git(t, root, "add", "staged.txt")
	if hits, err := hitsOf(Worktree(ctx, root)); !errors.Is(err, ErrStaged) {
		t.Errorf("staged changes: %v, %v; want ErrStaged", hits, err)
	}
	gittest.Git(t, root, "reset", "-q")

	// A blob missing from a tree that also holds a hit.
	write(t, root, "hit.txt", "secret = '"+value+"'\n")
	tree, err := gitx.Repo{Dir: root}.WorktreeTree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oid := strings.TrimSpace(gittest.Git(t, root, "hash-object", "staged.txt"))
	if err := os.Remove(filepath.Join(root, ".git", "objects", oid[:2], oid[2:])); err != nil {
		t.Fatal(err)
	}
	if hits, err := hitsOf(Tree(ctx, root, tree, "")); err == nil {
		t.Errorf("a missing blob beside a hit: %v; want a failure", hits)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	// A file, then a folder, that git can't read: alone, and beside a hit.
	write(t, root, "locked/a.txt", "ok\n")
	for _, path := range []string{"staged.txt", "locked"} {
		for _, hit := range []bool{true, false} {
			text := "ok\n"
			var want []string
			if hit {
				text, want = "secret = '"+value+"'\n", []string{"hit.txt:1"}
			}
			write(t, root, "hit.txt", text)
			p := filepath.Join(root, path)
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			hits, scanErr := hitsOf(Worktree(ctx, root))
			if err := os.Chmod(p, info.Mode()); err != nil {
				t.Fatal(err)
			}
			if scanErr == nil || !strings.Contains(scanErr.Error(), path) || strings.Contains(scanErr.Error(), "xox") {
				t.Errorf("%s unreadable, beside a hit %v: %v, %v; want a failure naming it, without the patterns", path, hit, hits, scanErr)
			}
			// Readable again, as the failure asks, the scan completes.
			if hits, err := hitsOf(Worktree(ctx, root)); err != nil || !slices.Equal(lines(hits), append([]string{}, want...)) {
				t.Errorf("%s readable again: %q, %v; want %q", path, lines(hits), err, want)
			}
		}
	}
}

// The user's git settings change neither what is scanned nor how it is read.
func TestSecretScanIgnoresGitSettings(t *testing.T) {
	t.Parallel()
	root, _ := gittest.Clone(t)
	for _, kv := range [][2]string{{"grep.column", "true"}, {"color.ui", "always"}, {"grep.patternType", "fixed"}, {"submodule.recurse", "true"}} {
		gittest.Git(t, root, "config", kv[0], kv[1])
	}
	write(t, root, "a.txt", "ok\npassword = '"+value+"'\n")
	hits, err := hitsOf(Worktree(context.Background(), root))
	if want := []string{"a.txt:2"}; err != nil || !slices.Equal(lines(hits), want) {
		t.Errorf("Worktree: %q, %v; want %q", lines(hits), err, want)
	}
}

// The user's git tracing, from the environment or from the global settings,
// changes no result: a clean checkout is clean, on disk and in a tree, and a
// file git can't read still fails the scan. It sets the environment, so it
// isn't parallel.
func TestSecretScanIgnoresGitTracing(t *testing.T) {
	ctx := context.Background()
	root, _ := gittest.Clone(t)
	write(t, root, "new.txt", "ok\n")
	tree, err := gitx.Repo{Dir: root}.WorktreeTree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings := t.TempDir()
	write(t, settings, "gitconfig", "[trace2]\n\tnormalTarget = 1\n\teventTarget = 1\n\tperfTarget = 1\n")
	for _, kv := range [][2]string{
		{"GIT_TRACE", "1"}, {"GIT_TRACE_SETUP", "1"}, {"GIT_TRACE_PERFORMANCE", "1"}, {"GIT_TRACE_REFS", "1"},
		{"GIT_TRACE2", "1"}, {"GIT_TRACE2_EVENT", "1"}, {"GIT_TRACE2_PERF", "1"},
		{"GIT_CONFIG_GLOBAL", filepath.Join(settings, "gitconfig")},
	} {
		t.Run(kv[0], func(t *testing.T) {
			t.Setenv(kv[0], kv[1])
			if hits, err := hitsOf(Worktree(ctx, root)); err != nil || len(hits) > 0 {
				t.Errorf("Worktree: %v, %v; want clean", hits, err)
			}
			if hits, err := hitsOf(Tree(ctx, root, tree, "")); err != nil || len(hits) > 0 {
				t.Errorf("Tree: %v, %v; want clean", hits, err)
			}
			if os.Geteuid() == 0 {
				t.Skip("root reads every file")
			}
			locked := filepath.Join(root, "new.txt")
			if err := os.Chmod(locked, 0); err != nil {
				t.Fatal(err)
			}
			hits, scanErr := hitsOf(Worktree(ctx, root))
			if err := os.Chmod(locked, 0o600); err != nil {
				t.Fatal(err)
			}
			if scanErr == nil || !strings.Contains(scanErr.Error(), "can't read new.txt") {
				t.Errorf("an unreadable file: %v, %v; want a failure naming it", hits, scanErr)
			}
		})
	}
}
