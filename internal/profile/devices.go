package profile

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The test device platforms a mobile check may use (ADR-025).
const (
	PlatformIOS     = "ios"
	PlatformAndroid = "android"
)

// Platforms are the test device platforms, in order.
var Platforms = []string{PlatformIOS, PlatformAndroid}

// IOSDevice is the profile's iOS Simulator (ADR-025): ProdCaptain creates the
// simulator prodcaptain-<project> with this device type and OS runtime when
// it is missing.
type IOSDevice struct {
	// DeviceType is the simulator's device type identifier, as `xcrun simctl
	// list devicetypes` gives it.
	DeviceType string `json:"device_type"`
	// Runtime is the iOS runtime identifier, as `xcrun simctl list runtimes`
	// gives it.
	Runtime string `json:"runtime"`
}

// AndroidDevice is the profile's Android emulator (ADR-025): the AVD the
// operator made for the project's tests, which a run starts read-only.
type AndroidDevice struct {
	// AVD is the AVD's name, as `emulator -list-avds` gives it.
	AVD string `json:"avd"`
}

// Devices are the profile's test devices; a platform the profile doesn't
// configure is nil.
type Devices struct {
	IOS     *IOSDevice     `json:"ios,omitempty"`
	Android *AndroidDevice `json:"android,omitempty"`
}

// Devices are the profile's test devices, the zero value when it has none.
func (p *Profile) Devices() (Devices, error) {
	var shape struct {
		Devices Devices `json:"devices"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return Devices{}, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return shape.Devices, nil
}

// MobilePlatforms are the platforms the profile's checks use, in Platforms
// order: none for a project with no mobile check, which then starts no
// simulator, emulator or device tool.
func MobilePlatforms(list []Check) []string {
	var out []string
	for _, platform := range Platforms {
		for _, c := range list {
			if c.NotApplicableReason == nil && slices.Contains(c.Devices, platform) {
				out = append(out, platform)
				break
			}
		}
	}
	return out
}

// deviceWordRe is a device setting: one word, as it is an argument of a
// device tool.
var deviceWordRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// SetIOSDevice gives the profile p its iOS Simulator (prodcaptain profile
// devices ios); nil removes it, which is refused while a check uses it.
func SetIOSDevice(home string, p *Profile, d *IOSDevice) error {
	if d != nil {
		for name, v := range map[string]string{"--device-type": d.DeviceType, "--runtime": d.Runtime} {
			if !deviceWordRe.MatchString(v) {
				return &CheckError{Message: fmt.Sprintf("%s %q is not one identifier", name, v),
					Fix: "give the identifier as xcrun simctl list devicetypes or runtimes prints it, such as com.apple.CoreSimulator.SimDeviceType.iPhone-SE-3rd-generation"}
			}
		}
	}
	return setDevice(home, p, PlatformIOS, d == nil, func() any {
		return map[string]any{"device_type": d.DeviceType, "runtime": d.Runtime}
	})
}

// SetAndroidDevice gives the profile p its Android emulator (prodcaptain
// profile devices android); nil removes it, which is refused while a check
// uses it.
func SetAndroidDevice(home string, p *Profile, d *AndroidDevice) error {
	if d != nil && !deviceWordRe.MatchString(d.AVD) {
		return &CheckError{Message: fmt.Sprintf("--avd %q is not one AVD name", d.AVD), Fix: "give the AVD's name as emulator -list-avds prints it"}
	}
	return setDevice(home, p, PlatformAndroid, d == nil, func() any { return map[string]any{"avd": d.AVD} })
}

func setDevice(home string, p *Profile, platform string, remove bool, entry func() any) error {
	return changeDoc(home, p, func(doc map[string]any) error {
		devices, _ := doc["devices"].(map[string]any)
		if remove {
			if users := deviceUsers(doc, platform); len(users) > 0 {
				return &CheckError{Message: "the " + platform + " device is in use by " + strings.Join(users, ", "),
					Fix: "remove " + platform + " from their devices in " + p.Path + " first, or keep the device"}
			}
			delete(devices, platform)
			if len(devices) == 0 {
				delete(doc, "devices")
			}
			return nil
		}
		if devices == nil {
			devices = map[string]any{}
		}
		devices[platform] = entry()
		doc["devices"] = devices
		return nil
	})
}

// deviceUsers names the checks of doc that use platform.
func deviceUsers(doc map[string]any, platform string) []string {
	var users []string
	list, _ := doc["checks"].([]any)
	for _, item := range list {
		m, _ := item.(map[string]any)
		devices, _ := m["devices"].([]any)
		for _, d := range devices {
			if d == platform {
				users = append(users, "check "+fmt.Sprint(m["id"]))
			}
		}
	}
	return users
}
