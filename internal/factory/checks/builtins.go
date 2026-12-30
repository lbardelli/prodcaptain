package checks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gotest"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	RunName     = "checks.run"
	RequireName = "checks.require"
)

var registerOnce sync.Once

// Register adds checks.run, checks.require and checks.confirm to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(RunName, Runner{}.Run)
		steps.Register(RequireName, Runner{}.Require)
		steps.Register(ConfirmName, Runner{}.Confirm)
		runs.SetCheckService(Serve)
	})
}

// Outcome is one check's line in checks.run's output.
type Outcome struct {
	ID       string `json:"id"`
	Required bool   `json:"required"`
	Status   string `json:"status"`
	Output   string `json:"output,omitempty"`
	Next     string `json:"next,omitempty"`
	// Class is a failed check's class, setup or code, and Why the reason.
	Class string `json:"class,omitempty"`
	Why   string `json:"why,omitempty"`
	// Skipped are its skipped tests, known or unknown, when it ran (#289);
	// absent for the secret scan and a check that doesn't apply.
	Skipped *gotest.Skips `json:"skipped,omitempty"`
}

// RunOutput is checks.run's output.
type RunOutput struct {
	HeadSHA string    `json:"head_sha"`
	TreeSHA string    `json:"tree_sha"`
	Checks  []Outcome `json:"checks"`
}

