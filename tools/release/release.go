package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"prodcaptain/internal/agentcli"
	engexec "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gotest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/update"
)

// The release key's names and the files a release is made of (ADR-010).
const (
	// signer is the principal of the release key in allowed_signers, and the
	// namespace checksums.txt is signed in. These names are prodcaptain update's,
	// which verifies what build makes.
	signer = update.Signer
	// allowedSigners holds the release key's public half: the key every tag
	// and checksums.txt must verify against.
	allowedSigners = "release/allowed_signers"
	sshKeygen      = update.SSHKeygen
	binaryName     = update.BinaryName
	checksumsName  = update.ChecksumsName
	signatureName  = update.SignatureName
	reportName     = "acceptance-report.json"
	// baseBranch is the branch a release tag must be at, on origin.
	baseBranch = "main"
)

// The variables of the binary that a release build sets with -ldflags -X.
const (
	versionVar = "prodcaptain/internal/app.version"
	commitVar  = "prodcaptain/internal/app.commit"
	repoVar    = "prodcaptain/internal/app.releaseRepo"
)

// tagRe is a release tag, vX.Y.Z, a beta, vX.Y.Z-beta.N, or a test tag,
// vX.Y.Z-test.N.
var tagRe = update.TagPattern

// Tag is a tag the tool builds or publishes.
type Tag struct {
	Name string
	// Pre is a beta's or a test's tag: published as a pre-release, without
	// an acceptance report.
	Pre bool
}

func parseTag(s string) (Tag, error) {
	m := tagRe.FindStringSubmatch(s)
	if m == nil {
		return Tag{}, refuse("tag a release vX.Y.Z, a beta vX.Y.Z-beta.N or a test release vX.Y.Z-test.N",
			"%q is not a release tag: a release is vX.Y.Z, a beta vX.Y.Z-beta.N, and a test release vX.Y.Z-test.N", s)
	}
	return Tag{Name: s, Pre: m[4] != ""}, nil
}

// tarballName is the release's archive, which holds the binary.
func tarballName(tag string) string { return update.TarballName(tag, "darwin", "arm64") }

// Refusal is a command that stops before it is done. Next is what the operator
// does about it.
type Refusal struct {
	Message string
	Next    string
}

func (r *Refusal) Error() string { return r.Message }

func refuse(next, format string, a ...any) error {
	return &Refusal{Message: fmt.Sprintf(format, a...), Next: next}
}

// failed refuses a step that err ended: with next; with ending what it left
// running, when its processes could not all be ended; or, when Ctrl-C
// interrupted it, with running build again.
func failed(err error, next, format string, a ...any) error {
	switch {
	case errors.Is(err, errNotEnded):
		next = leftRunning
	case errors.Is(err, errInterrupted):
		next = "run build again"
	}
	return refuse(next, format, a...)
}

// leftRunning is the next action after a command whose processes run could
// not all end.
const leftRunning = "end the processes it left running, then run build again"

// Tool runs the release commands in one worktree.
type Tool struct {
	Dir string   // the worktree's top folder
	Env []string // the environment of every command it runs; nil is this process's
	Out io.Writer
	// Key is the release key's private half, which build signs with.
	Key string
	// Pacer paces the GitHub write; nil is ghx.Writes.
	Pacer *ghx.Pacer
	// IOS and AVD are the test devices TestDevicesLive runs on (#289):
	// "<device type>,<runtime>" of an iOS simulator, and an Android AVD's
	// name.
	IOS, AVD string
	// Live are the live tests build runs after the checks; nil is the
	// release's own, releaseLive's.
	Live []LiveTest
}

// LiveTest is one Go test that runs a real tool which the other tests
// replace with a stub (#289). Build runs it on its own, and refuses unless it
// passed: a failure, a skip, or a test that didn't run.
type LiveTest struct {
	Name    string   // the test function
	Package string   // its package, as go test names it: ./internal/devices
	Tags    string   // its build tags, if any
	Env     []string // the variables it runs with
	// Fix is the next action when it doesn't pass.
	Fix string
}

