// Package checks runs a project's checks in the check sandbox (ADR-014):
//
//   - checks.run, the certification: the reserved secret scan and every check
//     of the profile, on the candidate tree, recorded under
//     <run>/checks/<tree-sha>/;
//   - checks.require, which reports a missing, failed or stale check, and
//     never counts one as a pass (P8);
//   - Agent, behind `prodcaptain check <id>`: one check an implementing agent
//     runs, recorded under <run>/agent-checks/ with delivery_evidence false.
package checks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gotest"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
)

// The statuses of a check's record, as schemas/check-result.json names them.
const (
	StatusPass          = "PASS"
	StatusFail          = "FAIL"
	StatusNotApplicable = "NOT_APPLICABLE"
	// StatusNotRun is a check that could not run, such as an optional one
	// whose tool is missing: never a pass, and never a failure of the code.
	StatusNotRun = "NOT_RUN"
)

// The folders of a run that hold check records.
const (
	CertDir  = "checks"
	AgentDir = "agent-checks"
)

// NetworkHint is the next action of a check that failed with a network error
// while it had no network.
const NetworkHint = "this check may need `network: true`: if it must reach the network, set \"network\": true on it in the profile, as `prodcaptain profile import --network <id>` does"

// Result is one certification record: schemas/check-result.json.
type Result struct {
	ID             string  `json:"id"`
	Command        string  `json:"command"`
	Exit           *int    `json:"exit"`
	Status         string  `json:"status"`
	DurationMS     *int64  `json:"duration_ms"`
	OutputTailPath *string `json:"output_tail_path"`
	HeadSHA        string  `json:"head_sha"`
	TreeSHA        string  `json:"tree_sha"`
	ProfileSHA256  string  `json:"profile_sha256"`
}

// AgentRecord is the record of a check an agent ran. It is never delivery
// evidence.
type AgentRecord struct {
	ID               string    `json:"id"`
	Command          string    `json:"command"`
	Exit             *int      `json:"exit"`
	Status           string    `json:"status"`
	DurationMS       *int64    `json:"duration_ms"`
	OutputPath       *string   `json:"output_path"`
	Next             string    `json:"next,omitempty"`
	RanAt            time.Time `json:"ran_at"`
	DeliveryEvidence bool      `json:"delivery_evidence"`
}

