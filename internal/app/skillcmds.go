package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/factory/testaudit"
	"prodcaptain/internal/ghx"
)

// The commands the skills run in place of their bundled scripts (ADR-013):
// guard greenfield, onboarding verify-approval and check-citations, and
// audit-tests. Each keeps its script's exit codes and output.

// Error kinds of the skills' commands.
const (
	KindGreenfieldRefused    = "greenfield_refused"
	KindApprovalNotVerified  = "approval_not_verified"
	KindCitationsFound       = "citations_found"
	KindOnboardingCheckError = "onboarding_check_error" // a check that could not run
	KindTestAuditError       = "test_audit_error"
)

// withoutJSON are a command's arguments without --json.
func withoutJSON(in []string) []string {
	var out []string
	for i, s := range in {
		if s == "--" {
			return append(out, in[i:]...)
		}
		if s != "--json" {
			out = append(out, s)
		}
	}
	return out
}

// resolve is path made absolute against the command's working directory.
func (a *app) resolve(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	cwd, err := a.cwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(cwd, path), nil
}

// textErr prints human output on stderr, and nothing under --json.
func (a *app) textErr(format string, args ...any) {
	if !a.json {
		fmt.Fprintf(a.errOut, format+"\n", args...)
	}
}

// raw prints s as it is, and nothing under --json.
func (a *app) raw(s string) {
	if !a.json {
		fmt.Fprint(a.out, s)
	}
}

// guardCommand runs `prodcaptain guard greenfield <profile-path>` from the
// worktree root: exit 0 only when the greenfield selection record holds for
// the profile, else exit 1 with the stop message and why.
func (a *app) guardCommand(argv []string) (any, error) {
	rest := withoutJSON(argv)
	if len(rest) != 2 { // the table has checked that the first is greenfield
		return nil, errf(KindInvalidInput, "usage: prodcaptain guard greenfield <profile-path>")
	}
	cwd, err := a.cwd()
	if err != nil {
		return nil, err
	}
	profile, err := a.resolve(rest[1])
	if err != nil {
		return nil, err
	}
	err = guard.Greenfield(context.Background(), cwd, profile)
	var refused *guard.GreenfieldRefusal
	if errors.As(err, &refused) {
		return nil, &Error{Kind: KindGreenfieldRefused, Message: refused.Error() + "; greenfield guard: " + refused.Reason,
			Detail: map[string]string{"profile_id": refused.ProfileID, "reason": refused.Reason}}
	}
	if err != nil {
		return nil, err
	}
	return map[string]bool{"greenfield": true}, nil
}

// onboardingCommand runs `prodcaptain onboarding verify-approval` and
// `prodcaptain onboarding check-citations`, from the consumer repository. Both
// exit 0 when the check passes, 1 when it fails and 2 on a usage error or a
// check that could not run.
func (a *app) onboardingCommand(argv []string) (any, error) {
	rest := withoutJSON(argv)
	usage := func(text string) error {
		return &Error{Kind: KindInvalidInput, Message: "usage: prodcaptain onboarding " + text, exit: onboarding.ExitError}
	}
	if len(rest) == 0 {
		return nil, usage("verify-approval|check-citations ...")
	}
	cwd, err := a.cwd()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	switch rest[0] {
	case "verify-approval":
		if len(rest) != 4 {
			return nil, usage("verify-approval <approval-record> <profile> <base-sha>")
		}
		record, err := a.resolve(rest[1])
		if err != nil {
			return nil, err
		}
		profile, err := a.resolve(rest[2])
		if err != nil {
			return nil, err
		}
		v := onboarding.VerifyApproval(ctx, a.env.content, cwd, record, profile, rest[3])
		if !v.Verified {
			for _, f := range v.Failures {
				a.textErr("%s", f)
			}
			return nil, &Error{Kind: KindApprovalNotVerified, Detail: v, exit: onboarding.ExitFound,
				Message: fmt.Sprintf("the approval is not verified (%d failure(s)): an approval failure reopens the evidence, a checkout failure is fixed in the local checkout", len(v.Failures))}
		}
		for _, l := range v.Lines() {
			a.text("%s", l)
		}
		return v, nil
	default: // check-citations
		if len(rest) != 3 {
			return nil, usage("check-citations <base-sha> <head-sha>")
		}
		hits, err := onboarding.CheckCitations(ctx, cwd, rest[1], rest[2])
		if err != nil {
			return nil, &Error{Kind: KindOnboardingCheckError, Message: "citations: " + err.Error(), exit: onboarding.ExitError}
		}
		if hits == nil {
			hits = []onboarding.Hit{}
		}
		for _, h := range hits {
			a.text("%s", h)
		}
		result := map[string]any{"hits": hits}
		if len(hits) > 0 {
			return nil, &Error{Kind: KindCitationsFound, Detail: result, exit: onboarding.ExitFound,
				Message: fmt.Sprintf("the docs PR cites the ignored onboarding run folder (%d line(s)): rewrite each in the form the skill's Rules give", len(hits))}
		}
		return result, nil
	}
}

