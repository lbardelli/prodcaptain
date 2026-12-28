package devices

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// The recording stubs of the device tools: each appends "<tool> <args>" to
// calls, and answers as the real one would for what the package asks. No
// simulator or emulator starts.
const (
	xcrunStub = `#!/bin/sh
stub=%s
printf 'xcrun %%s\n' "$*" >> "$stub/calls"
case "$1 $2" in
"simctl list")
  if [ "$4" = runtimes ]; then cat "$stub/runtimes.json"; else cat "$stub/devices.json"; fi
  exit 0 ;;
"simctl create") echo NEW-UDID; exit 0 ;;
"simctl io") for a; do last=$a; done; echo png > "$last"; exit 0 ;;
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
esac
exit 0
`
	emulatorStub = `#!/bin/sh
stub=%s
printf 'emulator %%s\n' "$*" >> "$stub/calls"
if [ "$1" = -list-avds ]; then cat "$stub/avds" 2>/dev/null; exit 0; fi
while [ $# -gt 0 ]; do if [ "$1" = -port ]; then echo "emulator-$2" > "$stub/running"; fi; shift; done
exit 0
`
	idbStub = `#!/bin/sh
stub=%s
printf 'idb %%s\n' "$*" >> "$stub/calls"
exit 0
`
)

// A check's sandbox may deny listening on loopback: the stubs' emulator
// takes a port no real one uses, whatever listens there.
func init() {
	portFree = func(string) bool { return true }
	BootTimeout = 20 * time.Second
}

type stubs struct {
	dir   string
	tools Tools
}

func newStubs(t *testing.T) stubs {
	t.Helper()
	dir := t.TempDir()
	write := func(name, script string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(strings.ReplaceAll(script, "%%", "%")), 0o700); err != nil { // #nosec G306 -- a test stub
			t.Fatal(err)
		}
		return p
	}
	q := "'" + dir + "'"
	tools := Tools{
		Xcrun:        write("xcrun", strings.Replace(xcrunStub, "%s", q, 1)),
		IDB:          write("idb", strings.Replace(idbStub, "%s", q, 1)),
		IDBCompanion: write("idb_companion", "#!/bin/sh\nexit 0\n"),
		Emulator:     write("emulator", strings.Replace(emulatorStub, "%s", q, 1)),
		ADB:          write("adb", strings.Replace(adbStub, "%s", q, 1)),
	}
	s := stubs{dir: dir, tools: tools}
	s.set(t, "devices.json", `{"devices":{}}`)
	s.set(t, "runtimes.json", `{"runtimes":[{"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-27-3","isAvailable":true}]}`)
	return s
}

