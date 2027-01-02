package runs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
)

// The statuses a run shows (journey J5.1). A parked run shows its park's
// kind: approval, form, terminal, blocked or quota.
const (
	Running     = "running"
	Interrupted = "interrupted"
	Stopped     = "stopped"
	Failed      = "failed"
	Completed   = "completed"
	Abandoned   = "abandoned"
)

// The actions a run's status allows.
const (
	ActionStop    = "stop"
	ActionResume  = "resume"
	ActionRerun   = "rerun"
	ActionAbandon = "abandon"
	// ActionApprove approves the contracts gate a run waits at, and
	// ActionAnswer answers the question it waits at (architecture, Human input).
	ActionApprove = "approve"
	ActionAnswer  = "answer"
	// ActionFixHandoff sends an invalid handoff a run is blocked at back to
	// the agent step that wrote it (resume --fix-handoff, #175).
	ActionFixHandoff = "fix_handoff"
)

// Info is what a run shows: its run.json, its status and the actions that
// status allows.
type Info struct {
	Run
	Dir    string `json:"dir"`
	Status string `json:"status"`
	// Reason says why the run failed or stopped, when it is known.
	Reason string `json:"reason,omitempty"`
	// Next is the action that resolves a failure, when the failed step gave
	// one. A park has its own.
	Next string      `json:"next,omitempty"`
	Park *model.Park `json:"park,omitempty"`
	// Step is the step the run is at, or was at when it ended.
	Step string `json:"step,omitempty"`
	// PID is the driver's, while the run is running.
	PID     int      `json:"pid,omitempty"`
	Actions []string `json:"actions"`
	// ModelRefused is the role and the model a failed run's CLI refused
	// (#93): its failure's next action changes that role's model.
	ModelRefused *model.ModelRefusal `json:"-"`

	driver *model.ProcessIdentity
	// ending is the driver that holds the run's lock after it recorded how
	// the run ended, while it stops what the run started.
	ending *model.ProcessIdentity
	stamp  string // the observation's
	events int64  // the length of the event log's complete lines at the observation
	// eventsErr is why the observation has no such length.
	eventsErr error
}

// EventLog is the complete lines of the run's events.jsonl as the observation
// that gave i found them. They never change: a driver only appends to the log,
// or cuts off a line written in part, so what it has recorded since is left
// out. It is empty while the run has none. A log that can't be read fails here
// and nowhere else: a run's status and its commands don't depend on it.
func (i Info) EventLog() ([]byte, error) {
	if i.eventsErr != nil {
		return nil, fmt.Errorf("read the run's event log: %w", i.eventsErr)
	}
	if i.events == 0 {
		return nil, nil
	}
	f, err := os.Open(filepath.Join(i.Dir, audit.EventsFile)) // #nosec G304 -- the run's own folder
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, i.events))
}

// Status works out the status of the run in dir (ADR-002): running while a
// process holds the run lock, interrupted when the state says running and no
// process holds it, else what the state records. The state is read while the
// lock is free and this process holds it, so a driver that ends meanwhile is
// never seen as one that died.
func Status(dir string) (Info, error) {
	run, err := ReadRun(dir)
	if err != nil {
		return Info{}, err
	}
	s, err := observe(dir)
	if err != nil {
		return Info{}, err
	}
	return describe(run, dir, s), nil
}

// errMoved is an observation during which a driver wrote the run's state, so
// its state and its event log are not of one moment.
var errMoved = errors.New("the run's state keeps changing; retry")

// Observe is Status with the state that same observation read, so a caller
// that shows both, such as the run's graph, shows one moment of the run. It
// observes again while a driver writes the state meanwhile; if that never
// settles, only EventLog fails.
func Observe(dir string) (Info, model.RunState, error) {
	run, err := ReadRun(dir)
	if err != nil {
		return Info{}, model.RunState{}, err
	}
	var s observation
	for range 100 {
		if s, err = observe(dir); err != nil {
			return Info{}, model.RunState{}, err
		}
		if !errors.Is(s.eventsErr, errMoved) {
			break
		}
	}
	return describe(run, dir, s), s.state, nil
}

