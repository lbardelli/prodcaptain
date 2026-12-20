package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/sandbox"
)

// check runs `prodcaptain check <id>`, which an implementing agent may call
// during an edit step (J3.4): the profile's check, in the check sandbox, on
// the worktree of the working directory. Its record is not delivery evidence.
// A failed check fails the command, with the record as the error's detail.
func (a *app) check(args []string) (any, error) {
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return nil, errf(KindInvalidInput, "usage: prodcaptain check <id> [--json]")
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
