package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	engexec "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/profile"
)

// The tests use real git with bare remotes, real SSH keys made with
// ssh-keygen, a real Go binary for publish, and the recording gh stub.

const (
	releaseTag = "v1.0.0"
	testTag    = "v0.0.1-test.1"
	fixRepo    = "example/product"
)

// keyPair makes an ed25519 key with no passphrase in dir, and returns its
// private half's path and its allowed_signers line.
func keyPair(t testing.TB, dir, name string) (key, allowed string) {
	t.Helper()
	key = filepath.Join(dir, name)
	runCmd(t, "", nil, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", name, "-f", key)
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return key, fmt.Sprintf("%s namespaces=\"git,%s\" %s", signer, signer, strings.TrimSpace(string(pub)))
}

func runCmd(t testing.TB, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, append(gittest.Env(os.Environ()), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func write(t testing.TB, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repo is a checkout pushed to a bare origin, whose release/allowed_signers
// holds allowed, and which ignores dist/ as the repository does.
func repo(t testing.TB, allowed string, files map[string]string) string {
	t.Helper()
	dir, _ := gittest.Clone(t)
	write(t, filepath.Join(dir, allowedSigners), allowed+"\n")
	write(t, filepath.Join(dir, ".gitignore"), "dist/\n")
	for name, text := range files {
		write(t, filepath.Join(dir, name), text)
	}
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", "release files")
	gittest.Git(t, dir, "push", "-q", "origin", "main")
	return dir
}

// signTag makes the annotated tag, signed with key.
func signTag(t testing.TB, dir, key, tag string) {
	t.Helper()
	gittest.Git(t, dir, "-c", "gpg.format=ssh", "-c", "user.signingkey="+key, "tag", "-s", tag, "-m", tag)
}

func tool(dir string, env ...string) *Tool {
	return &Tool{
		Dir: dir, Env: append(gittest.Env(os.Environ()), env...), Out: io.Discard,
		Key: filepath.Join(dir, "no-such-key"), Pacer: &ghx.Pacer{},
		// No live test, but those a test gives: TestBuildRunsLiveTests runs
		// them, and the release's own need real devices and CLIs.
		Live: []LiveTest{},
	}
}

// refusal is err as a refusal whose message holds want; it fails t otherwise.
func refusal(t *testing.T, err error, want string) *Refusal {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("got %v, want a refusal that says %q", err, want)
	}
	if !strings.Contains(r.Message, want) {
		t.Fatalf("refused with %q (next: %s), want it to say %q", r.Message, r.Next, want)
	}
	if r.Next == "" {
		t.Errorf("the refusal %q has no next action", r.Message)
	}
	return r
}

// passedTagChecks is a build that got past every check of the tag and the
// tree: the test's tool has no release key, so the next refusal is the key's.
func passedTagChecks(t *testing.T, err error) {
	t.Helper()
	refusal(t, err, "the release key")
}

func TestRefusesUnsignedTag(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		tag  []string
		want string
	}{
		{"annotated", []string{"-a", releaseTag, "-m", releaseTag}, "the tag " + releaseTag + " is not signed"},
		{"lightweight", []string{releaseTag}, "the tag " + releaseTag + " is not signed: it is a lightweight tag"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			key, allowed := keyPair(t, t.TempDir(), "release")
			dir := repo(t, allowed, nil)
			gittest.Git(t, dir, append([]string{"tag"}, c.tag...)...)
			// Its own message, never the other key's.
			r := refusal(t, tool(dir).Build(context.Background(), releaseTag), c.want)
			if r.Message != c.want {
				t.Errorf("refused with %q, want exactly %q", r.Message, c.want)
			}
			if !strings.Contains(r.Next, "git tag -s "+releaseTag) {
				t.Errorf("next is %q, want it to tag again with git tag -s", r.Next)
			}
			if r := refusal(t, tool(dir).Publish(context.Background(), releaseTag), c.want); r.Message != c.want {
				t.Errorf("publish refused with %q, want exactly %q", r.Message, c.want)
			}

			// The next action: tag again with the release key.
			gittest.Git(t, dir, "tag", "-d", releaseTag)
			signTag(t, dir, key, releaseTag)
			passedTagChecks(t, tool(dir).Build(context.Background(), releaseTag))
		})
	}
}

func TestRefusesOtherKey(t *testing.T) {
	t.Parallel()
	keys := t.TempDir()
	key, allowed := keyPair(t, keys, "release")
	other, _ := keyPair(t, keys, "other")
	dir := repo(t, allowed, nil)
	signTag(t, dir, other, releaseTag)
	refusal(t, tool(dir).Build(context.Background(), releaseTag), "is not signed by a key in "+allowedSigners)
	refusal(t, tool(dir).Publish(context.Background(), releaseTag), "is not signed by a key in "+allowedSigners)

	gittest.Git(t, dir, "tag", "-d", releaseTag)
	signTag(t, dir, key, releaseTag)
	passedTagChecks(t, tool(dir).Build(context.Background(), releaseTag))
}

// With no key in allowed_signers, no tag verifies.
func TestRefusesWithoutAllowedKey(t *testing.T) {
	t.Parallel()
	key, _ := keyPair(t, t.TempDir(), "release")
	dir := repo(t, "# the release key's line goes here", nil)
	signTag(t, dir, key, releaseTag)
	refusal(t, tool(dir).Build(context.Background(), releaseTag), "holds no key")
}

func TestRefusesTagNotAtMain(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, t.TempDir(), "release")
	dir := repo(t, allowed, nil)
	signTag(t, dir, key, releaseTag)
	write(t, filepath.Join(dir, "later.txt"), "later\n")
	gittest.Git(t, dir, "add", "later.txt")
	gittest.Git(t, dir, "commit", "-q", "-m", "later")
	gittest.Git(t, dir, "push", "-q", "origin", "main")
	refusal(t, tool(dir).Build(context.Background(), releaseTag), "and origin/main is at")

	// The worktree at the tag doesn't change that.
	gittest.Git(t, dir, "switch", "-q", "--detach", releaseTag)
	refusal(t, tool(dir).Build(context.Background(), releaseTag), "and origin/main is at")

	// The next action: tag origin/main's commit.
	gittest.Git(t, dir, "switch", "-q", "main")
	gittest.Git(t, dir, "tag", "-d", releaseTag)
	signTag(t, dir, key, releaseTag)
	passedTagChecks(t, tool(dir).Build(context.Background(), releaseTag))
}

