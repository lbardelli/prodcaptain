package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/gitx/gittest"
)

// writeJSON writes v as JSON at path.
func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func head(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(gittest.Git(t, dir, "rev-parse", "HEAD"))
}

func commitAll(t *testing.T, dir, message string) string {
	t.Helper()
	gittest.Git(t, dir, "add", "-A")
	gittest.Git(t, dir, "commit", "-q", "-m", message)
	return head(t, dir)
}

// prodcaptain guard greenfield passes a valid selection record, and refuses
// every invalid one with the stop message, as greenfield-guard.sh does.
func TestGreenfieldGuard(t *testing.T) {
	t.Parallel()
	w, _ := gittest.Clone(t)
	start := head(t, w)
	gittest.Git(t, w, "commit", "-q", "--allow-empty", "-m", "later")
	profile := filepath.Join(t.TempDir(), "new-fixture.json")
	writeJSON(t, profile, map[string]any{"id": "new-fixture", "worktree": w, "lifecycle": "inception"})
	record := filepath.Join(w, ".factory", "inception", "selection.json")
	valid := map[string]any{"profile_id": "new-fixture", "worktree": w, "starting_commit": start,
		"mode": "greenfield", "approver": "operator", "decided_at": "2030-01-01T00:00:00Z"}
	stop := "no greenfield selection for new-fixture: run /project-intake --greenfield for a new project, or /onboard-project for an existing one"
	vars := map[string]string{"HOME": t.TempDir()}
	guard := func(args ...string) (int, string, string) {
		return invoke(t, "darwin", "arm64", vars, w, append([]string{"guard", "greenfield"}, args...)...)
	}
	with := func(change func(map[string]any)) {
		r := maps.Clone(valid)
		change(r)
		writeJSON(t, record, r)
	}
	refused := func(name, reason string) {
		t.Helper()
		code, stdout, stderr := guard(profile)
		if code != 1 || stdout != "" || !strings.Contains(stderr, stop+"; greenfield guard: ") || !strings.Contains(stderr, reason) {
			t.Errorf("%s: exit %d, %q, %q; want exit 1, the stop message and %q", name, code, stdout, stderr, reason)
		}
	}

	with(func(map[string]any) {})
	if code, stdout, stderr := guard(profile); code != 0 || stdout != "" || stderr != "" {
		t.Errorf("a valid record: exit %d, %q, %q; want exit 0 and no output", code, stdout, stderr)
	}
	// Run from a subfolder, the record is looked for there: the skills run the
	// guard from the worktree root.
	if code, _, _ := invoke(t, "darwin", "arm64", vars, filepath.Join(w, ".factory"), "guard", "greenfield", profile); code != 1 {
		t.Errorf("from a subfolder: exit %d; want 1", code)
	}
	code, stdout, _ := guard(profile, "--json")
	if d := decode(t, stdout); code != 0 || d.Error != nil {
		t.Errorf("a valid record, --json: exit %d, %s", code, stdout)
	}

	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	refused("a missing record", "no .factory/inception/selection.json")
	for _, k := range []string{"profile_id", "worktree", "starting_commit", "mode", "approver", "decided_at"} {
		with(func(r map[string]any) { delete(r, k) })
		refused("a record without "+k, "is not a record with every field")
		with(func(r map[string]any) { r[k] = " \t" })
		refused("a blank "+k, "is not a record with every field")
	}
	if err := os.WriteFile(record, []byte(`{"mode": "greenfield"} {}`), 0o644); err != nil {
		t.Fatal(err)
	}
	refused("two documents", "is not a record with every field")
	with(func(r map[string]any) { r["mode"] = "onboarding" })
	refused("a wrong mode", "mode is not greenfield")
	with(func(r map[string]any) { r["profile_id"] = "another" })
	refused("a wrong profile ID", "the record is for another profile")
	with(func(r map[string]any) { r["worktree"] = "/elsewhere" })
	refused("a wrong worktree", "the record is for another worktree")
	with(func(r map[string]any) { r["starting_commit"] = "HEAD" })
	refused("a starting commit given as a name", "starting_commit is not a full commit ID")
	side := strings.TrimSpace(gittest.Git(t, w, "commit-tree", "-m", "side", "HEAD^{tree}"))
	with(func(r map[string]any) { r["starting_commit"] = side })
	refused("a starting commit outside HEAD", "starting commit is not an ancestor of HEAD")

	with(func(map[string]any) {})
	refused2 := func(name string, args ...string) {
		t.Helper()
		if code, _, stderr := guard(args...); code != 1 || !strings.Contains(stderr, "no greenfield selection for") {
			t.Errorf("%s: exit %d, %q; want exit 1 and the stop message", name, code, stderr)
		}
	}
	refused2("a missing profile file", filepath.Join(t.TempDir(), "absent.json"))
	if code, _, stderr := guard(); code != 1 || !strings.Contains(stderr, KindInvalidInput) {
		t.Errorf("no profile: exit %d, %q; want exit 1 and the usage", code, stderr)
	}
	code, stdout, _ = guard(filepath.Join(t.TempDir(), "absent.json"), "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindGreenfieldRefused || !strings.Contains(string(d.Error.Detail), `"reason":"no profile file given"`) {
		t.Errorf("a missing profile, --json: exit %d, %s; want %s with its reason", code, stdout, KindGreenfieldRefused)
	}
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func blobSHA(t *testing.T, dir, rev, path string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(gittest.Git(t, dir, "cat-file", "blob", rev+":"+path)))
	return hex.EncodeToString(sum[:])
}

