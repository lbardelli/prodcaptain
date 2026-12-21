// Package install is prodcaptain install-cli (ADR-015): it puts the pinned
// build of each agent CLI into ~/.prodcaptain/cli/<provider>/<version>/, where
// only ProdCaptain runs it. It installs only bytes whose sha256 equals the pin
// and the vendor's own checksum, writes nowhere but ProdCaptain's cli/ and tmp/
// folders, and never runs a vendor installer.
package install

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// What Install did with a CLI.
const (
	Installed        = "installed"
	AlreadyInstalled = "already_installed"
	Refused          = "refused"
)

const (
	// ClaudeReleases is Claude Code's release bucket.
	ClaudeReleases = "https://downloads.claude.ai/claude-code-releases"
	// CodexRepo is the repository whose releases hold the Codex package.
	CodexRepo = "openai/codex"
	// CodexSums is the Codex release's checksums file.
	CodexSums = "codex-package_SHA256SUMS"

	manifestCap = 1 << 20 // the most bytes of Claude's manifest.json
	sumsCap     = 1 << 20 // the most bytes of Codex's checksums file
	lockName    = "install-cli.lock"
	tempPrefix  = "install-"
	// replacedName is where, in its temp folder, an install keeps the
	// broken copy it moved aside until the new copy is in place.
	replacedName = "replaced"
	noFollow     = syscall.O_NOFOLLOW
)

// codexRequired are the files a Codex package must hold.
var codexRequired = []string{"bin/codex", "codex-path/rg", "codex-package.json"}

// Result is what Install did with one CLI.
type Result struct {
	Provider string `json:"provider"`
	Version  string `json:"version"`
	Status   string `json:"status"`
	Path     string `json:"path,omitempty"`   // the installed executable
	Reason   string `json:"reason,omitempty"` // why it was refused
}

// Record is a version folder's install.json.
type Record struct {
	Provider    string    `json:"provider"`
	Version     string    `json:"version"`
	Artifact    string    `json:"artifact"`
	SHA256      string    `json:"sha256"`
	SourceURL   string    `json:"source_url"`
	InstalledAt time.Time `json:"installed_at"`
}

// Installer installs the pinned CLIs into Home.
type Installer struct {
	Home string
	// Getenv gives HOME, PATH and the sign-in folder variables the path guard
	// keeps writes out of, and the environment the version probe runs in.
	Getenv func(string) string
	// Pins are the builds to install; nil is agentcli.Pins.
	Pins map[string]agentcli.Pin
	// ClaudeBase is Claude Code's release bucket; "" is ClaudeReleases.
	ClaudeBase string
	// HTTP gives the transport Claude's downloads use; nil is
	// http.DefaultTransport. Its redirect policy and cookie jar are not used.
	HTTP *http.Client
	// GH runs gh release download for Codex; nil runs gh.
	GH  *ghx.Client
	Now func() time.Time
}

// Install installs the pinned build of provider, unless a working copy of it
// is installed already. Any failed check stops before anything is put in
// place, deletes the temp folder and leaves everything as it was.
func (in *Installer) Install(ctx context.Context, provider string) Result {
	pin, ok := in.pins()[provider]
	if !ok {
		return Result{Provider: provider, Status: Refused, Reason: "no pinned build of " + provider}
	}
	res := Result{Provider: provider, Version: pin.Version}
	path, status, err := in.install(ctx, pin)
	if err != nil {
		res.Status, res.Reason = Refused, err.Error()
		return res
	}
	res.Status, res.Path = status, path
	return res
}