// releaseLive are ProdCaptain's live tests: the device tools on the
// simulator and the AVD the operator names, the Codex sandbox probe with a
// prodcaptain built from the tree, whose path is probe, and the agent CLIs'
// permission tests on the pinned Claude Code and Codex.
func (t *Tool) releaseLive(probe string) ([]LiveTest, error) {
	if t.IOS == "" || t.AVD == "" {
		return nil, refuse("name the test devices with -ios=<device type>,<runtime> and -avd=<name>, as `prodcaptain profile devices` would, then run build again",
			"build runs the device tools' live test, TestDevicesLive, on an iOS simulator and an Android AVD, and none is named")
	}
	if _, _, ok := strings.Cut(t.IOS, ","); !ok {
		return nil, refuse("give -ios=<device type>,<runtime>, such as -ios=com.apple.CoreSimulator.SimDeviceType.iPhone-16,com.apple.CoreSimulator.SimRuntime.iOS-18-2",
			"-ios=%s names no runtime", t.IOS)
	}
	codex, err := exec.LookPath(agentcli.Executable("codex", t.getenv))
	if err != nil {
		return nil, refuse("install Codex "+agentcli.PinnedCodexVersion+", or name it with PRODCAPTAIN_CODEX, then run build again",
			"build runs the Codex sandbox probe's live test, and there is no codex: %v", err)
	}
	cli := "sign in to the pinned Claude Code " + agentcli.PinnedClaudeVersion + " and Codex " + agentcli.PinnedCodexVersion + ", fix what the test reports on main, then tag a new version"
	return []LiveTest{
		{Name: "TestDevicesLive", Package: "./internal/devices",
			Env: []string{"PRODCAPTAIN_LIVE_IOS=" + t.IOS, "PRODCAPTAIN_LIVE_AVD=" + t.AVD},
			Fix: "check that the simulator and the AVD start, as `prodcaptain doctor` reports the device tools, fix what the test reports on main, then tag a new version"},
		{Name: "TestProbeCodexLive", Package: "./internal/factory/checks",
			Env: []string{"PRODCAPTAIN_LIVE_CODEX=" + codex, "PRODCAPTAIN_LIVE_PROBE=" + probe}, Fix: cli},
		{Name: "TestCodexPermissionProfileLive", Package: "./internal/agentcli", Tags: "live", Fix: cli},
		{Name: "TestClaudeCredentialReadLive", Package: "./internal/agentcli", Tags: "live", Fix: cli},
	}, nil
}

// runLive runs each live test, and refuses at the first that didn't pass.
func (t *Tool) runLive(ctx context.Context, live []LiveTest) error {
	for _, l := range live {
		args := []string{"test", "-json", "-count=1"}
		if l.Tags != "" {
			args = append(args, "-tags", l.Tags)
		}
		args = append(args, "-run", "^"+l.Name+"$", l.Package)
		t.say("live test %s: go %s", l.Name, strings.Join(args, " "))
		stream := &gotest.Stream{Text: t.Out}
		err := t.runTo(ctx, 30*time.Minute, l.Env, stream, "go", args...)
		err = errors.Join(err, stream.Flush())
		switch got := stream.Result(l.Name); {
		case errors.Is(err, errNotEnded):
			return refuse(leftRunning, "the live test %s left processes running: %v", l.Name, err)
		case errors.Is(err, errInterrupted):
			return refuse("run build again", "the live test %s was interrupted", l.Name)
		case got == "pass" && err == nil:
			t.say("live test %s: PASS", l.Name)
		case got == "skip":
			return refuse(l.Fix, "the live test %s was skipped, so it proved nothing: a live test must run", l.Name)
		case got == "":
			return refuse(l.Fix, "the live test %s didn't run: %v", l.Name, orNone(err))
		default:
			return refuse(l.Fix, "the live test %s failed: %v", l.Name, orNone(err))
		}
	}
	return nil
}

// orNone is err, or that the command reported no error.
func orNone(err error) any {
	if err == nil {
		return "the command reported no error"
	}
	return err
}

