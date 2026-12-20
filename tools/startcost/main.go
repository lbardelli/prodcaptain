// Command startcost measures the start cost of the reads the VS Code extension
// makes (ADR-006): how long the prodcaptain binary takes from its start to the
// JSON envelope it writes, cold and warm. It is the Stage 3 spike's harness;
// the method, numbers and decision are in
// docs/research/2026-12-20-cli-start-cost.md.
//
//	go run ./tools/startcost [-projects 5] [-runs 20] [-warm 200] [-cold 30] [-limit 100ms]
//
// It builds the binary with the release flags, fills a new ProdCaptain folder in
// a temporary folder with projects and runs, measures, prints a Markdown
// report with every sample, and removes the temporary folder. It writes
// nothing else.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// ldflags set the version, as the release tool does. The measured build
// differs from the release build (architecture, Release tool) in two ways:
// the release build also sets the commit and the release repository with -X,
// variables that don't exist yet (the commit comes from Go's build info), and
// it builds with -tags release, which will embed the VSIX and has no files
// yet. A release binary will therefore be larger than the one measured.
const ldflags = "-X prodcaptain/internal/app.version=v0.0.0-startcost"

func main() {
	projects := flag.Int("projects", 5, "projects in the ProdCaptain folder")
	perProject := flag.Int("runs", 20, "runs per project")
	warm := flag.Int("warm", 200, "warm samples per command")
	cold := flag.Int("cold", 30, "cold samples per command")
	limit := flag.Duration("limit", 100*time.Millisecond, "the warm p95 a read may take with one process per call")
	flag.Parse()
	if err := run(os.Stdout, *projects, *perProject, *warm, *cold, *limit); err != nil {
		fmt.Fprintln(os.Stderr, "startcost:", err)
		os.Exit(1)
	}
}

// command is one read the extension makes, with the arguments after the
// binary. A nil args is the floor: /usr/bin/true, which writes no envelope.
type command struct {
	name string
	args []string
}