// Run is checks.run: every check of the run's profile, in the sandbox, on the
// worktree's candidate tree, each recorded under <run>/checks/<tree-sha>/. A
// check with a not_applicable_reason is recorded NOT_APPLICABLE, unrun.
//
// The reserved secret scan always runs, first, whatever the profile says. It
// is ProdCaptain's own code and reads the tree itself, so it needs no sandbox,
// and no check can change what it reads. A hit parks the run as blocked for
// the operator's review of each finding (J3.11, #322), before any other check
// runs: resume runs the step again, which scans the worktree again.
//
// A failed check doesn't fail the step: its captures say what failed, so a
// workflow can repair and run the checks again, and checks.require decides
// what is delivered. The captures are tree_sha, failed (the required checks
// that failed), failed_ids (every check that failed) and next. A seatbelt
// that can't apply a check's own profile parks the run as blocked, before any
// check runs.
//
// A check that changes the worktree's candidate tree is recorded FAIL on the
// tree it started on, and no further check runs in that pass: a result on a
// tree comes only from a check that started and ended on it.
func (r Runner) Run(ctx context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return steps.Result{}, errors.New("checks.run needs a run and its worktree")
	}
	home, err := r.home()
	if err != nil {
		return steps.Result{}, err
	}
	p, list, err := project(home, in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	docs, err := documentsOnly(in)
	if err != nil {
		return steps.Result{}, err
	}
	if docs {
		// Only the secret scan: the commit holds documents, and a new
		// project's checks can't pass before its code exists (#198).
		list = nil
	}
	rt, err := p.Runtime()
	if err != nil {
		return steps.Result{}, err
	}
	perm, err := p.Permissions()
	if err != nil {
		return steps.Result{}, err
	}
	tasks, err := p.Tasks()
	if err != nil {
		return steps.Result{}, err
	}
	// The checks the run's issue requires count as required (J3.5).
	required, _, err := requiredSet(in.RunDir, list)
	if err != nil {
		return steps.Result{}, err
	}
	blocked := func(ref *lima.Refusal) steps.Result {
		return steps.Result{Outcome: steps.Blocked(ref.Reason, ref.Next+"; then `prodcaptain resume "+in.RunID()+"`")}
	}
	if res, done, err := r.restorePending(ctx, in, home, p.ID); err != nil || done {
		return res, err
	}
	if len(list) > 0 {
		// Before the checks, the run prepares what they need (#348).
		if err := r.prepare(ctx, in, home, p, nil); err != nil {
			return steps.Result{}, err
		}
	}
	var vm *lima.Session
	tr := taskRunner{r: r, home: home, project: p, runDir: in.RunDir, worktree: in.ProjectRoot, vm: func() (*lima.Session, error) {
		if vm == nil {
			s, err := r.session(home, p, rt, in.RunDir, in.ProjectRoot)
			if err != nil {
				return nil, err
			}
			vm = s
		}
		return vm, nil
	}}
	specs := map[string]sandbox.Spec{}
	for _, c := range list {
		if c.NotApplicableReason != nil || c.Runtime {
			continue
		}
		spec, err := r.specFor(ctx, home, p.ID, in.ProjectRoot, c, false)
		if errors.Is(err, ErrSandboxUnavailable) {
			return steps.Result{Outcome: steps.Blocked(err.Error(), sandbox.UnavailableFix+"; then `prodcaptain resume "+in.RunID()+"`")}, nil
		}
		if err != nil {
			return steps.Result{}, err
		}
		specs[c.ID] = spec
	}
	head, tree, err := candidate(ctx, in.ProjectRoot)
	if err != nil {
		return steps.Result{}, err
	}
	dir := filepath.Join(in.RunDir, CertDir, tree)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return steps.Result{}, err
	}
	out := RunOutput{HeadSHA: head, TreeSHA: tree, Checks: []Outcome{}}
	var failedRequired int
	var failedIDs, nexts []string
	scan, hits, err := scanSecrets(ctx, in, dir, head, tree, p.CheckSHA256())
	var fetchErr *baseFetchError
	if errors.As(err, &fetchErr) {
		return steps.Result{Outcome: steps.Blocked(fetchErr.Error(), fetchErr.next+"; then `prodcaptain resume "+in.RunID()+"`")}, nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	out.Checks = append(out.Checks, scan)
	if scan.Status == StatusFail {
		// The operator decides each finding before any other check runs or
		// any repair is spent (J3.11).
		return parkOnSecrets(in, tree, hits)
	}
	if _, reviewed, err := secretscan.ReadReview(in.RunDir); err != nil {
		return steps.Result{}, err
	} else if reviewed {
		// A scan that passes resolves every finding.
		if _, err := secretscan.Record(in.RunDir, tree, nil); err != nil {
			return steps.Result{}, err
		}
	}
	for _, c := range list {
		res := Result{ID: c.ID, Command: c.Command, Status: StatusNotApplicable, HeadSHA: head, TreeSHA: tree, ProfileSHA256: p.CheckSHA256()}
		line := Outcome{ID: c.ID, Required: required[c.ID]}
		changed := false
		if c.NotApplicableReason == nil {
			outPath := filepath.Join(dir, c.ID+".out")
			spec := applySaved(ctx, home, p.ID, c, specs[c.ID])
			end := func() {}
			// A check that needs what the project doesn't allow, such as its
			// VM or a simulator, can't run (J1.8): nothing of it is used.
			refused := permissionRefusal(perm, c)
			if refused == nil && len(c.Devices) > 0 {
				// A mobile check reaches the run's devices through its
				// check service, with a grant of its own (ADR-025).
				svc := serviceFor(in.RunDir)
				if svc == nil {
					refused = &lima.Refusal{Reason: "the mobile check " + c.ID + " can't run: the run's check service, which runs its device operations, is not running",
						Next: "read the driver's log for why the check service could not start"}
				} else {
					env, stop, err := svc.checkGrant(c)
					if err != nil {
						return steps.Result{}, err
					}
					end = stop
					spec.Sockets, spec.Env = slices.Clone(spec.Sockets), slices.Clone(spec.Env)
					mobileSpec(&spec, svc.socket, env)
				}
			}
			var got ran
			var err error
			if refused == nil {
				got, err = r.certifyOne(ctx, tr, c, tasks, spec, outPath)
				end()
				if ref, ok := isRefusal(err); ok {
					refused, err = ref, nil
				}
			}
			if err != nil {
				return steps.Result{}, err
			}
			if refused == nil && got.status == StatusFail && got.class.Class == ClassSetup && len(c.Devices) == 0 {
				// A setup diagnosis stands only when its repair changes the
				// result (#354): repair, run the check again, and a check that
				// fails the same way goes to the coding agent as a code failure.
				if got, err = r.settle(ctx, in, home, p, tr, c, tasks, spec, outPath, got); err != nil {
					return steps.Result{}, err
				}
			}
			if refused != nil {
				if required[c.ID] {
					// A required check that can't run is never a pass, nor its
					// failure: the run parks.
					return r.parkPending(ctx, in, home, p.ID, c.ID, refused)
				}
				// An optional one is recorded not run, with its reason, and
				// holds nothing (#332).
				if got, err = notRun(outPath, refused.Reason); err != nil {
					return steps.Result{}, err
				}
			}
			if len(c.Artifacts) > 0 && refused == nil {
				var s *lima.Session
				if c.Runtime {
					if s, err = tr.vm(); err != nil {
						return steps.Result{}, err
					}
				}
				if _, err := collectArtifacts(ctx, in.RunDir, dir, in.ProjectRoot, c, s, io.Discard); err != nil {
					if ref, ok := isRefusal(err); ok {
						if required[c.ID] {
							return r.parkPending(ctx, in, home, p.ID, c.ID, ref)
						}
						return blocked(ref), nil
					}
					return steps.Result{}, err
				}
			}
			res.Status, res.Exit, res.DurationMS, res.OutputTailPath = got.status, got.exit, got.duration, &outPath
			line.Output, line.Next = outPath, got.next
			if got.status == StatusFail {
				line.Class, line.Why = got.class.Class, got.class.Why
			}
			// Its skipped tests (#289): unknown when its setup failed, as
			// the check didn't run.
			skips := gotest.Unknown("the check didn't run, as its setup failed")
			if refused != nil {
				skips = gotest.Unknown("the check didn't run")
			}
			if got.skips != nil {
				skips = *got.skips
			}
			if err := writeSkipped(dir, c.ID, skips); err != nil {
				return steps.Result{}, err
			}
			line.Skipped = &skips
			_, after, err := candidate(ctx, in.ProjectRoot)
			if err != nil {
				return steps.Result{}, err
			}
			if changed = after != tree; changed {
				res.Status = StatusFail
				line.Next = fmt.Sprintf("the check changed the worktree, whose tree went from %s to %s, so its result can't certify either tree, and no later check ran: "+
					"make it write only in ignored files, its check home or TMPDIR, then run the checks again", tree, after)
			}
		}
		if err := writeResult(in.RunDir, dir, res); err != nil {
			return steps.Result{}, err
		}
		line.Status = res.Status
		out.Checks = append(out.Checks, line)
		if res.Status == StatusFail {
			failedIDs = append(failedIDs, c.ID)
			nexts = append(nexts, c.ID+": "+line.Next)
			if required[c.ID] {
				failedRequired++
			}
		}
		if changed {
			break
		}
	}
	return steps.Result{
		Outcome: steps.OK(),
		Output:  out,
		Captures: map[string]string{
			"tree_sha":   tree,
			"failed":     strconv.Itoa(failedRequired),
			"failed_ids": strings.Join(failedIDs, ","),
			"next":       strings.Join(nexts, "; "),
		},
	}, nil
}

