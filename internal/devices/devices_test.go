package devices

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/devices/devicestest"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// A check's sandbox may deny listening on loopback: the stubs' emulator
// takes a port no real one uses, whatever listens there.
func init() {
	portFree = func(string) bool { return true }
	BootTimeout = 20 * time.Second
}

// stubs are the recording stubs of the device tools (devicestest), as the
// tools a session runs.
type stubs struct {
	*devicestest.Stub
	tools Tools
}

func newStubs(t *testing.T) stubs {
	t.Helper()
	s := devicestest.New(t)
	return stubs{Stub: s, tools: Find(func(k string) string { return s.Env()[k] })}
}

func (s stubs) set(t *testing.T, name, text string) { t.Helper(); s.Set(t, name, text) }

func (s stubs) calls(t *testing.T) []string { t.Helper(); return s.Calls(t) }

func (s stubs) called(t *testing.T, want string) bool { t.Helper(); return s.Called(t, want) }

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
	t.Cleanup(func() { _ = Cleanup(ctx, runDir, io.Discard) })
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

// A device operation never writes a file outside the worktree, nor gives a
// device tool one, whatever links a check placed in the worktree: a link at
// the screenshot's name or its .part is replaced, never followed; a folder
// link out of the worktree and an app that leads out through a link are
// refused; the tool installs a copy made outside the worktree.
func TestDeviceOperationsStayInTheWorktree(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	runDir, worktree := newRun(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "authorized_keys")
	if err := os.WriteFile(secret, []byte("operator's key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := func(target, name string) {
		t.Helper()
		p := filepath.Join(worktree, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	link(secret, ".artifacts/android.png.part")
	link(secret, ".artifacts/ios.png")
	link(secret, ".artifacts/both.png")
	link(secret, ".artifacts/both.png.part")
	link(outside, "out")
	link(secret, "app.apk")
	if err := os.MkdirAll(filepath.Join(worktree, "Shop.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "Shop.app", "Shop"), []byte("binary"), 0o755); err != nil { // #nosec G306 -- a test app
		t.Fatal(err)
	}
	sess := Open(runDir, worktree, "shop", testCfg, s.tools)
	ctx := context.Background()
	t.Cleanup(func() { _ = Cleanup(ctx, runDir, io.Discard) })
	var out bytes.Buffer
	for _, op := range []struct {
		platform, path string
	}{
		{profile.PlatformAndroid, ".artifacts/android.png"},
		{profile.PlatformIOS, ".artifacts/ios.png"},
		{profile.PlatformAndroid, ".artifacts/both.png"},
		{profile.PlatformIOS, ".artifacts/both.png"},
	} {
		if exit, err := sess.Do(ctx, op.platform, []string{"screenshot", op.path}, &out); err != nil || exit != 0 {
			t.Fatalf("%s screenshot %s: exit %d, %v: %s", op.platform, op.path, exit, err, out.String())
		}
		p := filepath.Join(worktree, filepath.FromSlash(op.path))
		if info, err := os.Lstat(p); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s screenshot %s: %v, %v; want a file in place of the link", op.platform, op.path, info, err)
		}
		if data, err := os.ReadFile(p); err != nil || strings.TrimSpace(string(data)) != "png" {
			t.Errorf("%s screenshot %s = %q, %v; want the screen's png", op.platform, op.path, data, err)
		}
	}
	for _, op := range []struct {
		platform string
		args     []string
	}{
		{profile.PlatformAndroid, []string{"screenshot", "out/shot.png"}},
		{profile.PlatformIOS, []string{"screenshot", "out/shot.png"}},
		{profile.PlatformAndroid, []string{"install", "app.apk"}},
		{profile.PlatformIOS, []string{"install", "out"}},
	} {
		if _, err := sess.Do(ctx, op.platform, op.args, &out); !isRefusal(err) {
			t.Errorf("%s %v: %v; want a refusal, as it leads out of the worktree", op.platform, op.args, err)
		}
	}
	if data, err := os.ReadFile(secret); err != nil || string(data) != "operator's key\n" {
		t.Errorf("the file outside the worktree is now %q, %v; want it unchanged", data, err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the folder outside the worktree holds %d entries; want only the operator's file", len(entries))
	}
	// The app the tool installs is a copy outside the worktree.
	if exit, err := sess.Do(ctx, profile.PlatformIOS, []string{"install", "Shop.app"}, &out); err != nil || exit != 0 {
		t.Fatalf("install Shop.app: exit %d, %v", exit, err)
	}
	var installed string
	for _, c := range s.calls(t) {
		if p, ok := strings.CutPrefix(c, "xcrun simctl install NEW-UDID "); ok {
			installed = p
		}
		if strings.Contains(c, outside) || strings.Contains(c, worktree) {
			t.Errorf("a device tool got a path outside ProdCaptain's copy: %q", c)
		}
	}
	if installed == "" || filepath.Base(installed) != "Shop.app" {
		t.Fatalf("installed %q; want a copy of Shop.app; calls:\n%s", installed, strings.Join(s.calls(t), "\n"))
	}
	if _, err := os.Stat(installed); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the app's copy %s is still there after the install: %v", installed, err)
	}
}

// A stale record touches nothing: an emulator whose PID another process
// holds now, and whose serial another emulator holds, gets no emu kill and
// no signal; a simulator booted again since the run's boot is not shut down.
// Both records are dropped.
func TestCleanupLeavesDevicesTheRunNoLongerOwns(t *testing.T) {
	t.Parallel()
	s := newStubs(t)
	runDir, _ := newRun(t)
	// The operator's emulator now holds the serial.
	s.set(t, "running", "emulator-5554")
	other := exec.Command("sleep", "60")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	s.set(t, "devices.json", `{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-3":[{"udid":"SIM","name":"prodcaptain-shop","state":"Booted","isAvailable":true,"lastUsedAt":"2026-12-28T11:00:00Z"}]}}`)
	rec := Record{
		IOS: &IOSRecord{Xcrun: s.tools.Xcrun, UDID: "SIM", Name: "prodcaptain-shop", Booted: true, LastUsedAt: "2026-12-28T10:00:00Z"},
		Android: &AndroidRecord{Emulator: s.tools.Emulator, ADB: s.tools.ADB, AVD: "Pixel_8_API_35", Serial: "emulator-5554", Port: 5554,
			PID: other.Process.Pid, Identity: "1.000000"},
	}
	if err := writeRecord(runDir, rec); err != nil {
		t.Fatal(err)
	}
	if err := Cleanup(context.Background(), runDir, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range s.calls(t) {
		if strings.Contains(c, "emu kill") || strings.Contains(c, "shutdown") {
			t.Errorf("cleanup of a stale record ran %q", c)
		}
	}
	if err := other.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("the process that holds the recorded PID now was signalled: %v", err)
	}
	if _, found, _ := ReadRecord(runDir); found {
		t.Error("devices.json is still there after the cleanup of a stale record")
	}
}

// A run with no record starts no device tool at cleanup: a project with no
// mobile check keeps its workflow.
// The real uiautomator exits 0 with only an error while the screen moves:
// ui tries again, and never passes with no elements.
func TestUIFailsWithoutElements(t *testing.T) {
	t.Parallel()
	st := newStubs(t)
	runDir, worktree := newRun(t)
	s := Open(runDir, worktree, "shop", testCfg, st.tools)
	t.Cleanup(func() { _ = Cleanup(context.Background(), runDir, io.Discard) })
	ui := func(platform, moving string) (int, string) {
		t.Helper()
		st.Set(t, "moving", moving)
		var out bytes.Buffer
		code, err := s.Do(t.Context(), platform, []string{"ui"}, &out)
		if err != nil {
			t.Fatal(err)
		}
		return code, out.String()
	}
	if code, out := ui(profile.PlatformAndroid, "1\n"); code != 0 || !strings.Contains(out, `text="Map"`) || strings.Contains(out, "ERROR") {
		t.Errorf("ui on a screen that stops moving = %d, %q; want its elements alone", code, out)
	}
	if code, out := ui(profile.PlatformAndroid, strings.Repeat("1\n", uiTries+1)); code == 0 || !strings.Contains(out, "take a screenshot") {
		t.Errorf("ui on a screen that keeps moving = %d, %q; want a failure with its next action", code, out)
	}
	// A simulator that was restarted answers only once its accessibility
	// settings change; one that answers keeps them.
	woken := func() (n int) {
		for _, c := range st.calls(t) {
			if strings.Contains(c, "simctl spawn ") && strings.Contains(c, " defaults write com.apple.Accessibility ") {
				n++
			}
		}
		return n
	}
	if code, out := ui(profile.PlatformIOS, ""); code != 0 || woken() != 0 {
		t.Errorf("ui on a simulator that answers = %d, %q, with its settings changed %d times; want them kept", code, out, woken())
	}
	if code, out := ui(profile.PlatformIOS, "1\n"); code != 0 || woken() != 2 {
		t.Errorf("ui on a simulator that answers the second time = %d, %q, with its settings changed %d times; want both, once", code, out, woken())
	}
	if code, _ := ui(profile.PlatformIOS, strings.Repeat("1\n", uiTries+1)); code == 0 {
		t.Error("ui passed on a simulator that never answers")
	}
}

// idb leaves a companion running for each simulator it reached: the run ends
// its own simulator's, before the boot and with the simulator, and no other.
func TestCompanionsEndWithTheSimulator(t *testing.T) {
	t.Parallel()
	st := newStubs(t)
	exe := filepath.Join(st.Dir, "idb_companion")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nwhile :; do sleep 0.1; done\n"), 0o700); err != nil { // #nosec G306 -- a test stub
		t.Fatal(err)
	}
	companion := func(udid string) <-chan struct{} {
		t.Helper()
		cmd := exec.Command(exe, "--udid", udid, "--only", "simulator") // #nosec G204 -- the test's stub
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
		// Until the shell runs the stub, its arguments are not the companion's.
		time.Sleep(200 * time.Millisecond)
		return done
	}
	ended := func(done <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%s still runs", what)
		}
	}
	runDir, worktree := newRun(t)
	// IDs of this test's own: the other tests boot NEW-UDID at the same time.
	udid, other := "COMPANION-UDID", "ANOTHER-UDID"
	st.Set(t, "devices.json", `{"devices":{"`+devicestest.Runtime+`":[{"udid":"`+udid+`","name":"prodcaptain-shop","state":"Shutdown","isAvailable":true}]}}`)
	kept, stale := companion(other), companion(udid)
	sess := Open(runDir, worktree, "shop", testCfg, st.tools)
	if _, err := sess.Ensure(t.Context(), profile.PlatformIOS, io.Discard); err != nil {
		t.Fatal(err)
	}
	ended(stale, "a companion from before the boot")
	own := companion(udid)
	if err := Cleanup(t.Context(), runDir, io.Discard); err != nil {
		t.Fatal(err)
	}
	ended(own, "the run's companion")
	// Once before the boot, and once with the simulator: idb would keep
	// looking for the companion that ended.
	if n := strings.Count(strings.Join(st.calls(t), "\n"), "idb disconnect "+udid); n != 2 {
		t.Errorf("idb was told to forget the companion %d times, want 2", n)
	}
	select {
	case <-kept:
		t.Error("another simulator's companion was ended")
	default:
	}
}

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
