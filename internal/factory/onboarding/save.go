package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// Saving the contracts (#191). A setup run, Onboard existing project or New
// project, leaves the documents it wrote uncommitted in the worktree, the
// contracts the operator approved among them: it commits nothing, and its
// gate approves each document by its sha256, which a commit keeps. When the
// run ends it records those files (FilesFile). Until origin's base branch
// holds them, saving them is the run's first next action, and the actions
// that need a clean checkout say they wait for it: save-contracts opens one
// pull request with exactly those files, and records it in the setup run's
// folder (SavedFile); or the operator commits them.
const (
	FilesName = "onboarding.files"
	SaveName  = "onboarding.save"
	// Save2Name is onboarding.save with carry a JSON array, and the files
	// capture, which deliver.branch@2 takes (#242).
	Save2Name = "onboarding.save@2"
	// VerifyName checks the tree a save commits against the setup run's record.
	VerifyName = "onboarding.verify"
	SavedName  = "onboarding.saved"
)

// The files of the setup run's onboarding folder that saving reads.
const (
	FilesFile = "files.json"
	SavedFile = "saved.json"
)

// SaveWorkflow is the workflow that saves a setup run's files in a pull
// request, and SaveID the ID of the next action that starts it, or that
// leads to its pull request.
const (
	SaveWorkflow = "save-contracts"
	SaveID       = "save"
)

// File is one file a setup run left uncommitted: its path in the worktree,
// and its sha256 and git blob as the run left it, both "" for a file it
// deleted.
type File struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Blob   string `json:"blob"`
}

// Files are the files a setup run left uncommitted when it ended, and the
// base branch they go to, with the commit origin's was at then: what it held
// before is older than the run. A run of an older build, or one in a checkout
// that never fetched the branch, recorded no commit, and ReadFiles gives the
// time of its record instead.
type Files struct {
	V          int    `json:"v"`
	RunID      string `json:"run_id"`
	Workflow   string `json:"workflow"`
	BaseBranch string `json:"base_branch"`
	BaseCommit string `json:"base_commit,omitempty"`
	Files      []File `json:"files"`

	at time.Time
}

// Blobs maps each file's path to its git blob, "" for one the run deleted.
func (f Files) Blobs() map[string]string {
	out := make(map[string]string, len(f.Files))
	for _, x := range f.Files {
		out[x.Path] = x.Blob
	}
	return out
}

// Paths are the files' paths.
func (f Files) Paths() []string {
	out := make([]string, 0, len(f.Files))
	for _, x := range f.Files {
		out = append(out, x.Path)
	}
	return out
}

// Saved is the pull request a save-contracts run opened with a setup run's
// files, which it records in the setup run's folder.
type Saved struct {
	V      int    `json:"v"`
	RunID  string `json:"run_id"`
	Branch string `json:"branch"`
	URL    string `json:"url"`
}

// ReadFiles reads the files a setup run recorded when it ended; ok is false
// when it recorded none, as a run of an older build.
func ReadFiles(runDir string) (Files, bool, error) {
	var f Files
	path := filepath.Join(runDir, Dir, FilesFile)
	ok, err := readJSON(path, &f)
	if err != nil || !ok {
		return f, ok, err
	}
	info, err := os.Stat(path) // written once, when the run ended
	if err != nil {
		return f, false, err
	}
	f.at = info.ModTime()
	return f, true, nil
}

// ReadSaved reads the pull request a save-contracts run opened with a setup
// run's files; ok is false when none did.
func ReadSaved(runDir string) (Saved, bool, error) {
	var s Saved
	ok, err := readJSON(filepath.Join(runDir, Dir, SavedFile), &s)
	return s, ok, err
}

// recordFiles records, once, the files the run leaves uncommitted in the
// worktree, every changed or untracked path git doesn't ignore: the run
// started in a clean worktree and held its claim since, so each is its own.
// A record already there is kept, so a resume, after the operator committed
// some of them, still names them all.
func recordFiles(ctx context.Context, git gitx.Repo, runDir, runID, workflow, base string) (Files, error) {
	if f, ok, err := ReadFiles(runDir); err != nil || ok {
		return f, err
	}
	paths, err := dirty(ctx, git, nil)
	if err != nil {
		return Files{}, err
	}
	commit, err := baseCommit(ctx, git, base)
	if err != nil {
		return Files{}, err
	}
	f := Files{V: 1, RunID: runID, Workflow: workflow, BaseBranch: base, BaseCommit: commit, Files: []File{}}
	for _, p := range paths {
		sum, blob, err := revision(ctx, git, p)
		if err != nil {
			return Files{}, err
		}
		if blob != "" {
			// Kept in git, uncommitted, so an edited file can be put back.
			if _, err := git.Run(ctx, "hash-object", "-w", "--no-filters", "--", p); err != nil {
				return Files{}, err
			}
		}
		f.Files = append(f.Files, File{Path: p, SHA256: sum, Blob: blob})
	}
	return f, stateio.WriteJSONDurable(filepath.Join(runDir, Dir, FilesFile), f)
}

