package runs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/engine/stateio"
)

// TargetFile is the branch a run delivers to when it isn't the profile's
// github.base_branch, in its run folder: a milestone run's release-candidate
// branch, which the milestone run and each of its children target (J3b.9,
// ADR-028).
const TargetFile = "target.json"

// Target is TargetFile: the branch, and the milestone run that chose it.
type Target struct {
	Branch string `json:"branch"`
	By     string `json:"by"`
}

// WriteTarget records branch as the run in runDir's target, chosen by the
// milestone run by.
func WriteTarget(runDir, branch, by string) error {
	if strings.TrimSpace(branch) == "" {
		return errors.New("a run's target branch can't be blank")
	}
	return stateio.WriteJSONDurable(filepath.Join(runDir, TargetFile), Target{Branch: branch, By: by})
}

// TargetBranch is the branch the run in runDir delivers to: its TargetFile's,
// else base, the profile's github.base_branch.
func TargetBranch(runDir, base string) (string, error) {
	data, err := os.ReadFile(filepath.Join(runDir, TargetFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return base, nil
	}
	if err != nil {
		return "", err
	}
	var t Target
	if err := json.Unmarshal(data, &t); err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Join(runDir, TargetFile), err)
	}
	if strings.TrimSpace(t.Branch) == "" {
		return base, nil
	}
	return t.Branch, nil
}

// Targets are the branches the runs of project, under home, deliver to
// besides the profile's base branch: the release-candidate branches of its
// milestone runs, sorted, each once. A file that can't be read is left out.
func Targets(home, project string) []string {
	matches, _ := filepath.Glob(filepath.Join(escapeGlob(RunsDir(home)), escapeGlob(project), "*", TargetFile))
	var out []string
	for _, m := range matches {
		branch, err := TargetBranch(filepath.Dir(m), "")
		if err == nil && branch != "" && !slices.Contains(out, branch) {
			out = append(out, branch)
		}
	}
	slices.Sort(out)
	return out
}
