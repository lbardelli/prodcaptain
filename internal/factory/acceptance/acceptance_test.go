package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"prodcaptain"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/ask"
	engineexec "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/inception"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// The release repository the fixture binary is built from, which no spec may
// name.
const releaseRepo = "rel-owner/release-repo"

// reopensFile in a run's folder makes the run one whose contracts changed
// since their approval. It stands in for the contracts gate's check, which
// the built-ins install and this package doesn't register.
const reopensFile = "reopens"

func TestMain(m *testing.M) {
	// A resume a test expects refused, once accepted, starts this binary as the
	// run's driver: it must not run the tests again.
	if len(os.Args) > 1 && os.Args[1] == "internal" {
		fmt.Fprintln(os.Stderr, "this test binary drives no run")
		os.Exit(2)
	}
	runs.SetReopen("contract.gate", func(dir string) (string, error) {
		if _, err := os.Stat(filepath.Join(dir, reopensFile)); err != nil {
			return "", nil
		}
		return "contracts", nil
	})
	os.Exit(m.Run())
}

// world is a release: a checkout whose commit is the baseline, the binary
// built from it, and an acceptance folder.
type world struct {
	checkout, commit, dir string
	bin                   Binary
	content               fs.FS
	// finish sets the state a started run ends in, by its "step" parameter;
	// completed when it has none.
	finish map[string]func(t *testing.T, dir string)
	clones int
	starts []string
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func gitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first")
}

func newWorld(t *testing.T) *world {
	t.Helper()
	checkout := t.TempDir()
	writeFiles(t, checkout, map[string]string{
		"workflows/accept-v1.0.yaml": "name: accept\nparams:\n  - name: step\n    default: done\nsteps:\n  - id: s\n    command: \"true\"\n",
		"skills/sample/SKILL.md":     "a skill\n",
		"schemas/sample.json":        "{}\n",
		"docs/notes.md":              "not embedded\n",
	})
	runGit(t, checkout, "init", "-q")
	runGit(t, checkout, "add", ".")
	runGit(t, checkout, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "release")
	commit := runGit(t, checkout, "rev-parse", "HEAD")
	binPath := filepath.Join(t.TempDir(), "dist", "v1.0.0", "prodcaptain")
	writeFiles(t, filepath.Dir(binPath), map[string]string{"prodcaptain": "release bytes"})
	bin, err := ReleaseBinary(binPath, "v1.0.0", commit, releaseRepo)
	if err != nil {
		t.Fatal(err)
	}
	return &world{checkout: checkout, commit: commit, dir: filepath.Join(t.TempDir(), "accept"), bin: bin,
		content: os.DirFS(checkout), finish: map[string]func(*testing.T, string){}}
}

// fullSpec covers every journey on three targets; the second target imports
// its profile.
func (w *world) fullSpec(t *testing.T) string {
	t.Helper()
	profileFile := filepath.Join(t.TempDir(), "beta.json")
	writeFiles(t, filepath.Dir(profileFile), map[string]string{"beta.json": `{"id": "beta-proj", "worktree": "/nowhere", "lifecycle": "active",
		"context": {"docs": [{"role": "user_journey", "path": "docs/journeys.md"}]}, "agent_runner_profile": "default",
		"github": {"repo": "own-a/beta-proj", "base_branch": "main"},
		"checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]}`})
	return w.spec(t, Spec{Targets: []Target{
		{Repo: "own-a/alpha-proj", Runs: []Run{
			{Journeys: []string{"J1", "J1b"}, Workflow: "accept"},
			{Journeys: []string{"J2", "J3"}, Workflow: "accept", Params: map[string]string{"step": "second"}},
			{Journeys: []string{"J3b", "J4"}, Workflow: "accept", Params: map[string]string{"step": "third"}},
		}},
		{Repo: "own-a/beta-proj", Profile: profileFile, Runs: []Run{
			{Journeys: []string{"J5", "J6", "J7", "J8"}, Workflow: "accept"},
		}},
		{Repo: "own-b/gamma-sandbox", IdentityTerms: []string{"gamma-word"}, Runs: []Run{
			{Journeys: []string{"J9", "J10"}, Workflow: "accept"},
			{Journeys: []string{"J11"}, Workflow: "accept", Params: map[string]string{"step": "last"}},
		}},
	}})
}

// spec writes s as a spec file and returns its path.
func (w *world) spec(t *testing.T, s Spec) string {
	t.Helper()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), SpecName)
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func (w *world) load(t *testing.T, file string) (*Spec, string) {
	t.Helper()
	s, sum, err := LoadSpec(file, releaseRepo)
	if err != nil {
		t.Fatal(err)
	}
	return s, sum
}

