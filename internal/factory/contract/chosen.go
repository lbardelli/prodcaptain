package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// ChosenFile is the manifest contract.manifest writes with with.chosen, in
// the agents' run folder of the worktree, which git ignores.
const ChosenFile = "contracts.json"

// SinceApproved is gate.contracts' with.since value that shows each changed
// document's diff since its last approved revision, not since the manifest's
// base commit.
const SinceApproved = "approved"

// manifestChosen is contract.manifest with with.chosen=true (J9.7, J11): the
// manifest of chosen contract documents of an active project, as the
// worktree holds them, whether or not they changed since the base branch:
//   - with.documents, worktree paths separated by commas: those documents;
//   - with.for, a run of the project: the documents that block it, as its
//     park recorded them (Approvable);
//   - neither: every contract document that isn't approved at its current
//     revision.
//
// Each must be one of the project's contract documents (RoleOf), and exist.
// It needs no brief, and refuses no other change in the worktree, which may
// be dirty: the first document stands in as the brief, so the approval
// approves no other document. The base is HEAD, and a document is changed
// unless its last approval is of this revision. The manifest goes in
// <worktree>/.prodcaptain/runs/<run-id>/, which git ignores, so the run leaves
// the worktree as it was, with a copy at <run>/contract-manifest.json.
//
// Captures: manifest (its path), sha256, changed, unchanged, and documents,
// the paths it lists separated by commas.
func (r *run) manifestChosen(ctx context.Context) (steps.Result, error) {
	paths, err := r.chosen(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	head, err := r.head(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	m := Manifest{FeatureSlug: "contracts", Docs: []ManifestDoc{}, BaseGitSHA: head, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	changed := 0
	for _, p := range paths {
		role, _ := RoleOf(r.project, p)
		sum, err := fileSHA256(r.abs(p))
		if err != nil {
			return steps.Result{}, err
		}
		if sum == "" {
			return steps.Result{}, r.refuse("restore "+p+", or choose the documents that exist", "there is no %s", p)
		}
		blob, err := r.git.Run(ctx, "hash-object", "--", p)
		if err != nil {
			return steps.Result{}, err
		}
		last, found, err := LastApproved(ctx, r.git, r.schemas, ApprovalsDir(r.home, r.profile.ID), p)
		if err != nil {
			return steps.Result{}, err
		}
		var section *string
		if d, ok := r.project.Doc(role); ok && role != adrRole && d.Section != "" {
			section = &d.Section
		}
		d := ManifestDoc{Role: role, Path: p, Section: section, SHA256: sum, GitSHA: strings.TrimSpace(blob), Changed: !found || last.SHA256 != sum}
		if d.Changed {
			changed++
		}
		m.Docs = append(m.Docs, d)
	}
	m.Brief = ManifestBrief{Path: m.Docs[0].Path, SHA256: m.Docs[0].SHA256}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return steps.Result{}, err
	}
	data = append(data, '\n')
	if _, err := decodeManifest(r.schemas, data); err != nil {
		return steps.Result{}, r.refuse("check the profile's context.docs", "the manifest does not satisfy schemas/contract-manifest.json: %v", err)
	}
	if o, err := prompt.CheckWorkDir(ctx, r.in.ProjectRoot, r.in.RunID(), ""); err != nil || o != nil {
		return outcome(o), err
	}
	out := filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(r.in.RunID())), ChosenFile))
	if err := stateio.WriteFileDurable(r.abs(out), data); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(filepath.Join(r.in.RunDir, ManifestFile), data); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"manifest": out, "sha256": SHA256(data), "changed": strconv.Itoa(changed),
		"unchanged": strconv.Itoa(len(m.Docs) - changed), "documents": strings.Join(paths, ",")}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// chosen are the documents manifestChosen lists, each once, in order.
