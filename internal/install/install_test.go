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
	// Sentinels in the sign-in and PATH folders, whose content and mode a
	// refused install must leave as they are.
	for path, mode := range map[string]os.FileMode{
		filepath.Join(m.userHome, ".claude", "settings.json"): 0o600,
		filepath.Join(m.userHome, ".codex", "config.toml"):    0o600,
		filepath.Join(m.pathDir, "tool"):                      0o755,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("sentinel "+filepath.Base(path)+"\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	m.env = map[string]string{"HOME": m.userHome, "PATH": m.pathDir + ":/usr/bin:/bin"}
	return m
}

func (m *machine) getenv(k string) string { return m.env[k] }

// state is every path under the test's root: its type and permissions, and
// a file's sha256 or a link's target.
type state map[string]string

// snapshot is the machine's state now.
func (m *machine) snapshot(t *testing.T) state {
	t.Helper()
	s := state{}
	err := filepath.WalkDir(m.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(m.root, path)
		info, err := d.Info()
		if err != nil {
			return err
		}
		desc := info.Mode().String()
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			desc += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			desc += " " + sum(data)
		}
		s[rel] = desc
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// changes lists how after differs from before: each path added (unless it
// is one of mayAdd), removed, or changed in type, permissions or content.
func changes(before, after state, mayAdd ...string) []string {
	var out []string
	for p, desc := range after {
		was, ok := before[p]
		switch {
		case !ok && !slices.Contains(mayAdd, p):
			out = append(out, "added "+p)
		case ok && was != desc:
			out = append(out, "changed "+p+": "+was+" to "+desc)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			out = append(out, "removed "+p)
		}
	}
	slices.Sort(out)
	return out
}

// untouched checks that a refused install left the machine as before: every
// path as it was, and nothing added but tmp/ and its lock, with no temp
// folder left.
func (m *machine) untouched(t *testing.T, before state) {
	t.Helper()
	tmp, _ := filepath.Rel(m.root, tmpDir(m.home))
	for _, c := range changes(before, m.snapshot(t), filepath.Dir(tmp), tmp, filepath.Join(tmp, lockName)) {
		t.Errorf("the refused install %s", c)
	}
}

// changes sees a sentinel removed, rewritten or given other permissions.
func TestChangesSeesEveryChange(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	before := m.snapshot(t)
	settings := filepath.Join(m.userHome, ".claude", "settings.json")
	if err := os.WriteFile(settings, []byte("rewritten\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(m.userHome, ".codex", "config.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(m.pathDir, "tool"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := changes(before, m.snapshot(t))
	if len(got) != 3 || !strings.HasPrefix(got[0], "changed user/.claude/settings.json") ||
		!strings.HasPrefix(got[1], "changed user/.local/bin/tool") || got[2] != "removed user/.codex/config.toml" {
		t.Errorf("changes = %q, want the rewrite, the chmod and the removal", got)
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
		// Each link's text stays inside, but a/b leads to the folder's root,
		// so a/link, followed, leads to the temp folder's download/.
		{"a link out through another link", tarball(t, codexPackage("0.177.4",
			entry{name: "a/b", kind: tar.TypeSymlink, link: ".."}, entry{name: "a/link", kind: tar.TypeSymlink, link: "b/../download"})), codexPin, sum, "points outside"},
		{"a link out through a link later in the archive", tarball(t, codexPackage("0.177.4",
			entry{name: "a/link", kind: tar.TypeSymlink, link: "b/../download"}, entry{name: "a/b", kind: tar.TypeSymlink, link: ".."})), codexPin, sum, "points outside"},
		{"a link to nothing", tarball(t, codexPackage("0.177.4", entry{name: "bin/gone", kind: tar.TypeSymlink, link: "missing"})), codexPin, sum, "leads nowhere"},
		// a/link leaves the staged folder and comes back in by its name,
		// copy, which it no longer has once renamed into place.
		{"a link out and back in by the staged folder's name", tarball(t, codexPackage("0.177.4",
			entry{name: "a/b", kind: tar.TypeSymlink, link: ".."}, entry{name: "a/link", kind: tar.TypeSymlink, link: "b/../copy/bin/codex"})), codexPin, sum, "points outside the folder on its way"},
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
			// With ProdCaptain's folder in a protected one, nothing at all
			// was written, not even tmp/ or its lock. The version folder is
			// checked after the "already installed" check, which takes the
			// lock first, so there only tmp/ and its lock are new.
			if tc.name == "the version folder on PATH" {
				m.untouched(t, before)
			} else {
				for _, c := range changes(before, m.snapshot(t)) {
					t.Errorf("the refused install %s", c)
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
	// One unfinished run records the copy's own path; another records a link
	// on PATH that resolves into a copy.
	link := filepath.Join(m.pathDir, "claude")
	if err := os.Symlink(filepath.Join(dirs["2.1.200"], "claude"), link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirs["2.1.200"], "claude"), []byte("claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A file and a link beside the version folders are not version folders.
	strays := []string{filepath.Join(m.home, "cli", "claude", ".DS_Store"), filepath.Join(m.home, "cli", "claude", "latest")}
	if err := os.WriteFile(strays[0], []byte("finder"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirs["2.1.332"], strays[1]); err != nil {
		t.Fatal(err)
	}
	keep := map[string]bool{}
	for _, path := range []string{filepath.Join(dirs["2.1.300"], "claude"), link} {
		for _, dir := range VersionFolders(m.home, path) {
			keep[dir] = true
		}
	}
	removed, err := in.Prune(keep)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{codexOld}; !slices.Equal(removed, want) {
		t.Errorf("Prune removed %v, want %v", removed, want)
	}
	for _, v := range []string{"2.1.332", "2.1.300", "2.1.200"} {
		if _, err := os.Stat(dirs[v]); err != nil {
			t.Errorf("Prune removed %s: %v", dirs[v], err)
		}
	}
	for _, path := range strays {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("Prune removed %s: %v", path, err)
		}
	}
}

// cli/ and tmp/ must be ProdCaptain's own folders: through a link that leads
// elsewhere, install-cli would write, prune and clean up in another
// program's folder, or in another of ProdCaptain's own, such as runs/. It
// refuses, and that folder stays as it was.
func TestInstallerRootsMustBeProdCaptains(t *testing.T) {
	t.Parallel()
	binary := fakeClaude("2.1.332")
	for _, root := range []string{"cli", "tmp"} {
		for name, other := range map[string]func(m *machine) string{
			"another program's folder": func(m *machine) string { return filepath.Join(m.root, "other-app") },
			"ProdCaptain's runs/":         func(m *machine) string { return filepath.Join(m.home, "runs") },
		} {
			t.Run(root+" to "+name, func(t *testing.T) {
				t.Parallel()
				m := newMachine(t)
				other := other(m)
				// Shaped like what prune and the crash cleanup look for:
				// <provider>/<version> and install-*.
				for _, d := range []string{filepath.Join(other, "a", "b"), filepath.Join(other, "install-x"), m.home} {
					if err := os.MkdirAll(d, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(other, filepath.Join(m.home, root)); err != nil {
					t.Fatal(err)
				}
				in := m.claudeInstaller((&bucket{manifest: manifest(sum(binary), len(binary)), binary: binary}).serve(t), claudePin(binary))
				before := m.snapshot(t)
				if r := in.Install(context.Background(), "claude"); r.Status != Refused || !strings.Contains(r.Reason, "not ProdCaptain's own folder") {
					t.Errorf("Install = %+v, want refused", r)
				}
				if removed, err := in.Prune(nil); err == nil || !strings.Contains(err.Error(), "not ProdCaptain's own folder") {
					t.Errorf("Prune = %v, %v; want refused", removed, err)
				}
				for _, c := range changes(before, m.snapshot(t)) {
					t.Errorf("the refused install %s", c)
				}
				// The fix the refusal names: a plain folder in place of the link.
				if err := os.Remove(filepath.Join(m.home, root)); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(m.home, root), 0o755); err != nil {
					t.Fatal(err)
				}
				if r := in.Install(context.Background(), "claude"); r.Status != Installed {
					t.Errorf("Install after the fix = %+v, want installed", r)
				}
			})
		}
	}
}

// No delete or move takes a PATH or sign-in folder with it, however deep it
// lies in the folder deleted or moved.
func TestNoDeleteOrMoveTakesAProtectedFolder(t *testing.T) {
	t.Parallel()

	t.Run("--prune of a version whose bin/ is on PATH", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		old := agentcli.VersionDir(m.home, "codex", "0.100.0")
		if err := os.MkdirAll(filepath.Join(old, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		m.env["PATH"] = filepath.Join(old, "bin") + ":" + m.env["PATH"]
		in := &Installer{Home: m.home, Getenv: m.getenv, Pins: map[string]agentcli.Pin{"codex": {Provider: "codex", Version: "0.177.4"}}}
		removed, err := in.Prune(nil)
		if err == nil || !strings.Contains(err.Error(), "a PATH folder") {
			t.Errorf("Prune = %v, %v; want refused", removed, err)
		}
		if _, err := os.Stat(filepath.Join(old, "bin")); err != nil {
			t.Errorf("the PATH folder is gone: %v", err)
		}
	})

	// The PATH entry reaches a folder outside the version folder through a
	// link inside it: deleting the version folder would delete the link and
	// break the entry, though the folder it leads to is elsewhere.
	for name, setup := range map[string]func(t *testing.T, m *machine, old string) (entry, link string){
		"bin/ is a link": func(_ *testing.T, _ *machine, old string) (string, string) {
			return filepath.Join(old, "bin"), filepath.Join(old, "bin")
		},
		"a link on the way to bin/": func(_ *testing.T, _ *machine, old string) (string, string) {
			return filepath.Join(old, "link", "bin"), filepath.Join(old, "link")
		},
		"bin/ is a link, named through a link to ProdCaptain's folder": func(t *testing.T, m *machine, old string) (string, string) {
			alias := filepath.Join(m.root, "alias")
			if err := os.Symlink(m.home, alias); err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(m.home, filepath.Join(old, "bin"))
			return filepath.Join(alias, rel), filepath.Join(old, "bin")
		},
		"bin/ is a link, reached through a link from outside": func(t *testing.T, m *machine, old string) (string, string) {
			alias := filepath.Join(m.root, "bin-alias")
			if err := os.Symlink(filepath.Join(old, "bin"), alias); err != nil {
				t.Fatal(err)
			}
			return alias, filepath.Join(old, "bin")
		},
	} {
		t.Run("--prune of a version where "+name+" on PATH", func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			old := agentcli.VersionDir(m.home, "codex", "0.100.0")
			elsewhere := filepath.Join(m.root, "elsewhere")
			for _, d := range []string{old, filepath.Join(elsewhere, "bin")} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			entry, link := setup(t, m, old)
			target := elsewhere
			if filepath.Base(link) == "bin" {
				target = filepath.Join(elsewhere, "bin")
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			m.env["PATH"] = entry + ":" + m.env["PATH"]
			in := &Installer{Home: m.home, Getenv: m.getenv, Pins: map[string]agentcli.Pin{"codex": {Provider: "codex", Version: "0.177.4"}}}
			before := m.snapshot(t)
			removed, err := in.Prune(nil)
			if err == nil || !strings.Contains(err.Error(), "a PATH folder") {
				t.Errorf("Prune = %v, %v; want refused", removed, err)
			}
			if _, err := os.Stat(entry); err != nil {
				t.Errorf("the PATH entry %s is broken: %v", entry, err)
			}
			m.untouched(t, before)
		})
	}

	t.Run("a fresh install whose codex-path/ is on PATH", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		archive := tarball(t, codexPackage("0.177.4"))
		in, stub := m.codexInstaller(t, codexPin(archive), archive, sum(archive))
		dir := agentcli.VersionDir(m.home, "codex", "0.177.4")
		m.env["PATH"] = filepath.Join(dir, "codex-path") + ":" + m.env["PATH"]
		before := m.snapshot(t)
		if r := in.Install(context.Background(), "codex"); r.Status != Refused || !strings.Contains(r.Reason, "a PATH folder") {
			t.Fatalf("Install = %+v, want refused", r)
		}
		m.untouched(t, before)
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the version folder exists: %v", err)
		}
		if calls := stub.Calls(t); len(calls) != 0 {
			t.Errorf("gh ran %d times; the refusal comes before any download", len(calls))
		}
	})

	t.Run("a working copy whose codex-path/ is on PATH is already installed", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		archive := tarball(t, codexPackage("0.177.4"))
		in, _ := m.codexInstaller(t, codexPin(archive), archive, sum(archive))
		if r := in.Install(context.Background(), "codex"); r.Status != Installed {
			t.Fatalf("Install = %+v, want installed", r)
		}
		m.env["PATH"] = filepath.Join(agentcli.VersionDir(m.home, "codex", "0.177.4"), "codex-path") + ":" + m.env["PATH"]
		if r := in.Install(context.Background(), "codex"); r.Status != AlreadyInstalled {
			t.Errorf("a second Install = %+v, want already installed", r)
		}
	})

	t.Run("a working copy whose bin/ is on PATH is already installed", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		archive := tarball(t, codexPackage("0.177.4"))
		in, _ := m.codexInstaller(t, codexPin(archive), archive, sum(archive))
		if r := in.Install(context.Background(), "codex"); r.Status != Installed {
			t.Fatalf("Install = %+v, want installed", r)
		}
		m.env["PATH"] = filepath.Join(agentcli.VersionDir(m.home, "codex", "0.177.4"), "bin") + ":" + m.env["PATH"]
		before := m.snapshot(t)
		if r := in.Install(context.Background(), "codex"); r.Status != AlreadyInstalled {
			t.Errorf("a second Install = %+v, want already installed", r)
		}
		for _, c := range changes(before, m.snapshot(t)) {
			t.Errorf("the second install %s", c)
		}
	})

	t.Run("a rename whose destination holds a PATH folder", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		dest := filepath.Join(tmpDir(m.home), "dest")
		m.env["PATH"] = filepath.Join(dest, "bin") + ":" + m.env["PATH"]
		g, err := newGuard(m.home, m.getenv)
		if err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(tmpDir(m.home), "src")
		if err := g.mkdirAll(filepath.Join(src, "bin")); err != nil {
			t.Fatal(err)
		}
		if err := g.rename(src, dest); err == nil || !strings.Contains(err.Error(), "a PATH folder") {
			t.Errorf("rename = %v, want refused", err)
		}
		if _, err := os.Stat(dest); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the destination was filled: %v", err)
		}
	})

	t.Run("replacing a broken copy whose codex-path/ is on PATH", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		archive := tarball(t, codexPackage("0.177.4"))
		in, _ := m.codexInstaller(t, codexPin(archive), archive, sum(archive))
		dir := agentcli.VersionDir(m.home, "codex", "0.177.4")
		if err := os.MkdirAll(filepath.Join(dir, "codex-path"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "codex-path", "rg"), []byte("rg"), 0o755); err != nil {
			t.Fatal(err)
		}
		m.env["PATH"] = filepath.Join(dir, "codex-path") + ":" + m.env["PATH"]
		before := m.snapshot(t)
		if r := in.Install(context.Background(), "codex"); r.Status != Refused || !strings.Contains(r.Reason, "a PATH folder") {
			t.Fatalf("Install = %+v, want refused", r)
		}
		m.untouched(t, before)
	})
}

// A placement that fails removes the folders it made on the way, so the
// refused install leaves nothing new under cli/.
func TestAFailedPlacementLeavesNoNewFolder(t *testing.T) {
	t.Parallel()
	for name, pathDir := range map[string]func(m *machine) string{
		"": func(*machine) string { return "" },
		" with a PATH folder not made yet under cli/claude/": func(m *machine) string { return filepath.Join(agentcli.VersionDir(m.home, "claude", "2.1.300"), "bin") },
	} {
		t.Run("a failed placement"+name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			if dir := pathDir(m); dir != "" {
				m.env["PATH"] = dir + ":" + m.env["PATH"]
			}
			g, err := newGuard(m.home, m.getenv)
			if err != nil {
				t.Fatal(err)
			}
			tmp := filepath.Join(tmpDir(m.home), "install-x")
			if err := g.mkdirAll(tmp); err != nil {
				t.Fatal(err)
			}
			before := m.snapshot(t)
			// No staged copy exists, so the final rename fails after cli/
			// and cli/claude/ were made for it.
			in := &Installer{Home: m.home, Getenv: m.getenv}
			err = in.place(g, tmp, filepath.Join(tmp, "copy"), agentcli.VersionDir(m.home, "claude", "2.1.332"))
			if err == nil || !strings.Contains(err.Error(), "put the copy in place") {
				t.Fatalf("place = %v, want the rename to fail", err)
			}
			for _, c := range changes(before, m.snapshot(t)) {
				t.Errorf("the failed placement %s", c)
			}
		})
	}
}

// A copy an install moved aside and never put back, as after a crash, goes
// back to its version folder at the next start; once that folder is filled,
// it is deleted with its temp folder.
func TestAMovedAsideCopyIsPutBack(t *testing.T) {
	t.Parallel()
	archive := tarball(t, codexPackage("0.177.4"))

	t.Run("its version folder is empty", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		in, stub := m.codexInstaller(t, codexPin(archive), archive, sum(archive))
		if r := in.Install(context.Background(), "codex"); r.Status != Installed {
			t.Fatalf("Install = %+v, want installed", r)
		}
		calls := len(stub.Calls(t))
		dir := agentcli.VersionDir(m.home, "codex", "0.177.4")
		crashed := filepath.Join(tmpDir(m.home), tempPrefix+"codex-0.177.4-0123456789abcdef")
		if err := os.Mkdir(crashed, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir, filepath.Join(crashed, replacedName)); err != nil {
			t.Fatal(err)
		}
		if r := in.Install(context.Background(), "codex"); r.Status != AlreadyInstalled {
			t.Errorf("Install = %+v, want already installed: the copy is put back", r)
		}
		if got := len(stub.Calls(t)); got != calls {
			t.Errorf("gh ran %d more times; the copy put back needs no download", got-calls)
		}
		if _, err := os.Stat(crashed); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the crashed install's temp folder is still there: %v", err)
		}
	})

	t.Run("its version folder is filled", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		in, _ := m.codexInstaller(t, codexPin(archive), archive, sum(archive))
		if r := in.Install(context.Background(), "codex"); r.Status != Installed {
			t.Fatalf("Install = %+v, want installed", r)
		}
		crashed := filepath.Join(tmpDir(m.home), tempPrefix+"codex-0.177.4-0123456789abcdef")
		if err := os.MkdirAll(filepath.Join(crashed, replacedName), 0o700); err != nil {
			t.Fatal(err)
		}
		if r := in.Install(context.Background(), "codex"); r.Status != AlreadyInstalled {
			t.Errorf("Install = %+v, want already installed", r)
		}
		if _, err := os.Stat(crashed); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the crashed install's temp folder is still there: %v", err)
		}
	})
}

// A link that leaves the folder on its way is refused even when the route
// comes back in by the folder's own name and ends at a file inside it.
func TestLinksInsideRefusesARouteOutAndBack(t *testing.T) {
	t.Parallel()
	dest := filepath.Join(t.TempDir(), "copy")
	for _, d := range []string{filepath.Join(dest, "a"), filepath.Join(dest, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dest, "bin", "codex"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"a/b": "..", "a/ok": "../bin/codex"} {
		if err := os.Symlink(target, filepath.Join(dest, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	if err := linksInside(dest); err != nil {
		t.Fatalf("linksInside = %v on links that stay inside", err)
	}
	if err := os.Symlink("b/../copy/bin/codex", filepath.Join(dest, "a", "link")); err != nil {
		t.Fatal(err)
	}
	// The route reaches a real file inside the folder, so following it
	// whole, as EvalSymlinks does, finds nothing wrong.
	if _, err := os.Stat(filepath.Join(dest, "a", "link")); err != nil {
		t.Fatalf("the link doesn't resolve: %v", err)
	}
	if err := linksInside(dest); err == nil || !strings.Contains(err.Error(), `link "a/link" points outside the folder on its way`) {
		t.Errorf("linksInside = %v, want a/link refused", err)
	}
}