// baseCommit is the commit origin's branch base is at, as git last fetched it;
// "" when it never did, for which --quiet exits 1.
func baseCommit(ctx context.Context, git gitx.Repo, base string) (string, error) {
	commit, err := git.Run(ctx, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base+"^{commit}")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return strings.TrimSpace(commit), err
}

// dirty are the changed or untracked paths of the worktree that git doesn't
// ignore, sorted; only those among paths when paths isn't nil.
func dirty(ctx context.Context, git gitx.Repo, paths []string) ([]string, error) {
	args := []string{"--no-optional-locks", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all"}
	if paths != nil {
		if len(paths) == 0 {
			return nil, nil
		}
		args = append(append(args, "--"), literal(paths)...)
	}
	out, err := git.Run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, entry := range strings.Split(out, "\x00") {
		// Each entry is "XY <path>".
		if len(entry) > 3 && !slices.Contains(found, entry[3:]) {
			found = append(found, entry[3:])
		}
	}
	slices.Sort(found)
	return found, nil
}

// Dirty are the changed or untracked paths of the worktree of git that git
// doesn't ignore, sorted.
func Dirty(ctx context.Context, git gitx.Repo) ([]string, error) { return dirty(ctx, git, nil) }

// literal are paths as git pathspecs that match each one exactly.
func literal(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, ":(literal)"+p)
	}
	return out
}

// revision is the sha256 and the git blob of the file at p in the worktree,
// both "" when there is none.
func revision(ctx context.Context, git gitx.Repo, p string) (sum, blob string, err error) {
	sum, err = fileSHA256(filepath.Join(git.Dir, filepath.FromSlash(p)))
	if err != nil || sum == "" {
		return "", "", err
	}
	out, err := git.Run(ctx, "hash-object", "--no-filters", "--", p)
	return sum, strings.TrimSpace(out), err
}

// PutBack is the command that puts each of paths back as the run left it, and
// lost those whose version git doesn't hold: a build before #242 recorded it
// alone, and nobody committed it.
func (f Files) PutBack(ctx context.Context, git gitx.Repo, paths []string) (command string, lost []string) {
	blobs := f.Blobs()
	var commands []string
	for _, p := range paths {
		quoted := "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
		if blobs[p] == "" {
			commands = append(commands, "rm "+quoted)
			continue
		}
		if _, err := git.Run(ctx, "cat-file", "-e", blobs[p]); err != nil {
			lost = append(lost, p)
			continue
		}
		commands = append(commands, "git cat-file blob "+blobs[p]+" > "+quoted)
	}
	return strings.Join(commands, " && "), lost
}

// Pending are a setup run's files that origin's base branch doesn't hold as
// the run left them: Uncommitted, still uncommitted as it left them;
// Changed, uncommitted with other content, but for one origin's base branch
// got from the run since, which was saved and is edited since; Unmerged,
// committed as it left them, on a branch origin's base branch doesn't have
// yet. Gone are those the worktree no longer holds as the run left them, with
// nothing uncommitted: discarded, so there is nothing left to save. Unfetched
// tells that git never fetched origin's base branch here: nothing is known to
// be on it.
type Pending struct {
	Unfetched   bool
	Uncommitted []string
	Changed     []string
	Unmerged    []string
	Gone        []string
}

// Saved tells whether nothing is left to save or merge.
func (p Pending) Saved() bool {
	return len(p.Uncommitted) == 0 && len(p.Changed) == 0 && len(p.Unmerged) == 0
}

