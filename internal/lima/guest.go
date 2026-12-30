package lima

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/gitx"
)

// manifestName is the first entry of the archive Sync sends: the paths it
// holds, each ended by a NUL. The guest moves it out of the worktree's copy.
const manifestName = ".prodcaptain-sync-manifest"

// ExitTimedOut is the exit status of a guest command that ran past its
// timeout, as timeout gives it.
const ExitTimedOut = 124

// SyncFiles are the worktree's files the guest gets: those git tracks or
// would track, never an ignored file, as a secret in .env or a build made
// for the Mac, and never git metadata. A tracked file deleted from the
// worktree is not one, nor is one whose folder is now a link: git counts it as
// deleted, and the link can lead out of the worktree.
func SyncFiles(ctx context.Context, worktree string) ([]string, error) {
	out, err := gitx.Repo{Dir: worktree}.Run(ctx, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("list the worktree's files for the VM: %w", err)
	}
	var files []string
	seen := map[string]bool{}
	for _, path := range strings.Split(out, "\x00") {
		if path == "" || seen[path] || path == manifestName || isGitPath(path) {
			continue
		}
		seen[path] = true
		linked, err := underLink(worktree, path)
		if err != nil {
			return nil, err
		}
		if linked {
			continue
		}
		info, err := os.Lstat(filepath.Join(worktree, path))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0 {
			files = append(files, path)
		}
	}
	return files, nil
}

// underLink reports whether a folder of path, under worktree, is a link.
func underLink(worktree, path string) (bool, error) {
	dir := worktree
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return true, nil
		}
	}
	return false, nil
}

// isGitPath reports whether path is in git metadata: a .git file or folder
// at any depth, as a submodule's.
func isGitPath(path string) bool {
	for _, part := range strings.Split(path, "/") {
		if part == ".git" {
			return true
		}
	}
	return false
}

// archive writes the tar archive of files, under worktree, to w: the
// manifest first, then each regular file and link. It reads them through an
// os.Root, so a folder changed into a link meanwhile can't lead it out of the
// worktree.
func archive(w io.Writer, worktree string, files []string) error {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tw := tar.NewWriter(w)
	var manifest bytes.Buffer
	for _, f := range files {
		manifest.WriteString(f)
		manifest.WriteByte(0)
	}
	if err := tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(manifest.Len()), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0)}); err != nil {
		return err
	}
	if _, err := tw.Write(manifest.Bytes()); err != nil {
		return err
	}
	for _, name := range files {
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			if link, err = root.Readlink(name); err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name, hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = name, "", "", 0, 0
		hdr.AccessTime, hdr.ChangeTime = time.Time{}, time.Time{}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := root.Open(name)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		}
	}
	return tw.Close()
}

// syncKey names the guest's list of what it last got of worktree.
func syncKey(worktree string) string {
	sum := sha256.Sum256([]byte(worktree))
	return hex.EncodeToString(sum[:8])
}

// syncState is the guest's folder of the lists of what each worktree's copy
// last got.
const syncState = `"$HOME/.cache/prodcaptain"`

// syncScript receives the archive on standard input into the worktree's
// copy at dir, then removes there each file the last sync sent and this one
// doesn't: what the worktree no longer has. What a command wrote in the
// guest stays, until cleanScript. The whole script is one function, so bash
// has read it before tar reads the archive from the same input.
func syncScript(dir string) string {
	return `prodcaptain_sync() {
set -eu
dest=` + Quote(dir) + `
state=` + syncState + `
key=` + Quote(syncKey(dir)) + `
mkdir -p "$state" "$dest"
cd "$dest"
tar -xf - --no-same-owner
mv -f ` + manifestName + ` "$state/$key.new"
if [ -e "$state/$key.list" ]; then
  comm -z -23 <(sort -z "$state/$key.list") <(sort -z "$state/$key.new") | xargs -0 -r rm -f --
fi
mv -f "$state/$key.new" "$state/$key.list"
}
prodcaptain_sync; exit $?
`
}

