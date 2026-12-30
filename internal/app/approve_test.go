package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain"
	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/form"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
)

// humanFlow parks at the contracts gate, then at a question, and writes the
// answer it was given. The question is a step of another scope with the
// gate's own ID: a step ID is unique only in its scope.
const humanFlow = `name: human
params:
  - name: out
steps:
  - id: gate
    builtin: gate.contracts
    with:
      manifest: docs/plans/f.contracts.json
  - id: turn
    steps:
      - id: gate
        builtin: form.ask
        capture: asked
        with:
          n: "1"
          question: Who uses it?
          options: '["operators", "reviewers"]'
  - id: write
    command: "echo {{asked.action}} {{asked.text}} >> {{out}}"
`

// attachFlow parks at an interactive step after the contracts gate.
const attachFlow = `name: human-attach
steps:
  - id: gate
    builtin: gate.contracts
    with:
      manifest: docs/plans/f.contracts.json
  - id: talk
    agent: implementer
    mode: interactive
    session: new
    prompt: talk
`

// prodcaptain approve and answer continue a run parked at the contracts gate
// and at a question (architecture, Human input): approve only at the sha256 the gate
// shows, answer only with a valid answer, each refused with its kind and
// next action otherwise; a second approve is a no-op.
//
// Not parallel: the run's driver runs in this process (--foreground), and its
// built-ins read ProdCaptain's home from the process's own environment.
func TestApproveAndAnswer(t *testing.T) {
	home := t.TempDir()
	repo, _ := gittest.Clone(t)
	writeFiles(t, repo, map[string]string{"docs/architecture.md": "v1\n"})
	gittest.Git(t, repo, "add", "docs")
	gittest.Git(t, repo, "commit", "-q", "-m", "contracts")
	base := strings.TrimSpace(gittest.Git(t, repo, "rev-parse", "HEAD"))
	writeFiles(t, repo, map[string]string{"docs/architecture.md": "v2\n", "docs/plans/f.brief.md": "brief\n"})
	blob := strings.TrimSpace(gittest.Git(t, repo, "hash-object", "docs/architecture.md"))
	manifest, _ := json.Marshal(contract.Manifest{FeatureSlug: "f", BaseGitSHA: base, CreatedAt: "2026-12-21T00:00:00Z",
		Brief: contract.ManifestBrief{Path: "docs/plans/f.brief.md", SHA256: contract.SHA256([]byte("brief\n"))},
		Docs:  []contract.ManifestDoc{{Role: "architecture", Path: "docs/architecture.md", SHA256: contract.SHA256([]byte("v2\n")), GitSHA: blob, Changed: true}}})
	writeFiles(t, repo, map[string]string{"docs/plans/f.contracts.json": string(manifest)})
	sum := contract.SHA256(manifest)

	out := filepath.Join(t.TempDir(), "out")
	writeFiles(t, home, map[string]string{"earlier.json": `{"id": "sample", "worktree": "` + repo + `", "lifecycle": "active",
		"context": {"docs": [{"role": "architecture", "path": "docs/architecture.md"}], "plans_dir": "docs/plans/"}, "agent_runner_profile": "default", "github": {"repo": "o/r", "base_branch": "main"}}`})
	vars := map[string]string{"PRODCAPTAIN_HOME": filepath.Join(home, "prodcaptain")}
	t.Setenv("PRODCAPTAIN_HOME", vars["PRODCAPTAIN_HOME"])
	doctortest.CurrentReleases(t, vars["PRODCAPTAIN_HOME"])
	content := fstest.MapFS{"workflows/human-v1.0.yaml": {Data: []byte(humanFlow)}, "workflows/human-attach-v1.0.yaml": {Data: []byte(attachFlow)}}
	for _, name := range []string{"approval", "contract-manifest"} {
		data, err := fs.ReadFile(prodcaptain.Content, "schemas/"+name+".json")
		if err != nil {
			t.Fatal(err)
		}
		content["schemas/"+name+".json"] = &fstest.MapFile{Data: data}
	}
	type doc struct {
		RunID  string          `json:"run_id"`
		Result json.RawMessage `json:"result"`
		Error  *Error          `json:"error"`
	}
	call := func(args ...string) doc {
		t.Helper()
		var stdout, stderr bytes.Buffer
		// --json before any --, as the extension gives it.
		run(append([]string{args[0], "--json"}, args[1:]...), &stdout, &stderr, env{
			goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: repo, content: content,
		})
		var d doc
		if err := json.Unmarshal(stdout.Bytes(), &d); err != nil {
			t.Fatalf("%v: stdout is not one JSON document (%v): %q\nstderr: %s", args, err, stdout.String(), stderr.String())
		}
		return d
	}
	status := func(d doc) (string, []string) {
		t.Helper()
		var r struct {
			Status  string   `json:"status"`
			Actions []string `json:"actions"`
			Run     *struct {
				Status  string   `json:"status"`
				Actions []string `json:"actions"`
			} `json:"run"`
		}
		_ = json.Unmarshal(d.Result, &r)
		if r.Run != nil {
			return r.Run.Status, r.Run.Actions
		}
		return r.Status, r.Actions
	}
	wantError := func(what string, d doc, kind string) {
		t.Helper()
		if d.Error == nil || d.Error.Kind != kind {
			t.Errorf("%s: error %+v, want kind %s", what, d.Error, kind)
		}
	}

	if d := call("profile", "import", filepath.Join(home, "earlier.json")); d.Error != nil {
		t.Fatalf("profile import: %+v", d.Error)
	}
	d := call("run", "human", "out="+out, "--foreground")
	id := d.RunID
	if s, actions := status(d); d.Error != nil || s != "approval" || !slices.Equal(actions, []string{"approve", "resume", "stop", "abandon"}) {
		t.Fatalf("run: %+v (%s, %v); want it parked at the contracts gate\n%s", d.Error, s, actions, d.Result)
	}
	wantError("answer at the gate", call("answer", id, "--", `{"action": "skip"}`), KindNotWaiting)
	wantError("approve of another sha256", call("approve", id, "--sha256", strings.Repeat("b", 64)), KindApprovalStale)
	wantError("approve with no sha256", call("approve", id), KindInvalidInput)
	wantError("approve of no run", call("approve", "nope", "--sha256", sum), KindRunNotFound)

	d = call("approve", id, "--sha256", sum, "--foreground")
	if s, _ := status(d); d.Error != nil || s != "form" {
		t.Fatalf("approve: %+v, %s; want the run past the gate, at the question", d.Error, s)
	}
	var approved struct {
		Approval contract.Approval `json:"approval"`
		Record   string            `json:"record"`
	}
	if err := json.Unmarshal(d.Result, &approved); err != nil || approved.Approval.SHA256 != sum || approved.Approval.GitSHA != base {
		t.Errorf("approve recorded %+v (%v); want the manifest at %s and HEAD %s", approved, err, sum, base)
	}
	if _, err := os.Stat(approved.Record); err != nil {
		t.Errorf("the project's approval record: %v", err)
	}
	d = call("approve", id, "--sha256", sum)
	if d.Error != nil || !strings.Contains(string(d.Result), `"already":true`) {
		t.Errorf("a second approve: %+v, %s; want a no-op", d.Error, d.Result)
	}

	// The gate the run waits on now, from a command's result.
	gateSum := func(what string, d doc) string {
		t.Helper()
		var r struct {
			Park *struct {
				Data contract.GatePark `json:"data"`
			} `json:"park"`
			Run *struct {
				Park *struct {
					Data contract.GatePark `json:"data"`
				} `json:"park"`
			} `json:"run"`
		}
		_ = json.Unmarshal(d.Result, &r)
		if r.Run != nil {
			r.Park = r.Run.Park
		}
		if s, _ := status(d); d.Error != nil || s != "approval" || r.Park == nil || r.Park.Data.ManifestSHA256 == "" {
			t.Fatalf("%s: %+v, %s; want the run back at the contracts gate\n%s", what, d.Error, s, d.Result)
		}
		return r.Park.Data.ManifestSHA256
	}
	// HEAD alone moving reopens nothing: the steps after the gate commit.
	writeFiles(t, repo, map[string]string{"other.txt": "x\n"})
	gittest.Git(t, repo, "add", "other.txt")
	gittest.Git(t, repo, "commit", "-q", "-m", "other")
	d = call("resume", id, "--foreground")
	if s, _ := status(d); d.Error != nil || s != "form" {
		t.Fatalf("resume after a commit: %+v, %s; want the run still at the question", d.Error, s)
	}
	// An edit made after approval reopens the gate on resume (J8.9), with
	// the edited document's sha256, and not past it from --from.
	writeFiles(t, repo, map[string]string{"docs/architecture.md": "v3\n"})
	d = call("resume", id, "--from", "turn/gate")
	if wantError("resume --from after an edit", d, KindInvalidInput); d.Error != nil && !strings.Contains(d.Error.Message, "contracts gate") {
		t.Errorf("resume --from after an edit: %s; want it to name the contracts gate", d.Error.Message)
	}
	sum2 := gateSum("resume after an edit", call("resume", id, "--foreground"))
	if sum2 == sum {
		t.Fatalf("the reopened gate shows the approved sha256 %s", sum)
	}
	d = call("approve", id, "--sha256", sum2, "--foreground")
	if s, _ := status(d); d.Error != nil || s != "form" {
		t.Fatalf("approve of the edit: %+v, %s; want the run at the question", d.Error, s)
	}

	wantError("an invalid answer", call("answer", id, "--", `{"action": "reject"}`), KindInvalidInput)
	wantError("an answer with no text", call("answer", id, "--", `{"action": "answer"}`), KindInvalidInput)
	// An answer resumes the run too: an edit since sends it back to the gate,
	// and it comes back to the question with the answer recorded.
	writeFiles(t, repo, map[string]string{"docs/plans/f.brief.md": "brief v2\n"})
	sum3 := gateSum("answer after an edit", call("answer", id, "--foreground", "--", `{"action": "answer", "text": "operators"}`))
	if sum3 == sum2 {
		t.Fatalf("the gate reopened on a brief edit shows the approved sha256 %s", sum2)
	}
	d = call("approve", id, "--sha256", sum3, "--foreground")
	if s, _ := status(d); d.Error != nil || s != "completed" {
		t.Fatalf("answer: %+v, %s; want the run completed", d.Error, s)
	}
	if data, _ := os.ReadFile(out); string(data) != "answer operators\n" {
		t.Errorf("the run wrote %q, want the answer", data)
	}
	runDir := filepath.Join(vars["PRODCAPTAIN_HOME"], "runs", "sample", id)
	if _, err := os.Stat(form.File(runDir, 1)); err != nil {
		t.Errorf("answers/1.json: %v", err)
	}
	wantError("an answer once the run completed", call("answer", id, "--", `{"action": "skip"}`), KindNotWaiting)

	// A run that waits at an interactive step after the gate goes back to
	// the gate too: resume --attach is refused, and resume, as the refusal
	// says, opens the gate. This run passes the gate on the project's
	// approval of the manifest as it is.
	d = call("run", "human-attach", "--foreground")
	attachID := d.RunID
	if s, _ := status(d); d.Error != nil || s != "terminal" {
		t.Fatalf("run human-attach: %+v, %s; want it past the gate, at the interactive step\n%s", d.Error, s, d.Result)
	}
	writeFiles(t, repo, map[string]string{"docs/architecture.md": "v4\n"})
	d = call("resume", attachID, "--attach")
	if wantError("resume --attach after an edit", d, KindInvalidInput); d.Error != nil && !strings.Contains(d.Error.Message, "prodcaptain resume "+attachID) {
		t.Errorf("resume --attach after an edit: %s; want it to name prodcaptain resume %s", d.Error.Message, attachID)
	}
	sum4 := gateSum("resume at the interactive step after an edit", call("resume", attachID, "--foreground"))
	if sum4 == sum3 {
		t.Errorf("the reopened gate shows the approved sha256 %s", sum3)
	}

	// A rewind to the gate that stopped half-way, with the run moved to the
	// gate but its resume.json left and its state still parked at the
	// interactive step (as a resume that crashed in between would leave it,
	// the position and the park being one write): resume finishes it, and
	// the gate opens again.
	if d := call("approve", attachID, "--sha256", sum4, "--foreground"); d.Error != nil {
		t.Fatalf("approve: %+v", d.Error)
	}
	attachDir := filepath.Join(vars["PRODCAPTAIN_HOME"], "runs", "sample", attachID)
	state, err := stateio.ReadState(filepath.Join(attachDir, runs.StateFile))
	if err != nil || state.Lifecycle.Park == nil || state.Lifecycle.Park.Kind != model.ParkTerminal {
		t.Fatalf("the approved run is not at its interactive step: %+v, %v", state.Lifecycle.Park, err)
	}
	writeFiles(t, repo, map[string]string{"docs/architecture.md": "v5\n"})
	state.CurrentStep = model.CurrentStep{StepID: "gate"}
	if err := stateio.WriteState(&state, attachDir); err != nil { // keeps the terminal park
		t.Fatal(err)
	}
	writeFiles(t, attachDir, map[string]string{runs.ResumeFile: `{"changes": [], "position": "gate"}`})
	if sum5 := gateSum("resume after a rewind that stopped half-way", call("resume", attachID, "--foreground")); sum5 == sum4 {
		t.Errorf("the reopened gate shows the approved sha256 %s", sum4)
	}
	if _, err := os.Stat(filepath.Join(attachDir, runs.ResumeFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the half-way resume is left (%v)", err)
	}
}