func (t *Tool) getenv(key string) string {
	if t.Env == nil {
		return os.Getenv(key)
	}
	v := ""
	for _, kv := range t.Env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

func (t *Tool) say(format string, a ...any) { fmt.Fprintf(t.Out, format+"\n", a...) }

func (t *Tool) git(ctx context.Context, args ...string) (string, error) {
	out, err := gitx.Repo{Dir: t.Dir, Env: t.Env}.Run(ctx, args...)
	return strings.TrimSpace(out), err
}

func (t *Tool) dist(tag string) string { return filepath.Join(t.Dir, "dist", tag) }

// Build checks tag, runs the full check set on its tree, and builds and signs
// the release into dist/<tag>/: the binary, the tarball that holds it,
// checksums.txt and its signature.
func (t *Tool) Build(ctx context.Context, name string) error {
	tag, err := parseTag(name)
	if err != nil {
		return err
	}
	commit, err := t.signedTag(ctx, tag.Name)
	if err != nil {
		return err
	}
	onMain, err := t.remoteRef(ctx, "refs/heads/"+baseBranch)
	if err != nil {
		return err
	}
	if onMain != commit {
		return refuse(fmt.Sprintf("release only what is on %s: delete the tag (git tag -d %[2]s), then tag origin/%[1]s's commit; if you pushed it, tag a new version instead, because a pushed release tag never moves", baseBranch, tag.Name),
			"the tag %s is at %s, and origin/%s is at %s", tag.Name, short(commit), baseBranch, short(onMain))
	}
	if err := t.atTagAndClean(ctx, tag.Name, commit); err != nil {
		return err
	}
	if _, err := os.Stat(t.Key); err != nil {
		return refuse("make the release key, as docs/maintainers/releasing.md says under The release key, or name it with -key",
			"the release key %s can't be read: %v", t.Key, err)
	}
	repo, checks, err := t.project()
	if err != nil {
		return err
	}
	// The live tests are known before the checks run, so a missing device or
	// CLI refuses at once (#289).
	live, probe := t.Live, ""
	if live == nil {
		dir, err := os.MkdirTemp("", "prodcaptain-release-probe")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		probe = filepath.Join(dir, binaryName)
		if live, err = t.releaseLive(probe); err != nil {
			return err
		}
	}
	if err := t.runChecks(ctx, checks, commit); err != nil {
		return err
	}
	if probe != "" {
		t.say("building the prodcaptain the Codex probe's live test runs")
		if err := t.run(ctx, 15*time.Minute, nil, "go", "build", "-o", probe, "./cmd/prodcaptain"); err != nil {
			return failed(err, "fix the build on main, then tag a new version", "the prodcaptain for the live tests didn't build: %v", err)
		}
	}
	if err := t.runLive(ctx, live); err != nil {
		return err
	}
	// A check or a live test that changed the tree would be built into the
	// release.
	if err := t.atTagAndClean(ctx, tag.Name, commit); err != nil {
		var r *Refusal
		if errors.As(err, &r) {
			r.Message = "a check changed the tree: " + r.Message
			r.Next = "make the checks leave the tree as they found it, with what they write in ignored folders: in the profile's commands, or on main under a new tag; then go back to the tag with its committed files (git switch --detach --discard-changes " + tag.Name + ", then git clean -fd) and run build again"
		}
		return err
	}
	dist := t.dist(tag.Name)
	if err := os.RemoveAll(dist); err != nil {
		return err
	}
	if err := os.MkdirAll(dist, 0o755); err != nil {
		return err
	}
	t.say("building the VSIX")
	if err := t.run(ctx, 15*time.Minute, nil, "npm", "--prefix", "vscode", "run", "package"); err != nil {
		return failed(err, "fix the extension's build on main, then tag a new version", "the VSIX didn't build: %v", err)
	}
	bin := filepath.Join(dist, binaryName)
	t.say("building the binary")
	env := []string{"CGO_ENABLED=0", "GOOS=darwin", "GOARCH=arm64"}
	if err := t.run(ctx, 15*time.Minute, env, "go", "build", "-trimpath", "-buildvcs=true", "-tags", "release",
		"-ldflags", ldflags(tag.Name, commit, repo), "-o", bin, "./cmd/prodcaptain"); err != nil {
		return failed(err, "fix the build on main, then tag a new version", "the binary didn't build: %v", err)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		return err
	}
	if err := builtFrom(data, tag.Name, commit); err != nil {
		return err
	}
	when, err := t.git(ctx, "show", "-s", "--format=%ct", commit)
	if err != nil {
		return err
	}
	sec, err := strconv.ParseInt(when, 10, 64)
	if err != nil {
		return fmt.Errorf("the commit time %q: %w", when, err)
	}
	tarball, err := writeTarball(filepath.Join(dist, tarballName(tag.Name)), data, time.Unix(sec, 0))
	if err != nil {
		return err
	}
	sums := filepath.Join(dist, checksumsName)
	if err := os.WriteFile(sums, []byte(checksumLine(tarball, tarballName(tag.Name))), 0o644); err != nil {
		return err
	}
	t.say("signing %s with %s", checksumsName, t.Key)
	if err := t.run(ctx, 10*time.Minute, nil, sshKeygen, "-Y", "sign", "-n", signer, "-f", t.Key, sums); err != nil {
		next := "run build again, and give the release key's passphrase"
		if errors.Is(err, errNotEnded) {
			next = leftRunning
		}
		return refuse(next, "%s wasn't signed: %v", checksumsName, err)
	}
	if err := t.verifyChecksums(ctx, dist); err != nil {
		return err
	}
	t.say("built %s at %s into %s", tag.Name, commit, dist)
	if tag.Pre {
		t.say("next: go run ./tools/release publish %s", tag.Name)
	} else {
		t.say("next: %s acceptance run --wait, then acceptance verify, which writes %s; then go run ./tools/release publish %s",
			filepath.Join("dist", tag.Name, binaryName), filepath.Join("dist", tag.Name, reportName), tag.Name)
	}
	return nil
}

// Publish checks what build made for tag and creates its GitHub release.
func (t *Tool) Publish(ctx context.Context, name string) error {
	tag, err := parseTag(name)
	if err != nil {
		return err
	}
	commit, err := t.signedTag(ctx, tag.Name)
	if err != nil {
		return err
	}
	remote, err := t.remoteRef(ctx, "refs/tags/"+tag.Name+"^{}")
	if err != nil {
		return err
	}
	switch {
	case remote == "":
		return refuse("git push origin "+tag.Name, "the tag %s is not on origin", tag.Name)
	case remote != commit:
		return refuse(fmt.Sprintf("take origin's tag, because a pushed release tag never moves: git fetch --force origin tag %[1]s; then run build again, or tag a new version for the commit you have here", tag.Name),
			"the tag %s is at %s here and at %s on origin", tag.Name, short(commit), short(remote))
	}
	dist := t.dist(tag.Name)
	if err := t.verifyChecksums(ctx, dist); err != nil {
		return err
	}
	data, err := binaryOf(filepath.Join(dist, tarballName(tag.Name)))
	if err != nil {
		return err
	}
	if err := builtFrom(data, tag.Name, commit); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	binarySum := hex.EncodeToString(sum[:])
	assets := []string{tarballName(tag.Name), checksumsName, signatureName}
	if !tag.Pre {
		if err := checkReport(filepath.Join(dist, reportName), binarySum, tag.Name); err != nil {
			return err
		}
		assets = append(assets, reportName)
	}
	repo, _, err := t.project()
	if err != nil {
		return err
	}
	gh := &ghx.Client{Dir: t.Dir, Env: t.Env, Pacer: t.Pacer}
	_, err = gh.Read(ctx, "release", "view", tag.Name, "--repo", repo, "--json", "tagName")
	var ce *ghx.CommandError
	switch {
	case err == nil:
		return refuse("nothing to publish: tag a new version for a new release",
			"%s already has a release %s", repo, tag.Name)
	case !errors.As(err, &ce) || !strings.Contains(ce.Message(), "release not found"):
		return refuse("run publish again once gh can reach GitHub", "can't tell whether %s has a release %s: %v", repo, tag.Name, err)
	}
	// gh refuses --notes-from-tag with --repo, so the notes are the tag's
	// message as git reads it here, without its signature.
	notes, err := t.git(ctx, "for-each-ref", "--format=%(contents:subject)%0a%0a%(contents:body)", "refs/tags/"+tag.Name)
	if err != nil {
		return err
	}
	args := []string{"release", "create", tag.Name}
	for _, a := range assets {
		args = append(args, filepath.Join("dist", tag.Name, a))
	}
	args = append(args, "--repo", repo, "--verify-tag", "--title", tag.Name, "--notes", strings.TrimSpace(notes))
	if tag.Pre {
		args = append(args, "--prerelease")
	}
	out, err := gh.Write(ctx, args...)
	if err != nil {
		return refuse(fmt.Sprintf("it may have been made in part: see it with gh release view %[1]s --repo %[2]s, and delete it with gh release delete %[1]s --repo %[2]s, which keeps the tag; then run publish again", tag.Name, repo),
			"the release wasn't created: %v", err)
	}
	t.say("published %s (binary sha256 %s): %s", tag.Name, binarySum, strings.TrimSpace(string(out)))
	return nil
}

// signedTag checks that tag is a tag object whose SSH signature verifies
// against release/allowed_signers as the tag's commit holds it, and returns
// that commit. The worktree's copy, which every signature check reads, must
// be the same bytes: an uncommitted key, or another branch's list, is never
// trusted.
func (t *Tool) signedTag(ctx context.Context, tag string) (string, error) {
	ref := "refs/tags/" + tag
	tagAgain := fmt.Sprintf("tag with the release key: git tag -d %[1]s, then git tag -s %[1]s -m %[1]s (if you pushed it, tag a new version instead, because a pushed release tag never moves)", tag)
	kind, err := t.git(ctx, "cat-file", "-t", ref)
	if err != nil {
		return "", refuse(fmt.Sprintf("git tag -s %[1]s -m %[1]s, then git push origin %[1]s", tag), "there is no tag %s", tag)
	}
	if kind != "tag" {
		return "", refuse(tagAgain, "the tag %s is not signed: it is a lightweight tag", tag)
	}
	commit, err := t.git(ctx, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	addKey := "add the release key to " + allowedSigners + ", as docs/maintainers/releasing.md says under The release key, and tag a commit that holds it"
	committed, err := gitx.Repo{Dir: t.Dir, Env: t.Env}.Run(ctx, "cat-file", "blob", commit+":"+allowedSigners)
	if err != nil {
		return "", refuse(addKey, "the tag %s's commit has no %s", tag, allowedSigners)
	}
	if !hasKey([]byte(committed)) {
		return "", refuse(addKey, "%s holds no key", allowedSigners)
	}
	allowed := filepath.Join(t.Dir, allowedSigners)
	data, err := os.ReadFile(allowed)
	if err != nil || string(data) != committed {
		return "", refuse(fmt.Sprintf("restore it: git restore --source=%s -- %s; then run the command again", tag, allowedSigners),
			"%s here is not the one the tag %s holds: only the committed keys are trusted", allowedSigners, tag)
	}
	_, stderr, err := gitx.Repo{Dir: t.Dir, Env: t.Env}.RunStderr(ctx,
		"-c", "gpg.ssh.allowedSignersFile="+allowed, "-c", "gpg.ssh.program="+sshKeygen, "verify-tag", ref)
	if err != nil {
		var ge *gitx.Error
		if errors.As(err, &ge) {
			stderr = ge.Stderr
		}
		if strings.Contains(stderr, "no signature found") {
			return "", refuse(tagAgain, "the tag %s is not signed", tag)
		}
		return "", refuse(tagAgain, "the tag %s is not signed by a key in %s: %s", tag, allowedSigners, oneLine(stderr))
	}
	return commit, nil
}

// hasKey tells whether an allowed_signers file has a line that isn't blank or
// a comment.
func hasKey(data []byte) bool { return update.HasKey(data) }

// remoteRef is the commit origin has at ref, "" when origin has no such ref.
func (t *Tool) remoteRef(ctx context.Context, ref string) (string, error) {
	out, err := t.git(ctx, "ls-remote", "origin", ref)
	if err != nil {
		return "", refuse("check that origin can be reached, then run the command again", "can't read %s on origin: %v", ref, err)
	}
	for _, line := range strings.Split(out, "\n") {
		if sha, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			return sha, nil
		}
	}
	return "", nil
}

// atTagAndClean checks that the worktree is the tag's commit, with nothing
// changed and no file git would track that isn't committed.
func (t *Tool) atTagAndClean(ctx context.Context, tag, commit string) error {
	status, err := t.git(ctx, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		lines := strings.Split(status, "\n")
		if len(lines) > 5 {
			lines = append(lines[:5], "…")
		}
		return refuse("commit, stash or remove the changes, then run build again",
			"the tree is not clean:\n%s", strings.Join(lines, "\n"))
	}
	head, err := t.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != commit {
		return refuse("git switch --detach "+tag, "the worktree is at %s, not at the tag %s (%s)", short(head), tag, short(commit))
	}
	return nil
}

// project is the release repository and the checks of the worktree's profile.
func (t *Tool) project() (string, []profile.Check, error) {
	importIt := "import this repository's profile with prodcaptain profile import, so that its checks and github.repo are known"
	home, err := profile.Home(t.getenv)
	if err != nil {
		return "", nil, err
	}
	p, err := profile.ForWorktree(home, t.Dir)
	if err != nil {
		return "", nil, refuse(importIt, "no profile for %s: %v", t.Dir, err)
	}
	repo, _, err := p.GitHub()
	if err != nil {
		return "", nil, err
	}
	if repo == "" {
		return "", nil, refuse(importIt, "the profile %s sets no github.repo", p.Path)
	}
	checks, err := p.Checks()
	if err != nil {
		return "", nil, err
	}
	return repo, checks, nil
}

// runChecks runs every check of the profile, outside the check sandbox, and
// the secret scan on the tag's tree. A required check that fails, any check
// whose processes could not all be ended, or a scan that finds anything or
// fails, refuses the build.
func (t *Tool) runChecks(ctx context.Context, checks []profile.Check, commit string) error {
	required := 0
	for _, c := range checks {
		if c.Required {
			required++
		}
	}
	if required == 0 {
		return refuse("add one with prodcaptain profile add-check <id> --command=<command>, or mark one required in the profile, then run build again",
			"no check is required in the profile, and a missing check is never a pass")
	}
	fix := "fix it on main, then tag a new version"
	for _, c := range checks {
		if c.NotApplicableReason != nil {
			t.say("check %s: NOT_APPLICABLE: %s", c.ID, *c.NotApplicableReason)
			continue
		}
		timeout := time.Duration(c.TimeoutS) * time.Second
		if c.TimeoutS <= 0 {
			timeout = profile.DefaultTimeoutS * time.Second
		}
		t.say("check %s: %s", c.ID, c.Command)
		// Outside the sandbox, the tests it skips run too; those that still
		// skip are listed, or unknown (#289).
		// The CLIs named for the live tests aren't a check's: its own tests
		// put stand-ins on PATH.
		out := io.Writer(t.Out)
		var stream *gotest.Stream
		if c.Skips == gotest.Format {
			stream = &gotest.Stream{Text: t.Out}
			out = stream
		}
		err := t.runTo(ctx, timeout, []string{"PRODCAPTAIN_CLAUDE=", "PRODCAPTAIN_CODEX="}, out, "/bin/sh", "-c", c.Command)
		if stream != nil {
			err = errors.Join(err, stream.Flush())
		}
		t.say("check %s: %s", c.ID, gotest.Of(c.Skips, stream))
		switch {
		case err == nil:
			t.say("check %s: PASS", c.ID)
		case errors.Is(err, errNotEnded):
			// Even for an optional check: what it left may still change
			// the tree build builds from.
			return refuse(leftRunning, "the check %s left processes running: %v", c.ID, err)
		case errors.Is(err, errInterrupted):
			return refuse("run build again", "the check %s was interrupted%s", c.ID, strings.TrimPrefix(err.Error(), errInterrupted.Error()))
		case c.Required:
			return refuse(fix, "the required check %s failed: %v", c.ID, err)
		default:
			t.say("check %s: FAIL (optional): %v", c.ID, err)
		}
	}
	tree, err := t.git(ctx, "rev-parse", "--verify", commit+"^{tree}")
	if err != nil {
		return err
	}
	// The tag's own allow list: its commit was reviewed and merged.
	found, err := secretscan.Tree(ctx, t.Dir, tree, tree)
	if err != nil {
		return refuse("run build again; a scan that fails is never a pass", "the secret scan failed: %v", err)
	}
	for _, h := range found.Accepted {
		t.say("secret scan: accepted in %s: %s", secretscan.AllowFile, h)
	}
	hits := found.Hits
	if len(hits) > 0 {
		var where []string
		for _, h := range hits {
			where = append(where, h.String())
		}
		return refuse("remove each secret on main, rotate any that was committed, then tag a new version",
			"the secret scan found possible secrets: %s", strings.Join(where, ", "))
	}
	t.say("check %s: PASS", profile.ReservedCheckID)
	return nil
}

// errInterrupted is a command that Ctrl-C ended.
var errInterrupted = errors.New("interrupted")

// errNotEnded is a command whose process group run could not end: some of
// its processes may still run.
var errNotEnded = errors.New("could not all be ended")

// killGrace is how long a command's group has, after SIGTERM, before it is
// killed.
const killGrace = 10 * time.Second

// run runs a command in the worktree, its output on Out, in a process group
// of its own that lead leads. It returns once no process of that group runs:
// after the command has ended, every process it left in the group is ended
// too, and at the timeout, or on Ctrl-C, the group is sent SIGTERM, then
// SIGKILL. Signals go to the group before its leader is reaped, so the
// group's ID is still its own.
//
// When the tool runs in the foreground of the terminal on its standard input,
// the group gets that terminal while it runs, as a shell gives it to a job,
// and the tool takes it back after, with the settings it had. macOS stops a
// group in the background of its terminal when it reads the terminal or
// changes its settings, so a check such as vscode-test, or ssh-keygen asking
// for the key's passphrase, would otherwise wait for its timeout (#240).
// Ctrl-C and Ctrl-Z then reach the group, not the tool: lead tells the tool
// of them, and run ends the group and returns errInterrupted, whatever the
// command does with SIGINT or SIGTSTP. Before lead takes the terminal and
// after it gives it back, Ctrl-C reaches the tool, whose ctx ends: run
// returns errInterrupted then too, and starts no command once ctx has ended.
// A group that stops itself, lead included, is ended too.
func (t *Tool) run(ctx context.Context, timeout time.Duration, env []string, name string, args ...string) error {
	return t.runTo(ctx, timeout, env, t.Out, name, args...)
}

// runTo is run, with the command's output to out.
func (t *Tool) runTo(ctx context.Context, timeout time.Duration, env []string, out io.Writer, name string, args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding the release tool to lead %s: %w", name, err)
	}
	// A Ctrl-C that reaches the tool is in sigs as soon as it is delivered;
	// parent ends only once its own goroutine has seen it.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	running, interrupt := context.WithCancel(ctx)
	defer interrupt()
	// killing ends when the group is to be ended: see below.
	killing, kill := context.WithCancel(context.Background())
	defer kill()
	reports, reportsW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reports.Close()
	cmd := exec.CommandContext(killing, self, append([]string{name}, args...)...) // #nosec G204 -- the release tool, leading the profile's checks and the release's fixed commands.
	cmd.Dir = t.Dir
	base := t.Env
	if base == nil {
		base = os.Environ()
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, out
	// lead asks for the terminal on reports, and is given it on granted.
	granted, grantedW, err := os.Pipe()
	if err != nil {
		_ = reportsW.Close()
		return err
	}
	defer grantedW.Close()
	cmd.ExtraFiles = []*os.File{reportsW, granted}
	tty, foreground := foregroundTerminal(os.Stdin)
	leader := "1"
	var modes *unix.Termios
	if foreground {
		if modes, err = unix.IoctlGetTermios(tty, unix.TIOCGETA); err != nil {
			_ = reportsW.Close()
			_ = granted.Close()
			return fmt.Errorf("reading the terminal's settings: %w", err)
		}
		// lead is given the terminal once it watches for Ctrl-C.
		leader = leadForeground
	}
	cmd.Env = append(append(append([]string(nil), base...), env...), leaderEnv+"="+leader)
	group := engexec.ConfigureAgentCommand(cmd, engexec.AgentProcessSupervision{ProcessGroup: true, TerminationGrace: killGrace})
	if parent.Err() != nil || len(sigs) > 0 {
		// Ctrl-C came before the command started: it doesn't start.
		_ = reportsW.Close()
		_ = granted.Close()
		return outcome(name, timeout, ended{interrupted: errors.Is(parent.Err(), context.Canceled) || len(sigs) > 0, err: parent.Err()})
	}
	err = startCommand(cmd)
	_ = reportsW.Close()
	_ = granted.Close()
	// handOver gives lead's group the terminal, unless run is ending the
	// group: the two never overlap, so the group never gets the terminal
	// after run has taken it back. Nor does it after Ctrl-C reached the tool,
	// also before run has begun to end the group: lead then starts no
	// command.
	var (
		terminal sync.Mutex
		ending   bool
		termErr  error
	)
	handOver := func() {
		terminal.Lock()
		defer terminal.Unlock()
		if !ending && parent.Err() == nil && len(sigs) == 0 {
			termErr = setForeground(tty, cmd.Process.Pid)
			if termErr == nil {
				_, _ = grantedW.Write([]byte{'g'})
			}
		}
		_ = grantedW.Close()
	}
	var interrupted atomic.Bool
	read := make(chan struct{})
	go func() {
		defer close(read)
		b := make([]byte, 1)
		for {
			if _, err := reports.Read(b); err != nil {
				return
			}
			if b[0] == 'r' {
				handOver()
				continue
			}
			interrupted.Store(true)
			interrupt()
		}
	}()
	var end ended
	if err == nil {
		pid := cmd.Process.Pid
		var stopped atomic.Bool
		exited, tookBack := make(chan struct{}), make(chan struct{})
		// A stop of the whole group, lead included, is never reported:
		// the tool watches for it.
		go func() {
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-exited:
					return
				case <-tick.C:
					if leaderState(pid) == procStopped {
						stopped.Store(true)
						interrupt()
						return
					}
				}
			}
		}()
		// At the timeout, an interruption or a stop, the tool takes the
		// terminal back before it ends the group, so a Ctrl-C while the
		// group ends reaches the tool. The command timed out only if its
		// leader still runs at the deadline, however late the tool learns
		// that it ended.
		go func() {
			defer close(tookBack)
			select {
			case <-running.Done():
				end.timedOut = errors.Is(ctx.Err(), context.DeadlineExceeded) && leaderState(pid) != procExited
				terminal.Lock()
				ending = true
				if foreground {
					end.termErr = giveBack(tty, modes)
				}
				_ = grantedW.Close()
				terminal.Unlock()
				kill()
			case <-exited:
			}
		}()
		end.groupErr = group.AwaitExitOrKill(killing)
		leaderEnded()
		close(exited)
		<-tookBack
		end.stopped = stopped.Load()
		if foreground {
			// lead gave the terminal back, unless it was killed.
			end.termErr = errors.Join(end.termErr, giveBack(tty, modes))
		}
		// The leader has ended: each Ctrl-C it saw is read once its
		// reports close.
		<-read
		end.termErr = errors.Join(termErr, end.termErr) // handOver's, read once reports are closed
		if end.groupErr == nil {
			end.groupErr = endGroup(name, group)
		}
		err = cmd.Wait()
		// A Ctrl-C that came while lead didn't watch for it ended lead.
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() && ws.Signal() == syscall.SIGINT {
			interrupted.Store(true)
		}
	}
	if foreground {
		// Also the settings that what the command left behind changed.
		end.termErr = errors.Join(end.termErr, giveBack(tty, modes))
	}
	// From the moment the tool has the terminal back, Ctrl-C reaches the
	// tool. Stop returns once each one delivered so far is in sigs, also one
	// that parent hasn't seen yet.
	signal.Stop(sigs)
	end.interrupted = interrupted.Load() || errors.Is(parent.Err(), context.Canceled) || len(sigs) > 0
	end.err = err
	return outcome(name, timeout, end)
}