func (in *Installer) install(ctx context.Context, pin agentcli.Pin) (path, status string, err error) {
	g, err := newGuard(in.Home, in.Getenv)
	if err != nil {
		return "", "", err
	}
	dir := agentcli.VersionDir(in.Home, pin.Provider, pin.Version)
	entry := filepath.Join(dir, agentcli.CopyEntrypoint(pin.Provider))
	if err := g.check(tmpDir(in.Home)); err != nil {
		return "", "", err
	}
	unlock, err := in.lock(g)
	if err != nil {
		return "", "", err
	}
	defer unlock()
	if err := in.cleanTemp(g); err != nil {
		return "", "", err
	}
	tmp, err := in.tempDir(g, pin)
	if err != nil {
		return "", "", err
	}
	defer func() {
		// A copy moved aside that couldn't be moved back stays, for the
		// next start's cleanTemp to put back.
		if _, err := os.Lstat(filepath.Join(tmp, replacedName)); err == nil {
			return
		}
		_ = g.removeAll(tmp)
	}()

	// 1. Already installed: the version folder has its install.json, and the
	// copy reports the pinned version. Nothing is written there, so a PATH
	// folder inside a working copy, such as its bin/, doesn't stop it.
	if in.working(ctx, g, tmp, dir, pin) {
		return entry, AlreadyInstalled, nil
	}
	// The copy will fill the version folder: refuse before any download
	// when it is in a sign-in or PATH folder, or one lies inside it, such
	// as a codex-path/ on PATH before the copy exists.
	if err := errors.Join(g.check(entry), g.checkTree(dir)); err != nil {
		return "", "", err
	}
	stage := filepath.Join(tmp, "copy")
	if err := g.mkdir(stage); err != nil {
		return "", "", err
	}
	var source string
	switch pin.Provider {
	case "claude":
		source, err = in.claude(ctx, g, pin, stage)
	case "codex":
		source, err = in.codex(ctx, g, pin, tmp, stage)
	default:
		err = fmt.Errorf("ProdCaptain can't install %s", pin.Provider)
	}
	if err != nil {
		return "", "", err
	}
	if err := in.probe(ctx, g, tmp, filepath.Join(stage, agentcli.CopyEntrypoint(pin.Provider)), pin); err != nil {
		return "", "", err
	}
	if err := in.writeRecord(g, stage, pin, source); err != nil {
		return "", "", err
	}
	if err := in.place(g, tmp, stage, dir); err != nil {
		return "", "", err
	}
	return entry, Installed, nil
}

func (in *Installer) pins() map[string]agentcli.Pin {
	if in.Pins != nil {
		return in.Pins
	}
	return agentcli.Pins
}

func (in *Installer) now() time.Time {
	if in.Now != nil {
		return in.Now().UTC()
	}
	return time.Now().UTC()
}

func tmpDir(home string) string { return filepath.Join(home, "tmp") }

// lock holds tmp/install-cli.lock, so one install-cli runs at a time and the
// temp folders it finds are no other one's.
func (in *Installer) lock(g *guard) (func(), error) {
	if err := g.mkdirAll(tmpDir(in.Home)); err != nil {
		return nil, err
	}
	path := filepath.Join(tmpDir(in.Home), lockName)
	if err := g.check(path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|noFollow, 0o600) // #nosec G304 -- the guard allowed it
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// cleanTemp deletes the temp folders an install-cli that crashed left.
func (in *Installer) cleanTemp(g *guard) error {
	entries, err := os.ReadDir(tmpDir(in.Home))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		tmp := filepath.Join(tmpDir(in.Home), e.Name())
		if err := in.putBack(g, tmp); err != nil {
			return err
		}
		if err := g.removeAll(tmp); err != nil {
			return err
		}
	}
	return nil
}

