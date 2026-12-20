package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/ghx/ghtest"
)

// machine is a user's home with ProdCaptain's folder in it, a PATH folder and an
// environment of the test's own.
type machine struct {
	root, userHome, home, pathDir string
	env                           map[string]string
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{root: root, userHome: filepath.Join(root, "user"), pathDir: filepath.Join(root, "user", ".local", "bin")}
	m.home = filepath.Join(m.userHome, ".prodcaptain")
	for _, d := range []string{m.pathDir, filepath.Join(m.userHome, ".claude"), filepath.Join(m.userHome, ".codex")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m.env = map[string]string{"HOME": m.userHome, "PATH": m.pathDir + ":/usr/bin:/bin"}
	return m
}

func (m *machine) getenv(k string) string { return m.env[k] }

// snapshot lists every path under the user's home but ProdCaptain's tmp/
// folder, which only ever holds the install lock once a run ends.
func (m *machine) snapshot(t *testing.T) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(m.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(m.root, path)
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// untouched checks that a refused install left the machine as before: the
// paths before, plus at most tmp/ and its lock, with no temp folder left.
func (m *machine) untouched(t *testing.T, before []string) {
	t.Helper()
	tmp, _ := filepath.Rel(m.root, tmpDir(m.home))
	allowed := append(slices.Clone(before), filepath.Dir(tmp), tmp, filepath.Join(tmp, lockName))
	for _, p := range m.snapshot(t) {
		if !slices.Contains(allowed, p) {
			t.Errorf("the refused install left %s", p)
		}
	}
}

func sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// fakeClaude is a Claude Code binary: a script that reports version, and
// leaves a mark in the HOME it runs with.
func fakeClaude(version string) []byte {
	return []byte("#!/bin/sh\ntouch \"$HOME/probe-ran\"\necho '" + version + " (Claude Code)'\n")
}

// bucket is Claude Code's release bucket, serving manifest and binary for
// version 2.1.332.
type bucket struct {
	manifest []byte
	binary   []byte
	// chunked sends the binary without a Content-Length.
	chunked bool
	// redirect, when set, sends every request there.
	redirect string
}

func (b *bucket) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.redirect != "" {
			http.Redirect(w, r, b.redirect+r.URL.Path, http.StatusFound)
			return
		}
		switch r.URL.Path {
		case "/2.1.332/manifest.json":
			_, _ = w.Write(b.manifest)
		case "/2.1.332/darwin-arm64/claude":
			if b.chunked {
				w.(http.Flusher).Flush()
			}
			_, _ = w.Write(b.binary)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func manifest(checksum string, size int) []byte {
	data, _ := json.Marshal(map[string]any{"version": "2.1.332", "platforms": map[string]any{
		"darwin-arm64": map[string]any{"binary": "claude", "checksum": checksum, "size": size},
	}})
	return data
}

func claudePin(binary []byte) agentcli.Pin {
	return agentcli.Pin{Provider: "claude", Version: "2.1.332", Artifact: "darwin-arm64/claude", SHA256: sum(binary), SizeCap: int64(len(binary))}
}

func (m *machine) claudeInstaller(srv *httptest.Server, pin agentcli.Pin) *Installer {
	return &Installer{Home: m.home, Getenv: m.getenv, Pins: map[string]agentcli.Pin{"claude": pin}, ClaudeBase: srv.URL, HTTP: srv.Client()}
}

func TestClaudeInstallsThePinnedBinary(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	binary := fakeClaude("2.1.332")
	b := &bucket{manifest: manifest(sum(binary), len(binary)), binary: binary}
	in := m.claudeInstaller(b.serve(t), claudePin(binary))

	r := in.Install(context.Background(), "claude")
	want := filepath.Join(m.home, "cli", "claude", "2.1.332", "claude")
	if r.Status != Installed || r.Path != want {
		t.Fatalf("Install = %+v, want installed at %s", r, want)
	}
	data, err := os.ReadFile(want)
	if err != nil || !bytes.Equal(data, binary) {
		t.Fatalf("the installed binary is %q (%v), want the pinned bytes", data, err)
	}
	var rec Record
	data, err = os.ReadFile(filepath.Join(filepath.Dir(want), agentcli.InstallFile))
	if err != nil || json.Unmarshal(data, &rec) != nil {
		t.Fatalf("install.json: %v\n%s", err, data)
	}
	if rec.Provider != "claude" || rec.Version != "2.1.332" || rec.SHA256 != sum(binary) || !strings.HasSuffix(rec.SourceURL, "/2.1.332/darwin-arm64/claude") || rec.InstalledAt.IsZero() {
		t.Errorf("install.json = %+v", rec)
	}
	// The version probe ran with a throwaway HOME: the user's home and
	// sign-in folders are as they were.
	if _, err := os.Stat(filepath.Join(m.userHome, "probe-ran")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the version probe ran in the user's HOME: %v", err)
	}
	entries, _ := os.ReadDir(tmpDir(m.home))
	if len(entries) != 1 || entries[0].Name() != lockName {
		t.Errorf("tmp/ holds %v, want only the lock", entries)
	}

	// Run again: nothing to do.
	if r := in.Install(context.Background(), "claude"); r.Status != AlreadyInstalled || r.Path != want {
		t.Errorf("a second Install = %+v, want already installed", r)
	}
}

func TestClaudeInstallRefusals(t *testing.T) {
	t.Parallel()
	binary := fakeClaude("2.1.332")
	pin := claudePin(binary)
	tampered := fakeClaude("2.1.333") // the same size, other bytes

	for _, tc := range []struct {
		name   string
		bucket func(other string) *bucket
		pin    agentcli.Pin
		reason string
	}{
		{"a tampered binary", func(string) *bucket {
			return &bucket{manifest: manifest(sum(binary), len(binary)), binary: tampered}
		}, pin, "not the pinned"},
		{"a vendor checksum mismatch", func(string) *bucket {
			return &bucket{manifest: manifest(sum(tampered), len(binary)), binary: binary}
		}, pin, "vendor checksum"},
		{"a body over the manifest's size", func(string) *bucket {
			return &bucket{manifest: manifest(sum(binary), len(binary)), binary: append(slices.Clone(binary), "#"...), chunked: true}
		}, pin, "over the cap"},
		{"a body over its Content-Length cap", func(string) *bucket {
			return &bucket{manifest: manifest(sum(binary), len(binary)), binary: append(slices.Clone(binary), "#"...)}
		}, pin, "over the cap"},
		{"a manifest size over the pinned cap", func(string) *bucket {
			return &bucket{manifest: manifest(sum(binary), len(binary)+1), binary: binary}
		}, pin, "over the pinned cap"},
		{"a manifest over 1 MiB", func(string) *bucket {
			return &bucket{manifest: bytes.Repeat([]byte(" "), manifestCap+1), binary: binary}
		}, pin, "over the cap"},
		{"a redirect to another host", func(other string) *bucket {
			return &bucket{redirect: other}
		}, pin, "refused a redirect"},
		{"a pinned binary that reports another version", func(string) *bucket {
			return &bucket{manifest: manifest(sum(tampered), len(tampered)), binary: tampered}
		}, claudePin(tampered), "not the pinned 2.1.332"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			// The other host serves the real thing: following the redirect
			// would install it.
			other := (&bucket{manifest: manifest(sum(binary), len(binary)), binary: binary}).serve(t)
			srv := tc.bucket(other.URL).serve(t)
			before := m.snapshot(t)
			r := m.claudeInstaller(srv, tc.pin).Install(context.Background(), "claude")
			if r.Status != Refused || !strings.Contains(r.Reason, tc.reason) {
				t.Fatalf("Install = %+v, want refused with %q", r, tc.reason)
			}
			m.untouched(t, before)
		})
	}

	t.Run("a release bucket that is not https", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		in := &Installer{Home: m.home, Getenv: m.getenv, Pins: map[string]agentcli.Pin{"claude": pin}, ClaudeBase: "http://downloads.example.invalid"}
		if r := in.Install(context.Background(), "claude"); r.Status != Refused || !strings.Contains(r.Reason, "not an https URL") {
			t.Fatalf("Install = %+v, want refused", r)
		}
	})
}

// entry is one archive entry: a file with body, a folder, or a link.
type entry struct {
	name, body, link string
	kind             byte
	mode             int64
}

func tarball(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: e.mode, Linkname: e.link, Size: int64(len(e.body))}
		if hdr.Mode == 0 {
			hdr.Mode = 0o644
		}
		if e.kind != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.kind == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// codexPackage is a Codex package's entries, with a codex that reports
// version, and more entries after them.
func codexPackage(version string, more ...entry) []entry {
	return append([]entry{
		{name: "bin/", kind: tar.TypeDir, mode: 0o755},
		{name: "bin/codex", kind: tar.TypeReg, mode: 0o755, body: "#!/bin/sh\ntouch \"$HOME/probe-ran\"\necho 'codex-cli " + version + "'\n"},
		{name: "codex-path/rg", kind: tar.TypeReg, mode: 0o755, body: "rg"},
		{name: "codex-package.json", kind: tar.TypeReg, body: `{"version":"` + version + `"}`},
	}, more...)
}

const codexArtifact = "codex-package-aarch64-apple-darwin.tar.gz"

func codexPin(archive []byte) agentcli.Pin {
	return agentcli.Pin{Provider: "codex", Version: "0.177.4", Artifact: codexArtifact, SHA256: sum(archive), SizeCap: int64(len(archive))}
}

// codexInstaller installs pin with a gh stub whose release download gives
// archive and a checksums file that lists vendorSum for it.
func (m *machine) codexInstaller(t *testing.T, pin agentcli.Pin, archive []byte, vendorSum string) (*Installer, *ghtest.Stub) {
	t.Helper()
	stub := ghtest.New(t)
	stub.On(t, "release download", ghtest.Reply{Files: map[string]string{
		codexArtifact: string(archive),
		CodexSums:     "0000  codex-app-server-package-aarch64-apple-darwin.tar.gz\n" + vendorSum + "  " + codexArtifact + "\n",
	}})
	return &Installer{Home: m.home, Getenv: m.getenv, Pins: map[string]agentcli.Pin{"codex": pin}, GH: &ghx.Client{Path: stub.Path}}, stub
}

func TestCodexInstallsThePinnedPackage(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	archive := tarball(t, codexPackage("0.177.4", entry{name: "codex-resources/voice/lib.dylib", kind: tar.TypeReg, body: "lib"},
		entry{name: "codex-resources/current", kind: tar.TypeSymlink, link: "voice"}))
	in, stub := m.codexInstaller(t, codexPin(archive), archive, sum(archive))

	r := in.Install(context.Background(), "codex")
	dir := filepath.Join(m.home, "cli", "codex", "0.177.4")
	if r.Status != Installed || r.Path != filepath.Join(dir, "bin", "codex") {
		t.Fatalf("Install = %+v, want installed", r)
	}
	for _, name := range []string{"bin/codex", "codex-path/rg", "codex-package.json", "codex-resources/voice/lib.dylib", agentcli.InstallFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("the copy lacks %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "download")); err == nil {
		t.Error("the downloads were installed with the copy")
	}
	calls := stub.Calls(t)
	if len(calls) != 1 {
		t.Fatalf("gh ran %d times, want once", len(calls))
	}
	args := strings.Join(calls[0].Args, " ")
	if !strings.HasPrefix(args, "release download rust-v0.177.4 --repo openai/codex --pattern "+codexArtifact+" --pattern "+CodexSums+" --dir ") {
		t.Errorf("gh %s", args)
	}
	if _, err := os.Stat(filepath.Join(m.userHome, "probe-ran")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the version probe ran in the user's HOME: %v", err)
	}
	if r := in.Install(context.Background(), "codex"); r.Status != AlreadyInstalled {
		t.Errorf("a second Install = %+v, want already installed", r)
	}
}

func TestCodexInstallRefusals(t *testing.T) {
	t.Parallel()
	good := tarball(t, codexPackage("0.177.4"))
	for _, tc := range []struct {
		name    string
		archive []byte
		pin     func(archive []byte) agentcli.Pin
		vendor  func(archive []byte) string
		reason  string
	}{
		{"a tampered archive", good, func([]byte) agentcli.Pin {
			p := codexPin(good)
			p.SHA256 = sum([]byte("other"))
			return p
		}, func([]byte) string { return sum([]byte("other")) }, "not the pinned"},
		{"a vendor checksum mismatch", good, codexPin, func([]byte) string { return sum([]byte("other")) }, "vendor checksum"},
		{"an archive over the size cap", good, func(a []byte) agentcli.Pin {
			p := codexPin(a)
			p.SizeCap--
			return p
		}, sum, "over the cap"},
		{"an absolute path", tarball(t, codexPackage("0.177.4", entry{name: "/tmp/evil", kind: tar.TypeReg, body: "x"})), codexPin, sum, "absolute path"},
		{"a path that leaves the folder", tarball(t, codexPackage("0.177.4", entry{name: "bin/../../evil", kind: tar.TypeReg, body: "x"})), codexPin, sum, "leaves the folder"},
		{"a symlink out of the folder", tarball(t, codexPackage("0.177.4", entry{name: "bin/evil", kind: tar.TypeSymlink, link: "../../evil"})), codexPin, sum, "points outside"},
		{"an absolute symlink", tarball(t, codexPackage("0.177.4", entry{name: "bin/evil", kind: tar.TypeSymlink, link: "/etc"})), codexPin, sum, "absolute path"},
		{"a hard link out of the folder", tarball(t, codexPackage("0.177.4", entry{name: "evil", kind: tar.TypeLink, link: "../evil"})), codexPin, sum, "points outside"},
		{"a write through a link", tarball(t, codexPackage("0.177.4",
			entry{name: "up", kind: tar.TypeSymlink, link: "bin"}, entry{name: "up/evil", kind: tar.TypeReg, body: "x"})), codexPin, sum, "through the link"},
		{"a device", tarball(t, codexPackage("0.177.4", entry{name: "dev", kind: tar.TypeFifo})), codexPin, sum, "not a file, folder or link"},
		{"a missing rg", tarball(t, codexPackage("0.177.4")[:2]), codexPin, sum, "no file codex-path/rg"},
		{"a codex that reports another version", tarball(t, codexPackage("0.177.5")), codexPin, sum, "not the pinned 0.177.4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			in, _ := m.codexInstaller(t, tc.pin(tc.archive), tc.archive, tc.vendor(tc.archive))
			before := m.snapshot(t)
			r := in.Install(context.Background(), "codex")
			if r.Status != Refused || !strings.Contains(r.Reason, tc.reason) {
				t.Fatalf("Install = %+v, want refused with %q", r, tc.reason)
			}
			m.untouched(t, before)
		})
	}

	t.Run("a failed download", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		stub := ghtest.New(t)
		stub.On(t, "release download", ghtest.Reply{Stderr: "release not found", Code: 1})
		in := &Installer{Home: m.home, Getenv: m.getenv, Pins: map[string]agentcli.Pin{"codex": codexPin(good)}, GH: &ghx.Client{Path: stub.Path}}
		before := m.snapshot(t)
		if r := in.Install(context.Background(), "codex"); r.Status != Refused || !strings.Contains(r.Reason, "release not found") {
			t.Fatalf("Install = %+v, want refused", r)
		}
		m.untouched(t, before)
	})
}