// startCommand, leaderEnded and endGroup are test seams: startCommand starts
// the command, leaderEnded runs once run has seen its leader end, and
// endGroup ends what the command left in its group.
var (
	startCommand = (*exec.Cmd).Start
	leaderEnded  = func() {}
	endGroup     = func(_ string, g *engexec.AgentGroupSupervisor) error { return g.EndGroup() }
)

// ended is what run saw of how a command ended.
type ended struct {
	interrupted bool  // by Ctrl-C or Ctrl-Z
	stopped     bool  // the whole group was stopped
	timedOut    bool  // its leader still ran at the deadline
	groupErr    error // its group couldn't be ended
	termErr     error // the terminal couldn't be taken back
	err         error // how its leader ended
}

// outcome is run's result for a command that ended as end says. Ctrl-C comes
// first, whatever else went wrong, so build refuses with "run build again".
func outcome(name string, timeout time.Duration, end ended) error {
	var cleanup error
	if end.termErr != nil {
		cleanup = fmt.Errorf("taking the terminal back from %s: %w", name, end.termErr)
	}
	if end.groupErr != nil {
		cleanup = errors.Join(cleanup, fmt.Errorf("the processes of %s %w: %w", name, errNotEnded, end.groupErr))
	}
	switch {
	case end.interrupted && cleanup != nil:
		return fmt.Errorf("%w; %w", errInterrupted, singleLine{cleanup})
	case end.interrupted:
		return errInterrupted
	case cleanup != nil:
		return cleanup
	case end.stopped:
		return fmt.Errorf("the processes of %s were stopped", name)
	case end.timedOut:
		return fmt.Errorf("timed out after %s", timeout)
	}
	return end.err
}

