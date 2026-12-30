package app

import (
	"context"
	"errors"
	"os"
	"strings"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/form"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

const humanInputUsage = `usage:
  prodcaptain approve <run> --sha256 <manifest-sha256> [--wait] [--foreground] [--json]
  prodcaptain answer <run> [--wait] [--foreground] [--json] [--] '{"action": "answer"|"back"|"skip"|"remove", "text": "…"}'
  A list takes one entry per line of its text, as "a\nb"; remove takes the ID of an item the question lists.
  An interactive step's question in the box takes '{"action": "answer", "answers": {"<question>": "<answer>"}}',
  and its proposal to finish '{"action": "accept"}' or '{"action": "change", "text": "…"}'; "revised": {"<question>": "<answer>"}
  changes an earlier answer. The project's checks take '{"action": "confirm", "checks": [{"id": "…", "command": "…",
  "timeout_s": 120, "required": true, "network": false}]}', the whole list as you leave it, [] for none.`

// Error kinds of approve and answer.
const (
	KindApprovalStale = "approval_stale" // what the gate shows changed since
	KindNotWaiting    = "not_waiting"    // the run waits at no such gate or question
)

// approved is approve's result: the approval it recorded and the run, whose
// driver it started.
type approved struct {
	contract.ApproveResult
	Run runs.Info `json:"run"`
}

// approve runs `prodcaptain approve <run> --sha256 <manifest-sha256>`: it
// approves the contracts gate the run waits at, bound to the manifest the
// gate showed, every document's sha256 and HEAD, then starts the driver,
// which passes the gate (architecture, Human input). A second approve is a no-op.
func (a *app) approve(args []string) (any, error) {
	var id, sum string
	launch := runs.LaunchOptions{Out: a.errOut}
	for i := 0; i < len(args); i++ {
		s := args[i]
		switch {
		case s == "--json":
		case s == "--wait":
			launch.Wait = true
		case s == "--foreground":
			launch.Foreground = true
		case s == "--sha256" && i+1 < len(args):
			i++
			sum = args[i]
		case strings.HasPrefix(s, "--sha256="):
			sum = strings.TrimPrefix(s, "--sha256=")
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "approve does not take %s\n%s", s, humanInputUsage)
		case id == "":
			id = s
		default:
			return nil, errf(KindInvalidInput, "approve takes one run ID\n%s", humanInputUsage)
		}
	}
	if id == "" || sum == "" {
		return nil, errf(KindInvalidInput, "approve needs a run ID and --sha256\n%s", humanInputUsage)
	}
	dir, err := a.runDir(id)
	if err != nil {
		return nil, err
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	environ := a.env.environ
	if environ == nil {
		environ = os.Environ
	}
	checker := contract.Checker{Env: append(environ(), "PRODCAPTAIN_HOME="+home)}
	res, err := checker.Approve(context.Background(), dir, sum)
	switch {
	case errors.Is(err, contract.ErrStale):
		return nil, &Error{Kind: KindApprovalStale, Message: err.Error(), Next: "prodcaptain status " + id + ", then approve the revision the gate shows now"}
	case errors.Is(err, contract.ErrNotWaiting):
		return nil, &Error{Kind: KindNotWaiting, Message: err.Error(), Next: "prodcaptain status " + id}
	case err != nil:
		return nil, runError(err, id)
	}
	out := approved{ApproveResult: res}
	if res.Already {
		a.text("run %s already passed the contracts gate on this approval: nothing changed", id)
		out.Run, err = runs.Status(dir)
		return out, runError(err, id)
	}
	a.text("approved %s at sha256 %s: %s", res.Approval.Artifact, res.Approval.SHA256, res.Record)
	out.Run, err = runs.ResumeAt(res.Seen, runs.Changes{}, launch)
	if err != nil {
		return nil, runError(err, id)
	}
	a.report(out.Run)
	return out, nil
}

// answered is answer's result: the answer it recorded, where, and the run,
// whose driver it started.
type answered struct {
	Answer form.Answer `json:"answer"`
	Path   string      `json:"path"`
	Run    runs.Info   `json:"run"`
}

// answer runs `prodcaptain answer <run> [--] <reply>`: it records the reply
// to the question the run waits at, as answers/<n>.json, then starts the
// driver (architecture, Human input). The reply is one JSON object, after -- when it
// is given by a program: the form's action and, for an answer, its text.
func (a *app) answer(args []string) (any, error) {
	var words []string
	launch := runs.LaunchOptions{Out: a.errOut}
	for i := 0; i < len(args); i++ {
		s := args[i]
		switch {
		case s == "--":
			words = append(words, args[i+1:]...)
			i = len(args)
		case s == "--json":
		case s == "--wait":
			launch.Wait = true
		case s == "--foreground":
			launch.Foreground = true
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "answer does not take %s\n%s", s, humanInputUsage)
		default:
			words = append(words, s)
		}
	}
	if len(words) != 2 {
		return nil, errf(KindInvalidInput, "answer takes a run ID and one answer\n%s", humanInputUsage)
	}
	id := words[0]
	dir, err := a.runDir(id)
	if err != nil {
		return nil, err
	}
	if info, err := runs.Status(dir); err == nil && checks.Waiting(info) {
		return a.confirmChecks(id, dir, words[1], launch)
	} else if err == nil && checks.WaitingPermissions(info) {
		return a.givePermissions(id, dir, words[1], launch)
	}
	ans, path, seen, err := form.Record(dir, []byte(words[1]))
	switch {
	case errors.Is(err, form.ErrNotWaiting):
		return nil, &Error{Kind: KindNotWaiting, Message: err.Error(), Next: "prodcaptain status " + id}
	case errors.Is(err, runs.ErrNotFound):
		return nil, runError(err, id)
	case err != nil:
		return nil, errf(KindInvalidInput, "%v\n%s", err, humanInputUsage)
	}
	a.text("recorded %s to question %d: %s", ans.Action, ans.N, path)
	info, err := runs.ResumeAt(seen, runs.Changes{}, launch)
	if err != nil {
		return nil, runError(err, id)
	}
	a.report(info)
	return answered{Answer: ans, Path: path, Run: info}, nil
}

