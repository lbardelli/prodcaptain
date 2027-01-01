// Package factory_test runs the shipped workflows end to end, through the
// prodcaptain command and its detached driver, with real git and stub agent CLIs.
package factory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/app"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/claim"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/review"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/sandbox/sandboxtest"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// cliEnv makes the test binary act as prodcaptain. The driver that prodcaptain
// starts is the same binary and inherits it, so it acts as prodcaptain too.
const cliEnv = "PRODCAPTAIN_TEST_CLI"

func TestMain(m *testing.M) {
	if os.Getenv(cliEnv) != "" {
		if os.Getenv(multiAccountEnv) != "" {
			pin := agentcli.Pins["claude"]
			pin.MultiAccount = true
			agentcli.Pins["claude"] = pin
		}
		// An edit run's preflight probes the check sandbox. Where the seatbelt
		// can't nest, as inside a check's own sandbox, it is taken to hold, so
		// these runs still go end to end; elsewhere the real self-test runs.
		if sandbox.Probe(context.Background(), sandbox.Exec) != nil {
			doctor.UseSandboxSelfTest(func(context.Context) ([]sandbox.Boundary, error) {
				return []sandbox.Boundary{{Name: "network", Held: true}}, nil
			})
		}
		// The checks too: a test that runs them names a stand-in that runs
		// each one unconfined (fakeSandbox).
		if fake := os.Getenv(fakeSandboxEnv); fake != "" {
			checks.UseSandboxExec(fake)
		}
		// The run's check service binds its socket where a check's own
		// sandbox allows it, and no pinned Codex runs its socket probe.
		checks.UseSocketRoot(sandboxtest.SocketRoot())
		checks.UseCodexProbe(func(context.Context, string, string) error { return nil })
		os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// project is a git checkout with one commit and its profile in a ProdCaptain
// home, and a stub claude, all in temporary folders of the test's own.
type project struct {
	worktree, stub string // stub is the folder with claude and what it records
	env            []string
}

// research is a stub agent's work: it writes a document and a done handoff.
const research = `mkdir -p docs/research
echo '# Topic' > docs/research/topic.md
` + done

const done = `echo '{"status":"done","reason":null,"summary":"Wrote the research.","addressed_ids":[],"db_changes":[],"operator_actions":["read it"],"assumptions":[],"follow_ups":[],` + evidence + `}' > "$handoff"
`

// evidence is a done handoff's delivery evidence.
const evidence = `"guide_disposition":{"status":"not_needed","detail":"research only"},"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":null`

// newProject makes a project whose claude does work, a shell script run in
// the worktree with $handoff set to the path the prompt names and $stub to
// the stub's folder. Each launch appends its arguments to $stub/launches, and
// to $stub/gh_token whether it got a GH_TOKEN: yes or no.
func newProject(t *testing.T, work string) project {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir()) // as git names the worktree
	if err != nil {
		t.Fatal(err)
	}
	p := project{worktree: filepath.Join(root, "worktree"), stub: filepath.Join(root, "stub")}
	home := filepath.Join(root, "home")
	profile := `{"version": 1, "id": "demo", "worktree": "` + p.worktree + `", "lifecycle": "inception", "context": {"docs": []},
  "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600}]}`
	script := `#!/bin/sh
case "$1" in
--version) echo '2.1.332 (stub)'; exit ;;
auth) echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit ;;
esac
stub='` + p.stub + `'
printf '%s\n' "$@" >> "$stub/launches"
if [ -n "${GH_TOKEN+set}" ]; then echo yes; else echo no; fi >> "$stub/gh_token"
handoff=$(printf '%s\n' "$@" | sed -n 's/^Output: write .\(.*\). as one JSON document.*/\1/p')
` + work + `echo '{"type":"result","subtype":"success","result":"done"}'
`
	write(t, filepath.Join(home, "projects", "demo.json"), profile, 0o600)
	doctortest.CurrentReleases(t, home) // run start asks no vendor
	write(t, filepath.Join(p.stub, "claude"), script, 0o755)
	write(t, filepath.Join(p.worktree, "notes.md"), "notes\n", 0o644)
	p.env = append(selection.CleanEnv(os.Environ(), false),
		cliEnv+"=1", "HOME="+root, "PRODCAPTAIN_HOME="+home, "PRODCAPTAIN_CLAUDE="+filepath.Join(p.stub, "claude"),
		"GH_TOKEN=secret", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	p.git(t, "init", "-q")
	p.git(t, "add", "-A")
	p.git(t, "commit", "-q", "-m", "first")
	return p
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func (p project) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = p.worktree, p.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// prodcaptain runs one command in the worktree, in a process of its own.
func (p project) prodcaptain(t *testing.T, args ...string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Dir, cmd.Env = p.worktree, p.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("prodcaptain %v: %v\n%s%s", args, err, out, stderr.String())
	}
	return string(out)
}

// result is what a run command answers.
type result struct {
	runs.Info
	Summary       *review.Summary `json:"summary"`
	ClaimReleased bool            `json:"claim_released"`
	// CriteriaCommands is what status shows of the criteria a delivery found
	// to need a command the implementer can't execute (#68).
	CriteriaCommands *criteria.Commands `json:"criteria_commands"`
}

func (p project) result(t *testing.T, args ...string) result {
	t.Helper()
	out := p.prodcaptain(t, append(args, "--json")...)
	var doc struct{ Result result }
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("prodcaptain %v: %v\n%s", args, err, out)
	}
	return doc.Result
}

// run starts run-skill on research-codebase. A test that fails while the run
// goes on stops it.
func (p project) run(t *testing.T, args ...string) result {
	t.Helper()
	r := p.result(t, append([]string{"run", "run-skill", "skill=research-codebase"}, args...)...)
	t.Cleanup(func() { p.prodcaptain(t, "stop", r.ID) })
	return r
}

// waitWorking waits until the stub of the run r makes $stub/working.
func (p project) waitWorking(t *testing.T, r result) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(p.stub, "working")); err == nil {
			return
		}
		if time.Now().After(deadline) {
			want(t, p.result(t, "status", r.ID), runs.Running, "", "", "")
			t.Fatal("the agent did not start in 30 s")
		}
	}
}

