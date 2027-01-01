package content_test

import (
	"io/fs"
	"slices"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/flowctl"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/deliver"
)

// #71: in develop-issue, a closeout with no change (deliver.commit's result
// deliver.NoChange, in its capture committed) skips exactly the push, the pull
// request, the review, the readiness and its comment, and still writes the
// summary and releases the worktree. Any other result of the commit skips none
// of the steps after it.
func TestDevelopIssueSkipsDeliveryOnNoChange(t *testing.T) {
	t.Parallel()
	const file = "workflows/develop-issue-v1.0.yaml"
	data, err := fs.ReadFile(prodcaptain.Content, file)
	if err != nil {
		t.Fatal(err)
	}
	w, err := loader.ParseWorkflowSource(data, "develop-issue-v1.0.yaml", loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	commit := slices.IndexFunc(w.Steps, func(s model.Step) bool { return s.ID == "commit" })
	if commit < 0 {
		t.Fatalf("%s has no step commit", file)
	}
	if c := w.Steps[commit]; c.Builtin != deliver.CommitName || c.Capture != "committed" {
		t.Fatalf("step commit runs %q and captures %q; want %s, captured as committed", c.Builtin, c.Capture, deliver.CommitName)
	}
	after := w.Steps[commit+1:]

	for _, result := range []string{deliver.NoChange, "committed", deliver.Unchanged} {
		var skipped, ran []string
		for _, step := range after {
			skip, err := flowctl.ShouldSkip(step.SkipIf, nil, func(ref string) (string, error) {
				if ref != "committed.result" {
					t.Errorf("step %s: skip_if reads %q; want only committed.result", step.ID, ref)
				}
				return result, nil
			})
			if err != nil {
				t.Fatalf("step %s: %v", step.ID, err)
			}
			if skip {
				skipped = append(skipped, step.ID)
			} else {
				ran = append(ran, step.ID)
			}
		}
		want, wantRan := []string{}, []string{"push", "pr", "review", "readiness", "ready-comment", "summary", "release"}
		if result == deliver.NoChange {
			want, wantRan = []string{"push", "pr", "review", "readiness", "ready-comment"}, []string{"summary", "release"}
		}
		if !slices.Equal(skipped, want) || !slices.Equal(ran, wantRan) {
			t.Errorf("commit result %q: skipped %v and ran %v; want skipped %v and ran %v", result, skipped, ran, want, wantRan)
		}
	}
}
