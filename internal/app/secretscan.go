package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"prodcaptain/internal/factory/secretscan"
)

// commitAllowList commits the allow list. It is forced, as the file may be
// ignored in a checkout that kept its own.
const commitAllowList = "git add -f " + secretscan.AllowFile + " && git commit -m \"Accept a false positive of the secret scan\""

// secretScan runs `prodcaptain secret-scan` on the worktree that holds the
// working directory. It prints one path:line, or the path of an env file, for
// each hit, and never a value; a clean scan prints nothing on stdout. The
// lines the committed allow list accepts are named on stderr. Its exit codes
// are secret-scan.sh's, so a caller can tell a scan that found secrets from
// one that didn't run.
func (a *app) secretScan(args []string) (any, error) {
	if i := slices.Index(args, "--"); i >= 0 {
		// After --, every argument is a value, --json included.
		args = append(slices.DeleteFunc(slices.Clone(args[:i]), func(s string) bool { return s == "--json" }), args[i:]...)
	} else {
		args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	}
	if len(args) > 0 && args[0] == "review" {
		return a.secretScanReview(args[1:])
	}
	if len(args) == 2 && args[0] == "allow" && !strings.HasPrefix(args[1], "-") {
		return a.secretScanAllow(args[1])
	}
	if len(args) > 0 {
		return nil, &Error{Kind: KindInvalidInput, Message: "usage: prodcaptain secret-scan [--json], prodcaptain secret-scan allow <path>:<line> [--json], or " + strings.TrimPrefix(secretReviewUsage, "usage: "), exit: secretscan.ExitFailed}
	}
	res, err := secretscan.Worktree(context.Background(), a.env.dir)
	if err != nil {
		return nil, scanError(err)
	}
	for _, h := range res.Hits {
		a.text("%s", h)
	}
	result := map[string]any{"hits": res.Hits}
	if len(res.Accepted) > 0 {
		result["accepted"] = res.Accepted
		for _, h := range res.Accepted {
			a.textErr("accepted in %s: %s", secretscan.AllowFile, h)
		}
	}
	if res.Uncommitted {
		result["uncommitted_allow_list"] = true
		a.textErr("%s has changes that are not committed, which have no effect: the scan reads it at HEAD", secretscan.AllowFile)
	}
	if len(res.Hits) > 0 {
		return nil, &Error{
			Kind: KindSecretFound,
			Message: fmt.Sprintf("the secret scan found possible secrets (%d): remove each, and replace any that was ever committed; "+
				"for a false positive, accept its line with `prodcaptain secret-scan allow <path>:<line>` and commit %s", len(res.Hits), secretscan.AllowFile),
			Detail: result, exit: secretscan.ExitHits,
		}
	}
	return result, nil
}

// secretScanAllow is `prodcaptain secret-scan allow <path>:<line>`: the
// operator accepts one hit as a false positive. An agent step can't: what
// accepts a line in a run is the list at the run's base anyway, so this only
// says it early.
func (a *app) secretScanAllow(place string) (any, error) {
	if a.env.getenv("PRODCAPTAIN_EXECUTABLE") != "" {
		return nil, &Error{Kind: KindSecretAllowRefused, exit: secretscan.ExitFailed,
			Message: "an agent step can't accept a hit of the secret scan: remove the secret, or report the hit in the handoff for the operator to decide"}
	}
	hit, added, err := secretscan.Allow(context.Background(), a.env.dir, place)
	var refused *secretscan.Refusal
	if errors.As(err, &refused) {
		return nil, &Error{Kind: KindSecretAllowRefused, Message: refused.Reason, exit: secretscan.ExitFailed}
	}
	if err != nil {
		return nil, scanError(err)
	}
	if added {
		a.text("%s: added to %s", hit, secretscan.AllowFile)
	} else {
		a.text("%s: already in %s", hit, secretscan.AllowFile)
	}
	a.text("It counts once it is committed, and for a run once it is on the base branch the run starts from:\n  %s", commitAllowList)
	return map[string]any{"path": hit.Path, "line": hit.Line, "added": added, "file": secretscan.AllowFile, "next": commitAllowList}, nil
}

// scanError is a scan that didn't complete, as the command reports it.
func scanError(err error) *Error {
	if errors.Is(err, secretscan.ErrStaged) {
		return &Error{Kind: KindSecretScanStaged, Message: err.Error(), Next: "git reset -q", exit: secretscan.ExitStaged}
	}
	return &Error{Kind: KindSecretScanError, Message: "the secret scan failed, which is never a pass: " + err.Error(), exit: secretscan.ExitFailed}
}