// PendingOf reads which of the files f the worktree of git has not saved to
// origin's base branch, as git last fetched it.
func PendingOf(ctx context.Context, git gitx.Repo, f Files) (Pending, error) {
	var p Pending
	if len(f.Files) == 0 {
		return p, nil
	}
	commit, err := baseCommit(ctx, git, f.BaseBranch)
	if err != nil {
		return p, err
	}
	p.Unfetched = commit == ""
	onBase := map[string]string{}
	if !p.Unfetched {
		if onBase, err = blobsAt(ctx, git, commit, f.Paths()); err != nil {
			return p, err
		}
	}
	changed, err := dirty(ctx, git, f.Paths())
	if err != nil {
		return p, err
	}
	for _, x := range f.Files {
		if !p.Unfetched && onBase[x.Path] == x.Blob {
			continue
		}
		sum, _, err := revision(ctx, git, x.Path)
		if err != nil {
			return p, err
		}
		switch {
		case slices.Contains(changed, x.Path) && sum == x.SHA256:
			p.Uncommitted = append(p.Uncommitted, x.Path)
		case slices.Contains(changed, x.Path):
			saved := false
			if !p.Unfetched {
				if saved, err = savedSince(ctx, git, f, x); err != nil {
					return p, err
				}
			}
			if !saved {
				p.Changed = append(p.Changed, x.Path)
			}
		case sum == x.SHA256:
			p.Unmerged = append(p.Unmerged, x.Path)
		default:
			p.Gone = append(p.Gone, x.Path)
		}
	}
	return p, nil
}

// savedSince reports whether origin's base branch, after the run recorded its
// files f, got the file x as the run left it, by a commit or a merge. The
// branch may have held that content before the run too, and may have dropped
// it since, and a merge may have left out a branch's version: none saved it.
func savedSince(ctx context.Context, git gitx.Repo, f Files, x File) (bool, error) {
	if x.Blob == "" {
		return false, nil // deleted by the run: no content to look for
	}
	// Each file a commit changed is ":<mode> <mode> <old blob> <new blob> …".
	args := []string{"log", "--first-parent", "--diff-merges=first-parent", "--format=", "--raw", "--no-abbrev", "--no-renames", "--find-object=" + x.Blob}
	ref := "refs/remotes/origin/" + f.BaseBranch
	switch {
	case f.BaseCommit != "":
		ref = f.BaseCommit + ".." + ref
	case !f.at.IsZero():
		args = append(args, "--since="+f.at.Format(time.RFC3339))
	default:
		return false, nil
	}
	out, err := git.Run(ctx, append(args, ref, "--", ":(literal)"+x.Path)...)
	return slices.ContainsFunc(strings.Split(out, "\n"), func(line string) bool {
		fields := strings.Fields(line)
		return len(fields) > 3 && fields[3] == x.Blob
	}), err
}

// blobsAt maps each of paths that ref holds to its blob.
func blobsAt(ctx context.Context, git gitx.Repo, ref string, paths []string) (map[string]string, error) {
	out, err := git.Run(ctx, append([]string{"ls-tree", "-z", ref, "--"}, literal(paths)...)...)
	if err != nil {
		return nil, err
	}
	blobs := map[string]string{}
	for _, entry := range strings.Split(out, "\x00") {
		// Each entry is "<mode> <type> <object>\t<path>".
		if meta, path, ok := strings.Cut(entry, "\t"); ok {
			if fields := strings.Fields(meta); len(fields) == 3 {
				blobs[path] = fields[2]
			}
		}
	}
	return blobs, nil
}

// onBranch counts each file that is gone from the checkout as unmerged when
// the branch Save the contracts pushed, here or on origin, holds it as
// recorded: the checkout left that branch before its pull request merged
// (R1-1). A branch that is no longer there holds nothing.
func (p *Pending) onBranch(ctx context.Context, git gitx.Repo, f Files, branch string) {
	if len(p.Gone) == 0 || branch == "" {
		return
	}
	recorded := map[string]string{}
	for _, x := range f.Files {
		recorded[x.Path] = x.Blob
	}
	held := map[string]bool{}
	for _, ref := range []string{"refs/heads/" + branch, "refs/remotes/origin/" + branch} {
		blobs, err := blobsAt(ctx, git, ref, p.Gone)
		if err != nil {
			continue
		}
		for path, blob := range blobs {
			if blob == recorded[path] {
				held[path] = true
			}
		}
	}
	var gone []string
	for _, path := range p.Gone {
		if held[path] {
			p.Unmerged = append(p.Unmerged, path)
		} else {
			gone = append(gone, path)
		}
	}
	p.Gone = gone
}

