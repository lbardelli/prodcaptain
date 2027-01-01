// Package app is the prodcaptain command line: the command dispatcher, the JSON
// envelope every command answers in, and the platform guard.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"prodcaptain"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/deliver"
	"prodcaptain/internal/factory/design"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/form"
	"prodcaptain/internal/factory/guard"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/inception"
	"prodcaptain/internal/factory/intake"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/journeys"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// Version is the JSON envelope's version. It changes only when the shape of
// the envelope or of a result breaks.
const Version = 1

// version is the binary's version. A release build sets it with
// -ldflags "-X prodcaptain/internal/app.version=<tag>".
var version string

// commit and releaseRepo are the commit a release was built from and the
// GitHub repository, as owner/name, it is published in. tools/release sets
// both with -ldflags -X, so no repository name is in the source; a source
// build leaves them empty. prodcaptain update reads the repository
// (architecture, Update and extension install).
var commit, releaseRepo string

// Error kinds: stable strings a caller can act on.
const (
	KindInvalidInput        = "invalid_input"
	KindUnsupportedPlatform = "unsupported_platform"
	KindInternal            = "internal"
	KindLeakFound           = "leak_found"
	KindLeakCheckNotRun     = "leak_check_not_run"
	KindLeakCheckError      = "leak_check_error"
	KindSetupProblem        = "setup_problem" // doctor found a problem
	KindControlError        = "control_error"
	KindProfileNotFound     = "profile_not_found"
	KindProfileExists       = "profile_exists"
	KindRunNotFound         = "run_not_found"
	KindRunActive           = "run_active"    // the run is running
	KindRunClosed           = "run_closed"    // the run was abandoned
	KindRunCompleted        = "run_completed" // the run has completed
	KindCheckRefused        = "check_refused" // prodcaptain check could not run the check
	KindCheckFailed         = "check_failed"  // the check ran and failed
	KindSecretFound         = "secret_found"
	KindSecretScanError     = "secret_scan_error"  // the scan could not run
	KindSecretScanStaged    = "secret_scan_staged" // something is staged
	KindSecretAllowRefused  = "secret_allow_refused"
)

// Error is a refusal or failure with a stable kind.
type Error struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Next    string `json:"next,omitempty"`   // the command that resolves a refusal, when known
	Detail  any    `json:"detail,omitempty"` // the structured result of a command that ran and failed
	exit    int    // the exit code; 0 means 1, every other command's
}

func (e *Error) Error() string { return e.Message }

func errf(kind, format string, a ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, a...)}
}