// DocumentsWorkflow is the one workflow whose checks.run and checks.require
// take with.documents (#198): save-contracts, whose commit holds only the
// documents a setup run recorded.
const DocumentsWorkflow = "save-contracts"

// documentsOnly reads with.documents: "true" runs and requires the secret
// scan alone, and only a run of DocumentsWorkflow may ask for it, so no other
// workflow can leave out a required check.
func documentsOnly(in steps.Input) (bool, error) {
	switch in.With["documents"] {
	case "", "false":
		return false, nil
	case "true":
	default:
		return false, fmt.Errorf("with.documents must be true or false, not %q", in.With["documents"])
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return false, fmt.Errorf("read the run: %w", err)
	}
	if run.Workflow != DocumentsWorkflow {
		return false, fmt.Errorf("with.documents is only for %s, whose commit holds only a setup run's documents: a %s run must pass every required check", DocumentsWorkflow, run.Workflow)
	}
	return true, nil
}

// parkOnSecrets parks the run on the hits the secret scan found on tree,
// recorded as the run's findings with the decisions the operator made on
// them before (J3.11): no other check runs, and no repair is spent. The
// park's data, reason and next action name each finding by its place, never
// its value. Resume runs checks.run again, which scans the worktree again.
func parkOnSecrets(in steps.Input, tree string, hits []secretscan.Hit) (steps.Result, error) {
	review, err := secretscan.Record(in.RunDir, tree, hits)
	if err != nil {
		return steps.Result{}, fmt.Errorf("record the secret scan's findings: %w", err)
	}
	park := review.Park()
	base, err := ledgerBase(in)
	if err != nil {
		return steps.Result{}, err
	}
	where := "the base branch"
	if base != "" {
		where = "origin/" + base
	}
	reason := fmt.Sprintf("%s: the secret scan found %d on the tree %s: %s", secretscan.Findings, len(park.Findings), tree, park.Places())
	next := "review each finding with `" + secretscan.ReviewCommand(in.RunID()) + "`: remove a real secret, and replace it at its provider if it was ever committed; " +
		"a false positive counts once " + where + " holds its entry of " + secretscan.AllowFile + "; then `prodcaptain resume " + in.RunID() + "`, which scans the worktree again"
	return steps.Result{
		Outcome: steps.Blocked(reason, next),
		Output:  park,
		Captures: map[string]string{
			"tree_sha": tree, "failed": "1", "failed_ids": secretscan.CheckID, "next": secretscan.CheckID + ": " + next,
		},
	}, nil
}