// cleanScript removes from the worktree's copy at dir every file, link and
// folder the last sync's list doesn't hold: what commands wrote there, and
// ignored files among it. The copy then holds the synced files alone.
func cleanScript(dir string) string {
	return `prodcaptain_clean() {
set -eu -o pipefail
export LC_ALL=C
list=` + syncState + `/` + Quote(syncKey(dir)+".list") + `
[ -e "$list" ] || { echo "the worktree's copy has no sync list" >&2; return 1; }
cd ` + Quote(dir) + `
find . -mindepth 1 ! -type d -printf '%P\0' | sort -z | comm -z -23 - <(sort -z "$list") | xargs -0 -r rm -f --
find . -mindepth 1 -depth -type d -empty -delete
}
prodcaptain_clean; exit $?
`
}

// SyncClean is Sync, then the removal from the worktree's copy of everything
// the sync didn't send: what commands wrote there, which certification never
// runs on.
func (v VM) SyncClean(ctx context.Context, worktree string, out io.Writer) error {
	if err := v.Sync(ctx, worktree, out); err != nil {
		return err
	}
	var tail bytes.Buffer
	exit, err := v.Shell(ctx, cleanScript(worktree), nil, io.MultiWriter(out, &tail))
	if err != nil {
		return err
	}
	if exit != 0 {
		return &Refusal{Reason: fmt.Sprintf("what commands wrote in the VM %s's copy of the worktree could not be removed, so certification can't run on the candidate tree alone: exit %d: %s", v.Name, exit, lastLine(tail.String())),
			Next: "remove the VM with LIMA_HOME=" + v.Home + " " + v.Limactl + " delete --force " + v.Name + " so the run creates it again, then resume this run"}
	}
	return nil
}

// diagnosisMark ends DiagnosisPrefix.
const diagnosisMark = "-diagnose-"

// DiagnosisPrefix starts the name of the folder that holds the copy of the
// worktree a diagnosis of project works on, each time another folder.
func DiagnosisPrefix(project string) string { return "prodcaptain-" + project + diagnosisMark }

// prepare makes the worktree's copy at its path in the guest, runner's. For
// a diagnosis's copy, it first removes those earlier diagnoses left beside
// it, also one that crashed: the probe refuses a guest that holds other
// folders there. The VM has one user at a time, so none is in use.
func (v VM) prepare(ctx context.Context, dir string, out io.Writer) error {
	if err := v.Root(ctx, out, "sudo", "install", "-d", "-o", runnerUser, "-g", runnerUser, dir); err != nil {
		return err
	}
	base := filepath.Base(dir)
	at := strings.LastIndex(base, diagnosisMark)
	if at < 0 || !strings.HasPrefix(base, "prodcaptain-") {
		return nil
	}
	return v.Root(ctx, out, "sudo", "find", filepath.Dir(dir), "-mindepth", "1", "-maxdepth", "1", "-type", "d",
		"-name", base[:at]+diagnosisMark+"*", "!", "-name", base, "-exec", "rm", "-rf", "--", "{}", "+")
}

// Sync sends the worktree's files (SyncFiles) to the same path in the guest.
func (v VM) Sync(ctx context.Context, worktree string, out io.Writer) error {
	files, err := SyncFiles(ctx, worktree)
	if err != nil {
		return err
	}
	r, w := io.Pipe()
	go func() { _ = w.CloseWithError(archive(w, worktree, files)) }()
	var tail bytes.Buffer
	exit, err := v.Shell(ctx, syncScript(worktree), r, io.MultiWriter(out, &tail))
	_ = r.Close()
	if err != nil {
		return err
	}
	if exit != 0 {
		return fmt.Errorf("send the worktree's files to the VM %s: exit %d: %s", v.Name, exit, lastLine(tail.String()))
	}
	return nil
}

// commandScript runs command with bash in dir, the worktree's copy, stopped
// after timeout, and killed 10 s later.
func commandScript(dir, command string, timeout time.Duration) string {
	secs := max(int(timeout/time.Second), 1)
	return "cd " + Quote(dir) + " || exit 125\nexec timeout -k 10 " + strconv.Itoa(secs) + " bash -c " + Quote(command) + "\n"
}

// Run runs command in the guest, as runner, in the worktree's copy, after
// Sync, with its output to out. A status of ExitTimedOut is a command that
// ran past timeout.
func (v VM) Run(ctx context.Context, worktree, command string, timeout time.Duration, out io.Writer) (int, error) {
	if err := v.Sync(ctx, worktree, out); err != nil {
		return -1, err
	}
	return v.Shell(ctx, commandScript(worktree, command, timeout), nil, out)
}