// approvalWorld is a consumer repository with mapped contract documents, its
// profile in the earlier format and an approval record, as verify-approval.sh's tests
// have them.
type approvalWorld struct {
	w, profile, record string
	assessed           string
	vars               map[string]string
	docs               []map[string]any // the profile's mapping
}

func newApprovalWorld(t *testing.T) *approvalWorld {
	t.Helper()
	w, _ := gittest.Clone(t)
	writeFiles(t, w, map[string]string{
		"docs/brief.md":        "# Brief\n\n## Users & goals (v1)\n\n## Twice\n\n## Twice\n\n## Marked {#marked}\n\n```\n## Fenced\n```\n",
		"docs/architecture.md": "# Architecture\n",
		"docs/adr/ADR-001.md":  "# ADR 1\n",
	})
	dir := t.TempDir()
	a := &approvalWorld{w: w, profile: filepath.Join(dir, "fx.json"), record: filepath.Join(dir, "approval.json"),
		assessed: commitAll(t, w, "docs"), vars: map[string]string{"HOME": t.TempDir()},
		docs: []map[string]any{
			{"role": "brief", "path": "docs/brief.md", "section": "users--goals-v1"},
			{"role": "architecture", "path": "docs/architecture.md"},
			{"role": "adr_dir", "path": "docs/adr/"},
		}}
	a.writeProfile(t, nil)
	return a
}

// writeProfile writes the profile with the mapping, changed by change.
func (a *approvalWorld) writeProfile(t *testing.T, change func([]map[string]any)) {
	t.Helper()
	docs := make([]map[string]any, len(a.docs))
	for i, d := range a.docs {
		docs[i] = maps.Clone(d)
	}
	if change != nil {
		change(docs)
	}
	writeJSON(t, a.profile, map[string]any{"id": "fx", "worktree": a.w, "lifecycle": "inception",
		"context": map[string]any{"docs": docs}, "github": map[string]any{"repo": "owner/repo", "base_branch": "main"}})
}

// writeRecord writes a reused-baseline record of the documents at reviewed,
// changed by change.
func (a *approvalWorld) writeRecord(t *testing.T, reviewed string, change func(map[string]any)) {
	t.Helper()
	r := map[string]any{"repo": "owner/repo", "base_branch": "main", "assessed_base_sha": reviewed, "reviewed_sha": reviewed,
		"decision": "approve", "approver": "operator", "decided_at": "2030-01-01T00:00:00Z", "pr_url": nil, "merge_sha": nil,
		"docs": []map[string]any{
			{"role": "brief", "path": "docs/brief.md", "section": "users--goals-v1", "sha256": blobSHA(t, a.w, reviewed, "docs/brief.md")},
			{"role": "architecture", "path": "docs/architecture.md", "section": nil, "sha256": blobSHA(t, a.w, reviewed, "docs/architecture.md")},
			{"role": "adr_dir", "path": "docs/adr/", "section": nil, "sha256": nil},
		}}
	if change != nil {
		change(r)
	}
	writeJSON(t, a.record, r)
}

