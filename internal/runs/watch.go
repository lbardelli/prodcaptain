package runs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/profile"
)

// The kinds of change watch reports (ADR-006).
const (
	WatchRunsChanged   = "runs_changed"
	WatchRunEvent      = "run_event"
	WatchConfigChanged = "config_changed"
	// WatchSetupChanged: a project's setup file changed, or a diagnosis or
	// fix at work moved on to another check, started or ended (#350).
	WatchSetupChanged = "setup_changed"
)

// How often watch looks: the run folders and the settings file every second,
// the event logs of the runs that have not ended every 250 ms.
const (
	watchRunsEvery   = time.Second
	watchEventsEvery = 250 * time.Millisecond
)

// WatchOptions is what Watch reads and where it writes.
type WatchOptions struct {
	Home    string    // ProdCaptain's home, whose runs and settings it watches
	Version int       // the envelope's version, which every line carries
	Out     io.Writer // one JSON object per line
	// Stdin is only read to learn that it closed: Watch takes no input.
	Stdin io.Reader

	// Tests look more often than the CLI does, and learn when a look at the
	// folders, or at the event logs, ended.
	runsEvery, eventsEvery time.Duration
	looked                 func(folders bool)
	// started is a process's start time, interactive.ReadProcessIdentity
	// unless a test makes another process take a driver's PID.
	started func(pid int) (string, error)
}

// watchLine is one line watch writes. A run event is the event's line of the
// run's events.jsonl, as the driver wrote it.
type watchLine struct {
	V     int             `json:"v"`
	Type  string          `json:"type"`
	RunID string          `json:"run_id,omitempty"`
	Event json.RawMessage `json:"event,omitempty"`
}

// Watch writes a line each time something the extension shows changes
// (ADR-006): runs_changed when a run is created, removed, or changes its
// state, its lock or its closed marker, or its driver dies; a run_event for
// each event the driver of a run that has not ended appends to its log;
// config_changed when the settings file changes; and setup_changed when a
// project's setup file, or the record of a diagnosis or fix at work,
// changes (#350). The extension asks the CLI again for what changed.
//
// It only reads: it takes no lock, not even the run lock that Status takes
// for a moment, so it never makes a driver's start wait or fail, and it
// writes no file. It runs until Stdin closes or the process that started it
// dies, even before Watch could note it, and fails only when it can't write
// a line. A write that blocks, as when nobody reads Out, doesn't keep it from
// ending: it returns and leaves that write behind, to end with the process.
//
// What is there when it starts is not reported: the extension reads that
// itself. Once watch has noted it, it writes one runs_changed line, so the
// extension reads it then: a change before that line is in that read, and a
// change after it is reported. The events of a run found later are reported
// from its first.
func Watch(o WatchOptions) error {
	if o.runsEvery == 0 {
		o.runsEvery = watchRunsEvery
	}
	if o.eventsEvery == 0 {
		o.eventsEvery = watchEventsEvery
	}
	if o.started == nil {
		o.started = interactive.ReadProcessIdentity
	}
	// A process whose parent dies gets launchd as its parent. A parent that
	// died before this look is not there to compare with, but watch is never
	// a launchd job: launchd as its parent means its own parent has died.
	parent := os.Getppid()
	if parent == 1 {
		return nil
	}
	w := &watcher{o: o, enc: json.NewEncoder(o.Out), runs: map[string]*watchedRun{}}
	w.enc.SetEscapeHTML(false)
	w.config = fileStamp(profile.SettingsPath(o.Home))
	w.setup = setupStamp(o.Home)
	if _, err := w.lookAtRuns(true); err != nil {
		return err
	}

	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, o.Stdin)
		close(closed)
	}()
	// The looks write, so they run apart from what ends watch.
	stop, failed := make(chan struct{}), make(chan error, 1)
	defer close(stop)
	go func() {
		// The first line says watch has noted what is there: read it now.
		if err := w.write(watchLine{Type: WatchRunsChanged}); err != nil {
			failed <- err
			return
		}
		failed <- w.look(stop)
	}()
	parentTick := time.NewTicker(o.eventsEvery)
	defer parentTick.Stop()
	for {
		select {
		case <-closed:
			return nil
		case err := <-failed:
			return err
		case <-parentTick.C:
			if os.Getppid() != parent {
				return nil
			}
		}
	}
}

