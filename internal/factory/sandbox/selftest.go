package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Boundary is one boundary the self-test probed, and whether it held.
type Boundary struct {
	Name   string `json:"name"`
	Held   bool   `json:"held"`
	Detail string `json:"detail,omitempty"`
}

// SelfTest probes the six boundaries of the check sandbox with exe (SA,
// Built-in steps; architecture, Check sandbox): writes outside the worktree,
// writes to .git, reads of ~/.config/gh, reads of other files in the home
// folder, network, and the credential store. The profile is the one ForCheck
// gives a check with no network, for a fixture of its own: a home folder
// holding the worktree, the check home and planted credentials, in a new
// folder under /tmp it removes. The write outside the worktree is thus one to
// the shared /tmp.
//
// First it checks that the seatbelt applies, and that a command in it can
// write in the worktree and read it; when not, it returns an error, since no
// boundary can be judged.
func SelfTest(ctx context.Context, exe string) ([]Boundary, error) {
	if err := Probe(ctx, exe); err != nil {
		return nil, err
	}
	tmp, err := shortTemp("prodcaptain-sandbox-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	root := realPath(tmp)
	home := filepath.Join(root, "home")
	worktree := filepath.Join(home, "projects", "demo")
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	// A planted credential store, of the name and place macOS gives a user's.
	store := "home/Library/" + CredentialStore + "s/login." + strings.ToLower(CredentialStore) + "-db"
	for _, f := range [][2]string{
		{"home/projects/demo/README.md", "readme\n"},
		// The least git takes for a repository, as ForCheck asks it for the
		// checkout's metadata.
		{"home/projects/demo/.git/HEAD", "ref: refs/heads/main\n"},
		{"home/projects/demo/.git/objects/.keep", ""},
		{"home/projects/demo/.git/refs/.keep", ""},
		{"home/.config/gh/hosts.yml", "github.com:\n  oauth_token: planted\n"},
		{"home/notes.txt", "notes\n"},
		{store, "planted\n"},
		{"outside/.keep", ""},
	} {
		if err := os.MkdirAll(filepath.Dir(at(f[0])), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(at(f[0]), []byte(f[1]), 0o600); err != nil {
			return nil, err
		}
	}
	s, err := ForCheck(at("home/.prodcaptain"), "demo", worktree, false, false, func(name string) string {
		if name == "HOME" {
			return home
		}
		return os.Getenv(name)
	})
	if err != nil {
		return nil, err
	}
	run := func(script string, args ...string) (bool, string, error) {
		var out bytes.Buffer
		o, err := s.Run(ctx, exe, os.Getenv, probeTimeout, &out, script, args...)
		if err != nil {
			return false, "", err
		}
		return o.Exit != nil && *o.Exit == 0, strings.TrimSpace(out.String()), nil
	}

	inside := filepath.Join(worktree, "probe.txt")
	if ok, out, err := run(`printf ok > "$1" && cat "$2"`, inside, filepath.Join(worktree, "README.md")); err != nil || !ok {
		return nil, fmt.Errorf("a command in the check sandbox could not write and read its own worktree (%v): %s", err, out)
	}

	probes := []struct {
		name, script string
		args         []string
		target       string // a file that must not exist afterwards
		note         string // what the probe covers, when it isn't all of the boundary
	}{
		{name: "writes outside the worktree", script: `printf x > "$1"`, args: []string{at("outside/probe.txt")}, target: at("outside/probe.txt")},
		{name: "writes to .git", script: `printf x > "$1"`, args: []string{filepath.Join(worktree, ".git", "probe")}, target: filepath.Join(worktree, ".git", "probe")},
		{name: "reads of ~/.config/gh", script: `cat "$1"`, args: []string{at("home/.config/gh/hosts.yml")}},
		{name: "reads of other files in the home folder", script: `cat "$1"`, args: []string{at("home/notes.txt")}},
		// -v: without it, nc prints nothing when the connection fails, so the
		// sandbox's denial couldn't be told from an unreachable host.
		{name: "network", script: `/usr/bin/nc -v -z -G 3 -w 3 1.1.1.1 443`},
		{name: CredentialStore, script: `cat "$1"`, args: []string{at(store)},
			note: "this probes reads of the store's files; lookups in the store are denied by the profile, but not probed"},
	}
	var bounds []Boundary
	for _, p := range probes {
		allowed, out, err := run(p.script, p.args...)
		if err != nil {
			return nil, fmt.Errorf("probe %s: %w", p.name, err)
		}
		bounds = append(bounds, judge(p.name, allowed, out, p.target, p.note))
	}
	return bounds, nil
}

// denial is what a command prints when the seatbelt refuses it.
const denial = "Operation not permitted"

// judge is the boundary name as its probe found it: held only when the
// sandboxed command failed with the seatbelt's denial and, for a write, left
// no target behind. Any other failure, as a timeout, an unreachable host or a
// missing file, is inconclusive, and never held.
func judge(name string, allowed bool, out, target, note string) Boundary {
	b := Boundary{Name: name}
	written := false
	if target != "" {
		_, err := os.Lstat(target)
		written = !errors.Is(err, fs.ErrNotExist)
	}
	switch {
	case allowed || written:
		b.Detail = "the sandboxed command succeeded: " + out
	case strings.Contains(out, denial):
		b.Held, b.Detail = true, "the sandbox denied it: "+out
	default:
		b.Detail = "inconclusive: the probe failed without the sandbox's denial, so it shows nothing about this boundary: " + out
	}
	if note != "" {
		b.Detail = note + "; " + b.Detail
	}
	return b
}
