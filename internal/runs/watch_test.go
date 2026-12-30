package runs

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/profile"
)

// watchParentEnv makes the test binary start `prodcaptain watch --json` with
// fd 3 as its stdin and fd 4 as its stdout, and print its PID: the parent of
// a watch that dies. Its value says what the parent does then: "wait" to be
// killed, or "exit" at once, before watch may have looked at its parent.
const watchParentEnv = "PRODCAPTAIN_TEST_WATCH_PARENT"

// watchParent is the test binary as watchParentEnv makes it.
func watchParent(then string) int {
	self, err := os.Executable()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	cmd := exec.Command(self, "watch", "--json")
	cmd.Env = append(os.Environ(), CLIEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.NewFile(3, "stdin"), os.NewFile(4, "stdout"), os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Println(err)
		return 1
	}
	fmt.Println(cmd.Process.Pid)
	if then != "exit" {
		time.Sleep(time.Hour)
	}
	return 0
}

// watching is a Watch running in this process, looking far more often than
// the CLI's does.
type watching struct {
	lines         chan watchLine
	folders, logs atomic.Int64 // the looks Watch has ended
	// reused makes Watch see every PID as taken by another process: the real
	// start time of the process, changed. A test can't make the system give a
	// dead driver's PID to a new process.
	reused atomic.Bool
	stdin  *io.PipeWriter
	done   chan error
}

func startWatch(t *testing.T, home string) *watching {
	t.Helper()
	w := &watching{lines: make(chan watchLine, 1000), done: make(chan error, 1)}
	stdin, in := io.Pipe()
	out, written := io.Pipe()
	w.stdin = in
	go func() {
		s := bufio.NewScanner(out)
		s.Buffer(nil, 1<<20)
		for s.Scan() {
			var l watchLine
			if err := json.Unmarshal(s.Bytes(), &l); err != nil || l.V != 1 {
				l = watchLine{Type: "not a watch line: " + s.Text()}
			}
			w.lines <- l
		}
	}()
	looked := func(folders bool) {
		if folders {
			w.folders.Add(1)
		} else {
			w.logs.Add(1)
		}
	}
	started := func(pid int) (string, error) {
		s, err := interactive.ReadProcessIdentity(pid)
		if w.reused.Load() {
			s += "-reused"
		}
		return s, err
	}
	go func() {
		w.done <- Watch(WatchOptions{Home: home, Version: 1, Out: written, Stdin: stdin,
			runsEvery: 20 * time.Millisecond, eventsEvery: 5 * time.Millisecond, looked: looked, started: started})
		_ = written.Close()
	}()
	t.Cleanup(func() {
		_ = in.Close()
		select {
		case <-w.done:
		case <-time.After(watchDeadline):
			t.Errorf("watch did not end in %v after its stdin closed", watchDeadline)
		}
	})
	// Watch's first line says it has noted what is there.
	if l := w.next(t, "watch's first line"); l.Type != WatchRunsChanged {
		t.Fatalf("watch's first line is %+v; want runs_changed", l)
	}
	return w
}

// settle waits until Watch has looked at the folders and at the logs twice
// more, so what was on disk before has been reported. It fails at the
// deadline of the helper that called it.
func (w *watching) settle(t *testing.T, deadline time.Time, after string) {
	t.Helper()
	folders, logs := w.folders.Load(), w.logs.Load()
	for w.folders.Load() < folders+2 || w.logs.Load() < logs+2 {
		if time.Now().After(deadline) {
			t.Fatalf("after %s, watch did not look again in %v", after, watchDeadline)
		}
		time.Sleep(time.Millisecond)
	}
}

// next is the next line Watch writes that is not of a kind skipped.
func (w *watching) next(t *testing.T, what string, skipped ...string) watchLine {
	t.Helper()
	return w.nextBy(t, time.Now().Add(watchDeadline), what, skipped...)
}

