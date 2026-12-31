package onboarding

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"prodcaptain/internal/gitx"
	"prodcaptain/internal/gitx/gittest"
)

// #191: the files a setup run leaves uncommitted are recorded once, as it
// left them; each is then pending until origin's base branch holds it as
// recorded: uncommitted as recorded, uncommitted with other content,
// committed but not on origin's base branch, or gone with nothing to save.
func TestPendingOfTheRecordedFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	worktree, _ := gittest.Clone(t)
	git := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}
	runDir := t.TempDir()
	// main held, before the run, the content the run gives this file back.
	restored := filepath.Join(worktree, "docs/restored.md")
	for _, text := range []string{"# restored\n", "# newer\n"} {
		writeFile(t, restored, text)
		gittest.Git(t, worktree, "add", "docs/restored.md")
		commitAt(t, worktree, text, time.Now().Add(-2*time.Hour))
	}
	gittest.Git(t, worktree, "push", "-q", "origin", "main")
	writeFile(t, restored, "# restored\n")
	for _, p := range []string{"docs/kept.md", "docs/edited.md", "docs/committed.md", "docs/discarded.md", "docs/merged.md"} {
		writeFile(t, filepath.Join(worktree, p), "# "+p+"\n")
	}
	f, err := recordFiles(ctx, git, runDir, "run-1", "onboard-project", "main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"docs/committed.md", "docs/discarded.md", "docs/edited.md", "docs/kept.md", "docs/merged.md", "docs/restored.md"}; !slices.Equal(f.Paths(), want) {
		t.Fatalf("recorded %v; want %v", f.Paths(), want)
	}
	// The record is written once: a later call keeps it.
	writeFile(t, filepath.Join(worktree, "docs/later.md"), "later\n")
	if again, err := recordFiles(ctx, git, runDir, "run-1", "onboard-project", "main"); err != nil || !slices.Equal(again.Paths(), f.Paths()) {
		t.Fatalf("recorded again %v, %v; want the first record kept", again.Paths(), err)
	}
	if err := os.Remove(filepath.Join(worktree, "docs/later.md")); err != nil {
		t.Fatal(err)
	}

	gittest.Git(t, worktree, "add", "docs/merged.md")
	gittest.Git(t, worktree, "commit", "-q", "-m", "merged")
	gittest.Git(t, worktree, "push", "-q", "origin", "main")
	gittest.Git(t, worktree, "add", "docs/committed.md")
	gittest.Git(t, worktree, "commit", "-q", "-m", "committed, not pushed")
	writeFile(t, filepath.Join(worktree, "docs/edited.md"), "edited since\n")
	writeFile(t, restored, "edited since\n")
	if err := os.Remove(filepath.Join(worktree, "docs/discarded.md")); err != nil {
		t.Fatal(err)
	}
	p, err := PendingOf(ctx, git, f)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{strings.Join(p.Uncommitted, ","), strings.Join(p.Changed, ","), strings.Join(p.Unmerged, ","), strings.Join(p.Gone, ",")}
	if want := []string{"docs/kept.md", "docs/edited.md,docs/restored.md", "docs/committed.md", "docs/discarded.md"}; !slices.Equal(got, want) {
		t.Errorf("pending (uncommitted, changed, unmerged, gone) = %q; want %q", got, want)
	}
	if p.Saved() {
		t.Error("Saved() with files pending; want false")
	}
	if p, err := PendingOf(ctx, git, Files{V: 1, BaseBranch: "main", Files: []File{f.Files[4]}}); err != nil || !p.Saved() {
		t.Errorf("the merged file alone: %+v, %v; want it saved", p, err)
	}
	// Merged, then changed on main, and edited here: a later edit of a saved
	// file, not one the run still has to save.
	writeFile(t, filepath.Join(worktree, "docs/merged.md"), "a later revision\n")
	gittest.Git(t, worktree, "commit", "-q", "-m", "a later revision", "--", "docs/merged.md")
	gittest.Git(t, worktree, "push", "-q", "origin", "main")
	writeFile(t, filepath.Join(worktree, "docs/merged.md"), "edited again\n")
	// A run of an older build recorded no commit: the time of its record tells
	// what main got since.
	old := f
	old.BaseCommit = ""
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(runDir, Dir, FilesFile), string(data))
	then := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(runDir, Dir, FilesFile), then, then); err != nil {
		t.Fatal(err)
	}
	old, ok, err := ReadFiles(runDir)
	if err != nil || !ok {
		t.Fatalf("the older record: %v, %v", ok, err)
	}
	for name, f := range map[string]Files{"with its commit": f, "of an older build": old} {
		p, err := PendingOf(ctx, git, f)
		if err != nil || slices.Contains(p.Changed, "docs/merged.md") || !slices.Contains(p.Changed, "docs/restored.md") {
			t.Errorf("a record %s: %+v, %v; want the merged file, edited since, saved, and the restored one, edited, still changed", name, p, err)
		}
	}
}

