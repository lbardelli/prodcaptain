package app

import (
	"strings"

	"prodcaptain/internal/profile"
)

const devicesUsage = "prodcaptain profile devices ios [<profile>] --device-type=<id> --runtime=<id> [--json], " +
	"prodcaptain profile devices android [<profile>] --avd=<name> [--json], or prodcaptain profile devices ios|android none [<profile>] [--json]"

// devicesSet is `prodcaptain profile devices`'s result.
type devicesSet struct {
	Profile string          `json:"profile"`
	Devices profile.Devices `json:"devices"`
	Line    string          `json:"line"`
}

// profileDevices runs `prodcaptain profile devices` (J1.5, ADR-025): the iOS
// Simulator, by device type and OS runtime, that a run creates as
// prodcaptain-<project> and boots for its mobile checks, or the AVD it starts
// read-only; none removes one, which is refused while a check uses it. Only
// the operator runs it: no agent step is told of it or granted it.
func (a *app) profileDevices(args []string) (any, error) {
	var words []string
	var deviceType, runtime, avd string
	for _, s := range args {
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "--device-type="):
			deviceType = strings.TrimPrefix(s, "--device-type=")
		case strings.HasPrefix(s, "--runtime="):
			runtime = strings.TrimPrefix(s, "--runtime=")
		case strings.HasPrefix(s, "--avd="):
			avd = strings.TrimPrefix(s, "--avd=")
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "devices does not take %s\nusage: %s", s, devicesUsage)
		default:
			words = append(words, s)
		}
	}
	if len(words) < 2 || words[0] != "devices" || (words[1] != profile.PlatformIOS && words[1] != profile.PlatformAndroid) {
		return nil, errf(KindInvalidInput, "devices takes ios or android\nusage: %s", devicesUsage)
	}
	platform, rest := words[1], words[2:]
	remove := len(rest) > 0 && rest[0] == "none"
	if remove {
		rest = rest[1:]
	}
	if len(rest) > 1 {
		return nil, errf(KindInvalidInput, "devices takes at most one profile\nusage: %s", devicesUsage)
	}
	switch {
	case remove && (deviceType != "" || runtime != "" || avd != ""):
		return nil, errf(KindInvalidInput, "devices %s none takes no other setting\nusage: %s", platform, devicesUsage)
	case !remove && platform == profile.PlatformIOS && (deviceType == "" || runtime == "" || avd != ""):
		return nil, errf(KindInvalidInput, "devices ios takes --device-type and --runtime, as xcrun simctl list devicetypes and runtimes print them\nusage: %s", devicesUsage)
	case !remove && platform == profile.PlatformAndroid && (avd == "" || deviceType != "" || runtime != ""):
		return nil, errf(KindInvalidInput, "devices android takes --avd, as emulator -list-avds prints it\nusage: %s", devicesUsage)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	p, err := a.namedProfile(home, rest, devicesUsage)
	if err != nil {
		return nil, err
	}
	if platform == profile.PlatformIOS {
		var d *profile.IOSDevice
		if !remove {
			d = &profile.IOSDevice{DeviceType: deviceType, Runtime: runtime}
		}
		err = profile.SetIOSDevice(home, p, d)
	} else {
		var d *profile.AndroidDevice
		if !remove {
			d = &profile.AndroidDevice{AVD: avd}
		}
		err = profile.SetAndroidDevice(home, p, d)
	}
	if err != nil {
		return nil, checkRefused(err)
	}
	cfg, err := p.Devices()
	if err != nil {
		return nil, err
	}
	out := devicesSet{Profile: p.Path, Devices: cfg}
	switch {
	case remove:
		out.Line = "The profile " + p.Path + " has no " + platform + " device."
	case platform == profile.PlatformIOS:
		out.Line = "The profile " + p.Path + " has the iOS Simulator prodcaptain-" + p.ID + " (" + deviceType + ", " + runtime + "); a run creates it when it is missing and boots it when a mobile check first needs it."
	default:
		out.Line = "The profile " + p.Path + " has the Android emulator of the AVD " + avd + "; a run starts it read-only when a mobile check first needs it."
	}
	a.text("%s", out.Line)
	return out, nil
}