// SecretsPark is the data of a run parked on the secret scan's findings, and
// the decisions the run's review holds now, which the operator may have made
// since it parked: ok is false for any other run.
func SecretsPark(runDir string, data any) (secretscan.Park, bool) {
	park, ok := secretscan.ParkOf(data)
	if !ok {
		return secretscan.Park{}, false
	}
	if r, found, err := secretscan.ReadReview(runDir); err == nil && found && r.Tree == park.Tree {
		return r.Park(), true
	}
	return park, true
}

// scanSecrets runs the reserved secret scan on tree and records it in dir. Its
// output has each hit's path and line, never a value, then the lines the allow
// list of the run's base accepts. A scan that can't run is an error, and
// leaves no record.
func scanSecrets(ctx context.Context, in steps.Input, dir, head, tree, profileSHA string) (Outcome, []secretscan.Hit, error) {
	start := time.Now()
	base, err := scanBase(ctx, in)
	if err != nil {
		return Outcome{}, nil, err
	}
	found, err := secretscan.Tree(ctx, in.ProjectRoot, tree, base)
	if err != nil {
		return Outcome{}, nil, fmt.Errorf("the secret scan: %w", err)
	}
	hits := found.Hits
	ms := time.Since(start).Milliseconds()
	var text strings.Builder
	for _, h := range hits {
		fmt.Fprintln(&text, h)
	}
	for _, h := range found.Accepted {
		fmt.Fprintf(&text, "accepted in %s: %s\n", secretscan.AllowFile, h)
	}
	outPath := filepath.Join(dir, secretscan.CheckID+".out")
	if err := os.WriteFile(outPath, []byte(text.String()), 0o600); err != nil {
		return Outcome{}, nil, err
	}
	exit := 0
	line := Outcome{ID: secretscan.CheckID, Required: true, Status: StatusPass, Output: outPath}
	if len(hits) > 0 {
		exit, line.Status = secretscan.ExitHits, StatusFail
		line.Next = "remove the secret at each place listed in " + outPath + ", without printing it, and repeat the scan with `" + secretscan.Command + "`"
	}
	return line, hits, writeResult(in.RunDir, dir, Result{
		ID: line.ID, Command: secretscan.Command, Exit: &exit, Status: line.Status, DurationMS: &ms,
		OutputTailPath: &outPath, HeadSHA: head, TreeSHA: tree, ProfileSHA256: profileSHA,
	})
}