// want checks a run's status and step, and that its reason and next action,
// or its park's, hold the texts given.
func want(t *testing.T, r result, status, step, reason, next string) {
	t.Helper()
	gotReason, gotNext := r.Reason, r.Next
	if r.Park != nil {
		gotReason, gotNext = r.Park.Reason, r.Park.Next
	}
	if r.Status != status || (step != "" && r.Step != step) || !strings.Contains(gotReason, reason) || !strings.Contains(gotNext, next) {
		log, _ := os.ReadFile(filepath.Join(r.Dir, runs.DriverLog))
		t.Fatalf("run is %s at %q, reason %q, next %q; want %s at %q, reason with %q, next with %q\ndriver.log:\n%s",
			r.Status, r.Step, gotReason, gotNext, status, step, reason, next, log)
	}
}

// claimedBy is the run that holds the worktree's claim, or "".
func (p project) claimedBy(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(claim.Dir(filepath.Join(p.worktree, ".git")), "owner.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	var owner claim.Owner
	if err == nil {
		err = json.Unmarshal(data, &owner)
	}
	if err != nil {
		t.Fatal(err)
	}
	return owner.RunID
}

// recorded is what the stub claude wrote to name; "" when it never ran.
func (p project) recorded(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.stub, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

const blocked = string(model.ParkBlocked)

// With ProdCaptain's copy of the pinned Claude Code installed and another
// version on PATH, a run launches the copy, with updates disabled, and
// records it in pins.json (ADR-015). The PATH install never runs.
func TestRunLaunchesProdCaptainsCopy(t *testing.T) {
	t.Parallel()
	p := newProject(t, `echo "$DISABLE_UPDATES" > "$stub/disable_updates"
`+research)
	var home, path string
	env := p.env[:0:0]
	for _, kv := range p.env {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "PRODCAPTAIN_CLAUDE":
			continue
		case "PRODCAPTAIN_HOME":
			home = v
		case "PATH":
			path = v
			continue
		}
		env = append(env, kv)
	}
	script, err := os.ReadFile(filepath.Join(p.stub, "claude"))
	if err != nil {
		t.Fatal(err)
	}
	copyDir := agentcli.VersionDir(home, "claude", agentcli.PinnedClaudeVersion)
	write(t, filepath.Join(copyDir, "claude"), string(script), 0o755)
	write(t, filepath.Join(copyDir, agentcli.InstallFile), "{}\n", 0o644)
	other := filepath.Join(filepath.Dir(p.stub), "path-bin")
	write(t, filepath.Join(other, "claude"), "#!/bin/sh\necho \"$@\" >> '"+p.stub+"/path_launches'\necho '2.1.300 (Claude Code)'\n", 0o755)
	p.env = append(env, "PATH="+other+string(filepath.ListSeparator)+path)

	r := p.run(t, "args=how it works", "inputs=notes.md", "--wait")
	want(t, r, runs.Completed, "", "", "")
	if p.recorded(t, "launches") == "" {
		t.Error("ProdCaptain's copy was not launched")
	}
	if got := p.recorded(t, "path_launches"); got != "" {
		t.Errorf("the claude on PATH ran: %q", got)
	}
	if got := p.recorded(t, "disable_updates"); got != "1\n" {
		t.Errorf("the agent's DISABLE_UPDATES = %q, want 1", got)
	}
	pins, err := profile.ReadPins(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	wantPin := profile.CLIPin{Path: filepath.Join(copyDir, "claude"), Version: agentcli.PinnedClaudeVersion, Source: agentcli.SourceProdCaptain}
	if got := pins.CLIs["claude"]; got != wantPin {
		t.Errorf("pins.json clis.claude = %+v, want %+v", got, wantPin)
	}
}

// J10, edit class: one skill runs on an agent with the project's context,
// under the worktree's claim, and its edits stay uncommitted.
func TestRunSkillEdit(t *testing.T) {
	t.Parallel()

	t.Run("completes with its edits uncommitted", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, research)
		head := p.git(t, "rev-parse", "HEAD")
		r := p.run(t, "args=how it works", "inputs=notes.md", "--wait")
		want(t, r, runs.Completed, "", "", "")

		if got := p.git(t, "status", "--porcelain", "--untracked-files=all"); got != "?? docs/research/topic.md\n" {
			t.Errorf("git status = %q, want only the skill's document, uncommitted", got)
		}
		if got := p.git(t, "rev-parse", "HEAD"); got != head {
			t.Errorf("HEAD moved from %s to %s", head, got)
		}
		launch := p.recorded(t, "launches")
		for _, w := range []string{
			"--permission-mode\nacceptEdits\n", "Role: implementer\nPermission class: edit\nSkill: research-codebase (pinned, ",
			"Arguments: how it works\n", `"id": "demo"`, "- `notes.md` sha256:",
		} {
			if !strings.Contains(launch, w) {
				t.Errorf("the agent's command line lacks %q:\n%s", w, launch)
			}
		}
		if got := p.recorded(t, "gh_token"); got != "no\n" {
			t.Errorf("the agent got GH_TOKEN: %q, want no", got)
		}
		if owner := p.claimedBy(t); owner != "" {
			t.Errorf("the completed run left the worktree claimed by %s", owner)
		}

		// J10.3: the run's summary shows the skill's output.
		s := p.result(t, "status", r.ID).Summary
		if s == nil || s.Outcome != "done" || s.Handoff == nil || s.Handoff.Summary != "Wrote the research." {
			t.Errorf("status --json summary = %+v, want the skill's output", s)
		}
		if text := p.prodcaptain(t, "status", r.ID); !strings.Contains(text, "output: Wrote the research.\n") || !strings.Contains(text, "for you to do: read it\n") {
			t.Errorf("status = %q, want the skill's output", text)
		}
	})

	t.Run("claims the worktree, then needs it clean", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, research)
		stray := filepath.Join(p.worktree, "stray.txt")
		write(t, stray, "x\n", 0o644)
		first := p.run(t, "--wait")
		want(t, first, blocked, "edit/preflight", "stray.txt (untracked)", "`prodcaptain recover "+first.ID+"`")
		if owner := p.claimedBy(t); owner != first.ID {
			t.Errorf("the worktree is claimed by %q, want %s: the clean check runs under the claim", owner, first.ID)
		}
		second := p.run(t, "--wait")
		want(t, second, blocked, "edit/claim", first.ID, "prodcaptain abandon "+first.ID)
		if launch := p.recorded(t, "launches"); launch != "" {
			t.Fatalf("a blocked run started the agent:\n%s", launch)
		}

		if err := os.Remove(stray); err != nil {
			t.Fatal(err)
		}
		want(t, p.result(t, "resume", first.ID, "--wait"), runs.Completed, "", "", "")
	})

	// J5.10 (#319): from the preflight that refused a dirty worktree,
	// Recover the worktree saves every staged, unstaged and untracked change
	// in the run's folder, leaves the ignored file, cleans the checkout and
	// resumes the run, which keeps its ID and completes. The save restores
	// the changes.
	t.Run("recovers a worktree that isn't clean, and resumes", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, research)
		write(t, filepath.Join(p.worktree, ".gitignore"), "*.log\n", 0o644)
		write(t, filepath.Join(p.worktree, "a.txt"), "one\n", 0o644)
		p.git(t, "add", "-A")
		p.git(t, "commit", "-q", "-m", "second")
		write(t, filepath.Join(p.worktree, "a.txt"), "staged\n", 0o644)
		p.git(t, "add", "a.txt")
		write(t, filepath.Join(p.worktree, "notes.md"), "edited\n", 0o644)
		write(t, filepath.Join(p.worktree, "new", "stray.txt"), "stray\n", 0o644)
		write(t, filepath.Join(p.worktree, "build.log"), "kept\n", 0o644)

		first := p.run(t, "--wait")
		want(t, first, blocked, "edit/preflight", p.worktree+" has 3 changed or untracked paths: a.txt (staged), notes.md (unstaged), new/stray.txt (untracked)",
			"`prodcaptain recover "+first.ID+"`")
		if !slices.Contains(first.Actions, runs.ActionRecover) {
			t.Fatalf("actions %v; want recover", first.Actions)
		}
		out := p.prodcaptain(t, "recover", first.ID, "--wait", "--json")
		var doc struct {
			Result struct {
				runs.Info
				Saved []runs.Saved `json:"saved"`
			}
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("recover: %v\n%s", err, out)
		}
		rec := doc.Result
		if rec.ID != first.ID {
			t.Fatalf("recover resumed run %q; want %s, with its ID", rec.ID, first.ID)
		}
		want(t, p.result(t, "status", first.ID), runs.Completed, "", "", "")
		if len(rec.Saved) != 1 || rec.Saved[0].Dir != filepath.Join(first.Dir, runs.RecoveredDir, "1") ||
			!slices.Equal(rec.Saved[0].Staged, []string{"a.txt"}) || !slices.Equal(rec.Saved[0].Untracked, []string{"new/stray.txt"}) || !slices.Equal(rec.Saved[0].Unstaged, []string{"notes.md"}) {
			t.Fatalf("saved %+v; want one save in the run's folder, naming each change", rec.Saved)
		}
		if data, err := os.ReadFile(filepath.Join(p.worktree, "build.log")); err != nil || string(data) != "kept\n" {
			t.Errorf("the ignored file: %q, %v; want it kept", data, err)
		}
		// The run's own output aside, the checkout holds none of the changes
		// until they are restored.
		ours := func() string {
			t.Helper()
			var lines []string
			for _, l := range strings.SplitAfter(p.git(t, "status", "--porcelain", "--untracked-files=all"), "\n") {
				if path := strings.TrimSpace(l[min(3, len(l)):]); slices.Contains([]string{"a.txt", "notes.md", "new/stray.txt", "build.log"}, path) {
					lines = append(lines, l)
				}
			}
			return strings.Join(lines, "")
		}
		if status := ours(); status != "" {
			t.Fatalf("status %q; want the recovered checkout clean of the changes", status)
		}
		for _, c := range rec.Saved[0].Restore {
			cmd := exec.Command("/bin/sh", "-c", c)
			cmd.Env = p.env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", c, err, out)
			}
		}
		if status := ours(); status != "M  a.txt\n M notes.md\n?? new/stray.txt\n" {
			t.Errorf("restored status %q; want a.txt staged, notes.md unstaged and new/stray.txt untracked", status)
		}
	})

	// The command that started the run has ended, as when its terminal is
	// closed; commands in other processes stop the run and resume it.
	t.Run("outlives its command, stops and resumes", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, `if [ ! -e "$stub/resumed" ]; then
  echo partial > partial.md
  touch "$stub/working"
  sleep 600
fi
`+research)
		r := p.run(t)
		p.waitWorking(t, r)
		want(t, p.result(t, "status", r.ID), runs.Running, "edit/implement", "", "")
		want(t, p.result(t, "stop", r.ID), runs.Stopped, "edit/implement", "", "")

		write(t, filepath.Join(p.stub, "resumed"), "", 0o644)
		want(t, p.result(t, "resume", r.ID, "--wait"), runs.Completed, "", "", "")
		if got := p.git(t, "status", "--porcelain", "--untracked-files=all"); got != "?? docs/research/topic.md\n?? partial.md\n" {
			t.Errorf("git status = %q, want the edits of both sessions", got)
		}
		if launch := p.recorded(t, "launches"); strings.Count(launch, "--session-id\n") != 2 || strings.Contains(launch, "--resume\n") {
			t.Errorf("want two launches, each a new session:\n%s", launch)
		}
	})

	// A session that ends after it wrote its handoff, but before its step
	// did, leaves that handoff in the worktree. The next session's step must
	// not pass on it: with no handoff of its own, it goes back to its agent
	// once, then the run is blocked there (#175). The operator's own
	// handoff, written after, passes on a plain resume, which starts no
	// agent.
	for _, tc := range []struct{ name, end, status string }{
		{"stopped", "sleep 600", runs.Stopped},
		{"failed", "exit 1", runs.Failed},
	} {
		t.Run("a resume needs a new handoff after a "+tc.name+" session", func(t *testing.T) {
			t.Parallel()
			p := newProject(t, `if [ ! -e "$stub/working" ]; then
`+research+`touch "$stub/working"
`+tc.end+`
fi
`)
			r := p.run(t)
			p.waitWorking(t, r)
			if tc.status == runs.Stopped {
				p.prodcaptain(t, "stop", r.ID)
			}
			want(t, p.result(t, "status", r.ID, "--follow"), tc.status, "edit/implement", "", "")

			blocked := p.result(t, "resume", r.ID, "--wait")
			want(t, blocked, string(model.ParkBlocked), "edit/handoff", "the handoff of step edit/implement is invalid: the agent wrote no handoff", "prodcaptain resume "+r.ID+" --fix-handoff")
			if !slices.Contains(blocked.Actions, runs.ActionFixHandoff) {
				t.Errorf("actions = %v, want %s", blocked.Actions, runs.ActionFixHandoff)
			}
			if launches := strings.Split(p.recorded(t, "launches"), "--session-id\n"); len(launches) != 4 || strings.Contains(launches[2], "Handoff to write again") ||
				!strings.Contains(launches[3], "Handoff to write again:\nYour handoff from this step's earlier session was invalid:\nthe agent wrote no handoff") {
				t.Errorf("want three launches, the third told its handoff was missing:\n%s", p.recorded(t, "launches"))
			}
			if owner := p.claimedBy(t); owner != r.ID {
				t.Errorf("the worktree is claimed by %q, want %s until the run ends", owner, r.ID)
			}

			if main := p.nextStep(t, r.ID).Main; main == nil || main.ID != runs.ActionFixHandoff {
				t.Errorf("the next step's main action = %+v, want %s", main, runs.ActionFixHandoff)
			}
			write(t, filepath.Join(p.worktree, handoff.Rel(r.ID)),
				`{"status":"done","reason":null,"summary":"Written by hand.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],`+evidence+`}`, 0o600)
			// Fixed by hand: Resume checks it again.
			if main := p.nextStep(t, r.ID).Main; main == nil || main.ID != runs.ActionResume {
				t.Errorf("the next step's main action once the handoff is valid = %+v, want %s", main, runs.ActionResume)
			}
			want(t, p.result(t, "resume", r.ID, "--wait"), runs.Completed, "", "", "")
			if s := p.result(t, "status", r.ID).Summary; s == nil || s.Handoff == nil || s.Handoff.Summary != "Written by hand." {
				t.Errorf("summary = %+v, want the operator's handoff", s)
			}
			if n := strings.Count(p.recorded(t, "launches"), "--session-id\n"); n != 3 {
				t.Errorf("%d agent launches, want 3: resuming validation starts none", n)
			}
			// The launch check that cleans the environment runs on a resume
			// and a send-back too.
			if got := p.recorded(t, "gh_token"); got != "no\nno\nno\n" {
				t.Errorf("the sessions got GH_TOKEN: %q, want no for each", got)
			}
			if _, err := os.Stat(filepath.Join(r.Dir, handoff.RetryFile)); !os.IsNotExist(err) {
				t.Errorf("the valid handoff left the record of the invalid one: %v", err)
			}
		})
	}

	for _, tc := range []struct {
		name, work, status, step, reason, next string
	}{
		{"fails when the agent commits", research + "git add -A && git commit -q -m moved\n",
			runs.Failed, "edit/guard-after", "HEAD moved from", "prodcaptain abandon "},
		{"is blocked without a handoff", "echo x > x.md\n",
			blocked, "edit/handoff", "wrote no handoff", "--fix-handoff"},
		{"parks on a blocked handoff", `echo '{"status":"blocked","reason":"no brief","summary":"Stopped.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],"guide_disposition":null,"production_evidence":[],"release_checks_due":[],"unfixed_problems":[],"criteria_not_confirmed":[],"review":null}' > "$handoff"` + "\n",
			blocked, "edit/handoff", "the agent is blocked: no brief", "resolve the blocker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, tc.work)
			r := p.run(t, "--wait")
			want(t, r, tc.status, tc.step, tc.reason, tc.next)
			if text := p.prodcaptain(t, "status", r.ID); !strings.Contains(text, "next: ") || !strings.Contains(text, tc.next) {
				t.Errorf("status = %q, want the next action", text)
			}
			if owner := p.claimedBy(t); owner != r.ID {
				t.Errorf("the worktree is claimed by %q, want %s until the run ends", owner, r.ID)
			}
			// --fix-handoff only at an invalid handoff: a blocked one is the
			// agent's answer, which a plain resume reads again.
			if tc.status == blocked && !strings.Contains(tc.reason, "wrote no handoff") {
				if out, err := p.prodcaptainErr(t, "resume", r.ID, "--fix-handoff", "--json"); err == nil || !strings.Contains(out, "is not blocked at an invalid handoff; resume it without --fix-handoff") {
					t.Errorf("resume --fix-handoff at a blocked handoff = %v\n%s; want it refused", err, out)
				}
			}
			if a := p.result(t, "abandon", r.ID); !a.ClaimReleased || p.claimedBy(t) != "" {
				t.Errorf("abandon left the worktree claimed (released %v)", a.ClaimReleased)
			}
		})
	}
}