type watcher struct {
	o      WatchOptions
	enc    *json.Encoder
	config string                 // the settings file's stamp
	setup  string                 // the setup files' stamp (setupStamp)
	runs   map[string]*watchedRun // by run folder
}

// watchedRun is a run watch has found.
type watchedRun struct {
	id    string
	stamp string // what its folder said at the last look (runStamp)
	ended bool   // it carries the closed marker: its log grows no more
	log   uint64 // the inode of the event log read, 0 before one exists
	read  int64  // how much of that log has been reported
	// unread: the log was there at watch's start but couldn't be read. read
	// is then its size at the start, which may end within a line.
	unread bool
}

// look looks at the folders and at the event logs, each at its interval, until
// stop closes or a line can't be written.
func (w *watcher) look(stop <-chan struct{}) error {
	runsTick, eventsTick := time.NewTicker(w.o.runsEvery), time.NewTicker(w.o.eventsEvery)
	defer runsTick.Stop()
	defer eventsTick.Stop()
	for {
		var err error
		folders := false
		select {
		case <-stop:
			return nil
		case <-runsTick.C:
			folders, err = true, w.lookAtFolders()
		case <-eventsTick.C:
			err = w.tailEvents()
		}
		if err != nil {
			return err
		}
		if w.o.looked != nil {
			w.o.looked(folders)
		}
	}
}

func (w *watcher) write(l watchLine) error {
	l.V = w.o.Version
	if err := w.enc.Encode(l); err != nil {
		return fmt.Errorf("write a watch line: %w", err)
	}
	return nil
}

// lookAtFolders reports a change of the run folders or of the settings file.
func (w *watcher) lookAtFolders() error {
	changed, err := w.lookAtRuns(false)
	if err != nil {
		return err
	}
	if changed {
		if err := w.write(watchLine{Type: WatchRunsChanged}); err != nil {
			return err
		}
	}
	if s := fileStamp(profile.SettingsPath(w.o.Home)); s != w.config {
		w.config = s
		if err := w.write(watchLine{Type: WatchConfigChanged}); err != nil {
			return err
		}
	}
	if s := setupStamp(w.o.Home); s != w.setup {
		w.setup = s
		return w.write(watchLine{Type: WatchSetupChanged})
	}
	return nil
}

// setupStamp is the stamp of the projects' setup files and of the
// diagnoses and fixes at work (#350): ~/.prodcaptain/setup/*.json and
// setup/working/*.json.
func setupStamp(home string) string {
	var b strings.Builder
	for _, pattern := range []string{"*.json", filepath.Join("working", "*.json")} {
		matches, err := filepath.Glob(filepath.Join(escapeGlob(filepath.Join(home, "setup")), pattern))
		if err != nil {
			return "unreadable"
		}
		for _, m := range matches {
			b.WriteString(m + "=" + fileStamp(m) + ";")
		}
	}
	return b.String()
}

// lookAtRuns finds the runs and their stamps, and reports whether anything
// changed since the last look. On the first look, a run's log is taken as
// reported up to its last complete line; a run found later has all of its log
// to report. A run folder that can't be read yet is looked at again next time.
func (w *watcher) lookAtRuns(first bool) (changed bool, err error) {
	matches, err := filepath.Glob(filepath.Join(escapeGlob(RunsDir(w.o.Home)), "*", "*", RunFile))
	if err != nil {
		return false, err
	}
	seen := map[string]bool{}
	for _, m := range matches {
		dir := filepath.Dir(m)
		seen[dir] = true
		r, known := w.runs[dir]
		if !known {
			run, err := ReadRun(dir)
			if err != nil {
				continue
			}
			r = &watchedRun{id: run.ID}
			if first {
				// The marker first: a run that ends after it was checked has
				// its last events past the offset, and is tailed once more.
				r.ended, _ = runlock.IsClosed(dir)
				r.log, r.read, r.unread = completeLog(dir)
			}
			w.runs[dir] = r
			changed = true
		}
		// An ended run is still looked at: its driver releases the lock after
		// it writes the closed marker.
		if s := w.runStamp(dir); s != r.stamp {
			r.stamp, changed = s, true
		}
	}
	for dir := range w.runs {
		if !seen[dir] {
			delete(w.runs, dir)
			changed = true
		}
	}
	return changed, nil
}

