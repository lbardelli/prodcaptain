package update

import (
	"context"
	"strings"
	"testing"

	"prodcaptain/internal/ghx/ghtest"
)

// otherLine is a checksums.txt line for an archive of another platform.
func otherLine(t *testing.T, tag, goos, goarch string) string {
	t.Helper()
	return ChecksumLine([]byte(tarballFor(t, goos, goarch, "other")), TarballName(tag, goos, goarch))
}

// A several-line checksums.txt installs only this platform's archive; each
// bad shape refuses, leaves the current binary byte-identical, and nothing
// is placed beside it.
func TestUpdateReadsASeveralLineChecksums(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	other, _ := keyPair(t, "other")
	const tag = "v1.0.0"
	good := assets(t, key, tag, "new")
	own := strings.TrimSuffix(good[ChecksumsName], "\n")
	linux := strings.TrimSuffix(otherLine(t, tag, "linux", "amd64"), "\n")
	arm := strings.TrimSuffix(otherLine(t, tag, "linux", "arm64"), "\n")
	three := own + "\n" + linux + "\n" + arm + "\n"
	withTarball := func(sums string) map[string]string {
		return signed(t, key, sums, map[string]string{archive(tag): good[archive(tag)]})
	}

	// Three lines install the darwin-arm64 archive; one line, as the bridge
	// release ships it, installs too.
	for _, files := range []map[string]string{withTarball(three), good} {
		exe := installed(t, "old")
		stub := ghtest.New(t)
		stub.On(t, "release download "+tag, ghtest.Reply{Files: files})
		res, err := updater(stub, allowed, exe).Update(context.Background(), tag)
		updated(t, res, err, tag, exe, "new", "old")
	}

	// An archive built for linux/amd64, named and signed as darwin-arm64's.
	wrong := tarballFor(t, "linux", "amd64", "new")
	wrongSums := ChecksumLine([]byte(wrong), archive(tag))
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"missing line":   {signed(t, key, linux+"\n"+arm+"\n", map[string]string{archive(tag): good[archive(tag)]}), "has no line for " + archive(tag)},
		"duplicate line": {withTarball(own + "\n" + own + "\n"), "2 lines for " + archive(tag)},
		"malformed line": {withTarball(three + "not a checksum line\n"), "line 4 is not"},
		"short hash":     {withTarball(own + "\n" + strings.Replace(linux, linux[:64], linux[:60], 1) + "\n"), "line 2 is not"},
		"empty":          {withTarball(""), "it is empty"},
		"tampered":       {signed(t, key, three, map[string]string{archive(tag): tarball(t, "evil")}), "doesn't name the bytes"},
		"bad signature":  {signed(t, other, three, map[string]string{archive(tag): good[archive(tag)]}), "is not signed by the release key"},
		"another build":  {signed(t, key, wrongSums, map[string]string{archive(tag): wrong}), "built for linux/amd64"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			exe := installed(t, "old")
			stub := ghtest.New(t)
			stub.On(t, "release download "+tag, ghtest.Reply{Files: c.files})
			_, err := updater(stub, allowed, exe).Update(context.Background(), tag)
			refused(t, err, c.want, exe, "old")
		})
	}
}

// The updater installs its own platform's archive: a linux/amd64 updater
// reads the linux/amd64 line, not the darwin/arm64 one.
func TestUpdateInstallsItsOwnPlatform(t *testing.T) {
	t.Parallel()
	key, allowed := keyPair(t, "release")
	const tag = "v1.0.0"
	lin := tarballFor(t, "linux", "amd64", "linux")
	linName := TarballName(tag, "linux", "amd64")
	sums := ChecksumLine([]byte(lin), linName) + otherLine(t, tag, "darwin", "arm64")
	exe := installed(t, "old")
	stub := ghtest.New(t)
	stub.On(t, "release download "+tag, ghtest.Reply{Files: signed(t, key, sums, map[string]string{linName: lin})})
	u := updater(stub, allowed, exe)
	u.GOOS, u.GOARCH = "linux", "amd64"
	if _, err := u.Update(context.Background(), tag); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, exe); got != fixture(t, "linux", "amd64")+"linux" {
		t.Error("the installed binary is not the linux/amd64 archive's")
	}
}