// prodcaptainErr runs one command in the worktree, as prodcaptain does, and gives
// its output and how it ended, for a command that may fail.
func (p project) prodcaptainErr(t *testing.T, args ...string) (string, error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Dir, cmd.Env = p.worktree, p.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// nextStep is the next-step bar of run id, as the run's screen shows it, and
// the actions the run allows, each as its command.
func (p project) nextStep(t *testing.T, id string) graphNext {
	t.Helper()
	out := p.prodcaptain(t, "status", id, "--graph", "--json")
	var doc struct {
		Result struct {
			NextStep graphNext `json:"next_step"`
			Allowed  []struct {
				ID   string   `json:"id"`
				Argv []string `json:"argv"`
			} `json:"allowed"`
		}
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("status --graph: %v\n%s", err, out)
	}
	n := doc.Result.NextStep
	for _, a := range doc.Result.Allowed {
		n.Allowed = append(n.Allowed, strings.Join(a.Argv, " "))
	}
	return n
}

// graphNext is a run's next-step bar, with its allowed actions' commands.
type graphNext struct {
	Headline string `json:"headline"`
	Line     string `json:"line"`
	Main     *struct {
		ID       string            `json:"id"`
		Label    string            `json:"label"`
		Workflow string            `json:"workflow"`
		Values   map[string]string `json:"values"`
		Worktree string            `json:"worktree"`
	} `json:"main"`
	Allowed []string `json:"-"`
}

// #175: an invalid handoff goes back to the agent step that wrote it once,
// in a new session told what was wrong, which keeps the step's other files.
// A second invalid handoff parks the run as blocked at that step, whose main
// action, Ask the agent to fix its handoff, sends it back again: never the
// whole run's Re-run.
func TestRunSkillSendsAnInvalidHandoffBack(t *testing.T) {
	t.Parallel()
	// assumptions as strings: the third failure of #67.
	const invalid = `echo '{"status":"done","reason":null,"summary":"Wrote it.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":["the CLI is the entry point"],"follow_ups":[],` + evidence + `}' > "$handoff"
`
	// The first launch writes the document and an invalid handoff; a later
	// one only a valid handoff, when $stub/fixes says so.
	work := `n=$(cat "$stub/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$stub/n"
if [ $n = 1 ]; then mkdir -p docs/research; echo '# Topic' > docs/research/topic.md; fi
if [ -e "$stub/fixes" ]; then
` + done + `else
` + invalid + `fi
`
	t.Run("the agent fixes it the first time", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, `n=$(cat "$stub/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$stub/n"
if [ $n = 1 ]; then mkdir -p docs/research; echo '# Topic' > docs/research/topic.md
`+invalid+`else
`+done+`fi
`)
		r := p.run(t, "--wait")
		want(t, r, runs.Completed, "", "", "")
		launches := strings.Split(p.recorded(t, "launches"), "--session-id\n")
		if len(launches) != 3 {
			t.Fatalf("want two launches:\n%s", p.recorded(t, "launches"))
		}
		note := launches[2]
		for _, part := range []string{"Handoff to write again:", "$.assumptions[0]", "the CLI is the entry point", "The worktree keeps that session's other"} {
			if !strings.Contains(note, part) {
				t.Errorf("the second launch's prompt lacks %q:\n%s", part, note)
			}
		}
		if got, err := os.ReadFile(filepath.Join(p.worktree, "docs", "research", "topic.md")); err != nil || string(got) != "# Topic\n" {
			t.Errorf("the first session's document = %q (%v), want it kept", got, err)
		}
		if _, err := os.Stat(filepath.Join(r.Dir, handoff.RetryFile)); !os.IsNotExist(err) {
			t.Errorf("the valid handoff left the record of the invalid one: %v", err)
		}
	})

	t.Run("still invalid, then sent back by the operator", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, work)
		r := p.run(t, "--wait")
		want(t, r, blocked, "edit/handoff", "$.assumptions[0]: must be object", "prodcaptain resume "+r.ID+" --fix-handoff")
		if n := strings.Count(p.recorded(t, "launches"), "--session-id\n"); n != 2 {
			t.Fatalf("%d agent launches, want 2: the handoff goes back on its own once", n)
		}
		next := p.nextStep(t, r.ID)
		if next.Main == nil || next.Main.ID != runs.ActionFixHandoff || next.Main.Label != "Ask the agent to fix its handoff" ||
			!strings.Contains(next.Headline, "blocked at implement: its handoff is invalid") {
			t.Errorf("next step = %+v, want Ask the agent to fix its handoff, at the agent step", next)
		}
		if !slices.Contains(next.Allowed, "resume "+r.ID+" --fix-handoff") {
			t.Errorf("allowed = %q, want resume --fix-handoff", next.Allowed)
		}
		if text := p.prodcaptain(t, "status", r.ID); !strings.Contains(text, "--fix-handoff") || strings.Contains(text, "rerun") {
			t.Errorf("status = %q, want the --fix-handoff next action and no rerun", text)
		}

		// --fix-handoff names the step the run goes back to: --from can't
		// name another. The refusal changes nothing, and its next action,
		// resuming without --from, clears it.
		if out, err := p.prodcaptainErr(t, "resume", r.ID, "--fix-handoff", "--from", "edit/implement", "--json"); err == nil || !strings.Contains(out, "resume --fix-handoff takes no --from") {
			t.Errorf("resume --fix-handoff --from = %v\n%s; want it refused", err, out)
		}
		write(t, filepath.Join(p.stub, "fixes"), "", 0o644)
		want(t, p.result(t, "resume", r.ID, "--fix-handoff", "--wait"), runs.Completed, "", "", "")
		if n := strings.Count(p.recorded(t, "launches"), "--session-id\n"); n != 3 {
			t.Errorf("%d agent launches, want 3", n)
		}
	})
}

