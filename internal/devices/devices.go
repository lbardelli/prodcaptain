// Package devices runs a run's test devices (ADR-025): the iOS Simulator
// prodcaptain-<project>, which ProdCaptain creates with the device type and OS
// runtime the profile names, and the Android emulator of the profile's AVD,
// which a run starts read-only on a port it picks.
//
// A run boots a device when a mobile check first needs it (Session.Ensure),
// runs every device operation on that device alone (Session.Do), and shuts
// it down when its driver exits (Cleanup). The run's devices.json records
// what it started, before it starts it, so a crashed driver's devices are
// stopped by the next command that settles the run. A simulator or emulator
// the run didn't start is never booted, shut down, erased or read.
//
// Device operations run in the run's own process, outside the seatbelt:
// `xcrun simctl` and `idb` with the run's simulator ID, `adb` with -s and the
// run's serial. Project code never reaches a device service itself.
package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// The variables that name a device tool in place of the one found: a test's
// recording stub.
const (
	EnvXcrun        = "PRODCAPTAIN_XCRUN"
	EnvIDB          = "PRODCAPTAIN_IDB"
	EnvIDBCompanion = "PRODCAPTAIN_IDB_COMPANION"
	EnvEmulator     = "PRODCAPTAIN_EMULATOR"
	EnvADB          = "PRODCAPTAIN_ADB"
)

// The next actions for a missing tool. ProdCaptain never installs Xcode, idb
// or the Android SDK (ADR-025).
const (
	XcodeFix   = "install Xcode, open it once to finish its setup, and select it with sudo xcode-select -s /Applications/Xcode.app; then run prodcaptain doctor"
	IDBFix     = "install idb and its companion: brew tap facebook/fb && brew install idb-companion, then pipx install fb-idb; then run prodcaptain doctor"
	AndroidFix = "install the Android SDK's Emulator and Platform-Tools with Android Studio's SDK Manager, and set ANDROID_HOME to the SDK's folder; then run prodcaptain doctor"
)

// Tools are the device tools of this Mac: an empty path is a tool not found.
type Tools struct {
	Xcrun        string
	IDB          string
	IDBCompanion string
	Emulator     string
	ADB          string
}

// Find finds the device tools getenv's environment gives: each variable's
// stub, else the tool on PATH; the emulator and adb also in the Android SDK
// that ANDROID_HOME or ANDROID_SDK_ROOT names, else ~/Library/Android/sdk.
func Find(getenv func(string) string) Tools {
	var sdks []string
	for _, key := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := getenv(key); filepath.IsAbs(v) {
			sdks = append(sdks, v)
		}
	}
	if home := getenv("HOME"); filepath.IsAbs(home) {
		sdks = append(sdks, filepath.Join(home, "Library", "Android", "sdk"))
	}
	find := func(env, name, sdkDir string) string {
		if p := getenv(env); p != "" {
			return p
		}
		dirs := filepath.SplitList(getenv("PATH"))
		if sdkDir != "" {
			for _, sdk := range sdks {
				dirs = append(dirs, filepath.Join(sdk, sdkDir))
			}
		}
		for _, dir := range dirs {
			if dir == "" || !filepath.IsAbs(dir) {
				continue
			}
			p := filepath.Join(dir, name)
			if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return p
			}
		}
		return ""
	}
	return Tools{
		Xcrun:        find(EnvXcrun, "xcrun", ""),
		IDB:          find(EnvIDB, "idb", ""),
		IDBCompanion: find(EnvIDBCompanion, "idb_companion", ""),
		Emulator:     find(EnvEmulator, "emulator", "emulator"),
		ADB:          find(EnvADB, "adb", "platform-tools"),
	}
}

// SimulatorName is the run's simulator of project: prodcaptain-<project>.
func SimulatorName(project string) string { return "prodcaptain-" + project }

// RecordFile is the run's record of the devices it started: read by
// Cleanup, whoever runs it.
const RecordFile = "devices.json"