// runner starts runs in process: Start makes the run folder and ends the
// run as finish says, as a driver would.
func (w *world) runner(t *testing.T, file string) *Runner {
	t.Helper()
	s, sum := w.load(t, file)
	return &Runner{
		Dir: w.dir, Binary: w.bin, Spec: s, SpecSHA256: sum, Wait: true, Every: time.Millisecond,
		Clone: func(_ context.Context, repo, dir string) error {
			w.clones++
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			gitRepo(t, dir)
			writeFiles(t, dir, map[string]string{"README.md": repo + "\n"})
			return nil
		},
		Start: func(_ context.Context, home, dir, workflow string, params map[string]string) (string, error) {
			project := filepath.Base(dir)
			if p, err := profile.ForWorktree(home, dir); err == nil {
				project = p.ID
			}
			runDir, run, err := runs.Create(w.runSpec(home, project, dir, workflow, params, ""))
			if err != nil {
				return "", err
			}
			w.starts = append(w.starts, run.ID)
			finish := w.finish[params["step"]]
			if finish == nil {
				finish = complete
			}
			finish(t, runDir)
			return run.ID, nil
		},
	}
}

// runSpec is a run of this release in the worktree dir, under home, pinned
// at the release's Claude Code; within is the run it runs within, if any.
func (w *world) runSpec(home, project, dir, workflow string, params map[string]string, within string) runs.Spec {
	pins := profile.NewPins(profile.Defaults(), []byte(`{"id": "`+project+`"}`))
	pins.CLIs = map[string]profile.CLIPin{"claude": {Path: "/usr/local/bin/claude", Version: agentcli.PinnedClaudeVersion, Source: "path"}}
	return runs.Spec{Home: home, Content: w.content, Workflow: workflow, Params: params,
		Project: project, Worktree: dir, Version: w.bin.Version, Commit: w.bin.Commit, Pins: pins, Within: within}
}

// child makes a completed run within target i's run j, as a milestone run
// makes each child, and returns its folder.
func (w *world) child(t *testing.T, i, j int) string {
	t.Helper()
	parent := w.runDir(t, i, j)
	run, err := runs.ReadRun(parent)
	if err != nil {
		t.Fatal(err)
	}
	dir, _, err := runs.Create(w.runSpec(HomeOf(w.dir), run.Project, run.Worktree, "accept", map[string]string{"step": "child"}, run.ID))
	if err != nil {
		t.Fatal(err)
	}
	complete(t, dir)
	return dir
}

func setLifecycle(t *testing.T, dir string, change func(*model.Lifecycle)) {
	t.Helper()
	if err := stateio.UpdateLifecycle(dir, change); err != nil {
		t.Fatal(err)
	}
}

// complete ends a run as a driver that ran its steps does.
func complete(t *testing.T, dir string) {
	t.Helper()
	setLifecycle(t, dir, func(l *model.Lifecycle) { l.Status = model.StatusCompleted })
	writeFiles(t, dir, map[string]string{"events.jsonl": `{"seq":1,"type":"step_end"}` + "\n"})
}

// park leaves a run waiting for an answer.
func park(t *testing.T, dir string) {
	t.Helper()
	setLifecycle(t, dir, func(l *model.Lifecycle) {
		l.Status = model.StatusParked
		l.Park = &model.Park{Kind: model.ParkForm, Step: "ask", Reason: "a question waits", Next: "answer it"}
	})
}

// run runs acceptance to its end: every run completes.
func (w *world) run(t *testing.T, file string) *RunReport {
	t.Helper()
	rep, err := w.runner(t, file).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Done || len(rep.Pending) != 0 {
		t.Fatalf("acceptance run: got done %v with pending %+v, want every run done", rep.Done, rep.Pending)
	}
	return rep
}