// auditError is a refused or failed audit-tests command.
func auditError(format string, args ...any) error {
	return errf(KindTestAuditError, format, args...)
}

// auditTestsCommand runs `prodcaptain audit-tests rank|merge|render|time|publish`,
// the deterministic half of the audit-tests skill.
func (a *app) auditTestsCommand(argv []string) (any, error) {
	rest := withoutJSON(argv)
	if len(rest) == 0 {
		return nil, auditError("usage: prodcaptain audit-tests rank|merge|render|time|publish ...")
	}
	cwd, err := a.cwd()
	if err != nil {
		return nil, err
	}
	switch rest[0] {
	case "rank":
		return a.auditRank(cwd, rest[1:])
	case "merge":
		return a.auditMerge(rest[1:])
	case "render":
		if len(rest) != 2 {
			return nil, auditError("usage: prodcaptain audit-tests render <report.json>")
		}
		report, err := a.readAudit(rest[1])
		if err != nil {
			return nil, err
		}
		md := testaudit.Render(report)
		a.raw(md)
		return map[string]string{"markdown": md}, nil
	case "time":
		return a.auditTime(cwd, rest[1:])
	default: // publish
		return a.auditPublish(cwd, rest[1:])
	}
}

// wholeNumber reads the value of an option that takes a whole number.
func wholeNumber(option, value string) (int, error) {
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0, auditError("%s needs a whole number, got '%s'", option, value)
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, auditError("%s needs a whole number, got '%s'", option, value)
	}
	return n, nil
}

// auditRank prints the draft report of the timing reports the arguments name.
func (a *app) auditRank(cwd string, rest []string) (any, error) {
	o := testaudit.DefaultOptions()
	var paths []string
	for i := 0; i < len(rest); i++ {
		s := rest[i]
		if s == "--" {
			paths = append(paths, rest[i+1:]...)
			break
		}
		if !strings.HasPrefix(s, "-") {
			paths = append(paths, s)
			continue
		}
		value := ""
		if i+1 < len(rest) {
			value = rest[i+1]
		}
		i++
		var err error
		switch s {
		case "--mode":
			o.Mode = value
		case "--min-runs":
			o.MinRuns, err = wholeNumber(s, value)
		case "--max-runs":
			o.MaxRuns, err = wholeNumber(s, value)
		case "--top":
			o.Top, err = wholeNumber(s, value)
		case "--review-limit":
			o.ReviewLimit, err = wholeNumber(s, value)
		case "--bounded":
			if value == "" {
				return nil, auditError("rank: --bounded needs a directory")
			}
			o.Bounded, err = a.resolve(value)
		default:
			return nil, auditError("rank: unknown option %s", s)
		}
		if err != nil {
			return nil, err
		}
	}
	for i, p := range paths {
		var err error
		if paths[i], err = a.resolve(p); err != nil {
			return nil, err
		}
	}
	report, err := testaudit.Rank(paths, o)
	if err != nil {
		return nil, auditError("%s", err)
	}
	return a.printAudit(report)
}

// printAudit prints a report as JSON, the command's result under --json.
func (a *app) printAudit(report *testaudit.Audit) (any, error) {
	data, err := testaudit.Encode(report)
	if err != nil {
		return nil, err
	}
	a.raw(string(data))
	return report, nil
}

// readAudit reads a report that passes the test-audit schema.
func (a *app) readAudit(path string) (*testaudit.Audit, error) {
	p, err := a.resolve(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, auditError("no report %s", path)
	}
	report, err := testaudit.Read(a.env.content, data, path)
	if err != nil {
		return nil, auditError("%s", err)
	}
	return report, nil
}

