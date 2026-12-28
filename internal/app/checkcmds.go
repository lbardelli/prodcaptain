package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
)

// check runs `prodcaptain check <id>`, which an implementing agent may call
// during an edit step (J3.4): the profile's check, which the run's check
// service runs under the seatbelt or in the project's VM (ADR-024), with its
// output as it comes. Outside a service, as for an agent of a run from before
// it, the check runs in the check sandbox on the worktree of the working
// directory, and a runtime check is refused. Its record is not delivery
// evidence. A failed check fails the command, with the record as the error's
// detail.
func (a *app) check(args []string) (any, error) {
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return nil, errf(KindInvalidInput, "usage: prodcaptain check <id> [--json]")
	}
	if a.env.getenv(model.EnvCheckSocket) != "" {
		return a.askService(checks.KindCheck, args[0], nil)
	}
	// The runner writes its record under ProdCaptain's home: refuse an unsafe
	// one first (P5).
	if _, err := a.home(); err != nil {
		return nil, err
	}
	dir := a.env.dir
	if dir == "" {
		var err error
		if dir, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	r := checks.Runner{Getenv: a.env.getenv}
	rec, path, err := r.Agent(context.Background(), dir, args[0])
	if errors.Is(err, checks.ErrSandboxUnavailable) {
		return nil, &Error{Kind: KindCheckRefused, Message: err.Error(), Next: sandbox.UnavailableFix}
	}
	if err != nil {
		return nil, &Error{Kind: KindCheckRefused, Message: err.Error()}
	}
	a.text("check %s: %s (not delivery evidence; record %s)", rec.ID, rec.Status, path)
	if rec.OutputPath != nil {
		a.text("  output: %s", *rec.OutputPath)
	}
	if rec.Status == checks.StatusFail {
		return nil, &Error{Kind: KindCheckFailed, Message: fmt.Sprintf("check %s failed: %s", rec.ID, rec.Next), Next: rec.Next, Detail: rec}
	}
	return rec, nil
}

// task runs `prodcaptain task <id>` (J3.4): the profile's task, such as a
// database reset, which the run's check service runs under the seatbelt or in
// the project's VM, during an edit step.
func (a *app) task(args []string) (any, error) {
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return nil, errf(KindInvalidInput, "usage: prodcaptain task <id> [--json]")
	}
	return a.askService(checks.KindTask, args[0], nil)
}

// execCommand runs `prodcaptain exec -- <command>` (J3.4): a one-off command,
// to build, test or diagnose, which the run's check service runs in the
// project's VM, during an edit step. One argument is a command line, as bash
// reads it; several are one command, each word as given.
func (a *app) execCommand(args []string) (any, error) {
	i := slices.Index(args, "--")
	if i < 0 || i == len(args)-1 || slices.ContainsFunc(args[:i], func(s string) bool { return s != "--json" }) {
		return nil, errf(KindInvalidInput, "usage: prodcaptain exec [--json] -- <command>")
	}
	return a.askService(checks.KindExec, "", args[i+1:])
}

// device runs `prodcaptain device <ios|android> <operation> [<arg>...]`
// (ADR-025): an operation on the test device the run assigned, which the
// run's check service runs, for the edit step's agent or for a mobile check
// the run runs. Every other device is refused.
func (a *app) device(args []string) (any, error) {
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	if len(args) < 2 || (args[0] != profile.PlatformIOS && args[0] != profile.PlatformAndroid) {
		return nil, errf(KindInvalidInput, "usage: %s", devices.Usage)
	}
	return a.askService(checks.KindDevice, args[0], args[1:])
}

// serviceResult is what check, task and exec report from the run's check
// service.
type serviceResult struct {
	Kind   string `json:"kind"`
	ID     string `json:"id,omitempty"`
	Exit   *int   `json:"exit"`
	Status string `json:"status"`
	Record string `json:"record"`
	Next   string `json:"next,omitempty"`
}

// askService asks the run's check service to run kind, with its output as it
// comes, on stdout, or stderr under --json, so stdout keeps one document. A
// command that failed exits with its own status.
func (a *app) askService(kind, id string, argv []string) (any, error) {
	var out io.Writer = a.out
	if a.json {
		out = a.errOut
	}
	reply, err := checks.Ask(context.Background(), a.env.getenv, kind, id, argv, out)
	var ref *lima.Refusal
	switch {
	case errors.Is(err, checks.ErrNoService):
		return nil, &Error{Kind: KindCheckRefused, Message: err.Error(), Next: "run it from the edit step of a run, which ProdCaptain gives the run's check service"}
	case errors.As(err, &ref):
		return nil, &Error{Kind: KindCheckRefused, Message: ref.Reason, Next: ref.Next}
	case err != nil:
		return nil, &Error{Kind: KindCheckRefused, Message: err.Error()}
	}
	what := kind
	if id != "" {
		what += " " + id
	}
	res := serviceResult{Kind: kind, ID: id, Exit: reply.Exit, Status: reply.Status, Record: reply.Record, Next: reply.Next}
	exit := "none"
	if reply.Exit != nil {
		exit = fmt.Sprint(*reply.Exit)
	}
	a.text("%s: %s, exit %s (not delivery evidence; record %s)", what, reply.Status, exit, reply.Record)
	if reply.Status == checks.StatusFail {
		e := &Error{Kind: KindCheckFailed, Message: fmt.Sprintf("%s failed: %s", what, reply.Next), Next: reply.Next, Detail: res}
		if reply.Exit != nil && *reply.Exit > 0 && *reply.Exit < 256 {
			e.exit = *reply.Exit
		}
		return nil, e
	}
	return res, nil
}
