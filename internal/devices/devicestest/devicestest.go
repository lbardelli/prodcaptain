// Package devicestest holds recording stubs of the device tools, xcrun, idb,
// idb_companion, emulator and adb, for tests of a run's test devices
// (ADR-025): each records "<tool> <args>" a line, and answers as the real one
// would for what ProdCaptain asks. No simulator or emulator starts.
package devicestest

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The variables that name a device tool in place of the one found, as
// devices.Find reads them.
const (
	EnvXcrun        = "PRODCAPTAIN_XCRUN"
	EnvIDB          = "PRODCAPTAIN_IDB"
	EnvIDBCompanion = "PRODCAPTAIN_IDB_COMPANION"
	EnvEmulator     = "PRODCAPTAIN_EMULATOR"
	EnvADB          = "PRODCAPTAIN_ADB"
)

// Runtime is the iOS runtime the stubs have installed.
const Runtime = "com.apple.CoreSimulator.SimRuntime.iOS-27-3"

// BootedAt is the lastUsedAt simctl gives a simulator the stub booted.
const BootedAt = "2026-12-28T10:00:00Z"

// The stubs. xcrun lists devices.json and runtimes.json, creates NEW-UDID,
// and boots a simulator by listing it booted, as prodcaptain-shop, at
// BootedAt; a shutdown lists it shut down. The emulator lists avds, and
// runs, with its serial in running, until adb's emu kill removes it. adb
// lists the serial in running, and its uiautomator can't read the screen
// once for each line in moving, nor can idb.
const (
	xcrunStub = `#!/bin/sh
stub=%s
printf 'xcrun %%s\n' "$*" >> "$stub/calls"
case "$1 $2" in
"simctl list")
  if [ "$4" = runtimes ]; then cat "$stub/runtimes.json"; else cat "$stub/devices.json"; fi
  exit 0 ;;
"simctl create") echo NEW-UDID; exit 0 ;;
"simctl boot") printf '{"devices":{"` + Runtime + `":[{"udid":"%%s","name":"prodcaptain-shop","state":"Booted","isAvailable":true,"lastUsedAt":"` + BootedAt + `"}]}}' "$3" > "$stub/devices.json"; exit 0 ;;
"simctl io") for a; do last=$a; done; echo png > "$last"; exit 0 ;;
"simctl shutdown")
  list=$(sed 's/"udid":"'"$3"'","name":"\([^"]*\)","state":"Booted"/"udid":"'"$3"'","name":"\1","state":"Shutdown"/' "$stub/devices.json") && printf '%%s\n' "$list" > "$stub/devices.json"
  exit 0 ;;
esac
exit 0
`
	adbStub = `#!/bin/sh
stub=%s
printf 'adb %%s\n' "$*" >> "$stub/calls"
case "$*" in
devices) echo "List of devices attached"; if [ -s "$stub/running" ]; then printf '%%s\tdevice\n' "$(cat "$stub/running")"; fi; exit 0 ;;
*"getprop sys.boot_completed") if [ -s "$stub/running" ]; then echo 1; else echo "error: device not found" >&2; exit 1; fi; exit 0 ;;
*"emu kill") rm -f "$stub/running"; exit 0 ;;
*"exec-out screencap -p") echo png; exit 0 ;;
*"uiautomator dump /dev/tty")
  if [ -s "$stub/moving" ]; then sed -i '' 1d "$stub/moving"; echo "ERROR: could not get idle state."; exit 0; fi
  echo '<?xml version="1.0"?><hierarchy rotation="0"><node text="Map"/></hierarchy>'; exit 0 ;;
esac
exit 0
`
	emulatorStub = `#!/bin/sh
stub=%s
printf 'emulator %%s\n' "$*" >> "$stub/calls"
if [ "$1" = -list-avds ]; then cat "$stub/avds" 2>/dev/null; exit 0; fi
while [ $# -gt 0 ]; do if [ "$1" = -port ]; then echo "emulator-$2" > "$stub/running"; fi; shift; done
# Runs, as the emulator does, until emu kill.
while [ -s "$stub/running" ]; do sleep 0.1; done
exit 0
`
	idbStub = `#!/bin/sh
stub=%s
printf 'idb %%s\n' "$*" >> "$stub/calls"
if [ "$1" = ui ] && [ -s "$stub/moving" ]; then sed -i '' 1d "$stub/moving"; echo "did not answer; retry the read" >&2; exit 1; fi
exit 0
`
)

// Stub is the device tools' stubs in a folder of the test's own.
type Stub struct {
	Dir          string
	Xcrun        string
	IDB          string
	IDBCompanion string
	Emulator     string
	ADB          string
}

// New writes the stubs, with no simulator, the runtime Runtime installed,
// and no AVD.
func New(t *testing.T) *Stub {
	t.Helper()
	dir := t.TempDir()
	write := func(name, script string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(script), 0o700); err != nil { // #nosec G306 -- a test stub
			t.Fatal(err)
		}
		return p
	}
	q := "'" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
	fill := func(script string) string { return strings.ReplaceAll(strings.Replace(script, "%s", q, 1), "%%", "%") }
	s := &Stub{
		Dir:          dir,
		Xcrun:        write("xcrun", fill(xcrunStub)),
		IDB:          write("idb", fill(idbStub)),
		IDBCompanion: write("idb_companion", "#!/bin/sh\nexit 0\n"),
		Emulator:     write("emulator", fill(emulatorStub)),
		ADB:          write("adb", fill(adbStub)),
	}
	s.Set(t, "devices.json", `{"devices":{}}`)
	s.Set(t, "runtimes.json", `{"runtimes":[{"identifier":"`+Runtime+`","isAvailable":true}]}`)
	return s
}

// Env is the stubs as the variables devices.Find reads.
func (s *Stub) Env() map[string]string {
	return map[string]string{EnvXcrun: s.Xcrun, EnvIDB: s.IDB, EnvIDBCompanion: s.IDBCompanion, EnvEmulator: s.Emulator, EnvADB: s.ADB}
}

// Set writes the stubs' file name: devices.json and runtimes.json, as simctl
// lists them; avds, as emulator -list-avds; running, the emulator's serial.
func (s *Stub) Set(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.Dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Calls are the stubs' calls so far, in order.
func (s *Stub) Calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.Dir, "calls"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// Called reports whether a call was exactly want.
func (s *Stub) Called(t *testing.T, want string) bool {
	t.Helper()
	for _, c := range s.Calls(t) {
		if c == want {
			return true
		}
	}
	return false
}

// StartEmulator starts the emulator stub on port, in a process group of its
// own, as a run starts the emulator, and returns its PID once adb lists its
// serial. It runs until adb's emu kill, or the test's end.
func (s *Stub) StartEmulator(t *testing.T, port int) int {
	t.Helper()
	cmd := exec.Command(s.Emulator, "-avd", "Pixel_8_API_35", "-read-only", "-port", strconv.Itoa(port)) // #nosec G204 -- the test's stub
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(s.Dir, "running"))
		_ = cmd.Process.Kill()
		<-done
	})
	for i := 0; ; i++ {
		if data, _ := os.ReadFile(filepath.Join(s.Dir, "running")); strings.TrimSpace(string(data)) == "emulator-"+strconv.Itoa(port) {
			return cmd.Process.Pid
		}
		if i > 200 {
			t.Fatal("the emulator stub did not start")
		}
		select {
		case <-done:
			t.Fatal("the emulator stub ended as it started")
		default:
		}
		time.Sleep(50 * time.Millisecond)
	}
}
