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
	"syscall"
	"time"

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
// each event the driver of a run that has not ended appends to its log; and
// config_changed when the settings file changes. The extension asks the CLI
// again for what changed.
//
// It only reads: it takes no lock, not even the run lock that Status takes
// for a moment, so it never makes a driver's start wait or fail, and it
// writes no file. It runs until Stdin closes or the process that started it
// dies, even before Watch could note it, and fails only when it can't write
// a line.
//
// What is there when it starts is not reported: the extension reads that
// itself. The events of a run found later are reported from its first.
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
	if _, err := w.lookAtRuns(true); err != nil {
		return err
	}

	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, o.Stdin)
		close(closed)
	}()
	runsTick, eventsTick := time.NewTicker(o.runsEvery), time.NewTicker(o.eventsEvery)
	defer runsTick.Stop()
	defer eventsTick.Stop()
	for {
		var err error
		folders := false
		select {
		case <-closed:
			return nil
		case <-runsTick.C:
			folders, err = true, w.lookAtFolders()
		case <-eventsTick.C:
			if os.Getppid() != parent {
				return nil
			}
			err = w.tailEvents()
		}
		if err != nil {
			return err
		}
		if o.looked != nil {
			o.looked(folders)
		}
	}
}

type watcher struct {
	o      WatchOptions
	enc    *json.Encoder
	config string                 // the settings file's stamp
	runs   map[string]*watchedRun // by run folder
}

// watchedRun is a run watch has found.
type watchedRun struct {
	id    string
	stamp string // what its folder said at the last look (runStamp)
	ended bool   // it carries the closed marker: its log grows no more
	log   uint64 // the inode of the event log read, 0 before one exists
	read  int64  // how much of that log has been reported
	// untaken: the log was there at watch's start but couldn't be read, so
	// where its events before the start end is still to be found.
	untaken bool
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
		return w.write(watchLine{Type: WatchConfigChanged})
	}
	return nil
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
				var taken bool
				r.log, r.read, taken = completeLog(dir)
				r.untaken = !taken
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
// A log that couldn't be read at watch's start is first read only to find
// where the events logged before the start end: none of them is reported.
func (w *watcher) tail(dir string, r *watchedRun) (read bool, err error) {
	if r.untaken {
		r.log, r.read, read = completeLog(dir)
		r.untaken = !read
		return read, nil
	}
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
// lines, as they are now; zero for both when it has none. ok is false when the
// log is there but can't be read.
func completeLog(dir string) (ino uint64, n int64, ok bool) {
	path := filepath.Join(dir, audit.EventsFile)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, true
	}
	if err != nil {
		return 0, 0, false
	}
	n, err = audit.CompleteSize(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, true
	}
	if err != nil {
		return 0, 0, false
	}
	return inode(info), n, true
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
	return fileStamp(filepath.Join(dir, StateFile)) + " " + lock + " " +
		fileStamp(filepath.Join(dir, runlock.ClosedMarkerName))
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