func TestRefusesDirtyTree(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		dirty func(t *testing.T, dir string)
		clean func(t *testing.T, dir string)
	}{
		{"untracked file",
			func(t *testing.T, dir string) { write(t, filepath.Join(dir, "new.txt"), "new\n") },
			func(t *testing.T, dir string) { _ = os.Remove(filepath.Join(dir, "new.txt")) }},
		{"changed file",
			func(t *testing.T, dir string) { write(t, filepath.Join(dir, "README.md"), "changed\n") },
			func(t *testing.T, dir string) { gittest.Git(t, dir, "checkout", "--", "README.md") }},
		{"staged file",
			func(t *testing.T, dir string) {
				write(t, filepath.Join(dir, "README.md"), "staged\n")
				gittest.Git(t, dir, "add", "README.md")
			},
			func(t *testing.T, dir string) { gittest.Git(t, dir, "reset", "-q", "--hard") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			key, allowed := keyPair(t, t.TempDir(), "release")
			dir := repo(t, allowed, nil)
			signTag(t, dir, key, releaseTag)
			// Ignored build output is not a change.
			write(t, filepath.Join(dir, "dist", "old", "prodcaptain"), "old build\n")
			c.dirty(t, dir)
			refusal(t, tool(dir).Build(context.Background(), releaseTag), "the tree is not clean")

			c.clean(t, dir)
			passedTagChecks(t, tool(dir).Build(context.Background(), releaseTag))
		})
	}
}

// A tag the tool takes is a release vX.Y.Z, a beta vX.Y.Z-beta.N or a test
// release vX.Y.Z-test.N.
func TestRefusesOtherTagNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"1.0.0", "v1.0", "v1.0.0-rc.1", "v1.0.0-test.0", "v01.0.0", "v1.0.0-test.1x", "v1.0.0-beta", "v1.0.0-beta.0"} {
		if _, err := parseTag(name); err == nil {
			t.Errorf("parseTag(%q) took it", name)
		}
	}
	for name, pre := range map[string]bool{"v1.0.0": false, "v0.10.2": false, "v1.0.2-beta.1": true, "v1.0.0-test.1": true, "v2.3.4-test.12": true} {
		if tag, err := parseTag(name); err != nil || tag.Pre != pre {
			t.Errorf("parseTag(%q) = %+v, %v; want pre=%v", name, tag, err, pre)
		}
	}
}

// fixture is a repository with a signed release tag and a signed test tag on
// main, both pushed, and for each a dist/<tag>/ as build leaves it: the
// tarball of a Go binary built from the tag with the release's -ldflags,
// checksums.txt and its signature. The release tag also has a passing
// acceptance report. It is made once; each test works on its own copy.
var fixture struct {
	once sync.Once
	root string // holds worktree/, remote.git/ and the key
	key  string
	sums map[string]string // the binary's sha256, by tag
	err  error
	// failures are what failed while making it.
	failures []string
}

func TestMain(m *testing.M) {
	if os.Getenv(leaderEnv) != "" {
		if d, err := time.ParseDuration(os.Getenv(leadDelay)); err == nil {
			// lead starts slowly: see TestRunInterruptedAtTheHandoff and
			// TestRunKeepsTheTerminalWhileTheGroupEnds.
			_, outlives := os.LookupEnv(leadOutlivesTerm)
			if outlives {
				signal.Ignore(syscall.SIGTERM)
			}
			fmt.Println("lead starting.")
			time.Sleep(d)
			if outlives {
				fmt.Println("lead ready.")
			}
		}
		if d, err := time.ParseDuration(os.Getenv(relayDelay)); err == nil {
			// lead is slow to report: see TestRunEndsEveryProcess.
			relaying = func() { time.Sleep(d) }
		}
		if d, err := time.ParseDuration(os.Getenv(leadHold)); err == nil {
			// lead is slow to start the command once it has the terminal:
			// see TestRunStartsNoCommandOnceCancelled.
			tookTerminal = func() { time.Sleep(d) }
		}
		if d, err := time.ParseDuration(os.Getenv(launchPause)); err == nil {
			// lead is slow to say why the command can't start: see
			// TestRunReportsCtrlCWhenTheCommandCannotStart.
			launchFailed = func() {
				// On the terminal: the tool's output may be a closed pipe.
				if tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
					_, _ = fmt.Fprintln(tty, "launch failed.")
					_ = tty.Close()
				}
				time.Sleep(d)
			}
		}
		if _, ok := os.LookupEnv(leadPause); ok {
			// lead holds the terminal until a line is typed: see
			// TestRunInterruptedAtTheHandoff.
			tookTerminal = func() {
				fmt.Println("terminal taken.")
				_, _ = fmt.Scanln()
			}
		}
		os.Exit(lead(os.Args[1:]))
	}
	if script, ok := os.LookupEnv(terminalScript); ok {
		os.Exit(runUnderTerminal(script))
	}
	code := m.Run()
	if fixture.root != "" {
		_ = os.RemoveAll(fixture.root)
	}
	os.Exit(code)
}