// What main got since the run saved the file, edited since, or not: a merge
// that brought the run's version did; a commit that dropped it, which main
// held before the run, didn't, nor did a merge that left it out.
func TestPendingOfAnEditedFileMainChanged(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before bool // main held the run's version before the run
		since  func(t *testing.T, w string)
		saved  bool
	}{
		"dropped": {before: true, since: func(t *testing.T, w string) {
			gittest.Git(t, w, "rm", "-q", "docs/brief.md")
			gittest.Git(t, w, "commit", "-q", "-m", "drop it")
		}},
		"merged, then changed": {saved: true, since: func(t *testing.T, w string) {
			side(t, w)
			gittest.Git(t, w, "merge", "-q", "--no-ff", "-m", "merge", "side")
			writeFile(t, filepath.Join(w, "docs", "brief.md"), "later\n")
			gittest.Git(t, w, "commit", "-q", "-am", "later")
		}},
		"left out of a merge": {since: func(t *testing.T, w string) {
			side(t, w)
			gittest.Git(t, w, "merge", "-q", "--no-ff", "-s", "ours", "-m", "merge", "side")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			worktree, remote := gittest.Clone(t)
			// main moves in a checkout of its own.
			other := filepath.Join(t.TempDir(), "other")
			gittest.Git(t, "", "clone", "-q", remote, other)
			if tt.before {
				writeFile(t, filepath.Join(other, "docs", "brief.md"), "# Brief\n")
				gittest.Git(t, other, "add", "docs")
				gittest.Git(t, other, "commit", "-q", "-m", "brief")
				gittest.Git(t, other, "push", "-q", "origin", "main")
				gittest.Git(t, worktree, "fetch", "-q", "origin")
			}
			git := gitx.Repo{Dir: worktree, Env: gittest.Env(os.Environ())}
			file := filepath.Join(worktree, "docs", "brief.md")
			writeFile(t, file, "# Brief\n")
			f, err := recordFiles(ctx, git, t.TempDir(), "run-1", "onboard-project", "main")
			if err != nil {
				t.Fatal(err)
			}
			tt.since(t, other)
			gittest.Git(t, other, "push", "-q", "origin", "main")
			gittest.Git(t, worktree, "fetch", "-q", "origin")
			writeFile(t, file, "edited since\n")
			if p, err := PendingOf(ctx, git, f); err != nil || p.Saved() != tt.saved || !tt.saved && !slices.Equal(p.Changed, []string{"docs/brief.md"}) {
				t.Errorf("pending: %+v, %v; want docs/brief.md saved %v, else changed", p, err, tt.saved)
			}
		})
	}
}

// side makes the branch side off main in worktree, with the run's docs/brief.md.
func side(t *testing.T, worktree string) {
	t.Helper()
	gittest.Git(t, worktree, "switch", "-q", "-c", "side")
	writeFile(t, filepath.Join(worktree, "docs", "brief.md"), "# Brief\n")
	gittest.Git(t, worktree, "add", "docs")
	gittest.Git(t, worktree, "commit", "-q", "-m", "brief")
	gittest.Git(t, worktree, "switch", "-q", "main")
}

// A New project run records its files, so it goes on to release its claim, in
// a checkout that never fetched the base branch.
func TestFilesWithNoTrackingRef(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "active", nil)
	gittest.Git(t, f.worktree, "update-ref", "-d", "refs/remotes/origin/main")
	writeFile(t, filepath.Join(f.worktree, "docs", "brief.md"), "# Brief\n")
	if err := os.Remove(filepath.Join(f.worktree, "README.md")); err != nil { // a file the run deleted
		t.Fatal(err)
	}
	f.ok(t, FilesName)
	got, ok, err := ReadFiles(f.runDir)
	if err != nil || !ok || !slices.Equal(got.Paths(), []string{"README.md", "docs/brief.md"}) || got.BaseCommit != "" {
		t.Fatalf("recorded %+v, %v, %v; want README.md, docs/brief.md, and no base commit", got, ok, err)
	}
	git := gitx.Repo{Dir: f.worktree, Env: gittest.Env(os.Environ())}
	if p, err := PendingOf(context.Background(), git, got); err != nil || !p.Unfetched || !slices.Equal(p.Uncommitted, got.Paths()) {
		t.Errorf("pending before a fetch: %+v, %v; want docs/brief.md uncommitted, and main unfetched", p, err)
	}
	// The record's content is in git, so an edited file, and one that is back,
	// can be put back as the run left them.
	writeFile(t, filepath.Join(f.worktree, "docs", "brief.md"), "edited\n")
	writeFile(t, filepath.Join(f.worktree, "README.md"), "back\n")
	command, lost, _ := got.PutBack(context.Background(), git, got.Paths())
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = f.worktree
	if out, err := cmd.CombinedOutput(); err != nil || len(lost) > 0 {
		t.Fatalf("%s: %v, lost %q\n%s", command, err, lost, out)
	}
	// Fetched later, the file is pending as any other.
	gittest.Git(t, f.worktree, "fetch", "-q", "origin", "+refs/heads/main:refs/remotes/origin/main")
	if p, err := PendingOf(context.Background(), git, got); err != nil || p.Unfetched || !slices.Equal(p.Uncommitted, got.Paths()) {
		t.Errorf("pending: %+v, %v; want docs/brief.md uncommitted", p, err)
	}
}

