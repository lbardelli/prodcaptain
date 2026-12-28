package devices

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"prodcaptain/internal/profile"
)

// Problem is a device tool, OS runtime or AVD a project's mobile checks
// need and this Mac lacks, with its next action.
type Problem struct {
	Message string
	Fix     string
}

// Preflight finds what the profile's mobile checks, on platforms, need and
// this Mac lacks (ADR-025): for iOS, Xcode's simulator tools, the OS runtime
// the profile names, idb and its companion; for Android, the emulator, adb
// and the profile's AVD. It starts no device. A project with no mobile check
// has no platform, and runs no tool.
func Preflight(ctx context.Context, tools Tools, cfg profile.Devices, platforms []string) []Problem {
	var out []Problem
	add := func(message, fix string) { out = append(out, Problem{Message: message, Fix: fix}) }
	if slices.Contains(platforms, profile.PlatformIOS) {
		switch {
		case cfg.IOS == nil:
			add("a check uses the iOS Simulator, and the profile names none", "prodcaptain profile devices ios --device-type=<id> --runtime=<id>")
		case tools.Xcrun == "":
			add("a check uses the iOS Simulator, and xcrun is not installed", XcodeFix)
		default:
			if msg, fix := iosRuntime(ctx, tools.Xcrun, cfg.IOS.Runtime); msg != "" {
				add(msg, fix)
			}
		}
		if tools.IDB == "" || tools.IDBCompanion == "" {
			add("a check uses the iOS Simulator, and idb or idb_companion is not installed: iOS input and reading the screen go through them", IDBFix)
		}
	}
	if slices.Contains(platforms, profile.PlatformAndroid) {
		switch {
		case cfg.Android == nil:
			add("a check uses the Android emulator, and the profile names no AVD", "prodcaptain profile devices android --avd=<name>")
		case tools.Emulator == "" || tools.ADB == "":
			add("a check uses the Android emulator, and the emulator or adb is not installed", AndroidFix)
		default:
			got, err := output(ctx, tools.Emulator, "-list-avds")
			if err != nil {
				add("emulator -list-avds failed: "+tail(got), AndroidFix)
			} else if !slices.Contains(strings.Fields(string(got)), cfg.Android.AVD) {
				add(fmt.Sprintf("the AVD %s the profile names doesn't exist on this Mac", cfg.Android.AVD),
					"make it in Android Studio's Device Manager, or name another with prodcaptain profile devices android --avd=<name>")
			}
		}
	}
	return out
}

// iosRuntime is the problem with the iOS runtime id, if any: missing, or not
// available.
func iosRuntime(ctx context.Context, xcrun, id string) (string, string) {
	got, err := output(ctx, xcrun, "simctl", "list", "-j", "runtimes")
	if err != nil {
		return "xcrun simctl list runtimes failed: " + tail(got), XcodeFix
	}
	var list struct {
		Runtimes []struct {
			Identifier  string `json:"identifier"`
			IsAvailable bool   `json:"isAvailable"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(got, &list); err != nil {
		return "xcrun simctl list runtimes: " + err.Error(), XcodeFix
	}
	for _, r := range list.Runtimes {
		if r.Identifier == id {
			if !r.IsAvailable {
				return "the iOS runtime " + id + " is installed but not available", "reinstall it in Xcode's Settings, Components, then run prodcaptain doctor"
			}
			return "", ""
		}
	}
	return "the iOS runtime " + id + " the profile names is not installed",
		"install it with xcodebuild -downloadPlatform iOS, or in Xcode's Settings, Components; or name an installed one with prodcaptain profile devices ios --runtime=<id>"
}