func (r *run) chosen(ctx context.Context) ([]string, error) {
	given, blocked := list(r.in.With["documents"]), strings.TrimSpace(r.in.With["for"])
	if r.project.Lifecycle != profile.LifecycleActive {
		return nil, r.refuse("approve them at the setup run's contracts gate", "the project is being set up, and the setup's contracts gate approves its contract documents")
	}
	var paths []string
	add := func(p string) error {
		clean, ok := localPath(p)
		if _, isDoc := RoleOf(r.project, clean); !ok || !isDoc {
			return r.refuse("choose among the documents `prodcaptain contracts` lists", "%s is not one of the project's contract documents: approve-contracts approves only the profile's context.docs and the files under its adr_dir", p)
		}
		if !slices.Contains(paths, clean) {
			paths = append(paths, clean)
		}
		return nil
	}
	switch {
	case len(given) > 0 && blocked != "":
		return nil, r.refuse("give documents=<path>,… or for=<run>", "documents= and for= each choose the documents to approve")
	case len(given) > 0:
		for _, p := range given {
			if err := add(p); err != nil {
				return nil, err
			}
		}
	case blocked != "":
		docs, err := r.blocking(ctx, blocked)
		if err != nil {
			return nil, err
		}
		for _, p := range docs {
			if err := add(p); err != nil {
				return nil, err
			}
		}
	default:
		for _, d := range ReadDocuments(ctx, r.git, r.schemas, ApprovalsDir(r.home, r.profile.ID), r.in.ProjectRoot, r.project) {
			if d.NeedsApproval() {
				paths = append(paths, d.Path)
			}
		}
	}
	if len(paths) == 0 {
		return nil, r.refuse("nothing to approve until a contract document changes", "every contract document is approved at its current revision")
	}
	return paths, nil
}

// blocking are the documents whose approval would unblock the run id and
// that still need it (Pending): a run of this project (Approvable), or of a
// project that takes its contracts from this one (Linked, #182). It refuses a
// run of any other project, one not blocked on approvals, and one whose
// documents were all approved since, which resuming checks again.
func (r *run) blocking(ctx context.Context, id string) ([]string, error) {
	dir, err := runs.Find(r.home, id)
	if err != nil {
		return nil, r.refuse("name a run of this project with for=<run>", "%v", err)
	}
	info, err := runs.Status(dir)
	if err != nil {
		return nil, err
	}
	docs, err := BlockedOn(r.home, r.profile.ID, info)
	if err != nil {
		return nil, r.refuse("name a run of this project, or of one whose contracts it holds, with for=<run>", "%v", err)
	}
	if info.Status != string(model.ParkBlocked) || len(docs) == 0 {
		return nil, r.refuse("check it with `prodcaptain status "+id+"`", "run %s is %s, not blocked on contract approvals: nothing to approve for it", id, info.Status)
	}
	docs = Pending(docs, ReadDocuments(ctx, r.git, r.schemas, ApprovalsDir(r.home, r.profile.ID), r.in.ProjectRoot, r.project))
	if len(docs) == 0 {
		return nil, r.refuse("resume it with `prodcaptain resume "+id+"`, which checks its contracts again", "none of the contract documents run %s is blocked on needs approval any more: each is approved, gone, or no longer a contract document", id)
	}
	return docs, nil
}

// approves tells whether the approve-contracts run r, not yet at its gate,
// approves doc: the documents its params name; for a blocked run, the ones
// that run is blocked on; with neither, every document that needs it.
func approves(r runs.Info, projectRuns []runs.Info, doc string) bool {
	switch docs, blocked := r.Params["documents"], r.Params["for"]; {
	case docs != "":
		for _, d := range strings.Split(docs, ",") {
			if strings.TrimSpace(d) == doc {
				return true
			}
		}
		return false
	case blocked != "":
		i := slices.IndexFunc(projectRuns, func(x runs.Info) bool { return x.ID == blocked })
		return i >= 0 && (slices.Contains(Approvable(projectRuns[i].Park), doc) || slices.Contains(Linked(projectRuns[i].Park), doc))
	}
	return true
}

// ApprovalRunFor is the newest of the project's runs already under way to
// approve the document doc, or nil: an approve-contracts run that hasn't
// ended (running, interrupted, stopped or parked, at its gate or before it)
// and approves doc, or a run of another workflow that waits at a contracts
// gate listing doc. A completed, failed or abandoned approve-contracts run
// approves nothing more.
func ApprovalRunFor(projectRuns []runs.Info, doc string) *runs.Info {
	for i, r := range projectRuns {
		if r.Workflow == ApproveWorkflow && runEnded(r) {
			continue
		}
		if r.Status == string(model.ParkApproval) {
			if slices.Contains(gateDocPaths(r.Park), doc) {
				return &projectRuns[i]
			}
			continue
		}
		if r.Workflow == ApproveWorkflow && approves(r, projectRuns, doc) {
			return &projectRuns[i]
		}
	}
	return nil
}

// runEnded tells whether the run r ended: completed, failed or abandoned.
func runEnded(r runs.Info) bool {
	return r.Status == runs.Completed || r.Status == runs.Failed || r.Status == runs.Abandoned
}

