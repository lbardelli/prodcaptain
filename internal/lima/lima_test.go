package lima

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/lima/limatest"
	"prodcaptain/internal/profile"
)

// The stub's guest tries no port, and a check's own sandbox may refuse to
// open one: the probe's port is a stand-in.
func init() { UseProbeListener(limatest.NoPort) }

// runtimeWorld is a run of the project demo, with a worktree of one commit,
// whose limactl is the recording stub.
type runtimeWorld struct {
	stub     *limatest.Stub
	vm       VM
	runDir   string
	worktree string
	home     string
}

func newWorld(t *testing.T) runtimeWorld {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(root, "projects", "demo")
	gittest.Git(t, "", "init", "-q", "-b", "main", worktree)
	write(t, filepath.Join(worktree, "README.md"), "readme\n")
	gittest.Git(t, worktree, "add", "README.md")
	gittest.Git(t, worktree, "commit", "-q", "-m", "first")
	stub := limatest.New(t, InstanceName("demo"))
	vars := map[string]string{EnvLimactl: stub.Path, "PATH": os.Getenv("PATH"), "HOME": root}
	vm, err := New(filepath.Join(root, ".prodcaptain"), "demo", func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(root, ".prodcaptain", "runs", "demo", "run-1")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return runtimeWorld{stub: stub, vm: vm, runDir: runDir, worktree: worktree, home: root}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (w runtimeWorld) session(rt profile.Runtime) *Session {
	return Open(w.runDir, w.worktree, w.home, w.vm, rt)
}

// indexOf is the index of the first call that starts with prefix, -1 for
// none.
func indexOf(calls []string, prefix string) int {
	return slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, prefix) })
}

// A run's first use of a VM that doesn't exist records the start in
// runtime.json before it is made, creates the VM with the network on, pulls
// the probe's image, restarts it with the network off as the runtime says,
// and probes it; the run then reuses it. Cleanup stops the services and the
// VM, and forgets the record.
func TestEnsureCreatesProbesAndCleanupStops(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	s := w.session(profile.Runtime{Kind: profile.RuntimeLima})
	if err := s.Ensure(context.Background(), io.Discard); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	calls := w.stub.Calls(t)
	create, edit, restart := indexOf(calls, "start --tty=false --name=prodcaptain-demo "), indexOf(calls, `edit --tty=false --set .param.network="off"`), indexOf(calls, "start --tty=false prodcaptain-demo")
	if create < 0 || edit < create || restart < edit || indexOf(calls, "stop prodcaptain-demo") < create {
		t.Errorf("calls = %q; want the VM created, stopped, its network turned off, then started", calls)
	}
	if guest := w.stub.Guest(t); !slices.Equal(guest, []string{"pull", "probe"}) {
		t.Errorf("the guest got %q; want the probe's image pulled while the network was on, then the probe", guest)
	}
	rec, found, err := ReadRecord(w.runDir)
	if err != nil || !found || !rec.Started || rec.Instance != "prodcaptain-demo" || rec.Limactl != w.stub.Path {
		t.Fatalf("runtime.json = %+v, %t, %v; want the start recorded", rec, found, err)
	}

	// Reused: the VM runs, so nothing starts again, and the probe doesn't
	// run again either.
	before := len(w.stub.Calls(t))
	if exit, err := s.Run(context.Background(), "echo hello > guest.txt", 0, io.Discard); err != nil || exit != 0 {
		t.Fatalf("Run = %d, %v; want 0", exit, err)
	}
	if indexOf(w.stub.Calls(t)[before:], "start") >= 0 {
		t.Errorf("the second use started the VM again: %q", w.stub.Calls(t)[before:])
	}
	if guest := w.stub.Guest(t); !slices.Equal(guest, []string{"pull", "probe", "sync", "command"}) {
		t.Errorf("the guest got %q; want the worktree synced before the command", guest)
	}

	if err := Cleanup(context.Background(), w.runDir, io.Discard); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if guest := w.stub.Guest(t); guest[len(guest)-1] != "stop-all" || w.stub.State(t) != StatusStopped {
		t.Errorf("after cleanup the guest got %q and the VM is %q; want the services stopped, then the VM", guest, w.stub.State(t))
	}
	if _, found, _ := ReadRecord(w.runDir); found {
		t.Error("runtime.json is still there after the cleanup")
	}
	// A second cleanup has no record, and runs no limactl.
	n := len(w.stub.Calls(t))
	if err := Cleanup(context.Background(), w.runDir, io.Discard); err != nil || len(w.stub.Calls(t)) != n {
		t.Errorf("a second cleanup: %v, %d new calls; want none", err, len(w.stub.Calls(t))-n)
	}
}