func TestPathGuardRefusesSignInAndPathFolders(t *testing.T) {
	t.Parallel()
	binary := fakeClaude("2.1.332")
	for _, tc := range []struct {
		name   string
		setup  func(m *machine)
		reason string
	}{
		{"ProdCaptain's folder in Claude's sign-in folder", func(m *machine) {
			m.home = filepath.Join(m.userHome, ".claude", "prodcaptain")
		}, "Claude Code's sign-in folder"},
		{"ProdCaptain's folder in the folder CLAUDE_CONFIG_DIR names", func(m *machine) {
			m.env["CLAUDE_CONFIG_DIR"] = filepath.Join(m.root, "claude-config")
			m.home = filepath.Join(m.root, "claude-config", "prodcaptain")
		}, "CLAUDE_CONFIG_DIR"},
		{"ProdCaptain's folder in the folder CODEX_HOME names", func(m *machine) {
			m.env["CODEX_HOME"] = filepath.Join(m.root, "codex-home")
			m.home = filepath.Join(m.root, "codex-home", "prodcaptain")
		}, "CODEX_HOME"},
		{"ProdCaptain's folder through a link into Codex's sign-in folder", func(m *machine) {
			if err := os.Symlink(filepath.Join(m.userHome, ".codex"), filepath.Join(m.root, "link")); err != nil {
				panic(err)
			}
			m.home = filepath.Join(m.root, "link", "prodcaptain")
		}, "Codex's sign-in folder"},
		{"ProdCaptain's folder in a PATH folder", func(m *machine) {
			m.home = filepath.Join(m.pathDir, "prodcaptain")
		}, "a PATH folder"},
		{"the version folder on PATH", func(m *machine) {
			m.env["PATH"] = filepath.Join(m.home, "cli", "claude", "2.1.332") + ":" + m.env["PATH"]
		}, "a PATH folder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			tc.setup(m)
			srv := (&bucket{manifest: manifest(sum(binary), len(binary)), binary: binary}).serve(t)
			before := m.snapshot(t)
			r := m.claudeInstaller(srv, claudePin(binary)).Install(context.Background(), "claude")
			if r.Status != Refused || !strings.Contains(r.Reason, tc.reason) {
				t.Fatalf("Install = %+v, want refused with %q", r, tc.reason)
			}
			// Nothing at all was written: not even tmp/ or its lock where
			// the guard refused them.
			for _, p := range m.snapshot(t) {
				if !slices.Contains(before, p) {
					t.Errorf("the refused install wrote %s", p)
				}
			}
			if _, err := os.Stat(filepath.Join(m.home, "cli")); err == nil {
				t.Errorf("the refused install made %s", filepath.Join(m.home, "cli"))
			}
		})
	}
}

