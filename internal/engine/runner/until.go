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
// (change E3): each segment before the last names a loop, group or
// sub-workflow step, and a sub-workflow's file must be a static path. A
// group with a saved repair frame is refused when resume checks its saved
// position (nestedUntilCheck).
func validateUntilStep(workflow *model.Workflow, runDir, workflowFile, until string) error {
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
	return validateNestedUntil(workflow.Steps, runDir, workflowFile, path, until)
}

func validateNestedUntil(steps []model.Step, runDir, workflowFile string, path []string, until string) error {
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
		case len(step.Steps) > 0:
			steps = step.Steps
		case step.Workflow != "":
			if strings.Contains(step.Workflow, "{{") {
				return fmt.Errorf("--until step %q: sub-workflow step %q has no static workflow path", until, id)
			}
			workflowFile = loader.ResolveRelativeWorkflowPath(workflowFile, step.Workflow)
			child, err := loadCheckedWorkflow(runDir, workflowFile, loader.Options{IsSubWorkflow: true})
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

// nestedUntilCheck compares the saved position of the step that holds a
// nested --until leaf with that leaf. saved describes path[0]; the walk
// follows path down the saved chain. A position past the leaf, or a
// completed container on the leaf's path, is not passed while a counted loop
// on the path has an iteration left under its saved budget (max or
// max_param): that iteration reaches the leaf again. The walk still goes on
// down the saved chain then, because a group on it with a saved repair frame
// refuses the --until whatever the loop does (restartsGroup). A for-each
// loop matches its files again when resume re-enters it, so the walk only
// records it: the loop decides with its current matches, before any step
// starts. A loop that breaks earlier is caught at run time, when the run
// stops after the step that holds the leaf.
func nestedUntilCheck(steps []model.Step, runDir, workflowFile string, path []string, saved *model.NestedStepState) (model.UntilLoopCheck, error) {
	var check model.UntilLoopCheck
	// again is set once a counted loop on the path has an iteration left.
	again := false
	passed := func(p bool) (model.UntilLoopCheck, error) {
		check.Passed = p && !again
		return check, nil
	}
	for depth := 0; depth < len(path)-1; depth++ {
		step := findStep(steps, path[depth])
		if step == nil || saved == nil {
			return passed(false)
		}
		if step.Loop != nil && saved.Iteration != nil {
			switch {
			case step.Loop.Over != "":
				if !again {
					check.Loops = append(check.Loops, depth)
				}
			case *saved.Iteration+1 < loopBudget(step, saved):
				again = true
			}
		}
		if saved.Child == nil {
			return passed(false)
		}
		if restartsGroup(step, saved) {
			return check, fmt.Errorf("--until step %q: group %q has a saved repair frame, so resume restarts it from its first member and would run its completed steps again; resume without --until to finish the repair", strings.Join(path, untilPathSeparator), step.ID)
		}
		inner := step.Steps
		if step.Workflow != "" {
			workflowFile = loader.ResolveRelativeWorkflowPath(workflowFile, step.Workflow)
			child, err := loadCheckedWorkflow(runDir, workflowFile, loader.Options{IsSubWorkflow: true})
			if err != nil {
				return check, fmt.Errorf("--until step %q: load sub-workflow of %q: %w", strings.Join(path, untilPathSeparator), step.ID, err)
			}
			inner = child.Steps
		}
		position := saved.Child
		target, at := stepIndex(inner, path[depth+1]), stepIndex(inner, position.StepID)
		switch {
		case target < 0 || at < 0 || at < target:
			return passed(false)
		case at == target && depth+1 < len(path)-1:
			if position.Completed {
				// The container that holds the leaf finished in the saved
				// position, as normal resume reads it: it moves past it.
				return passed(true)
			}
			// At the container that holds the leaf: compare inside it.
			steps, saved = inner, position
		case at == target:
			return passed(position.Completed)
		default:
			return passed(true)
		}
	}
	return passed(false)
}

// restartsGroup reports whether resume restarts the group step from its first
// member instead of at its saved member: saved, the group's entry, carries
// the repair frame of the scope the group runs in, and an open frame makes
// the group start over (exec.resumeGroupAt). The --until leaf would then run
// again, so attach is refused until the engine can resume at that leaf.
func restartsGroup(step *model.Step, saved *model.NestedStepState) bool {
	return step.Loop == nil && step.Workflow == "" && len(step.Steps) > 0 &&
		saved.Repair != nil && stepIndex(step.Steps, saved.Child.StepID) >= 0
}

// loopBudget is the number of iterations the saved counted loop runs with. A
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
