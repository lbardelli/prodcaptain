package devices

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/profile"
)

// settingsApp is an app each platform always has.
var settingsApp = map[string]string{"ios": "com.apple.Preferences", "android": "com.android.settings"}

// The device operations and the cleanup on real devices, which no stub can
// stand for. PRODCAPTAIN_LIVE_IOS is "<device type>,<runtime>", and
// PRODCAPTAIN_LIVE_AVD the name of an AVD; each platform runs only when its
// variable is set. The simulator it makes, prodcaptain-livetest, is deleted.
func TestDevicesLive(t *testing.T) {
	ios, avd := os.Getenv("PRODCAPTAIN_LIVE_IOS"), os.Getenv("PRODCAPTAIN_LIVE_AVD")
	if ios == "" && avd == "" {
		t.Skip("set PRODCAPTAIN_LIVE_IOS or PRODCAPTAIN_LIVE_AVD to run it")
	}
	// The stubs' settings, which this package's tests start with.
	boot, port := BootTimeout, portFree
	BootTimeout, portFree = 5*time.Minute, free
	t.Cleanup(func() { BootTimeout, portFree = boot, port })
	var cfg profile.Devices
	var platforms []string
	if kind, runtime, ok := strings.Cut(ios, ","); ok {
		cfg.IOS = &profile.IOSDevice{DeviceType: kind, Runtime: runtime}
		platforms = append(platforms, "ios")
	}
	if avd != "" {
		cfg.Android = &profile.AndroidDevice{AVD: avd}
		platforms = append(platforms, "android")
	}
	tools := Find(os.Getenv)
	if problems := Preflight(t.Context(), tools, cfg, platforms); len(problems) > 0 {
		t.Fatalf("preflight: %+v", problems)
	}
	for _, platform := range platforms {
		t.Run(platform, func(t *testing.T) {
			runDir, worktree := t.TempDir(), t.TempDir()
			s := Open(runDir, worktree, "livetest", cfg, tools)
			var out bytes.Buffer
			t.Cleanup(func() { _ = Cleanup(context.Background(), runDir, &out); t.Log(out.String()) })
			dev, err := s.Ensure(t.Context(), platform, &out)
			if err != nil {
				t.Fatal(err)
			}
			if platform == "ios" {
				t.Cleanup(func() { _ = exec.Command(tools.Xcrun, "simctl", "delete", dev.ID).Run() }) // #nosec G204
			}
			if code, err := s.Do(t.Context(), platform, []string{"screenshot", "map.png"}, &out); code != 0 || err != nil {
				t.Errorf("screenshot = %d, %v", code, err)
			}
			if b, err := os.ReadFile(filepath.Join(worktree, "map.png")); err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) {
				t.Errorf("the screenshot is no PNG: %d bytes, %v", len(b), err)
			}
			for _, op := range [][]string{{"launch", settingsApp[platform]}, {"tap", "150", "300"}, {"ui"}, {"open-url", "https://example.com"}, {"info"}} {
				if code, err := s.Do(t.Context(), platform, op, &out); code != 0 || err != nil {
					t.Errorf("%v = %d, %v", op, code, err)
				}
			}
			if _, err := s.Do(t.Context(), platform, []string{"info", "--device=other"}, &out); err == nil {
				t.Error("an operation on another device was not refused")
			}
			if err := Cleanup(context.Background(), runDir, &out); err != nil {
				t.Fatal(err)
			}
			if _, found, _ := ReadRecord(runDir); found {
				t.Error("the record is still there after the cleanup")
			}
			if platform == "ios" {
				if sim, err := simulatorByUDID(t.Context(), tools.Xcrun, dev.ID); err != nil || sim == nil || sim.State != "Shutdown" {
					t.Errorf("after the cleanup the simulator is %+v, %v; want it shut down", sim, err)
				}
				if err := exec.Command("/usr/bin/pgrep", "-f", "idb_companion --udid "+dev.ID).Run(); err == nil { // #nosec G204
					t.Error("after the cleanup the simulator's idb_companion still runs")
				}
				// The next run boots the same simulator, and idb must reach it.
				next := Open(t.TempDir(), worktree, "livetest", cfg, tools)
				defer func() { _ = Cleanup(context.Background(), next.runDir, &out) }()
				if code, err := next.Do(t.Context(), platform, []string{"ui"}, &out); code != 0 || err != nil {
					t.Errorf("ui on the second boot = %d, %v", code, err)
				}
			} else {
				// adb lists it, offline, for a moment after it ends.
				for i := 0; listed(t.Context(), tools.ADB, dev.ID); i++ {
					if i == 20 {
						t.Fatal("after the cleanup adb still lists the emulator")
					}
					time.Sleep(pollEvery)
				}
			}
		})
	}
}