func (s stubs) set(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s stubs) calls(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.dir, "calls"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func (s stubs) called(t *testing.T, want string) bool {
	t.Helper()
	for _, c := range s.calls(t) {
		if c == want {
			return true
		}
	}
	return false
}

var testCfg = profile.Devices{
	IOS:     &profile.IOSDevice{DeviceType: "com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation", Runtime: "com.apple.CoreSimulator.SimRuntime.iOS-27-3"},
	Android: &profile.AndroidDevice{AVD: "Pixel_8_API_35"},
}

func newRun(t *testing.T) (runDir, worktree string) {
	t.Helper()
	return t.TempDir(), t.TempDir()
}

func isRefusal(err error) bool {
	var r *lima.Refusal
	return errors.As(err, &r)
}

// The iOS Simulator: created when missing, booted for the run, recorded
// before it boots, and every operation on its UDID alone; cleanup shuts down
// exactly that one.
func TestIOSSimulatorBelongsToTheRun(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	runDir, worktree := newRun(t)
	sess := Open(runDir, worktree, "shop", testCfg, s.tools)
	var out bytes.Buffer
	ctx := context.Background()
	if exit, err := sess.Do(ctx, profile.PlatformIOS, []string{"tap", "10", "20"}, &out); err != nil || exit != 0 {
		t.Fatalf("tap: exit %d, %v: %s", exit, err, out.String())
	}
	for _, want := range []string{
		"xcrun simctl create prodcaptain-shop com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation com.apple.CoreSimulator.SimRuntime.iOS-27-3",
		"xcrun simctl boot NEW-UDID",
		"idb ui tap --udid NEW-UDID 10 20",
	} {
		if !s.called(t, want) {
			t.Errorf("no call %q; calls:\n%s", want, strings.Join(s.calls(t), "\n"))
		}
	}
	rec, found, err := ReadRecord(runDir)
	if err != nil || !found || rec.IOS == nil || rec.IOS.UDID != "NEW-UDID" || !rec.IOS.Booted {
		t.Fatalf("devices.json = %+v, found %v, %v; want the booted NEW-UDID", rec, found, err)
	}
	if exit, err := sess.Do(ctx, profile.PlatformIOS, []string{"screenshot", ".artifacts/ios-map.png"}, &out); err != nil || exit != 0 {
		t.Fatalf("screenshot: exit %d, %v", exit, err)
	}
	if data, err := os.ReadFile(filepath.Join(worktree, ".artifacts", "ios-map.png")); err != nil || strings.TrimSpace(string(data)) != "png" {
		t.Errorf("the screenshot = %q, %v; want the stub's png", data, err)
	}
	// Booted once: the second operation reuses the device.
	boots := 0
	for _, c := range s.calls(t) {
		if strings.HasPrefix(c, "xcrun simctl boot ") {
			boots++
		}
	}
	if boots != 1 {
		t.Errorf("the simulator booted %d times, want 1", boots)
	}
	if err := Cleanup(ctx, runDir, &out); err != nil {
		t.Fatal(err)
	}
	if !s.called(t, "xcrun simctl shutdown NEW-UDID") {
		t.Errorf("cleanup did not shut down NEW-UDID; calls:\n%s", strings.Join(s.calls(t), "\n"))
	}
	if _, found, _ := ReadRecord(runDir); found {
		t.Error("devices.json is still there after the cleanup")
	}
}

// An operation that names another device is refused, and runs nothing on
// it; so is an argument that leads out of the worktree.
func TestOperationRefusesAnotherDevice(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	runDir, worktree := newRun(t)
	sess := Open(runDir, worktree, "shop", testCfg, s.tools)
	var out bytes.Buffer
	ctx := context.Background()
	_, err := sess.Do(ctx, profile.PlatformIOS, []string{"launch", "com.example.app", "--device=OPERATOR-UDID"}, &out)
	if !isRefusal(err) || !strings.Contains(err.Error(), "OPERATOR-UDID") || !strings.Contains(err.Error(), "not assigned to this run") {
		t.Fatalf("launch on another simulator: %v; want a refusal naming it", err)
	}
	for _, c := range s.calls(t) {
		if strings.Contains(c, "launch") || strings.Contains(c, "OPERATOR-UDID") {
			t.Errorf("the refused operation ran: %q", c)
		}
	}
	// The recovery its next action gives: the run's own device.
	if exit, err := sess.Do(ctx, profile.PlatformIOS, []string{"launch", "com.example.app", "--device=NEW-UDID"}, &out); err != nil || exit != 0 {
		t.Fatalf("launch on the run's simulator: exit %d, %v", exit, err)
	}
	if !s.called(t, "xcrun simctl launch NEW-UDID com.example.app") {
		t.Errorf("no launch on NEW-UDID; calls:\n%s", strings.Join(s.calls(t), "\n"))
	}
	_, err = sess.Do(ctx, profile.PlatformAndroid, []string{"tap", "1", "2", "--device=emulator-5554x"}, &out)
	if !isRefusal(err) || !strings.Contains(err.Error(), "emulator-5554x") {
		t.Fatalf("tap on another emulator: %v; want a refusal naming it", err)
	}
	for _, args := range [][]string{{"screenshot", "../outside.png"}, {"install", "/tmp/app.apk"}, {"teleport"}, {"tap", "1"}, {"reverse", "8081"}} {
		if _, err := sess.Do(ctx, profile.PlatformIOS, args, &out); !isRefusal(err) {
			t.Errorf("ios %v: %v; want a refusal", args, err)
		}
	}
}

// A simulator of the project that is booted and that the run didn't boot is
// refused, and never shut down by the run's cleanup.
func TestIOSRefusesASimulatorItDidNotBoot(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	s.set(t, "devices.json", `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-3":[{"udid":"OTHER","name":"prodcaptain-shop","state":"Booted","isAvailable":true}]}}`)
	runDir, worktree := newRun(t)
	sess := Open(runDir, worktree, "shop", testCfg, s.tools)
	var out bytes.Buffer
	_, err := sess.Do(context.Background(), profile.PlatformIOS, []string{"info"}, &out)
	if !isRefusal(err) || !strings.Contains(err.Error(), "didn't boot it") {
		t.Fatalf("a booted simulator of another: %v; want a refusal", err)
	}
	if err := Cleanup(context.Background(), runDir, &out); err != nil {
		t.Fatal(err)
	}
	for _, c := range s.calls(t) {
		if strings.Contains(c, "shutdown") || strings.Contains(c, "boot OTHER") {
			t.Errorf("the run touched a simulator it didn't boot: %q", c)
		}
	}
}

// The Android emulator: the profile's AVD, read-only, on a port the run
// picks, every operation with -s and its serial; cleanup stops it.
func TestAndroidEmulatorBelongsToTheRun(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	runDir, worktree := newRun(t)
	sess := Open(runDir, worktree, "shop", testCfg, s.tools)
	var out bytes.Buffer
	ctx := context.Background()
	if exit, err := sess.Do(ctx, profile.PlatformAndroid, []string{"reverse", "8081"}, &out); err != nil || exit != 0 {
		t.Fatalf("reverse: exit %d, %v: %s", exit, err, out.String())
	}
	rec, found, err := ReadRecord(runDir)
	if err != nil || !found || rec.Android == nil || rec.Android.Serial == "" || rec.Android.PID == 0 {
		t.Fatalf("devices.json = %+v, %v, %v; want the started emulator", rec.Android, found, err)
	}
	serial := rec.Android.Serial
	started := false
	for _, c := range s.calls(t) {
		if strings.HasPrefix(c, "emulator -avd Pixel_8_API_35 -read-only -port ") && strings.Contains(c, "-no-window") {
			started = true
		}
	}
	if !started {
		t.Errorf("the AVD was not started read-only with no window; calls:\n%s", strings.Join(s.calls(t), "\n"))
	}
	if !s.called(t, "adb -s "+serial+" reverse tcp:8081 tcp:8081") {
		t.Errorf("no reverse on %s; calls:\n%s", serial, strings.Join(s.calls(t), "\n"))
	}
	if exit, err := sess.Do(ctx, profile.PlatformAndroid, []string{"type", "it's me"}, &out); err != nil || exit != 0 {
		t.Fatalf("type: exit %d, %v", exit, err)
	}
	if !s.called(t, "adb -s "+serial+` shell 'input' 'text' 'it'\''s%sme'`) {
		t.Errorf("the text was not quoted for the device's shell; calls:\n%s", strings.Join(s.calls(t), "\n"))
	}
	if exit, err := sess.Do(ctx, profile.PlatformAndroid, []string{"screenshot", "shots/android-map.png"}, &out); err != nil || exit != 0 {
		t.Fatalf("screenshot: exit %d, %v", exit, err)
	}
	if data, err := os.ReadFile(filepath.Join(worktree, "shots", "android-map.png")); err != nil || strings.TrimSpace(string(data)) != "png" {
		t.Errorf("the screenshot = %q, %v", data, err)
	}
	for _, c := range s.calls(t) {
		if strings.HasPrefix(c, "adb ") && c != "adb devices" && !strings.HasPrefix(c, "adb -s "+serial+" ") {
			t.Errorf("an adb call not scoped to the run's serial: %q", c)
		}
	}
	if err := Cleanup(ctx, runDir, &out); err != nil {
		t.Fatal(err)
	}
	if !s.called(t, "adb -s "+serial+" emu kill") {
		t.Errorf("cleanup did not stop %s; calls:\n%s", serial, strings.Join(s.calls(t), "\n"))
	}
	if _, found, _ := ReadRecord(runDir); found {
		t.Error("devices.json is still there after the cleanup")
	}
}

// A run with no record starts no device tool at cleanup: a project with no
// mobile check keeps its workflow.
func TestCleanupWithoutRecordRunsNothing(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	runDir, _ := newRun(t)
	if err := Cleanup(context.Background(), runDir, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := s.calls(t); len(got) != 0 {
		t.Errorf("cleanup with no devices.json ran %v", got)
	}
	if got := Preflight(context.Background(), s.tools, testCfg, nil); len(got) != 0 {
		t.Errorf("preflight with no mobile check found %v", got)
	}
	if got := s.calls(t); len(got) != 0 {
		t.Errorf("preflight with no mobile check ran %v", got)
	}
}

// Preflight names what is missing with its next action, and following it
// clears the problem.
func TestPreflightNamesTheFix(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	ctx := context.Background()
	both := []string{profile.PlatformIOS, profile.PlatformAndroid}
	cfg := testCfg
	cfg.IOS = &profile.IOSDevice{DeviceType: testCfg.IOS.DeviceType, Runtime: "com.apple.CoreSimulator.SimRuntime.iOS-99-0"}
	got := Preflight(ctx, s.tools, cfg, both)
	text := ""
	for _, p := range got {
		text += p.Message + " -> " + p.Fix + "\n"
	}
	if len(got) != 2 || !strings.Contains(text, "iOS-99-0 the profile names is not installed") || !strings.Contains(text, "xcodebuild -downloadPlatform iOS") ||
		!strings.Contains(text, "AVD Pixel_8_API_35") || !strings.Contains(text, "Device Manager") {
		t.Fatalf("preflight found:\n%s\nwant the missing runtime and AVD, each with its fix", text)
	}
	// The fixes: an installed runtime, and the AVD made.
	s.set(t, "avds", "Pixel_8_API_35\n")
	if got := Preflight(ctx, s.tools, testCfg, both); len(got) != 0 {
		t.Errorf("after the fixes preflight still found %v", got)
	}
	missing := Preflight(ctx, Tools{}, testCfg, both)
	text = ""
	for _, p := range missing {
		text += p.Message + " -> " + p.Fix + "\n"
	}
	for _, want := range []string{XcodeFix, IDBFix, AndroidFix} {
		if !strings.Contains(text, want) {
			t.Errorf("with no tools, preflight gave:\n%s\nwant the fix %q", text, want)
		}
	}
}