func run(out io.Writer, projects, perProject, warmN, coldN int, limit time.Duration) error {
	// The decision rests on the warm samples: with none, there is no evidence.
	if warmN < 1 {
		return fmt.Errorf("-warm is %d: the decision needs at least one warm sample of each read", warmN)
	}
	tmp, err := os.MkdirTemp("", "startcost-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	// Worktrees are compared with git's toplevel, which resolves symlinks
	// such as macOS's /var -> /private/var.
	if tmp, err = filepath.EvalSymlinks(tmp); err != nil {
		return err
	}
	bin := filepath.Join(tmp, "bin", "prodcaptain")
	if err := build(bin); err != nil {
		return err
	}
	home := filepath.Join(tmp, "home")
	env := append(os.Environ(), "PRODCAPTAIN_HOME="+home)
	seeded, err := seed(tmp, bin, home, env, projects, perProject)
	if err != nil {
		return err
	}

	cmds := []command{
		{"true (floor)", nil},
		{"version --json", []string{"version", "--json"}},
		{"runs --json", []string{"runs", "--json"}},
		{"status <run> --json", []string{"status", seeded.target, "--json"}},
	}
	// The data and the binary are read once before any sample, so warm
	// samples measure starts, not the first read from disk.
	for range 10 {
		for _, c := range cmds {
			if _, err := sample(bin, c, env, tmp); err != nil {
				return err
			}
		}
	}
	warm := map[string][]time.Duration{}
	for range warmN {
		for _, c := range cmds { // interleaved, so drift hits each command alike
			d, err := sample(bin, c, env, tmp)
			if err != nil {
				return err
			}
			warm[c.name] = append(warm[c.name], d)
		}
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		return err
	}
	cold := map[string][]time.Duration{}
	for i := range coldN {
		for j, c := range cmds[1:] {
			// A copy never run before: the kernel checks its code signature
			// and maps it for the first time.
			fresh := filepath.Join(tmp, "cold", strconv.Itoa(i), strconv.Itoa(j), "prodcaptain")
			if err := os.MkdirAll(filepath.Dir(fresh), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(fresh, data, 0o700); err != nil { // #nosec G306 -- an executable the harness runs
				return err
			}
			d, err := sample(fresh, c, env, tmp)
			if err != nil {
				return err
			}
			cold[c.name] = append(cold[c.name], d)
		}
	}
	report(out, reportData{
		cmds: cmds, warm: warm, cold: cold, limit: limit, size: len(data),
		projects: projects, runs: projects * perProject, seeded: seeded,
	})
	return nil
}

// build compiles the binary as the release tool does: no cgo, trimmed paths
// and the version set by -ldflags -X.
func build(bin string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", ldflags, "-o", bin, "./cmd/prodcaptain") // #nosec G204 -- fixed arguments
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build the binary (run from the repository root): %w", err)
	}
	return nil
}

// workflows are the runs seeded, in turn: each shipped workflow with the
// parameters it needs.
var workflows = []struct {
	name  string
	param string
}{
	{"develop-issue", "issue"},
	{"review-pr", "pr"},
	{"review-cycle", "pr"},
	{"run-skill", "skill"},
}

// stateSizes are the sizes, in bytes, of state.json files left by real runs
// of the engine ProdCaptain absorbed: the 5th, 15th, … 95th percentiles of the
// 162 Agent Runner runs on the development Mac when this spike ran. Most of a
// large state is an agent's captured prompt, held again by each nested step.
var stateSizes = []int{715, 787, 1306, 1477, 2376, 4236, 21949, 22434, 42678, 64307}

// handoffSize is the size of the handoff summary in a completed or failed
// run's summary.json: about the median size of the 28 handoff.json files
// Old Factory's develop-issue runs of this repository left.
const handoffSize = 6000

// Indexes in statuses of the states that write a summary.json, and of the
// one whose driver died, which leaves its lock file behind.
const (
	completed   = 0
	failed      = 1
	interrupted = 4
)

// statuses are the recorded states the seeded runs end in, in turn. A
// running status with no driver reads as interrupted.
var statuses = []func(*model.Lifecycle){
	func(l *model.Lifecycle) { l.Status = model.StatusCompleted },
	func(l *model.Lifecycle) { l.Status, l.StatusReason = model.StatusFailed, "a required check failed" },
	func(l *model.Lifecycle) {
		l.Status = model.StatusStopped
		l.Park = &model.Park{Kind: model.ParkQuota, Step: "implement", Reason: "quota"}
	},
	func(l *model.Lifecycle) {
		l.Status = model.StatusParked
		l.Park = &model.Park{Kind: model.ParkApproval, Step: "approve", Reason: "waiting for approval"}
	},
	func(l *model.Lifecycle) { l.Status = model.StatusRunning },
}

// seeded is what seed made: the run status is timed on, and the size of the
// files the reads open that an executed run fills.
type seeded struct {
	target      string // the completed run with the largest state, which has a summary
	stateBytes  int64
	summaries   int
	staleLocks  int
	targetState int64
}

// seed fills home with projects, each a git checkout with a profile the
// binary imports, and their runs. Each run is made as prodcaptain run makes it,
// then given the files an executed run with its status leaves: a state.json
// with nested steps, sessions and captured variables, a summary.json when it
// completed or failed, and the lock file of a driver that died when it is
// interrupted.
func seed(tmp, bin, home string, env []string, projects, perProject int) (seeded, error) {
	var s seeded
	n := 0 // runs made so far, across projects
	for p := range projects {
		id := fmt.Sprintf("project-%d", p+1)
		wt := filepath.Join(tmp, "worktrees", id)
		if err := os.MkdirAll(wt, 0o700); err != nil {
			return s, err
		}
		if out, err := exec.Command("git", "init", "-q", wt).CombinedOutput(); err != nil { // #nosec G204 -- a folder this harness made
			return s, fmt.Errorf("git init: %w: %s", err, out)
		}
		doc, err := json.Marshal(map[string]any{
			"id": id, "worktree": wt,
			"github":  map[string]string{"repo": "example/" + id, "base_branch": "main"},
			"context": map[string]any{"docs": []any{}},
		})
		if err != nil {
			return s, err
		}
		file := filepath.Join(tmp, id+".json")
		if err := os.WriteFile(file, doc, 0o600); err != nil {
			return s, err
		}
		if _, err := envelope(bin, []string{"profile", "import", file, "--json"}, env, tmp); err != nil {
			return s, fmt.Errorf("import %s: %w", id, err)
		}
		prof, err := profile.Load(home, id)
		if err != nil {
			return s, err
		}
		settings, err := profile.LoadSettings(home)
		if err != nil {
			return s, err
		}
		resolved, err := profile.Resolve(profile.Layer{}, prof.Layer, settings)
		if err != nil {
			return s, err
		}
		for r := range perProject {
			w := workflows[r%len(workflows)]
			dir, made, err := runs.Create(runs.Spec{
				Home: home, Content: prodcaptain.Content, Workflow: w.name,
				Params:  map[string]string{w.param: strconv.Itoa(r + 1)},
				Project: id, Worktree: wt, Pins: profile.NewPins(resolved, prof.Doc), Version: "v0.0.0-startcost",
			})
			if err != nil {
				return s, fmt.Errorf("create a %s run: %w", w.name, err)
			}
			// Statuses cycle every run and sizes every cycle of statuses, so
			// each status gets every size.
			status := n % len(statuses)
			size := stateSizes[(n/len(statuses))%len(stateSizes)]
			n++
			if err := stateio.WriteState(executedState(made, status, size), dir); err != nil {
				return s, err
			}
			if err := stateio.UpdateLifecycle(dir, statuses[status]); err != nil {
				return s, err
			}
			info, err := os.Stat(filepath.Join(dir, runs.StateFile))
			if err != nil {
				return s, err
			}
			s.stateBytes += info.Size()
			switch status {
			case completed, failed:
				if err := writeSummary(dir, made, status == completed); err != nil {
					return s, err
				}
				s.summaries++
				if status == completed && info.Size() > s.targetState {
					s.target, s.targetState = made.ID, info.Size()
				}
			case interrupted:
				// A PID no process has: the lock is free, so the run reads as
				// interrupted, as after a crash.
				if err := os.WriteFile(filepath.Join(dir, "lock"), []byte("2147483646\n"), 0o600); err != nil {
					return s, err
				}
				s.staleLocks++
			}
		}
	}
	if s.target == "" {
		return s, errors.New("no completed run was seeded: raise -projects or -runs")
	}
	return s, nil
}

// executedState is the state.json of a run that has executed, about size
// bytes long. As in the engine's real states, a larger state is deeper (each
// nested step holds the captured variables again), and its bulk is an
// agent's captured prompt.
func executedState(run runs.Run, status, size int) *model.RunState {
	depth := 0
	switch {
	case size > 30000:
		depth = 2
	case size > 4000:
		depth = 1
	}
	steps := []string{"deliver", "review-cycle", "remediate"}
	data, _ := fs.ReadFile(prodcaptain.Content, run.WorkflowFile)
	workflow := string(data)
	build := func(prompt string) *model.RunState {
		var child *model.NestedStepState
		for d := depth; d >= 0; d-- {
			child = &model.NestedStepState{
				StepID:     steps[d],
				SessionIDs: map[string]string{"implementer": fmt.Sprintf("019b2f7c-1a2b-7c3d-8e4f-%012d", d)},
				CapturedVariables: map[string]model.CapturedValue{
					"prompt":        model.NewCapturedString(prompt),
					"contract_path": model.NewCapturedString(".factory/runs/" + run.ID + "/contract.md"),
					"changed_paths": model.NewCapturedList([]string{"internal/app/app.go", "internal/app/app_test.go"}),
				},
				LastSessionStepID: "implement",
				Child:             child,
			}
		}
		st := &model.RunState{
			RunID: run.ID, WorkflowFile: run.WorkflowFile, WorkflowName: run.Workflow, Params: run.Params,
			WorkflowHash: stateio.ComputeWorkflowHash(workflow),
			CurrentStep:  model.CurrentStep{Nested: child},
			Completed:    status == completed,
		}
		if status == failed {
			st.FailureReason = "check go-test failed after 2 repair attempts"
		}
		return st
	}
	empty, _ := json.Marshal(build(""))
	return build(filler(max(size-len(empty), 0) / (depth + 1)))
}

// writeSummary writes the summary.json a delivery run leaves when it ends, as
// review.summary writes it.
func writeSummary(dir string, run runs.Run, done bool) error {
	head := "8814c82dce23d1418df09cfdb8040dc7162b827a"
	outcome, reason := "done", (*string)(nil)
	if !done {
		r := "check go-test failed after 2 repair attempts"
		outcome, reason = "failed", &r
	}
	sum := review.Summary{
		Run:           review.RunRef{RunID: run.ID, ProjectID: run.Project, Workflow: run.Workflow},
		PR:            &review.PR{Number: 133, URL: "https://github.com/example/" + run.Project + "/pull/133"},
		HeadSHA:       &head,
		CheckRefs:     []string{"checks/deps.json", "checks/go-vet.json", "checks/go-test.json", "checks/govulncheck.json", "checks/leak-check.json"},
		FindingRefs:   []string{"review/findings.json", "challenge/decisions.json"},
		ApprovalRefs:  []string{},
		Usage:         "unavailable",
		Outcome:       outcome,
		Reason:        reason,
		UnresolvedIDs: []string{},
		Assumptions:   []review.Assumption{{Origin: review.HandoffOrigin, Text: "The profile's checks are the ones to run."}},
		FollowUps:     []review.FollowUp{},
		Handoff:       &review.HandoffOutput{Summary: filler(handoffSize), DBChanges: []string{}, OperatorActions: []string{}},
	}
	data, err := json.MarshalIndent(sum, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, review.SummaryFile), append(data, '\n'), 0o600)
}

