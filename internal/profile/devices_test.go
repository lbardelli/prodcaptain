package profile

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
)

// J1.5, ADR-025: the operator gives a project its test devices, then mobile
// checks that use them. A mobile check whose device the profile lacks, an
// unknown platform, a mobile check in the runtime, or removing a device a
// check uses, is refused with its fix, and the file stays as it was. A
// profile with no mobile check has no platform.
func TestDevicesAndMobileChecks(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeProfile(t, home, "p", `{"version": 1, "id": "p", "worktree": "/tmp/p", "lifecycle": "active", "context": {"docs": []}, "github": {"repo": "o/p", "base_branch": "main"},
  "checks": [{"id": "lint", "command": "make lint", "required": true, "timeout_s": 60}]}`)
	p, err := Load(home, "p")
	if err != nil {
		t.Fatal(err)
	}
	list, _ := p.Checks()
	if got := MobilePlatforms(list); len(got) != 0 {
		t.Fatalf("MobilePlatforms of a profile with no mobile check = %v; want none", got)
	}
	unchanged := func(why string) {
		t.Helper()
		data, err := os.ReadFile(p.Path)
		if err != nil || !bytes.Equal(data, p.Doc) {
			t.Errorf("%s: the file changed", why)
		}
	}
	smoke := Check{ID: "ios-smoke", Command: "scripts/ios-smoke", Required: true, TimeoutS: 900, Devices: []string{"ios"}, Artifacts: []string{".artifacts/ios"}}
	if _, err := AddChecks(home, p, []Check{smoke}); err == nil || !strings.Contains(err.Error(), "prodcaptain profile devices ios") {
		t.Errorf("a mobile check with no simulator: %v; want a refusal naming the command that sets it", err)
	}
	unchanged("a mobile check with no simulator")
	for _, c := range []Check{
		{ID: "x", Command: "c", TimeoutS: 1, Devices: []string{"windows"}},
		{ID: "x", Command: "c", TimeoutS: 1, Devices: []string{"ios", "ios"}},
	} {
		if err := ValidateCheck(c); err == nil {
			t.Errorf("devices %v: want a refusal", c.Devices)
		}
	}
	if err := SetIOSDevice(home, p, &IOSDevice{DeviceType: "iPhone SE", Runtime: "r"}); err == nil {
		t.Error("a device type with a space: want a refusal")
	}
	unchanged("a device type with a space")

	// The recovery the refusal names: set the simulator, then add the check.
	ios := &IOSDevice{DeviceType: "com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation", Runtime: "com.apple.CoreSimulator.SimRuntime.iOS-27-3"}
	if err := SetIOSDevice(home, p, ios); err != nil {
		t.Fatalf("SetIOSDevice: %v", err)
	}
	if err := SetAndroidDevice(home, p, &AndroidDevice{AVD: "Pixel_8_API_35"}); err != nil {
		t.Fatalf("SetAndroidDevice: %v", err)
	}
	if added, err := AddChecks(home, p, []Check{smoke}); err != nil || len(added) != 1 {
		t.Fatalf("AddChecks = %+v, %v; want ios-smoke added", added, err)
	}
	if added, err := AddChecks(home, p, []Check{smoke}); err != nil || len(added) != 0 {
		t.Errorf("the same check again = %+v, %v; want nothing added", added, err)
	}
	cfg, err := p.Devices()
	if err != nil || cfg.IOS == nil || *cfg.IOS != *ios || cfg.Android == nil || cfg.Android.AVD != "Pixel_8_API_35" {
		t.Fatalf("Devices = %+v, %v; want both as set", cfg, err)
	}
	list, _ = p.Checks()
	if got := MobilePlatforms(list); !slices.Equal(got, []string{"ios"}) {
		t.Errorf("MobilePlatforms = %v; want ios", got)
	}
	if err := SetIOSDevice(home, p, nil); err == nil || !strings.Contains(err.Error(), "check ios-smoke") {
		t.Errorf("removing a simulator in use: %v; want a refusal naming the check", err)
	}
	unchanged("removing a simulator in use")
	if err := SetAndroidDevice(home, p, nil); err != nil {
		t.Errorf("removing an emulator no check uses: %v", err)
	}
	if cfg, _ := p.Devices(); cfg.Android != nil {
		t.Errorf("the emulator is still set: %+v", cfg.Android)
	}
	if _, err := AddChecks(home, p, []Check{{ID: "a", Command: "c", Required: true, TimeoutS: 1, Devices: []string{"android"}}}); err == nil {
		t.Error("a check of a removed emulator: want a refusal")
	}
	if err := ValidateCheck(Check{ID: "x", Command: "c", TimeoutS: 1, Runtime: true, Devices: []string{"ios"}}); err == nil || !strings.Contains(err.Error(), "--runtime") {
		t.Errorf("a mobile check in the runtime: %v; want a refusal", err)
	}
}
