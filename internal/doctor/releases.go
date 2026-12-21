package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/install"
)

// NewerReleaseCheck is the ID of the check that warns when a newer release of
// a pinned agent CLI is published (SEC-2). doctor runs it, and so do Home and
// every run start.
const NewerReleaseCheck = "cli.newer_release"

// ReleaseCheckInterval is how long a version found stays current: the vendors
// are asked at most once in it.
const ReleaseCheckInterval = 24 * time.Hour

// releaseTimeout bounds each vendor request, so an unreachable vendor gives
// "couldn't check" rather than a hung doctor or run start.
const releaseTimeout = 10 * time.Second

// releaseVersion is a recorded release's version: X.Y.Z, and nothing else.
var releaseVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// ReleasesFile is where the newer-release check keeps the newest version of
// each pinned CLI, and when it was found.
func ReleasesFile(home string) string { return filepath.Join(home, "state", "cli-releases.json") }

// Release is the newest published version of one CLI, and when it was found.
type Release struct {
	Version   string    `json:"version"`
	CheckedAt time.Time `json:"checked_at"`
}

// releaseState is cli-releases.json.
type releaseState struct {
	Releases map[string]Release `json:"releases"`
}

// RecordReleases writes the newest version of each CLI in versions, found at
// at, into home's cli-releases.json, keeping the other CLIs' entries. A test
// seeds a fresh one with it, so the check asks no vendor.
func RecordReleases(home string, versions map[string]string, at time.Time) error {
	unlock, err := lockReleases(home)
	if err != nil {
		return err
	}
	defer unlock()
	state := readReleases(ReleasesFile(home))
	for provider, version := range versions {
		state.Releases[provider] = Release{Version: version, CheckedAt: at}
	}
	return stateio.WriteJSONAtomic(ReleasesFile(home), state)
}