// envelope is the one JSON document a command prints under --json. RunID
// names the run a run command acted on or started.
type envelope struct {
	V      int    `json:"v"`
	RunID  string `json:"run_id,omitempty"`
	Result any    `json:"result,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

const usage = `usage:
  prodcaptain version [--json]
  prodcaptain doctor [--leak-check] [--json]
  prodcaptain home [--readiness] [--json]   (the project of this checkout: its progress, journeys, workflows and sidebar; --readiness adds the sign-in checks)
  prodcaptain contracts [--for=<run>] [--json]   (the contract documents and ADRs of this checkout's project, each with its approval state and the open issues citing it; --for: a blocked run of a project whose contracts these are, whose review then leads)
  prodcaptain pick issues|prs|milestones [--json]   (the open ones of this checkout's repository, through gh)
  prodcaptain install-cli [claude|codex] [--prune] [--json]   (installs the pinned agent CLIs into ~/.prodcaptain/cli)
  prodcaptain update [<tag>] [--json]   (installs a signed release in place of this binary, by rename, keeping it as prodcaptain.prev; with no tag the latest that is not a pre-release)
  prodcaptain extension install [--json]   (installs the VS Code extension a release binary carries, with VS Code's code command)
  prodcaptain skills link [--from <checkout>] [--json]   (extracts the binary's skills, or takes the checkout's, into ~/.prodcaptain/skills and links each into ~/.claude/skills and ${CODEX_HOME:-~/.codex}/skills; leaves other entries untouched)
  prodcaptain acceptance run [--spec <file>] [--home <dir>] [--wait] [--json]   (release acceptance with a release build, in a temporary acceptance folder, outside every checkout, holding the runs' ProdCaptain home and the fresh clones side by side: clones each target of the spec, ~/.prodcaptain/acceptance.json by default, and starts its runs in order; --wait waits for each, and lists the runs that wait for you)
  prodcaptain acceptance verify [--spec <file>] [--home <dir>] [--json]   (checks the runs acceptance made against this release build and writes acceptance-report.json beside the binary; run it in a checkout of the release repository)
  prodcaptain account status [<provider> [<n>]] [--json]   (each account's sign-in, as its CLI reports it)
  prodcaptain account add <provider> [--label <label>] [--billing subscription|api] [--json]
  prodcaptain account remove <provider> <n> [--json]
  prodcaptain account login <provider> <n> [--json]   (runs the CLI's own login for that account; --json answers with the terminal to run it in)
  prodcaptain profile import <earlier-profile.json> [--network <id,...>] [--json]
  prodcaptain profile show [<id>] [--json]
  prodcaptain profile add-check <id> [<profile>] --command=<command> [--timeout=<seconds>] [--optional] [--network] [--skips=go-test-json] [--runtime] [--setup=<task,...>] [--artifacts=<path,...>] [--devices=<ios,android>] [--for=<run>] [--json]   (adds one check, required unless --optional; --skips=go-test-json reads its skipped tests from go test -json, which it shows as text; --runtime runs it in the project's VM, after its --setup tasks when the factory certifies it; --devices makes it a mobile check, which uses the run's test devices through prodcaptain device; with --for, then continues that run if it is blocked because no check is required)
  prodcaptain profile add-task <id> [<profile>] --command=<command> [--timeout=<seconds>] [--runtime] [--service] [--ports=<port,...>] [--json]   (adds one task, such as a database reset; --runtime runs it in the project's VM, --service keeps it running until the run stops it, and --ports names the service's ports in the VM, which a mobile check reaches on the Mac)
  prodcaptain profile runtime lima|none [<profile>] [--network] [--cpus=<n>] [--memory=<GiB>] [--disk=<GiB>] [--json]   (gives the project its own Lima VM, with Docker Engine, for its runtime checks and tasks; --network lets the VM reach the internet; none removes it)
  prodcaptain profile devices ios [<profile>] --device-type=<id> --runtime=<id> [--json]   (the iOS Simulator prodcaptain-<project> a run creates and boots for its mobile checks)
  prodcaptain profile devices android [<profile>] --avd=<name> [--json]   (the AVD a run starts read-only for its mobile checks)
  prodcaptain profile devices ios|android none [<profile>] [--json]   (removes the device; refused while a check uses it)
  prodcaptain profile set <key> [--profile=<id>] [--] <value> [--json]   (sets a role field, budget or ci.mode for one project, by default the current checkout's, over your settings; an empty value removes it; a ci.mode change also reads the project's CI setup at once)
  prodcaptain setup [--review] [--json]   (the project's setup in plain words: what you allowed, what ProdCaptain worked out and repaired, what is missing with the deliveries waiting for it, and the last known results; runs no check)
  prodcaptain setup --diagnose [--for=<run>] [--json]   (runs each check on a separate copy of the code, or of a blocked run's own files, and says if it is ready, repairable, needs you or fails because of the code; also shows what no check covers)
  prodcaptain setup --fix [--for=<run>] [--json]   (repairs what its permissions allow, tries each permission again, asks one question for what only you can provide, and with --for continues that blocked run, with the same ID, from where it stopped)
  prodcaptain setup --confirm=<check> [--optional] [--json]   (saves a check --diagnose found uncovered, with its settings, in the profile)
  prodcaptain setup --allow=<permission>|--deny=<permission> [--profile=<id>] [--json], or --undo=<repair> [--json]   (changes a permission of this checkout's project, or the one --profile names: downloads, runtime, hosted_ci, or <ios|android>.<simulator|device|hosted_ci|person>, where a platform's evidence can come from; or forgets a saved repair)
  prodcaptain setup --allow=<permission> --fix [--for=<run>] [--json]   (allows it, as --allow=downloads --fix does for downloads, then fixes as --fix does, so the deliveries waiting for that answer continue)
  prodcaptain setup --stop [--json]   (stops the diagnosis or fix at work for the project; the last known results stay as they were)
  prodcaptain config get [<key>] [--json]
  prodcaptain config set <key> [--] <value> [--json]   (an empty value removes the setting; after --, the value is taken as given; a ci.mode change also reads, at once, the CI setup of each project it applies to)
  prodcaptain ci status [--profile=<id>] [--json]   (the CI setup of this checkout's project, or the one --profile names, for the mode its next run uses: in Local CI, each step of the repository's setup that is done or missing, with its fix; changes nothing)
  prodcaptain ci variable local|hosted [--profile=<id>] --confirm=<owner/repo> [--json]   (sets the repository's Actions variable PRODCAPTAIN_CI to local, or deletes it for hosted; it changes the repository on GitHub, so --confirm must name it)
  prodcaptain dismiss newer-release <key> [--json]   (Home stops showing the newer-release warning with that key, which Home gives, until its words change; doctor and run start still give it)
  prodcaptain text-file [--json] [--] <path>   (the name and text of a Markdown or plain text file, for a long value such as a goal; changes nothing)
  prodcaptain run <workflow> [<param>=<value>...] [--wait] [--foreground] [--json]   (a long value, such as goal, also as <param>-file=<path>: the run keeps the file's text)
  prodcaptain runs [--status <status>[,<status>...]] [--json]   (every run, the newest first; --status keeps those that show one of them)
  prodcaptain status <run> [--follow] [--graph] [--json]
  prodcaptain criteria <run> <n> confirmed|not-met [--note=<text>] [--json]   (records the outcome of criterion n of those the run couldn't confirm, which status lists until each has one; posts it on the issue, and closes the issue once every criterion is confirmed)
  prodcaptain watch --json   (one JSON line per change: runs_changed, run_event, config_changed, after a first runs_changed once it has looked; until stdin closes or its parent dies)
  prodcaptain delete <run> [--json]   (removes the folder of an abandoned or completed run; nothing in git or on GitHub)
  prodcaptain stop|resume|rerun|abandon <run> [--json]   (resume and rerun also take --wait and --foreground; resume also --from <node>, --role <role>, --provider <provider>, --model <model> and --account <n>)
  prodcaptain resume <run> --attach [--json]   (in a terminal: runs the interactive step the run waits at, then its driver continues the run)
  prodcaptain resume <run> --fix-handoff [--wait] [--foreground] [--json]   (sends the invalid handoff the run is blocked at back to the agent step that wrote it)
  prodcaptain recover <run> [--remove-stale] [--wait] [--foreground] [--json]   (Recover the worktree of a run its checkout blocks: saves every staged, unstaged and untracked change in the folder of the run that left them, cleans the checkout, then resumes the run; --remove-stale removes the stale registration of a checkout whose folder is gone that holds the run's branch, and no other)
  prodcaptain approve <run> --sha256 <manifest-sha256> [--wait] [--foreground] [--json]   (approves the contracts gate the run waits at, then its driver continues the run)
  prodcaptain answer <run> [--wait] [--foreground] [--json] [--] <answer>   (answers the question the run waits at: {"action": "answer"|"back"|"skip", "text": …}; then its driver continues the run)
  prodcaptain step complete [--json]   (run by the agent of an interactive step)
  prodcaptain check <id> [--json]   (run by an implementing agent: one check, which the run's check service runs in the sandbox or the project's VM; not delivery evidence)
  prodcaptain task <id> [--json]   (run by an implementing agent: one task, such as a database reset, through the run's check service)
  prodcaptain exec [--json] -- <command>   (run by an implementing agent: one command in the project's VM, through the run's check service)
  prodcaptain device ios|android <operation> [<arg>...] [--device=<id>] [--json]   (run by an implementing agent or a mobile check: install, launch, open-url, tap, swipe, type, ui, screenshot, logs, reset, info, and reverse for android, on the test device the run assigned, through the run's check service; any other device is refused)
  prodcaptain handoff validate <path> [--run <run>] [--json]   (run by an agent: checks the handoff it wrote against the run's handoff schema; changes nothing)
  prodcaptain plan check <path> [--brief <brief>] [--json]   (run by an agent: checks the plan's production criteria, and with --brief that it carries the feature brief's check plan, as the design run does, before the operator accepts it; changes nothing)
  prodcaptain secret-scan [--json]   (exits 0 clean, 1 with secrets found, 2 when the scan fails, 3 with staged changes)
  prodcaptain secret-scan allow <path>:<line> [--json]   (accepts one line the scan finds as a false positive, in .secret-scan-allow, which counts once you commit it; an agent step can't run it)
  prodcaptain secret-scan review <run> <path>:<line> threat|false-positive [--json]   (decides one finding a run stopped on: a positive threat needs remediation, a false positive is pending until the base branch holds its entry; then resume the run, which scans again; an agent step can't run it)
  prodcaptain guard greenfield <profile-path> [--json]   (from the worktree root: exits 0 only when the greenfield selection record holds)
  prodcaptain onboarding verify-approval <approval-record> <profile> <base-sha> [--json]   (exits 0 verified, 1 not verified, 2 on a usage error)
  prodcaptain onboarding check-citations <base-sha> <head-sha> [--json]   (exits 0 with no reference into the onboarding run folder, 1 with some, 2 when it can't check)
  prodcaptain audit-tests rank [--mode interactive|scheduled] [--min-runs <n>] [--max-runs <n>] [--top <n>] [--review-limit <n>] [--bounded <dir>] <report.json|dir>... [--json]
  prodcaptain audit-tests merge <draft.json> --review <file> | --not-run <reason> | --failed <reason> [--json]
  prodcaptain audit-tests render <report.json> [--json]
  prodcaptain audit-tests time [--timeout <s>] <out.json> <id>=<command>... [--json]
  prodcaptain audit-tests publish <report.json> --repo <owner/repo> --label <label> [--run-url <url>] [--dry-run] [--json]`

// env is what a command reads from its process. Tests stand in for another
// platform, home, working directory or shipped content with their own.
type env struct {
	goos, goarch string
	getenv       func(string) string
	dir          string // the working directory; empty means the process's own
	content      fs.FS  // the shipped workflows, skills and schemas; nil means the binary's
	// sandboxSelfTest is doctor's sandbox self-test; nil means the real one.
	sandboxSelfTest func(context.Context) ([]sandbox.Boundary, error)
	// claudeReleases and releasesHTTP stand in for Claude Code's release
	// bucket and its transport in the newer-release check; empty and nil
	// mean the real ones.
	claudeReleases string
	releasesHTTP   *http.Client
	// stdin is what an account login's CLI reads; nil means os.Stdin.
	// environ is the whole environment a child CLI starts from; nil means
	// os.Environ.
	stdin   io.Reader
	environ func() []string
	// multiAccount stands in for the pins' multi-account qualification;
	// nil means agentcli.MultiAccount.
	multiAccount func(string) bool
	// executable is this binary's path in a terminal spec; empty means
	// os.Executable.
	executable string
	// extension stands in for the VSIX the binary carries; nil means
	// prodcaptain.VSIX.
	extension []byte
}

type app struct {
	out    io.Writer
	errOut io.Writer // a foreground driver's output, so stdout keeps one document
	env    env
	json   bool
	runID  string
	// warnings are the prerequisite warnings of the run this command starts,
	// which its result carries under --json.
	warnings []doctor.Result
	// streamed is set by a command that wrote its result as a stream of
	// lines, such as watch, so no document follows them unless it failed.
	streamed bool
}

// Main runs one command and returns the process exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	return run(args, stdout, stderr, env{goos: runtime.GOOS, goarch: runtime.GOARCH, getenv: os.Getenv})
}

// RegisterBuiltins registers every built-in step: each package that owns
// built-ins registers its own. It is safe to call more than once.
func RegisterBuiltins() {
	doctor.Register()
	checks.Register()
	claim.Register()
	contract.Register()
	criteria.Register()
	deliver.Register()
	design.Register()
	form.Register()
	fetch.Register()
	guard.Register()
	handoff.Register()
	inception.Register()
	intake.Register()
	journeys.Register()
	milestone.Register()
	onboarding.Register()
	profile.Register()
	prompt.Register()
	publish.Register()
	review.Register()
	runs.Register()
}

func run(args []string, stdout, stderr io.Writer, e env) int {
	RegisterBuiltins()
	if e.content == nil {
		e.content = prodcaptain.Content
	}
	a := &app{out: stdout, errOut: stderr, env: e}
	return a.finish(a.dispatch(args))
}

// finish prints a command's result, or its error with the next action when
// there is one, and returns the process exit code.
func (a *app) finish(result any, err error) int {
	var fe *Error
	if err != nil && !errors.As(err, &fe) {
		fe = &Error{Kind: KindInternal, Message: err.Error()}
	}
	if a.json && (fe != nil || !a.streamed) {
		doc := envelope{V: Version, RunID: a.runID, Error: fe}
		if fe == nil {
			doc.Result = result
		}
		enc := json.NewEncoder(a.out)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(doc); err != nil {
			fmt.Fprintln(a.errOut, "prodcaptain:", err)
			return 1
		}
	} else if fe != nil {
		fmt.Fprintf(a.errOut, "prodcaptain: %s (%s)\n", fe.Message, fe.Kind)
		if fe.Next != "" && !strings.Contains(fe.Message, fe.Next) {
			fmt.Fprintf(a.errOut, "  next: %s\n", fe.Next)
		}
	}
	switch {
	case fe == nil:
		return 0
	case fe.exit != 0:
		return fe.exit
	}
	return 1
}

func (a *app) dispatch(args []string) (any, error) {
	// --json is found first, so that even a refusal is a document. After
	// "--" every argument is a value, never a flag.
	for _, s := range args {
		if s == "--" {
			break
		}
		if s == "--json" {
			a.json = true
		}
	}
	if err := platformGuard(a.env.goos, a.env.goarch); err != nil {
		return nil, err
	}
	// Only the table's commands run (P23).
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if _, ok := commands[args[0]]; !ok {
			return nil, errf(KindInvalidInput, "%s", usage)
		}
		if err := checkSubcommand(args[0], args[1:]); err != nil {
			return nil, err
		}
	}
	// These read their own arguments: an agent CLI's hook adds one to step and
	// internal, and profile and config have subcommands.
	if len(args) > 0 {
		switch args[0] {
		case "home":
			return a.homeCommand(args[1:])
		case "contracts":
			return a.contractsCommand(args[1:])
		case "pick":
			return a.pick(args[1:])
		case "text-file":
			return a.textFileCommand(args[1:])
		case "step":
			return a.step(args[1:])
		case "check":
			return a.check(args[1:])
		case "task":
			return a.task(args[1:])
		case "exec":
			return a.execCommand(args[1:])
		case "device":
			return a.device(args[1:])
		case "handoff":
			return a.handoffCommand(args[1:])
		case "plan":
			return a.planCommand(args[1:])
		case "secret-scan":
			return a.secretScan(args[1:])
		case "setup":
			return a.setupCommand(args[1:])
		case "ci":
			return a.ciCommand(args[1:])
		case "guard":
			return a.guardCommand(args[1:])
		case "onboarding":
			return a.onboardingCommand(args[1:])
		case "audit-tests":
			return a.auditTestsCommand(args[1:])
		case "install-cli":
			return a.installCLI(args[1:])
		case "update":
			return a.updateCommand(args[1:])
		case "extension":
			return a.extensionCommand(args[1:])
		case "skills":
			return a.skillsCommand(args[1:])
		case "acceptance":
			return a.acceptanceCommand(args[1:])
		case "account":
			return a.account(args[1:])
		case "internal":
			return a.internal(args[1:])
		case "profile":
			return a.profile(args[1:])
		case "config":
			return a.config(args[1:])
		case "dismiss":
			return a.dismiss(args[1:])
		case "watch":
			return a.watch(args[1:])
		case "run", "runs", "status", "stop", "resume", "rerun", "recover", "abandon", "delete", "criteria":
			return a.runCommand(args[0], args[1:])
		case "approve":
			return a.approve(args[1:])
		case "answer":
			return a.answer(args[1:])
		}
	}
	var cmd string
	var rest []string
	leakCheck := false
	for _, s := range args {
		switch {
		case s == "--json":
		case s == "--leak-check":
			leakCheck = true
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "unknown option %s", s)
		case cmd == "":
			cmd = s
		default:
			rest = append(rest, s)
		}
	}
	switch {
	case cmd != "version" && cmd != "doctor":
		return nil, errf(KindInvalidInput, "%s", usage)
	case len(rest) > 0:
		return nil, errf(KindInvalidInput, "%s takes no arguments", cmd)
	case cmd == "version" && leakCheck:
		return nil, errf(KindInvalidInput, "version does not take --leak-check")
	case cmd == "version":
		v := binaryVersion()
		a.text("prodcaptain %s", v)
		return map[string]string{"version": v}, nil
	case !leakCheck:
		return a.doctor()
	default:
		return a.leakCheck()
	}
}

// doctor runs `prodcaptain doctor`: every check of the shared registry, each
// problem with its fix. A problem fails the command, with the report as the
// error's detail; a warning does not.
//
// A problem with ProdCaptain's home doesn't stop it: the checks that read or
// write under that home are reported as not run, and the others still run.
func (a *app) doctor() (any, error) {
	home, err := a.resolveHome()
	if err != nil {
		return nil, err
	}
	rep := doctor.Default.Doctor(context.Background(), a.doctorEnv(home, ""))
	for _, c := range rep.Checks {
		a.checkResult(c)
	}
	a.text("%d problems, %d warnings", rep.Problems, rep.Warnings)
	if rep.Problems > 0 {
		return nil, &Error{Kind: KindSetupProblem, Message: fmt.Sprintf("doctor found %d problems: follow the fix under each", rep.Problems), Detail: rep}
	}
	return rep, nil
}

// doctorEnv is the machine the shared registry's checks read, for doctor and
// run start. A run's worktree is the folder its checks read, wherever the
// command runs, and limits the profiles check to its project's profile.
func (a *app) doctorEnv(home, worktree string) doctor.Env {
	dir := a.env.dir
	if worktree != "" {
		dir = worktree
	}
	return doctor.Env{
		GOOS: a.env.goos, GOARCH: a.env.goarch, Getenv: a.env.getenv, Home: home, Dir: dir,
		Worktree: worktree, SandboxSelfTest: a.env.sandboxSelfTest,
		ClaudeReleases: a.env.claudeReleases, HTTP: a.env.releasesHTTP,
		Environ: a.env.environ, Content: a.env.content,
	}
}

// checkResult prints one check's result, and each problem with its fix.
func (a *app) checkResult(c doctor.Result) {
	a.text("%-8s %s: %s", c.Status, c.ID, c.Summary)
	for _, p := range c.Problems {
		if len(c.Problems) > 1 || p.Message != c.Summary {
			a.text("           %s", p.Message)
		}
		a.text("           fix: %s", p.Fix)
	}
}

// platformGuard refuses every command anywhere but macOS on Apple silicon,
// the only platform ProdCaptain supports (P1).
func platformGuard(goos, goarch string) error {
	if goos == "darwin" && goarch == "arm64" {
		return nil
	}
	return errf(KindUnsupportedPlatform, "prodcaptain runs only on macOS on Apple silicon (darwin/arm64), not on %s/%s", goos, goarch)
}

// text prints human output. Under --json, stdout carries exactly one
// document, so it prints nothing.
func (a *app) text(format string, args ...any) {
	if !a.json {
		fmt.Fprintf(a.out, format+"\n", args...)
	}
}

// binaryVersion is the release tag, else the module version the go command
// stamped from the checkout, else "dev".
func binaryVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

// home is ProdCaptain's folder: PRODCAPTAIN_HOME, else ~/.prodcaptain. A command
// refuses to start, before it writes anything, when a folder variable is not
// absolute or the home is at or under a sign-in folder (P5); doctor reports
// the same problems.
func (a *app) home() (string, error) {
	home, err := a.resolveHome()
	if err != nil {
		return "", err
	}
	if ps := doctor.HomeProblems(home, a.env.getenv); len(ps) > 0 {
		msgs := make([]string, len(ps))
		for i, p := range ps {
			msgs[i] = p.Message + ": " + p.Fix
		}
		return "", errf(KindInvalidInput, "%s", strings.Join(msgs, "; "))
	}
	return home, nil
}

// resolveHome is ProdCaptain's folder as the variables give it, unchecked.
func (a *app) resolveHome() (string, error) {
	if h := a.env.getenv("PRODCAPTAIN_HOME"); h != "" {
		return h, nil
	}
	if h := a.env.getenv("HOME"); h != "" {
		return filepath.Join(h, ".prodcaptain"), nil
	}
	return "", errf(KindInvalidInput, "neither PRODCAPTAIN_HOME nor HOME is set")
}

// path is a file argument, read from the command's working directory.
func (a *app) path(file string) string {
	if filepath.IsAbs(file) {
		return file
	}
	return filepath.Join(a.env.dir, file)
}

// leakFix resolves a leak check's matches.
const leakFix = doctor.LeakFix

// leakCheck runs `doctor --leak-check` on the repository of the working
// directory, with the terms of ProdCaptain's profiles and of the earlier
// factory's profiles in ~/.factory (ADR-012).
func (a *app) leakCheck() (any, error) {
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	r := doctor.LeakCheck(doctor.LeakSources{Dir: a.env.dir, Homes: doctor.LeakHomes(home, a.env.getenv("HOME"))})
	summary := fmt.Sprintf("leak check: %s (%d terms", r.Status, r.Terms)
	if len(r.Dropped) > 0 {
		summary += "; left out as the product's own name: " + strings.Join(r.Dropped, ", ")
	}
	a.text("%s)", summary)
	if r.Error != "" {
		a.text("  %s", r.Error)
	}
	for _, m := range r.Matches {
		a.text("  %s:%d: %s (%s)", m.Path, m.Line, m.Term, m.Source)
	}
	switch r.Status {
	case doctor.LeakPass:
		return r, nil
	case doctor.LeakFail:
		return nil, &Error{Kind: KindLeakFound, Message: fmt.Sprintf("the leak check found project terms (%d matches): %s", len(r.Matches), leakFix), Detail: r}
	case doctor.LeakNotRun:
		return nil, &Error{Kind: KindLeakCheckNotRun, Message: "the leak check has no terms: " + doctor.LeakNotRunFix(home), Detail: r}
	default:
		return nil, &Error{Kind: KindLeakCheckError, Message: fmt.Sprintf("the leak check could not scan (%s): %s", r.Error, r.Fix), Detail: r}
	}
}