// singleLine is an error whose message is on one line.
type singleLine struct{ error }

func (e singleLine) Error() string { return strings.ReplaceAll(e.error.Error(), "\n", "; ") }
func (e singleLine) Unwrap() error { return e.error }

// Process states for leaderState.
const (
	procRunning = iota
	procStopped
	procExited
)

// leaderState is whether the process pid, a child of the tool's, runs, is
// stopped, or has exited and isn't reaped yet. A process the kernel doesn't
// know reads as running.
func leaderState(pid int) int {
	const sstop, szomb = 4, 5 // p_stat in <sys/proc.h>
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	switch {
	case err != nil:
		return procRunning
	case kp.Proc.P_stat == sstop:
		return procStopped
	case kp.Proc.P_stat == szomb:
		return procExited
	}
	return procRunning
}

// foregroundTerminal is the descriptor of f, and whether f is a terminal
// whose foreground is this process's group.
func foregroundTerminal(f *os.File) (int, bool) {
	fd := int(f.Fd()) // #nosec G115 -- a descriptor number.
	pgrp, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return fd, err == nil && pgrp == unix.Getpgrp()
}

// giveBack makes this process's group the foreground of the terminal fd
// again, with the settings modes. The tool calls it from the background,
// where either change would stop it with SIGTTOU.
func giveBack(fd int, modes *unix.Termios) error {
	return withoutTTOU(func() error {
		return errors.Join(unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, unix.Getpgrp()),
			unix.IoctlSetTermios(fd, unix.TIOCSETA, modes))
	})
}

