package lima

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"prodcaptain/internal/engine/stateio"
)

// RecordFile is the run's record of what it started in its project's VM:
// read by Cleanup, whoever runs it.
const RecordFile = "runtime.json"

// Record is what a run started in its project's VM (runtime.json). It is
// written before the VM starts, so a driver that crashes while it starts
// leaves a record that stops it.
type Record struct {
	// V is the record's format, 1.
	V int `json:"v"`
	// Limactl is the limactl that started the VM, which stops it.
	Limactl string `json:"limactl"`
	// LimaHome is the VM's LIMA_HOME.
	LimaHome string `json:"lima_home"`
	// Instance is the VM's name, prodcaptain-<project>.
	Instance string `json:"instance"`
	// Started says the run started the VM, so stops it. A VM the run found
	// running is never its own.
	Started bool `json:"started"`
	// StartedAt is when the run started it.
	StartedAt time.Time `json:"started_at"`
	// Services are the service tasks the run started in it.
	Services []string `json:"services"`
	// Forwards are the ports of its service tasks the run forwards to the
	// Mac, for its mobile checks.
	Forwards []Forward `json:"forwards,omitempty"`
}

// ReadRecord reads the run's record; found is false when it has none.
func ReadRecord(runDir string) (rec Record, found bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, RecordFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return Record{}, false, fmt.Errorf("%s: %w", filepath.Join(runDir, RecordFile), err)
	}
	return rec, true, nil
}

func writeRecord(runDir string, rec Record) error {
	rec.V = 1
	if rec.Services == nil {
		rec.Services = []string{}
	}
	return stateio.WriteJSONDurable(filepath.Join(runDir, RecordFile), rec)
}

// recordService adds the service id to the run's record.
func recordService(runDir, id string) error {
	rec, found, err := ReadRecord(runDir)
	if err != nil || !found {
		return err
	}
	if !slices.Contains(rec.Services, id) {
		rec.Services = append(rec.Services, id)
	}
	return writeRecord(runDir, rec)
}

// Cleanup stops what the run in runDir started in its project's VM, as its
// runtime.json records it: the forwards of its services' ports to the Mac,
// the service tasks and containers, then the VM. It runs when the run's
// driver exits, whether the run completed, failed, parked or was stopped,
// and when stop, resume, rerun or abandon settles a run whose driver
// crashed. A run with no record starts no limactl, and a VM the run didn't
// start is never touched, nor an ssh whose PID another process holds now.
// The record goes once the VM is stopped; a cleanup that fails keeps it, so
// the next one tries again.
func Cleanup(ctx context.Context, runDir string, out io.Writer) error {
	rec, found, err := ReadRecord(runDir)
	if err != nil || !found {
		return err
	}
	forget(runDir)
	stopForwards(rec, out)
	if rec.Started {
		vm := VM{Limactl: rec.Limactl, Home: rec.LimaHome, Name: rec.Instance, Env: environ()}
		status, err := vm.Status(ctx)
		if err != nil {
			return fmt.Errorf("stop the VM %s the run started: %w", rec.Instance, err)
		}
		if status == StatusRunning {
			if err := vm.StopAll(ctx, out); err != nil {
				fmt.Fprintf(out, "prodcaptain: warning: %v; stopping the VM stops them\n", err)
			}
			if err := vm.Stop(ctx, out); err != nil {
				return fmt.Errorf("stop the VM %s the run started: %w; stop it with LIMA_HOME=%s %s stop %s", rec.Instance, err, rec.LimaHome, rec.Limactl, rec.Instance)
			}
		}
	}
	if err := os.Remove(filepath.Join(runDir, RecordFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// environ is what limactl runs with when a run's record stops it.
func environ() []string {
	var env []string
	for _, key := range []string{"PATH", "HOME", "TMPDIR"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}