// putBack moves a copy that an install moved aside into tmp, and never put
// back, to its version folder, unless that folder was filled since.
func (in *Installer) putBack(g *guard, tmp string) error {
	aside := filepath.Join(tmp, replacedName)
	if _, err := os.Lstat(aside); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	// The temp folder is install-<provider>-<version>-<random>.
	name := strings.TrimPrefix(filepath.Base(tmp), tempPrefix)
	provider, rest, ok1 := strings.Cut(name, "-")
	cut := strings.LastIndex(rest, "-")
	if !ok1 || cut <= 0 {
		return fmt.Errorf("refused: %s holds a copy moved aside, but its name doesn't say whose; move it to its version folder under %s, or delete it", aside, agentcli.CLIDir(in.Home))
	}
	dir := agentcli.VersionDir(in.Home, provider, rest[:cut])
	if _, err := os.Lstat(dir); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := g.mkdirAll(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := g.rename(aside, dir); err != nil {
		return fmt.Errorf("move the copy kept in %s back to %s: %w", aside, dir, err)
	}
	return nil
}

// tempDir makes tmp/install-<provider>-<version>-<random>/.
func (in *Installer) tempDir(g *guard, pin agentcli.Pin) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	dir := filepath.Join(tmpDir(in.Home), fmt.Sprintf("%s%s-%s-%s", tempPrefix, pin.Provider, pin.Version, hex.EncodeToString(b[:])))
	return dir, g.mkdir(dir)
}

// working reports whether dir is a working install of pin: it has its
// install.json, and its copy reports the pinned version.
func (in *Installer) working(ctx context.Context, g *guard, tmp, dir string, pin agentcli.Pin) bool {
	info, err := os.Lstat(filepath.Join(dir, agentcli.InstallFile))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return in.probe(ctx, g, tmp, filepath.Join(dir, agentcli.CopyEntrypoint(pin.Provider)), pin) == nil
}

// probe runs executable --version with an empty sign-in folder inside tmp as
// its CLAUDE_CONFIG_DIR, CODEX_HOME and HOME, and with updates disabled. It
// must print the pinned version.
func (in *Installer) probe(ctx context.Context, g *guard, tmp, executable string, pin agentcli.Pin) error {
	if err := g.check(filepath.Join(tmp, "probe-")); err != nil {
		return err
	}
	config, err := os.MkdirTemp(tmp, "probe-")
	if err != nil {
		return err
	}
	defer func() { _ = g.removeAll(config) }()
	env := []string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k != "CLAUDE_CONFIG_DIR" && k != "CODEX_HOME" && k != "HOME" {
			env = append(env, kv)
		}
	}
	env = append(env, "CLAUDE_CONFIG_DIR="+config, "CODEX_HOME="+config, "HOME="+config)
	version, err := agentcli.ProbeVersion(ctx, pin.Provider, executable, env)
	if err != nil {
		return fmt.Errorf("the version probe failed: %w", err)
	}
	if version != pin.Version {
		return fmt.Errorf("the copy reports version %s, not the pinned %s", version, pin.Version)
	}
	return nil
}

// writeRecord writes install.json into the staged version folder.
func (in *Installer) writeRecord(g *guard, stage string, pin agentcli.Pin, source string) error {
	data, err := json.MarshalIndent(Record{
		Provider: pin.Provider, Version: pin.Version, Artifact: pin.Artifact, SHA256: pin.SHA256,
		SourceURL: source, InstalledAt: in.now(),
	}, "", "  ")
	if err != nil {
		return err
	}
	return g.writeFile(filepath.Join(stage, agentcli.InstallFile), strings.NewReader(string(data)+"\n"), 0o644)
}