// onboarding.save keeps the captures of v1.0.0, which a snapshot of that
// release gives deliver.branch: carry separated by commas, and no files.
// onboarding.save@2 gives deliver.branch@2 a JSON array, a path with a comma
// included, and every recorded file with its blob.
func TestSaveCaptures(t *testing.T) {
	t.Parallel()
	f := Files{RunID: "run-1", Workflow: "onboard-project", BaseBranch: "main",
		Files: []File{{Path: "docs/brief.md", Blob: "b1"}, {Path: "docs/a, b.md", Blob: "b2"}, {Path: "README.md"}}}
	p := Pending{Uncommitted: []string{"docs/brief.md", "README.md"}}
	legacy, err := saveCaptures(f, p, "s", false)
	if _, files := legacy["files"]; err != nil || legacy["carry"] != "docs/brief.md,README.md" || files || legacy["branch"] != "docs/contracts-run-1" {
		t.Errorf("onboarding.save: %v, %v; want carry separated by commas, and no files", legacy, err)
	}
	p.Uncommitted = []string{"docs/a, b.md", "README.md"}
	listed, err := saveCaptures(f, p, "s", true)
	if err != nil || listed["carry"] != `["docs/a, b.md","README.md"]` || listed["files"] != `{"README.md":"","docs/a, b.md":"b2","docs/brief.md":"b1"}` {
		t.Errorf("onboarding.save@2: %v, %v; want carry and files as JSON", listed, err)
	}
}

// commitAt commits what is staged in worktree as of at.
func commitAt(t *testing.T, worktree, message string, at time.Time) {
	t.Helper()
	cmd := exec.Command("git", "commit", "-q", "-m", message)
	cmd.Dir, cmd.Env = worktree, append(gittest.Env(os.Environ()), "GIT_COMMITTER_DATE="+at.Format(time.RFC3339))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
}