func (a *approvalWorld) verify(t *testing.T, base string) (int, string, string) {
	t.Helper()
	return invoke(t, "darwin", "arm64", a.vars, a.w, "onboarding", "verify-approval", a.record, a.profile, base)
}

func (a *approvalWorld) passes(t *testing.T, base, name string) string {
	t.Helper()
	code, stdout, stderr := a.verify(t, base)
	if code != 0 || !strings.Contains(stdout, "verified: 3 documents at base "+base) {
		t.Errorf("%s: exit %d, %q, %q; want exit 0 and verified", name, code, stdout, stderr)
	}
	return stdout
}

func (a *approvalWorld) fails(t *testing.T, base, name, want string) string {
	t.Helper()
	code, stdout, stderr := a.verify(t, base)
	if code != 1 || !strings.Contains(stderr, want) || !strings.Contains(stderr, KindApprovalNotVerified) {
		t.Errorf("%s: exit %d, %q, %q; want exit 1 and %q", name, code, stdout, stderr, want)
	}
	return stderr
}

func (a *approvalWorld) reset(t *testing.T, rev string) {
	t.Helper()
	gittest.Git(t, a.w, "reset", "-q", "--hard", rev)
	gittest.Git(t, a.w, "clean", "-qfd")
}

// prodcaptain onboarding verify-approval passes matching evidence, a squash
// merge and a base that advanced with unchanged documents included, and fails
// every invalid record, revision, section and local checkout, as
// verify-approval.sh does.
func TestVerifyApproval(t *testing.T) {
	t.Parallel()
	a := newApprovalWorld(t)
	assessed := a.assessed
	set := func(key string, value any) func(map[string]any) {
		return func(r map[string]any) { r[key] = value }
	}
	doc := func(i int, key string, value any) func(map[string]any) {
		return func(r map[string]any) { r["docs"].([]map[string]any)[i][key] = value }
	}

	a.writeRecord(t, assessed, nil)
	a.passes(t, assessed, "matching hashes")
	code, stdout, _ := invoke(t, "darwin", "arm64", a.vars, a.w, "onboarding", "verify-approval", a.record, a.profile, assessed, "--json")
	if d := decode(t, stdout); code != 0 || d.Error != nil || !strings.Contains(string(d.Result), `"verified":true`) {
		t.Errorf("--json: exit %d, %s; want a verified result", code, stdout)
	}

	// The record against the profile.
	a.writeRecord(t, assessed, set("repo", "owner/other"))
	a.fails(t, assessed, "another repo", "approval: the record's repo differs")
	a.writeRecord(t, assessed, set("base_branch", "release"))
	a.fails(t, assessed, "another base branch", "base_branch differs")
	a.writeRecord(t, assessed, func(r map[string]any) { r["docs"] = r["docs"].([]map[string]any)[:2] })
	a.fails(t, assessed, "a mapped role missing from docs[]", "does not cover exactly")
	a.writeRecord(t, assessed, set("decision", "reject"))
	a.fails(t, assessed, "a reject record", "invalid approval record")
	// Only merge_sha may be blank: the record's rules refuse a blank reviewed
	// revision before any commit is looked up.
	a.writeRecord(t, assessed, set("reviewed_sha", ""))
	a.fails(t, assessed, "a blank reviewed_sha", "$.reviewed_sha: must be a full git object ID")
	a.writeRecord(t, assessed, doc(0, "sha256", strings.Repeat("0", 64)))
	// Reviewed and base are one commit here: one line for the one failure.
	if stderr := a.fails(t, assessed, "a wrong hash", "hash differs"); strings.Count(stderr, "hash differs") != 1 {
		t.Errorf("coinciding revisions: the failure is repeated: %q", stderr)
	}

	// Sections.
	for _, c := range []struct{ anchor, want string }{
		{"marked", ""},
		{"absent", "no such section"},
		{"fenced", "no such section"},
		{"twice", "ambiguous section (2 matches)"},
		{"users-goals-v1", "no such section"}, // punctuation collapses to nothing, not to a hyphen
	} {
		a.writeProfile(t, func(d []map[string]any) { d[0]["section"] = c.anchor })
		a.writeRecord(t, assessed, doc(0, "section", c.anchor))
		if c.want == "" {
			a.passes(t, assessed, "the section "+c.anchor)
		} else {
			a.fails(t, assessed, "the section "+c.anchor, c.want)
		}
	}
	a.writeProfile(t, nil)

	// Missing paths and directory roles.
	for _, c := range []struct {
		i          int
		path, want string
	}{
		{1, "docs/absent.md", "found missing"},
		{2, "docs/architecture.md", "expected a tree, found blob"},
	} {
		a.writeProfile(t, func(d []map[string]any) { d[c.i]["path"] = c.path })
		a.writeRecord(t, assessed, doc(c.i, "path", c.path))
		a.fails(t, assessed, c.path, c.want)
	}
	// An ADR folder no revision holds is no ADR yet, as in every other check
	// of the mapped documents (#191).
	a.writeProfile(t, func(d []map[string]any) { d[2]["path"] = "docs/decisions/" })
	a.writeRecord(t, assessed, doc(2, "path", "docs/decisions/"))
	a.passes(t, assessed, "an ADR folder no revision holds")
	a.writeProfile(t, nil)

	// The base moves.
	writeFiles(t, a.w, map[string]string{"code.txt": "code\n"})
	advanced := commitAll(t, a.w, "code")
	a.writeRecord(t, assessed, nil)
	if out := a.passes(t, advanced, "an advanced base with unchanged documents"); !strings.Contains(out, "base moved since the assessment") || !strings.Contains(out, " code\n") {
		t.Errorf("an advanced base: %q; want the commits since the assessment", out)
	}
	writeFiles(t, a.w, map[string]string{"docs/architecture.md": "# Architecture\nchanged\n"})
	a.fails(t, commitAll(t, a.w, "change"), "a document changed at base", "hash differs")
	a.reset(t, advanced)
	writeFiles(t, a.w, map[string]string{"docs/adr/ADR-002.md": "# ADR 2\n"})
	a.fails(t, commitAll(t, a.w, "adr"), "an adr_dir tree changed at base", "the directory differs")
	a.reset(t, advanced)
	// The reviewed folder gone at base is no "no ADR yet": it changed.
	gittest.Git(t, a.w, "rm", "-q", "-r", "docs/adr")
	a.fails(t, commitAll(t, a.w, "no adr"), "an adr_dir removed at base", "expected a tree, found missing")
	a.reset(t, advanced)
	a.writeRecord(t, advanced, nil)
	a.fails(t, assessed, "a base rolled back below the assessed SHA", "not an ancestor of base")

	// The local checkout.
	a.writeRecord(t, assessed, nil)
	writeFiles(t, a.w, map[string]string{"docs/architecture.md": "# Architecture\nedit\n"})
	a.fails(t, advanced, "a local edit after activation", "checkout: docs/architecture.md: the bytes")
	a.reset(t, advanced)
	writeFiles(t, a.w, map[string]string{"docs/adr/draft.md": "draft\n"})
	a.fails(t, advanced, "an uncommitted change to an approved path", "checkout: docs/adr/: uncommitted changes")
	a.reset(t, advanced)
	adr := filepath.Join(a.w, "docs", "adr", "ADR-001.md")
	gittest.Git(t, a.w, "update-index", "--skip-worktree", "docs/adr/ADR-001.md")
	if err := os.Remove(adr); err != nil {
		t.Fatal(err)
	}
	a.fails(t, advanced, "a skip-worktree ADR absent from disk", "ADR-001.md: missing from")
	writeFiles(t, a.w, map[string]string{"docs/adr/ADR-001.md": "edit\n"})
	a.fails(t, advanced, "a skip-worktree ADR edited on disk", "ADR-001.md: missing from")
	gittest.Git(t, a.w, "update-index", "--no-skip-worktree", "docs/adr/ADR-001.md")
	a.reset(t, advanced)
	gittest.Git(t, a.w, "update-index", "--assume-unchanged", "docs/adr/ADR-001.md")
	same := filepath.Join(t.TempDir(), "same.md")
	writeFiles(t, filepath.Dir(same), map[string]string{"same.md": "# ADR 1\n"})
	if err := os.Remove(adr); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(same, adr); err != nil {
		t.Fatal(err)
	}
	a.fails(t, advanced, "an ADR replaced by a symlink to the same bytes", "ADR-001.md: missing from")
	gittest.Git(t, a.w, "update-index", "--no-assume-unchanged", "docs/adr/ADR-001.md")
	a.reset(t, advanced)
	writeFiles(t, a.w, map[string]string{"docs/adr/ADR-002 \"Design\" a\\b.md": "# quoted\n"})
	if err := os.Symlink("ADR-001.md", filepath.Join(a.w, "docs", "adr", "latest.md")); err != nil {
		t.Fatal(err)
	}
	named := commitAll(t, a.w, "names")
	a.writeRecord(t, named, nil)
	a.passes(t, named, "a quoted ADR name and a committed ADR symlink")
	gittest.Git(t, a.w, "update-index", "--assume-unchanged", "docs/adr/latest.md")
	latest := filepath.Join(a.w, "docs", "adr", "latest.md")
	if err := os.Remove(latest); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("ADR-009.md", latest); err != nil {
		t.Fatal(err)
	}
	a.fails(t, named, "a retargeted ADR symlink", "latest.md: missing from")
	gittest.Git(t, a.w, "update-index", "--no-assume-unchanged", "docs/adr/latest.md")
	a.reset(t, advanced)
	a.writeRecord(t, assessed, nil)
	gittest.Git(t, a.w, "switch", "-q", "-c", "divergent")
	writeFiles(t, a.w, map[string]string{"docs/adr/ADR-009.md": "# local\n"})
	commitAll(t, a.w, "divergent")
	a.fails(t, advanced, "a clean divergent commit with another adr_dir tree", "holds a different directory")
	gittest.Git(t, a.w, "switch", "-q", "main")
	gittest.Git(t, a.w, "config", "core.autocrlf", "true")
	if err := os.Remove(filepath.Join(a.w, "docs", "architecture.md")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, a.w, "checkout", "-q", "--", "docs/architecture.md")
	if stderr := a.fails(t, advanced, "EOL conversion in the checkout", "checkout: docs/architecture.md: the bytes"); strings.Contains(stderr, "approval: ") {
		t.Errorf("EOL conversion reported as an approval failure: %q", stderr)
	}
	gittest.Git(t, a.w, "config", "--unset", "core.autocrlf")
	if err := os.Remove(filepath.Join(a.w, "docs", "architecture.md")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, a.w, "checkout", "-q", "--", "docs/architecture.md")

	// A docs PR, squash merged: the reviewed head is not an ancestor of the
	// base.
	gittest.Git(t, a.w, "switch", "-q", "-c", "docs-pr")
	writeFiles(t, a.w, map[string]string{"docs/architecture.md": "# Architecture\napproved\n"})
	reviewed := commitAll(t, a.w, "approved")
	gittest.Git(t, a.w, "switch", "-q", "main")
	gittest.Git(t, a.w, "merge", "-q", "--squash", "docs-pr")
	merged := commitAll(t, a.w, "squash")
	prRecord := func(merge any) func(map[string]any) {
		return func(r map[string]any) {
			r["assessed_base_sha"], r["pr_url"], r["merge_sha"] = advanced, "https://github.com/owner/repo/pull/1", merge
		}
	}
	a.writeRecord(t, reviewed, prRecord(merged))
	a.passes(t, merged, "a squash merge")
	a.writeRecord(t, reviewed, prRecord(nil))
	a.fails(t, merged, "a PR without a merge SHA", "no merge_sha")
	a.writeRecord(t, reviewed, prRecord(reviewed))
	a.fails(t, merged, "a merge outside base history", "not reachable from base")

	// The merge changed the approved bytes, though the base later restores
	// them.
	a.reset(t, advanced)
	writeFiles(t, a.w, map[string]string{"docs/architecture.md": "# Architecture\ntampered\n"})
	badMerge := commitAll(t, a.w, "tampered")
	gittest.Git(t, a.w, "checkout", "-q", reviewed, "--", "docs/architecture.md")
	restored := commitAll(t, a.w, "restored")
	a.writeRecord(t, reviewed, prRecord(badMerge))
	a.fails(t, restored, "changes at merge", "at "+badMerge+": hash differs")

	a.fails(t, "HEAD", "a base given as a name", "base must be a full commit ID")
	if code, _, stderr := invoke(t, "darwin", "arm64", a.vars, a.w, "onboarding", "verify-approval", a.record, a.profile); code != 2 || !strings.Contains(stderr, "usage:") {
		t.Errorf("two arguments: exit %d, %q; want exit 2 and the usage", code, stderr)
	}
}

