package extension

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCode is a code command in its own folder that records its arguments
// in args and copies the file it is given to installed, then exits with
// code.
func fakeCode(t *testing.T, exit string) (code, args, installed string) {
	t.Helper()
	dir := t.TempDir()
	code = filepath.Join(dir, "code")
	args = filepath.Join(dir, "args")
	installed = filepath.Join(dir, "installed.vsix")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args + "'\ncp \"$2\" '" + installed + "'\necho 'code says hello'\nexit " + exit + "\n"
	if err := os.WriteFile(code, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return code, args, installed
}

func refusal(t *testing.T, err error, want string) *Refusal {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) || !strings.Contains(r.Message, want) {
		t.Fatalf("got %v, want a refusal saying %q", err, want)
	}
	return r
}

// Install hands code a .vsix file holding exactly the embedded bytes, with
// --force, and removes the file afterwards.
func TestInstallHandsTheVSIXToCode(t *testing.T) {
	t.Parallel()
	code, args, installed := fakeCode(t, "0")
	tmp := t.TempDir()
	if err := Install(context.Background(), []byte("the vsix"), code, tmp); err != nil {
		t.Fatalf("install: %v", err)
	}
	if got, err := os.ReadFile(installed); err != nil || string(got) != "the vsix" {
		t.Errorf("code got %q (%v), want the embedded bytes", got, err)
	}
	got, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	if len(lines) != 3 || lines[0] != "--install-extension" || !strings.HasSuffix(lines[1], ".vsix") || filepath.Dir(lines[1]) != tmp || lines[2] != "--force" {
		t.Errorf("code ran with %q, want --install-extension <a .vsix in %s> --force", lines, tmp)
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Errorf("the temporary folder still holds %d entries, want the VSIX removed", len(entries))
	}
}

// A build without the release tag carries no VSIX: install refuses, runs
// nothing and names the checkout's install as the way.
func TestInstallRefusesWithoutEmbeddedVSIX(t *testing.T) {
	t.Parallel()
	code, args, _ := fakeCode(t, "0")
	r := refusal(t, Install(context.Background(), nil, code, t.TempDir()), "source build")
	if r.Next != SourceBuild {
		t.Errorf("next is %q, want %q", r.Next, SourceBuild)
	}
	if _, err := os.Stat(args); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("code ran on a refusal (stat: %v)", err)
	}
}

// Without code on PATH install refuses; following its next action, with
// code then found, it installs.
func TestInstallRefusesWithoutCode(t *testing.T) {
	t.Parallel()
	r := refusal(t, Install(context.Background(), []byte("vsix"), "", t.TempDir()), "not on PATH")
	if r.Next != NoCode {
		t.Errorf("next is %q, want %q", r.Next, NoCode)
	}
	code, _, _ := fakeCode(t, "0")
	if err := Install(context.Background(), []byte("vsix"), code, t.TempDir()); err != nil {
		t.Errorf("install once code is found: %v", err)
	}
}

// A failing code command is a refusal that shows what code said, and the
// temporary file is still removed.
func TestInstallReportsCodeFailure(t *testing.T) {
	t.Parallel()
	code, _, _ := fakeCode(t, "3")
	tmp := t.TempDir()
	refusal(t, Install(context.Background(), []byte("vsix"), code, tmp), "code says hello")
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Errorf("the temporary folder still holds %d entries after a failure", len(entries))
	}
}