// ReleaseFinding is what the check found for one pinned CLI: the newest
// version and when it was found, or why it couldn't be checked.
type ReleaseFinding struct {
	Provider  string     `json:"provider"`
	Pinned    string     `json:"pinned"`
	Newest    string     `json:"newest,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Newer     bool       `json:"newer"`
	Error     string     `json:"error,omitempty"`
}

// newerReleaseNotRun is the check's result when doctor doesn't run it,
// because the home check found a problem, why: the versions found are kept
// under ProdCaptain's home, so it is the "couldn't check" warning a failed check
// gives (SEC-2), never a refusal.
func newerReleaseNotRun(why string) Result {
	return problem(StatusWarning, "couldn't check for newer agent CLI releases, which are recorded under ProdCaptain's home, until the home check's problem is fixed: "+why,
		"fix the home check's problem; doctor and the next run start check again")
}

// checkNewerRelease compares each pin with the vendor's newest release. A
// version found within ReleaseCheckInterval is read from cli-releases.json,
// and the vendor is not asked; an older one, or none, is asked for again,
// under the file's lock, so concurrent starts ask once. A newer release is a
// warning naming both versions, and a failed check a "couldn't check"
// warning: neither refuses anything.
func checkNewerRelease(ctx context.Context, e Env) Result {
	findings, recordErr, err := e.releases(ctx)
	if err != nil {
		return problem(StatusWarning, "couldn't check for newer agent CLI releases: "+err.Error(),
			"make "+filepath.Dir(ReleasesFile(e.Home))+" a folder you can write; doctor and the next run start check again")
	}
	res := Result{Status: StatusOK, Problems: []Problem{}, Detail: findings}
	var newer, unchecked, current []string
	for _, f := range findings {
		switch {
		case f.Error != "":
			unchecked = append(unchecked, f.Provider)
			res.Problems = append(res.Problems, Problem{
				Message: fmt.Sprintf("couldn't check for a newer %s release than the pinned %s: %s", f.Provider, f.Pinned, f.Error),
				Fix:     "nothing blocks: doctor and the next run start check again. To look now: " + releaseSource(f.Provider),
			})
		case f.Newer:
			newer = append(newer, fmt.Sprintf("%s %s (pinned %s)", f.Provider, f.Newest, f.Pinned))
			res.Problems = append(res.Problems, Problem{
				Message: fmt.Sprintf("a newer %s release is published: %s; ProdCaptain pins %s, and runs it until a release records a new pin", f.Provider, f.Newest, f.Pinned),
				Fix:     newerReleaseFix(f),
			})
		default:
			current = append(current, fmt.Sprintf("%s %s", f.Provider, f.Pinned))
		}
	}
	var parts []string
	if len(newer) > 0 {
		parts = append(parts, "newer release: "+strings.Join(newer, ", "))
	}
	if len(unchecked) > 0 {
		parts = append(parts, "couldn't check "+strings.Join(unchecked, ", "))
	}
	if len(current) > 0 {
		parts = append(parts, "no newer release than "+strings.Join(current, ", "))
	}
	if recordErr != nil {
		parts = append(parts, "couldn't record what was found")
		res.Problems = append(res.Problems, Problem{
			Message: "couldn't record the versions found in " + ReleasesFile(e.Home) + ", so the next check asks the vendors again: " + recordErr.Error(),
			Fix:     "make " + ReleasesFile(e.Home) + " and its folder writable",
		})
	}
	res.Summary = strings.Join(parts, "; ")
	if len(res.Problems) > 0 {
		res.Status = StatusWarning
	}
	return res
}

// newerReleaseFix is the release step that records a new pin (ADR-015).
func newerReleaseFix(f ReleaseFinding) string {
	return fmt.Sprintf("record %s %s as the new pin at release time (ADR-015): its vendor sha256 and size cap in internal/agentcli/pins.go, the codesign team, and its fixtures in internal/agentcli/testdata/%s/%s/; "+
		"then, on the ProdCaptain release that carries it, run prodcaptain install-cli %s",
		f.Provider, f.Newest, f.Provider, f.Newest, f.Provider)
}

// releaseSource is how the operator looks up provider's newest release.
func releaseSource(provider string) string {
	if provider == "codex" {
		return "gh api repos/" + install.CodexRepo + "/releases/latest --hostname " + install.CodexHost + " --jq .tag_name"
	}
	return "curl -fsS " + install.ClaudeReleases + "/latest"
}

// releases finds the newest release of each pinned CLI, from cli-releases.json
// while it is current, else from the vendor, and records what the vendors
// gave. A vendor that can't be asked is its finding's error; recordErr is a
// record that failed; err stops the whole check, as the state folder can't be
// locked. The time a record is judged by is read once the lock is held, so a
// check that waited for another one finds what that one recorded current.
func (e Env) releases(ctx context.Context) (findings []ReleaseFinding, recordErr, err error) {
	unlock, err := lockReleases(e.Home)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	now := time.Now()
	if e.Now != nil {
		now = e.Now()
	}
	path := ReleasesFile(e.Home)
	state := readReleases(path)
	asked := false
	findings = make([]ReleaseFinding, 0, len(agentcli.Providers))
	for _, provider := range agentcli.Providers {
		f := ReleaseFinding{Provider: provider, Pinned: agentcli.Pins[provider].Version}
		rel, ok := state.Releases[provider]
		if !ok || !current(rel, now) {
			version, err := e.latest(ctx, provider)
			if err != nil {
				f.Error = err.Error()
				findings = append(findings, f)
				continue
			}
			rel = Release{Version: version, CheckedAt: now}
			state.Releases[provider] = rel
			asked = true
		}
		at := rel.CheckedAt
		f.Newest, f.CheckedAt, f.Newer = rel.Version, &at, !atLeast(f.Pinned, rel.Version)
		findings = append(findings, f)
	}
	if asked {
		recordErr = stateio.WriteJSONAtomic(path, state)
	}
	return findings, recordErr, nil
}

// current reports whether rel was found within ReleaseCheckInterval before
// now, and holds a version. One dated after now, as a clock set back leaves,
// is not current.
func current(rel Release, now time.Time) bool {
	age := now.Sub(rel.CheckedAt)
	return releaseVersion.MatchString(rel.Version) && age >= 0 && age < ReleaseCheckInterval
}

// latest asks provider's vendor for its newest release, within
// releaseTimeout: the Claude bucket with Go's net/http, Codex through gh.
func (e Env) latest(ctx context.Context, provider string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	in := &install.Installer{ClaudeBase: e.ClaudeReleases, HTTP: e.HTTP}
	if provider == "codex" {
		path, found := tool{name: "gh"}.find(ctx, e)
		if !found {
			return "", errors.New("gh not found on PATH")
		}
		in.GH = &ghx.Client{Path: path, Env: childEnv(e)}
	}
	return in.Latest(ctx, provider)
}

// readReleases reads cli-releases.json. A missing or unreadable file reads as
// no release found, so each CLI is checked again.
func readReleases(path string) releaseState {
	state := releaseState{}
	data, err := os.ReadFile(path) // #nosec G304 -- ProdCaptain's own state file
	if err == nil {
		_ = json.Unmarshal(data, &state)
	}
	if state.Releases == nil {
		state.Releases = map[string]Release{}
	}
	return state
}

// lockReleases holds an exclusive flock on cli-releases.lock beside the state
// file, so one process at a time reads, checks and records.
func lockReleases(home string) (func(), error) {
	dir := filepath.Dir(ReleasesFile(home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "cli-releases.lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- ProdCaptain's own lock file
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