// setupTitle is what the next actions call a setup run of workflow.
func setupTitle(workflow string) string {
	if workflow == "project-inception" {
		return "New project"
	}
	return "Onboarding"
}

// waits is what Develop issue's and Feature intake's reasons add while the
// contracts aren't saved, before the label of the action they wait for.
const waits = " It waits for the contracts to be saved: "

// SaveBranch is the branch Save the contracts puts the files of the setup run
// id on.
func SaveBranch(id string) string { return "docs/contracts-" + id }

// SaveActions are the next actions of the setup run whose files are f, as
// they stand with p pending and saved the pull request a save-contracts run
// opened, if any: while one is uncommitted or changed, Save the contracts
// first; once each is committed but origin's base branch doesn't hold them
// yet, their pull request first; and in either case, Develop issue and
// Feature intake say that they wait for it. Once nothing is pending, there
// is neither. actions may hold what an earlier call added, as the actions
// onboarding.finish recorded do: it is replaced.
func SaveActions(actions []Action, f Files, p Pending, saved *Saved) []Action {
	var rest []Action
	for _, a := range actions {
		if a.ID == SaveID {
			continue
		}
		a.Why, _, _ = strings.Cut(a.Why, waits)
		rest = append(rest, a)
	}
	if p.Saved() {
		return rest
	}
	who := setupTitle(f.Workflow)
	var first Action
	switch {
	case len(p.Uncommitted) > 0 || len(p.Changed) > 0:
		files := append(slices.Clone(p.Uncommitted), p.Changed...)
		why := fmt.Sprintf("%s wrote %s, left uncommitted: %s. "+
			"Save the contracts opens one pull request with exactly these files, and keeps every approval, which is by content; "+
			"or commit them yourself with `git add -- %s` and `git commit`. Never remove them: they are the run's result. "+
			"Until they are committed, a run that needs a clean checkout is blocked.",
			who, plural(len(files), "file"), strings.Join(files, ", "), strings.Join(files, " "))
		if len(p.Changed) > 0 {
			why += fmt.Sprintf(" %s changed since the run wrote them, so Save the contracts refuses them: put back the run's version, or commit them yourself.",
				strings.Join(p.Changed, ", "))
		}
		first = Action{ID: SaveID, Label: "Save the contracts", Workflow: SaveWorkflow, Values: map[string]string{"run": f.RunID}, Why: why}
		if len(p.Changed) > 0 {
			// onboarding.save refuses a changed file: nothing to start
			// until the run's version is back (R1-3).
			first.Workflow, first.Values = "", map[string]string{}
		}
	default:
		first = Action{ID: SaveID, Label: "Merge the contracts", Values: map[string]string{},
			Why: fmt.Sprintf("%s is committed, but origin/%s doesn't have it yet: merge it into %s, then bring the checkout up to date with `git switch %s` and `git pull origin %s`.",
				strings.Join(p.Unmerged, ", "), f.BaseBranch, f.BaseBranch, f.BaseBranch, f.BaseBranch)}
		if saved != nil && saved.URL != "" {
			first.Label, first.URL = "Merge the contracts' pull request", saved.URL
			first.Why = fmt.Sprintf("Its pull request holds %s: merge it, then bring the checkout up to date with `git switch %s` and `git pull origin %s`.",
				strings.Join(p.Unmerged, ", "), f.BaseBranch, f.BaseBranch)
		}
	}
	out := []Action{first}
	for _, a := range rest {
		if a.Workflow == DevelopIssue || a.Workflow == FeatureIntake {
			a.Why += waits + first.Label + " first."
		}
		out = append(out, a)
	}
	return out
}

// plural is n things, in words.
func plural(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

// files is onboarding.files, the last step of New project before it
// releases its claim (#191): it records the files the run leaves
// uncommitted, for Save the contracts. onboarding.finish records them for an
// onboarding. Captures: files, how many.
func (r *run) files() (steps.Result, error) {
	_, base, err := r.profile.GitHub()
	if err != nil {
		return steps.Result{}, err
	}
	rec, err := runs.ReadRun(r.in.RunDir)
	if err != nil {
		return steps.Result{}, err
	}
	f, err := recordFiles(r.ctx, r.git(), r.in.RunDir, r.in.RunID(), rec.Workflow, base)
	if err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"files": fmt.Sprint(len(f.Files))}
	return steps.Result{Outcome: steps.OK(), Output: f, Captures: captures}, nil
}