// gateDocPaths are the paths of the documents the contracts gate the park p
// waits at lists, or nil for any other park.
func gateDocPaths(p *model.Park) []string {
	if p == nil || p.Kind != model.ParkApproval {
		return nil
	}
	data, err := json.Marshal(p.Data)
	if err != nil {
		return nil
	}
	var d struct {
		Docs []struct {
			Path string `json:"path"`
		} `json:"docs"`
	}
	if json.Unmarshal(data, &d) != nil {
		return nil
	}
	out := make([]string, 0, len(d.Docs))
	for _, doc := range d.Docs {
		out = append(out, doc.Path)
	}
	return out
}

// lastApproved is the last approved revision of the document at path, and
// whether this revision, sum, differs from it.
func (r *run) lastApproved(ctx context.Context, path, sum string) (Revision, bool, error) {
	last, found, err := LastApproved(ctx, r.git, r.schemas, ApprovalsDir(r.home, r.profile.ID), path)
	return last, !found || last.SHA256 != sum, err
}

// diffSinceApproved is the diff of each changed document since its last
// approved revision, when git still has that revision's blob, and the blob
// it started from, by path; otherwise the whole document, added. Nothing is
// written to git: the two texts are compared in a folder of the run.
func (r *run) diffSinceApproved(ctx context.Context, docs []ManifestDoc) (string, map[string]string, error) {
	var b strings.Builder
	bases := map[string]string{}
	for _, d := range docs {
		if !d.Changed {
			continue
		}
		text, err := os.ReadFile(r.abs(d.Path)) // #nosec G304 -- a contract document of the worktree
		if err != nil {
			return "", nil, err
		}
		last, found, err := LastApproved(ctx, r.git, r.schemas, ApprovalsDir(r.home, r.profile.ID), d.Path)
		if err != nil {
			return "", nil, err
		}
		var old []byte
		if found && last.GitBlob != "" {
			if out, err := r.git.Run(ctx, "cat-file", "blob", last.GitBlob); err == nil && SHA256([]byte(out)) == last.SHA256 {
				old = []byte(out)
			}
		}
		if old == nil {
			writeAdded(&b, d.Path, text)
			continue
		}
		diff, err := r.noIndexDiff(ctx, d.Path, old, text)
		if err != nil {
			return "", nil, err
		}
		b.WriteString(diff)
		bases[d.Path] = last.GitBlob
	}
	return b.String(), bases, nil
}

// writeAdded writes the whole of text as a new file's diff, at path.
func writeAdded(b *strings.Builder, path string, text []byte) {
	fmt.Fprintf(b, "diff --git a/%s b/%s\nnew file\n--- /dev/null\n+++ b/%s\n", path, path, path)
	for _, line := range strings.SplitAfter(strings.TrimSuffix(string(text), "\n"), "\n") {
		b.WriteString("+" + strings.TrimSuffix(line, "\n") + "\n")
	}
}

// noIndexDiff is git's diff of old and now, as the document at path: the two
// texts are written to a folder of the run and compared there, outside any
// repository's objects.
func (r *run) noIndexDiff(ctx context.Context, path string, old, now []byte) (string, error) {
	dir, err := os.MkdirTemp(r.in.RunDir, "diff-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	for name, text := range map[string][]byte{"old": old, "new": now} {
		if err := os.WriteFile(filepath.Join(dir, name), text, 0o600); err != nil {
			return "", err
		}
	}
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-renames", "--", "old", "new") // #nosec G204 -- fixed arguments, no shell
	cmd.Dir, cmd.Env = dir, r.git.Env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// git diff --no-index exits 1 when the texts differ.
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return "", fmt.Errorf("git diff --no-index: %v: %s", err, strings.TrimSpace(stderr.String()))
		}
	}
	lines := strings.SplitAfter(stdout.String(), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "@@") {
			break
		}
		// Only the header names the two files.
		lines[i] = strings.NewReplacer("a/old", "a/"+path, "b/new", "b/"+path).Replace(line)
	}
	return strings.Join(lines, ""), nil
}

// BlockedOn are the documents of the project holder whose approval would
// unblock the run info, as its park recorded them: Approvable for a run of
// that project, Linked for a run of a project whose profile takes its
// contracts from it (#182). Any other run is refused.
func BlockedOn(home, holder string, info runs.Info) ([]string, error) {
	if info.Project == holder {
		return Approvable(info.Park), nil
	}
	p, err := profile.Load(home, info.Project)
	if err != nil {
		return nil, err
	}
	pr, err := p.Project()
	if err != nil {
		return nil, err
	}
	if pr.ContractsProject != holder {
		return nil, fmt.Errorf("run %s is project %s's, whose contracts %s doesn't hold", info.ID, info.Project, holder)
	}
	return Linked(info.Park), nil
}
