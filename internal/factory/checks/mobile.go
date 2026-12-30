package checks

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// KindDevice is a device operation the check service runs (ADR-025):
// `prodcaptain device <ios|android> <operation>`.
const KindDevice = "device"

// EnvExecutable names, in a mobile check, the prodcaptain executable whose
// `device` command reaches the run's devices.
const EnvExecutable = "PRODCAPTAIN"

// deviceSession is the run's session of its test devices, for profile p and
// the run in runDir on worktree.
func (r Runner) deviceSession(p *profile.Profile, runDir, worktree string) (*devices.Session, error) {
	cfg, err := p.Devices()
	if err != nil {
		return nil, err
	}
	return devices.Open(runDir, worktree, p.ID, cfg, devices.Find(r.getenv)), nil
}

// darwinDirs are the user's DARWIN_USER_TEMP_DIR and DARWIN_USER_CACHE_DIR,
// which an iOS build writes whatever TMPDIR says (ADR-025, Proof); none
// where getconf can't give them.
var darwinDirs = sync.OnceValue(func() []string {
	var dirs []string
	for _, name := range []string{"DARWIN_USER_TEMP_DIR", "DARWIN_USER_CACHE_DIR"} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		got, err := exec.CommandContext(ctx, "/usr/bin/getconf", name).Output() // #nosec G204 -- fixed arguments
		cancel()
		if d := strings.TrimSpace(string(got)); err == nil && filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
})

// mobileSpec makes spec the seatbelt of mobile check c, with env the
// variables of its grant on the run's check service at socket.
func mobileSpec(spec *sandbox.Spec, socket string, env []string) {
	if exe, err := os.Executable(); err == nil {
		env = append(env, EnvExecutable+"="+exe)
	}
	spec.ForMobile(darwinDirs(), devices.EmulatorPorts(), socket, env)
}

// EnvServicePort prefixes, in a mobile check, the variable that gives the
// Mac's port of a service's port in the VM: PRODCAPTAIN_PORT_<guest
// port>=<Mac port>.
const EnvServicePort = "PRODCAPTAIN_PORT_"

// forwardServices forwards, for a mobile check, every port of the run's
// service tasks that the run started in its VM to a port of the Mac's
// 127.0.0.1 the run picks, for the rest of the run (architecture, Reaching
// the run's services), and returns the variables that give the check each
// Mac port. A run that started no service in its VM forwards nothing.
func forwardServices(ctx context.Context, tr taskRunner, tasks []profile.Task, w io.Writer) ([]string, error) {
	rec, found, err := lima.ReadRecord(tr.runDir)
	if err != nil || !found || !rec.Started {
		return nil, err
	}
	var env []string
	for _, t := range tasks {
		if !t.Runtime || !t.Service || len(t.Ports) == 0 || !slices.Contains(rec.Services, t.ID) {
			continue
		}
		s, err := tr.vm()
		if err != nil {
			return nil, err
		}
		for _, port := range t.Ports {
			mac, err := s.Forward(ctx, t.ID, port, w)
			if err != nil {
				return nil, err
			}
			env = append(env, fmt.Sprintf("%s%d=%d", EnvServicePort, port, mac))
		}
	}
	return env, nil
}

// devicePlatforms are the platforms the edit step's agent may operate: those
// the profile's mobile checks use. A project with none has no device.
func devicePlatforms(list []profile.Check) []string { return profile.MobilePlatforms(list) }

// runDevice runs the device operation argv on the run's device of platform,
// for the request of grant g, with its output to w.
func (s *Service) runDevice(ctx context.Context, g *grant, p *profile.Profile, list []profile.Check, platform string, argv []string, w io.Writer, outPath string) (ran, error) {
	allowed := g.platforms
	if allowed == nil {
		allowed = devicePlatforms(list)
	}
	if !slices.Contains(allowed, platform) {
		if len(allowed) == 0 {
			return ran{}, &lima.Refusal{Reason: "no mobile check of the project uses the " + platform + " device, so the run has none",
				Next: "the operator registers a mobile check with prodcaptain profile add-check <id> --devices=" + platform}
		}
		return ran{}, &lima.Refusal{Reason: fmt.Sprintf("this request may use the %s device, not %s", strings.Join(allowed, " and "), platform),
			Next: "use prodcaptain device " + allowed[0] + " <operation>"}
	}
	perm, err := p.Permissions()
	if err != nil {
		return ran{}, err
	}
	if id := simulatorOf(platform); !perm.Allows(id) {
		return ran{}, NeedsPermission(id, "this device operation runs on "+deviceWords[platform])
	}
	sess, err := s.r.deviceSession(p, s.runDir, s.worktree)
	if err != nil {
		return ran{}, err
	}
	start := time.Now()
	exit, err := sess.Do(ctx, platform, argv, w)
	if err != nil {
		return ran{}, err
	}
	return exitRan(exit, time.Since(start), int(devicesOpTimeout/time.Second), outPath, false), nil
}

// devicesOpTimeout is how long one device operation may run.
const devicesOpTimeout = 5 * time.Minute