// setupRun is the setup run with.run names, which must be a completed
// onboarding or New project of this worktree, its folder, and the files it
// recorded.
func (r *run) setupRun() (string, Files, error) {
	id := r.in.With["run"]
	if id == "" {
		return "", Files{}, errors.New("with.run is required: the onboarding or New project run whose contracts are saved")
	}
	again := r.in.AbandonThenRerun()
	dir, err := runs.Find(r.home, id)
	if err != nil {
		return "", Files{}, fail("there is no run "+id+": "+oneLine(err.Error()), "start Save the contracts from the onboarding's or New project's own screen")
	}
	info, err := runs.Status(dir)
	if err != nil {
		return "", Files{}, err
	}
	if info.Workflow != "onboard-project" && info.Workflow != "project-inception" {
		return "", Files{}, fail("run "+id+" is a "+info.Workflow+" run, not an onboarding or New project", "start Save the contracts from the onboarding's or New project's own screen")
	}
	if info.Status != runs.Completed {
		return "", Files{}, fail("run "+id+" is "+info.Status+", not completed: its contracts are saved once it ends", "finish run "+id+" first, then "+again)
	}
	if !profile.SameFolder(info.Worktree, r.in.ProjectRoot) {
		return "", Files{}, fail("run "+id+" ran in "+info.Worktree+", not in this checkout "+r.in.ProjectRoot, "save its contracts from that checkout")
	}
	f, ok, err := ReadFiles(dir)
	if err != nil {
		return "", Files{}, err
	}
	if !ok {
		return "", Files{}, fail("run "+id+" recorded no files to save: a build before #191 ran it", "commit its documents yourself with `git add` and `git commit`")
	}
	return dir, f, nil
}

// saveFiles is onboarding.save, the first step of save-contracts after its
// preflight (#191): it checks that the files the setup run with.run recorded
// are still uncommitted as it left them, and writes the run's handoff, the
// pull request's body. A file changed since, or nothing left to save, fails
// the run with what to do. Captures: branch (docs/contracts-<run>), carry
// (the files, separated by commas, which deliver.branch takes onto it),
// subject and title.
func (r *run) saveFiles() (steps.Result, error) { return r.saveAs(false) }

// saveFiles2 is onboarding.save@2: onboarding.save, but its carry is a JSON
// array, which deliver.branch@2 takes, and it captures files too: all the
// setup run recorded, a JSON object of their paths and git blobs, which alone
// that branch may hold.
func (r *run) saveFiles2() (steps.Result, error) { return r.saveAs(true) }

// saveAs is onboarding.save, or with listed onboarding.save@2.
func (r *run) saveAs(listed bool) (steps.Result, error) {
	_, f, err := r.setupRun()
	if err != nil {
		return steps.Result{}, err
	}
	p, err := PendingOf(r.ctx, r.git(), f)
	if err != nil {
		return steps.Result{}, err
	}
	who := setupTitle(f.Workflow) + " run " + f.RunID
	if len(p.Changed) > 0 {
		return steps.Result{}, fail(strings.Join(p.Changed, ", ")+" changed since "+who+" wrote them, so this run would save a version nobody approved",
			"put back the run's version, or commit them yourself; then "+r.in.AbandonThenRerun())
	}
	if len(p.Uncommitted) == 0 {
		next := "nothing to do"
		if len(p.Unmerged) > 0 {
			next = "merge the commit that holds " + strings.Join(p.Unmerged, ", ") + " into " + f.BaseBranch
		}
		return steps.Result{}, fail("none of the files "+who+" wrote is left uncommitted", next)
	}
	summary := fmt.Sprintf("Saves the %s %s wrote and left uncommitted, the contracts you approved among them: %s. Their approval is by content, so it stays.",
		plural(len(p.Uncommitted), "file"), who, strings.Join(p.Uncommitted, ", "))
	if err := writeSaveHandoff(r.in.RunDir, summary, f.BaseBranch); err != nil {
		return steps.Result{}, err
	}
	captures, err := saveCaptures(f, p, summary, listed)
	if err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
}

