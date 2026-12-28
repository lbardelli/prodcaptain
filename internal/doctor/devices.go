package doctor

import (
	"context"
	"fmt"
	"strings"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/profile"
)

// DevicesCheck is the check of each project's test devices (ADR-025): the
// device tools, OS runtime and AVD its mobile checks need.
const DevicesCheck = "devices"

// checkDevices: a project with a mobile check needs Xcode's simulator tools,
// the iOS runtime its profile names, idb and its companion for iOS, and the
// emulator, adb and its AVD for Android (J1.2, J3.1). ProdCaptain never
// installs them: each problem names the fix. It starts no device, and a
// project with no mobile check runs no device tool.
func checkDevices(ctx context.Context, e Env) Result {
	list, stop := projectProfiles(e)
	if stop != nil {
		return *stop
	}
	res := Result{Status: StatusOK, Problems: []Problem{}}
	var summaries []string
	for _, p := range list {
		checks, err := p.Checks()
		if err != nil {
			continue
		}
		platforms := profile.MobilePlatforms(checks)
		if len(platforms) == 0 {
			continue
		}
		cfg, err := p.Devices()
		if err != nil {
			res.Problems = append(res.Problems, Problem{Message: "project " + p.ID + ": " + err.Error(), Fix: "correct the profile " + p.Path})
			continue
		}
		found := devices.Preflight(ctx, devices.Find(e.Getenv), cfg, platforms)
		for _, f := range found {
			res.Problems = append(res.Problems, Problem{Message: "project " + p.ID + ": " + f.Message, Fix: f.Fix})
		}
		if len(found) == 0 {
			summaries = append(summaries, fmt.Sprintf("%s: %s ready", p.ID, strings.Join(platforms, " and ")))
		}
	}
	if len(res.Problems) > 0 {
		res.Status = StatusProblem
		res.Summary = fmt.Sprintf("%d test device problems", len(res.Problems))
		return res
	}
	if len(summaries) == 0 {
		return Result{Status: StatusSkipped, Summary: "no project has a mobile check"}
	}
	res.Summary = strings.Join(summaries, "; ")
	return res
}