// ledgerFile is deliver.LedgerFile, which this package can't import.
const ledgerFile = "delivery.json"

// BaseBranch is the base branch deliver.branch recorded for the run in
// runDir, or "" when it recorded none or it can't be read.
func BaseBranch(runDir string) string {
	base, _ := ledgerBase(steps.Input{RunDir: runDir})
	return base
}

// ledgerBase is the base branch deliver.branch recorded for the run, or ""
// when it recorded none.
func ledgerBase(in steps.Input) (string, error) {
	data, err := os.ReadFile(filepath.Join(in.RunDir, ledgerFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var ledger struct {
		Base string `json:"base"`
	}
	if err := json.Unmarshal(data, &ledger); err != nil {
		return "", fmt.Errorf("%s: %w", ledgerFile, err)
	}
	return ledger.Base, nil
}

// baseFetchError is a fetch of the base branch that failed, which parks the
// run: the scan can't tell whether the base holds a false positive's entry.
type baseFetchError struct {
	reason, next string
}

func (e *baseFetchError) Error() string { return e.reason }

// scanBase is the revision whose allow list the secret scan takes. It is
// where HEAD left the base branch deliver.branch recorded: the commit the
// run's branch started from. No agent wrote it, so an entry an agent adds,
// even one a later step commits, accepts nothing in that run. Once the
// operator decided a finding of the run a false positive (J3.11), it is
// origin's base branch as it is now, fetched, which holds the entry once the
// operator merged it there: never the run's own branch. It is "", which
// accepts nothing, for a run that recorded no base.
func scanBase(ctx context.Context, in steps.Input) (string, error) {
	base, err := ledgerBase(in)
	if err != nil || base == "" {
		return "", err
	}
	repo := gitx.Repo{Dir: in.ProjectRoot}
	tracking := "refs/remotes/origin/" + base
	review, _, err := secretscan.ReadReview(in.RunDir)
	if err != nil {
		return "", err
	}
	if review.BaseNow {
		if _, err := repo.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":"+tracking); err != nil {
			return "", &baseFetchError{
				reason: fmt.Sprintf("the secret scan can't read origin/%s, whose allow list accepts a false positive: %v", base, err),
				next:   "make `git fetch origin " + base + "` work in " + in.ProjectRoot,
			}
		}
		out, err := repo.Run(ctx, "rev-parse", "--verify", "--quiet", tracking+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("the secret scan: read origin/%s: %w", base, err)
		}
		return strings.TrimSpace(out), nil
	}
	out, err := repo.Run(ctx, "merge-base", tracking, "HEAD")
	if err != nil {
		return "", fmt.Errorf("the secret scan: find where the branch left origin/%s: %w", base, err)
	}
	return strings.TrimSpace(out), nil
}

// The states checks.require finds a required check in.
const (
	statePass    = "pass"
	stateMissing = "missing"
	stateStale   = "stale"
	stateFailed  = "failed"
	stateNotRun  = "not run"
)

// Finding is one required check as checks.require found it.
type Finding struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	// Status is the record's status when the check passed (PASS or
	// NOT_APPLICABLE), and Optional marks a check the profile doesn't require,
	// as Certify finds it. Neither is part of checks.require's output.
	Status   string `json:"-"`
	Optional bool   `json:"-"`
	// Log is the path of the check's output in the run folder, and
	// Artifacts are the files it left as evidence, when its record on the
	// tree names them (J3.9). Neither is part of checks.require's output.
	Log       string     `json:"-"`
	Artifacts []Artifact `json:"-"`
	// Skipped are the check's skipped tests, known or unknown, when its
	// record on the tree shows it ran; nil for the secret scan, a check that
	// doesn't apply, and one with no record on the tree (#289). It is not
	// part of checks.require's output.
	Skipped *gotest.Skips `json:"-"`
}