// ldflags set the binary's version, commit and release repository.
func ldflags(tag, commit, repo string) string {
	return fmt.Sprintf("-X %s=%s -X %s=%s -X %s=%s", versionVar, tag, commitVar, commit, repoVar, repo)
}

// builtFrom checks that the binary was built from commit, with no change in
// the tree, for darwin/arm64 without cgo. With -trimpath Go records no
// -ldflags in the build information, so the commit is the one git stamped.
func builtFrom(data []byte, tag, commit string) error {
	rebuild := "run go run ./tools/release build " + tag + " again"
	info, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil {
		return refuse(rebuild, "the binary's build information can't be read: %v", err)
	}
	set := map[string]string{}
	for _, s := range info.Settings {
		set[s.Key] = s.Value
	}
	switch {
	case set["vcs.revision"] != commit:
		return refuse(rebuild, "the binary was built from %s, and the tag %s is now at %s: the tag has moved since build", short(set["vcs.revision"]), tag, short(commit))
	case set["vcs.modified"] != "false":
		return refuse(rebuild, "the binary was built from a tree with changes")
	case set["CGO_ENABLED"] != "0" || set["GOOS"] != "darwin" || set["GOARCH"] != "arm64":
		return refuse(rebuild, "the binary is not a darwin/arm64 build without cgo")
	}
	return nil
}