// ObserveWith is Observe with read, which reads more of the run's folder, in
// the same observation: while a driver writes the state between the
// observation's start and read's end, it observes again, read included. So
// what read found is what the run held beside that state, as a journey
// builder's graph beside the question it parked (J9.3). If that never
// settles, it fails.
func ObserveWith(dir string, read func() error) (Info, model.RunState, error) {
	for range 100 {
		before, err := stateStamp(dir)
		if err != nil {
			return Info{}, model.RunState{}, err
		}
		info, state, err := Observe(dir)
		if err != nil {
			return Info{}, model.RunState{}, err
		}
		if err := read(); err != nil {
			return Info{}, model.RunState{}, err
		}
		if after, err := stateStamp(dir); err != nil || after == before {
			return info, state, err
		}
	}
	return Info{}, model.RunState{}, errMoved
}

// observation is what a run's folder says at one moment: its state, its closed
// marker, and whether a process holds its lock.
type observation struct {
	state     model.RunState
	stamp     string // names the state file read, as stateStamp does
	events    int64  // the length of the event log's complete lines
	eventsErr error  // why that length is unknown, or not of the state's moment
	closed    bool
	held      bool
	pid       int // the lock holder's, as the lock file says
}

// describe is the run's Info from what its folder says.
func describe(run Run, dir string, s observation) Info {
	l := s.state.Lifecycle
	info := Info{Run: run, Dir: dir, Step: currentStep(&s.state), Reason: l.StatusReason, driver: l.Driver, stamp: s.stamp, events: s.events, eventsErr: s.eventsErr}
	if info.Reason == "" {
		info.Reason = s.state.FailureReason
	}
	switch {
	case s.held:
		info.Status, info.PID, info.Reason = Running, s.pid, ""
		if l.Driver != nil {
			info.PID = l.Driver.PID
		} else if l.Ending != nil && l.Ending.PID == s.pid {
			info.ending = l.Ending
		}
		if s.eventsErr == nil {
			if step := runningStep(dir, s.events); step != "" {
				info.Step = step
			}
		}
	case s.state.Completed || l.Status == model.StatusCompleted:
		info.Status, info.Reason = Completed, ""
	case s.closed || l.Status == model.StatusAbandoned:
		info.Status = Abandoned
	case l.Status == model.StatusParked && l.Park != nil:
		info.Status, info.Park = string(l.Park.Kind), l.Park
	case l.Status == model.StatusStopped:
		info.Status, info.Park = Stopped, l.Park
	case l.Status == model.StatusFailed:
		// A failed run keeps the park it failed at, as a stopped one does:
		// at an interactive step, resume can't drive it (checkDrivable).
		info.Status, info.Park = Failed, l.Park
		// Else the driver could not start the run, or an attach recorded the
		// failure with its own next action.
		if l.StatusReason == "" {
			info.Next = s.state.FailureNext
		}
		if s.state.FailureKind == model.FailureModel {
			for i := len(s.state.Crashes) - 1; i >= 0 && info.ModelRefused == nil; i-- {
				info.ModelRefused = s.state.Crashes[i].ModelRefused
			}
		}
	default: // running, or no status: the driver died
		info.Status = Interrupted
	}
	info.Actions = actions(info.Status)
	if _, ok := handoff.Pending(info.Park); ok && info.Status == string(model.ParkBlocked) {
		info.Actions = append([]string{ActionFixHandoff}, info.Actions...)
	}
	// A run its worktree blocks is recovered (J5.10); removing a stale
	// registration that holds its branch is an action of its own, which the
	// operator confirms.
	if b, ok := BlockerOf(info); ok {
		first := []string{ActionRecover}
		if b.Stale && !b.Locked {
			first = []string{ActionRemoveStale}
		}
		info.Actions = append(first, info.Actions...)
	}
	return info
}