func (w *world) verify(t *testing.T, file string) *Report {
	t.Helper()
	s, sum := w.load(t, file)
	v := &Verifier{Dir: w.dir, Binary: w.bin, Spec: s, SpecSHA256: sum, Checkout: w.checkout}
	rep, err := v.Verify()
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// runDir is the folder of target i's run j.
func (w *world) runDir(t *testing.T, i, j int) string {
	t.Helper()
	l, err := ReadLedger(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := runs.Find(HomeOf(w.dir), l.Targets[i].Runs[j])
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func failures(r *Report) map[string][]string {
	out := map[string][]string{}
	for _, g := range r.Groups() {
		if len(g.Outcome.Failures) > 0 {
			out[g.Name] = g.Outcome.Failures
		}
	}
	return out
}

func hasFailure(r *Report, group, want string) bool {
	for _, g := range r.Groups() {
		if g.Name == group && slices.ContainsFunc(g.Outcome.Failures, func(f string) bool { return strings.Contains(f, want) }) {
			return true
		}
	}
	return false
}

// TestSpecRefusesReleaseRepository (D14): ProdCaptain itself is not an
// acceptance project, so a spec that names the release repository, as a
// target or anywhere else, in any case, is refused; the same spec without it
// loads.
func TestSpecRefusesReleaseRepository(t *testing.T) {
	w := newWorld(t)
	other := Target{Repo: "own-b/other", Runs: []Run{{Journeys: []string{"J1"}, Workflow: "accept"}}}
	for name, s := range map[string]Spec{
		"as a target": {Targets: []Target{other, {Repo: "REL-OWNER/Release-Repo", Runs: []Run{{Journeys: []string{"J2"}, Workflow: "accept"}}}}},
		"in a parameter": {Targets: []Target{other, {Repo: "own-c/third", Runs: []Run{{Journeys: []string{"J2"}, Workflow: "accept",
			Params: map[string]string{"pr": "https://github.com/rel-owner/release-repo/pull/3"}}}}}},
	} {
		_, _, err := LoadSpec(w.spec(t, s), releaseRepo)
		var se *SpecError
		if !errors.As(err, &se) || !strings.Contains(err.Error(), "names the release repository "+releaseRepo) {
			t.Errorf("%s: got %v, want a refusal naming the release repository", name, err)
		}
	}
	ok := Spec{Targets: []Target{other, {Repo: "own-c/third", Runs: []Run{{Journeys: []string{"J2"}, Workflow: "accept"}}}}}
	if _, _, err := LoadSpec(w.spec(t, ok), releaseRepo); err != nil {
		t.Fatalf("a spec that names other repositories: %v", err)
	}
}

// LoadSpec refuses a spec acceptance could not run, naming each problem.
func TestSpecRefusesInvalidSpec(t *testing.T) {
	w := newWorld(t)
	run := Run{Journeys: []string{"J1"}, Workflow: "accept"}
	for name, c := range map[string]struct {
		text, want string
	}{
		"unknown field": {`{"targets": [], "extra": 1}`, `unknown field "extra"`},
		"one target":    {`{"targets": [{"repo": "a/b", "runs": [{"journeys": ["J1"], "workflow": "accept"}]}]}`, "at least two targets"},
	} {
		file := filepath.Join(t.TempDir(), SpecName)
		writeFiles(t, filepath.Dir(file), map[string]string{SpecName: c.text})
		if _, _, err := LoadSpec(file, releaseRepo); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error naming %q", name, err, c.want)
		}
	}
	bad := Spec{Targets: []Target{
		{Repo: "a/b", Runs: []Run{{Journeys: []string{"J99"}, Workflow: "accept", ExpectedState: "form", Artifacts: []string{"../out"}}}},
		{Repo: "A/B", Runs: []Run{run}},
		{Repo: "not-a-repo", Runs: nil},
	}}
	_, _, err := LoadSpec(w.spec(t, bad), releaseRepo)
	for _, want := range []string{`"J99" is not a journey`, `expected_state "form"`, `artifact "../out"`, "repo A/B is named twice", `repo "not-a-repo" is not owner/name`, "targets[2] has no runs"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want it to name %q", err, want)
		}
	}
}

// Acceptance runs each target's runs in order. A run that waits for the
// operator holds back its target's later runs, and is listed with the
// commands to act on it under the runs' ProdCaptain home; the other targets go on.
// Once the operator has acted, running acceptance again goes on from the
// ledger: it clones nothing again and starts no run twice.
func TestRunStartsRunsInOrderAndGoesOn(t *testing.T) {
	w := newWorld(t)
	file := w.fullSpec(t)
	w.finish["second"] = park
	rep, err := w.runner(t, file).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Done || len(rep.Pending) != 1 {
		t.Fatalf("got done %v with pending %+v, want one run waiting", rep.Done, rep.Pending)
	}
	p := rep.Pending[0]
	parked := w.runDir(t, 0, 1)
	if p.Repo != "own-a/alpha-proj" || p.Status != "form" || p.Expected != "completed" || p.Reason != "a question waits" || p.Next != "answer it" {
		t.Errorf("pending: got %+v, want alpha-proj's second run waiting for an answer", p)
	}
	wantAnswer := "PRODCAPTAIN_HOME=" + HomeOf(w.dir) + " " + w.bin.Path + " answer " + filepath.Base(parked) + " -- <answer>"
	if !slices.Contains(p.Commands, wantAnswer) {
		t.Errorf("pending commands: got %q, want %q among them", p.Commands, wantAnswer)
	}
	alpha := rep.Targets[0].Runs
	if alpha[1].Status != "form" || alpha[2].Status != notStarted || alpha[2].RunID != "" {
		t.Errorf("alpha-proj's runs: got %+v, want the third held back behind the second", alpha)
	}
	for _, tr := range rep.Targets[1:] {
		for _, rs := range tr.Runs {
			if rs.Status != "completed" {
				t.Errorf("%s: got %+v, want the other targets done", tr.Repo, rs)
			}
		}
	}
	if p, err := profile.ForWorktree(HomeOf(w.dir), rep.Targets[1].Clone); err != nil || p.ID != "beta-proj" {
		t.Errorf("beta-proj's profile: got %v, %v; want it imported for its fresh clone", p, err)
	}

	// Its next action and its commands name the one form of resume that the
	// command line, which asks in a terminal, takes: --attach at an interactive
	// step, wherever the run asked before; --fix-handoff at an invalid handoff;
	// and, at either once its contracts changed, a plain resume, which opens
	// their gate again.
	id := filepath.Base(parked)
	resume := strings.TrimSuffix(strings.Replace(wantAnswer, " answer ", " resume ", 1), " -- <answer>")
	terminal := &model.Park{Kind: model.ParkTerminal, Step: "ask", Reason: "step ask is interactive", Next: "prodcaptain resume " + id + " --attach"}
	invalid := &model.Park{Kind: model.ParkBlocked, Step: "handoff", Reason: "the handoff is invalid",
		Next: "ask its agent to fix it: `prodcaptain resume " + id + " --fix-handoff`",
		Data: map[string]any{"invalid_handoff": map[string]any{"agent": "implement", "path": "handoff.json", "errors": "no summary"}}}
	asks := engineexec.BoxPark(id, &ask.Record{Step: "ask", Pause: &ask.Pause{Questions: []ask.Question{{Question: "Which users?"}}}})
	for _, c := range []struct {
		name    string
		park    *model.Park
		in      string
		reopens bool
		flag    string
	}{
		{"terminal", terminal, runs.InTerminal, false, " --attach"},
		{"terminal, asked in the box", terminal, runs.InBox, false, " --attach"},
		{"terminal, contracts changed", terminal, runs.InTerminal, true, ""},
		{"question in the box, contracts changed", &asks, runs.InBox, true, ""},
		{"invalid handoff", invalid, runs.InTerminal, false, " --fix-handoff"},
		{"invalid handoff, contracts changed", invalid, runs.InTerminal, true, ""},
	} {
		setLifecycle(t, parked, func(l *model.Lifecycle) { l.Park = c.park })
		writeJSON(t, filepath.Join(parked, runs.AskingFile), map[string]string{"in": c.in})
		if err := os.RemoveAll(filepath.Join(parked, reopensFile)); err != nil {
			t.Fatal(err)
		}
		if c.reopens {
			writeFiles(t, parked, map[string]string{reopensFile: ""})
		}
		// What the command line refuses, before it starts anything.
		if c.park != invalid {
			if !c.reopens {
				if _, err := runs.Resume(parked, runs.LaunchOptions{Asking: runs.InTerminal}); !errors.Is(err, runs.ErrAttach) {
					t.Errorf("%s: a plain resume: %v; want ErrAttach", c.name, err)
				}
			}
			if _, err := runs.Attach(parked, nil); err == nil || errors.Is(err, runs.ErrInvalidChange) != c.reopens {
				t.Errorf("%s: resume --attach: %v; want it refused for the contracts only when they changed", c.name, err)
			}
		} else if c.reopens {
			if _, err := runs.ResumeWith(parked, runs.Changes{FixHandoff: true}, runs.LaunchOptions{Asking: runs.InTerminal}); !errors.Is(err, runs.ErrInvalidChange) {
				t.Errorf("%s: resume --fix-handoff: %v; want it refused", c.name, err)
			}
		}
		rep, err := w.runner(t, file).Run(context.Background())
		if err != nil || len(rep.Pending) != 1 {
			t.Fatalf("%s: acceptance run: %+v, %v; want one run waiting", c.name, rep, err)
		}
		p := rep.Pending[0]
		// The form of each resume the commands and the next action name.
		if !slices.Contains(p.Commands, resume+c.flag) {
			t.Errorf("%s: commands %q; want %q", c.name, p.Commands, resume+c.flag)
		}
		_, after, named := strings.Cut(p.Next, resume)
		if !named || !strings.HasPrefix(after, c.flag) || c.flag == "" && strings.Contains(after, "--") {
			t.Errorf("%s: next %q; want %q", c.name, p.Next, resume+c.flag)
		}
		for _, flag := range []string{" --attach", " --fix-handoff"} {
			if flag != c.flag && slices.Contains(p.Commands, resume+flag) {
				t.Errorf("%s: commands %q; want none with%s", c.name, p.Commands, flag)
			}
		}
		if c.park == terminal && c.flag != "" && slices.Contains(p.Commands, resume) {
			t.Errorf("%s: commands %q; want no plain resume", c.name, p.Commands)
		}
	}
	if err := os.Remove(filepath.Join(parked, reopensFile)); err != nil {
		t.Fatal(err)
	}

	complete(t, parked) // the operator answers, and the run ends
	rep = w.run(t, file)
	if w.clones != 3 || len(w.starts) != 6 {
		t.Errorf("got %d clones and %d starts, want each target cloned once and each run started once", w.clones, len(w.starts))
	}
	if rep.Targets[0].Runs[2].Status != "completed" {
		t.Errorf("alpha-proj's third run: got %+v, want it started and done", rep.Targets[0].Runs[2])
	}
}

// Acceptance refuses to go on in a home another binary or another spec
// started, and to start a spec that leaves a journey without a run.
func TestRunRefusesOtherBinarySpecOrUncoveredJourney(t *testing.T) {
	w := newWorld(t)
	file := w.fullSpec(t)
	w.run(t, file)

	r := w.runner(t, file)
	r.Binary.SHA256 = strings.Repeat("0", 64)
	if _, err := r.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "ran with another binary") {
		t.Errorf("another binary: got %v, want a refusal", err)
	}
	r = w.runner(t, file)
	r.SpecSHA256 = strings.Repeat("1", 64)
	if _, err := r.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "the spec changed") {
		t.Errorf("another spec: got %v, want a refusal", err)
	}

	w2 := newWorld(t)
	s, _ := w2.load(t, w2.fullSpec(t))
	s.Targets[2].Runs = s.Targets[2].Runs[:1] // nothing covers J11
	r = w2.runner(t, w2.spec(t, *s))
	var se *SpecError
	if _, err := r.Run(context.Background()); !errors.As(err, &se) || !strings.Contains(err.Error(), "no run covers J11") {
		t.Errorf("uncovered spec: got %v, want a refusal naming J11", err)
	}
	if w2.clones != 0 {
		t.Errorf("uncovered spec: got %d clones, want none", w2.clones)
	}
}