// unitPrefix starts the name of the systemd user unit of every service task.
const unitPrefix = "prodcaptain-task-"

// serviceScript starts command as the service unit, in dir, replacing one
// of the same name a run left.
func serviceScript(dir, unit, command string) string {
	return "cd " + Quote(dir) + " || exit 125\n" +
		"systemctl --user stop " + Quote(unit) + " 2>/dev/null || true\n" +
		"systemctl --user reset-failed " + Quote(unit) + " 2>/dev/null || true\n" +
		"exec systemd-run --user --quiet --collect --same-dir --unit=" + Quote(unit) +
		" --setenv=DOCKER_HOST=\"$DOCKER_HOST\" bash -lc " + Quote(command) + "\n"
}

// ServiceUnit is the systemd user unit of the service task id.
func ServiceUnit(id string) string { return unitPrefix + id + ".service" }

// StartService starts the service task id, command, in the guest's copy of
// the worktree after Sync. It keeps running until StopAll; its log is the
// unit's journal.
func (v VM) StartService(ctx context.Context, worktree, id, command string, out io.Writer) (int, error) {
	if err := v.Sync(ctx, worktree, out); err != nil {
		return -1, err
	}
	return v.Shell(ctx, serviceScript(worktree, ServiceUnit(id), command), nil, out)
}

// stopScript stops every service task and every container in the guest.
// The VM is the project's own, and the worktree claim makes the run its only
// user, so all of them are the run's.
const stopScript = `systemctl --user stop '` + unitPrefix + `*' 2>/dev/null || true
ids=$(docker ps -q 2>/dev/null || true)
[ -z "$ids" ] || docker stop -t 10 $ids >/dev/null
`

// StopAll stops the run's services and containers in the guest.
func (v VM) StopAll(ctx context.Context, out io.Writer) error {
	exit, err := v.Shell(ctx, stopScript, nil, out)
	if err == nil && exit != 0 {
		err = fmt.Errorf("stop the services in the VM %s: exit %d", v.Name, exit)
	}
	return err
}

// copyScript writes the tar archive of paths, those that exist, under dir to
// standard output.
func copyScript(dir string, paths []string) string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = Quote(p)
	}
	return "cd " + Quote(dir) + " || exit 125\nexec tar -cf - --ignore-failed-read -- " + strings.Join(quoted, " ") + " 2>/dev/null\n"
}

// CopyOut copies paths, relative to the worktree's copy in the guest, into
// dest, keeping their relative paths, and returns the files it wrote. Only
// regular files and folders inside dest are written; any other entry is
// skipped.
func (v VM) CopyOut(ctx context.Context, worktree string, paths []string, dest string) ([]string, error) {
	r, w := io.Pipe()
	type done struct {
		files []string
		err   error
	}
	result := make(chan done, 1)
	go func() {
		files, err := Extract(r, dest)
		_, _ = io.Copy(io.Discard, r)
		result <- done{files, err}
	}()
	var stderr bytes.Buffer
	exit, err := v.shell(ctx, copyScript(worktree, paths), nil, w, &stderr)
	_ = w.Close()
	got := <-result
	switch {
	case err != nil:
		return nil, err
	case got.err != nil:
		return nil, got.err
	case exit != 0 && exit != 2:
		// 2: some path was missing, which leaves it out.
		return nil, fmt.Errorf("copy the artifacts out of the VM %s: exit %d: %s", v.Name, exit, lastLine(stderr.String()))
	}
	return got.files, nil
}

// Extract writes the regular files and folders of the tar archive r under
// dest, refusing any entry whose path leaves it, and returns the files'
// paths, relative to dest.
func Extract(r io.Reader, dest string) ([]string, error) {
	tr := tar.NewReader(r)
	var files []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return files, fmt.Errorf("read the artifacts: %w", err)
		}
		name := filepath.Clean(filepath.FromSlash(hdr.Name))
		if !filepath.IsLocal(name) {
			return files, fmt.Errorf("the artifact %q is not inside the worktree", hdr.Name)
		}
		path := filepath.Join(dest, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o700); err != nil {
				return files, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return files, err
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- inside the record's folder
			if err != nil {
				return files, err
			}
			_, err = io.Copy(f, tr)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return files, err
			}
			files = append(files, filepath.ToSlash(name))
		}
	}
}
