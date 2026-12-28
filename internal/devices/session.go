package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"prodcaptain/internal/engine/interactive"
	"prodcaptain/internal/profile"
)

// Session is a run's use of its test devices in this process, the run's
// driver: the check service and certification share it, so each device boots
// once.
type Session struct {
	mu       sync.Mutex
	runDir   string
	worktree string
	project  string
	cfg      profile.Devices
	tools    Tools
	// ios and android are the devices assigned to the run, once booted.
	ios     *IOSRecord
	android *AndroidRecord
}

var (
	sessionsMu sync.Mutex
	sessions   = map[string]*Session{}
)

// Open is the session of the run in runDir, of project, on worktree, with
// the profile's devices cfg and the tools found. The first call of a run in
// this process makes it; a later one returns it, with the settings given now.
func Open(runDir, worktree, project string, cfg profile.Devices, tools Tools) *Session {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	s, ok := sessions[runDir]
	if !ok {
		s = &Session{runDir: runDir}
		sessions[runDir] = s
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.worktree, s.project, s.cfg, s.tools = worktree, project, cfg, tools
	return s
}

// forget drops the run's session: its devices are down, or about to be.
func forget(runDir string) {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	delete(sessions, runDir)
}

// Device is a device assigned to the run: its platform, and its simulator ID
// or emulator serial.
type Device struct {
	Platform string `json:"platform"`
	ID       string `json:"id"`
}

// BootTimeout bounds a device's boot.
var BootTimeout = 5 * time.Minute

// Ensure boots the run's device of platform, when it isn't booted for the
// run already, and returns it.
func (s *Session) Ensure(ctx context.Context, platform string, out io.Writer) (Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensure(ctx, platform, out)
}

func (s *Session) ensure(ctx context.Context, platform string, out io.Writer) (Device, error) {
	if err := configFor(s.cfg, platform); err != nil {
		return Device{}, err
	}
	if platform == profile.PlatformIOS {
		if s.ios == nil {
			if err := s.bootIOS(ctx, out); err != nil {
				return Device{}, err
			}
		}
		return Device{Platform: platform, ID: s.ios.UDID}, nil
	}
	if s.android == nil {
		if err := s.startAndroid(ctx, out); err != nil {
			return Device{}, err
		}
	}
	return Device{Platform: platform, ID: s.android.Serial}, nil
}

// simDevice is one simulator in `xcrun simctl list -j devices`.
type simDevice struct {
	UDID        string `json:"udid"`
	Name        string `json:"name"`
	State       string `json:"state"`
	IsAvailable bool   `json:"isAvailable"`
	LastUsedAt  string `json:"lastUsedAt"`
}

// allSimulators are the simulators of every runtime, by runtime, as simctl
// lists them.
func allSimulators(ctx context.Context, xcrun string) (map[string][]simDevice, error) {
	got, err := output(ctx, xcrun, "simctl", "list", "-j", "devices")
	if err != nil {
		return nil, fmt.Errorf("xcrun simctl list devices: %w: %s", err, tail(got))
	}
	var list struct {
		Devices map[string][]simDevice `json:"devices"`
	}
	if err := json.Unmarshal(got, &list); err != nil {
		return nil, fmt.Errorf("xcrun simctl list devices: %w", err)
	}
	return list.Devices, nil
}

// simulators are the simulators of runtime, as simctl lists them.
func simulators(ctx context.Context, xcrun, runtime string) ([]simDevice, error) {
	all, err := allSimulators(ctx, xcrun)
	return all[runtime], err
}

// simulatorByUDID is the simulator udid, as simctl lists it; nil when it
// lists none.
func simulatorByUDID(ctx context.Context, xcrun, udid string) (*simDevice, error) {
	all, err := allSimulators(ctx, xcrun)
	if err != nil {
		return nil, err
	}
	for _, list := range all {
		for i := range list {
			if list[i].UDID == udid {
				return &list[i], nil
			}
		}
	}
	return nil, nil
}

// bootIOS boots the run's simulator, prodcaptain-<project>, which it creates
// with the profile's device type and runtime when it is missing. One that is
// booted already, and that this run didn't boot, is refused: it is another
// run's, or the operator's.
func (s *Session) bootIOS(ctx context.Context, out io.Writer) error {
	xcrun, cfg := s.tools.Xcrun, s.cfg.IOS
	if xcrun == "" {
		return refuse("xcrun is not installed, and the run's iOS Simulator needs Xcode's simulator tools", XcodeFix)
	}
	name := SimulatorName(s.project)
	list, err := simulators(ctx, xcrun, cfg.Runtime)
	if err != nil {
		return refuse(err.Error(), "check that xcrun simctl list works, then resume this run")
	}
	var sim *simDevice
	for i := range list {
		if list[i].Name == name {
			sim = &list[i]
			break
		}
	}
	rec, _, err := ReadRecord(s.runDir)
	if err != nil {
		return err
	}
	if sim == nil {
		fmt.Fprintf(out, "prodcaptain: creating the project's simulator %s (%s, %s)\n", name, cfg.DeviceType, cfg.Runtime)
		got, err := output(ctx, xcrun, "simctl", "create", name, cfg.DeviceType, cfg.Runtime)
		udid := strings.TrimSpace(string(got))
		if err != nil || udid == "" || strings.ContainsAny(udid, " \n") {
			return refuse(fmt.Sprintf("the simulator %s could not be created: %v: %s", name, err, tail(got)),
				"check the device type and runtime with xcrun simctl list devicetypes and xcrun simctl list runtimes, correct them with prodcaptain profile devices ios, then resume this run")
		}
		sim = &simDevice{UDID: udid, Name: name, State: "Shutdown", IsAvailable: true}
	}
	// The run's own boot, only while simctl still gives the lastUsedAt it
	// recorded: one booted again since is another's.
	mine := rec.IOS != nil && rec.IOS.Booted && rec.IOS.UDID == sim.UDID && rec.IOS.LastUsedAt != "" && rec.IOS.LastUsedAt == sim.LastUsedAt
	switch {
	case sim.State == "Booted" && mine:
		s.ios = rec.IOS
		return nil
	case sim.State == "Booted":
		return refuse("the project's simulator "+name+" ("+sim.UDID+") is booted, and this run didn't boot it: another run of the project, or the operator, uses it",
			"stop that run with prodcaptain stop <run>, or shut the simulator down with xcrun simctl shutdown "+sim.UDID+", then resume this run")
	case sim.State != "Shutdown":
		return refuse("the project's simulator "+name+" ("+sim.UDID+") is "+sim.State,
			"wait for it to finish, or shut it down with xcrun simctl shutdown "+sim.UDID+", then resume this run")
	}
	ios := &IOSRecord{Xcrun: xcrun, IDB: s.tools.IDB, UDID: sim.UDID, Name: name, Booted: true, StartedAt: time.Now().UTC()}
	rec.IOS = ios
	if err := writeRecord(s.runDir, rec); err != nil {
		return err
	}
	fmt.Fprintf(out, "prodcaptain: booting the run's simulator %s (%s)\n", name, sim.UDID)
	// The simulator is shut down, so a companion it still has is stale.
	endCompanions(ctx, s.tools.IDB, sim.UDID, out)
	if err := boot(ctx, xcrun, name, sim.UDID, ios); err != nil {
		// Until its lastUsedAt is recorded, cleanup can't tell the
		// simulator is the run's: a boot that failed shuts it down here.
		_, _ = output(context.WithoutCancel(ctx), xcrun, "simctl", "shutdown", sim.UDID)
		return err
	}
	if err := writeRecord(s.runDir, rec); err != nil {
		return err
	}
	s.ios = ios
	return nil
}

// boot boots the simulator udid, named name, waits for its boot, and records
// the boot's lastUsedAt in ios: cleanup shuts the simulator down only while
// simctl still gives it.
func boot(ctx context.Context, xcrun, name, udid string, ios *IOSRecord) error {
	if got, err := output(ctx, xcrun, "simctl", "boot", udid); err != nil && !strings.Contains(string(got), "current state: Booted") {
		return refuse(fmt.Sprintf("the simulator %s could not boot: %v: %s", name, err, tail(got)),
			"read the error; if the simulator is broken, delete it with xcrun simctl delete "+udid+" so the run creates it again, then resume this run")
	}
	if got, err := outputWithin(ctx, BootTimeout, xcrun, "simctl", "bootstatus", udid, "-b"); err != nil {
		return refuse(fmt.Sprintf("the simulator %s did not finish booting: %v: %s", name, err, tail(got)), "resume this run; if it fails again, delete the simulator with xcrun simctl delete "+udid)
	}
	booted, err := simulatorByUDID(ctx, xcrun, udid)
	if err != nil {
		return refuse(err.Error(), "check that xcrun simctl list works, then resume this run")
	}
	if booted == nil || booted.LastUsedAt == "" {
		return refuse("the simulator "+name+" ("+udid+") booted, and simctl gives no lastUsedAt for it, which marks it as the run's",
			"update Xcode, then resume this run")
	}
	ios.LastUsedAt = booted.LastUsedAt
	return nil
}

// The ports an Android emulator may take: its console port, even, and its
// adb port, the next one.
const (
	firstEmulatorPort = 5554
	lastEmulatorPort  = 5682
)

// freePort is the first emulator port, from firstEmulatorPort, that adb
// lists no emulator on and that nothing on the Mac's loopback listens on,
// with the next one.
func freePort(ctx context.Context, adb string) (int, error) {
	got, err := output(ctx, adb, "devices")
	if err != nil {
		return 0, fmt.Errorf("adb devices: %w: %s", err, tail(got))
	}
	for port := firstEmulatorPort; port <= lastEmulatorPort; port += 2 {
		if strings.Contains(string(got), "emulator-"+strconv.Itoa(port)) {
			continue
		}
		if portFree("127.0.0.1:"+strconv.Itoa(port)) && portFree("127.0.0.1:"+strconv.Itoa(port+1)) {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no emulator port from %d to %d is free", firstEmulatorPort, lastEmulatorPort)
}

// EmulatorPorts are every port an emulator of a run may take: each console
// port and the adb port after it. A mobile check's seatbelt denies them all,
// as the emulator may start while the check runs.
func EmulatorPorts() []int {
	var ports []int
	for port := firstEmulatorPort; port <= lastEmulatorPort+1; port++ {
		ports = append(ports, port)
	}
	return ports
}

// portFree reports whether nothing listens on addr; a test that may not
// listen replaces it.
var portFree = free

func free(addr string) bool {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// startAndroid starts the profile's AVD, read-only so it never changes, on
// a port the run picks, with no window, and waits for its boot.
func (s *Session) startAndroid(ctx context.Context, out io.Writer) error {
	emulator, adb, avd := s.tools.Emulator, s.tools.ADB, s.cfg.Android.AVD
	switch {
	case emulator == "":
		return refuse("the Android emulator is not installed", AndroidFix)
	case adb == "":
		return refuse("adb is not installed", AndroidFix)
	}
	port, err := freePort(ctx, adb)
	if err != nil {
		return refuse(err.Error(), "stop an emulator you don't need with adb -s <serial> emu kill, then resume this run")
	}
	serial := "emulator-" + strconv.Itoa(port)
	rec, _, err := ReadRecord(s.runDir)
	if err != nil {
		return err
	}
	android := &AndroidRecord{Emulator: emulator, ADB: adb, AVD: avd, Serial: serial, Port: port, StartedAt: time.Now().UTC()}
	rec.Android = android
	if err := writeRecord(s.runDir, rec); err != nil {
		return err
	}
	logPath := filepath.Join(s.runDir, "emulator.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- the run's own folder
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "prodcaptain: starting the run's emulator %s from the AVD %s, read-only\n", serial, avd)
	cmd := exec.Command(emulator, "-avd", avd, "-read-only", "-port", strconv.Itoa(port), // #nosec G204 -- the emulator, with the profile's AVD
		"-no-window", "-no-audio", "-no-boot-anim", "-no-snapshot-save")
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return refuse("the emulator could not start: "+err.Error(), AndroidFix)
	}
	go func() {
		_ = cmd.Wait()
		_ = logFile.Close()
	}()
	android.PID = cmd.Process.Pid
	// The process's identity marks the emulator as the run's: cleanup stops
	// it only while its PID still has it.
	id, err := interactive.ReadProcessIdentity(android.PID)
	if err != nil {
		_ = killGroup(android.PID)
		return refuse(fmt.Sprintf("the emulator %s of the AVD %s ended as it started: %v", serial, avd, err),
			"read "+logPath+"; check that the AVD starts with "+emulator+" -avd "+avd+" -read-only, then resume this run")
	}
	android.Identity = id
	if err := writeRecord(s.runDir, rec); err != nil {
		return err
	}
	if err := waitBoot(ctx, adb, serial); err != nil {
		return refuse(fmt.Sprintf("the emulator %s of the AVD %s did not boot: %v", serial, avd, err),
			"read "+logPath+"; check that the AVD starts with "+emulator+" -avd "+avd+" -read-only, then resume this run")
	}
	s.android = android
	return nil
}

// waitBoot waits, within BootTimeout, for adb to list serial and for its
// boot to complete.
func waitBoot(ctx context.Context, adb, serial string) error {
	ctx, cancel := context.WithTimeout(ctx, BootTimeout)
	defer cancel()
	for {
		got, err := output(ctx, adb, "-s", serial, "shell", "getprop", "sys.boot_completed")
		if err == nil && strings.TrimSpace(string(got)) == "1" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("not booted within %s", BootTimeout)
		case <-time.After(2 * pollEvery):
		}
	}
}

// killGroup ends the process group of pid, the emulator's.
func killGroup(pid int) error {
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
		return err
	}
	for range 20 {
		if syscall.Kill(pid, 0) != nil {
			return nil
		}
		time.Sleep(pollEvery)
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}
