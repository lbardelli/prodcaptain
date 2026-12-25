package milestone

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/steps"
)

// The macOS power tools a milestone run's driver runs (ADR-021): only these
// paths, never one found on PATH.
const (
	Caffeinate = "/usr/bin/caffeinate"
	Pmset      = "/usr/bin/pmset"
)

// Power keeps the Mac awake while a driver works, and tells whether it is on
// battery.
type Power interface {
	// KeepAwake starts what keeps the Mac awake until the process pid ends.
	KeepAwake(pid int) error
	// OnBattery tells whether the Mac draws from its battery now.
	OnBattery(ctx context.Context) (bool, error)
}

// MacPower is the Mac's own: caffeinate and pmset.
type MacPower struct{}

// AwakeCommand is the command that keeps the Mac from sleeping by itself
// until the process pid ends, however it ends: `caffeinate -i -w <pid>`.
func AwakeCommand(pid int) *exec.Cmd {
	return exec.Command(Caffeinate, "-i", "-w", strconv.Itoa(pid)) // #nosec G204 -- a fixed path and a number
}

// KeepAwake starts AwakeCommand(pid), and reaps it once it ends.
func (MacPower) KeepAwake(pid int) error {
	cmd := AwakeCommand(pid)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// OnBattery reads `pmset -g batt`, whose first line names the power source.
func (MacPower) OnBattery(ctx context.Context) (bool, error) {
	out, err := exec.CommandContext(ctx, Pmset, "-g", "batt").Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return false, err
	}
	return BatteryPowered(string(out)), nil
}

// BatteryPowered tells whether the output of `pmset -g batt` says the Mac
// draws from its battery.
func BatteryPowered(out string) bool {
	first, _, _ := strings.Cut(out, "\n")
	return strings.Contains(first, "'Battery Power'")
}

// awake are the run IDs whose Mac this process keeps awake: once per driver,
// whether the run started in it or was resumed there.
var awake sync.Map

// The warnings of J3b.6.
const (
	warnNoAwake  = "the Mac may go to sleep during the run: %s could not start (%v)"
	warnBattery  = "the Mac is on battery: keep it on power with its lid open, as closing the lid puts it to sleep even while the run works"
	warnNoBattry = "whether the Mac is on battery can't be told: %s failed (%v)"
)

// keepAwake keeps the Mac awake while this driver works, once per process,
// and records in the ledger, without saving it, what it warns of: that the
// Mac may go to sleep, or that it is on battery (J3b.6). It never fails the
// run.
func (m *milestoneRun) keepAwake(ctx context.Context) {
	if _, done := awake.LoadOrStore(m.in.RunID(), true); done {
		return
	}
	if err := m.power.KeepAwake(os.Getpid()); err != nil {
		m.ledger.warn(fmt.Sprintf(warnNoAwake, Caffeinate, err))
	}
	switch battery, err := m.power.OnBattery(ctx); {
	case err != nil:
		m.ledger.warn(fmt.Sprintf(warnNoBattry, Pmset, err))
	case battery:
		m.ledger.warn(warnBattery)
	}
}

// awakeStep is milestone.awake (J3b.6): it keeps the Mac awake while the
// driver works, with `caffeinate -i -w <driver's process ID>`, and warns when
// it can't, or when the Mac is on battery. The run goes on either way.
// milestone.deliver does the same once in a driver that resumed the run.
// Captures: warnings, their number.
func (m *milestoneRun) awakeStep(ctx context.Context) (steps.Result, error) {
	m.keepAwake(ctx)
	if err := m.save(); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK(), Output: map[string]any{"warnings": m.ledger.Warnings},
		Captures: map[string]string{"warnings": strconv.Itoa(len(m.ledger.Warnings))}}, nil
}