func makeFixture() error {
	root, err := os.MkdirTemp("", "release-fixture-")
	if err != nil {
		return err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return err
	}
	fixture.root = root
	fixture.sums = map[string]string{}
	tb := &recorder{}
	key, allowed := keyPair(tb, root, "release")
	fixture.key = key
	remote := filepath.Join(root, "remote.git")
	dir := filepath.Join(root, "worktree")
	gittest.Git(tb, "", "init", "-q", "--bare", "-b", "main", remote)
	gittest.Git(tb, "", "init", "-q", "-b", "main", dir)
	write(tb, filepath.Join(dir, "go.mod"), "module example.invalid/product\n\ngo 1.21\n")
	write(tb, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")
	write(tb, filepath.Join(dir, ".gitignore"), "dist/\n")
	write(tb, filepath.Join(dir, allowedSigners), allowed+"\n")
	gittest.Git(tb, dir, "add", "-A")
	gittest.Git(tb, dir, "commit", "-q", "-m", "first")
	gittest.Git(tb, dir, "remote", "add", "origin", remote)
	gittest.Git(tb, dir, "push", "-q", "-u", "origin", "main")
	commit := strings.TrimSpace(gittest.Git(tb, dir, "rev-parse", "HEAD"))
	bins := filepath.Join(root, "bin")
	for _, tag := range []string{releaseTag, testTag} {
		signTag(tb, dir, key, tag)
		gittest.Git(tb, dir, "push", "-q", "origin", tag)
		bin := filepath.Join(bins, tag)
		runCmd(tb, dir, []string{"CGO_ENABLED=0", "GOOS=darwin", "GOARCH=arm64", "GOWORK=off", "GOFLAGS="},
			"go", "build", "-trimpath", "-buildvcs=true", "-ldflags", ldflags(tag, commit, fixRepo), "-o", bin, ".")
		data, err := os.ReadFile(bin)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		fixture.sums[tag] = hex.EncodeToString(sum[:])
		dist := filepath.Join(dir, "dist", tag)
		if err := os.MkdirAll(dist, 0o755); err != nil {
			return err
		}
		tarball, err := writeTarball(filepath.Join(dist, tarballName(tag)), data, time.Unix(0, 0))
		if err != nil {
			return err
		}
		write(tb, filepath.Join(dist, checksumsName), checksumLine(tarball, tarballName(tag)))
		runCmd(tb, dir, nil, sshKeygen, "-Y", "sign", "-n", signer, "-f", key, filepath.Join(dist, checksumsName))
	}
	write(tb, filepath.Join(dir, "dist", releaseTag, reportName), report(fixture.sums[releaseTag]))
	return nil
}

func report(sum string) string { return fmt.Sprintf("{\"binary_sha256\": %q}\n", sum) }

// recorder is the testing.TB of the helpers while they make the fixture,
// outside any one test: Fatal records the failure in fixture.failures and
// stops making it by panicking.
type recorder struct{ testing.TB }

func (r *recorder) Helper() {}
func (r *recorder) Fatal(a ...any) {
	fixture.failures = append(fixture.failures, fmt.Sprint(a...))
	panic("fixture")
}
func (r *recorder) Fatalf(format string, a ...any) { r.Fatal(fmt.Sprintf(format, a...)) }
func (r *recorder) TempDir() string {
	dir, err := os.MkdirTemp(fixture.root, "tmp-")
	if err != nil {
		r.Fatal(err)
	}
	return dir
}

// published is a copy of the fixture for t, with origin set to the copy's own
// remote, and a gh stub that knows no release yet. It returns the copy's
// worktree, the stub, and the tool that runs gh through it.
func published(t *testing.T) (string, *ghtest.Stub, *Tool) {
	t.Helper()
	fixture.once.Do(func() {
		defer func() {
			if p := recover(); p != nil {
				fixture.err = fmt.Errorf("making the fixture: %v: %s", p, strings.Join(fixture.failures, "; "))
			}
		}()
		fixture.err = makeFixture()
	})
	if fixture.err != nil {
		t.Fatal(fixture.err)
	}
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(fixture.root)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "worktree")
	gittest.Git(t, dir, "remote", "set-url", "origin", filepath.Join(root, "remote.git"))
	home := profileHome(t, dir)
	stub := ghtest.New(t)
	stub.On(t, "release view", ghtest.Reply{Code: 1, Stderr: "release not found\n"})
	stub.On(t, "release create", ghtest.Reply{Stdout: "https://github.invalid/release\n"})
	return dir, stub, tool(dir, stub.Env(), "PRODCAPTAIN_HOME="+home)
}

// profileHome is a ProdCaptain home whose one profile names the worktree dir,
// with the release repository and the given checks, each a JSON object.
func profileHome(t *testing.T, dir string, checks ...string) string {
	t.Helper()
	home := t.TempDir()
	w, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, "projects", "product.json"), `{"version": 1, "id": "product", "worktree": `+string(w)+
		`, "lifecycle": "active", "context": {"docs": []}, "checks": [`+strings.Join(checks, ", ")+
		`], "github": {"repo": "`+fixRepo+`", "base_branch": "main"}}`)
	return home
}

// creates are the stub's gh release create runs.
func creates(t *testing.T, stub *ghtest.Stub) [][]string {
	t.Helper()
	var out [][]string
	for _, c := range stub.Calls(t) {
		if len(c.Args) > 1 && c.Args[0] == "release" && c.Args[1] == "create" {
			out = append(out, c.Args)
		}
	}
	return out
}

func assets(tag string, names ...string) []string {
	var out []string
	for _, n := range names {
		out = append(out, filepath.Join("dist", tag, n))
	}
	return out
}