// nextBy is next, failing at the deadline of the helper that called it.
func (w *watching) nextBy(t *testing.T, deadline time.Time, what string, skipped ...string) watchLine {
	t.Helper()
	timeout := time.After(time.Until(deadline))
	for {
		select {
		case l := <-w.lines:
			if !slices.Contains(skipped, l.Type) {
				return l
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// only checks that Watch writes nothing more but lines of the kinds allowed,
// until it has looked again without writing any: a change may take several
// looks to settle, each reported.
func (w *watching) only(t *testing.T, after string, allowed ...string) {
	t.Helper()
	w.onlyBy(t, time.Now().Add(watchDeadline), after, allowed...)
}

// onlyBy is only, failing at the deadline of the helper that called it, even
// while watch keeps writing.
func (w *watching) onlyBy(t *testing.T, deadline time.Time, after string, allowed ...string) {
	t.Helper()
	for {
		w.settle(t, deadline, after)
		wrote := false
		for drained := false; !drained; {
			if time.Now().After(deadline) {
				t.Fatalf("after %s, watch kept writing for %v", after, watchDeadline)
			}
			select {
			case l := <-w.lines:
				if !slices.Contains(allowed, l.Type) {
					t.Fatalf("after %s, watch wrote %+v; want only %v", after, l, allowed)
				}
				wrote = true
			default:
				drained = true
			}
		}
		if !wrote {
			return
		}
	}
}

// quiet checks that Watch writes nothing more.
func (w *watching) quiet(t *testing.T, after string) { t.Helper(); w.only(t, after) }

// changed waits for a line of kind after what was done, and then for nothing
// else but the events the change appended.
func (w *watching) changed(t *testing.T, kind, after string) {
	t.Helper()
	deadline := time.Now().Add(watchDeadline)
	if l := w.nextBy(t, deadline, kind+" after "+after, WatchRunEvent); l.Type != kind {
		t.Fatalf("after %s, watch wrote %+v; want %s", after, l, kind)
	}
	w.onlyBy(t, deadline, after, kind, WatchRunEvent)
}

// events collects the run events Watch writes for each run until each run's
// events are what its log holds, and fails on any other line.
func (w *watching) events(t *testing.T, logs map[string]string, got map[string][]string) {
	t.Helper()
	ids := map[string]string{} // run ID -> folder
	for dir := range logs {
		r, err := ReadRun(dir)
		if err != nil {
			t.Fatal(err)
		}
		ids[r.ID] = dir
	}
	deadline := time.Now().Add(watchDeadline)
	for {
		done := true
		for dir, want := range logs {
			if strings.Join(got[dir], "") != want {
				done = false
			}
		}
		if done {
			return
		}
		if time.Now().After(deadline) {
			counts := map[string]string{}
			for dir, want := range logs {
				counts[filepath.Base(dir)] = fmt.Sprintf("%d of %d", len(got[dir]), strings.Count(want, "\n"))
			}
			t.Fatalf("after %v, watch had not written each run's events as its log has them (events written, of the log's): %v", watchDeadline, counts)
		}
		l := w.nextBy(t, deadline, "the runs' events")
		switch dir, ok := ids[l.RunID]; {
		case l.Type == WatchRunsChanged:
		case l.Type != WatchRunEvent || !ok:
			t.Fatalf("watch wrote %+v; want an event of %v", l, ids)
		default:
			got[dir] = append(got[dir], string(l.Event)+"\n")
		}
	}
}

func readLog(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, audit.EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func appendLog(t *testing.T, dir, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, audit.EventsFile), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// gated is a run of the gate flow with its own gate and output, in f's home.
func (f fixture) gated(t *testing.T, name string) (dir, gate string) {
	t.Helper()
	files := t.TempDir()
	gate = filepath.Join(files, "gate")
	return f.create(t, gateFlow(name), map[string]string{"gate": gate, "out": filepath.Join(files, "out")}), gate
}

// ADR-006: runs_changed when a run is created, changes status, loses its
// driver, is abandoned or is removed; nothing while nothing changes.
func TestWatchRunsChanged(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	w := startWatch(t, f.home) // the home doesn't exist yet
	w.quiet(t, "start")

	dir, gate := f.gated(t, "a")
	w.changed(t, WatchRunsChanged, "a run was created")
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	w.changed(t, WatchRunsChanged, "the run parked")
	w.quiet(t, "the run parked")

	// A driver that dies changes nothing on disk.
	long := f.create(t, `name: flow
params:
  - name: gate
  - name: out
steps:
  - id: long
    command: "[ -f {{gate}} ] || sleep 60"
`, nil)
	w.changed(t, WatchRunsChanged, "a second run was created")
	info, err = Launch(long, LaunchOptions{})
	wantStatus(t, info, err, Running)
	waitFor(t, "the step's group to be recorded", func() bool { return len(lifecycle(t, long).Groups) == 1 })
	group := lifecycle(t, long).Groups[0]
	t.Cleanup(func() { _ = syscall.Kill(-group.PGID, syscall.SIGKILL) })
	w.changed(t, WatchRunsChanged, "the driver started")
	// The driver's PID is alive at both looks, but is another process's at the
	// second: the driver died between them.
	w.reused.Store(true)
	w.changed(t, WatchRunsChanged, "another process took the driver's PID")
	if err := syscall.Kill(info.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchRunsChanged, "the driver died")
	info, err = Status(long)
	wantStatus(t, info, err, Interrupted)

	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Resume(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	w.changed(t, WatchRunsChanged, "the run completed")
	if _, err := Abandon(long); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchRunsChanged, "a run was abandoned")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchRunsChanged, "a run was removed")
	w.quiet(t, "a run was removed")
}

// ADR-006: watch's first line, one runs_changed, comes once it has noted what
// is there, so the extension reads then. What was there is not reported
// again, and a change made right after that line is, with no retry.
func TestWatchFirstLineSaysItHasLooked(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.gated(t, "before")
	w := startWatch(t, f.home) // reads and checks the first line
	w.quiet(t, "its first line")
	f.gated(t, "after")
	w.changed(t, WatchRunsChanged, "a run was created right after the first line")
	w.quiet(t, "the run was created")
}

// ADR-006: a run_event for each event a run that has not ended appends, in
// its order, as the log has it; the events already there when watch starts,
// and those of an ended run, are not reported; a line is reported once whole.
func TestWatchTailsEveryUnendedRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before, gate := f.gated(t, "before")
	info, err := Launch(before, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	ended, endedGate := f.gated(t, "ended")
	if err := os.WriteFile(endedGate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Launch(ended, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	had := readLog(t, before)
	// Two runs whose logs can't be read when watch starts, each with a line
	// its driver is still writing. One ends before its log can be read.
	blind, _ := f.gated(t, "blind")
	blindEnded, _ := f.gated(t, "blind-ended")
	for _, dir := range []string{blind, blindEnded} {
		info, err = Launch(dir, LaunchOptions{Wait: true})
		wantStatus(t, info, err, string(model.ParkBlocked))
		appendLog(t, dir, `{"seq":1002,`)
		if err := os.Chmod(filepath.Join(dir, audit.EventsFile), 0o200); err != nil {
			t.Fatal(err)
		}
	}

	w := startWatch(t, f.home)
	w.quiet(t, "start")

	// Once a log can be read, the events it had before watch started are not
	// reported; those logged since are, though it couldn't be read then.
	for _, dir := range []string{blind, blindEnded} {
		appendLog(t, dir, `"type":"finished"}`+"\n"+`{"seq":1003,"type":"unread"}`+"\n")
		if dir == blindEnded {
			if err := runlock.Close(dir); err != nil {
				t.Fatal(err)
			}
		}
		w.only(t, "a log watch can't read grew", WatchRunsChanged)
		if err := os.Chmod(filepath.Join(dir, audit.EventsFile), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`{"seq":1002,"type":"finished"}`, `{"seq":1003,"type":"unread"}`} {
			if l := w.next(t, "event "+want); l.Type != WatchRunEvent || string(l.Event) != want {
				t.Fatalf("watch wrote %+v; want event %s, logged since it started", l, want)
			}
		}
		w.quiet(t, "the log became readable")
	}
	appendLog(t, blind, `{"seq":1004,"type":"since"}`+"\n")
	if l := w.next(t, "the event logged since"); l.Type != WatchRunEvent || string(l.Event) != `{"seq":1004,"type":"since"}` {
		t.Fatalf("watch wrote %+v; want only the event logged since its log could be read", l)
	}
	w.quiet(t, "the event logged since")

	// Two runs at once: one that was there, and one created since, whose
	// whole log is reported.
	after, _ := f.gated(t, "after")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	beforeDone := make(chan error, 1)
	go func() {
		info, err := Resume(before, LaunchOptions{Wait: true})
		wantStatusErr(info, err, Completed, beforeDone)
	}()
	info, err = Launch(after, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	if err := <-beforeDone; err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	w.events(t, map[string]string{before: strings.TrimPrefix(readLog(t, before), had), after: readLog(t, after)}, got)
	if len(got[before]) == 0 || len(got[after]) == 0 {
		t.Fatalf("events %v; want some of each run", got)
	}
	for _, line := range got[after] {
		var e struct {
			Seq  int64  `json:"seq"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil || e.Seq == 0 || e.Type == "" {
			t.Errorf("event %q is not the log's line: %v", line, err)
		}
	}
	w.only(t, "the runs' events", WatchRunsChanged)

	// The completed runs are ended: what their logs get is not reported.
	appendLog(t, before, `{"seq":1000,"type":"late"}`+"\n")
	appendLog(t, ended, `{"seq":1000,"type":"late"}`+"\n")
	w.quiet(t, "an ended run's log grew")

	// A line is reported once whole; a line that isn't JSON is not.
	appendLog(t, after, `{"seq":1000,`)
	w.quiet(t, "half a line")
	appendLog(t, after, `"type":"whole"}`+"\nnot json\n")
	if l := w.next(t, "the whole line"); l.Type != WatchRunEvent || string(l.Event) != `{"seq":1000,"type":"whole"}` {
		t.Fatalf("watch wrote %+v; want the whole line as an event", l)
	}
	w.quiet(t, "a line that isn't JSON")

	// A log that can't be read when the run ends is read at a later look:
	// its last events are still reported.
	log := filepath.Join(after, audit.EventsFile)
	if err := os.Chmod(log, 0o200); err != nil {
		t.Fatal(err)
	}
	appendLog(t, after, `{"seq":1001,"type":"last"}`+"\n")
	if err := runlock.Close(after); err != nil {
		t.Fatal(err)
	}
	w.only(t, "the run ended with a log watch can't read", WatchRunsChanged)
	if err := os.Chmod(log, 0o600); err != nil {
		t.Fatal(err)
	}
	if l := w.next(t, "the event logged as the run ended", WatchRunsChanged); l.Type != WatchRunEvent || string(l.Event) != `{"seq":1001,"type":"last"}` {
		t.Fatalf("watch wrote %+v; want the event logged as the run ended", l)
	}
	w.quiet(t, "the ended run's last event")
}

func wantStatusErr(info Info, err error, status string, done chan<- error) {
	if err == nil && info.Status != status {
		err = fmt.Errorf("status %q, want %q", info.Status, status)
	}
	done <- err
}

// ADR-006: config_changed when the settings file is created, changed or
// removed, and not when another file of the home changes.
func TestWatchConfigChanged(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	w := startWatch(t, home)
	w.quiet(t, "start")
	if err := profile.Set(home, "roles.implementer.effort", "high"); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchConfigChanged, "the settings were created")
	if err := profile.Set(home, "roles.implementer.effort", "low"); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchConfigChanged, "a setting changed")
	if err := os.WriteFile(filepath.Join(home, "other.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.quiet(t, "another file changed")
	if err := os.Remove(profile.SettingsPath(home)); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchConfigChanged, "the settings were removed")

	// Settings kept elsewhere, with config.json a link to them, are read
	// through the link: an edit of the file it names changes them.
	target := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, profile.SettingsPath(home)); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchConfigChanged, "the settings became a link")
	if err := os.WriteFile(target, []byte(`{"roles": {"implementer": {"effort": "high"}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchConfigChanged, "the linked settings were edited")
}

// #350: setup_changed when a project's setup file, or the record of a
// diagnosis or fix at work, is created, changed or removed, so the setup
// view shows which check it is on; not for their locks.
func TestWatchSetupChanged(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	setup := filepath.Join(home, "setup")
	working := filepath.Join(setup, "working")
	if err := os.MkdirAll(working, 0o700); err != nil {
		t.Fatal(err)
	}
	w := startWatch(t, home)
	w.quiet(t, "start")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(setup, "demo.json"), `{"version": 1, "requirements": []}`)
	w.changed(t, WatchSetupChanged, "a setup file was created")
	write(filepath.Join(working, "demo.json"), `{"form": "diagnose", "check": "unit"}`)
	w.changed(t, WatchSetupChanged, "a diagnosis started")
	write(filepath.Join(working, "demo.json"), `{"form": "diagnose", "check": "integration-tests"}`)
	w.changed(t, WatchSetupChanged, "the diagnosis moved on to another check")
	write(filepath.Join(working, "demo.json.lock"), "")
	write(filepath.Join(setup, "demo.json.lock"), "")
	w.quiet(t, "a lock was taken")
	if err := os.Remove(filepath.Join(working, "demo.json")); err != nil {
		t.Fatal(err)
	}
	w.changed(t, WatchSetupChanged, "the diagnosis ended")
}

// watchDeadline bounds each wait on a watch process, so a test that watch
// fails ends with a message instead of hanging.
const watchDeadline = 20 * time.Second

// outputLines are the lines of a process's output, as it writes them. The
// channel closes when the output ends.
func outputLines(r io.ReadCloser) <-chan string {
	lines := make(chan string, 100)
	go func() {
		defer close(lines)
		defer func() { _ = r.Close() }()
		s := bufio.NewScanner(r)
		s.Buffer(nil, 1<<20)
		for s.Scan() {
			lines <- s.Text()
		}
	}()
	return lines
}

// pipe is an output pipe for a child: the child gets the write end, which
// this process closes once the child has started.
func pipe(t *testing.T) (r, w *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	return r, w
}

// startCLIWatch starts `prodcaptain watch --json` on home, as the extension
// does: this binary as prodcaptain. output is the read end of its output pipe,
// and exited reports its end.
func startCLIWatch(t *testing.T, home string) (stdin io.WriteCloser, output *os.File, exited <-chan error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "watch", "--json")
	cmd.Env = append(os.Environ(), CLIEnv+"=1", "PRODCAPTAIN_HOME="+home)
	stdin, err = cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, written := pipe(t)
	cmd.Stdout, cmd.Stderr = written, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = written.Close()
	done, waited := make(chan error, 1), make(chan struct{})
	go func() { done <- cmd.Wait(); close(waited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-waited })
	return stdin, out, done
}

// awaitRunsChanged reads watch's first line, which says it has noted what is
// there, then creates runs in f's home until watch reports one. A run is
// published in steps, so it tries again after each look watch would have
// made. late is how many more runs it created: watch may still report each,
// in a line of its own, as a run is published whole.
func awaitRunsChanged(t *testing.T, f fixture, lines <-chan string) (late int) {
	t.Helper()
	deadline := time.After(watchDeadline)
	select {
	case line, ok := <-lines:
		if !ok || !isRunsChanged(line) {
			t.Fatalf("watch's first line is %q (output open: %v); want runs_changed", line, ok)
		}
	case <-deadline:
		t.Fatalf("watch wrote no first line in %v", watchDeadline)
	}
	for ; ; late++ {
		f.gated(t, "a")
		select {
		case line, ok := <-lines:
			if !ok || !isRunsChanged(line) {
				t.Fatalf("watch wrote %q (output open: %v); want a runs_changed line", line, ok)
			}
			return late
		case <-time.After(3 * watchRunsEvery):
		case <-deadline:
			t.Fatalf("watch reported none of the runs created in %v", watchDeadline)
		}
	}
}

func isRunsChanged(line string) bool {
	var l watchLine
	return json.Unmarshal([]byte(line), &l) == nil && l.V == 1 && l.Type == WatchRunsChanged
}

// outputEnds checks that watch's output ends after what was done, with nothing
// more written but at most late runs_changed lines (awaitRunsChanged).
func outputEnds(t *testing.T, lines <-chan string, late int, after string) {
	t.Helper()
	deadline := time.After(watchDeadline)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return
			}
			if late > 0 && isRunsChanged(line) {
				late--
				continue
			}
			t.Errorf("after %s, watch wrote %q; want nothing, or %d late runs_changed", after, line, late)
		case <-deadline:
			t.Fatalf("watch's output did not end in %v after %s", watchDeadline, after)
		}
	}
}

// ADR-006: the CLI's watch writes its lines and nothing else, and ends with
// exit 0 when its stdin closes.
func TestWatchExitsOnStdinClose(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stdin, output, exited := startCLIWatch(t, f.home)
	lines := outputLines(output)
	late := awaitRunsChanged(t, f, lines)

	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	outputEnds(t, lines, late, "stdin closed")
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("watch ended with %v, want exit 0", err)
		}
	case <-time.After(watchDeadline):
		t.Fatalf("watch did not exit in %v after stdin closed", watchDeadline)
	}
}

// startWatchUnder starts `prodcaptain watch --json` on home from a parent
// process that then does what then says (watchParentEnv). Watch's stdin is
// held open by this test, so only its parent's death can end it. It returns
// the parent, the parent's end, watch's PID and the read end of watch's
// output pipe.
func startWatchUnder(t *testing.T, home, then string) (*exec.Cmd, <-chan error, int, *os.File) {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inW.Close() })
	out, written := pipe(t)
	said, saying := pipe(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	parent := exec.Command(self)
	parent.Env = append(os.Environ(), watchParentEnv+"="+then, "PRODCAPTAIN_HOME="+home)
	parent.ExtraFiles = []*os.File{inR, written}
	parent.Stdout, parent.Stderr = saying, os.Stderr
	parent.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	exited, waited := make(chan error, 1), make(chan struct{})
	go func() { exited <- parent.Wait(); close(waited) }()
	t.Cleanup(func() { _ = syscall.Kill(-parent.Process.Pid, syscall.SIGKILL); <-waited })
	_, _, _ = inR.Close(), written.Close(), saying.Close()
	var line string
	select {
	case line = <-outputLines(said):
	case <-time.After(watchDeadline):
		t.Fatalf("the parent said nothing in %v", watchDeadline)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("the parent said %q; want the watch's PID", line)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return parent, exited, pid, out
}

// parentEnds waits for the parent of a watch to end, and returns how.
func parentEnds(t *testing.T, exited <-chan error) error {
	t.Helper()
	select {
	case err := <-exited:
		return err
	case <-time.After(watchDeadline):
		t.Fatalf("watch's parent did not end in %v", watchDeadline)
	}
	return nil
}

// ADR-006: watch ends when the process that started it dies, though its
// stdin stays open: VS Code never kills it.
func TestWatchExitsOnParentDeath(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	parent, exited, pid, output := startWatchUnder(t, f.home, "wait")
	lines := outputLines(output)
	late := awaitRunsChanged(t, f, lines)

	if err := syscall.Kill(parent.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = parentEnds(t, exited)
	outputEnds(t, lines, late, "its parent died")
	waitFor(t, "watch to end", func() bool { return gone(pid) })
}

// ADR-006: watch ends when the process that started it died before watch
// could note which process that was.
func TestWatchExitsOnParentDeathAtStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, exited, pid, output := startWatchUnder(t, f.home, "exit")
	if err := parentEnds(t, exited); err != nil {
		t.Fatalf("the parent ended with %v", err)
	}
	// Watch may have noted its parent and the runs, and written its first
	// line, before it saw its parent had died.
	outputEnds(t, outputLines(output), 1, "its parent died at its start")
	waitFor(t, "watch to end", func() bool { return gone(pid) })
}

// blockWatch makes watch block on writing an event of the run in dir: a
// line longer than a pipe holds, of which this reads one byte, to know that
// the write began. An event logged before watch first looked is not reported,
// so it logs another until watch writes one.
func blockWatch(t *testing.T, dir string, output *os.File) {
	t.Helper()
	t.Cleanup(func() { _ = output.Close() })
	// Watch's first line, runs_changed, comes before any event: read it whole,
	// so the byte read below is the event's.
	if err := output.SetReadDeadline(time.Now().Add(watchDeadline)); err != nil {
		t.Fatal(err)
	}
	for b := make([]byte, 1); b[0] != '\n'; {
		if _, err := output.Read(b); err != nil {
			t.Fatalf("watch wrote no first line (%v)", err)
		}
	}
	line := `{"seq":1,"type":"long","data":"` + strings.Repeat("x", 1<<20) + `"}` + "\n"
	for deadline := time.Now().Add(watchDeadline); time.Now().Before(deadline); {
		appendLog(t, dir, line)
		if err := output.SetReadDeadline(time.Now().Add(4 * watchEventsEvery)); err != nil {
			t.Fatal(err)
		}
		n, err := output.Read(make([]byte, 1))
		if n == 1 {
			return
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("watch's output ended (%v); want a line", err)
		}
	}
	t.Fatalf("watch reported none of the events logged in %v", watchDeadline)
}

// ADR-006: watch ends when its stdin closes or its parent dies, though it is
// writing a line nobody reads, with its output still open.
func TestWatchExitsWhileAWriteIsBlocked(t *testing.T) {
	t.Parallel()
	t.Run("stdin closes", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		dir, _ := f.gated(t, "a")
		stdin, output, exited := startCLIWatch(t, f.home)
		blockWatch(t, dir, output)
		if err := stdin.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-exited:
			if err != nil {
				t.Errorf("watch ended with %v, want exit 0", err)
			}
		case <-time.After(watchDeadline):
			t.Fatalf("watch did not exit in %v after stdin closed", watchDeadline)
		}
	})
	t.Run("its parent dies", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		dir, _ := f.gated(t, "a")
		parent, exited, pid, output := startWatchUnder(t, f.home, "wait")
		blockWatch(t, dir, output)
		if err := syscall.Kill(parent.Process.Pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		_ = parentEnds(t, exited)
		waitFor(t, "watch to end", func() bool { return gone(pid) })
	})
}

// homeTree is every file and folder under home: its kind, mode, size,
// modification time and, for a file, its sha256.
func homeTree(t *testing.T, home string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(home, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		s := fmt.Sprintf("%v %d %d", info.Mode(), info.Size(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(p) // #nosec G304 -- the test's own home
			if err != nil {
				return err
			}
			s += fmt.Sprintf(" %x", sha256.Sum256(data))
		}
		tree[p] = s
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// ADR-006: watch writes nothing, and holds no lock: while it watches a run
// whose driver died, leaving its lock file, that lock is free every time a
// driver would take it.
func TestWatchWritesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	parked, _ := f.gated(t, "parked")
	info, err := Launch(parked, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	done, gate := f.gated(t, "done")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err = Launch(done, LaunchOptions{Wait: true})
	wantStatus(t, info, err, Completed)
	died := f.create(t, `name: flow
params:
  - name: gate
  - name: out
steps:
  - id: long
    command: "sleep 60"
`, nil)
	info, err = Launch(died, LaunchOptions{})
	wantStatus(t, info, err, Running)
	waitFor(t, "the step's group to be recorded", func() bool { return len(lifecycle(t, died).Groups) == 1 })
	group := lifecycle(t, died).Groups[0]
	t.Cleanup(func() { _ = syscall.Kill(-group.PGID, syscall.SIGKILL) })
	if err := syscall.Kill(info.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the driver's death", func() bool { return gone(info.PID) })
	if err := profile.Set(f.home, "roles.implementer.effort", "high"); err != nil {
		t.Fatal(err)
	}
	tree := homeTree(t, f.home)

	w := startWatch(t, f.home)
	lock, err := os.OpenFile(filepath.Join(died, "lock"), os.O_RDONLY, 0) // #nosec G304 -- the test's run
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	fd := int(lock.Fd()) // #nosec G115 -- a live descriptor
	deadline := time.Now().Add(watchDeadline)
	for from := w.folders.Load(); w.folders.Load() < from+20; {
		if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("the run lock was held while watch looked: %v", err)
		}
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		select {
		case err := <-w.done:
			w.done <- err // for the cleanup
			t.Fatalf("watch ended while it should look (%v), after %d looks at the folders", err, w.folders.Load()-from)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("watch looked at the folders %d times in %v, want 20", w.folders.Load()-from, watchDeadline)
		}
	}
	w.quiet(t, "nothing changed")
	_ = w.stdin.Close()
	select {
	case err := <-w.done:
		if err != nil {
			t.Errorf("watch ended with %v", err)
		}
	case <-time.After(watchDeadline):
		t.Fatalf("watch did not end in %v after its stdin closed", watchDeadline)
	}
	w.done <- nil // for the cleanup

	now := homeTree(t, f.home)
	for p, s := range now {
		if tree[p] != s {
			t.Errorf("%s was written while watch ran: %q, was %q", p, s, tree[p])
		}
	}
	for p := range tree {
		if _, ok := now[p]; !ok {
			t.Errorf("%s was removed while watch ran", p)
		}
	}
}