// NotRun reports whether the check couldn't run on the tree (#332).
func (f Finding) NotRun() bool { return f.State == stateNotRun }

// Passed reports whether the check passed, or is NOT_APPLICABLE, on the tree.
func (f Finding) Passed() bool { return f.State == statePass }

// Line is the finding on one line: its ID, whether it is optional, and its
// status when it passed, or else its state and why; then its log and its
// artifacts, each by its path in the run folder, with an artifact's sha256.
func (f Finding) Line() string {
	text := "`" + f.ID + "`"
	if f.Optional {
		text += " (optional)"
	}
	switch {
	case f.State == statePass:
		text += ": " + f.Status
	case f.State == stateNotRun:
		// Never a pass: shown as not run, with why (#332).
		text += ": not run (" + f.Detail + ")"
		if f.Optional {
			text += "; it is optional and holds nothing"
		}
	case f.Detail == "":
		text += ": " + f.State
	default:
		text += ": " + f.State + " (" + f.Detail + ")"
	}
	if f.Skipped != nil {
		text += "; " + f.Skipped.String()
	}
	if f.Log != "" {
		text += "; log `" + f.Log + "`"
	}
	for i, a := range f.Artifacts {
		if i == 0 {
			text += "; artifacts:"
		} else {
			text += ","
		}
		text += " `" + a.Path + "` (sha256 `" + a.SHA256 + "`)"
	}
	return text
}

// RequireOutput is checks.require's output.
type RequireOutput struct {
	TreeSHA string    `json:"tree_sha"`
	Checks  []Finding `json:"checks"`
}

