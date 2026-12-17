package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"prodcaptain/internal/factory/secretscan"
)

// secretScan runs `prodcaptain secret-scan` on the worktree that holds the
// working directory. It prints one path:line, or the path of an env file, for
// each hit, and never a value; a clean scan prints nothing. Its exit codes are
// secret-scan.sh's, so a caller can tell a scan that found secrets from one
// that didn't run.
func (a *app) secretScan(args []string) (any, error) {
	if slices.ContainsFunc(args, func(s string) bool { return s != "--json" }) {
		return nil, &Error{Kind: KindInvalidInput, Message: "usage: prodcaptain secret-scan [--json]", exit: secretscan.ExitFailed}
	}
	hits, err := secretscan.Worktree(context.Background(), a.env.dir)
	if errors.Is(err, secretscan.ErrStaged) {
		return nil, &Error{Kind: KindSecretScanStaged, Message: err.Error(), Next: "git reset -q", exit: secretscan.ExitStaged}
	}
	if err != nil {
		return nil, &Error{Kind: KindSecretScanError, Message: "the secret scan failed, which is never a pass: " + err.Error(), exit: secretscan.ExitFailed}
	}
	for _, h := range hits {
		a.text("%s", h)
	}
	result := map[string]any{"hits": hits}
	if len(hits) > 0 {
		return nil, &Error{
			Kind:    KindSecretFound,
			Message: fmt.Sprintf("the secret scan found possible secrets (%d): remove each, and replace any that was ever committed", len(hits)),
			Detail:  result, exit: secretscan.ExitHits,
		}
	}
	return result, nil
}
