package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/gitx"
)

// SettledFile is what a run records in its folder once the documents its
// contracts gate approved are settled for good: merged to the base branch, as
// a milestone run's round merges them before its first issue (J3b.8), or
// approved with no change to merge. From then on, the base branch's later
// changes to them are other approvals', and Reopen never takes the run back
// to its gate.
const SettledFile = "contracts-settled.json"

// Settled is SettledFile: why the run's approved documents are settled, and
// when.
type Settled struct {
	Why string `json:"why"`
	At  string `json:"at"`
}

// WriteSettled records in the run folder dir that its approved documents are
// settled, and why.
func WriteSettled(dir, why string) error {
	return stateio.WriteJSONDurable(filepath.Join(dir, SettledFile), Settled{Why: why, At: time.Now().UTC().Format(time.RFC3339)})
}

// settled tells whether the run in dir recorded its approved documents as
// settled (SettledFile).
func settled(dir string) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, SettledFile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// FilledDoc is a contract document as a pull request leaves it on the base
// branch, once it only fills in the parts a round approved for later: its
// role, path, sha256 and git blob.
type FilledDoc struct {
	Role    string
	Path    string
	SHA256  string
	GitBlob string
}

// Filled is what RecordFilled records: the approval of the filled-in
// documents, by the round's approval.
type Filled struct {
	// Round is the round's approved manifest, a worktree path, at Round256,
	// or, for a round that changed nothing and so had no gate, the lists the
	// operator accepted (J3b.8).
	Round    string
	Round256 string
	// RunID is the milestone run whose round approved them.
	RunID string
	// Base is the base branch's commit, and Head the pull request's head,
	// that the documents were read at.
	Base, Head string
	Docs       []FilledDoc
	// Described is true when the documents only add lines that describe the
	// pull request's issue to the architecture (ADR-027, #288): the rule the
	// operator set once covers them, not the round's approval of a marked
	// part, and the record's warning says so.
	Described bool
}

// RecordFilled records the project's approval of f.Docs, contract documents
// that a pull request only fills in at the parts a milestone run's round
// approved to be filled in later (J3b.8, ADR-023), or, with f.Described,
// only adds lines that describe its issue to (ADR-027). The round's approval
// at the contracts gate, or the rule the operator set once, covers them: the
// run checked that nothing else changed. So the
// approval is applied, never asked for again, and later runs that cite a
// document find it approved at its new revision. The record is the gate's
// usual one, ~/.prodcaptain/approvals/<project>/<sum>.contracts.json, of a
// manifest of those documents kept beside it, with the round's run as its
// run and a warning that says how it was approved. It returns the record's
// path.
func RecordFilled(ctx context.Context, git gitx.Repo, schemas fs.FS, home, project string, f Filled) (string, error) {
	if len(f.Docs) == 0 {
		return "", errors.New("no filled-in document to record")
	}
	slug := "filled"
	if f.Described {
		slug = "described"
	}
	m := Manifest{FeatureSlug: slug, Brief: ManifestBrief{Path: f.Round, SHA256: f.Round256}, Docs: []ManifestDoc{},
		BaseGitSHA: f.Base, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	for _, d := range f.Docs {
		m.Docs = append(m.Docs, ManifestDoc{Role: d.Role, Path: d.Path, SHA256: d.SHA256, GitSHA: d.GitBlob, Changed: true})
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if _, err := decodeManifest(schemas, data); err != nil {
		return "", fmt.Errorf("the filled-in documents' manifest does not satisfy schemas/contract-manifest.json: %w", err)
	}
	blob, err := git.RunInput(ctx, string(data), "hash-object", "--stdin")
	if err != nil {
		return "", err
	}
	sum := SHA256(data)
	warning := fmt.Sprintf("approved by the round of milestone run %s, at %s sha256 %s: the pull request only fills in the parts it marked to be filled in later", f.RunID, f.Round, f.Round256)
	if f.Described {
		warning = fmt.Sprintf("approved under ADR-027's rule by milestone run %s, after its round at %s sha256 %s: the pull request only adds lines that describe its issue to the architecture, outside its Security, Technology set and Production requirements", f.RunID, f.Round, f.Round256)
	}
	runID := f.RunID
	a := Approval{Gate: Gate, Artifact: f.Round, SHA256: sum, GitBlob: strings.TrimSpace(blob), GitSHA: f.Head,
		Decision: "approve", DecidedAt: m.CreatedAt, RunID: &runID, Global: true, Warning: &warning}
	dir := ApprovalsDir(home, project)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// The copy first: ReadApproved counts a record only with the text it
	// approved.
	if err := stateio.WriteFileDurable(filepath.Join(dir, sum+"."+Gate+".artifact"), data); err != nil {
		return "", err
	}
	record := filepath.Join(dir, sum+"."+Gate+".json")
	if err := writeApproval(record, a); err != nil {
		return "", err
	}
	if _, err := readApproval(schemas, record); err != nil {
		return "", err
	}
	return record, nil
}