// Runner runs checks in the sandbox. Its zero value is the process's own.
type Runner struct {
	// Exe is sandbox-exec; empty is sandbox.Exec.
	Exe string
	// Getenv is the caller's environment; nil is the process's.
	Getenv func(string) string
	// Dial reaches a host's HTTPS port, and Output runs a tool and gives
	// its output, for the trial of the project's permissions (J1.8); nil
	// is the real connection and the tool itself.
	Dial   func(ctx context.Context, host string) error
	Output func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// testExe, when set, replaces sandbox.Exec for a Runner with no Exe.
var testExe string

// UseSandboxExec makes path the sandbox-exec of every Runner with no Exe. It
// is for end-to-end tests that run where the seatbelt can't nest, and is
// called before any check runs.
func UseSandboxExec(path string) { testExe = path }

func (r Runner) exe() string {
	if r.Exe == "" {
		if testExe != "" {
			return testExe
		}
		return sandbox.Exec
	}
	return r.Exe
}

func (r Runner) getenv(name string) string {
	if r.Getenv == nil {
		return os.Getenv(name)
	}
	return r.Getenv(name)
}

// home is ProdCaptain's folder: PRODCAPTAIN_HOME, else ~/.prodcaptain.
func (r Runner) home() (string, error) {
	if h := r.getenv("PRODCAPTAIN_HOME"); h != "" {
		return h, nil
	}
	if h := r.getenv("HOME"); h != "" {
		return filepath.Join(h, ".prodcaptain"), nil
	}
	return "", errors.New("neither PRODCAPTAIN_HOME nor HOME is set, so there is no ProdCaptain home")
}

// ran is how one check ended.
type ran struct {
	status   string
	exit     *int
	duration *int64
	next     string
	// class is how a failed check is classified, and why (#354).
	class Classification
	// These describe the command that actually failed during certification.
	// setupTask is the setup task that failed, so the check did not run.
	setupTask     string
	networkDenied bool
	// skips are its skipped tests, once a certification ran it.
	skips *gotest.Skips
}

// ErrSandboxUnavailable is a check sandbox that can't apply a check's
// profile: the check didn't run, which is never its failure.
var ErrSandboxUnavailable = errors.New("the check sandbox can't run")

// specFor is the sandbox spec of check c of project in worktree, probed: an
// error wrapping ErrSandboxUnavailable means its own profile can't be applied
// here. agent is an agent's check, which can't read git metadata.
func (r Runner) specFor(ctx context.Context, home, project, worktree string, c profile.Check, agent bool) (sandbox.Spec, error) {
	spec, err := sandbox.ForCheck(home, project, worktree, c.Network, agent, r.getenv)
	if err != nil {
		return sandbox.Spec{}, err
	}
	if err := spec.Probe(ctx, r.exe(), r.getenv); err != nil {
		if ctx.Err() != nil {
			return sandbox.Spec{}, ctx.Err()
		}
		return sandbox.Spec{}, fmt.Errorf("%w for check %s: %w", ErrSandboxUnavailable, c.ID, err)
	}
	return spec, nil
}

// runOne runs check c in the sandbox of spec, with its output in outPath.
func (r Runner) runOne(ctx context.Context, spec sandbox.Spec, c profile.Check, outPath string) (ran, error) {
	return r.runOneTee(ctx, spec, c, outPath, nil)
}

// runOneTee is runOne, with the output also to tee, when it isn't nil.
func (r Runner) runOneTee(ctx context.Context, spec sandbox.Spec, c profile.Check, outPath string, tee io.Writer) (ran, error) {
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- the run's own folder
	if err != nil {
		return ran{}, err
	}
	// Through a pipe, never the file itself: the file is in ProdCaptain's run
	// state, which the check may neither read nor write, so a command that
	// examines its stdout, as cat does with fstat, would be refused.
	w := io.Writer(struct{ io.Writer }{f})
	if tee != nil {
		w = io.MultiWriter(f, tee)
	}
	res, err := r.runTo(ctx, spec, c, w, outPath)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return res, err
}

// runTo runs check c in the sandbox of spec, with its output to w, which
// writes outPath.
func (r Runner) runTo(ctx context.Context, spec sandbox.Spec, c profile.Check, w io.Writer, outPath string) (ran, error) {
	o, err := spec.Run(ctx, r.exe(), r.getenv, time.Duration(c.TimeoutS)*time.Second, w, c.Command)
	if err != nil {
		return ran{}, fmt.Errorf("check %s: %w", c.ID, err)
	}
	ms := o.Duration.Milliseconds()
	res := ran{status: StatusFail, exit: o.Exit, duration: &ms}
	switch {
	case o.Exit != nil && *o.Exit == 0:
		res.status = StatusPass
	case o.TimedOut:
		res.class = Classification{Class: ClassCode, Why: "it ran past its timeout, which is treated as a code failure"}
		res.next = fmt.Sprintf("the check ran past its timeout_s of %d s: make it faster, or raise timeout_s in the profile", c.TimeoutS)
	default:
		res.class = classifyOutput(tail(outPath), c.Network)
		if res.class.Class == ClassSetup && networkFailure(tail(outPath)) && !c.Network {
			res.next = NetworkHint
		} else if res.class.Class == ClassSetup {
			res.next = "its environment is not ready: " + res.class.Why + "; repair it, then run the check again"
		} else {
			res.next = "read the check's output in " + outPath + " and fix what it reports"
		}
	}
	return res, nil
}

// tailSize is how much of a check's output networkFailure reads.
const tailSize = 64 << 10

// tail is the end of the file at path.
func tail(path string) string {
	return tailFrom(path, 0)
}

// tailFrom reads at most tailSize bytes of output starting at offset.
func tailFrom(path string, offset int64) string {
	f, err := os.Open(path) // #nosec G304 -- the run's own folder
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err == nil {
		offset = max(offset, info.Size()-tailSize)
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return ""
	}
	data, _ := io.ReadAll(f)
	return string(data)
}

// networkMarks are what a failed connection or name lookup prints, in the
// tools checks commonly run.
var networkMarks = []string{
	"dial tcp", "dial udp", "no such host", "could not resolve host", "network is unreachable",
	"getaddrinfo", "enotfound", "eai_again", "name resolution", "connect eperm",
	"failed to connect to", "couldn't connect to server",
	// Java's (a blocked Gradle or Maven download) and other tools' words.
	"unknownhostexception", "unresolvedaddressexception", "nodename nor servname", "temporary failure in name resolution",
	"econnrefused", "etimedout", "enetunreach",
}

// setupMarks are what the other setup causes print, in the tools checks
// commonly run: a missing tool, a stale build file, a refused download (also
// on a check with network: true) and an unavailable device.
var setupMarks = []struct {
	what  string
	marks []string
}{
	{"a missing tool", []string{"command not found", "executable file not found", "xcrun: error: unable to find utility", "is not recognized as an internal or external command"}},
	{"a stale build file", []string{"missing go.sum entry", "updates to go.mod needed", "lockfile out of date", "package-lock.json are in sync", "pnpm-lock.yaml is not up to date", "the sandbox is not in sync with the podfile.lock", "cargo.lock needs to be updated"}},
	{"a refused download", []string{"failed to download", "could not download", "download failed", "403 forbidden", "407 proxy authentication"}},
	{"an unavailable device", []string{"no devices/emulators found", "no connected devices", "unable to find a device", "device not found", "no available devices", "unable to boot device"}},
}

// The classes of a failed check (#354).
const (
	ClassSetup = "setup"
	ClassCode  = "code"
)

// Classification is a failed check's class and the reason for it.
type Classification struct {
	Class string `json:"class"`
	Why   string `json:"why"`
}

// classifyOutput classifies a failed check by its output. Only a network
// error of a check with no network is a setup failure here; an unclear case
// is a code failure.
func classifyOutput(output string, network bool) Classification {
	if !network && networkFailure(output) {
		return Classification{Class: ClassSetup, Why: "its output shows a network error and the check has no network"}
	}
	if tempRefused(output) {
		return Classification{Class: ClassSetup, Why: "its output shows a temp folder the sandbox refuses"}
	}
	lower := strings.ToLower(output)
	for _, s := range setupMarks {
		for _, m := range s.marks {
			if strings.Contains(lower, m) {
				return Classification{Class: ClassSetup, Why: "its output shows " + s.what}
			}
		}
	}
	return Classification{Class: ClassCode, Why: "nothing in its output shows its environment, so it is treated as a code failure"}
}

// Stands reports whether a setup diagnosis stands after its repair: only when
// the check no longer fails the same way. A check that fails again with the
// same kind of output is a code failure, as when a failing assertion's
// message mentions a network error.
func Stands(before Classification, repaired bool, afterOutput string, network bool) Classification {
	if before.Class != ClassSetup {
		return before
	}
	if !repaired || classifyOutput(afterOutput, network).Class == ClassSetup {
		return Classification{Class: ClassCode, Why: "the check failed the same way after the repair, so it is a code failure"}
	}
	return before
}

// networkFailure reports whether output shows a network error: one of
// networkMarks, or a connection or a listener the sandbox refused. A
// Unix-domain socket's isn't one: network: true wouldn't allow it.
func networkFailure(output string) bool {
	for _, line := range strings.Split(strings.ToLower(output), "\n") {
		for _, m := range networkMarks {
			if strings.Contains(line, m) {
				return true
			}
		}
		if socketPermissionDenied(line) {
			return true
		}
	}
	return false
}

// socketPermissionDenied recognizes sandbox socket denials in lower-case
// output. Loopback sockets are network access too.
func socketPermissionDenied(line string) bool {
	return !strings.Contains(line, "unix") &&
		(strings.Contains(line, "connect eperm") ||
			strings.Contains(line, "operation not permitted") &&
				(strings.Contains(line, "connect") || strings.Contains(line, "socketexception") || strings.Contains(line, "listen") || strings.Contains(line, "bind")))
}

// lookupFailed is a failed name lookup in the full form a tool prints it,
// in lower case: the host it looked up is named, so an assertion that only
// quotes the error isn't one. macOS's getaddrinfo text is in the forms
// Python's and Ruby's tools print it, and Java's exception with no message
// only as the exception line itself.
var lookupFailed = regexp.MustCompile(`getaddrinfo (enotfound|eai_again) \S|could not resolve host: \S|lookup \S+( on \S+)?: no such host|unknownhostexception: \S|` +
	`\[errno 8\] nodename nor servname provided|getaddrinfo: nodename nor servname provided|` +
	`(^|caused by: )java\.nio\.channels\.unresolvedaddressexception`)

// networkRefused recognizes, in lower-case output, what a check with no
// network prints when the sandbox refuses it: a denied socket, or a name
// lookup, which fails first in most tools (npm, go, curl, Gradle, pip).
func networkRefused(line string) bool {
	return socketPermissionDenied(line) || lookupFailed.MatchString(line)
}

// checkByID is the profile's check named id.
func checkByID(list []profile.Check, id string) (profile.Check, error) {
	var ids []string
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
		ids = append(ids, c.ID)
	}
	return profile.Check{}, fmt.Errorf("the profile has no check %q; its checks are: %s", id, strings.Join(ids, ", "))
}