func TestPublishTestTagAsPrerelease(t *testing.T) {
	t.Parallel()
	_, stub, tl := published(t)
	if err := tl.Publish(context.Background(), testTag); err != nil {
		t.Fatalf("publish %s: %v", testTag, err)
	}
	want := slices.Concat([]string{"release", "create", testTag},
		assets(testTag, tarballName(testTag), checksumsName, signatureName),
		[]string{"--repo", fixRepo, "--verify-tag", "--title", testTag, "--notes", testTag, "--prerelease"})
	if got := creates(t, stub); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("gh release create runs:\n%q\nwant one:\n%q", got, want)
	}
}

func TestPublishRefusesReleaseTagWithoutReport(t *testing.T) {
	t.Parallel()
	dir, stub, tl := published(t)
	path := filepath.Join(dir, "dist", releaseTag, reportName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r := refusal(t, tl.Publish(context.Background(), releaseTag), "has no acceptance report")
	if !strings.Contains(r.Next, "acceptance run") {
		t.Errorf("next is %q, want it to run acceptance", r.Next)
	}
	if got := creates(t, stub); len(got) != 0 {
		t.Errorf("gh release create ran: %q", got)
	}

	// The next action: acceptance writes a report for this binary.
	write(t, path, report(fixture.sums[releaseTag]))
	if err := tl.Publish(context.Background(), releaseTag); err != nil {
		t.Fatalf("publish after acceptance: %v", err)
	}
	want := slices.Concat([]string{"release", "create", releaseTag},
		assets(releaseTag, tarballName(releaseTag), checksumsName, signatureName, reportName),
		[]string{"--repo", fixRepo, "--verify-tag", "--title", releaseTag, "--notes", releaseTag})
	if got := creates(t, stub); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("gh release create runs:\n%q\nwant one:\n%q", got, want)
	}
}

func TestPublishRefusesOtherBytes(t *testing.T) {
	t.Parallel()
	t.Run("report for another binary", func(t *testing.T) {
		t.Parallel()
		dir, stub, tl := published(t)
		path := filepath.Join(dir, "dist", releaseTag, reportName)
		write(t, path, report(strings.Repeat("0", 64)))
		refusal(t, tl.Publish(context.Background(), releaseTag), "acceptance ran on other bytes")
		if got := creates(t, stub); len(got) != 0 {
			t.Errorf("gh release create ran: %q", got)
		}
		write(t, path, report(fixture.sums[releaseTag]))
		if err := tl.Publish(context.Background(), releaseTag); err != nil {
			t.Fatalf("publish with this binary's report: %v", err)
		}
	})
	t.Run("tarball changed after signing", func(t *testing.T) {
		t.Parallel()
		dir, stub, tl := published(t)
		path := filepath.Join(dir, "dist", releaseTag, tarballName(releaseTag))
		if _, err := writeTarball(path, []byte("other bytes"), time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
		refusal(t, tl.Publish(context.Background(), releaseTag), "changed after build signed them")
		if got := creates(t, stub); len(got) != 0 {
			t.Errorf("gh release create ran: %q", got)
		}
	})
	t.Run("checksums rewritten for other bytes", func(t *testing.T) {
		t.Parallel()
		dir, stub, tl := published(t)
		dist := filepath.Join(dir, "dist", releaseTag)
		tarball, err := writeTarball(filepath.Join(dist, tarballName(releaseTag)), []byte("other bytes"), time.Unix(0, 0))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dist, checksumsName), checksumLine(tarball, tarballName(releaseTag)))
		refusal(t, tl.Publish(context.Background(), releaseTag), checksumsName+" is not signed by the release key")
		if got := creates(t, stub); len(got) != 0 {
			t.Errorf("gh release create ran: %q", got)
		}
	})
}

func TestPublishRefusesExistingRelease(t *testing.T) {
	t.Parallel()
	_, _, tl := published(t)
	stub := ghtest.New(t)
	stub.On(t, "release view", ghtest.Reply{Stdout: `{"tagName":"` + releaseTag + `"}`})
	tl.Env = append(tl.Env, stub.Env())
	refusal(t, tl.Publish(context.Background(), releaseTag), "already has a release "+releaseTag)
	calls := stub.Calls(t)
	want := []string{"release", "view", releaseTag, "--repo", fixRepo, "--json", "tagName"}
	if len(calls) != 1 || !slices.Equal(calls[0].Args, want) {
		t.Errorf("gh runs: %v; want only %q", calls, want)
	}
}

// A gh failure that is not "release not found" is never taken for no release.
func TestPublishRefusesUnknownReleaseState(t *testing.T) {
	t.Parallel()
	_, _, tl := published(t)
	stub := ghtest.New(t)
	stub.On(t, "release view", ghtest.Reply{Code: 1, Stderr: "error connecting to api.github.com\n"})
	tl.Env = append(tl.Env, stub.Env())
	refusal(t, tl.Publish(context.Background(), releaseTag), "can't tell whether")
	if got := creates(t, stub); len(got) != 0 {
		t.Errorf("gh release create ran: %q", got)
	}
}

// A tag moved after build, on origin or here, refuses: what was built is not
// what the tag names.
func TestPublishRefusesMovedTag(t *testing.T) {
	t.Parallel()
	dir, stub, tl := published(t)
	write(t, filepath.Join(dir, "later.txt"), "later\n")
	gittest.Git(t, dir, "add", "later.txt")
	gittest.Git(t, dir, "commit", "-q", "-m", "later")
	gittest.Git(t, dir, "tag", "-d", releaseTag)
	signTag(t, dir, fixture.key, releaseTag)
	refusal(t, tl.Publish(context.Background(), releaseTag), "here and at")

	gittest.Git(t, dir, "push", "-q", "--force", "origin", releaseTag)
	refusal(t, tl.Publish(context.Background(), releaseTag), "the tag has moved since build")
	if got := creates(t, stub); len(got) != 0 {
		t.Errorf("gh release create ran: %q", got)
	}
}