// IOSRecord is the simulator a run booted.
type IOSRecord struct {
	Xcrun string `json:"xcrun"`
	IDB   string `json:"idb,omitempty"`
	UDID  string `json:"udid"`
	Name  string `json:"name"`
	// Booted says the run booted it, so shuts it down. A simulator the run
	// found booted is never its own.
	Booted    bool      `json:"booted"`
	StartedAt time.Time `json:"started_at"`
	// LastUsedAt is the simulator's lastUsedAt, as simctl lists it once
	// the run's boot finished: while simctl still gives it, the simulator
	// runs from the run's boot; empty until then.
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// AndroidRecord is the emulator a run started.
type AndroidRecord struct {
	Emulator  string    `json:"emulator"`
	ADB       string    `json:"adb"`
	AVD       string    `json:"avd"`
	Serial    string    `json:"serial"`
	Port      int       `json:"port"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	// Identity is the emulator process's identity, its start time
	// (interactive.ReadProcessIdentity): while PID still has it, the process
	// is the one the run started; empty until it started.
	Identity string `json:"identity,omitempty"`
}

// Record is what a run started on its test devices (devices.json).
type Record struct {
	V       int            `json:"v"`
	IOS     *IOSRecord     `json:"ios,omitempty"`
	Android *AndroidRecord `json:"android,omitempty"`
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
	return stateio.WriteJSONDurable(filepath.Join(runDir, RecordFile), rec)
}

// Cleanup shuts down what the run in runDir started on its test devices, as
// its devices.json records it: the simulator it booted, and the emulator it
// started. It runs when the run's driver exits, whether the run completed,
// failed, parked or was stopped, and when stop, resume, rerun or abandon
// settles a run whose driver crashed. A run with no record starts no device
// tool. A device is stopped only while it is still the one the record says
// the run started: the simulator while simctl gives it the lastUsedAt of
// the run's boot, the emulator while its process has the identity of the one
// the run started. Otherwise, as after a reboot or once another run or the
// operator booted it, the record of it is dropped and nothing is touched. The
// record goes once every device is down or dropped; a cleanup that fails
// keeps it, so the next one tries again.
func Cleanup(ctx context.Context, runDir string, out io.Writer) error {
	rec, found, err := ReadRecord(runDir)
	if err != nil || !found {
		return err
	}
	forget(runDir)
	var errs []error
	if r := rec.IOS; r != nil && r.Booted && r.UDID != "" {
		if err := shutdownSimulator(ctx, r, out); err != nil {
			errs = append(errs, err)
		} else {
			rec.IOS = nil
		}
	} else {
		rec.IOS = nil
	}
	if r := rec.Android; r != nil && r.Serial != "" {
		if err := stopEmulator(ctx, r, out); err != nil {
			errs = append(errs, err)
		} else {
			rec.Android = nil
		}
	} else {
		rec.Android = nil
	}
	if len(errs) > 0 {
		if err := writeRecord(runDir, rec); err != nil {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	if err := os.Remove(filepath.Join(runDir, RecordFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// shutdownSimulator shuts down the simulator r records, while simctl still
// gives it the lastUsedAt of the run's boot. One simctl no longer lists,
// or that was booted again since, is left as it is.
func shutdownSimulator(ctx context.Context, r *IOSRecord, out io.Writer) error {
	sim, err := simulatorByUDID(ctx, r.Xcrun, r.UDID)
	if err != nil {
		return fmt.Errorf("find the simulator %s the run booted: %w; shut it down with xcrun simctl shutdown %s, if it is the run's", r.Name, err, r.UDID)
	}
	if sim == nil || r.LastUsedAt == "" || sim.LastUsedAt != r.LastUsedAt {
		fmt.Fprintf(out, "prodcaptain: the simulator %s (%s) is not the one the run booted any more; left as it is\n", r.Name, r.UDID)
		return nil
	}
	got, err := output(ctx, r.Xcrun, "simctl", "shutdown", r.UDID)
	if err != nil && !strings.Contains(string(got), "current state: Shutdown") {
		return fmt.Errorf("shut down the simulator %s the run booted: %w: %s; shut it down with xcrun simctl shutdown %s", r.Name, err, tail(got), r.UDID)
	}
	endCompanions(ctx, r.IDB, r.UDID, out)
	fmt.Fprintf(out, "prodcaptain: shut down the run's simulator %s (%s)\n", r.Name, r.UDID)
	return nil
}

// stopEmulator stops the emulator r records, while its process has the
// identity of the one the run started: `adb emu kill` while adb lists its
// serial, then, while the process still runs, its process group. An
// emulator whose process is gone, or whose PID another process holds now, is
// left as it is, and so is whatever holds its serial now.
func stopEmulator(ctx context.Context, r *AndroidRecord, out io.Writer) error {
	ours := func() bool { return r.PID > 0 && interactive.ProcessIdentityMatches(r.PID, r.Identity) }
	if !ours() {
		fmt.Fprintf(out, "prodcaptain: the emulator %s is not the one the run started any more; left as it is\n", r.Serial)
		return nil
	}
	if listed(ctx, r.ADB, r.Serial) {
		_, _ = output(ctx, r.ADB, "-s", r.Serial, "emu", "kill")
	}
	deadline := time.Now().Add(stopWait)
	for time.Now().Before(deadline) {
		if !ours() {
			fmt.Fprintf(out, "prodcaptain: stopped the run's emulator %s\n", r.Serial)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
	}
	if ours() {
		if err := killGroup(r.PID); err != nil {
			return fmt.Errorf("the emulator %s the run started did not stop: %w; stop it with %s -s %s emu kill", r.Serial, err, r.ADB, r.Serial)
		}
	}
	fmt.Fprintf(out, "prodcaptain: stopped the run's emulator %s\n", r.Serial)
	return nil
}

// listed reports whether adb lists serial among its devices.
func listed(ctx context.Context, adb, serial string) bool {
	got, err := output(ctx, adb, "devices")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(got), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == serial {
			return true
		}
	}
	return false
}

// How long the emulator has to stop after `adb emu kill`, and how often a
// wait polls.
var (
	stopWait  = 20 * time.Second
	pollEvery = 500 * time.Millisecond
)

// toolTimeout bounds one device tool command, other than a boot.
const toolTimeout = 2 * time.Minute

// output runs exe with args, within toolTimeout, and returns its output,
// stdout and stderr together.
func output(ctx context.Context, exe string, args ...string) ([]byte, error) {
	return outputWithin(ctx, toolTimeout, exe, args...)
}

// outputWithin is output, within limit.
func outputWithin(ctx context.Context, limit time.Duration, exe string, args ...string) ([]byte, error) {
	if exe == "" {
		return nil, errors.New("the device tool is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...) // #nosec G204 -- a device tool, with the run's device ID
	cmd.WaitDelay = 5 * time.Second
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	return b.Bytes(), err
}

// tail is the end of a tool's output, for an error.
func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 400 {
		s = "…" + s[len(s)-400:]
	}
	return s
}

// refuse is a device that can't be used, with its next action.
func refuse(reason, next string) error { return &lima.Refusal{Reason: reason, Next: next} }

// configFor is the profile's setting of platform, or a refusal naming the
// command that sets it.
func configFor(cfg profile.Devices, platform string) error {
	switch {
	case platform == profile.PlatformIOS && cfg.IOS == nil:
		return refuse("the profile has no iOS Simulator", "the operator sets one with prodcaptain profile devices ios --device-type=<id> --runtime=<id>")
	case platform == profile.PlatformAndroid && cfg.Android == nil:
		return refuse("the profile has no Android emulator", "the operator sets one with prodcaptain profile devices android --avd=<name>")
	case platform != profile.PlatformIOS && platform != profile.PlatformAndroid:
		return refuse(fmt.Sprintf("%q is not a test device platform", platform), "use prodcaptain device ios <operation> or prodcaptain device android <operation>")
	}
	return nil
}