// auditMerge adds the review, or why there is none, to a draft report.
func (a *app) auditMerge(rest []string) (any, error) {
	if len(rest) != 3 {
		return nil, auditError("usage: prodcaptain audit-tests merge <draft.json> --review <file> | --not-run <reason> | --failed <reason>")
	}
	draftPath, err := a.resolve(rest[0])
	if err != nil {
		return nil, err
	}
	draft, err := os.ReadFile(draftPath)
	if err != nil {
		return nil, auditError("merge: no draft %s", rest[0])
	}
	var status, reason string
	var review []byte
	switch rest[1] {
	case "--review":
		p, err := a.resolve(rest[2])
		if err != nil {
			return nil, err
		}
		if review, err = os.ReadFile(p); err != nil {
			return nil, auditError("merge: no review %s", rest[2])
		}
		status = testaudit.StatusDone
	case "--not-run":
		status, reason = testaudit.StatusNotRun, rest[2]
	case "--failed":
		status, reason = testaudit.StatusFailed, rest[2]
	default:
		return nil, auditError("merge: unknown option %s", rest[1])
	}
	report, err := testaudit.Merge(a.env.content, draft, status, review, reason)
	if err != nil {
		return nil, auditError("%s", err)
	}
	return a.printAudit(report)
}

// auditTime times the configured checks into a version 1 timing report.
func (a *app) auditTime(cwd string, rest []string) (any, error) {
	usage := auditError("usage: prodcaptain audit-tests time [--timeout <s>] <out.json> <id>=<command>...")
	var timeout time.Duration
	if len(rest) > 0 && rest[0] == "--timeout" {
		value := ""
		if len(rest) > 1 {
			value = rest[1]
		}
		s, err := wholeNumber("--timeout", value)
		if err != nil {
			return nil, err
		}
		timeout, rest = time.Duration(s)*time.Second, rest[2:]
	}
	if len(rest) < 2 {
		return nil, usage
	}
	out, err := a.resolve(rest[0])
	if err != nil {
		return nil, err
	}
	var checks []testaudit.Check
	for _, spec := range rest[1:] {
		c, err := testaudit.ParseCheck(spec)
		if err != nil {
			return nil, auditError("%s", err)
		}
		checks = append(checks, c)
	}
	if err := testaudit.Time(context.Background(), cwd, out, timeout, checks, a.errOut); err != nil {
		return nil, auditError("%s", err)
	}
	return map[string]string{"report": out}, nil
}

// auditPublish opens or updates one issue per actionable finding.
func (a *app) auditPublish(cwd string, rest []string) (any, error) {
	usage := auditError("usage: prodcaptain audit-tests publish <report.json> --repo <owner/repo> --label <label> [--run-url <url>] [--dry-run]")
	if len(rest) < 1 || strings.HasPrefix(rest[0], "-") {
		return nil, usage
	}
	var o testaudit.PublishOptions
	for i := 1; i < len(rest); i++ {
		value := ""
		if i+1 < len(rest) {
			value = rest[i+1]
		}
		switch rest[i] {
		case "--repo":
			o.Repo, i = value, i+1
		case "--label":
			o.Label, i = value, i+1
		case "--run-url":
			o.RunURL, i = value, i+1
		case "--dry-run":
			o.DryRun = true
		default:
			return nil, auditError("publish: unknown option %s", rest[i])
		}
	}
	if o.Repo == "" || o.Label == "" {
		return nil, auditError("publish: --repo and --label are required")
	}
	report, err := a.readAudit(rest[0])
	if err != nil {
		return nil, err
	}
	// Paced with every other ProdCaptain process's GitHub writes, through the
	// lock under this command's home.
	gh := &ghx.Client{Path: ghx.Executable(a.env.getenv), Dir: cwd,
		Pacer: &ghx.Pacer{Gap: ghx.WriteGap, Clock: ghx.RealClock, Lock: ghx.WritesLock(a.env.getenv)}}
	lines, err := testaudit.Publish(context.Background(), gh, report, o)
	for _, l := range lines {
		a.text("%s", l)
	}
	if err != nil {
		return nil, &Error{Kind: KindTestAuditError, Message: "publish: " + err.Error(), Detail: map[string]any{"lines": lines}}
	}
	return map[string]any{"lines": lines}, nil
}
