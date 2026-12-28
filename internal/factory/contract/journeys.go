package contract

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"prodcaptain/internal/engine/stateio"
	journeydraft "prodcaptain/internal/journeys"
)

// syncJourneys keeps journeys.json in step with the user_journey document an
// agent step changed (#248), before contract.manifest lists the documents.
// The journey builder writes journeys.json beside the document, and the
// document is its rendering; an agent edits only the document. When the
// document changed since base and the journeys.json it was written from is
// at hand (the one at base, or the one an earlier step of the run wrote,
// listed in allowed), the document is read back with journeys.Synced:
// journeys.json is written from it, and the document gets its Mermaid
// flowcharts and retired IDs line drawn again, so it is exactly what
// journeys.json renders to. Synced runs again on a resume, from the same
// journeys.json, and writes the same.
//
// It returns the journeys.json path when the manifest allows it as a change:
// written here, or removed, which leaves the document to the next journey
// builder's conversion (J9.1); "" otherwise. A document with no journeys.json
// is hand-written, and is left as it is. A document changed outside the
// builder's layout is refused, with the two ways back in step, before the
// contracts gate.
func (r *run) syncJourneys(ctx context.Context, base string, changed, allowed []string) (string, error) {
	d, ok := r.project.Doc("user_journey")
	if !ok || !slices.Contains(changed, d.Path) {
		return "", nil
	}
	companion := journeydraft.JSONBeside(d.Path)
	var from []byte
	if slices.Contains(allowed, companion) {
		data, err := os.ReadFile(r.abs(companion)) // #nosec G304 -- a worktree file
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		from = data
	} else {
		listed, err := r.git.Run(ctx, "ls-tree", "--name-only", base, "--", companion)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(listed) == "" {
			return "", nil
		}
		if _, err := os.Stat(r.abs(companion)); errors.Is(err, fs.ErrNotExist) {
			return companion, nil
		} else if err != nil {
			return "", err
		}
		text, err := r.git.Run(ctx, "cat-file", "blob", base+":"+companion)
		if err != nil {
			return "", err
		}
		from = []byte(text)
	}
	prev, err := journeydraft.Read(from)
	if err != nil {
		return "", r.refuse("restore "+companion+" from git, or remove it to leave "+d.Path+" to the next journey builder's conversion",
			"%s is not a journeys draft: %v", companion, err)
	}
	doc, err := os.ReadFile(r.abs(d.Path)) // #nosec G304 -- a worktree file
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if string(doc) == prev.Markdown() {
		return "", nil
	}
	next, rendered, err := journeydraft.Synced(prev, string(doc))
	if err != nil {
		return "", r.refuse("keep the change to "+d.Path+" in that layout: each journey's Persona, Trigger and Success lines, its | ID | Step | table, "+
			"its Decisions and What can go wrong lists, and the Open questions list; or, to keep "+d.Path+" as it is, remove "+companion+
			", and the next journey-builder run converts the document once",
			"%s changed outside the layout the journey builder writes, so %s can't follow it: %v", d.Path, companion, err)
	}
	for _, f := range []struct {
		path string
		data []byte
	}{{d.Path, []byte(rendered)}, {companion, next.JSON()}} {
		if now, err := os.ReadFile(r.abs(f.path)); err == nil && string(now) == string(f.data) { // #nosec G304 -- a worktree file
			continue
		}
		if err := stateio.WriteFileDurable(r.abs(f.path), f.data); err != nil {
			return "", err
		}
	}
	return companion, nil
}
