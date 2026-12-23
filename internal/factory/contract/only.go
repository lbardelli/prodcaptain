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
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/prompt"
	"prodcaptain/internal/steps"
)

// The one document a run may approve alone (J9.7): the journeys document,
// from the Journeys screen.
const onlyRole = "user_journey"

// OnlyFile is the manifest contract.manifest writes with with.only, in the
// agents' run folder of the worktree, which git ignores.
const OnlyFile = "contracts.json"

// SinceApproved is gate.contracts' with.since value that shows each changed
// document's diff since its last approved revision, not since the manifest's
// base commit.
const SinceApproved = "approved"

// manifestOnly is contract.manifest with with.only=user_journey (J9.7): the
// manifest of the journeys document alone, as the worktree holds it, whether
// or not it changed since the base branch. It needs no brief, and refuses no
// other change in the worktree, which may be dirty: the document stands in
// as its own brief, so its approval approves no other document. The base is
// HEAD, and the document is changed unless its last approval is of this
// revision. The manifest goes in <worktree>/.prodcaptain/runs/<run-id>/, which
// git ignores, so the run leaves the worktree as it was, with a copy at
// <run>/contract-manifest.json.
//
// Captures: manifest (its path), sha256, changed and unchanged.
func (r *run) manifestOnly(ctx context.Context, role string) (steps.Result, error) {
	if role != onlyRole {
		return steps.Result{}, fmt.Errorf("with.only names the %s role, the one document a run approves alone, not %q", onlyRole, role)
	}
	d, ok := r.project.Doc(role)
	if !ok {
		return steps.Result{}, r.refuse("add the "+role+" role to context.docs in "+r.profile.Path, "the profile has no %s document", role)
	}
	doc, ok := localPath(d.Path)
	if !ok {
		return steps.Result{}, fmt.Errorf("the %s document %q must be a path inside the worktree", role, d.Path)
	}
	sum, err := fileSHA256(r.abs(doc))
	if err != nil {
		return steps.Result{}, err
	}
	if sum == "" {
		return steps.Result{}, r.refuse("write "+doc+", or build it with the journey builder", "there is no %s", doc)
	}
	head, err := r.head(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	blob, err := r.git.Run(ctx, "hash-object", "--", doc)
	if err != nil {
		return steps.Result{}, err
	}
	last, found, err := LastApproved(ctx, r.git, r.schemas, ApprovalsDir(r.home, r.profile.ID), doc)
	if err != nil {
		return steps.Result{}, err
	}
	var section *string
	if d.Section != "" {
		section = &d.Section
	}
	m := Manifest{FeatureSlug: "journeys", Brief: ManifestBrief{Path: doc, SHA256: sum},
		Docs:       []ManifestDoc{{Role: role, Path: doc, Section: section, SHA256: sum, GitSHA: strings.TrimSpace(blob), Changed: !found || last.SHA256 != sum}},
		BaseGitSHA: head, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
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
	out := filepath.ToSlash(filepath.Join(filepath.Dir(handoff.Rel(r.in.RunID())), OnlyFile))
	if err := stateio.WriteFileDurable(r.abs(out), data); err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteFileDurable(filepath.Join(r.in.RunDir, ManifestFile), data); err != nil {
		return steps.Result{}, err
	}
	changed := 0
	if m.Docs[0].Changed {
		changed = 1
	}
	captures := map[string]string{"manifest": out, "sha256": SHA256(data), "changed": strconv.Itoa(changed), "unchanged": strconv.Itoa(1 - changed)}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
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
