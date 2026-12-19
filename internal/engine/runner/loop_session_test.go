package runner

import (
	"testing"

	"prodcaptain/internal/engine/loader"
)

// A session: resume step in a loop's body continues the session started
// before the loop, in every iteration, as a check repair loop needs; a
// session: new step in the body starts its own each iteration.
func TestLoopBodyResumesTheSessionBeforeIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := writeWorkflowFile(t, t.TempDir(), "w-v1.0.yaml", `name: w
steps:
  - id: implement
    agent: implementor
    session: new
    mode: autonomous
    prompt: Implement it.
  - id: checks
    loop:
      max: 2
      as_index: i
    steps:
      - id: run
        command: "true"
      - id: repair
        session: resume
        mode: autonomous
        prompt: Repair it.
      - id: fresh
        agent: implementor
        session: new
        mode: autonomous
        prompt: Look again.
`)
	w, err := loader.LoadWorkflow(path, loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r := &mockRunner{}
	h, err := PrepareRun(&w, nil, &Options{WorkflowFile: path, SessionDir: t.TempDir(), ProfileStore: implementorProfiles("claude", "sonnet"),
		ProcessRunner: r, GlobExpander: &mockGlob{}, Log: &mockLog{}})
	if err != nil {
		t.Fatal(err)
	}
	if result := ExecuteFromHandle(h, nil); result != ResultSuccess {
		t.Fatalf("result = %q, want success", result)
	}
	calls := agentCallsOf(r)
	if len(calls) != 5 || len(calls[0]) < 3 || calls[0][1] != "--session-id" {
		t.Fatalf("agent calls = %q, want implement, then repair and fresh twice", calls)
	}
	implement := calls[0][2]
	for _, i := range []int{1, 3} {
		if !containsSeq(calls[i], "--resume", implement) {
			t.Errorf("repair %d args = %q, want --resume %s", i/2+1, calls[i], implement)
		}
	}
	for _, i := range []int{2, 4} {
		if calls[i][1] != "--session-id" || calls[i][2] == implement {
			t.Errorf("fresh %d args = %q, want a new session", i/2, calls[i])
		}
	}
	if calls[2][2] == calls[4][2] {
		t.Errorf("both iterations' fresh steps ran session %s, want one each", calls[2][2])
	}
}