// prodcaptain onboarding check-citations reads the committed bytes of the files
// a docs PR changes, only those, and prints each reference into the ignored
// onboarding run folder as path:line, as check-citations.sh does.
func TestCheckCitations(t *testing.T) {
	t.Parallel()
	w, _ := gittest.Clone(t)
	vars := map[string]string{"HOME": t.TempDir()}
	writeFiles(t, w, map[string]string{"docs/brief.md": "# Brief\nOld: .factory/onboarding/r0/assessment.md\n", "docs/architecture.md": "# Architecture\n"})
	before := commitAll(t, w, "legacy")
	writeFiles(t, w, map[string]string{"docs/architecture.md": "# Architecture\n\nReport: .factory/onboarding/r1/security.md\n"})
	bare := commitAll(t, w, "bare reference")
	// From a subfolder of the checkout, as the paths are the repository's.
	cites := func(base, head string) (int, string, string) {
		return invoke(t, "darwin", "arm64", vars, filepath.Join(w, "docs"), "onboarding", "check-citations", base, head)
	}
	code, stdout, stderr := cites(before, bare)
	if code != 1 || stdout != "docs/architecture.md:3\n" || !strings.Contains(stderr, KindCitationsFound) {
		t.Errorf("a bare Report path: exit %d, %q, %q; want exit 1 and only docs/architecture.md:3", code, stdout, stderr)
	}
	writeFiles(t, w, map[string]string{"docs/architecture.md": "# Architecture\n\nReport: local evidence, not committed: onboarding run r1, security.md\n"})
	marked := commitAll(t, w, "marked")
	if code, stdout, _ := cites(before, marked); code != 0 || stdout != "" {
		t.Errorf("the marked form: exit %d, %q; want exit 0 and no output", code, stdout)
	}
	writeFiles(t, w, map[string]string{"docs/architecture.md": "# Architecture\n.factory/onboarding/r1/x\n"})
	if code, _, _ := cites(before, marked); code != 0 {
		t.Errorf("an uncommitted line: exit %d; want 0, as it is not part of the head", code)
	}
	if code, _, stderr := cites(before, strings.Repeat("0", 40)); code != 2 || !strings.Contains(stderr, "missing commit") {
		t.Errorf("a missing head: exit %d, %q; want exit 2", code, stderr)
	}
	if code, _, stderr := cites(bare, bare); code != 2 || !strings.Contains(stderr, "no changed files") {
		t.Errorf("a head with no changes: exit %d, %q; want exit 2", code, stderr)
	}
	code, stdout, _ = invoke(t, "darwin", "arm64", vars, w, "onboarding", "check-citations", before, bare, "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || string(d.Error.Detail) != `{"hits":[{"path":"docs/architecture.md","line":3}]}` {
		t.Errorf("--json: exit %d, %s; want the hit", code, stdout)
	}
	if code, _, _ := invoke(t, "darwin", "arm64", vars, w, "onboarding", "check-citations", before); code != 2 {
		t.Errorf("one argument: exit %d; want 2", code)
	}
	// A submodule the PR adds is passed over, as git grep does, unrecursed:
	// its commit is in the submodule's own repository, not this one.
	gittest.Git(t, w, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",vendor/sub")
	gittest.Git(t, w, "commit", "-q", "-m", "submodule")
	if code, stdout, stderr := cites(before, head(t, w)); code != 0 || stdout != "" {
		t.Errorf("a changed submodule: exit %d, %q, %q; want exit 0 and no output", code, stdout, stderr)
	}
}