// writeTarball writes a gzipped tar that holds the binary alone, as
// prodcaptain, and returns the tarball's bytes. Its times are the commit's, so a
// rebuild of the same commit makes the same bytes.
func writeTarball(path string, bin []byte, when time.Time) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	hdr := &tar.Header{Name: binaryName, Mode: 0o755, Size: int64(len(bin)), ModTime: when, Typeflag: tar.TypeReg, Format: tar.FormatPAX}
	if err := tw.WriteHeader(hdr); err != nil {
		return nil, err
	}
	if _, err := tw.Write(bin); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), os.WriteFile(path, buf.Bytes(), 0o644)
}

// maxBinary is the most of a tarball's binary publish reads.
const maxBinary = 1 << 30

// binaryOf is the binary the tarball holds.
func binaryOf(path string) ([]byte, error) {
	rebuild := "run go run ./tools/release build again"
	f, err := os.Open(path)
	if err != nil {
		return nil, refuse(rebuild, "the tarball can't be read: %v", err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, refuse(rebuild, "%s is not a gzipped tar: %v", filepath.Base(path), err)
	}
	tr := tar.NewReader(zr)
	var bin []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, refuse(rebuild, "%s can't be read: %v", filepath.Base(path), err)
		}
		if hdr.Name != binaryName || hdr.Typeflag != tar.TypeReg || bin != nil {
			return nil, refuse(rebuild, "%s holds %s: it must hold the binary %s alone", filepath.Base(path), hdr.Name, binaryName)
		}
		if bin, err = io.ReadAll(io.LimitReader(tr, maxBinary)); err != nil {
			return nil, refuse(rebuild, "%s can't be read: %v", filepath.Base(path), err)
		}
	}
	if bin == nil {
		return nil, refuse(rebuild, "%s holds no binary", filepath.Base(path))
	}
	return bin, nil
}

