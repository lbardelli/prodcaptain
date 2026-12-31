package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
)

// The tests sign with real ed25519 keys made by ssh-keygen, verify with
// /usr/bin/ssh-keygen, and download through the recording gh stub.

const repo = "example/product"

// keyPair makes an ed25519 key with no passphrase, and returns its private
// half's path and its allowed_signers line.
func keyPair(t *testing.T, name string) (key, allowed string) {
	t.Helper()
	key = filepath.Join(t.TempDir(), name)
	run(t, SSHKeygen, "-q", "-t", "ed25519", "-N", "", "-C", name, "-f", key)
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return key, fmt.Sprintf("%s namespaces=\"git,%s\" %s\n", Signer, Signer, strings.TrimSpace(string(pub)))
}

func run(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// tarball is a release tarball that holds bin as prodcaptain.
func tarball(t *testing.T, bin string) string {
	t.Helper()
	return tarballFor(t, "darwin", "arm64", bin)
}

var fixtureMu sync.Mutex

var fixtureBuilt = map[string]string{}

// fixture is a real Go binary built for goos/goarch with CGO_ENABLED=0, so
// its build info is the one a release binary has. It is built once per
// platform; a test marks one by appending text, which build info ignores.
func fixture(t *testing.T, goos, goarch string) string {
	t.Helper()
	fixtureMu.Lock()
	defer fixtureMu.Unlock()
	key := goos + "/" + goarch
	if b, ok := fixtureBuilt[key]; ok {
		return b
	}
	dir, err := os.MkdirTemp("", "update-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	for name, text := range map[string]string{"go.mod": "module fixture\n\ngo 1.21\n", "main.go": "package main\n\nfunc main() {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "build", "-o", "out", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the %s fixture: %v\n%s", key, err, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	fixtureBuilt[key] = string(data)
	return fixtureBuilt[key]
}

// tarballFor holds the goos/goarch fixture binary, marked with bin.
func tarballFor(t *testing.T, goos, goarch, bin string) string {
	t.Helper()
	bin = fixture(t, goos, goarch) + bin
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: BinaryName, Mode: 0o755, Size: int64(len(bin)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, bin); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// sign is the signature of data by key, as tools/release makes it.
func sign(t *testing.T, key, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ChecksumsName)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, SSHKeygen, "-Y", "sign", "-n", Signer, "-f", key, path)
	sig, err := os.ReadFile(path + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	return string(sig)
}

// assets are a release's files for tag, holding bin, signed by key.
func assets(t *testing.T, key, tag, bin string) map[string]string {
	t.Helper()
	tb := tarball(t, bin)
	sums := ChecksumLine([]byte(tb), TarballName(tag, "darwin", "arm64"))
	return map[string]string{TarballName(tag, "darwin", "arm64"): tb, ChecksumsName: sums, SignatureName: sign(t, key, sums)}
}

// archive is the darwin/arm64 archive of tag.
func archive(tag string) string { return TarballName(tag, "darwin", "arm64") }

// signed is a release whose checksums.txt is sums, signed by key, with the
// archive files given.
func signed(t *testing.T, key, sums string, files map[string]string) map[string]string {
	t.Helper()
	out := map[string]string{ChecksumsName: sums, SignatureName: sign(t, key, sums)}
	for k, v := range files {
		out[k] = v
	}
	return out
}

// installed is a binary at a path of t's own, holding text.
func installed(t *testing.T, text string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "prodcaptain")
	if err := os.WriteFile(exe, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func updater(stub *ghtest.Stub, allowed, exe string) *Updater {
	return &Updater{
		Repo: repo, Version: "v0.9.0", AllowedSigners: []byte(allowed), Executable: exe,
		GH: &ghx.Client{Path: stub.Path}, GOOS: "darwin", GOARCH: "arm64",
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// refused checks that err is a refusal that says want and names a next
// action, and that the installed binary is untouched, with nothing beside it.
func refused(t *testing.T, err error, want, exe, text string) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("got %v, want a refusal that says %q", err, want)
	}
	if !strings.Contains(r.Message, want) {
		t.Errorf("refused with %q, want it to say %q", r.Message, want)
	}
	if r.Next == "" {
		t.Errorf("the refusal %q has no next action", r.Message)
	}
	if got := readFile(t, exe); got != text {
		t.Errorf("the installed binary holds %q after a refusal, want %q", got, text)
	}
	for _, p := range []string{exe + ".new", exe + ".prev"} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists after a refusal (%v)", filepath.Base(p), err)
		}
	}
}

// updated checks that the update installed tag's bin in place of old.
func updated(t *testing.T, res Result, err error, tag, exe, bin, old string) {
	t.Helper()
	if err != nil {
		t.Fatalf("update %s: %v", tag, err)
	}
	if res.Status != Updated || res.Tag != tag || res.Path != exe || res.Prev != exe+".prev" {
		t.Errorf("update gave %+v, want %s updated at %s with %s.prev", res, tag, exe, exe)
	}
	if got, want := readFile(t, exe), fixture(t, "darwin", "arm64")+bin; got != want {
		t.Errorf("the installed binary is not the release's %q binary", bin)
	}
	if got := readFile(t, exe+".prev"); got != old {
		t.Errorf("prodcaptain.prev holds %q, want the replaced %q", got, old)
	}
}

func TestRefusesTamperedTarball(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	good := assets(t, key, "v1.0.0", "new")
	bad := map[string]string{}
	for k, v := range good {
		bad[k] = v
	}
	bad[archive("v1.0.0")] = tarball(t, "evil")
	stub := ghtest.New(t)
	stub.Once(t, "release download v1.0.0", ghtest.Reply{Files: bad})
	stub.On(t, "release download v1.0.0", ghtest.Reply{Files: good})
	u := updater(stub, allowed, exe)

	_, err := u.Update(context.Background(), "v1.0.0")
	refused(t, err, "doesn't name the bytes of "+archive("v1.0.0"), exe, "old")

	// The next action: run update again once the release is right.
	res, err := u.Update(context.Background(), "v1.0.0")
	updated(t, res, err, "v1.0.0", exe, "new", "old")
}

func TestRefusesTamperedSignature(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	other, _ := keyPair(t, "other")
	good := assets(t, key, "v1.0.0", "new")
	evil := tarball(t, "evil")
	evilSums := ChecksumLine([]byte(evil), archive("v1.0.0"))
	cases := map[string]map[string]string{
		// checksums.txt names other bytes, under the release's signature.
		"checksums changed": {archive("v1.0.0"): evil, ChecksumsName: evilSums, SignatureName: good[SignatureName]},
		// Everything signed, by a key that isn't the release key.
		"another key": assets(t, other, "v1.0.0", "evil"),
		// A signature that isn't one.
		"garbled signature": {archive("v1.0.0"): good[archive("v1.0.0")], ChecksumsName: good[ChecksumsName],
			SignatureName: strings.Replace(good[SignatureName], "SIGNATURE", "SIGNATUR3", 1)},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			exe := installed(t, "old")
			stub := ghtest.New(t)
			stub.Once(t, "release download v1.0.0", ghtest.Reply{Files: files})
			stub.On(t, "release download v1.0.0", ghtest.Reply{Files: good})
			u := updater(stub, allowed, exe)

			_, err := u.Update(context.Background(), "v1.0.0")
			refused(t, err, "is not signed by the release key", exe, "old")

			res, err := u.Update(context.Background(), "v1.0.0")
			updated(t, res, err, "v1.0.0", exe, "new", "old")
		})
	}
}