// Every class but edit and read-only is refused, an empty one too, before
// the run claims the worktree or starts an agent.
func TestRunSkillRefusesOtherClasses(t *testing.T) {
	t.Parallel()
	for _, class := range []string{"write", ""} {
		t.Run("class="+class, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, research)
			r := p.run(t, "class="+class, "--wait")
			want(t, r, runs.Failed, "other-class/not-read-only/refuse-class", `class "`+class+`" is not a permission class`, "start a new run with class=edit, class=read-only or class=interactive")
			if launch := p.recorded(t, "launches"); launch != "" || p.claimedBy(t) != "" {
				t.Errorf("the refused run claimed the worktree (%q) or started the agent:\n%s", p.claimedBy(t), launch)
			}

			p.prodcaptain(t, "abandon", r.ID)
			want(t, p.run(t, "class=edit", "--wait"), runs.Completed, "", "", "")
		})
	}
}

// J10.2, ADR-009: the interactive class runs a skill whose capabilities
// include interactive as the implementer, under the claim and between the
// git-move guards, as the edit class does. The driver parks the run at that
// step, with resume --attach as its next action, before any agent starts. A
// skill that is not interactive is refused before any agent starts.
func TestRunSkillInteractive(t *testing.T) {
	t.Parallel()

	t.Run("parks at its step for resume --attach", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, research)
		r := p.result(t, "run", "run-skill", "skill=project-intake", "class=interactive", "--wait")
		t.Cleanup(func() { p.prodcaptain(t, "stop", r.ID) })
		want(t, r, string(model.ParkTerminal), "interactive/implement", "step interactive/implement is interactive", "prodcaptain resume "+r.ID+" --attach")
		if launch := p.recorded(t, "launches"); launch != "" {
			t.Errorf("the driver started the agent:\n%s", launch)
		}
		if owner := p.claimedBy(t); owner != r.ID {
			t.Errorf("the worktree is claimed by %q, want the run %s", owner, r.ID)
		}
	})

	t.Run("refuses a skill that is not interactive", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, research)
		r := p.result(t, "run", "run-skill", "skill=project-shape", "class=interactive", "--wait")
		t.Cleanup(func() { p.prodcaptain(t, "stop", r.ID) })
		want(t, r, runs.Failed, "interactive/prompt", "skill project-shape is not interactive", "start a new run with class=edit or class=read-only")
		if launch := p.recorded(t, "launches"); launch != "" {
			t.Errorf("the refused run started the agent:\n%s", launch)
		}
	})
}

