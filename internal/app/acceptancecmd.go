package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/factory/acceptance"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/profile"
)

// Acceptance error kinds.
const (
	// KindAcceptanceRefused is an acceptance command that could not start:
	// not a release build, a spec it refuses, or a home it can't use.
	KindAcceptanceRefused = "acceptance_refused"
	// KindAcceptanceFailed is a verification that ran and found a failed
	// check; its detail is the report.
	KindAcceptanceFailed = "acceptance_failed"
)

const acceptanceUsage = `usage:
  prodcaptain acceptance run [--spec <file>] [--home <dir>] [--wait] [--json]
  prodcaptain acceptance verify [--spec <file>] [--home <dir>] [--json]
the spec is ~/.prodcaptain/acceptance.json unless --spec names another; --home names the acceptance folder, by default one per binary under $TMPDIR, which holds the runs' temporary ProdCaptain home (home/), the fresh clones (clones/) and the ledger`

// acceptanceFlags are an acceptance command's options.
type acceptanceFlags struct {
	sub, spec, home string
	wait            bool
}

func parseAcceptanceFlags(args []string) (acceptanceFlags, error) {
	var f acceptanceFlags
	for i := 0; i < len(args); i++ {
		s := args[i]
		name, value, hasValue := strings.Cut(s, "=")
		switch {
		case s == "--json":
		case s == "--wait":
			f.wait = true
		case name == "--spec" || name == "--home":
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return f, errf(KindInvalidInput, "%s needs a value\n%s", name, acceptanceUsage)
				}
				i++
				value = args[i]
			}
			if name == "--spec" {
				f.spec = value
			} else {
				f.home = value
			}
		case strings.HasPrefix(s, "-") || f.sub != "":
			return f, errf(KindInvalidInput, "%s", acceptanceUsage)
		default:
			f.sub = s
		}
	}
	switch {
	case f.sub == "":
		return f, errf(KindInvalidInput, "%s", acceptanceUsage)
	case f.sub == "verify" && f.wait:
		return f, errf(KindInvalidInput, "verify does not take --wait\n%s", acceptanceUsage)
	}
	return f, nil
}

// acceptanceCommand runs `prodcaptain acceptance run|verify` (D14): release
// acceptance with this binary, under a temporary ProdCaptain home.
func (a *app) acceptanceCommand(args []string) (any, error) {
	f, err := parseAcceptanceFlags(args)
	if err != nil {
		return nil, err
	}
	exe, err := a.executable()
	if err != nil {
		return nil, err
	}
	bin, err := acceptance.ReleaseBinary(exe, version, commit, releaseRepo)
	if err != nil {
		return nil, &Error{Kind: KindAcceptanceRefused, Message: err.Error()}
	}
	userHome := a.env.getenv("HOME")
	specFile := f.spec
	if specFile == "" {
		if userHome == "" {
			return nil, errf(KindInvalidInput, "HOME is not set: name the spec with --spec")
		}
		specFile = filepath.Join(userHome, ".prodcaptain", acceptance.SpecName)
	}
	spec, specSum, err := acceptance.LoadSpec(a.path(specFile), bin.Repo)
	if err != nil {
		return nil, &Error{Kind: KindAcceptanceRefused, Message: err.Error()}
	}
	dir := f.home
	if dir == "" {
		tmp := a.env.getenv("TMPDIR")
		if tmp == "" {
			tmp = "/tmp"
		}
		dir = acceptance.DefaultDir(tmp, bin)
	} else {
		dir = a.path(dir)
	}
	own := ""
	if userHome != "" {
		own = filepath.Join(userHome, ".prodcaptain")
	}
	// The checkouts the folder may not be in: the binary's, as dist/<tag>/
	// is in the release worktree, and the current folder's.
	var checkouts []string
	for _, d := range []string{filepath.Dir(bin.Path), a.env.dir} {
		if top, err := profile.Toplevel(d); err == nil && top != "" {
			checkouts = append(checkouts, top)
		}
	}
	if err := acceptance.CheckDir(dir, own, checkouts); err != nil {
		return nil, &Error{Kind: KindAcceptanceRefused, Message: err.Error()}
	}
	if f.sub == "run" {
		return a.acceptanceRun(dir, bin, spec, specSum, f.wait)
	}
	return a.acceptanceVerify(dir, bin, spec, specSum)
}

