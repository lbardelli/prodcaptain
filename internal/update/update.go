// Package update is prodcaptain update [<tag>] (ADR-010; architecture, Update
// and extension install): it downloads a release with gh, verifies
// checksums.txt with /usr/bin/ssh-keygen against the allowed_signers embedded
// in the binary, checks the tarball's sha256, and puts the new binary in place
// by rename. It never writes into the running binary: a process whose signed
// binary is rewritten under it can be killed by macOS, and running drivers
// keep the old file.
package update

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
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"prodcaptain/internal/ghx"
)

// The names a release is made of, shared with tools/release, which builds it.
const (
	// Signer is the release key's principal in allowed_signers, and the
	// namespace checksums.txt is signed in.
	Signer = "prodcaptain-release"
	// BinaryName is the binary, alone in the tarball.
	BinaryName    = "prodcaptain"
	ChecksumsName = "checksums.txt"
	SignatureName = ChecksumsName + ".sig"
	// SSHKeygen is the ssh-keygen that verifies: the system's own at a fixed
	// path, never one found on PATH.
	SSHKeygen = "/usr/bin/ssh-keygen"
)

// TagPattern is a release tag, vX.Y.Z, or a pre-release's: a beta,
// vX.Y.Z-beta.N, or a test, vX.Y.Z-test.N.
var TagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(?:beta|test)\.[1-9][0-9]*)?$`)

// TarballName is the release's archive, which holds the binary.
func TarballName(tag, goos, goarch string) string {
	return "prodcaptain-" + tag + "-" + goos + "-" + goarch + ".tar.gz"
}

// ChecksumLine is checksums.txt for a tarball: its sha256 and its name, the
// one line a release signs.
func ChecksumLine(data []byte, name string) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "  " + name + "\n"
}

// Rejected tells whether err is ssh-keygen's: it ran and exited non-zero,
// as it does for a signature that doesn't verify. Any other error, such as
// one starting it, is a local failure, never a verdict on the signature.
func Rejected(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() > 0
}

// HasKey tells whether an allowed_signers file has a line that isn't blank or
// a comment.
func HasKey(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		if s := strings.TrimSpace(line); s != "" && !strings.HasPrefix(s, "#") {
			return true
		}
	}
	return false
}

// What Update did.
const (
	Updated        = "updated"
	AlreadyCurrent = "already_current"
)

// maxBinary is the most of a tarball's binary Update reads.
const maxBinary = 1 << 30

// Refusal is an update that stopped with the installed binary unchanged. Its
// message says what else it changed, if anything: one that fails while putting
// the binary in place may have removed or replaced the earlier .prev. Next is
// what the operator does about it.
type Refusal struct {
	Message string
	Next    string
}

func (r *Refusal) Error() string { return r.Message }

func refuse(next, format string, a ...any) error {
	return &Refusal{Message: fmt.Sprintf(format, a...), Next: next}
}

// Result is what Update did.
type Result struct {
	Tag    string `json:"tag"`
	Status string `json:"status"`
	Path   string `json:"path"`               // the binary, now the release's
	Prev   string `json:"previous,omitempty"` // the binary it replaced, kept for a rollback
}

// Updater updates one installed binary from one repository's releases.
type Updater struct {
	// Repo is the release repository, owner/name: empty in a source build.
	Repo string
	// Version is the running binary's version.
	Version string
	// AllowedSigners holds the release key's public half: the only key a
	// release verifies against.
	AllowedSigners []byte
	// Executable is the binary to replace; empty is this process's own, with
	// links followed.
	Executable string
	GH         *ghx.Client
	// Keygen is the ssh-keygen that verifies; empty is SSHKeygen.
	Keygen string
	// GOOS and GOARCH are the platform whose archive installs; empty is
	// this binary's own.
	GOOS, GOARCH string
}

func (u *Updater) platform() (goos, goarch string) {
	goos, goarch = u.GOOS, u.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return goos, goarch
}

// sourceBuild is what an operator with no release build does instead.
const sourceBuild = "pull the checkout and run go build -o ~/.local/bin/prodcaptain ./cmd/prodcaptain again, as docs/user-guide.md says under Building and installing from source"

// Update installs tag, or with no tag the newest release that is not a
// pre-release. It refuses, with nothing changed, unless checksums.txt is
// signed by the embedded key and names the tarball's exact bytes.
func (u *Updater) Update(ctx context.Context, tag string) (Result, error) {
	if u.Repo == "" {
		return Result{}, refuse(sourceBuild, "this prodcaptain is a source build: it has no release repository to update from")
	}
	if !HasKey(u.AllowedSigners) {
		return Result{}, refuse(sourceBuild, "this prodcaptain has no release key to verify a release with")
	}
	exe, err := u.executable()
	if err != nil {
		return Result{}, err
	}
	if tag == "" {
		if tag, err = u.latest(ctx); err != nil {
			return Result{}, err
		}
	} else if !TagPattern.MatchString(tag) {
		return Result{}, refuse("name a release vX.Y.Z, a beta vX.Y.Z-beta.N or a test release vX.Y.Z-test.N, or leave the tag out for the latest release",
			"%q is not a release tag", tag)
	}
	if tag == u.Version {
		return Result{Tag: tag, Status: AlreadyCurrent, Path: exe}, nil
	}
	bin, err := u.download(ctx, tag)
	if err != nil {
		return Result{}, err
	}
	goos, _ := u.platform()
	prev, err := place(exe, bin, goos)
	if err != nil {
		return Result{}, err
	}
	return Result{Tag: tag, Status: Updated, Path: exe, Prev: prev}, nil
}

func (u *Updater) executable() (string, error) {
	exe := u.Executable
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", fmt.Errorf("finding the running binary: %w", err)
		}
	}
	// Replace the file itself, never a link to it.
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("finding the running binary: %w", err)
	}
	return real, nil
}

func (u *Updater) gh() *ghx.Client {
	if u.GH == nil {
		return &ghx.Client{}
	}
	return u.GH
}

// latest is the highest release tag that is neither a draft nor a
// pre-release: a beta or a test release installs only when named.
func (u *Updater) latest(ctx context.Context) (string, error) {
	out, err := u.gh().Read(ctx, "release", "list", "--repo", u.Repo, "--limit", "100", "--json", "tagName,isDraft,isPrerelease")
	if err != nil {
		return "", refuse("check that gh is signed in to an account that can read "+u.Repo+" (gh auth status), then run prodcaptain update again",
			"can't list the releases of %s: %v", u.Repo, err)
	}
	var releases []struct {
		TagName      string `json:"tagName"`
		IsDraft      bool   `json:"isDraft"`
		IsPrerelease bool   `json:"isPrerelease"`
	}
	if err := json.Unmarshal(out, &releases); err != nil {
		return "", fmt.Errorf("gh release list gave no list: %w", err)
	}
	best, bestKey := "", [3]int{}
	for _, r := range releases {
		m := TagPattern.FindStringSubmatch(r.TagName)
		if r.IsDraft || r.IsPrerelease || m == nil || m[4] != "" {
			continue
		}
		var key [3]int
		for i := range key {
			key[i], _ = strconv.Atoi(m[i+1])
		}
		if best == "" || later(key, bestKey) {
			best, bestKey = r.TagName, key
		}
	}
	if best == "" {
		return "", refuse("name the release to install: prodcaptain update <tag>",
			"%s has no release that is not a pre-release", u.Repo)
	}
	return best, nil
}

func later(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// download fetches tag's tarball, checksums.txt and its signature, verifies
// them, and returns the binary the tarball holds.
func (u *Updater) download(ctx context.Context, tag string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "prodcaptain-update-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	goos, goarch := u.platform()
	tarball := TarballName(tag, goos, goarch)
	if _, err := u.gh().Read(ctx, "release", "download", tag, "--repo", u.Repo, "--dir", dir,
		"--pattern", tarball, "--pattern", ChecksumsName, "--pattern", SignatureName); err != nil {
		return nil, refuse(fmt.Sprintf("check that %s has a release %s (gh release view %s --repo %s), then run prodcaptain update again", u.Repo, tag, tag, u.Repo),
			"can't download the release %s of %s: %v", tag, u.Repo, err)
	}
	read := func(name string) ([]byte, error) { return readAsset(dir, tag, name) }
	sums, err := read(ChecksumsName)
	if err != nil {
		return nil, err
	}
	if _, err := read(SignatureName); err != nil {
		return nil, err
	}
	data, err := read(tarball)
	if err != nil {
		return nil, err
	}
	tampered := fmt.Sprintf("install nothing from the release %s: tell whoever publishes the releases, then run prodcaptain update again once it is published again", tag)
	if err := u.verify(ctx, dir, sums); err != nil {
		if !Rejected(err) {
			return nil, fmt.Errorf("checking the signature of %s of the release %s: %w", ChecksumsName, tag, err)
		}
		return nil, refuse(tampered, "%s of the release %s is not signed by the release key: %v", ChecksumsName, tag, err)
	}
	want, err := checksumFor(sums, tarball)
	if err != nil {
		return nil, refuse(tampered, "%s of the release %s: %v", ChecksumsName, tag, err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		return nil, refuse(tampered, "%s of the release %s doesn't name the bytes of %s: the download is not what the release signed", ChecksumsName, tag, tarball)
	}
	bin, err := binaryOf(data)
	if err != nil {
		return nil, refuse(tampered, "%s of the release %s: %v", tarball, tag, err)
	}
	if err := checkBuild(bin, goos, goarch); err != nil {
		return nil, refuse(tampered, "%s of the release %s: %v", tarball, tag, err)
	}
	return bin, nil
}

var checksumLineRe = regexp.MustCompile(`^([0-9a-f]{64})  ([^\s/]+)$`)

// checksumFor is the sha256 checksums.txt gives for name: its lines are
// "<64 hex>  <name>", a malformed line refuses, and exactly one names name.
func checksumFor(sums []byte, name string) (string, error) {
	text := strings.TrimSuffix(string(sums), "\n")
	if text == "" {
		return "", fmt.Errorf("it is empty")
	}
	found, n := "", 0
	for i, line := range strings.Split(text, "\n") {
		m := checksumLineRe.FindStringSubmatch(line)
		if m == nil {
			return "", fmt.Errorf("line %d is not \"<sha256>  <name>\"", i+1)
		}
		if m[2] == name {
			found = m[1]
			n++
		}
	}
	switch n {
	case 0:
		return "", fmt.Errorf("it has no line for %s", name)
	case 1:
		return found, nil
	}
	return "", fmt.Errorf("it has %d lines for %s, want one", n, name)
}

// checkBuild refuses a binary that was not built for goos and goarch with
// CGO_ENABLED=0, as its build info says.
func checkBuild(bin []byte, goos, goarch string) error {
	info, err := buildinfo.Read(bytes.NewReader(bin))
	if err != nil {
		return fmt.Errorf("its binary has no Go build info: %v", err)
	}
	got := map[string]string{}
	for _, s := range info.Settings {
		got[s.Key] = s.Value
	}
	if got["GOOS"] != goos || got["GOARCH"] != goarch || got["CGO_ENABLED"] != "0" {
		return fmt.Errorf("its binary is built for %s/%s with CGO_ENABLED=%s, not %s/%s with CGO_ENABLED=0",
			got["GOOS"], got["GOARCH"], got["CGO_ENABLED"], goos, goarch)
	}
	return nil
}

// readAsset is a downloaded file of the release. Only a file the download
// didn't write is the release's fault; any other read error is local.
func readAsset(dir, tag, name string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, refuse(fmt.Sprintf("the release %s is incomplete: tell whoever publishes the releases, or name another release", tag),
			"the release %s has no %s", tag, name)
	case err != nil:
		return nil, fmt.Errorf("reading the downloaded %s of the release %s: %w", name, tag, err)
	}
	return data, nil
}

// verify checks the signature in dir of sums, the bytes it reads, against the
// embedded allowed_signers. Only an error for which Rejected is true says
// the signature doesn't verify; any other is a local failure.
func (u *Updater) verify(ctx context.Context, dir string, sums []byte) error {
	allowed := filepath.Join(dir, "allowed_signers")
	if err := os.WriteFile(allowed, u.AllowedSigners, 0o600); err != nil {
		return err
	}
	keygen := u.Keygen
	if keygen == "" {
		keygen = SSHKeygen
	}
	cmd := exec.CommandContext(ctx, keygen, "-Y", "verify", "-f", allowed, // #nosec G204 -- ssh-keygen, with fixed arguments.
		"-I", Signer, "-n", Signer, "-s", filepath.Join(dir, SignatureName))
	cmd.Stdin = bytes.NewReader(sums)
	if out, err := cmd.CombinedOutput(); err != nil {
		if msg := strings.Join(strings.Fields(string(out)), " "); msg != "" && Rejected(err) {
			return fmt.Errorf("%s: %w", msg, err)
		}
		if goos, _ := u.platform(); goos == "linux" && errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: install openssh-client (Ubuntu) or openssh (Fedora), then run prodcaptain update again", err)
		}
		return err
	}
	return nil
}

// binaryOf is the binary a release tarball holds, alone, as prodcaptain.
func binaryOf(data []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("not a gzipped tar: %w", err)
	}
	tr := tar.NewReader(zr)
	var bin []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Name != BinaryName || hdr.Typeflag != tar.TypeReg || bin != nil {
			return nil, fmt.Errorf("it holds %s: it must hold the binary %s alone", hdr.Name, BinaryName)
		}
		if bin, err = io.ReadAll(io.LimitReader(tr, maxBinary)); err != nil {
			return nil, err
		}
	}
	if len(bin) == 0 {
		return nil, fmt.Errorf("it holds no binary")
	}
	return bin, nil
}

// place writes bin as exe's .new, keeps exe as its .prev, and renames .new
// over exe. The running binary's file is never written: .prev is a second
// name for it, and the rename only points exe's name at the new file. A
// .new or .prev left by an earlier update is replaced. Every refusal leaves
// exe as it was, and says when the earlier .prev is gone or replaced.
func place(exe string, bin []byte, goos string) (prev string, err error) {
	next := exe + ".new"
	prev = exe + ".prev"
	again := "then run prodcaptain update again"
	noWrite := func(err error) error {
		return refuse(fmt.Sprintf("let your user write to %s, or install prodcaptain in a folder you own such as ~/.local/bin, %s", filepath.Dir(exe), again),
			"can't put the new binary beside %s: %v; the installed binary is unchanged", exe, err)
	}
	if err := os.Remove(next); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", noWrite(err)
	}
	// O_EXCL: a link planted at .new is never followed.
	f, err := os.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755) // #nosec G302 -- an executable.
	if err != nil {
		return "", noWrite(err)
	}
	_, err = f.Write(bin)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(next)
		return "", noWrite(err)
	}
	err = os.Remove(prev)
	hadPrev := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = os.Remove(next)
		return "", noWrite(err)
	}
	// What a failure from here on did to the earlier .prev.
	removed := ""
	if hadPrev {
		removed = fmt.Sprintf("; the earlier %s is removed", filepath.Base(prev))
	}
	if err := os.Link(exe, prev); err != nil {
		_ = os.Remove(next)
		lock := ""
		if goos == "darwin" {
			lock = fmt.Sprintf("clear a lock on it (chflags nouchg %s), or ", exe)
		}
		return "", refuse(fmt.Sprintf("let prodcaptain make a second name for %s beside it: %sinstall prodcaptain on a volume that allows hard links, such as ~/.local/bin; %s", exe, lock, again),
			"can't keep %s as %s, a hard link to it: %v; the installed binary is unchanged%s", exe, filepath.Base(prev), err, removed)
	}
	if err := os.Rename(next, exe); err != nil {
		_ = os.Remove(next)
		replaced := ""
		if hadPrev {
			replaced = ", in place of the earlier one"
		}
		lock := ""
		if goos == "darwin" {
			lock = " (chflags nouchg on it and its folder clears a lock)"
		}
		return "", refuse(fmt.Sprintf("let your user replace %s%s, %s", exe, lock, again),
			"can't rename the new binary over %s: %v; the installed binary is unchanged, and %s now holds it too%s", exe, err, filepath.Base(prev), replaced)
	}
	return prev, nil
}