// Verify passes on runs of this release that cover every journey, and its
// report names the binary's sha256, the baseline and the CLI versions; the
// report is written beside the binary.
func TestVerifyPasses(t *testing.T) {
	w := newWorld(t)
	file := w.fullSpec(t)
	w.run(t, file)
	rep := w.verify(t, file)
	if !rep.OK {
		t.Fatalf("verify failed: %v", failures(rep))
	}
	if rep.BinarySHA256 != w.bin.SHA256 || rep.Baseline != w.commit || rep.CLIs["claude"] != agentcli.PinnedClaudeVersion {
		t.Errorf("report: got binary %s, baseline %s, CLIs %v", rep.BinarySHA256, rep.Baseline, rep.CLIs)
	}
	for _, j := range Journeys {
		if len(rep.Journeys[j]) == 0 {
			t.Errorf("journey %s has no run in the report", j)
		}
	}
	path, err := Publish(rep, w.bin.Path)
	if err != nil {
		t.Fatal(err)
	}
	var written struct {
		BinarySHA256 string `json:"binary_sha256"`
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(w.bin.Path), ReportName))
	if err != nil || json.Unmarshal(data, &written) != nil || written.BinarySHA256 != w.bin.SHA256 || filepath.Dir(path) != filepath.Dir(w.bin.Path) {
		t.Fatalf("the report beside the binary: got %s (%v), want one naming %s", data, err, w.bin.SHA256)
	}

	rep.OK = false // a later verify that fails removes it
	if _, err := Publish(rep, w.bin.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after a failed verify: the report is still there (%v)", err)
	}
}