// saveCaptures are what onboarding.save captures, or with listed
// onboarding.save@2, to save the files f with p pending.
func saveCaptures(f Files, p Pending, summary string, listed bool) (map[string]string, error) {
	captures := map[string]string{
		"branch":  SaveBranch(f.RunID),
		"carry":   strings.Join(p.Uncommitted, ","),
		"subject": "docs: save the contracts of " + strings.ToLower(setupTitle(f.Workflow)) + " run " + f.RunID,
		"title":   "Save the project's contracts",
		"summary": summary,
	}
	if listed {
		carry, err := json.Marshal(p.Uncommitted)
		if err != nil {
			return nil, err
		}
		files, err := json.Marshal(f.Blobs())
		if err != nil {
			return nil, err
		}
		captures["carry"], captures["files"] = string(carry), string(files)
	}
	return captures, nil
}

// verifySave is onboarding.verify, the step of save-contracts between
// checks.run and deliver.commit (#242): each change its pull request would
// hold, from where its branch left origin's base branch to the tree the commit
// takes from the worktree, is a file the setup run with.run recorded, at the
// version it recorded. deliver.commit refuses any tree checks.run didn't
// certify, so a file changed after this step stops the commit too, and the
// tree checked here, on a resume as well, is the one committed.
func (r *run) verifySave() (steps.Result, error) {
	_, f, err := r.setupRun()
	if err != nil {
		return steps.Result{}, err
	}
	git := r.git()
	tree, err := git.WorktreeTree(r.ctx)
	if err != nil {
		return steps.Result{}, err
	}
	fork, err := git.Run(r.ctx, "merge-base", "refs/remotes/origin/"+f.BaseBranch, "HEAD")
	if err != nil {
		return steps.Result{}, err
	}
	out, err := git.Run(r.ctx, "diff", "--raw", "--no-abbrev", "-z", "--no-renames", strings.TrimSpace(fork), tree)
	if err != nil {
		return steps.Result{}, err
	}
	recorded := f.Blobs()
	var other, changed []string
	// Each change is ":<mode> <mode> <blob> <blob> <status>", then its path.
	fields := strings.FieldsFunc(out, func(c rune) bool { return c == 0 })
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(fields[i])
		if len(meta) != 5 {
			return steps.Result{}, fmt.Errorf("git diff --raw: %q is no change", fields[i])
		}
		p, blob := fields[i+1], meta[3]
		if strings.Trim(blob, "0") == "" {
			blob = "" // deleted
		}
		if want, ok := recorded[p]; !ok {
			other = append(other, p)
		} else if want != blob {
			changed = append(changed, p)
		}
	}
	who := setupTitle(f.Workflow) + " run " + f.RunID
	var reasons, fixes []string
	if len(changed) > 0 {
		reasons = append(reasons, strings.Join(changed, ", ")+" changed since "+who+" wrote them")
		command, lost := f.PutBack(r.ctx, git, changed)
		fix := "put back the run's version of " + strings.Join(changed, ", ") + " with `" + command + "`, once you have kept any edit you need"
		if len(lost) > 0 {
			fix = "commit " + strings.Join(changed, ", ") + " yourself, as git doesn't hold the version of " + strings.Join(lost, ", ") + " the run wrote"
		}
		fixes = append(fixes, fix)
	}
	if len(other) > 0 {
		reasons = append(reasons, "the pull request would also hold "+strings.Join(other, ", ")+", which the run didn't write")
		fixes = append(fixes, "take "+strings.Join(other, ", ")+" out of the worktree and of the branch "+SaveBranch(f.RunID))
	}
	if len(reasons) > 0 {
		return steps.Result{}, fail(strings.Join(reasons, "; ")+", so this run would save a version nobody approved",
			strings.Join(fixes, "; then ")+"; then "+r.in.AbandonThenRerun())
	}
	return steps.Result{Outcome: steps.OK()}, nil
}

// writeSaveHandoff writes the save run's handoff, which deliver.pr makes the
// pull request's body from.
func writeSaveHandoff(runDir, summary, base string) error {
	h := handoff.Handoff{Status: "done", Summary: summary, AddressedIDs: []string{}, DBChanges: []string{},
		OperatorActions: []string{"read the contracts in the pull request, then merge it, then bring the checkout up to date with `git switch " + base + "` and `git pull origin " + base + "`"},
		Assumptions:     []handoff.Assumption{}, FollowUps: []string{},
		GuideDisposition: &handoff.GuideDisposition{Status: handoff.GuideNotNeeded,
			Detail: "the files are the contracts approved at the setup's contracts gate and what the setup run wrote with them; the user guide is unchanged"},
		ProductionEvidence: []handoff.Evidence{}, ReleaseChecksDue: []handoff.ReleaseCheck{}}
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	schemas, err := handoff.Content(runDir)
	if err != nil {
		return err
	}
	if err := schema.Validate(schemas, "handoff", data); err != nil {
		return fmt.Errorf("the contracts' pull request's handoff: %w", err)
	}
	return stateio.WriteFileDurable(filepath.Join(runDir, handoff.File), append(data, '\n'))
}