func checksumLine(data []byte, name string) string { return update.ChecksumLine(data, name) }

// verifyChecksums checks the signature of dist's checksums.txt against
// release/allowed_signers, and that it names the tarball's exact bytes.
func (t *Tool) verifyChecksums(ctx context.Context, dist string) error {
	tag := filepath.Base(dist)
	rebuild := "run go run ./tools/release build " + tag + " again"
	sums, err := os.ReadFile(filepath.Join(dist, checksumsName))
	if err != nil {
		return refuse(rebuild, "%s can't be read: %v", filepath.Join("dist", tag, checksumsName), err)
	}
	cmd := exec.CommandContext(ctx, sshKeygen, "-Y", "verify", "-f", filepath.Join(t.Dir, allowedSigners), // #nosec G204 -- fixed arguments.
		"-I", signer, "-n", signer, "-s", filepath.Join(dist, signatureName))
	cmd.Dir, cmd.Env, cmd.Stdin = t.Dir, t.Env, bytes.NewReader(sums)
	if out, err := cmd.CombinedOutput(); err != nil {
		if !update.Rejected(err) {
			return fmt.Errorf("running %s to check %s: %w", sshKeygen, checksumsName, err)
		}
		return refuse(rebuild, "%s is not signed by the release key: %s", checksumsName, oneLine(string(out)))
	}
	want := tarballName(tag)
	tarball, err := os.ReadFile(filepath.Join(dist, want))
	if err != nil {
		return refuse(rebuild, "the tarball can't be read: %v", err)
	}
	if string(sums) != checksumLine(tarball, want) {
		return refuse(rebuild, "%s doesn't name the bytes of %s: they changed after build signed them", checksumsName, want)
	}
	return nil
}

// checkReport checks that the acceptance report names the binary's sha256.
func checkReport(path, binarySum, tag string) error {
	accept := fmt.Sprintf("run acceptance with this binary: dist/%[1]s/prodcaptain acceptance run --wait, then acceptance verify, which writes dist/%[1]s/%[2]s", tag, reportName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return refuse(accept, "%s has no acceptance report: a release needs one", tag)
	}
	if err != nil {
		return refuse(accept, "the acceptance report can't be read: %v", err)
	}
	var report struct {
		BinarySHA256 string `json:"binary_sha256"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return refuse(accept, "the acceptance report is not JSON: %v", err)
	}
	if report.BinarySHA256 != binarySum {
		return refuse(accept, "the acceptance report is for the binary %q, and the tarball holds %s: acceptance ran on other bytes", report.BinarySHA256, binarySum)
	}
	return nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	if sha == "" {
		return "(none)"
	}
	return sha
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