// A clone is never inside the runs' ProdCaptain home, so the check sandbox
// accepts each target's fresh clone as a worktree, as a run's checks need.
func TestRunClonesOutsideTheHome(t *testing.T) {
	w := newWorld(t)
	rep := w.run(t, w.fullSpec(t))
	getenv := func(k string) string {
		if k == "HOME" {
			return t.TempDir()
		}
		return ""
	}
	for _, tr := range rep.Targets {
		if _, err := sandbox.ForCheck(rep.Home, "p", tr.Clone, false, false, getenv); err != nil {
			t.Errorf("%s: the check sandbox refuses its clone %s: %v", tr.Repo, tr.Clone, err)
		}
	}
}

// Child runs, as a milestone run makes, are checked with their parent, and
// clean ones pass: the report lists them under their target.
func TestVerifyChecksChildRuns(t *testing.T) {
	w := newWorld(t)
	file := w.fullSpec(t)
	w.run(t, file)
	child := filepath.Base(w.child(t, 0, 2))
	rep := w.verify(t, file)
	if !rep.OK || !slices.Contains(rep.Targets[0].Runs, child) {
		t.Fatalf("a clean child run: got ok %v, failures %v, alpha-proj's runs %v; want a pass listing %s", rep.OK, failures(rep), rep.Targets[0].Runs, child)
	}
}