func TestRefusesSignedAssetsOfAnotherTag(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	// v1.0.0's own signed files, offered as v1.1.0's: checksums.txt has no
	// line for v1.1.0's tarball, so v1.1.0 can't be replaced by an older release.
	older := assets(t, key, "v1.0.0", "older")
	files := map[string]string{archive("v1.1.0"): older[archive("v1.0.0")], ChecksumsName: older[ChecksumsName], SignatureName: older[SignatureName]}
	stub := ghtest.New(t)
	stub.On(t, "release download v1.1.0", ghtest.Reply{Files: files})

	_, err := updater(stub, allowed, exe).Update(context.Background(), "v1.1.0")
	refused(t, err, "has no line for "+archive("v1.1.0"), exe, "old")
}

func TestRenameNeverOverwrites(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	before, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	// The running binary, as a driver started before the update holds it.
	running, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	// What an interrupted earlier update leaves: a .new and a .prev.
	for _, p := range []string{exe + ".new", exe + ".prev"} {
		if err := os.WriteFile(p, []byte("stale"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The operator runs prodcaptain through a link to the binary.
	link := filepath.Join(filepath.Dir(exe), "link")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	stub := ghtest.New(t)
	stub.On(t, "release download v1.0.0", ghtest.Reply{Files: assets(t, key, "v1.0.0", "new")})

	res, err := updater(stub, allowed, link).Update(context.Background(), "v1.0.0")
	updated(t, res, err, "v1.0.0", exe, "new", "old")

	if got, err := io.ReadAll(running); err != nil || string(got) != "old" {
		t.Errorf("the running binary's file reads %q (%v) after the update, want %q: it was written in place", got, err, "old")
	}
	prev, err := os.Stat(exe + ".prev")
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, prev) {
		t.Error("prodcaptain.prev is not the file that was running")
	}
	now, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, now) {
		t.Error("the update wrote into the running binary's file instead of renaming a new one into place")
	}
	if _, err := os.Lstat(exe + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("prodcaptain.new is left after the update (%v)", err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link to the binary was replaced (%v): the update must replace the file it points to", err)
	}
	if fi := now.Mode().Perm(); fi&0o111 == 0 {
		t.Errorf("the new binary is not executable: %v", fi)
	}
}

func TestUpdateSkipsPrereleaseUnlessNamed(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	stub := ghtest.New(t)
	stub.On(t, "release list --repo "+repo, ghtest.Reply{Stdout: `[
		{"tagName": "v1.2.0-test.1", "isDraft": false, "isPrerelease": true},
		{"tagName": "v1.1.0", "isDraft": true, "isPrerelease": false},
		{"tagName": "v1.11.0-beta.1", "isDraft": false, "isPrerelease": false},
		{"tagName": "v1.0.1-test.1", "isDraft": false, "isPrerelease": false},
		{"tagName": "v1.9.0", "isDraft": false, "isPrerelease": false},
		{"tagName": "v1.10.0", "isDraft": false, "isPrerelease": false},
		{"tagName": "v0.10.0", "isDraft": false, "isPrerelease": false},
		{"tagName": "v1.10.0-rc1", "isDraft": false, "isPrerelease": false}
	]`})
	// v1.10.0 is the latest by number; as strings, v1.9.0 would be.
	stub.On(t, "release download v1.10.0", ghtest.Reply{Files: assets(t, key, "v1.10.0", "release")})
	stub.On(t, "release download v1.2.0-test.1", ghtest.Reply{Files: assets(t, key, "v1.2.0-test.1", "test")})
	u := updater(stub, allowed, exe)

	res, err := u.Update(context.Background(), "")
	updated(t, res, err, "v1.10.0", exe, "release", "old")

	res, err = u.Update(context.Background(), "v1.2.0-test.1")
	updated(t, res, err, "v1.2.0-test.1", exe, "test", fixture(t, "darwin", "arm64")+"release")

	var downloads []string
	for _, c := range stub.Calls(t) {
		if len(c.Args) > 2 && c.Args[0] == "release" && c.Args[1] == "download" {
			downloads = append(downloads, c.Args[2])
		}
	}
	if strings.Join(downloads, " ") != "v1.10.0 v1.2.0-test.1" {
		t.Errorf("downloaded %v, want v1.10.0 with no tag, then the named test tag", downloads)
	}
}

func TestUpdateRefusesWithNoReleaseToInstall(t *testing.T) {
	t.Parallel()
	_, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	stub := ghtest.New(t)
	stub.On(t, "release list --repo "+repo, ghtest.Reply{Stdout: `[{"tagName": "v1.2.0-test.1", "isDraft": false, "isPrerelease": true}]`})

	_, err := updater(stub, allowed, exe).Update(context.Background(), "")
	refused(t, err, "has no release that is not a pre-release", exe, "old")
}

func TestUpdateLeavesTheCurrentReleaseAlone(t *testing.T) {
	t.Parallel()
	_, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	stub := ghtest.New(t)
	u := updater(stub, allowed, exe)
	u.Version = "v1.0.0"

	res, err := u.Update(context.Background(), "v1.0.0")
	if err != nil || res.Status != AlreadyCurrent {
		t.Fatalf("update to the running version gave %+v, %v; want %s", res, err, AlreadyCurrent)
	}
	if calls := stub.Calls(t); len(calls) != 0 {
		t.Errorf("gh ran %d times for the running version, want none", len(calls))
	}
}

func TestUpdateRefusesASourceBuild(t *testing.T) {
	t.Parallel()
	_, allowed := keyPair(t, "release")
	cases := []struct {
		name, repo, allowed, want string
	}{
		{"no repository", "", allowed, "has no release repository"},
		{"no key", repo, "# no key yet\n", "has no release key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			exe := installed(t, "old")
			stub := ghtest.New(t)
			u := updater(stub, c.allowed, exe)
			u.Repo = c.repo
			_, err := u.Update(context.Background(), "v1.0.0")
			refused(t, err, c.want, exe, "old")
			var r *Refusal
			if errors.As(err, &r) && r.Next != sourceBuild {
				t.Errorf("next action %q, want the source build's: %q", r.Next, sourceBuild)
			}
			if calls := stub.Calls(t); len(calls) != 0 {
				t.Errorf("gh ran %d times for a source build, want none", len(calls))
			}
		})
	}
}

// A binary that can't be given a second name is refused with the installed
// binary unchanged, and the refusal says the earlier .prev is gone exactly
// when there was one. Its next action, clearing the lock, lets the update
// through.
func TestRefusalSaysWhatPlaceChanged(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	files := assets(t, key, "v1.0.0", "new")
	const removed = "the earlier prodcaptain.prev is removed"
	for _, hadPrev := range []bool{true, false} {
		t.Run(fmt.Sprintf("earlier prev %v", hadPrev), func(t *testing.T) {
			t.Parallel()
			exe := installed(t, "old")
			if hadPrev {
				if err := os.WriteFile(exe+".prev", []byte("older"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			// A locked file can't be hard-linked; clear the lock before the
			// folder is removed, whatever the test does.
			run(t, "/usr/bin/chflags", "uchg", exe)
			t.Cleanup(func() { _ = exec.Command("/usr/bin/chflags", "nouchg", exe).Run() })
			stub := ghtest.New(t)
			stub.On(t, "release download v1.0.0", ghtest.Reply{Files: files})
			u := updater(stub, allowed, exe)

			_, err := u.Update(context.Background(), "v1.0.0")
			var r *Refusal
			if !errors.As(err, &r) {
				t.Fatalf("got %v, want a refusal", err)
			}
			for _, want := range []string{"can't keep " + exe + " as prodcaptain.prev", "the installed binary is unchanged"} {
				if !strings.Contains(r.Message, want) {
					t.Errorf("refused with %q, want it to say %q", r.Message, want)
				}
			}
			if got := strings.Contains(r.Message, removed); got != hadPrev {
				t.Errorf("refused with %q: saying %q is %v, want %v, as there was an earlier prodcaptain.prev: %v", r.Message, removed, got, hadPrev, hadPrev)
			}
			if !strings.Contains(r.Next, "chflags nouchg "+exe) {
				t.Errorf("next action %q doesn't say how to clear the lock", r.Next)
			}
			if got := readFile(t, exe); got != "old" {
				t.Errorf("the installed binary holds %q after the refusal, want %q", got, "old")
			}
			if _, err := os.Lstat(exe + ".new"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("prodcaptain.new is left after the refusal (%v)", err)
			}

			run(t, "/usr/bin/chflags", "nouchg", exe)
			res, err := u.Update(context.Background(), "v1.0.0")
			updated(t, res, err, "v1.0.0", exe, "new", "old")
		})
	}
}

// A signature check that can't run, or a download that can't be read, is a
// local failure: never reported as a bad signature or a missing file of the
// release, and never with the next action that blames the publisher. Once
// the local problem is gone, the update goes through.
func TestLocalFailureIsNotTheRelease(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	stub := ghtest.New(t)
	stub.On(t, "release download v1.0.0", ghtest.Reply{Files: assets(t, key, "v1.0.0", "new")})
	u := updater(stub, allowed, exe)
	u.Keygen = filepath.Join(t.TempDir(), "no-ssh-keygen")

	_, err := u.Update(context.Background(), "v1.0.0")
	var r *Refusal
	if err == nil || errors.As(err, &r) {
		t.Fatalf("ssh-keygen that can't start gave %v (refusal %v), want a local error, not a refusal", err, r != nil)
	}
	if msg := err.Error(); !strings.Contains(msg, "checking the signature of checksums.txt") || strings.Contains(msg, "not signed") {
		t.Errorf("ssh-keygen that can't start gave %q, want a failure to check the signature, not a bad signature", msg)
	}
	if got := readFile(t, exe); got != "old" {
		t.Errorf("the installed binary holds %q after the failure, want %q", got, "old")
	}
	u.Keygen = ""
	res, err := u.Update(context.Background(), "v1.0.0")
	updated(t, res, err, "v1.0.0", exe, "new", "old")

	// A downloaded name that can't be read as a file, against one the
	// download didn't write.
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ChecksumsName), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = readAsset(dir, "v1.0.0", ChecksumsName)
	if err == nil || errors.As(err, &r) || !strings.Contains(err.Error(), "reading the downloaded checksums.txt") {
		t.Errorf("an unreadable download gave %v, want a local read error, not a refusal", err)
	}
	_, err = readAsset(dir, "v1.0.0", SignatureName)
	if !errors.As(err, &r) || !strings.Contains(r.Message, "has no "+SignatureName) {
		t.Errorf("a missing download gave %v, want the refusal that the release has no %s", err, SignatureName)
	}
}

// The hints follow the platform the updater was given, not the one the tests
// run on: a missing ssh-keygen names the openssh package on linux only, and
// a locked binary mentions chflags on darwin only.
func TestPlatformHintsFollowTheUpdatersPlatform(t *testing.T) {
	t.Parallel()
	for _, goos := range []string{"linux", "darwin"} {
		t.Run("keygen "+goos, func(t *testing.T) {
			t.Parallel()
			u := &Updater{GOOS: goos, GOARCH: "arm64", Keygen: filepath.Join(t.TempDir(), "no-ssh-keygen")}
			err := u.verify(context.Background(), t.TempDir(), []byte("sums"))
			if err == nil {
				t.Fatal("verify with a missing ssh-keygen succeeded")
			}
			if got := strings.Contains(err.Error(), "openssh-client (Ubuntu) or openssh (Fedora)"); got != (goos == "linux") {
				t.Errorf("%s: %q names the openssh package: %v, want %v", goos, err, got, goos == "linux")
			}
		})
		t.Run("lock "+goos, func(t *testing.T) {
			t.Parallel()
			exe := installed(t, "old")
			run(t, "/usr/bin/chflags", "uchg", exe)
			t.Cleanup(func() { _ = exec.Command("/usr/bin/chflags", "nouchg", exe).Run() })
			_, err := place(exe, []byte("new"), goos)
			var r *Refusal
			if !errors.As(err, &r) {
				t.Fatalf("%s: placing over a locked binary gave %v, want a refusal", goos, err)
			}
			if got := strings.Contains(r.Next, "chflags"); got != (goos == "darwin") {
				t.Errorf("%s: next action %q names chflags: %v, want %v", goos, r.Next, got, goos == "darwin")
			}
		})
	}
}

func TestUpdateRefusesABadTagName(t *testing.T) {
	t.Parallel()
	_, allowed := keyPair(t, "release")
	exe := installed(t, "old")
	stub := ghtest.New(t)
	_, err := updater(stub, allowed, exe).Update(context.Background(), "--repo=other/repo")
	refused(t, err, "is not a release tag", exe, "old")
	if calls := stub.Calls(t); len(calls) != 0 {
		t.Errorf("gh ran %d times for a bad tag, want none", len(calls))
	}
}
