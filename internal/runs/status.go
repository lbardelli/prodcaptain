package runs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runlock"
	"prodcaptain/internal/engine/stateio"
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
)

// Info is what a run shows: its run.json, its status and the actions that
// status allows.
type Info struct {
	Run
	Dir    string `json:"dir"`
	Status string `json:"status"`
	// Reason says why the run failed or stopped, when it is known.
	Reason string      `json:"reason,omitempty"`
	Park   *model.Park `json:"park,omitempty"`
	// Step is the step the run is at, or was at when it ended.
	Step string `json:"step,omitempty"`
	// PID is the driver's, while the run is running.
	PID     int      `json:"pid,omitempty"`
	Actions []string `json:"actions"`

	driver *model.ProcessIdentity
}

// Status works out the status of the run in dir (ADR-002): running while a
// process holds the run lock, interrupted when the state says running and no
// process holds it, else what the state records.
func Status(dir string) (Info, error) {
	run, err := ReadRun(dir)
	if err != nil {
		return Info{}, err
	}
	info := Info{Run: run, Dir: dir}
	state, err := readState(dir)
	if err != nil {
		return Info{}, err
	}
	closed, err := runlock.IsClosed(dir)
	if err != nil {
		return Info{}, err
	}
	pid, held, err := lockHolder(dir)
	if err != nil {
		return Info{}, err
	}
	l := state.Lifecycle
	info.Step = currentStep(&state)
	info.Reason = l.StatusReason
	if info.Reason == "" {
		info.Reason = state.FailureReason
	}
	info.driver = l.Driver
	switch {
	case held:
		info.Status, info.PID = Running, pid
		if l.Driver != nil {
			info.PID = l.Driver.PID
		}
		info.Reason = ""
	case state.Completed || l.Status == model.StatusCompleted:
		info.Status, info.Reason = Completed, ""
	case closed || l.Status == model.StatusAbandoned:
		info.Status = Abandoned
	case l.Status == model.StatusParked && l.Park != nil:
		info.Status, info.Park = string(l.Park.Kind), l.Park
	case l.Status == model.StatusStopped:
		info.Status, info.Park = Stopped, l.Park
	case l.Status == model.StatusFailed:
		info.Status = Failed
	default: // running, or no status: the driver died
		info.Status = Interrupted
	}
	info.Actions = actions(info.Status)
	return info, nil
}

// actions are what each status allows (architecture, Run lifecycle). Approve,
// answer and attach come in later stages.
func actions(status string) []string {
	switch status {
	case Running:
		return []string{ActionStop}
	case Completed, Abandoned:
		return []string{ActionRerun}
	case Stopped, Failed:
		return []string{ActionResume, ActionRerun, ActionAbandon}
	case string(model.ParkTerminal): // resume --attach comes with the VS Code stage
		return []string{ActionStop, ActionAbandon}
	default: // interrupted, or parked
		return []string{ActionResume, ActionStop, ActionAbandon}
	}
}

// parked reports whether status is a park kind.
func parked(status string) bool {
	return !slices.Contains([]string{Running, Interrupted, Stopped, Failed, Completed, Abandoned}, status)
}

// List returns every run under home, the newest first.
func List(home string) ([]Info, error) {
	matches, err := filepath.Glob(filepath.Join(RunsDir(home), "*", "*", RunFile))
	if err != nil {
		return nil, err
	}
	infos := []Info{}
	for _, m := range matches {
		info, err := Status(filepath.Dir(m))
		if err != nil {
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

// lockHolder tells whether a process holds the run lock, and its PID as the
// lock file says. It asks for the lock itself, without waiting, rather than
// trust the PID: a driver that died leaves its PID behind, and another
// process may have that PID now.
func lockHolder(dir string) (pid int, held bool, err error) {
	f, err := os.Open(filepath.Join(dir, "lock")) // #nosec G304 -- the run's lock
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = f.Close() }()
	fd := int(f.Fd()) // #nosec G115 -- a live descriptor
	err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		return 0, false, nil
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
		return 0, false, fmt.Errorf("check the run lock: %w", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "lock")) // #nosec G304 -- the run's lock
	pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
	return pid, true, nil
}