// Publish trusts only the keys the tag's commit holds: an uncommitted key in
// the worktree's release/allowed_signers is never trusted, whatever it signed.
func TestPublishRefusesUncommittedKey(t *testing.T) {
	t.Parallel()
	dir, stub, tl := published(t)
	other, otherLine := keyPair(t, t.TempDir(), "other")
	path := filepath.Join(dir, allowedSigners)
	committed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, string(committed)+otherLine+"\n")
	dist := filepath.Join(dir, "dist", testTag)
	sig := filepath.Join(dist, signatureName)
	signed, err := os.ReadFile(sig)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(sig); err != nil {
		t.Fatal(err)
	}
	runCmd(t, dir, nil, sshKeygen, "-Y", "sign", "-n", signer, "-f", other, filepath.Join(dist, checksumsName))
	r := refusal(t, tl.Publish(context.Background(), testTag), "is not the one the tag "+testTag+" holds")
	if got := creates(t, stub); len(got) != 0 {
		t.Errorf("gh release create ran: %q", got)
	}

	// The next action: restore the committed file. The other key's signature
	// is then refused, and the release key's is taken.
	if !strings.Contains(r.Next, "git restore --source="+testTag) {
		t.Fatalf("next is %q, want it to restore the tag's file", r.Next)
	}
	gittest.Git(t, dir, "restore", "--source="+testTag, "--", allowedSigners)
	refusal(t, tl.Publish(context.Background(), testTag), checksumsName+" is not signed by the release key")
	write(t, sig, string(signed))
	if err := tl.Publish(context.Background(), testTag); err != nil {
		t.Fatalf("publish with the committed keys: %v", err)
	}
}

// buildable is a repository that build can build, with tag signed by the
// release key on main and pushed: a module whose ./cmd/prodcaptain is a
// program, and a vscode/package.json whose package script writes the VSIX.
// The tool has the release key, and a profile with the given checks.
func buildable(t *testing.T, tag string, checks ...string) (string, *Tool) {
	t.Helper()
	return buildableWith(t, tag, vsixScript, checks...)
}

// vsixScript is the package script of buildable's extension.
const vsixScript = "mkdir -p dist && echo vsix > dist/prodcaptain.vsix"

// buildableWith is buildable, whose extension's package script is vsix.
func buildableWith(t *testing.T, tag, vsix string, checks ...string) (string, *Tool) {
	t.Helper()
	return buildableFiles(t, tag, vsix, nil, checks...)
}

// buildableFiles is buildableWith, whose repository also holds files.
func buildableFiles(t *testing.T, tag, vsix string, files map[string]string, checks ...string) (string, *Tool) {
	t.Helper()
	script, err := json.Marshal(vsix)
	if err != nil {
		t.Fatal(err)
	}
	key, allowed := keyPair(t, t.TempDir(), "release")
	all := map[string]string{
		".gitignore":              "dist/\nvscode/dist/\n",
		"go.mod":                  "module example.invalid/product\n\ngo 1.21\n",
		"cmd/prodcaptain/main.go": "package main\n\nfunc main() {}\n",
		"vscode/package.json":     `{"name": "product", "version": "0.0.0", "private": true, "scripts": {"package": ` + string(script) + `}}` + "\n",
	}
	for name, text := range files {
		all[name] = text
	}
	dir := repo(t, allowed, all)
	signTag(t, dir, key, tag)
	gittest.Git(t, dir, "push", "-q", "origin", tag)
	tl := tool(dir, "PRODCAPTAIN_HOME="+profileHome(t, dir, checks...), "GOWORK=off", "GOFLAGS=",
		"npm_config_cache="+t.TempDir(), "npm_config_update_notifier=false")
	tl.Key = key
	return dir, tl
}

// noDist fails t when build wrote dist/<tag>/.
func noDist(t *testing.T, dir, tag string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "dist", tag)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("dist/%s exists after a refused build (stat: %v)", tag, err)
	}
}

// A required check that fails stops build before it writes anything.
func TestBuildRefusesFailedCheck(t *testing.T) {
	t.Parallel()
	dir, tl := buildable(t, releaseTag, `{"id": "unit", "command": "test -f fixed", "required": true, "timeout_s": 60}`)
	r := refusal(t, tl.Build(context.Background(), releaseTag), "the required check unit failed")
	noDist(t, dir, releaseTag)

	// The next action: fix it on main, then tag a new version.
	if !strings.Contains(r.Next, "tag a new version") {
		t.Fatalf("next is %q, want it to tag a new version", r.Next)
	}
	write(t, filepath.Join(dir, "fixed"), "fixed\n")
	gittest.Git(t, dir, "add", "fixed")
	gittest.Git(t, dir, "commit", "-q", "-m", "fix")
	gittest.Git(t, dir, "push", "-q", "origin", "main")
	signTag(t, dir, tl.Key, "v1.0.1")
	if err := tl.Build(context.Background(), "v1.0.1"); err != nil {
		t.Fatalf("build after the fix: %v", err)
	}
}

// fixAndTag commits the file fixed on main, pushes it and tags it as tag,
// signed with the tool's release key: the next action of a refused build.
func fixAndTag(t *testing.T, dir string, tl *Tool, tag string) {
	t.Helper()
	write(t, filepath.Join(dir, "fixed"), "fixed\n")
	gittest.Git(t, dir, "add", "fixed")
	gittest.Git(t, dir, "commit", "-q", "-m", "fix")
	gittest.Git(t, dir, "push", "-q", "origin", "main")
	signTag(t, dir, tl.Key, tag)
}

// goTestCheck is a go-test check whose output build reads with go-test-json.
const goTestCheck = `{"id": "go-test", "command": "go test -json -count=1 ./...", "required": true, "timeout_s": 300, "skips": "go-test-json"}`

