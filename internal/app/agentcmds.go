package app

import (
	"context"
	"flag"
	"io"
	"os"
	"slices"

	"prodcaptain/internal/engine/control"
	"prodcaptain/internal/engine/interactive"
)

// watchdogPipe is the descriptor of the pipe whose end tells the watchdog that
// its parent died. The interactive runner passes it as the first extra file.
const watchdogPipe = 3

// step runs `prodcaptain step complete`, which the agent of an interactive step
// calls when the step is done (change E10). It reaches the run over the
// control socket that the agent's environment names.
func (a *app) step(args []string) (any, error) {
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	if len(args) != 1 || args[0] != "complete" {
		return nil, errf(KindInvalidInput, "usage: prodcaptain step complete [--json]")
	}
	receipt, err := a.sendControl(control.MessageCompleteStep)
	if err != nil {
		return nil, err
	}
	a.text("prodcaptain: step completion requested")
	if receipt != "" {
		a.text("prodcaptain completion receipt %s", receipt)
	}
	return map[string]string{"receipt": receipt}, nil
}

// internal runs the commands ProdCaptain starts itself: run, resume and rerun
// start drive, an agent CLI's hook calls turn-committed, Claude's status line
// runs statusline-record, and an interactive step starts the watchdog.
func (a *app) internal(args []string) (any, error) {
	if len(args) == 0 {
		return nil, errf(KindInvalidInput, "internal needs a command")
	}
	switch args[0] {
	case "drive":
		return a.internalDrive(args[1:])
	case "turn-committed":
		// Codex adds its notification as one argument. It is not used: the
		// environment authenticates the event and says all that is needed.
		if len(args) > 2 {
			return nil, errf(KindInvalidInput, "internal turn-committed takes only the hook's payload")
		}
		_, err := a.sendControl(control.MessageTurnCommitted)
		return map[string]string{}, err
	case "statusline-record":
		return a.statuslineRecord(args[1:])
	case "watchdog":
		parent := os.NewFile(watchdogPipe, "watchdog-parent")
		if parent == nil {
			return nil, errf(KindInvalidInput, "internal watchdog needs its parent's pipe")
		}
		defer func() { _ = parent.Close() }()
		return map[string]string{}, watchdog(args[1:], parent)
	default:
		return nil, errf(KindInvalidInput, "unknown internal command %q", args[0])
	}
}

func (a *app) sendControl(message string) (receipt string, err error) {
	receipt, err = control.SendControlEventFromEnvironment(context.Background(), message, a.env.getenv)
	if err != nil {
		return "", errf(KindControlError, "%v", err)
	}
	return receipt, nil
}

// watchdog waits until parent closes, then ends the child's process group if
// the child still runs.
func watchdog(args []string, parent io.Reader) error {
	flags := flag.NewFlagSet("internal watchdog", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	pid := flags.Int("pid", 0, "")
	pgid := flags.Int("pgid", 0, "")
	startTime := flags.String("start-time", "", "")
	grace := flags.Duration("grace", interactive.DefaultTerminationGrace, "")
	if err := flags.Parse(args); err != nil {
		return errf(KindInvalidInput, "internal watchdog: %v", err)
	}
	if flags.NArg() != 0 || *pid <= 0 || *pgid <= 0 || *startTime == "" || *grace <= 0 {
		return errf(KindInvalidInput, "internal watchdog needs --pid, --pgid, --start-time and a positive --grace")
	}
	return interactive.RunWatchdog(parent, interactive.ProcessMetadata{ChildPID: *pid, PGID: *pgid, StartTime: *startTime}, *grace)
}