func TestInstallReplacesABrokenCopyAndCleansCrashedTempFolders(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	binary := fakeClaude("2.1.332")
	in := m.claudeInstaller((&bucket{manifest: manifest(sum(binary), len(binary)), binary: binary}).serve(t), claudePin(binary))
	dir := filepath.Join(m.home, "cli", "claude", "2.1.332")
	crashed := filepath.Join(tmpDir(m.home), "install-claude-2.1.332-0123")
	for _, d := range []string{dir, crashed} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A copy with no install.json failed its install.
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := in.Install(context.Background(), "claude"); r.Status != Installed {
		t.Fatalf("Install = %+v, want installed", r)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "claude")); !bytes.Equal(data, binary) {
		t.Errorf("the broken copy was not replaced: %q", data)
	}
	if _, err := os.Stat(crashed); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the crashed install's temp folder is still there: %v", err)
	}
}

func TestPruneKeepsPinnedAndUnfinishedRunsVersions(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	in := &Installer{Home: m.home, Getenv: m.getenv, Pins: map[string]agentcli.Pin{"claude": {Provider: "claude", Version: "2.1.332"}}}
	dirs := map[string]string{}
	for _, v := range []string{"2.1.332", "2.1.300", "2.1.200"} {
		dirs[v] = agentcli.VersionDir(m.home, "claude", v)
		if err := os.MkdirAll(dirs[v], 0o755); err != nil {
			t.Fatal(err)
		}
	}
	codexOld := agentcli.VersionDir(m.home, "codex", "0.100.0")
	if err := os.MkdirAll(codexOld, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := map[string]bool{VersionFolder(m.home, filepath.Join(dirs["2.1.300"], "claude")): true}
	removed, err := in.Prune(keep)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{dirs["2.1.200"], codexOld}; !slices.Equal(removed, want) {
		t.Errorf("Prune removed %v, want %v", removed, want)
	}
	for _, v := range []string{"2.1.332", "2.1.300"} {
		if _, err := os.Stat(dirs[v]); err != nil {
			t.Errorf("Prune removed %s: %v", dirs[v], err)
		}
	}
}