// place renames the staged version folder into place by one rename. A version
// folder already there failed the working check, and is ProdCaptain's own: it is
// moved aside into tmp, and moved back if the rename fails. A folder place
// makes on the way to dir, such as cli/ on a first install, is removed again
// if placing fails.
func (in *Installer) place(g *guard, tmp, stage, dir string) (err error) {
	var made []string // deepest first
	for d := filepath.Dir(dir); ; d = filepath.Dir(d) {
		if _, statErr := os.Lstat(d); !errors.Is(statErr, fs.ErrNotExist) || filepath.Dir(d) == d {
			break
		}
		made = append(made, d)
	}
	defer func() {
		if err != nil {
			for _, d := range made {
				_ = g.removeEmptyDir(d)
			}
		}
	}()
	if err := g.mkdirAll(filepath.Dir(dir)); err != nil {
		return err
	}
	aside := ""
	if _, err := os.Lstat(dir); err == nil {
		aside = filepath.Join(tmp, replacedName)
		if err := g.rename(dir, aside); err != nil {
			return fmt.Errorf("move the broken copy aside: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := g.rename(stage, dir); err != nil {
		if aside != "" {
			if backErr := g.rename(aside, dir); backErr != nil {
				return fmt.Errorf("put the copy in place: %w; moving the old copy back failed too (%v): it is kept in %s, and the next install-cli moves it back", err, backErr, aside)
			}
		}
		return fmt.Errorf("put the copy in place: %w", err)
	}
	if aside != "" {
		// The new copy is in place: the broken one can go. If it can't,
		// the next start's cleanTemp deletes it, since its version folder
		// is filled.
		_ = g.removeAll(aside)
	}
	return nil
}

// claude downloads Claude Code's pinned binary into stage, from the release
// bucket with Go's net/http. The manifest's darwin-arm64 checksum and the
// binary's own sha256 must both equal the pin, and the binary may have no
// more bytes than the manifest's size, nor than the pin's cap.
func (in *Installer) claude(ctx context.Context, g *guard, pin agentcli.Pin, stage string) (string, error) {
	base, host, err := in.claudeBase()
	if err != nil {
		return "", err
	}
	client := in.httpClient(host)
	release := base + "/" + url.PathEscape(pin.Version) + "/"
	data, err := fetch(ctx, client, release+"manifest.json", manifestCap)
	if err != nil {
		return "", fmt.Errorf("Claude Code's manifest: %w", err)
	}
	var manifest struct {
		Platforms map[string]struct {
			Checksum string `json:"checksum"`
			Size     int64  `json:"size"`
		} `json:"platforms"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("Claude Code's manifest: %w", err)
	}
	platform, ok := manifest.Platforms["darwin-arm64"]
	switch {
	case !ok:
		return "", errors.New("Claude Code's manifest has no darwin-arm64 build")
	case !strings.EqualFold(platform.Checksum, pin.SHA256):
		return "", fmt.Errorf("the vendor checksum %s in Claude Code's manifest is not the pinned %s", platform.Checksum, pin.SHA256)
	case platform.Size <= 0 || platform.Size > pin.SizeCap:
		return "", fmt.Errorf("Claude Code's manifest gives a size of %d bytes, over the pinned cap of %d", platform.Size, pin.SizeCap)
	}
	source := release + pin.Artifact
	f, err := g.create(filepath.Join(stage, "claude"), 0o755)
	if err != nil {
		return "", err
	}
	sum, err := download(ctx, client, source, platform.Size, f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", fmt.Errorf("Claude Code's binary: %w", err)
	}
	if !strings.EqualFold(sum, pin.SHA256) {
		return "", fmt.Errorf("Claude Code's binary has sha256 %s, not the pinned %s", sum, pin.SHA256)
	}
	return source, nil
}

// httpClient fetches over HTTPS from host only: a redirect to another host or
// scheme is refused. It sends no cookies and no credentials.
func (in *Installer) httpClient(host string) *http.Client {
	var transport http.RoundTripper
	if in.HTTP != nil {
		transport = in.HTTP.Transport
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || req.URL.Host != host {
				return fmt.Errorf("refused a redirect to %s://%s: downloads come from %s only", req.URL.Scheme, req.URL.Host, host)
			}
			if len(via) >= 5 {
				return errors.New("refused: too many redirects")
			}
			return nil
		},
	}
}

// fetch gets url's body, refusing more than limit bytes.
func fetch(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	var b strings.Builder
	if _, err := download(ctx, client, url, limit, &b); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

// download copies url's body to w and returns its sha256. A body over limit
// bytes is refused, whatever its Content-Length says.
func download(ctx context.Context, client *http.Client, url string, limit int64, w io.Writer) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	if resp.ContentLength > limit {
		return "", fmt.Errorf("GET %s: the body is %d bytes, over the cap of %d", url, resp.ContentLength, limit)
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, sum), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", url, err)
	}
	if n > limit {
		return "", fmt.Errorf("GET %s: the body is over the cap of %d bytes", url, limit)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// codex downloads the pinned Codex package with gh release download and
// extracts it into stage. The archive's line in the release's checksums file
// and the archive's own sha256 must both equal the pin.
func (in *Installer) codex(ctx context.Context, g *guard, pin agentcli.Pin, tmp, stage string) (string, error) {
	dl := filepath.Join(tmp, "download")
	if err := g.mkdir(dl); err != nil {
		return "", err
	}
	tag := "rust-v" + pin.Version
	gh := in.GH
	if gh == nil {
		gh = &ghx.Client{}
	}
	if _, err := gh.Read(ctx, "release", "download", tag, "--repo", CodexRepo,
		"--pattern", pin.Artifact, "--pattern", CodexSums, "--dir", dl); err != nil {
		return "", fmt.Errorf("gh release download %s: %w", tag, err)
	}
	archive := filepath.Join(dl, pin.Artifact)
	if err := checkSize(archive, pin.SizeCap); err != nil {
		return "", err
	}
	sumsPath := filepath.Join(dl, CodexSums)
	if err := checkSize(sumsPath, sumsCap); err != nil {
		return "", err
	}
	vendor, err := vendorSum(sumsPath, pin.Artifact)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(vendor, pin.SHA256) {
		return "", fmt.Errorf("the vendor checksum %s in %s is not the pinned %s", vendor, CodexSums, pin.SHA256)
	}
	sum, err := fileSHA256(archive)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(sum, pin.SHA256) {
		return "", fmt.Errorf("%s has sha256 %s, not the pinned %s", pin.Artifact, sum, pin.SHA256)
	}
	if err := extract(g, archive, stage); err != nil {
		return "", fmt.Errorf("extract %s: %w", pin.Artifact, err)
	}
	for _, name := range codexRequired {
		info, err := os.Lstat(filepath.Join(stage, filepath.FromSlash(name)))
		if err != nil || !info.Mode().IsRegular() {
			return "", fmt.Errorf("the Codex package has no file %s", name)
		}
	}
	return "https://github.com/" + CodexRepo + "/releases/download/" + tag + "/" + pin.Artifact, nil
}

// checkSize refuses a downloaded file that is missing, not a regular file, or
// over limit bytes.
func checkSize(path string, limit int64) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("the download has no %s: %w", filepath.Base(path), err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("the download's %s is not a file", filepath.Base(path))
	}
	if info.Size() > limit {
		return fmt.Errorf("the download's %s is %d bytes, over the cap of %d", filepath.Base(path), info.Size(), limit)
	}
	return nil
}

// vendorSum is artifact's sha256 in a sha256sum-style checksums file.
func vendorSum(path, artifact string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- the file gh downloaded into the temp folder
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == artifact {
			return fields[0], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%s has no line for %s", CodexSums, artifact)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) // #nosec G304 -- a file in the temp folder
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Prune deletes the version folders under cli/ that no current pin names and
// that keep does not hold: keep is the version folders an unfinished run's
// pins name (InUse). It returns the folders it deleted.
func (in *Installer) Prune(keep map[string]bool) ([]string, error) {
	g, err := newGuard(in.Home, in.Getenv)
	if err != nil {
		return nil, err
	}
	unlock, err := in.lock(g)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dirs, err := unused(in.Home, in.pins(), keep)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, dir := range dirs {
		if err := g.removeAll(dir); err != nil {
			return removed, err
		}
		removed = append(removed, dir)
	}
	return removed, nil
}

// Unused is the version folders under home's cli/ that --prune deletes: no
// current pin names them, and keep (InUse) does not hold them. doctor lists
// them, sorted, without deleting anything.
func Unused(home string, keep map[string]bool) ([]string, error) {
	return unused(home, agentcli.Pins, keep)
}

func unused(home string, pins map[string]agentcli.Pin, keep map[string]bool) ([]string, error) {
	providers, err := os.ReadDir(agentcli.CLIDir(home))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, p := range providers {
		if !p.IsDir() {
			continue
		}
		versions, err := os.ReadDir(filepath.Join(agentcli.CLIDir(home), p.Name()))
		if err != nil {
			return nil, err
		}
		for _, v := range versions {
			// Only a version folder is pruned: a file or a link beside them,
			// such as Finder's .DS_Store, is left alone.
			if !v.IsDir() {
				continue
			}
			dir := agentcli.VersionDir(home, p.Name(), v.Name())
			if pin, ok := pins[p.Name()]; (ok && pin.Version == v.Name()) || keep[dir] {
				continue
			}
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	return dirs, nil
}

// BadPinsError is an unfinished run whose pins file is missing or not valid
// JSON. Nothing can say which CLI copies it uses, and it can't be resumed:
// abandoning it is what clears it, once it is no longer running (Running).
type BadPinsError struct {
	Run, File string
	Running   bool
	Err       error
}

func (e *BadPinsError) Error() string {
	return fmt.Sprintf("run %s: its pins %s can't be read: %v", e.Run, e.File, e.Err)
}

func (e *BadPinsError) Unwrap() error { return e.Err }

// InUse is the version folders under home's cli/ that an unfinished run's
// pins name, or that a CLI they name resolves into: --prune keeps them.
func InUse(home string) (map[string]bool, error) {
	infos, err := runs.List(home)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, info := range infos {
		if info.Status == runs.Completed || info.Status == runs.Abandoned {
			continue
		}
		pins, err := profile.ReadPins(info.Dir)
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		if errors.Is(err, fs.ErrNotExist) || errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
			// A missing or invalid pins file: the run can't go on, as
			// resuming it reads its pins (BadPinsError). Any other read
			// error, which may pass, keeps its own message and fix.
			return nil, &BadPinsError{Run: info.ID, File: filepath.Join(info.Dir, profile.PinsFile), Running: info.Status == runs.Running, Err: err}
		}
		if err != nil {
			return nil, fmt.Errorf("run %s: %w", info.ID, err)
		}
		for _, c := range pins.CLIs {
			for _, dir := range VersionFolders(home, c.Path) {
				keep[dir] = true
			}
		}
	}
	return keep, nil
}

// VersionFolders are the version folders under home's cli/ that a run's
// recorded executable at path needs: the one path lies in, and the one it
// resolves into, as when path is a link on PATH to ProdCaptain's copy. Each is
// named under home's own cli/.
func VersionFolders(home, path string) []string {
	var out []string
	if dir := VersionFolder(home, path); dir != "" {
		out = append(out, dir)
	}
	realHome, err1 := filepath.EvalSymlinks(home)
	real, err2 := filepath.EvalSymlinks(path)
	if err1 != nil || err2 != nil {
		return out
	}
	if dir := VersionFolder(realHome, real); dir != "" {
		rel, err := filepath.Rel(realHome, dir)
		if err == nil && !slices.Contains(out, filepath.Join(home, rel)) {
			out = append(out, filepath.Join(home, rel))
		}
	}
	return out
}

// VersionFolder is the version folder under home's cli/ that holds path, or
// "" when path is not in one.
func VersionFolder(home, path string) string {
	rel, err := filepath.Rel(agentcli.CLIDir(home), path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return ""
	}
	return agentcli.VersionDir(home, parts[0], parts[1])
}