// filler is n bytes of prose, which JSON holds without escapes.
func filler(n int) string {
	const line = "Implement the accepted finding in the package it names, run the profile's checks, and report each result. "
	return strings.Repeat(line, n/len(line)+1)[:n]
}

// sample is one start-to-envelope time: from just before the process starts
// to the end of the envelope's line on its stdout. The floor has no
// envelope, so its time ends at its exit.
func sample(bin string, c command, env []string, dir string) (time.Duration, error) {
	if c.args == nil {
		cmd := exec.Command("/usr/bin/true")
		start := time.Now()
		err := cmd.Run()
		return time.Since(start), err
	}
	return envelope(bin, c.args, env, dir)
}

// envelope runs the binary and times its envelope, which must be a result.
func envelope(bin string, args, env []string, dir string) (time.Duration, error) {
	cmd := exec.Command(bin, args...) // #nosec G204 -- the binary this harness built
	cmd.Env, cmd.Dir = env, dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	line, readErr := bufio.NewReader(stdout).ReadBytes('\n')
	elapsed := time.Since(start)
	_, _ = io.Copy(io.Discard, stdout)
	if err := errors.Join(readErr, cmd.Wait()); err != nil {
		return 0, fmt.Errorf("prodcaptain %s: %w: %s%s", strings.Join(args, " "), err, line, stderr.Bytes())
	}
	var doc struct {
		V      int             `json:"v"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(line, &doc); err != nil || doc.V != 1 || doc.Error != nil || doc.Result == nil {
		return 0, fmt.Errorf("prodcaptain %s: not a result envelope: %s", strings.Join(args, " "), line)
	}
	return elapsed, nil
}

// percentile is the nearest-rank percentile of sorted samples: the smallest
// sample that at least p percent of the samples are at or below.
func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := (p*len(sorted) + 99) / 100
	return sorted[max(rank, 1)-1]
}

type reportData struct {
	cmds           []command
	warm, cold     map[string][]time.Duration
	limit          time.Duration
	size           int
	projects, runs int
	seeded         seeded
}

func ms(d time.Duration) string { return strconv.FormatFloat(float64(d)/1e6, 'f', 1, 64) }

func report(out io.Writer, r reportData) {
	fmt.Fprintf(out, "# startcost\n\n- %s/%s, %d CPUs, %s\n", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())
	fmt.Fprintf(out, "- build: CGO_ENABLED=0 go build -trimpath -ldflags %q ./cmd/prodcaptain (%.1f MB)\n", ldflags, float64(r.size)/1e6)
	fmt.Fprintf(out, "- ProdCaptain folder: %d projects, %d runs; state.json %.1f KB a run on average (%.1f MB in all); %d summary.json files; %d stale run locks\n",
		r.projects, r.runs, float64(r.seeded.stateBytes)/float64(r.runs)/1e3, float64(r.seeded.stateBytes)/1e6, r.seeded.summaries, r.seeded.staleLocks)
	fmt.Fprintf(out, "- status reads a completed run with a summary.json and a %.1f KB state.json\n\n", float64(r.seeded.targetState)/1e3)
	fmt.Fprintln(out, "| Command | Mode | n | p50 ms | p95 ms | min ms | max ms |")
	fmt.Fprintln(out, "| --- | --- | --- | --- | --- | --- | --- |")
	worst, slowest := time.Duration(0), ""
	for _, mode := range []string{"warm", "cold"} {
		samples := r.warm
		if mode == "cold" {
			samples = r.cold
		}
		for _, c := range r.cmds {
			s := slices.Sorted(slices.Values(samples[c.name]))
			if len(s) == 0 {
				continue
			}
			p95 := percentile(s, 95)
			if mode == "warm" && c.args != nil && p95 > worst {
				worst, slowest = p95, c.name
			}
			fmt.Fprintf(out, "| `%s` | %s | %d | %s | %s | %s | %s |\n", c.name, mode, len(s), ms(percentile(s, 50)), ms(p95), ms(s[0]), ms(s[len(s)-1]))
		}
	}
	// Over the limit, the harness names the read and decides nothing: the
	// proxy removes only process starts (ADR-006), and a read can be slow for
	// its own work, as runs --json is with many runs.
	verdict := "one process per call"
	if worst > r.limit {
		verdict = "over the limit, no decision: find where `" + slowest + "` spends its time before choosing the exec(argv) proxy, which removes only process starts"
	}
	fmt.Fprintf(out, "\nWorst warm p95 of a read: %s ms (`%s`); limit %s ms: %s.\n\n## Samples (ms, in order taken)\n\n", ms(worst), slowest, ms(r.limit), verdict)
	for _, mode := range []string{"warm", "cold"} {
		samples := r.warm
		if mode == "cold" {
			samples = r.cold
		}
		for _, c := range r.cmds {
			if len(samples[c.name]) == 0 {
				continue
			}
			vals := make([]string, len(samples[c.name]))
			for i, d := range samples[c.name] {
				vals[i] = ms(d)
			}
			fmt.Fprintf(out, "- `%s` %s: %s\n", c.name, mode, strings.Join(vals, " "))
		}
	}
}