// Build runs the full check set itself, outside the check sandbox: a failing
// go-test check refuses the build (#289). After the fix, build lists a
// go-test-json check's skipped tests by name, and says a check with no format
// of its output has them unknown.
func TestBuildRefusesFailingGoTestAndListsSkips(t *testing.T) {
	t.Parallel()
	dir, tl := buildableFiles(t, releaseTag, vsixScript, map[string]string{
		"lib/lib_test.go": "package lib\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n" +
			"func TestOutsideSandbox(t *testing.T) {\n" +
			"\tif _, err := os.Stat(\"../fixed\"); err != nil {\n\t\tt.Fatal(\"broken outside the sandbox\")\n\t}\n}\n\n" +
			"func TestAlwaysSkipped(t *testing.T) { t.Skip(\"not here\") }\n",
	}, goTestCheck, `{"id": "lint", "command": "true", "required": true, "timeout_s": 60}`)
	var out strings.Builder
	tl.Out = &out
	r := refusal(t, tl.Build(context.Background(), releaseTag), "the required check go-test failed")
	noDist(t, dir, releaseTag)
	if !strings.Contains(out.String(), "--- FAIL: TestOutsideSandbox") || strings.Contains(out.String(), `"Action"`) {
		t.Errorf("build's output doesn't show the tests' output as text:\n%s", out.String())
	}

	// The next action: fix it on main, then tag a new version.
	if !strings.Contains(r.Next, "tag a new version") {
		t.Fatalf("next is %q, want it to tag a new version", r.Next)
	}
	fixAndTag(t, dir, tl, "v1.0.1")
	out.Reset()
	if err := tl.Build(context.Background(), "v1.0.1"); err != nil {
		t.Fatalf("build after the fix: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"check go-test: 1 test skipped: TestAlwaysSkipped (example.invalid/product/lib)",
		"check lint: skipped tests unknown: the check names no format of its output to read them from",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("build's output doesn't say %q:\n%s", want, out.String())
		}
	}
}

// A live test that fails, is skipped or doesn't run refuses the build, and
// one that passes lets it go on (#289).
func TestBuildRefusesLiveTestThatDidNotPass(t *testing.T) {
	t.Parallel()
	const liveTest = "package live\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n" +
		"func TestToolLive(t *testing.T) {\n\tif os.Getenv(\"LIVE_TOOL\") == \"\" {\n\t\tt.Skip(\"set LIVE_TOOL to run it\")\n\t}\n" +
		"\tif _, err := os.Stat(\"../fixed\"); err != nil {\n\t\tt.Fatal(\"the real tool failed\")\n\t}\n}\n"
	for _, c := range []struct {
		name string
		live LiveTest
		want string
	}{
		{"failed", LiveTest{Name: "TestToolLive", Package: "./live", Env: []string{"LIVE_TOOL=1"}}, "the live test TestToolLive failed"},
		{"skipped", LiveTest{Name: "TestToolLive", Package: "./live"}, "the live test TestToolLive was skipped"},
		{"didn't run", LiveTest{Name: "TestNoSuchLive", Package: "./live", Env: []string{"LIVE_TOOL=1"}}, "the live test TestNoSuchLive didn't run"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.live.Fix = "fix the tool, then tag a new version"
			dir, tl := buildableFiles(t, releaseTag, vsixScript, map[string]string{"live/live_test.go": liveTest},
				`{"id": "unit", "command": "true", "required": true, "timeout_s": 60}`)
			tl.Live = []LiveTest{c.live}
			r := refusal(t, tl.Build(context.Background(), releaseTag), c.want)
			noDist(t, dir, releaseTag)
			if r.Next != c.live.Fix {
				t.Errorf("next is %q, want the live test's fix %q", r.Next, c.live.Fix)
			}
		})
	}
	// The next action, as the "failed" case gives it: the tool fixed, the
	// live test runs and passes, and build goes on.
	dir, tl := buildableFiles(t, releaseTag, vsixScript, map[string]string{"live/live_test.go": liveTest},
		`{"id": "unit", "command": "true", "required": true, "timeout_s": 60}`)
	tl.Live = []LiveTest{{Name: "TestToolLive", Package: "./live", Env: []string{"LIVE_TOOL=1"}, Fix: "fix it"}}
	fixAndTag(t, dir, tl, "v1.0.1")
	if err := tl.Build(context.Background(), "v1.0.1"); err != nil {
		t.Fatalf("build with a passing live test: %v", err)
	}
}

// The release's own live tests need the test devices: build refuses without
// them before any check runs, and names the flags that give them (#289).
func TestBuildRefusesWithoutLiveTestDevices(t *testing.T) {
	t.Parallel()
	dir, tl := buildable(t, releaseTag, `{"id": "unit", "command": "touch ran-check", "required": true, "timeout_s": 60}`)
	tl.Live = nil
	r := refusal(t, tl.Build(context.Background(), releaseTag), "TestDevicesLive")
	if !strings.Contains(r.Next, "-ios=") || !strings.Contains(r.Next, "-avd=") {
		t.Errorf("next is %q, want it to name -ios and -avd", r.Next)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran-check")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a check ran before the refusal (stat: %v)", err)
	}
	tl.IOS, tl.AVD = "iPhone-16", "Pixel"
	refusal(t, tl.Build(context.Background(), releaseTag), "-ios=iPhone-16 names no runtime")
}