// actions are what a status allows (architecture, Run lifecycle). A run that
// waits at an interactive step resumes too: at the command line in a
// terminal, through resume --attach (ADR-009), and from the extension in the
// box, where its questions show (ADR-019). A run at the contracts gate is approved there, and one at a
// question answered; neither has a Reject: Stop leaves the gate open.
func actions(status string) []string {
	switch status {
	case string(model.ParkApproval):
		return []string{ActionApprove, ActionResume, ActionStop, ActionAbandon}
	case string(model.ParkForm):
		return []string{ActionAnswer, ActionResume, ActionStop, ActionAbandon}
	case Running:
		return []string{ActionStop}
	case Completed, Abandoned:
		return []string{ActionRerun, ActionDelete}
	case Stopped, Failed:
		return []string{ActionResume, ActionRerun, ActionAbandon}
	default: // interrupted, or parked
		return []string{ActionResume, ActionStop, ActionAbandon}
	}
}

// List returns every run under home, the newest first.
func List(home string) ([]Info, error) {
	matches, err := filepath.Glob(filepath.Join(escapeGlob(RunsDir(home)), "*", "*", RunFile))
	if err != nil {
		return nil, err
	}
	return describeAll(matches)
}

// describeAll is the status of the run of each run.json found, the newest
// first. A run deleted since it was found is left out: Delete removes its
// run.json before any other file, so a read that fails once run.json is gone
// read a run that no longer exists.
func describeAll(runFiles []string) ([]Info, error) {
	infos := []Info{}
	for _, m := range runFiles {
		info, err := Status(filepath.Dir(m))
		if err != nil {
			if _, statErr := os.Lstat(m); errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("run %s: %w", filepath.Dir(m), err)
		}
		infos = append(infos, info)
	}
	slices.SortFunc(infos, func(a, b Info) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return infos, nil
}

// Follow reports the run's status each time it changes, until the run is no
// longer running, and returns the status it ended with.
func Follow(dir string, every time.Duration, report func(Info)) (Info, error) {
	last := ""
	for {
		info, err := Status(dir)
		if err != nil {
			return info, err
		}
		if key := info.Status + "\x00" + info.Step; key != last {
			last = key
			report(info)
		}
		if info.Status != Running {
			return info, nil
		}
		time.Sleep(every)
	}
}

// readState reads the run's state.json; none yet is an empty state.
func readState(dir string) (model.RunState, error) {
	path := filepath.Join(dir, StateFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return model.RunState{}, nil
	}
	return stateio.ReadState(path)
}

// currentStep is the ID of the step the state is at, nested steps included.
func currentStep(state *model.RunState) string {
	if state.CurrentStep.Nested == nil {
		return state.CurrentStep.StepID
	}
	var ids []string
	for n := state.CurrentStep.Nested; n != nil; n = n.Child {
		if n.StepID != "" {
			ids = append(ids, n.StepID)
		}
	}
	return strings.Join(ids, "/")
}

// runningStep is the step a running run is in, as the first size bytes of
// its event log record it: the step of the log's last step event, when that
// is a step_start. The state records the run's position at a step's end or a
// flush inside it, so while a step runs it may still name the step before,
// as a milestone run's issues/next while it delivers the issue (#218). It is
// "" when the last step event is a step_end, or the log has none or can't be
// read. The log is read from its end, a window at a time.
func runningStep(dir string, size int64) string {
	if size <= 0 {
		return ""
	}
	f, err := os.Open(filepath.Join(dir, audit.EventsFile)) // #nosec G304 -- the run's own folder
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	for window := int64(64 << 10); ; window *= 4 {
		start := max(size-window, 0)
		buf := make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil {
			return ""
		}
		lines := bytes.Split(bytes.TrimSuffix(buf, []byte("\n")), []byte("\n"))
		if start > 0 {
			lines = lines[1:] // the window cut the first one short
		}
		for _, line := range slices.Backward(lines) {
			r, err := audit.ParseRecord(line)
			if err != nil {
				continue
			}
			switch r.Type {
			case audit.EventStepStart:
				ids := make([]string, 0, len(r.Path))
				for _, s := range r.Steps() {
					ids = append(ids, s.ID)
				}
				return strings.Join(ids, "/")
			case audit.EventStepEnd:
				return ""
			}
		}
		if start == 0 {
			return ""
		}
	}
}

// stateStamp names the run's state file as it is now. Every write of the state
// replaces its file, so two equal stamps mean nothing was written between them,
// which equal contents don't: a run stopped, resumed and stopped again may
// record the same state twice.
func stateStamp(dir string) (string, error) {
	info, err := os.Stat(filepath.Join(dir, StateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "none", nil
	}
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("no inode for %s", filepath.Join(dir, StateFile))
	}
	return fmt.Sprintf("%d-%d", stat.Ino, info.ModTime().UnixNano()), nil
}

// readSnapshot reads the run's state, the length of its event log and its
// closed marker, as they are now. The stamp comes first: a write during the
// read leaves it older than the state, so a driver given it refuses the run. It
// is read again after the log's length: if it changed, the two are not of one
// moment. Neither that nor a log that can't be read fails the snapshot, which
// every status and run command needs; it is kept for EventLog.
func readSnapshot(dir string) (observation, error) {
	stamp, err := stateStamp(dir)
	if err != nil {
		return observation{}, err
	}
	state, err := readState(dir)
	if err != nil {
		return observation{}, err
	}
	events, eventsErr := audit.CompleteSize(filepath.Join(dir, audit.EventsFile))
	if errors.Is(eventsErr, fs.ErrNotExist) {
		eventsErr = nil
	}
	if now, err := stateStamp(dir); eventsErr == nil && (err != nil || now != stamp) {
		eventsErr = errMoved
	}
	closed, err := runlock.IsClosed(dir)
	return observation{state: state, stamp: stamp, events: events, eventsErr: eventsErr, closed: closed}, err
}

// observe reads the run's folder coherently with the run lock. It asks for
// the lock itself, without waiting, rather than trust the PID in the lock
// file: a driver that died leaves its PID behind, and another process may
// have that PID now. With the lock free, it reads the state while holding the
// lock, so no driver starts or ends during the read; with no lock file, it
// reads the state and checks that no driver created one meanwhile.
func observe(dir string) (observation, error) {
	path := filepath.Join(dir, "lock")
	for range 100 {
		s, again, err := observeOnce(dir, path)
		if err != nil || !again {
			return s, err
		}
	}
	return observation{}, errors.New("the run lock keeps changing; retry")
}

// observeOnce is one try of observe; again asks for another, when the lock
// file changed during this one.
func observeOnce(dir, path string) (s observation, again bool, err error) {
	f, err := os.Open(path) // #nosec G304 -- the run's lock
	if errors.Is(err, fs.ErrNotExist) {
		s, err = readSnapshot(dir)
		_, statErr := os.Lstat(path)
		return s, err == nil && !errors.Is(statErr, fs.ErrNotExist), err
	}
	if err != nil {
		return s, false, err
	}
	defer func() { _ = f.Close() }()
	fd := int(f.Fd()) // #nosec G115 -- a live descriptor
	if lockErr := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); lockErr != nil {
		if !errors.Is(lockErr, syscall.EWOULDBLOCK) && !errors.Is(lockErr, syscall.EAGAIN) {
			return s, false, fmt.Errorf("check the run lock: %w", lockErr)
		}
		data, _ := os.ReadFile(path) // #nosec G304 -- the run's lock
		s, err = readSnapshot(dir)
		s.held = true
		s.pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		return s, false, err
	}
	defer func() { _ = syscall.Flock(fd, syscall.LOCK_UN) }()
	// A driver that ended removed the file this one locked, and the next may
	// hold a new one.
	opened, statErr := f.Stat()
	current, pathErr := os.Lstat(path)
	if statErr != nil || pathErr != nil || !os.SameFile(opened, current) {
		return s, true, nil
	}
	s, err = readSnapshot(dir)
	return s, false, err
}