// readOnlyStub is a claude that answers a read-only call from $stub/answer:
// with the session's tools, and the answer as its structured output. Its
// work runs first, in the worktree.
func readOnlyStub(work string) string {
	return `if printf '%s\n' "$@" | grep -qx -- --json-schema; then
` + work + `echo '{"type":"system","subtype":"init","session_id":"ro","tools":["Read","Grep","Glob","StructuredOutput"]}'
echo '{"type":"result","subtype":"success","result":"done","structured_output":'"$(cat "$stub/answer")"'}'
exit
fi
`
}

// J10, read-only class: the skill runs as the drafter, which may read the
// worktree but not write it, with no claim; ProdCaptain saves its answer.
func TestRunSkillReadOnly(t *testing.T) {
	t.Parallel()
	answer := `{"status":"done","reason":null,"summary":"Read the code.","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[],` + evidence + `}`

	t.Run("saves the answer and changes nothing", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, readOnlyStub(""))
		write(t, filepath.Join(p.stub, "answer"), answer, 0o600)
		head := p.git(t, "rev-parse", "HEAD")
		r := p.run(t, "class=read-only", "args=how it works", "inputs=notes.md", "--wait")
		want(t, r, runs.Completed, "", "", "")

		launch := p.recorded(t, "launches")
		for _, w := range []string{"--json-schema\n", "--tools\nRead,Grep,Glob\n", "--no-session-persistence\n",
			"Role: drafter\nPermission class: read-only\n", "Write no file."} {
			if !strings.Contains(launch, w) {
				t.Errorf("the drafter's command line lacks %q:\n%s", w, launch)
			}
		}
		if strings.Contains(launch, "acceptEdits") {
			t.Errorf("the drafter may edit:\n%s", launch)
		}
		if got := p.git(t, "status", "--porcelain", "--untracked-files=all"); got != "" || p.git(t, "rev-parse", "HEAD") != head {
			t.Errorf("git status = %q, HEAD %s; want the worktree unchanged at %s", got, p.git(t, "rev-parse", "HEAD"), head)
		}
		if p.claimedBy(t) != "" {
			t.Error("the read-only run left a claim")
		}
		s := p.result(t, "status", r.ID).Summary
		if s == nil || s.Outcome != "done" || s.Handoff == nil || s.Handoff.Summary != "Read the code." {
			t.Errorf("summary = %+v, want the drafter's answer", s)
		}
	})

	// An empty schema is a handoff, for the drafter and the run alike: the
	// answer is validated as one, and the summary shows it (J10.2, J10.3).
	t.Run("takes an empty schema as a handoff", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, readOnlyStub(""))
		write(t, filepath.Join(p.stub, "answer"), answer, 0o600)
		r := p.run(t, "class=read-only", "schema=", "--wait")
		want(t, r, runs.Completed, "", "", "")
		s := p.result(t, "status", r.ID).Summary
		if s == nil || s.Outcome != "done" || s.Handoff == nil || s.Handoff.Summary != "Read the code." {
			t.Errorf("summary = %+v, want the drafter's handoff", s)
		}
	})

	// J10.3: an answer per another schema is the skill's output too.
	t.Run("shows an answer that is not a handoff", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, readOnlyStub(""))
		findings := `{"reviewed":null,"findings":[],"assumptions":[],"follow_ups":[],"reported_problems":[]}`
		write(t, filepath.Join(p.stub, "answer"), findings, 0o600)
		r := p.run(t, "class=read-only", "schema=findings", "answer=findings.json", "--wait")
		want(t, r, runs.Completed, "", "", "")
		s := p.result(t, "status", r.ID).Summary
		if s == nil || s.Handoff != nil || s.Answer == nil || s.Answer.Path != "answers/findings.json" || string(s.Answer.Document) != findings {
			t.Fatalf("summary = %+v, want the drafter's findings as its answer", s)
		}
		if text := p.prodcaptain(t, "status", r.ID); !strings.Contains(text, "output: answers/findings.json in the run folder: "+findings+"\n") {
			t.Errorf("status = %q, want the drafter's answer", text)
		}
	})

	t.Run("fails a drafter that writes", func(t *testing.T) {
		t.Parallel()
		p := newProject(t, readOnlyStub("echo x > notes.md\n"))
		write(t, filepath.Join(p.stub, "answer"), answer, 0o600)
		r := p.run(t, "class=read-only", "--wait")
		want(t, r, runs.Failed, "read-only/draft", "permission_violation", "")
	})

	// A read-only run doesn't claim: it runs beside an edit run, whose edits
	// while the drafter reads are not the drafter's writes.
	t.Run("runs while the worktree is claimed", func(t *testing.T) {
		t.Parallel()
		// The drafter waits, at most 30s, for the edit agent to write while
		// it reads; the edit agent writes once the drafter reads.
		p := newProject(t, readOnlyStub(`touch "$stub/reading"
i=0; while [ ! -e "$stub/wrote" ] && [ $i -lt 300 ]; do sleep 0.1; i=$((i+1)); done
`)+`if [ ! -e "$stub/working" ]; then
  touch "$stub/working"
  i=0; while [ ! -e "$stub/reading" ] && [ $i -lt 300 ]; do sleep 0.1; i=$((i+1)); done
  echo edited > edited.md
  touch "$stub/wrote"
  sleep 600
fi
`)
		write(t, filepath.Join(p.stub, "answer"), answer, 0o600)
		edit := p.run(t)
		p.waitWorking(t, edit)
		want(t, p.run(t, "class=read-only", "--wait"), runs.Completed, "", "", "")
		if got := p.git(t, "status", "--porcelain", "--untracked-files=all"); !strings.Contains(got, "?? edited.md") {
			t.Errorf("git status = %q, want the edit run's edited.md, written while the drafter read", got)
		}
		if owner := p.claimedBy(t); owner != edit.ID {
			t.Errorf("the worktree is claimed by %q, want %s", owner, edit.ID)
		}
	})
}