// A run with no runtime.json starts no limactl in its cleanup, and a record
// of a VM the run found running, so didn't start, stops nothing.
func TestCleanupTouchesOnlyWhatTheRunStarted(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := Cleanup(context.Background(), w.runDir, io.Discard); err != nil || len(w.stub.Calls(t)) != 0 {
		t.Errorf("no record: %v, calls %q; want no limactl", err, w.stub.Calls(t))
	}
	w.stub.SetState(t, StatusRunning)
	if err := writeRecord(w.runDir, Record{Limactl: w.stub.Path, LimaHome: w.vm.Home, Instance: w.vm.Name}); err != nil {
		t.Fatal(err)
	}
	if err := Cleanup(context.Background(), w.runDir, io.Discard); err != nil || w.stub.State(t) != StatusRunning || len(w.stub.Calls(t)) != 0 {
		t.Errorf("a VM the run didn't start: %v, it is %q, calls %q; want it left running, untouched", err, w.stub.State(t), w.stub.Calls(t))
	}
}

// A VM that runs when the run first needs it is another run's, or a crashed
// one's: it is refused, with the command that stops it, and not used.
func TestEnsureRefusesARunningVMItDidNotStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.stub.SetState(t, StatusRunning)
	err := w.session(profile.Runtime{Kind: profile.RuntimeLima}).Ensure(context.Background(), io.Discard)
	var ref *Refusal
	if !errors.As(err, &ref) || !strings.Contains(ref.Reason, "didn't start") || !strings.Contains(ref.Next, "stop prodcaptain-demo") {
		t.Fatalf("Ensure = %v; want a refusal naming how to stop the VM", err)
	}
	if guest := w.stub.Guest(t); len(guest) != 0 {
		t.Errorf("the guest got %q; want nothing sent to a VM the run didn't start", guest)
	}
	// Once it is stopped, as the next action says, the run starts it.
	w.stub.SetState(t, StatusStopped)
	if err := w.session(profile.Runtime{Kind: profile.RuntimeLima, Network: true}).Ensure(context.Background(), io.Discard); err != nil {
		t.Fatalf("after the VM stopped: %v; want it started", err)
	}
	if calls := w.stub.Calls(t); indexOf(calls, `edit --tty=false --set .param.network="on"`) < 0 {
		t.Errorf("calls = %q; want the network set on, as the runtime says", calls)
	}
}

// A failed probe refuses the runtime, with a next action, and stops the VM;
// once it passes, the VM is used.
func TestFailedProbeRefusesTheRuntime(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.stub.SetState(t, StatusStopped)
	w.stub.FailProbe(t)
	s := w.session(profile.Runtime{Kind: profile.RuntimeLima})
	err := s.Ensure(context.Background(), io.Discard)
	var ref *Refusal
	if !errors.As(err, &ref) || !strings.Contains(ref.Reason, "container mac: reached") || !strings.Contains(ref.Next, "delete --force prodcaptain-demo") {
		t.Fatalf("Ensure = %v; want the probe's failure, and how to make the VM again", err)
	}
	if w.stub.State(t) != StatusStopped {
		t.Errorf("the VM is %q after the failed probe; want it stopped", w.stub.State(t))
	}
	if exit, err := s.Run(context.Background(), "true", 0, io.Discard); !errors.As(err, &ref) || exit != -1 {
		t.Errorf("Run after a failed probe = %d, %v; want the refusal again", exit, err)
	}
	if guest := w.stub.Guest(t); slices.Contains(guest, "command") {
		t.Errorf("the guest ran a command although the probe failed: %q", guest)
	}
	if err := os.Remove(filepath.Join(w.stub.Dir, "probe-fail")); err != nil {
		t.Fatal(err)
	}
	if err := s.Ensure(context.Background(), io.Discard); err != nil {
		t.Errorf("once the probe passes: %v; want the VM used", err)
	}
}