// TestVerifyFailsOnUncoveredJourney: verify fails when a journey has no run
// that verifies, either because the spec assigns it none or because its only
// run did not end as expected.
func TestVerifyFailsOnUncoveredJourney(t *testing.T) {
	w := newWorld(t)
	file := w.fullSpec(t)
	w.run(t, file)

	// The spec assigns J11's run to J10 alone: no run covers J11.
	s, _ := w.load(t, file)
	s.Targets[2].Runs[1].Journeys = []string{"J10"}
	uncovered := w.spec(t, *s)
	_, sum := w.load(t, uncovered)
	l, err := ReadLedger(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	l.SpecSHA256 = sum // the runs are the same; only the journeys they cover changed
	if err := l.write(w.dir); err != nil {
		t.Fatal(err)
	}
	rep := w.verify(t, uncovered)
	if rep.OK || !hasFailure(rep, "coverage", "journey J11 has no verified run") || len(failures(rep)) != 1 {
		t.Fatalf("spec without J11: got %v, want only coverage to fail, naming J11", failures(rep))
	}

	// J11's only run failed.
	l.SpecSHA256 = w.runner(t, file).SpecSHA256
	if err := l.write(w.dir); err != nil {
		t.Fatal(err)
	}
	setLifecycle(t, w.runDir(t, 2, 1), func(l *model.Lifecycle) { l.Status = model.StatusFailed })
	rep = w.verify(t, file)
	if rep.OK || !hasFailure(rep, "coverage", "journey J11 has no verified run") || !hasFailure(rep, "binding", "is failed, and the spec expects completed") {
		t.Fatalf("J11's run failed: got %v, want binding and coverage to fail", failures(rep))
	}
}

// Each kind of bad evidence fails its own group of checks.
func TestVerifyFindsEachFault(t *testing.T) {
	for name, c := range map[string]struct {
		fault       func(t *testing.T, w *world)
		group, want string
	}{
		"another release made a run": {func(t *testing.T, w *world) {
			dir := w.runDir(t, 0, 0)
			r, err := runs.ReadRun(dir)
			if err != nil {
				t.Fatal(err)
			}
			r.Version = "v0.9.0"
			writeJSON(t, filepath.Join(dir, runs.RunFile), r)
		}, "binding", "not by this release"},
		"a run outside its fresh clone": {func(t *testing.T, w *world) {
			dir := w.runDir(t, 1, 0)
			r, err := runs.ReadRun(dir)
			if err != nil {
				t.Fatal(err)
			}
			r.Worktree = w.checkout
			writeJSON(t, filepath.Join(dir, runs.RunFile), r)
		}, "binding", "not in the target's fresh clone"},
		"a snapshot file changed": {func(t *testing.T, w *world) {
			writeFiles(t, w.runDir(t, 0, 0), map[string]string{"snapshot/skills/sample/SKILL.md": "edited\n"})
		}, "pins", "its snapshot differs from its manifest: skills/sample/SKILL.md changed"},
		"two CLI versions": {func(t *testing.T, w *world) {
			dir := w.runDir(t, 2, 0)
			p, err := profile.ReadPins(dir)
			if err != nil {
				t.Fatal(err)
			}
			p.CLIs["claude"] = profile.CLIPin{Path: "/x/claude", Version: "2.1.401", Source: "prodcaptain"}
			writeJSON(t, filepath.Join(dir, profile.PinsFile), p)
		}, "pins", "more than one claude version"},
		"a snapshot that is not the baseline's": {func(t *testing.T, w *world) {
			dir := w.runDir(t, 0, 0)
			writeFiles(t, dir, map[string]string{"snapshot/skills/sample/SKILL.md": "other\n"})
			m, err := runs.ReadManifest(dir)
			if err != nil {
				t.Fatal(err)
			}
			sum, err := fileSHA256(filepath.Join(dir, "snapshot", "skills", "sample", "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			m.Files["skills/sample/SKILL.md"] = sum
			writeJSON(t, filepath.Join(dir, "snapshot", runs.ManifestFile), m)
		}, "skills_diff", "changed skills/sample/SKILL.md"},
		"a missing artifact": {func(t *testing.T, w *world) {
			if err := os.Remove(filepath.Join(w.runDir(t, 0, 2), "events.jsonl")); err != nil {
				t.Fatal(err)
			}
		}, "artifacts", "required artifact events.jsonl is missing"},
		"a link in a run folder": {func(t *testing.T, w *world) {
			if err := os.Symlink("/etc/hosts", filepath.Join(w.runDir(t, 1, 0), "hosts")); err != nil {
				t.Fatal(err)
			}
		}, "artifacts", "artifact hosts is a link"},
		"another target's name in a run": {func(t *testing.T, w *world) {
			writeFiles(t, w.runDir(t, 0, 0), map[string]string{"steps/s/output.json": `{"note": "see own-a/beta-proj"}` + "\n"})
		}, "isolation", `leak: own-a/beta-proj's "own-a/beta-proj" is in own-a/alpha-proj's run`},
		"a CLI version the release doesn't pin": {func(t *testing.T, w *world) {
			for _, ij := range [][2]int{{0, 0}, {0, 1}, {0, 2}, {1, 0}, {2, 0}, {2, 1}} {
				dir := w.runDir(t, ij[0], ij[1])
				p, err := profile.ReadPins(dir)
				if err != nil {
					t.Fatal(err)
				}
				p.CLIs["claude"] = profile.CLIPin{Path: "/opt/claude", Version: "0.0.1-other", Source: "path"}
				writeJSON(t, filepath.Join(dir, profile.PinsFile), p)
			}
		}, "pins", "ran claude 0.0.1-other, not the version this release pins, " + agentcli.PinnedClaudeVersion},
		"a child run another release made": {func(t *testing.T, w *world) {
			dir := w.child(t, 0, 2)
			r, err := runs.ReadRun(dir)
			if err != nil {
				t.Fatal(err)
			}
			r.Version = "v0.9.0"
			writeJSON(t, filepath.Join(dir, runs.RunFile), r)
		}, "binding", ", within run "},
		"another target's name in a child run": {func(t *testing.T, w *world) {
			writeFiles(t, w.child(t, 0, 2), map[string]string{"steps/s/prompt.md": "deliver for own-b/gamma-sandbox\n"})
		}, "isolation", `"own-b/gamma-sandbox" is in own-a/alpha-proj's run`},
		"a child run's snapshot changed": {func(t *testing.T, w *world) {
			writeFiles(t, w.child(t, 1, 0), map[string]string{"snapshot/schemas/sample.json": "[]\n"})
		}, "pins", "its snapshot differs from its manifest: schemas/sample.json changed"},
		"another target's identity term in a run": {func(t *testing.T, w *world) {
			writeFiles(t, w.runDir(t, 1, 0), map[string]string{"driver.log": "line\nGamma-Word here\n"})
		}, "isolation", `"gamma-word" is in own-a/beta-proj's run`},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			file := w.fullSpec(t)
			w.run(t, file)
			c.fault(t, w)
			rep := w.verify(t, file)
			if rep.OK || !hasFailure(rep, c.group, c.want) {
				t.Fatalf("got failures %v, want %s to fail with %q", failures(rep), c.group, c.want)
			}
		})
	}
}

// Verify refuses when there is nothing to check: acceptance has not run in
// the home, or the checkout lacks the release commit. Running acceptance,
// and verifying in a checkout that holds the commit, as the refusals say,
// clears them.
func TestVerifyRefusesWithoutEvidence(t *testing.T) {
	w := newWorld(t)
	file := w.fullSpec(t)
	s, sum := w.load(t, file)
	v := &Verifier{Dir: w.dir, Binary: w.bin, Spec: s, SpecSHA256: sum, Checkout: w.checkout}
	if _, err := v.Verify(); err == nil || !strings.Contains(err.Error(), "acceptance has not run in") {
		t.Errorf("no ledger: got %v, want a refusal", err)
	}
	w.run(t, file)
	other := t.TempDir()
	gitRepo(t, other)
	v.Checkout = other
	if _, err := v.Verify(); err == nil || !strings.Contains(err.Error(), "does not hold the release commit") {
		t.Errorf("checkout without the commit: got %v, want a refusal", err)
	}
	v.Checkout = w.checkout
	if rep, err := v.Verify(); err != nil || !rep.OK {
		t.Fatalf("after running acceptance, in the release checkout: got %v, %v", err, rep)
	}
}

// A source build is refused: acceptance is evidence for released bytes.
func TestReleaseBinaryRefusesSourceBuild(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "prodcaptain")
	writeFiles(t, filepath.Dir(bin), map[string]string{"prodcaptain": "x"})
	for _, c := range [][3]string{{"", "abc", releaseRepo}, {"v1.0.0", "", releaseRepo}, {"v1.0.0", "abc", ""}} {
		if _, err := ReleaseBinary(bin, c[0], c[1], c[2]); !errors.Is(err, ErrNotRelease) {
			t.Errorf("version %q, commit %q, repo %q: got %v, want ErrNotRelease", c[0], c[1], c[2], err)
		}
	}
}