// #191: Save the contracts comes first while a file is uncommitted, its pull
// request once they are committed, and neither once they are saved; Develop
// issue and Feature intake say they wait for it. Applied again to actions it
// returned, as to those onboarding.finish recorded, it gives the same.
func TestSaveActions(t *testing.T) {
	t.Parallel()
	f := Files{V: 1, RunID: "run-1", Workflow: "onboard-project", BaseBranch: "main"}
	base := []Action{
		{ID: "handoff", Label: "Develop issue #9", Workflow: DevelopIssue, Why: "The issue you chose."},
		{ID: "doc-triage", Label: "Doc triage", Workflow: DocTriage, Why: "Stale."},
	}
	ids := func(actions []Action) []string {
		var out []string
		for _, a := range actions {
			out = append(out, a.ID+" "+a.Workflow+" "+a.URL+" | "+a.Why)
		}
		return out
	}
	unsaved := SaveActions(base, f, Pending{Uncommitted: []string{"docs/brief.md", "docs/journeys.md"}}, nil)
	if len(unsaved) != 3 || unsaved[0].Workflow != SaveWorkflow || unsaved[0].Values["run"] != "run-1" ||
		!strings.Contains(unsaved[0].Why, "Onboarding wrote 2 files, left uncommitted: docs/brief.md, docs/journeys.md.") ||
		!strings.Contains(unsaved[0].Why, "`git add -- docs/brief.md docs/journeys.md`") || strings.Contains(unsaved[0].Why, "stash") ||
		unsaved[1].Why != "The issue you chose. It waits for the contracts to be saved: Save the contracts first." || unsaved[2].Why != "Stale." {
		t.Errorf("unsaved:\n%s\nwant Save the contracts first, and Develop issue waiting for it", strings.Join(ids(unsaved), "\n"))
	}
	// A file edited since the run wrote it: Save the contracts would refuse
	// it, so it stays first, with the reason, but starts nothing (R1-3).
	changed := SaveActions(base, f, Pending{Uncommitted: []string{"docs/brief.md"}, Changed: []string{"docs/journeys.md"}}, nil)
	if changed[0].ID != SaveID || changed[0].Workflow != "" || len(changed[0].Values) != 0 ||
		!strings.Contains(changed[0].Why, "docs/journeys.md changed since the run wrote them, so Save the contracts refuses them") {
		t.Errorf("a changed file:\n%s\nwant Save the contracts first, with no run to start", strings.Join(ids(changed), "\n"))
	}
	if again := SaveActions(unsaved, f, Pending{Uncommitted: []string{"docs/brief.md", "docs/journeys.md"}}, nil); !slices.Equal(ids(again), ids(unsaved)) {
		t.Errorf("applied again:\n%s\nwant the same", strings.Join(ids(again), "\n"))
	}
	saved := &Saved{V: 1, RunID: "run-2", Branch: "docs/contracts-run-1", URL: "https://github.com/o/r/pull/12"}
	merge := SaveActions(unsaved, f, Pending{Unmerged: []string{"docs/brief.md"}}, saved)
	if merge[0].ID != SaveID || merge[0].Workflow != "" || merge[0].URL != saved.URL || merge[0].Label != "Merge the contracts' pull request" ||
		merge[1].Why != "The issue you chose. It waits for the contracts to be saved: Merge the contracts' pull request first." {
		t.Errorf("unmerged:\n%s\nwant the pull request first", strings.Join(ids(merge), "\n"))
	}
	if done := SaveActions(merge, f, Pending{}, saved); !slices.Equal(ids(done), ids(base)) {
		t.Errorf("saved:\n%s\nwant the actions as they were:\n%s", strings.Join(ids(done), "\n"), strings.Join(ids(base), "\n"))
	}
	if inception := SaveActions(nil, Files{RunID: "run-3", Workflow: "project-inception", BaseBranch: "main"}, Pending{Uncommitted: []string{"docs/brief.md"}}, nil); len(inception) != 1 ||
		!strings.HasPrefix(inception[0].Why, "New project wrote 1 file, left uncommitted: docs/brief.md.") {
		t.Errorf("New project: %+v; want Save the contracts alone", inception)
	}
	// #66: a Feature intake run's documents, a research-only one's included,
	// get the same action, and it says the delivery of its issues waits.
	intake := SaveActions(nil, Files{RunID: "run-4", Workflow: FeatureIntake, BaseBranch: "main"}, Pending{Uncommitted: []string{"docs/x.research.md"}}, nil)
	if len(intake) != 1 || intake[0].Workflow != SaveWorkflow || intake[0].Values["run"] != "run-4" ||
		!strings.HasPrefix(intake[0].Why, "Feature intake wrote 1 file, left uncommitted: docs/x.research.md.") ||
		!strings.Contains(intake[0].Why, "the delivery of the issues a run published") {
		t.Errorf("Feature intake: %+v; want Save the contracts alone, naming the delivery", intake)
	}
}

// #198, J1b.8, J8.12: while the profile requires no check, Add a check comes
// before Develop issue, which says it waits for it; with no Develop issue it
// comes last. Once a check is required, it is gone, and Develop issue waits
// for nothing more. A second call replaces what the first added.
func TestCheckActions(t *testing.T) {
	t.Parallel()
	save := Action{ID: SaveID, Label: "Save the contracts", Workflow: SaveWorkflow}
	develop := Action{ID: "issue", Label: "Develop issue #9", Workflow: DevelopIssue, Why: "The issue you chose."}
	triage := Action{ID: "triage", Label: "Doc triage", Workflow: DocTriage}
	ids := func(actions []Action) []string {
		var out []string
		for _, a := range actions {
			out = append(out, a.ID)
		}
		return out
	}
	got := CheckActions([]Action{save, develop, triage}, true)
	if want := []string{SaveID, AddCheckID, "issue", "triage"}; !slices.Equal(ids(got), want) {
		t.Fatalf("with no required check: %v; want %v", ids(got), want)
	}
	if !strings.HasSuffix(got[2].Why, "It waits for a required check: Add a check first.") || !strings.Contains(got[1].Why, "prodcaptain profile add-check") {
		t.Errorf("with no required check: %+v; want Develop issue waiting for Add a check, which gives its command", got)
	}
	again := CheckActions(got, true)
	if !slices.Equal(ids(again), ids(got)) || strings.Count(again[2].Why, "waits for a required check") != 1 {
		t.Errorf("a second call: %+v; want the same actions, said once", again)
	}
	if done := CheckActions(got, false); !slices.Equal(ids(done), []string{SaveID, "issue", "triage"}) || done[1].Why != develop.Why {
		t.Errorf("with a required check: %+v; want no Add a check, and Develop issue as it was", done)
	}
	if last := CheckActions([]Action{save}, true); !slices.Equal(ids(last), []string{SaveID, AddCheckID}) {
		t.Errorf("with no Develop issue: %v; want Add a check last", ids(last))
	}
}