// confirmChecks records the operator's answer to the checks form the run id
// waits at (#198): Go validates every check, writes the confirmed ones to the
// profile, then starts the driver. An invalid check is refused with its fix,
// the profile is unchanged, and the run keeps waiting.
func (a *app) confirmChecks(id, dir, reply string, launch runs.LaunchOptions) (any, error) {
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	c, path, seen, err := checks.RecordConfirm(home, dir, []byte(reply))
	var refused *profile.CheckError
	switch {
	case errors.Is(err, checks.ErrNotWaiting):
		return nil, &Error{Kind: KindNotWaiting, Message: err.Error(), Next: "prodcaptain status " + id}
	case errors.As(err, &refused):
		return nil, &Error{Kind: KindInvalidInput, Message: refused.Message, Next: refused.Fix + "; the run keeps waiting for the checks"}
	case errors.Is(err, runs.ErrNotFound):
		return nil, runError(err, id)
	case err != nil:
		return nil, errf(KindInvalidInput, "%v", err)
	}
	ids := make([]string, 0, len(c.Checks))
	for _, x := range c.Checks {
		ids = append(ids, x.ID)
	}
	text := "no check"
	if len(ids) > 0 {
		text = strings.Join(ids, ", ")
	}
	a.text("confirmed the checks %s: %s", text, path)
	info, err := runs.ResumeAt(seen, runs.Changes{}, launch)
	if err != nil {
		return nil, runError(err, id)
	}
	a.report(info)
	return answered{Answer: form.Answer{Question: "the project's checks", Action: checks.ActionConfirm, Text: text, AnsweredAt: c.ConfirmedAt}, Path: path, Run: info}, nil
}

// givePermissions records the operator's answer to the permissions form the
// run id waits at (#332; J1.8): Go checks every permission, writes them to
// the profile, then starts the driver, which tries each one. An unknown
// permission is refused with the list, the profile is unchanged, and the
// run keeps waiting.
func (a *app) givePermissions(id, dir, reply string, launch runs.LaunchOptions) (any, error) {
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	ans, path, seen, err := checks.RecordPermissions(home, dir, []byte(reply))
	switch {
	case errors.Is(err, checks.ErrNotWaitingPermissions):
		return nil, &Error{Kind: KindNotWaiting, Message: err.Error(), Next: "prodcaptain status " + id}
	case errors.Is(err, runs.ErrNotFound):
		return nil, runError(err, id)
	case err != nil:
		return nil, &Error{Kind: KindInvalidInput, Message: err.Error(), Next: "answer again; the run keeps waiting for the permissions"}
	}
	text := "nothing"
	if len(ans.Allowed) > 0 {
		text = strings.Join(ans.Allowed, ", ")
	}
	a.text("allowed %s: %s; the run tries each one now", text, path)
	info, err := runs.ResumeAt(seen, runs.Changes{}, launch)
	if err != nil {
		return nil, runError(err, id)
	}
	a.report(info)
	return answered{Answer: form.Answer{Question: "the project's permissions", Action: checks.ActionAllow, Text: text, AnsweredAt: ans.AnsweredAt}, Path: path, Run: info}, nil
}

// runDir is the folder of the run id, under this command's home.
func (a *app) runDir(id string) (string, error) {
	home, err := a.home()
	if err != nil {
		return "", err
	}
	a.runID = id
	dir, err := runs.Find(home, id)
	if err != nil {
		return "", runError(err, "")
	}
	return dir, nil
}