// The acceptance folder is temporary: never the operator's ProdCaptain home, a
// folder in it or one holding it, never in a checkout such as the release
// worktree (D14), and always absolute. A folder elsewhere, as --home names it
// after the refusal, is accepted.
func TestCheckDir(t *testing.T) {
	own := "/Users/op/.prodcaptain"
	release := t.TempDir()
	runGit(t, release, "init", "-q")
	for dir, ok := range map[string]bool{
		"/tmp/prodcaptain-acceptance-abc":    true,
		"/Users/op/.prodcaptain-other":       true,
		own:                                  false,
		own + "/accept":                      false,
		"/Users/op":                          false,
		"relative/dir":                       false,
		filepath.Join(release, "accept"):     false,
		filepath.Join(release, "dist", "a"):  false,
		filepath.Join(t.TempDir(), "accept"): true,
	} {
		if err := CheckDir(dir, own, []string{release}); (err == nil) != ok {
			t.Errorf("%s: got %v, want accepted %v", dir, err, ok)
		}
	}
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A run at the contracts gate is listed with the approve command bound to
// the manifest sha256 the gate shows, under the runs' ProdCaptain home.
func TestPendingApproveNamesGateSHA256(t *testing.T) {
	r := &Runner{Dir: "/tmp/accept dir", Binary: Binary{Path: "/rel/dist/v1.0.0/prodcaptain"}}
	info := runs.Info{Run: runs.Run{ID: "20261226-1-abc"}, Status: "approval", Actions: []string{runs.ActionApprove, runs.ActionStop},
		Park: &model.Park{Kind: model.ParkApproval, Reason: "contracts wait", Data: map[string]any{"manifest_sha256": "ab12"}}}
	p := r.pending(Target{Repo: "o/n"}, Run{Workflow: "accept"}, info)
	want := []string{
		"PRODCAPTAIN_HOME='/tmp/accept dir/home' /rel/dist/v1.0.0/prodcaptain approve 20261226-1-abc --sha256 ab12",
		"PRODCAPTAIN_HOME='/tmp/accept dir/home' /rel/dist/v1.0.0/prodcaptain stop 20261226-1-abc",
	}
	if !slices.Equal(p.Commands, want) || p.Reason != "contracts wait" || p.Expected != "completed" {
		t.Fatalf("got %+v, want commands %q", p, want)
	}
	// A run blocked on a setup run's uncommitted files: its next action is to
	// follow in the target's clone, under that home, with that binary (#242).
	info = runs.Info{Run: runs.Run{ID: "20261226-2-abc"}, Status: "blocked", Park: &model.Park{Kind: model.ParkBlocked,
		Next: "save the files with Save the contracts on run r1's screen (`prodcaptain run save-contracts run=r1`); then resume with prodcaptain resume r2, or see /x/prodcaptain now"}}
	p = r.pending(Target{Repo: "o/n"}, Run{Workflow: "accept"}, info)
	const pre = "PRODCAPTAIN_HOME='/tmp/accept dir/home' /rel/dist/v1.0.0/prodcaptain "
	if next := "save the files with Save the contracts on run r1's screen (`" + pre + "run save-contracts run=r1`); then resume with " + pre + "resume r2, or see /x/prodcaptain now"; p.Next != next || p.Dir != "/tmp/accept dir/clones/o/n" {
		t.Errorf("got the next action %q in %s; want %q in the clone", p.Next, p.Dir, next)
	}
}

// A target's profile may be in ProdCaptain's format, with a version, as in
// the earlier format (fullSpec): it is imported for the fresh clone. One that
// can't be imported is refused with its next action before anything is
// cloned, and correcting the file, or the spec, as it says clears the refusal
// (#242).
func TestRunImportsAProdCaptainProfile(t *testing.T) {
	w := newWorld(t)
	file := w.fullSpec(t)
	s, _ := w.load(t, file)
	beta := s.Targets[1].Profile
	const good = `{"version": 1, "id": "beta-proj", "worktree": "/nowhere", "lifecycle": "active", "context": {"docs": []},
		"github": {"repo": "own-a/beta-proj", "base_branch": "main"},
		"checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]}`
	refused := func(file, want, next string) {
		t.Helper()
		_, err := w.runner(t, file).Run(context.Background())
		var pe *ProfileError
		if !errors.As(err, &pe) || !strings.Contains(err.Error(), want) || !strings.Contains(pe.Next, next) || w.clones != 0 {
			t.Fatalf("got %v (%d clones); want a *ProfileError naming %q, with the next action %q, before any clone", err, w.clones, want, next)
		}
	}
	write := func(text string) {
		t.Helper()
		writeFiles(t, filepath.Dir(beta), map[string]string{filepath.Base(beta): text})
	}
	write(strings.Replace(good, `"version": 1`, `"version": 9`, 1))
	refused(file, "$.version", "correct "+beta)
	write("not JSON")
	refused(file, "not one JSON object", "correct "+beta)

	// The spec's fault: the next action also lets the operator correct it,
	// and the corrected spec isn't refused as another one.
	write(good)
	s.Targets[1].Network = []string{"deps"}
	refused(w.spec(t, *s), `no check "deps"`, "or the target's profile and network in the spec")
	s.Targets[1].Network = nil
	s.Targets[2].Profile = beta
	refused(w.spec(t, *s), "is also the ID of the profile of own-a/beta-proj", "or the target's profile and network in the spec")

	// A profile gone once the earlier target ran is refused the same way.
	r := w.runner(t, file)
	clone := r.Clone
	r.Clone = func(ctx context.Context, repo, dir string) error {
		_ = os.Remove(beta)
		return clone(ctx, repo, dir)
	}
	var pe *ProfileError
	if _, err := r.Run(context.Background()); !errors.As(err, &pe) || !errors.Is(err, fs.ErrNotExist) || !strings.Contains(pe.Next, "correct "+beta) {
		t.Fatalf("a profile gone since the check: %v; want a *ProfileError with the file to correct", err)
	}
	write(good)

	rep := w.run(t, file)
	if p, err := profile.ForWorktree(HomeOf(w.dir), rep.Targets[1].Clone); err != nil || p.ID != "beta-proj" || !rep.Done {
		t.Errorf("beta-proj's profile: got %v, %v, done %v; want it imported for its fresh clone, and every run done", p, err, rep.Done)
	}
}

// The release procedure's sample spec passes the spec check, covers every journey, and
// gives each workflow the parameters it requires, and no other.
func TestGuideSampleSpec(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "maintainers", "releasing.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(guide), "\n## Release acceptance\n")
	_, sample, _ := strings.Cut(section, "\n```json\n")
	sample, _, found := strings.Cut(sample, "\n```\n")
	if !found {
		t.Fatal("docs/maintainers/releasing.md's Release acceptance section has no sample spec")
	}
	file := filepath.Join(t.TempDir(), SpecName)
	writeFiles(t, filepath.Dir(file), map[string]string{SpecName: sample})
	s, _, err := LoadSpec(file, releaseRepo)
	if err != nil {
		t.Fatal(err)
	}
	if missing := s.Uncovered(); len(missing) > 0 {
		t.Errorf("the sample covers no %v", missing)
	}
	for _, target := range s.Targets {
		for _, r := range target.Runs {
			data, err := fs.ReadFile(prodcaptain.Content, "workflows/"+r.Workflow+"-v1.0.yaml")
			if err != nil {
				t.Errorf("%s: %v", target.Repo, err)
				continue
			}
			var wf struct {
				Params []struct {
					Name     string `yaml:"name"`
					Required *bool  `yaml:"required"`
				} `yaml:"params"`
			}
			if err := yaml.Unmarshal(data, &wf); err != nil {
				t.Fatal(err)
			}
			known := map[string]bool{}
			for _, p := range wf.Params {
				known[p.Name] = true
				if (p.Required == nil || *p.Required) && r.Params[p.Name] == "" {
					t.Errorf("%s: the sample's %s run lacks the parameter %s", target.Repo, r.Workflow, p.Name)
				}
			}
			if got := r.Params["nothing_built_yet"]; r.Workflow == "project-inception" && got != inception.Confirmed {
				t.Errorf("%s: the sample confirms nothing_built_yet with %q; want %q", target.Repo, got, inception.Confirmed)
			}
			for name := range r.Params {
				if !known[name] {
					t.Errorf("%s: %s takes no parameter %s", target.Repo, r.Workflow, name)
				}
			}
		}
	}
}
