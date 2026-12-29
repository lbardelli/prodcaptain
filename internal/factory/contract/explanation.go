package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
)

// ExplanationFile is what contract.manifest keeps beside the manifest, in the
// run folder, when an earlier step of the run wrote the explanation of what
// its changes mean for the operator (J3b.8, #321): the explanation, with the
// sha256 of the manifest it explains, so a review stopped and reopened shows
// the one of the revision on screen, and never another's.
const ExplanationFile = "contract-explanation.json"

// ExplanationInput is where a step writes that explanation for
// contract.manifest, in the agents' run folder of the worktree, which git
// ignores: a JSON array of Explained, as milestone.round_lists writes it.
const ExplanationInput = "explanation.json"

// ExplanationRel is ExplanationInput's worktree path for the run runID.
func ExplanationRel(runID string) string {
	return filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(runID)), ExplanationInput))
}

// The changes an explanation's entry describes: a journey step added,
// changed or removed, or a contract change with no direct effect on the
// operator.
const (
	ChangeAdded        = "added"
	ChangeChanged      = "changed"
	ChangeRemoved      = "removed"
	ChangeContractOnly = "contract_only"
)

// Where an explanation's Today comes from: the behaviour as built, checked
// in the code; the current contract, the built behaviour not checked; or
// neither, Today then saying what couldn't be established.
const (
	SourceVerified       = "verified"
	SourceContract       = "contract"
	SourceNotEstablished = "not_established"
)

// Explained is one entry of the explanation of a contract change (J3b.8,
// #321): the issue it serves, with its title and link when known; the
// journey and the step it adds, changes or removes; what the operator sees or
// does there Today, and where that comes from; what they will After delivery;
// and Why, the request it answers. For a change with no direct effect on the
// operator, Today and After are the obligation before and after, and Why why
// it matters.
type Explained struct {
	Issue       int    `json:"issue"`
	Title       string `json:"title,omitempty"`
	URL         string `json:"url,omitempty"`
	Journey     string `json:"journey"`
	Step        string `json:"step"`
	Change      string `json:"change"`
	Today       string `json:"today"`
	TodaySource string `json:"today_source"`
	After       string `json:"after"`
	Why         string `json:"why"`
}

// explanationDoc is ExplanationFile.
type explanationDoc struct {
	ManifestSHA256 string      `json:"manifest_sha256"`
	Explanation    []Explained `json:"explanation"`
}

// keepExplanation reads the explanation the run's earlier step wrote at
// ExplanationRel, and keeps it in the run folder as the explanation of the
// manifest at manifestSHA256. A run that wrote none keeps none, and its gate
// shows its documents as before.
func (r *run) keepExplanation(manifestSHA256 string) error {
	p := ExplanationRel(r.in.RunID())
	data, err := os.ReadFile(r.abs(p)) // #nosec G304 -- the run's agents' folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var entries []Explained
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("the explanation %s can't be read: %w", p, err)
	}
	if entries == nil {
		entries = []Explained{}
	}
	return stateio.WriteJSONDurable(filepath.Join(r.in.RunDir, ExplanationFile), explanationDoc{ManifestSHA256: manifestSHA256, Explanation: entries})
}

// ReadExplanation is the explanation the run in runDir kept for its manifest
// at manifestSHA256; nil when it kept none, kept one for another revision,
// or it can't be read: the gate then shows its documents as before.
func ReadExplanation(runDir, manifestSHA256 string) []Explained {
	data, err := os.ReadFile(filepath.Join(runDir, ExplanationFile)) // #nosec G304 -- the run's own folder
	if err != nil || manifestSHA256 == "" {
		return nil
	}
	var doc explanationDoc
	if json.Unmarshal(data, &doc) != nil || doc.ManifestSHA256 != manifestSHA256 || len(doc.Explanation) == 0 {
		return nil
	}
	return doc.Explanation
}