// A step that Ctrl-C interrupted stops build, an optional check too,
// whatever the step does with it: Ctrl-C reaches the step, not the tool.
// Building again runs it again.
func TestBuildRefusesInterruptedStep(t *testing.T) {
	t.Parallel()
	// On its first run only, the step gets Ctrl-C's SIGINT, sent to its
	// whole group as a terminal sends it, ignores it and would fail: the
	// ignored dist/interrupted says it has run.
	const once = `if [ ! -e dist/interrupted ]; then mkdir -p dist && touch dist/interrupted && trap '' INT && kill -INT 0 && sleep 30; exit 1; fi`
	quote := func(text string) string {
		data, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, c := range []struct {
		name, vsix, want string
		checks           []string
		// beforeDist is a step build runs before it writes dist/<tag>/.
		beforeDist bool
	}{
		{"optional check", vsixScript, "the check lint was interrupted",
			[]string{`{"id": "lint", "command": ` + quote(once) + `, "required": false, "timeout_s": 60}`}, true},
		{"VSIX build", once + "; " + vsixScript, "the VSIX didn't build: interrupted", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir, tl := buildableWith(t, releaseTag, c.vsix,
				append(c.checks, `{"id": "unit", "command": "true", "required": true, "timeout_s": 60}`)...)
			r := refusal(t, tl.Build(context.Background(), releaseTag), c.want)
			if c.beforeDist {
				noDist(t, dir, releaseTag)
			}

			// The next action: run build again.
			if r.Next != "run build again" {
				t.Fatalf("next is %q, want run build again", r.Next)
			}
			if err := tl.Build(context.Background(), releaseTag); err != nil {
				t.Fatalf("build again: %v", err)
			}
		})
	}
}

// A step whose processes run could not all end refuses the build, also an
// optional check, and one that Ctrl-C interrupted: what it left may still
// run. The refusal says why, and once they are ended, building again
// succeeds.
func TestBuildRefusesStepThatLeavesProcesses(t *testing.T) {
	// It replaces endGroup, so it isn't parallel.
	defer func() { endGroup = func(_ string, g *engexec.AgentGroupSupervisor) error { return g.EndGroup() } }()
	const interrupted = `if [ ! -e dist/interrupted ]; then mkdir -p dist && touch dist/interrupted && kill -INT 0 && sleep 30; fi`
	for _, c := range []struct {
		name, vsix, command, want string
		checks                    []string
	}{
		{"optional check", vsixScript, "/bin/sh", "the check lint left processes running: the processes of /bin/sh could not all be ended: still running",
			[]string{`{"id": "lint", "command": "true", "required": false, "timeout_s": 60}`}},
		{"interrupted check", vsixScript, "/bin/sh", "the check lint left processes running: interrupted; the processes of /bin/sh could not all be ended: still running",
			[]string{`{"id": "lint", "command": "` + strings.ReplaceAll(interrupted, `"`, `\"`) + `", "required": false, "timeout_s": 60}`}},
		{"VSIX build", vsixScript, "npm", "the VSIX didn't build: the processes of npm could not all be ended: still running", nil},
		{"signing", vsixScript, sshKeygen, checksumsName + " wasn't signed: the processes of " + sshKeygen + " could not all be ended: still running", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, tl := buildableWith(t, releaseTag, c.vsix,
				append(c.checks, `{"id": "unit", "command": "true", "required": true, "timeout_s": 60}`)...)
			endGroup = func(name string, g *engexec.AgentGroupSupervisor) error {
				if err := g.EndGroup(); err != nil || name != c.command {
					return err
				}
				return errors.New("still running")
			}
			r := refusal(t, tl.Build(context.Background(), releaseTag), c.want)
			if c.checks != nil {
				noDist(t, dir, releaseTag)
			}
			if r.Next != leftRunning {
				t.Fatalf("next is %q, want %q", r.Next, leftRunning)
			}

			// The next action: end what it left, then run build again.
			endGroup = func(_ string, g *engexec.AgentGroupSupervisor) error { return g.EndGroup() }
			if err := tl.Build(context.Background(), releaseTag); err != nil {
				t.Fatalf("build again: %v", err)
			}
		})
	}
}

// A check that changes the tree stops build: what it changed would be built
// into the release. Following the next action clears the refusal, whatever
// the check left: changed, staged or new files, or HEAD moved off the tag.
func TestBuildRefusesCheckThatChangesTree(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, command string }{
		{"changed file", "echo generated >> README.md"},
		{"staged file", "echo generated >> README.md && git add README.md"},
		{"new file", "echo generated > generated.txt"},
		{"moved HEAD", "git commit -q --allow-empty -m moved"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			check, err := json.Marshal(c.command)
			if err != nil {
				t.Fatal(err)
			}
			dir, tl := buildable(t, releaseTag, `{"id": "gen", "command": `+string(check)+`, "required": true, "timeout_s": 60}`)
			r := refusal(t, tl.Build(context.Background(), releaseTag), "a check changed the tree: ")
			noDist(t, dir, releaseTag)

			// The next action: the check writes in an ignored folder, and
			// the tree and HEAD go back to the tag's.
			for _, step := range []string{"git switch --detach --discard-changes " + releaseTag, "git clean -fd"} {
				if !strings.Contains(r.Next, step) {
					t.Fatalf("next is %q, want it to say %q", r.Next, step)
				}
			}
			home := profileHome(t, dir, `{"id": "gen", "command": "mkdir -p dist && echo generated > dist/generated.txt", "required": true, "timeout_s": 60}`)
			tl.Env = append(tl.Env, "PRODCAPTAIN_HOME="+home)
			gittest.Git(t, dir, "switch", "-q", "--detach", "--discard-changes", releaseTag)
			gittest.Git(t, dir, "clean", "-q", "-fd")
			if err := tl.Build(context.Background(), releaseTag); err != nil {
				t.Fatalf("build after the next action: %v", err)
			}
		})
	}
}

