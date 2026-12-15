package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/schema"
)

// What an import did with a key that format 1 doesn't have.
const (
	ActionFolded  = "folded"  // its value moved to the key named in To
	ActionDropped = "dropped" // its value is in no key; Note says what to set instead
)

// Change is one key of the earlier factory's profile that format 1 doesn't have.
type Change struct {
	Key    string `json:"key"`
	Action string `json:"action"`
	To     string `json:"to,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Imported is the result of an import.
type Imported struct {
	ID      string   `json:"id"`
	Path    string   `json:"path"`
	Changes []Change `json:"changes"`
	Network []string `json:"network"` // the checks that may use the network
}

// Import converts the earlier factory's profile in data to format 1 and writes
// it to ProdCaptain's home (D7). The checks named in network may use the network.
// It refuses a key it doesn't know and a worktree that isn't the root of a git
// checkout. It never replaces a profile and never adds a second one for a
// checkout: an existing one is an fs.ErrExist.
func Import(home string, data []byte, network []string) (*Imported, error) {
	doc, changes, err := convert(data)
	if err != nil {
		return nil, err
	}
	if err := allowNetwork(doc, network); err != nil {
		return nil, err
	}
	out, err := encode(doc)
	if err != nil {
		return nil, err
	}
	var p Profile
	if err := decode("profile-1", out, &p); err != nil {
		return nil, inSource(err, changes)
	}
	if err := checkRoot(p.Worktree); err != nil {
		return nil, err
	}
	path := filepath.Join(projectsDir(home), p.ID+".json")
	// One lock for the folder, so two imports can't both add the same checkout.
	err = update(path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old != nil {
			return nil, fmt.Errorf("profile %s: %w; an import never replaces a profile, so delete that file first to import it again", path, fs.ErrExist)
		}
		ids, _, err := naming(home, p.Worktree)
		if err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			other := filepath.Join(projectsDir(home), ids[0]+".json")
			return nil, fmt.Errorf("profile %s: %w for the worktree %s; a checkout has one profile, so delete that file first to import this one", other, fs.ErrExist, p.Worktree)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return &Imported{ID: p.ID, Path: path, Changes: changes, Network: append([]string{}, network...)}, nil
}

// convert turns the earlier factory's profile into format 1 and lists the keys
// it folded or dropped. Values that moved are validated with the result.
func convert(data []byte) (map[string]any, []Change, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("not one JSON object: %w", err)
	}
	// That factory documents doc_triage_max_items, but its validator refuses it.
	// Format 1 has it, so its value is checked there.
	source := maps.Clone(doc)
	delete(source, "doc_triage_max_items")
	checked, err := json.Marshal(source)
	if err != nil {
		return nil, nil, err
	}
	if err := schema.Validate(nil, "profile", checked); err != nil {
		return nil, nil, err
	}

	changes := []Change{}
	doc["version"] = Version
	if set, ok := doc["agent_runner_profile"]; ok {
		delete(doc, "agent_runner_profile")
		changes = append(changes, Change{
			Key: "agent_runner_profile", Action: ActionDropped,
			Note: fmt.Sprintf("ProdCaptain doesn't read Agent Runner's profile set %q; until you set roles.implementer and roles.designer, your settings or the built-in default choose their agent", set),
		})
	}
	budgets := map[string]any{}
	if v, ok := doc["remediation_budget"]; ok {
		delete(doc, "remediation_budget")
		budgets["remediation"] = v
		changes = append(changes, Change{Key: "remediation_budget", Action: ActionFolded, To: "budgets.remediation"})
	}
	if runner, ok := doc["milestone_runner"].(map[string]any); ok {
		if v, ok := runner["quota_retries"]; ok {
			delete(runner, "quota_retries")
			budgets["quota_retries"] = v
			changes = append(changes, Change{Key: "milestone_runner.quota_retries", Action: ActionFolded, To: "budgets.quota_retries"})
		}
	}
	if len(budgets) > 0 {
		doc["budgets"] = budgets
	}
	return doc, changes, nil
}

// checkRoot refuses a worktree that ForWorktree could never find, because it
// looks a checkout up by its root.
func checkRoot(worktree string) error {
	top, err := Toplevel(worktree)
	if err != nil {
		return schema.Errors{{Path: "$.worktree", Message: fmt.Sprintf("must be the root of a git checkout, and %s is not in one (%v)", worktree, err)}}
	}
	if realPath(worktree) != realPath(top) {
		return schema.Errors{{Path: "$.worktree", Message: fmt.Sprintf("must be the root of the git checkout, %s, not %s", top, worktree)}}
	}
	return nil
}

// allowNetwork sets network on the checks with the given ids. Every other check
// keeps the default, no network.
func allowNetwork(doc map[string]any, ids []string) error {
	var known []string
	checks, _ := doc["checks"].([]any)
	for _, c := range checks {
		check, _ := c.(map[string]any)
		id, _ := check["id"].(string)
		known = append(known, id)
		if slices.Contains(ids, id) {
			check["network"] = true
		}
	}
	for _, id := range ids {
		if !slices.Contains(known, id) {
			return fmt.Errorf("--network: the profile has no check %q; its checks are: %s", id, strings.Join(known, ", "))
		}
	}
	return nil
}

// inSource renames the path of a fault in a folded value to the key the
// operator's file has it at.
func inSource(err error, changes []Change) error {
	var faults schema.Errors
	if !errors.As(err, &faults) {
		return err
	}
	faults = slices.Clone(faults)
	for i, fault := range faults {
		for _, c := range changes {
			if fault.Path == "$."+c.To {
				faults[i].Path = "$." + c.Key
			}
		}
	}
	return faults
}