// Require is checks.require: each required check of the run's profile, and
// each ID in with.checks (separated by commas), must have passed, or be
// NOT_APPLICABLE, on the worktree's candidate tree, under the profile as it
// is now. A check with no record for that tree is missing, or stale when it
// ran only on another tree or under another profile; a
// missing, stale or failed check is never a pass, and fails the step, naming
// each (P8). A check the run's issues require and the profile doesn't run
// fails it too, named with its fix. With no required check at all, it fails
// too.
func (r Runner) Require(ctx context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return steps.Result{}, errors.New("checks.require needs a run and its worktree")
	}
	home, err := r.home()
	if err != nil {
		return steps.Result{}, err
	}
	p, list, err := project(home, in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	docs, err := documentsOnly(in)
	if err != nil {
		return steps.Result{}, err
	}
	var ids []string
	for _, c := range list {
		if c.Required && !docs {
			ids = append(ids, c.ID)
		}
	}
	// The checks the run's issue requires add to the profile's (J3.7). One
	// the profile doesn't run, an ID that isn't valid among them, is a
	// problem with its fix, as Certify and preflight name it.
	var extra, unknown []string
	if !docs {
		if extra, err = IssueRequired(in.RunDir); err != nil {
			return steps.Result{}, err
		}
		unknown = UnknownRequired(extra, list)
	}
	for _, id := range extra {
		i := slices.IndexFunc(list, func(c profile.Check) bool { return c.ID == id })
		if i >= 0 && list[i].NotApplicableReason == nil && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, id := range strings.Split(in.With["checks"], ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			if err := validID(id); err != nil {
				return steps.Result{}, fmt.Errorf("with.checks: %w", err)
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 && len(unknown) == 0 {
		return steps.Result{Outcome: steps.Failed("no check is required, and a missing check is never a pass",
			"add one with `prodcaptain profile add-check <id> --command=<command>`, or mark one required in "+p.Path+", then "+in.AbandonThenRerun())}, nil
	}
	_, tree, err := candidate(ctx, in.ProjectRoot)
	if err != nil {
		return steps.Result{}, err
	}
	found, problems := certify(in.RunDir, tree, ids, p.CheckSHA256())
	var fixes []string
	if len(problems) > 0 {
		fixes = append(fixes, "read each failed check's output in the run folder's "+CertDir+"/"+tree+"/ and fix its cause")
	}
	for _, bad := range unknown {
		problems = append(problems, "the issue requires the check "+bad)
	}
	if len(unknown) > 0 {
		fixes = append(fixes, "add each check the issue requires and the profile doesn't run to "+p.Path+
			" with `prodcaptain profile add-check <id> --command=<command>`, or correct the issue's Required checks: line")
	}
	out := RequireOutput{TreeSHA: tree, Checks: found}
	res := steps.Result{Outcome: steps.OK(), Output: out, Captures: map[string]string{"tree_sha": tree, "problems": strconv.Itoa(len(problems))}}
	if len(problems) > 0 {
		res.Outcome = steps.Failed("the required checks did not all pass on the candidate tree "+tree+": "+strings.Join(problems, "; "),
			strings.Join(fixes, "; ")+"; then "+in.AbandonThenRerun())
	}
	return res, nil
}

// Certify is checks.require's rule for the run's profile on tree, for a step
// that certifies a tree it did not build: each required check must have
// passed, or be NOT_APPLICABLE, on tree under the profile as it is now. It
// returns the state of every check of the profile, optional ones included, and
// of the secret scan, which always runs, as the same rule finds them. It also
// returns a problem for each required check of the profile and for the secret
// scan, which is always required, that didn't pass, and one when no check is
// required, since a missing check is never a pass (P8).
func (r Runner) Certify(runDir, tree string) ([]Finding, []string, error) {
	home, err := r.home()
	if err != nil {
		return nil, nil, err
	}
	p, list, err := project(home, runDir)
	if err != nil {
		return nil, nil, err
	}
	// The checks the run's issues require count as required (J3.8, J4.1).
	set, extra, err := requiredSet(runDir, list)
	if err != nil {
		return nil, nil, err
	}
	found := []Finding{}
	var problems []string
	required := 0
	for _, c := range list {
		f := find(runDir, tree, c.ID, p.CheckSHA256())
		f.Optional = !set[c.ID]
		found = append(found, f)
		if set[c.ID] {
			required++
			if f.State != statePass {
				problems = append(problems, fmt.Sprintf("%s %s (%s)", c.ID, f.State, f.Detail))
			}
		}
	}
	for _, bad := range UnknownRequired(extra, list) {
		problems = append(problems, "the issue requires the check "+bad)
	}
	scan := find(runDir, tree, secretscan.CheckID, p.CheckSHA256())
	found = append(found, scan)
	if scan.State != statePass {
		problems = append(problems, fmt.Sprintf("%s %s (%s)", scan.ID, scan.State, scan.Detail))
	}
	if required == 0 {
		problems = append(problems, "no check is required in "+p.Path+", and a missing check is never a pass")
	}
	return found, problems, nil
}

// certify finds each check of ids on tree, under the profile whose sha256 is
// profileSHA, and names each one that did not pass.
func certify(runDir, tree string, ids []string, profileSHA string) ([]Finding, []string) {
	found := []Finding{}
	var problems []string
	for _, id := range ids {
		f := find(runDir, tree, id, profileSHA)
		found = append(found, f)
		if f.State != statePass {
			problems = append(problems, fmt.Sprintf("%s %s (%s)", id, f.State, f.Detail))
		}
	}
	return found, problems
}

// Recorded is one check of a run's last certification, as `prodcaptain
// status` and the Run screen show it: its status, its skipped tests and its
// log (J3.5).
type Recorded struct {
	ID      string        `json:"id"`
	Status  string        `json:"status"`
	Skipped *gotest.Skips `json:"skipped,omitempty"`
	Log     string        `json:"log,omitempty"`
	// Reason is why a NOT_RUN check did not run.
	Reason string `json:"reason,omitempty"`
}

// Line is the check on one line: its ID and status (a check that could not
// run as "not run (<reason>)"), then its skipped tests.
func (r Recorded) Line() string {
	text := r.ID + ": " + r.Status
	if r.Status == StatusNotRun {
		text = r.ID + ": not run (" + r.Reason + ")"
	}
	if r.Skipped != nil {
		text += "; " + r.Skipped.String()
	}
	return text
}

// LastCertified is the tree a run last recorded checks on, and each check's
// record there, the secret scan first, then in ID order: none when the run
// has certified no tree.
func LastCertified(runDir string) (string, []Recorded) {
	entries, err := os.ReadDir(filepath.Join(runDir, CertDir))
	if err != nil {
		return "", nil
	}
	tree, newest := "", time.Time{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() {
			continue
		}
		if tree == "" || info.ModTime().After(newest) {
			tree, newest = e.Name(), info.ModTime()
		}
	}
	if tree == "" {
		return "", nil
	}
	files, _ := filepath.Glob(filepath.Join(runDir, CertDir, tree, "*.json"))
	out := []Recorded{}
	for _, path := range files {
		name := filepath.Base(path)
		if strings.HasSuffix(name, ".artifacts.json") || strings.HasSuffix(name, ".skipped.json") {
			continue
		}
		res, err := readResult(runDir, path)
		if err != nil || res.ID != strings.TrimSuffix(name, ".json") {
			continue
		}
		f := find(runDir, tree, res.ID, res.ProfileSHA256)
		rec := Recorded{ID: res.ID, Status: res.Status, Skipped: f.Skipped, Log: f.Log}
		if res.Status == StatusNotRun {
			rec.Reason = notRunReason(runDir, res)
		}
		out = append(out, rec)
	}
	slices.SortStableFunc(out, func(a, b Recorded) int {
		switch {
		case a.ID == secretscan.CheckID:
			return -1
		case b.ID == secretscan.CheckID:
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return tree, out
}

// find is the state of check id on tree, under the profile whose
// profile.CheckSHA256 is profileSHA. A record made under another profile is
// stale: the check's definition, its command or whether it applies, may have
// changed since. A change to the profile's permissions alone, an answer to an
// outstanding requirement, leaves it current.
func find(runDir, tree, id, profileSHA string) Finding {
	f := Finding{ID: id}
	res, err := readResult(runDir, filepath.Join(runDir, CertDir, tree, id+".json"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		f.State, f.Detail = stateMissing, "no record for this tree"
		others, _ := filepath.Glob(filepath.Join(runDir, CertDir, "*", id+".json"))
		if len(others) > 0 {
			var trees []string
			for _, o := range others {
				trees = append(trees, filepath.Base(filepath.Dir(o)))
			}
			f.State, f.Detail = stateStale, "it ran only on the tree "+strings.Join(trees, ", ")+", not on this one"
		}
	case err != nil:
		f.State, f.Detail = stateFailed, "its record can't be read: "+err.Error()
	case res.TreeSHA != tree || res.ID != id:
		f.State, f.Detail = stateStale, fmt.Sprintf("its record is of check %s on the tree %s", res.ID, res.TreeSHA)
	case res.ProfileSHA256 != profileSHA:
		f.State, f.Detail = stateStale, fmt.Sprintf("it ran under the profile with sha256 %s, and the profile is now %s, so the check may not be the one that ran", res.ProfileSHA256, profileSHA)
	case res.Status == StatusPass || res.Status == StatusNotApplicable:
		f.State, f.Status = statePass, res.Status
	case res.Status == StatusNotRun:
		f.State, f.Detail = stateNotRun, notRunReason(runDir, res)
	default:
		f.State, f.Detail = stateFailed, "its status is "+res.Status
	}
	if err == nil && res.TreeSHA == tree {
		if res.OutputTailPath != nil {
			if rel, relErr := filepath.Rel(runDir, *res.OutputTailPath); relErr == nil && filepath.IsLocal(rel) {
				f.Log = filepath.ToSlash(rel)
			}
		}
		f.Artifacts = readArtifacts(filepath.Join(runDir, CertDir, tree), id)
		if id != secretscan.CheckID && res.Status != StatusNotApplicable {
			skips := readSkipped(filepath.Join(runDir, CertDir, tree), id)
			f.Skipped = &skips
		}
	}
	return f
}