// tailEvents reports the events each run that has not ended appended to its
// log since the last look. A run is ended once it carries the closed marker:
// its driver wrote the marker after its last event, so the log is read once
// more after the marker is seen, and then no more. A read that fails leaves
// the run to the next look.
func (w *watcher) tailEvents() error {
	for dir, r := range w.runs {
		if r.ended {
			continue
		}
		closed, err := runlock.IsClosed(dir)
		if err != nil {
			continue
		}
		read, err := w.tail(dir, r)
		if err != nil {
			return err
		}
		r.ended = closed && read
	}
	return nil
}

// tail reports the complete lines a run's log has past what was reported. A
// line the driver is still writing waits for its end; one that isn't JSON,
// as a cut one would be, is skipped. A log replaced, or shorter than what was
// reported, is read from its start. read says whether the log was read to its
// end, or has none; err is only a line that couldn't be written.
//
// A log that couldn't be read at watch's start is reported from the end of
// the last line that was complete then, once it can be read.
func (w *watcher) tail(dir string, r *watchedRun) (read bool, err error) {
	f, err := os.Open(filepath.Join(dir, audit.EventsFile)) // #nosec G304 -- the run's own log
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, nil // not readable now: the next look tries again
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, nil
	}
	ino := inode(info)
	if r.unread {
		if r.log == 0 { // not even its size could be read at the start
			r.log, r.read = ino, info.Size()
		}
		if ino == r.log {
			// A driver that resumed the run may have cut a half-written line.
			n, err := audit.CompleteWithin(f, min(r.read, info.Size()))
			if err != nil {
				return false, nil
			}
			r.read = n
		}
		r.unread = false
	}
	if ino != r.log || info.Size() < r.read {
		r.log, r.read = ino, 0
	}
	if info.Size() == r.read {
		return true, nil
	}
	data := make([]byte, info.Size()-r.read)
	n, err := f.ReadAt(data, r.read)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, nil
	}
	end := bytes.LastIndexByte(data[:n], '\n')
	if end < 0 {
		return true, nil
	}
	for line := range bytes.SplitSeq(data[:end], []byte{'\n'}) {
		if !json.Valid(line) || len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := w.write(watchLine{Type: WatchRunEvent, RunID: r.id, Event: line}); err != nil {
			return false, err
		}
	}
	r.read += int64(end) + 1
	return true, nil
}

// completeLog is the inode of a run's log and the length of its complete
// lines, as they are now; zero for both when it has none. When the log is
// there but can't be read, unread is true and n is its whole size, or both are
// zero when that can't be read either.
func completeLog(dir string) (ino uint64, n int64, unread bool) {
	path := filepath.Join(dir, audit.EventsFile)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, false
	}
	if err != nil {
		return 0, 0, true
	}
	n, err = audit.CompleteSize(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, false
	}
	if err != nil {
		return inode(info), info.Size(), true
	}
	return inode(info), n, false
}

// runStamp names what a run's status is worked out from, as it is now: its
// state file, its lock file and the process the lock names, and its closed
// marker. Each write of the state or the lock replaces or rewrites its file,
// so a status change changes the stamp; so does the death of a driver, which
// changes nothing on disk. The process is named by its start time too, so a
// driver's death shows even when another process has its PID by the next look.
// It reads the lock's PID and never takes the lock.
func (w *watcher) runStamp(dir string) string {
	lock := fileStamp(filepath.Join(dir, "lock"))
	if lock != "none" {
		status, pid, _ := runlock.Inspect(dir) // a lock it can't read is stale
		lock += fmt.Sprintf("/%d", status)
		if status == runlock.LockActive {
			started, _ := w.o.started(pid) // none when it has died since
			lock += fmt.Sprintf("/%d-%s", pid, started)
		}
	}
	// What the agent of a step that asks in the box is doing shows on the
	// Run screen, so its change is a change of the run (ADR-019).
	return fileStamp(filepath.Join(dir, StateFile)) + " " + lock + " " +
		fileStamp(filepath.Join(dir, runlock.ClosedMarkerName)) + " " +
		fileStamp(ask.ActivityPath(dir))
}

// fileStamp names a file as it is now: its inode, modification time and
// size; "none" when it doesn't exist. A symbolic link is followed, as the
// settings are read through one.
func fileStamp(path string) string {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "none"
	case err != nil:
		return "unreadable"
	}
	return fmt.Sprintf("%d-%d-%d", inode(info), info.ModTime().UnixNano(), info.Size())
}

func inode(info fs.FileInfo) uint64 {
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		return s.Ino
	}
	return 0
}
