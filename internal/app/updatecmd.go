package app

import (
	"context"
	"errors"

	"prodcaptain"
	"prodcaptain/internal/ghx"
	upd "prodcaptain/internal/update"
)

// KindUpdateRefused is an update that left the installed binary unchanged: a
// source build, a release it can't download, one whose signature or sha256
// doesn't hold, or a binary it can't put in place. Its message says when it
// removed or replaced the earlier prodcaptain.prev.
const KindUpdateRefused = "update_refused"

// updateCommand runs `prodcaptain update [<tag>]` (ADR-010): it installs the
// release tag, else the latest that is not a pre-release, in place of this
// binary, by rename, after verifying it against the embedded release key.
func (a *app) updateCommand(args []string) (any, error) {
	const use = "usage: prodcaptain update [<tag>] [--json]"
	tag := ""
	for _, s := range args {
		switch {
		case s == "--json":
		case len(s) > 0 && s[0] == '-', tag != "":
			return nil, errf(KindInvalidInput, "%s", use)
		default:
			tag = s
		}
	}
	u := &upd.Updater{
		Repo: releaseRepo, Version: binaryVersion(), AllowedSigners: prodcaptain.AllowedSigners,
		GH: &ghx.Client{Path: ghx.Executable(a.env.getenv)},
	}
	res, err := u.Update(context.Background(), tag)
	var r *upd.Refusal
	if errors.As(err, &r) {
		return nil, &Error{Kind: KindUpdateRefused, Message: r.Message, Next: r.Next}
	}
	if err != nil {
		return nil, err
	}
	if res.Status == upd.AlreadyCurrent {
		a.text("prodcaptain %s is already installed at %s", res.Tag, res.Path)
	} else {
		a.text("prodcaptain %s installed at %s; the binary it replaced is %s, which running drivers keep using until they end", res.Tag, res.Path, res.Prev)
		a.text("to roll back: mv %s %s", res.Prev, res.Path)
	}
	return res, nil
}