func (a *app) acceptanceRun(dir string, bin acceptance.Binary, spec *acceptance.Spec, specSum string, wait bool) (any, error) {
	if err := os.MkdirAll(acceptance.HomeOf(dir), 0o700); err != nil {
		return nil, err
	}
	r := &acceptance.Runner{
		Dir: dir, Binary: bin, Spec: spec, SpecSHA256: specSum, Wait: wait,
		Clone: func(ctx context.Context, repo, clone string) error {
			gh := &ghx.Client{Path: ghx.Executable(a.env.getenv), Env: a.childEnv(acceptance.HomeOf(dir))}
			_, err := gh.Read(ctx, "repo", "clone", repo, clone, "--", "--quiet")
			return err
		},
		Start: func(ctx context.Context, home, worktree, workflow string, params map[string]string) (string, error) {
			return a.startAcceptanceRun(ctx, bin.Path, home, worktree, workflow, params)
		},
		Say: func(format string, args ...any) { a.text(format, args...) },
	}
	rep, err := r.Run(context.Background())
	var se *acceptance.SpecError
	if errors.As(err, &se) {
		return nil, &Error{Kind: KindAcceptanceRefused, Message: err.Error()}
	}
	var pe *acceptance.ProfileError
	if errors.As(err, &pe) {
		return nil, &Error{Kind: KindAcceptanceRefused, Message: err.Error(), Next: pe.Next}
	}
	if err != nil {
		return nil, err
	}
	a.text("acceptance folder: %s (ProdCaptain home %s)", rep.Dir, rep.Home)
	for _, t := range rep.Targets {
		a.text("%s (%s)", t.Repo, t.Clone)
		for _, rs := range t.Runs {
			a.text("  %-12s %-18s %s  %s", strings.Join(rs.Journeys, ","), rs.Workflow, rs.RunID, rs.Status)
		}
	}
	for _, p := range rep.Pending {
		a.text("waiting: %s run %s (%s) is %s, and the spec expects %s", p.Repo, p.RunID, p.Workflow, p.Status, p.Expected)
		if p.Reason != "" {
			a.text("  why: %s", p.Reason)
		}
		if p.Next != "" {
			a.text("  next, in %s: %s", p.Dir, p.Next)
		}
		for _, c := range p.Commands {
			a.text("  %s", c)
		}
	}
	if rep.Done {
		a.text("every run ended as the spec expects: next, %s acceptance verify", bin.Path)
	} else if len(rep.Pending) > 0 {
		a.text("act on the runs above, then run acceptance run again to go on")
	}
	return rep, nil
}

// startAcceptanceRun runs `prodcaptain run <workflow> <params> --json` with
// this binary in the worktree dir, under the runs' ProdCaptain home, and returns
// the run's ID: set even when the run's start failed once its folder exists.
func (a *app) startAcceptanceRun(ctx context.Context, exe, home, dir, workflow string, params map[string]string) (string, error) {
	args := []string{"run", workflow}
	for _, k := range slices.Sorted(maps.Keys(params)) {
		args = append(args, k+"="+params[k])
	}
	args = append(args, "--json")
	cmd := exec.CommandContext(ctx, exe, args...) // #nosec G204 -- this binary, with a workflow the spec names
	cmd.Dir = dir
	cmd.Env = a.childEnv(home)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	var doc struct {
		RunID string `json:"run_id"`
		Error *Error `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		if runErr != nil {
			return "", fmt.Errorf("%v: %s", runErr, strings.TrimSpace(stderr.String()))
		}
		return "", fmt.Errorf("prodcaptain run printed no JSON document: %v", err)
	}
	if doc.Error != nil {
		msg := doc.Error.Message
		if doc.Error.Next != "" {
			msg += " (next: " + doc.Error.Next + ")"
		}
		return doc.RunID, errors.New(msg)
	}
	return doc.RunID, nil
}

// childEnv is the environment of a command acceptance runs: this one's, with
// PRODCAPTAIN_HOME set to the runs' ProdCaptain home, home.
func (a *app) childEnv(home string) []string {
	environ := os.Environ
	if a.env.environ != nil {
		environ = a.env.environ
	}
	var env []string
	for _, kv := range environ() {
		if !strings.HasPrefix(kv, "PRODCAPTAIN_HOME=") {
			env = append(env, kv)
		}
	}
	return append(env, "PRODCAPTAIN_HOME="+home)
}

func (a *app) acceptanceVerify(dir string, bin acceptance.Binary, spec *acceptance.Spec, specSum string) (any, error) {
	checkout, err := profile.Toplevel(a.env.dir)
	if err != nil {
		return nil, &Error{Kind: KindAcceptanceRefused, Message: "verify reads the release commit from a checkout of the release repository: run it inside one"}
	}
	v := &acceptance.Verifier{Dir: dir, Binary: bin, Spec: spec, SpecSHA256: specSum, Checkout: checkout}
	rep, err := v.Verify()
	if err != nil {
		return nil, &Error{Kind: KindAcceptanceRefused, Message: err.Error()}
	}
	a.text("acceptance verify: %s at %s, binary %s", rep.Version, rep.Baseline, rep.BinarySHA256)
	for _, g := range rep.Groups() {
		status := "PASS"
		if !g.Outcome.OK {
			status = "FAIL"
		}
		a.text("%-12s %s (%d checks)", g.Name, status, g.Outcome.Checked)
		for _, fl := range g.Outcome.Failures {
			a.text("  - %s", fl)
		}
	}
	reportFile, err := acceptance.Publish(rep, bin.Path)
	if err != nil {
		return nil, err
	}
	if !rep.OK {
		return nil, &Error{Kind: KindAcceptanceFailed, Message: fmt.Sprintf("acceptance verification failed, and %s is not written: fix each failure above, then run acceptance run and verify again", reportFile), Detail: rep}
	}
	a.text("result: PASS; the report is %s", reportFile)
	return rep, nil
}