// A Lima older than the minimum is refused, with brew as the fix.
func TestOldLimaRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.stub.SetVersion(t, "1.9.0")
	err := w.session(profile.Runtime{Kind: profile.RuntimeLima}).Ensure(context.Background(), io.Discard)
	var ref *Refusal
	if !errors.As(err, &ref) || !strings.Contains(ref.Reason, "1.9.0 is older than") || !strings.Contains(ref.Next, "brew install lima") {
		t.Fatalf("Ensure = %v; want the old Lima refused with brew install lima", err)
	}
	if n := strings.Count(ref.Error(), InstallFix); n != 1 {
		t.Errorf("the refusal gives its next action %d times, want once: %v", n, ref)
	}
	if !AtLeast("2.3.2", "2.3.2") || !AtLeast("2.10.0", "2.3.2") || AtLeast("2.3.1", "2.3.2") {
		t.Error("AtLeast compares versions wrongly")
	}
	if _, err := Find(func(string) string { return "" }); !errors.Is(err, ErrNotFound) {
		t.Errorf("Find with no PATH = %v; want ErrNotFound", err)
	}
}

// The guest gets the files git tracks or would track, never git metadata or
// an ignored file, with the manifest first, which tells the guest what to
// remove next time.
func TestSyncSendsOnlyTheWorktreesFiles(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	write(t, filepath.Join(w.worktree, ".gitignore"), ".env\nbuild/\n")
	write(t, filepath.Join(w.worktree, ".env"), "SECRET=1\n")
	write(t, filepath.Join(w.worktree, "build", "app"), "mac binary\n")
	write(t, filepath.Join(w.worktree, "src", "new.go"), "package src\n")
	files, err := SyncFiles(context.Background(), w.worktree)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	if want := []string{".gitignore", "README.md", "src/new.go"}; !slices.Equal(files, want) {
		t.Errorf("SyncFiles = %q; want %q", files, want)
	}
	var b bytes.Buffer
	if err := archive(&b, w.worktree, files); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&b)
	var names []string
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, hdr.Name)
		if hdr.Name == manifestName {
			data, _ := io.ReadAll(tr)
			if got := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"); !slices.Equal(got, files) {
				t.Errorf("manifest = %q; want %q", got, files)
			}
		}
	}
	if len(names) == 0 || names[0] != manifestName || len(names) != len(files)+1 {
		t.Errorf("archive = %q; want the manifest, then each file", names)
	}
	if script := syncScript(w.worktree); !strings.Contains(script, "comm -z -23") || !strings.HasSuffix(script, "prodcaptain_sync; exit $?\n") {
		t.Errorf("the sync script doesn't remove what the worktree no longer has, or isn't one function:\n%s", script)
	}
	// Certification's clean removes, against the same list, every file and
	// folder the sync didn't send.
	clean := cleanScript(w.worktree)
	for _, want := range []string{`"$HOME/.cache/prodcaptain"/'` + syncKey(w.worktree) + ".list'", "comm -z -23 - <(sort -z \"$list\")", "-type d -empty -delete", "prodcaptain_clean; exit $?\n"} {
		if !strings.Contains(clean, want) {
			t.Errorf("the clean script lacks %q:\n%s", want, clean)
		}
	}
}