// validID refuses a check ID that isn't one plain file name, as its records
// are named after it.
func validID(id string) error {
	if !filepath.IsLocal(id) || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("the check ID %q can't name a record: use letters, digits and hyphens", id)
	}
	return nil
}

// project is the run's project profile and its checks.
func project(home, runDir string) (*profile.Profile, []profile.Check, error) {
	run, err := runs.ReadRun(runDir)
	if err != nil {
		return nil, nil, fmt.Errorf("read the run: %w", err)
	}
	p, err := profile.Load(home, run.Project)
	if err != nil {
		return nil, nil, err
	}
	return profileChecks(p)
}

// profileChecks is profile p and its checks, each with an ID that can name
// its record.
func profileChecks(p *profile.Profile) (*profile.Profile, []profile.Check, error) {
	list, err := p.Checks()
	if err != nil {
		return nil, nil, err
	}
	for _, c := range list {
		if err := validID(c.ID); err != nil {
			return nil, nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		// In any case: on most Macs its record would replace the scan's.
		if strings.EqualFold(c.ID, secretscan.CheckID) {
			return nil, nil, fmt.Errorf("profile %s: the check ID %q is reserved for the secret scan, which always runs: remove the check, or give it another ID", p.Path, c.ID)
		}
	}
	return p, list, nil
}

// candidate is the HEAD of the worktree, and the tree it holds.
func candidate(ctx context.Context, worktree string) (head, tree string, err error) {
	repo := gitx.Repo{Dir: worktree}
	out, err := repo.Run(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("read the worktree's HEAD: %w", err)
	}
	if tree, err = repo.WorktreeTree(ctx); err != nil {
		return "", "", fmt.Errorf("read the worktree's tree: %w", err)
	}
	return strings.TrimSpace(out), tree, nil
}

// writeJSON writes v, indented, to path through a temporary file, so a reader
// sees the old record or the new one, never a part.
func writeJSON(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeResult validates res against the run's check-result schema, and
// writes it to dir/<id>.json.
func writeResult(runDir, dir string, res Result) error {
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	schemas, err := handoff.Content(runDir)
	if err != nil {
		return err
	}
	if err := schema.Validate(schemas, "check-result", data); err != nil {
		return fmt.Errorf("the record of check %s: %w", res.ID, err)
	}
	return writeJSON(filepath.Join(dir, res.ID+".json"), data)
}

// readResult reads and validates the record at path.
func readResult(runDir, path string) (Result, error) {
	var res Result
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if err != nil {
		return res, err
	}
	schemas, err := handoff.Content(runDir)
	if err != nil {
		return res, err
	}
	if err := schema.Validate(schemas, "check-result", data); err != nil {
		return res, fmt.Errorf("%s: %w", path, err)
	}
	err = json.NewDecoder(bytes.NewReader(data)).Decode(&res)
	return res, err
}

// notRun is the outcome of a check that could not run, here a refusal to run
// it: its reason is the check's whole log, so the record shows it, and the
// check is neither a pass nor a failure of the project's code (#332).
func notRun(outPath, reason string) (ran, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if err := os.WriteFile(outPath, []byte(notRunPrefix+reason+"\n"), 0o600); err != nil {
		return ran{}, err
	}
	return ran{status: StatusNotRun, next: reason}, nil
}

const notRunPrefix = "prodcaptain: not run: "

// notRunReason is why a check recorded NOT_RUN did not run: its log's text.
func notRunReason(runDir string, res Result) string {
	const none = "no reason recorded"
	if res.OutputTailPath == nil {
		return none
	}
	rel, err := filepath.Rel(runDir, *res.OutputTailPath)
	if err != nil || !filepath.IsLocal(rel) {
		return none
	}
	data, err := os.ReadFile(filepath.Join(runDir, rel)) // #nosec G304 -- the run's own folder
	if err != nil {
		return none
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), strings.TrimSpace(notRunPrefix)))
}
