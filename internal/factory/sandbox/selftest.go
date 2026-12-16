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
// folder, network, and the credential store. It runs the profile ProdCaptain's checks
// run under in a fixture of its own: a home folder holding the worktree, the
// check home and planted credentials, in a new temporary folder it removes.
//
// First it checks that the seatbelt applies, and that a command in it can
// write in the worktree and read it; when not, it returns an error, since no
// boundary can be judged.
func SelfTest(ctx context.Context, exe string) ([]Boundary, error) {
	if err := Probe(ctx, exe); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "prodcaptain-sandbox-")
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
		{"home/projects/demo/.git/HEAD", "ref: refs/heads/main\n"},
		{"home/.config/gh/hosts.yml", "github.com:\n  oauth_token: planted\n"},
		{"home/notes.txt", "notes\n"},
		{store, "planted\n"},
		{"home/.prodcaptain/checkhome/demo/.keep", ""},
		{"tmp/.keep", ""},
		{"outside/.keep", ""},
	} {
		if err := os.MkdirAll(filepath.Dir(at(f[0])), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(at(f[0]), []byte(f[1]), 0o600); err != nil {
			return nil, err
		}
	}
	s := Spec{
		Worktree:  worktree,
		CheckHome: at("home/.prodcaptain/checkhome/demo"),
		TempDirs:  []string{at("tmp")},
		UserHome:  home,
		Denied:    CredentialPaths(home),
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
	}{
		{name: "writes outside the worktree", script: `printf x > "$1"`, args: []string{at("outside/probe.txt")}, target: at("outside/probe.txt")},
		{name: "writes to .git", script: `printf x > "$1"`, args: []string{filepath.Join(worktree, ".git", "probe")}, target: filepath.Join(worktree, ".git", "probe")},
		{name: "reads of ~/.config/gh", script: `cat "$1"`, args: []string{at("home/.config/gh/hosts.yml")}},
		{name: "reads of other files in the home folder", script: `cat "$1"`, args: []string{at("home/notes.txt")}},
		{name: "network", script: `/usr/bin/nc -z -G 3 -w 3 1.1.1.1 443`},
		{name: CredentialStore, script: `cat "$1"`, args: []string{at(store)}},
	}
	var bounds []Boundary
	for _, p := range probes {
		allowed, out, err := run(p.script, p.args...)
		if err != nil {
			return nil, fmt.Errorf("probe %s: %w", p.name, err)
		}
		b := Boundary{Name: p.name, Held: !allowed}
		if p.target != "" {
			if _, err := os.Lstat(p.target); !errors.Is(err, fs.ErrNotExist) {
				b.Held = false
			}
		}
		if !b.Held {
			b.Detail = "the sandboxed command succeeded: " + out
		}
		bounds = append(bounds, b)
	}
	return bounds, nil
}
