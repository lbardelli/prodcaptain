package runner

import (
	"fmt"
	"strings"

	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
)

// untilPathSeparator joins the step IDs of a nested --until step.
const untilPathSeparator = "/"

// validateUntilStep checks that --until names a step. A bare ID names a
// top-level step. A slash-separated path of step IDs names a nested leaf step
// (change E3): each segment before the last names a loop or sub-workflow
// step, and a sub-workflow's file must be a static path. Groups are refused
// for now (#94): a group with a saved repair frame restarts from its first
// member on resume, so the leaf would run again.
func validateUntilStep(workflow *model.Workflow, workflowFile, until string) error {
	if until == "" {
		return nil
	}
	path := strings.Split(until, untilPathSeparator)
	if len(path) == 1 {
		for i := range workflow.Steps {
			if workflow.Steps[i].ID == until {
				return nil
			}
		}
		return fmt.Errorf("--until step %q not found in top-level workflow steps", until)
	}
	return validateNestedUntil(workflow.Steps, workflowFile, path, until)
}

func validateNestedUntil(steps []model.Step, workflowFile string, path []string, until string) error {
	for depth, id := range path {
		step := findStep(steps, id)
		if step == nil {
			return fmt.Errorf("--until step %q: no step %q at %q", until, id, strings.Join(path[:depth], untilPathSeparator))
		}
		last := depth == len(path)-1
		switch {
		case last && (len(step.Steps) > 0 || step.Workflow != ""):
			return fmt.Errorf("--until step %q: a nested --until must name a leaf step, and %q has steps", until, id)
		case last:
			return nil
		case step.Loop == nil && len(step.Steps) > 0:
			// A group with a saved repair frame restarts from its first member
			// on resume, so the leaf would run again (#94).
			return fmt.Errorf("--until step %q: %q is a group, and a nested --until cannot pass through a group yet; name a step inside a loop or sub-workflow", until, id)
		case len(step.Steps) > 0:
			steps = step.Steps
		case step.Workflow != "":
			if strings.Contains(step.Workflow, "{{") {
				return fmt.Errorf("--until step %q: sub-workflow step %q has no static workflow path", until, id)
			}
			workflowFile = loader.ResolveRelativeWorkflowPath(workflowFile, step.Workflow)
			child, err := loader.LoadWorkflow(workflowFile, loader.Options{IsSubWorkflow: true})
			if err != nil {
				return fmt.Errorf("--until step %q: load sub-workflow of %q: %w", until, id, err)
			}
			steps = child.Steps
		default:
			return fmt.Errorf("--until step %q: %q is a leaf step and has no step %q", until, id, path[depth+1])
		}
	}
	return nil
}

func findStep(steps []model.Step, id string) *model.Step {
	for i := range steps {
		if steps[i].ID == id {
			return &steps[i]
		}
	}
	return nil
}

// nestedUntil returns the path of a nested --until step, or nil when until
// names a top-level step or nothing.
func nestedUntil(until string) []string {
	path := strings.Split(until, untilPathSeparator)
	if len(path) < 2 {
		return nil
	}
	return path
}

// untilTopLevelID is the top-level step that holds the --until step.
func untilTopLevelID(until string) string {
	id, _, _ := strings.Cut(until, untilPathSeparator)
	return id
}

// nestedUntilPassed reports whether the saved position of the step that holds
// a nested --until leaf is already past that leaf. saved describes path[0];
// the walk follows path down the saved chain. A position past the leaf is not
// passed while a loop on the path has an iteration left under the budget it
// runs with (its saved budget: max, max_param or for-each match count): that
// iteration reaches the leaf again. A loop that breaks earlier is caught at
// run time, when the run stops after the step that holds the leaf.
func nestedUntilPassed(steps []model.Step, workflowFile string, path []string, saved *model.NestedStepState) (bool, error) {
	for depth := 0; depth < len(path)-1; depth++ {
		step := findStep(steps, path[depth])
		if step == nil || saved == nil || saved.Child == nil {
			return false, nil
		}
		if step.Loop != nil && saved.Iteration != nil && *saved.Iteration+1 < loopBudget(step, saved) {
			return false, nil
		}
		inner := step.Steps
		if step.Workflow != "" {
			workflowFile = loader.ResolveRelativeWorkflowPath(workflowFile, step.Workflow)
			child, err := loader.LoadWorkflow(workflowFile, loader.Options{IsSubWorkflow: true})
			if err != nil {
				return false, fmt.Errorf("--until step %q: load sub-workflow of %q: %w", strings.Join(path, untilPathSeparator), step.ID, err)
			}
			inner = child.Steps
		}
		position := saved.Child
		target, at := stepIndex(inner, path[depth+1]), stepIndex(inner, position.StepID)
		switch {
		case target < 0 || at < 0 || at < target:
			return false, nil
		case at == target && depth+1 < len(path)-1:
			// At the container that holds the leaf: compare inside it.
			steps, saved = inner, position
		case at == target:
			return position.Completed, nil
		default:
			return true, nil
		}
	}
	return false, nil
}

// loopBudget is the number of iterations the saved loop runs with. A
// position saved without one falls back to the loop's literal max.
func loopBudget(step *model.Step, saved *model.NestedStepState) int {
	if saved.Budget != nil {
		return *saved.Budget
	}
	if step.Loop.Max != nil {
		return *step.Loop.Max
	}
	return 0
}

func stepIndex(steps []model.Step, id string) int {
	for i := range steps {
		if steps[i].ID == id {
			return i
		}
	}
	return -1
}