// A profile with no required check refuses build before any check runs: a
// missing check is never a pass.
func TestBuildRefusesWithoutRequiredCheck(t *testing.T) {
	t.Parallel()
	for name, checks := range map[string][]string{
		"no check":       nil,
		"optional check": {`{"id": "lint", "command": "true", "required": false, "timeout_s": 60}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, tl := buildable(t, releaseTag, checks...)
			r := refusal(t, tl.Build(context.Background(), releaseTag), "no check is required")
			noDist(t, dir, releaseTag)

			// The next action: add a required check.
			if !strings.Contains(r.Next, "prodcaptain profile add-check") {
				t.Fatalf("next is %q, want it to add a check", r.Next)
			}
			home := profileHome(t, dir, append(checks, `{"id": "unit", "command": "true", "required": true, "timeout_s": 60}`)...)
			tl.Env = append(tl.Env, "PRODCAPTAIN_HOME="+home)
			if err := tl.Build(context.Background(), releaseTag); err != nil {
				t.Fatalf("build with a required check: %v", err)
			}
		})
	}
}

// The CLIs named for the live tests never reach a check: its own tests put
// stand-ins on PATH, which a real CLI named in the tool's environment would
// override.
func TestChecksGetNoLiveCLIs(t *testing.T) {
	t.Parallel()
	dir := repo(t, "", nil)
	tl := tool(dir, "PRODCAPTAIN_CLAUDE=/opt/claude/bin/claude", "PRODCAPTAIN_CODEX=/opt/codex/bin/codex")
	checks := []profile.Check{{ID: "unit", Command: `test -z "$PRODCAPTAIN_CLAUDE$PRODCAPTAIN_CODEX"`, Required: true, TimeoutS: 60}}
	if err := tl.runChecks(context.Background(), checks, "HEAD"); err != nil {
		t.Fatalf("a check that fails when PRODCAPTAIN_CLAUDE or PRODCAPTAIN_CODEX is set: %v; want it run with both empty", err)
	}
}

// Publish takes exactly what a real build writes: the VSIX step, the binary,
// the tarball and the signature made with ssh-keygen.
func TestBuildThenPublish(t *testing.T) {
	t.Parallel()
	dir, tl := buildable(t, testTag, `{"id": "unit", "command": "true", "required": true, "timeout_s": 60}`)
	if err := tl.Build(context.Background(), testTag); err != nil {
		t.Fatalf("build %s: %v", testTag, err)
	}
	for _, name := range []string{binaryName, tarballName(testTag), checksumsName, signatureName} {
		if _, err := os.Stat(filepath.Join(dir, "dist", testTag, name)); err != nil {
			t.Errorf("build wrote no %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "vscode", "dist", "prodcaptain.vsix")); err != nil {
		t.Errorf("build built no VSIX: %v", err)
	}
	stub := ghtest.New(t)
	stub.On(t, "release view", ghtest.Reply{Code: 1, Stderr: "release not found\n"})
	tl.Env = append(tl.Env, stub.Env())
	if err := tl.Publish(context.Background(), testTag); err != nil {
		t.Fatalf("publish %s: %v", testTag, err)
	}
	want := slices.Concat([]string{"release", "create", testTag},
		assets(testTag, tarballName(testTag), checksumsName, signatureName),
		[]string{"--repo", fixRepo, "--verify-tag", "--title", testTag, "--notes", testTag, "--prerelease"})
	if got := creates(t, stub); len(got) != 1 || !slices.Equal(got[0], want) {
		t.Errorf("gh release create runs:\n%q\nwant one:\n%q", got, want)
	}
}

// Ctrl-C before run starts a command, between two steps of build, starts
// no command.
func TestRunStartsNothingOnceInterrupted(t *testing.T) {
	started := 0
	startCommand = func(cmd *exec.Cmd) error {
		started++
		return cmd.Start()
	}
	defer func() { startCommand = (*exec.Cmd).Start }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out strings.Builder
	err := (&Tool{Dir: t.TempDir(), Out: &out}).run(ctx, time.Minute, nil, "/bin/sh", "-c", "echo started")
	if !errors.Is(err, errInterrupted) || started != 0 {
		t.Errorf("run = %v, with %d commands started; want %v and none started; it wrote %q", err, started, errInterrupted, out.String())
	}
}

// Ctrl-C comes first in run's result, whatever else went wrong, so build
// refuses with "run build again"; the other problems stay in the message.
func TestOutcome(t *testing.T) {
	t.Parallel()
	restore, group, exit := errors.New("restore failed"), errors.New("group survived"), errors.New("exit status 1")
	for _, c := range []struct {
		name                  string
		end                   ended
		interrupted, notEnded bool
		says                  string
	}{
		{"Ctrl-C, terminal not taken back", ended{interrupted: true, termErr: restore, err: exit}, true, false, "taking the terminal back from cmd: restore failed"},
		{"Ctrl-C, group not ended", ended{interrupted: true, groupErr: group}, true, true, "the processes of cmd could not all be ended: group survived"},
		{"Ctrl-C, both", ended{interrupted: true, termErr: restore, groupErr: group}, true, true, "restore failed; the processes of cmd could not all be ended: group survived"},
		{"Ctrl-C, timed out too", ended{interrupted: true, timedOut: true}, true, false, "interrupted"},
		{"terminal not taken back", ended{termErr: restore, err: exit}, false, false, "taking the terminal back from cmd: restore failed"},
		{"group not ended", ended{groupErr: group, err: exit}, false, true, "the processes of cmd could not all be ended: group survived"},
		{"stopped", ended{stopped: true, timedOut: true}, false, false, "the processes of cmd were stopped"},
		{"timed out", ended{timedOut: true, err: exit}, false, false, "timed out after 1m0s"},
		{"exited", ended{err: exit}, false, false, "exit status 1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := outcome("cmd", time.Minute, c.end)
			if errors.Is(got, errInterrupted) != c.interrupted || errors.Is(got, errNotEnded) != c.notEnded || got == nil || !strings.Contains(got.Error(), c.says) {
				t.Errorf("outcome = %v; want interrupted %v, processes not ended %v, saying %q", got, c.interrupted, c.notEnded, c.says)
			}
		})
	}
}