// saved is onboarding.saved, once save-contracts opened its pull request
// (#191): it records the pull request, with.url, and with.branch, in the
// setup run's folder, so its next action leads to it until it is merged.
func (r *run) saved() (steps.Result, error) {
	dir, _, err := r.setupRun()
	if err != nil {
		return steps.Result{}, err
	}
	s := Saved{V: 1, RunID: r.in.RunID(), Branch: r.in.With["branch"], URL: r.in.With["url"]}
	if s.URL == "" || s.Branch == "" {
		return steps.Result{}, errors.New("with.url and with.branch are required: the pull request deliver.pr opened, and its branch")
	}
	if err := stateio.WriteJSONDurable(filepath.Join(dir, Dir, SavedFile), s); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{Outcome: steps.OK(), Output: s, Captures: map[string]string{"url": s.URL}}, nil
}

// SetupNext are the next actions of the completed setup run info as they
// stand now: those its onboarding.finish recorded, with Save the contracts
// first while the files it recorded aren't on origin's base branch (#191),
// and Add a check before Develop issue while the profile requires no check
// (#198).
// ok is false for any other run.
func SetupNext(ctx context.Context, info runs.Info, env []string) ([]Action, bool) {
	if info.Status != runs.Completed || info.Dir == "" || info.Workflow != "onboard-project" && info.Workflow != "project-inception" {
		return nil, false
	}
	var actions []Action
	if n, ok, err := ReadNext(info.Dir); err == nil && ok {
		actions = n.Actions
	}
	needs := needsCheck(info)
	f, ok, err := ReadFiles(info.Dir)
	if err != nil || !ok {
		return CheckActions(actions, needs), true
	}
	git := gitx.Repo{Dir: info.Worktree, Env: env}
	p, err := PendingOf(ctx, git, f)
	if err != nil {
		return CheckActions(actions, needs), true
	}
	var saved *Saved
	if s, ok, err := ReadSaved(info.Dir); err == nil && ok {
		saved = &s
		p.onBranch(ctx, git, f, s.Branch)
	}
	return CheckActions(SaveActions(actions, f, p, saved), needs), true
}

// AddCheckID is the ID of the next action Add a check (J1.4, #198).
const AddCheckID = "add_check"

// waitsCheck ends the reason of Develop issue while the profile requires no
// check.
const waitsCheck = " It waits for a required check: Add a check first."

// needsCheck tells whether the profile of the setup run info requires no
// check: its home is the one the run's folder is in.
func needsCheck(info runs.Info) bool {
	home, ok := runs.HomeOf(info.Dir)
	if !ok {
		return false
	}
	p, err := profile.Load(home, info.Project)
	if err != nil {
		return false
	}
	has, err := p.HasRequiredCheck()
	return err == nil && !has
}

// CheckActions are a setup run's next actions with Add a check before
// Develop issue while the profile requires no check, which Develop issue
// then says it waits for (J1b.8, J8.12, #198); with no Develop issue, Add a
// check comes last. Once a check is required, there is no Add a check.
// actions may hold what an earlier call added: it is replaced.
func CheckActions(actions []Action, needs bool) []Action {
	var out []Action
	for _, a := range actions {
		if a.ID == AddCheckID {
			continue
		}
		a.Why = strings.Replace(a.Why, waitsCheck, "", 1)
		out = append(out, a)
	}
	if !needs {
		return out
	}
	add := Action{ID: AddCheckID, Label: "Add a check", Values: map[string]string{},
		Why: "No check is required in the profile, so Develop issue would block at its preflight: a missing check is never a pass. " +
			"Add the command that runs the project's tests, with Add a check or `prodcaptain profile add-check <id> --command=<command>`."}
	for i, a := range out {
		if a.Workflow == DevelopIssue {
			for j := i; j < len(out); j++ {
				if out[j].Workflow == DevelopIssue {
					out[j].Why += waitsCheck
				}
			}
			return slices.Insert(out, i, add)
		}
	}
	return append(out, add)
}