// An artifact whose path leaves the record's folder is refused.
func TestExtractRefusesAPathOutside(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, name := range []string{"shots/map.png", "../escape.txt"} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: 2, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	files, err := Extract(&b, dest)
	if err == nil || !strings.Contains(err.Error(), "not inside") || !slices.Equal(files, []string{"shots/map.png"}) {
		t.Errorf("Extract = %q, %v; want the first file, then a refusal", files, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "escape.txt")); err == nil {
		t.Error("the escaping entry was written")
	}
}

// The probe's output: each check it doesn't report ok is a failure, one
// that reports nothing among them, and the network checks only with the
// network off.
func TestProbeResults(t *testing.T) {
	t.Parallel()
	var lines []string
	for _, c := range probeChecks["guest"] {
		lines = append(lines, "probe guest "+c+" ok")
	}
	for _, c := range probeChecks["container"] {
		lines = append(lines, "probe container "+c+" ok")
	}
	all := strings.Join(lines, "\n")
	if got := ProbeResults(all, true); len(got) != 0 {
		t.Errorf("with the network on: %q; want no failure", got)
	}
	got := ProbeResults(all+"\nprobe guest internet FAIL reached 1.1.1.1:443\n", false)
	if !slices.Contains(got, "guest internet: reached 1.1.1.1:443") || !slices.Contains(got, "container dns: reported nothing") {
		t.Errorf("with the network off: %q; want the internet reached and the unreported DNS checks as failures", got)
	}
	script := probeScript("/w", "/Users/op", 4242, false)
	for _, want := range []string{"/dev/tcp/$mac/$port", "port=4242", "net=off", "sudo -n true", `-v "$dir:$dir:ro"`} {
		if !strings.Contains(script, want) {
			t.Errorf("the probe script lacks %q", want)
		}
	}
}

// The VM's settings are the proof's: no mount, no SSH key, every port
// ignored, the firewall that rejects the Mac and, with the network off, DNS,
// and Docker Engine installed at the proof's version, checked at each start.
func TestSettings(t *testing.T) {
	t.Parallel()
	got := Settings(profile.Runtime{Kind: profile.RuntimeLima, CPUs: 2}, false)
	for _, want := range []string{"mounts: []", "loadDotSSHPubKeys: false", "ignore: true", `param: {network: "off", internal_netplanOptional: "true"}`, `digest: "` + agentcli.GuestImageDigest + `"`, "cpus: 2", "memory: 8GiB",
		"disk: 60GiB", "th dport 53 $dns", "minimumLimaVersion: 2.3.2", "dockerd-rootless-setuptool.sh install",
		"https://get.docker.com | VERSION=29.10.2 sh", `[[ "$(docker --version)" == "Docker version 29.10.2, "* ]]`, `[[ "$(dockerd --version)" == "Docker version 29.10.2, "* ]]`} {
		if !strings.Contains(got, want) {
			t.Errorf("the settings lack %q", want)
		}
	}
}

// A tracked folder changed into a link never sends what it leads to.
func TestSyncNeverFollowsALinkedFolder(t *testing.T) {
	t.Parallel()
	worktree, outside := t.TempDir(), t.TempDir()
	for _, f := range []string{filepath.Join(worktree, "conf", "a.txt"), filepath.Join(outside, "a.txt")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("text of "+f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		if _, err := (gitx.Repo{Dir: worktree}).Run(t.Context(), args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(filepath.Join(worktree, "conf"), filepath.Join(t.TempDir(), "conf")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(worktree, "conf")); err != nil {
		t.Fatal(err)
	}
	files, err := SyncFiles(t.Context(), worktree)
	if err != nil || !slices.Equal(files, []string{"conf"}) {
		t.Fatalf("SyncFiles = %q, %v; want the link alone", files, err)
	}
	// A folder changed into a link after the files were listed.
	if err := archive(io.Discard, worktree, []string{"conf/a.txt"}); err == nil {
		t.Fatal("archive read a file outside the worktree")
	}
}
