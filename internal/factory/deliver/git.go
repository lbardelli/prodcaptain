package deliver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/secretscan"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// run runs a git command and returns its stdout without the last newline.
func (d *delivery) run(ctx context.Context, args ...string) (string, error) {
	out, err := d.git.Run(ctx, args...)
	return strings.TrimSuffix(out, "\n"), err
}

// write is run, paced as an external write.
func (d *delivery) write(ctx context.Context, args ...string) error {
	_, err := d.git.Write(ctx, args...)
	return err
}

// holds runs a git command that answers no with exit status 1.
func (d *delivery) holds(ctx context.Context, args ...string) (bool, error) {
	_, err := d.run(ctx, args...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// refs are the refs of origin a delivery reads.
type refs struct {
	defaultBranch string
	head          string // the commit the branch is at, "" when origin has no such branch
}

func (d *delivery) origin(ctx context.Context, branch string) (refs, error) {
	var r refs
	out, err := d.run(ctx, "ls-remote", "--symref", "origin", "HEAD", "refs/heads/"+branch)
	if err != nil {
		return r, err
	}
	for _, line := range strings.Split(out, "\n") {
		value, ref, _ := strings.Cut(line, "\t")
		if name, ok := strings.CutPrefix(value, "ref: refs/heads/"); ok && ref == "HEAD" {
			r.defaultBranch = name
		} else if ref == "refs/heads/"+branch {
			r.head = value
		}
	}
	return r, nil
}

// deliverable refuses a branch name that git doesn't take, and the base branch.
func (d *delivery) deliverable(ctx context.Context, branch string) error {
	ok, err := d.holds(ctx, "check-ref-format", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if !ok || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("invalid branch name %q", branch)
	}
	if strings.EqualFold(branch, d.base) {
		return d.refuse("use a feature branch", "a run never delivers on the base branch %s", d.base)
	}
	return nil
}

// onBranch is the branch to deliver, with.branch or else the one the run's
// deliver.branch recorded, once the worktree is shown to be on it.
func (d *delivery) onBranch(ctx context.Context) (string, error) {
	branch := d.in.With["branch"]
	if branch == "" {
		branch = d.ledger.Branch
	}
	if branch == "" {
		return "", errors.New("no branch to deliver: run deliver.branch first, or give with.branch")
	}
	if err := d.deliverable(ctx, branch); err != nil {
		return "", err
	}
	ok, err := d.isCurrent(ctx, branch)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", d.refuse("run `git switch "+branch+"` in the worktree", "the worktree is not on the branch %s", branch)
	}
	return branch, nil
}

func (d *delivery) isCurrent(ctx context.Context, branch string) (bool, error) {
	ref, err := d.run(ctx, "symbolic-ref", "--quiet", "HEAD")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // a detached HEAD
		return false, nil
	}
	return ref == "refs/heads/"+branch, err
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// IssueBranch is the delivery branch of an issue, feat/issue-<n>-<slug>, as
// the develop-gh skill names it natively.
func IssueBranch(issue int, title string) string {
	lower := strings.Map(func(r rune) rune { // ASCII only, as there
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, title)
	slug := strings.Trim(notSlug.ReplaceAllString(lower, "-"), "-")
	slug = strings.TrimRight(slug[:min(len(slug), 50)], "-")
	branch := "feat/issue-" + strconv.Itoa(issue)
	if slug != "" {
		branch += "-" + slug
	}
	return branch
}

// branch is deliver.branch: the worktree goes on the delivery branch, which is
// with.branch, or the one IssueBranch names for with.issue and with.title. An
// existing one, here or on origin, is reused when it descends from
// origin/<base>, moved to origin/<base>'s head when it holds no commit that
// origin/<base> lacks, here or on origin (empty), and refused otherwise, as
// it is when another checkout is on it; a new one is created from
// origin/<base>. The base is fetched
// first, and never checked out. The worktree must be clean, but for the files
// with.carry names (see clean), and an existing branch must then take them
// (carryBlock) and, for deliver.branch@2, differ from origin/<base> only in
// the files with.only gives, each at its version there, when it is given.
// Captures: branch, head, result (created, reused, current or moved), and
// moved_from, the commit a moved branch was at; the ok outcome of a move
// says so in its reason.
//
// With with.pr, the branch is that pull request's head branch, as fetch.pr
// recorded it, on the pull request's base: HEAD must then be the head
// fetch.pr found on origin, and the ledger records the pull request and that
// head as pushed, so a review of it delivers to it.
func (d *delivery) branch(ctx context.Context) (steps.Result, error) {
	if !d.listed && d.in.With["only"] != "" {
		return steps.Result{}, fmt.Errorf("with.only needs %s", Branch2Name)
	}
	branch := d.in.With["branch"]
	pr, err := d.number("pr")
	if err != nil {
		return steps.Result{}, err
	}
	var fetched *fetch.PR
	if pr != 0 {
		if fetched, err = readPR(d.in.RunDir, pr); err != nil {
			return steps.Result{}, err
		}
		if branch != "" && branch != fetched.HeadBranch {
			return steps.Result{}, fmt.Errorf("with.branch %q is not pull request #%d's head branch %s", branch, pr, fetched.HeadBranch)
		}
		branch, d.base = fetched.HeadBranch, fetched.Base
	}
	if branch == "" {
		issue, err := d.number("issue")
		if err != nil {
			return steps.Result{}, err
		}
		if issue == 0 || d.in.With["title"] == "" {
			return steps.Result{}, errors.New("deliver.branch needs with.branch, or with.issue and with.title")
		}
		branch = IssueBranch(issue, d.in.With["title"])
	}
	if err := d.deliverable(ctx, branch); err != nil {
		return steps.Result{}, err
	}
	if err := d.clean(ctx); err != nil {
		return steps.Result{}, err
	}

	origin, err := d.origin(ctx, branch)
	if err != nil {
		return steps.Result{}, err
	}
	// The pull request is reviewed, and recorded as pushed, only at the head
	// origin holds now: a branch moved, rewound or gone since fetch.pr is
	// another revision. The head is the one the fetch below brought, as
	// fetch.pr reads it: origin can move between ls-remote and the fetch.
	notHead := func(at string) error {
		return &refusal{
			reason: fmt.Sprintf("origin/%s is %s, not at pull request #%d's head %s as the run read it", branch, at, fetched.Number, fetched.HeadSHA),
			next:   "read the pull request again: " + d.in.AbandonThenRerun(),
		}
	}
	if fetched != nil && origin.head == "" {
		return steps.Result{}, notHead("gone")
	}
	local, tracking, base := "refs/heads/"+branch, "refs/remotes/origin/"+branch, "refs/remotes/origin/"+d.base
	fetchArgs := []string{"fetch", "--quiet", "--no-tags", "origin", "+refs/heads/" + d.base + ":" + base}
	if origin.head != "" {
		fetchArgs = append(fetchArgs, "+"+local+":"+tracking)
	}
	if _, err := d.run(ctx, fetchArgs...); err != nil {
		return steps.Result{}, err
	}
	if fetched != nil {
		at, err := d.run(ctx, "rev-parse", "--verify", "--quiet", tracking+"^{commit}")
		if err != nil {
			return steps.Result{}, err
		}
		if at != fetched.HeadSHA {
			return steps.Result{}, notHead("at " + at)
		}
	}
	hasLocal, err := d.holds(ctx, "show-ref", "--verify", "--quiet", local)
	if err != nil {
		return steps.Result{}, err
	}

	carry, err := d.carry()
	if err != nil {
		return steps.Result{}, err
	}
	if len(carry) > 0 && fetched == nil {
		var only map[string]string
		if v := d.in.With["only"]; v != "" {
			if err := json.Unmarshal([]byte(v), &only); err != nil {
				return steps.Result{}, fmt.Errorf("with.only is no JSON object of paths and git blobs: %w", err)
			}
		}
		block, err := d.carryBlock(ctx, branch, hasLocal, origin.head != "", carry, only)
		if err != nil {
			return steps.Result{}, err
		}
		if block != nil {
			return steps.Result{}, d.refuse(strings.Join(block.Steps, "; then "), "%s", block.Reason)
		}
	}

	// A branch a run left before its first commit holds nothing to lose: it is
	// moved to origin/<base>'s head, never refused as off the base (#290).
	from := ""
	if fetched == nil {
		if from, err = d.empty(ctx, branch, hasLocal, origin.head != ""); err != nil {
			return steps.Result{}, err
		}
	}
	result, switchTo := "reused", []string{"switch", "--quiet", branch}
	switch {
	case from != "":
		result, switchTo = "moved", []string{"switch", "--quiet", "--no-track", "-C", branch, base}
	case hasLocal:
		// Found now, not when the push of the finished work is refused.
		if r, err := d.behindOrigin(ctx, branch, origin.head != ""); err != nil {
			return steps.Result{}, err
		} else if r != nil {
			return steps.Result{}, d.refuse(r.next, "%s", r.reason)
		}
	case origin.head != "":
		switchTo = []string{"switch", "--quiet", "--no-track", "-c", branch, tracking}
	default:
		result, switchTo = "created", []string{"switch", "--quiet", "--no-track", "-c", branch, base}
	}
	// A pull request's branch is taken at its head, wherever its base has
	// moved since: the review starts from their merge base.
	if result == "reused" && fetched == nil {
		source := local
		if !hasLocal {
			source = tracking
		}
		if r, err := d.offBase(ctx, branch, source, origin.head != ""); err != nil {
			return steps.Result{}, err
		} else if r != nil {
			return steps.Result{}, d.refuse(r.next, "%s", r.reason)
		}
	}
	current, err := d.isCurrent(ctx, branch)
	if err != nil {
		return steps.Result{}, err
	}
	// Git neither switches to, nor moves, a branch another checkout is on:
	// the run parks, naming it, live or stale, with Recover the worktree
	// (J3.3, J5.10).
	if hasLocal && !current {
		if res, held, err := d.branchHeld(ctx, branch); err != nil || held {
			return res, err
		}
	}
	if current && result != "moved" {
		result = "current"
	} else if err := d.write(ctx, switchTo...); err != nil {
		return steps.Result{}, err
	}
	head, err := d.run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return steps.Result{}, err
	}
	if fetched != nil {
		if head != fetched.HeadSHA {
			return steps.Result{}, d.refuse("bring the branch "+branch+" back to "+fetched.HeadSHA+", the pull request's head",
				"HEAD %s is not pull request #%d's head %s", head, fetched.Number, fetched.HeadSHA)
		}
		d.ledger.PR, d.ledger.Pushed = &PR{Number: fetched.Number, URL: fetched.URL}, head
	}
	d.ledger.Branch, d.ledger.Base = branch, d.base
	captures := map[string]string{"branch": branch, "head": head, "result": result}
	if from == "" {
		return d.done(captures)
	}
	captures["moved_from"] = from
	res, err := d.done(captures)
	// The run's events and driver log say so.
	res.Outcome.Reason = fmt.Sprintf("moved the branch %s from %s to origin/%s's head %s: it held no commit of its own, here or on origin", branch, from, d.base, head)
	return res, err
}

// empty is the commit the branch is at, here or else on origin, when neither
// holds a commit origin/<base> lacks and it is not at origin/<base>'s head:
// a run that stopped before its first commit leaves such a branch, and moving
// it there loses nothing. It is "" for any other branch, which is reused or
// refused as it is.
func (d *delivery) empty(ctx context.Context, branch string, hasLocal, onOrigin bool) (string, error) {
	base := "refs/remotes/origin/" + d.base
	var refs []string
	if hasLocal {
		refs = append(refs, "refs/heads/"+branch)
	}
	if onOrigin {
		refs = append(refs, "refs/remotes/origin/"+branch)
	}
	if len(refs) == 0 {
		return "", nil
	}
	for _, ref := range refs {
		if ok, err := d.holds(ctx, "merge-base", "--is-ancestor", ref, base); err != nil || !ok {
			return "", err
		}
	}
	at, err := d.run(ctx, "rev-parse", "--verify", "--quiet", refs[0]+"^{commit}")
	if err != nil {
		return "", err
	}
	head, err := d.run(ctx, "rev-parse", "--verify", "--quiet", base+"^{commit}")
	if err != nil || at == head {
		return "", err
	}
	return at, nil
}

// freeStep is the step that frees the branch from the checkout other, which
// is on it, or was before it was removed: only that registration goes.
func freeStep(branch, other string) string {
	if _, err := os.Stat(other); errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("free the branch %s, which the checkout %s was on before it was removed, with `git worktree remove %s`", branch, other, shellQuote(other))
	}
	return fmt.Sprintf("free the branch %s, which the checkout %s is on, with `git -C %s switch --detach`", branch, other, shellQuote(other))
}

// branchHeld parks the run as blocked when another checkout is on branch,
// naming that checkout and whether it is live or a stale registration whose
// folder is gone, with Recover the worktree as its next action (J3.3, J5.10).
// The park's data is a runs.Blocker. held is false when no other checkout is
// on it.
func (d *delivery) branchHeld(ctx context.Context, branch string) (res steps.Result, held bool, err error) {
	regs, err := runs.Registrations(ctx, d.git)
	if err != nil {
		return steps.Result{}, false, err
	}
	self, err := d.run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return steps.Result{}, false, err
	}
	r := runs.HolderOf(regs, branch, self)
	if r == nil {
		return steps.Result{}, false, nil
	}
	reason, next := runs.BranchHeld(d.in.RunID(), branch, *r)
	return steps.Result{
		Outcome: steps.Blocked(reason, next),
		Output:  runs.Blocker{Recover: true, Branch: branch, Checkout: r.Path, Stale: r.Stale, Locked: r.Locked},
	}, true, nil
}

// behindOrigin is the refusal of the local branch when origin's, which onOrigin
// tells there is, has commits it doesn't; nil when there is none.
func (d *delivery) behindOrigin(ctx context.Context, branch string, onOrigin bool) (*refusal, error) {
	if !onOrigin {
		return nil, nil
	}
	ok, err := d.holds(ctx, "merge-base", "--is-ancestor", "refs/remotes/origin/"+branch, "refs/heads/"+branch)
	if err != nil || ok {
		return nil, err
	}
	return &refusal{reason: fmt.Sprintf("origin/%s has commits the local branch %s doesn't", branch, branch),
		next: fmt.Sprintf("bring the local branch %s up to origin/%s, or delete it", branch, branch)}, nil
}

// offBase is the refusal of the branch, at the ref source, when it doesn't
// descend from origin's base branch; nil when it does. One origin has too is
// deleted there as well: rebased here only, it would be behind origin's.
func (d *delivery) offBase(ctx context.Context, branch, source string, onOrigin bool) (*refusal, error) {
	ok, err := d.holds(ctx, "merge-base", "--is-ancestor", "refs/remotes/origin/"+d.base, source)
	if err != nil || ok {
		return nil, err
	}
	fix := fmt.Sprintf("rebase the branch %s onto origin/%s, or delete it", branch, d.base)
	if onOrigin {
		fix = fmt.Sprintf("bring the branch %s onto origin/%s here and on origin, or delete it in both places", branch, d.base)
	}
	return &refusal{reason: fmt.Sprintf("the branch %s exists but doesn't descend from origin/%s", branch, d.base), next: fix}, nil
}

// Block is what deliver.branch refuses to carry files onto a branch for, and
// the steps after which it accepts.
type Block struct {
	Reason string
	Steps  []string
}

// SaveBlock is why deliver.branch, given with.carry and with.only, would
// refuse the branch off origin/<base>, which the profile of a run would name;
// nil when it would accept. It reads origin as git last fetched it.
func SaveBlock(ctx context.Context, git gitx.Repo, branch, base string, carry, putBack []string, only map[string]string) (*Block, error) {
	d := &delivery{git: git, base: base, putBack: putBack}
	hasLocal, err := d.holds(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return nil, err
	}
	onOrigin, err := d.holds(ctx, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch)
	if err != nil {
		return nil, err
	}
	return d.carryBlock(ctx, branch, hasLocal, onOrigin, carry, only)
}

// carryBlock is why the worktree can't go on the branch with its files carry,
// where hasLocal and onOrigin tell the branch exists; nil when it can. An
// existing branch that can't be used is deleted, so the branch is created
// again from origin/<base>: any other repair could leave another of these
// refusals. A staged version deliver.commit would refuse is a block too.
func (d *delivery) carryBlock(ctx context.Context, branch string, hasLocal, onOrigin bool, carry []string, only map[string]string) (*Block, error) {
	base := "refs/remotes/origin/" + d.base
	dirty, err := d.dirty(ctx, carry)
	if err != nil {
		return nil, err
	}
	staged, partial, err := d.staged(ctx, dirty)
	if err != nil {
		return nil, err
	}
	folders, err := d.folders(dirty, only)
	if err != nil {
		return nil, err
	}
	var steps []string
	reason, moved, fresh := "", dirty, true
	if hasLocal || onOrigin {
		current, err := d.isCurrent(ctx, branch)
		if err != nil {
			return nil, err
		}
		unusable, err := d.unusable(ctx, branch, hasLocal, onOrigin, current, dirty, folders, only)
		if err != nil {
			return nil, err
		}
		// Git neither switches to a branch another checkout is on, nor deletes
		// it.
		if hasLocal && !current {
			other, err := d.checkout(ctx, branch)
			if err != nil {
				return nil, err
			}
			if other != "" {
				steps = append(steps, freeStep(branch, other))
				reason = fmt.Sprintf("another checkout, %s, is on the branch %s", other, branch)
			}
		}
		if unusable == "" {
			moved, fresh = nil, false
		} else {
			reason = unusable
			// On that branch, the checkout leaves it for the base branch,
			// which may hold anything for the files.
			if !current {
				if moved, err = d.overwritten(ctx, base, dirty); err != nil {
					return nil, err
				}
			} else if len(dirty) == 0 {
				steps = append(steps, fmt.Sprintf("leave the branch %s with `git switch %s`", branch, d.base))
			}
			var where []string
			if hasLocal {
				where = append(where, "here with `git branch -D "+branch+"`")
			}
			if onOrigin {
				where = append(where, "on origin with `git push origin --delete "+branch+"`")
			}
			steps = append(steps, fmt.Sprintf("delete the branch %s, %s, once you have kept elsewhere any commit of yours on it", branch, strings.Join(where, " and ")))
		}
	} else {
		if moved, err = d.overwritten(ctx, base, dirty); err != nil {
			return nil, err
		}
		if len(moved) > 0 {
			reason = fmt.Sprintf("the switch to a branch off origin/%s would overwrite uncommitted files that differ there: %s", d.base, strings.Join(moved, ", "))
		}
	}
	// A branch made again from origin/<base> takes its files under their
	// folders only where it holds no file.
	var occupied []string
	if fresh {
		if occupied, err = d.inTheWay(ctx, base, folders, dirty); err != nil {
			return nil, err
		}
		if len(occupied) > 0 && reason == "" {
			reason = fmt.Sprintf("origin/%s holds %s where a carried file or its folder must be", d.base, strings.Join(occupied, ", "))
		}
	}
	keep := ""
	if partial {
		keep = ", once you have kept any staged version you need (`git show :<path>`)"
		if reason == "" {
			reason = fmt.Sprintf("the index holds changes staged for %s, but not the worktree's version of every file, so the commit would refuse it", strings.Join(staged, ", "))
		}
	}
	switch {
	case len(moved) > 0:
		// All of them, as a pull that rebases refuses any unstaged change.
		update, err := UpdateStep(ctx, d.git, d.base)
		if err != nil {
			return nil, err
		}
		aside, err := d.setAside(ctx, dirty, only, keep, update)
		if err != nil {
			return nil, err
		}
		steps = append([]string{aside}, steps...)
	case partial:
		steps = append([]string{fmt.Sprintf("unstage %s with `git --literal-pathspecs reset --quiet -- %s`%s", strings.Join(staged, ", "), quoteAll(staged), keep)}, steps...)
	}
	if len(occupied) > 0 {
		steps = append([]string{fmt.Sprintf("move %s on %s, in a pull request of its own, as origin/%s holds %s where a carried file or its folder must be, and the file can't be put there",
			strings.Join(occupied, ", "), d.base, d.base, plural(len(occupied), "it", "them"))}, steps...)
	}
	if reason == "" {
		return nil, nil
	}
	return &Block{Reason: reason, Steps: steps}, nil
}

// staged are those of the uncommitted files paths that the index holds in
// another version than HEAD; partial tells that one of paths has another
// version in the worktree than in the index: deliver.commit, which commits the
// worktree's, then refuses the index. They are as the index will be once the
// step before has put d.putBack back, with nothing of them staged.
func (d *delivery) staged(ctx context.Context, paths []string) (staged []string, partial bool, err error) {
	if len(paths) == 0 {
		return nil, false, nil
	}
	out, err := d.git.Run(ctx, append([]string{"diff", "--cached", "--name-only", "-z", "--no-renames", "HEAD", "--"}, literal(paths)...)...)
	if err != nil || out == "" {
		return nil, false, err
	}
	staged = slices.DeleteFunc(split(out), func(p string) bool { return slices.Contains(d.putBack, p) })
	if len(staged) == 0 {
		return nil, false, nil
	}
	unstaged, err := d.git.Run(ctx, append([]string{"diff", "--name-only", "-z", "--no-renames", "--"}, literal(paths)...)...)
	if err != nil {
		return nil, false, err
	}
	untracked, err := d.git.Run(ctx, append([]string{"ls-files", "-z", "--others", "--"}, literal(paths)...)...)
	// A file put back differs from the index, which holds HEAD's.
	return staged, unstaged+untracked != "" || slices.ContainsFunc(paths, func(p string) bool { return slices.Contains(d.putBack, p) }), err
}

// setAside is the step that sets the uncommitted files paths aside while
// update brings the checkout up to date, then puts them back over what the
// base branch holds there: as the setup run recorded one that only names, with
// its blob, or "" for one it deleted; any other as it is now, which
// hash-object -w keeps in git. Its first command names each blob with a ref of
// its own (keptRef), or stops if git no longer holds one, before anything is
// discarded: the fetch of the update can start git's gc, which removes the
// objects no ref names. The put-back drops those refs once the files are
// back. The files and the index go back to HEAD first, so that neither a
// switch nor a pull that rebases refuses them, and the folders the update
// removed are made again.
func (d *delivery) setAside(ctx context.Context, paths []string, only map[string]string, keep, update string) (string, error) {
	out, err := d.git.Run(ctx, append([]string{"ls-tree", "-z", "--name-only", "HEAD", "--"}, literal(paths)...)...)
	if err != nil {
		return "", err
	}
	atHead := split(out)
	var tracked, untracked, back, folders, blobs []string
	for _, p := range paths {
		if slices.Contains(atHead, p) {
			tracked = append(tracked, p)
		} else {
			untracked = append(untracked, p)
		}
		blob, recorded := only[p]
		if recorded && blob != "" {
			// A build before #242 kept no content: the file is then as
			// recorded, which onboarding.save checked, or the save isn't
			// offered.
			if _, err := d.git.Run(ctx, "cat-file", "-e", blob+"^{blob}"); err != nil {
				recorded = false
			}
		}
		if !recorded {
			blob = ""
			if _, err := os.Lstat(filepath.Join(d.git.Dir, p)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return "", err
			} else if err == nil {
				if blob, err = d.git.Run(ctx, "hash-object", "-w", "--no-filters", "--", p); err != nil {
					return "", err
				}
			}
		}
		if blob = strings.TrimSpace(blob); blob == "" {
			back = append(back, "rm -f -- "+shellQuote(p))
			continue
		}
		if dir := path.Dir(p); dir != "." && !slices.Contains(folders, dir) {
			folders = append(folders, dir)
		}
		if !slices.Contains(blobs, blob) {
			blobs = append(blobs, blob)
		}
		back = append(back, "git cat-file blob "+blob+" > "+shellQuote(p))
	}
	if len(folders) > 0 {
		back = append([]string{"mkdir -p -- " + quoteAll(folders)}, back...)
	}
	var pin []string
	for _, blob := range blobs {
		// update-ref refuses an object git doesn't hold.
		pin = append(pin, "git update-ref "+keptRef(blob)+" "+blob)
		back = append(back, "git update-ref -d "+keptRef(blob))
	}
	back = append(present(blobs), back...)
	aside := append(pin, "git --literal-pathspecs reset --quiet -- "+quoteAll(paths))
	if len(tracked) > 0 {
		aside = append(aside, "git --literal-pathspecs checkout HEAD -- "+quoteAll(tracked))
	}
	if len(untracked) > 0 {
		aside = append(aside, "rm -f -- "+quoteAll(untracked))
	}
	return fmt.Sprintf("set %s aside, as git keeps them, with `%s`%s; %s; then put them back with `%s`",
		strings.Join(paths, ", "), strings.Join(aside, " && "), keep, update, strings.Join(back, " && ")), nil
}

// keptRef is the ref that keeps blob in git while a step's files are set
// aside: git's gc removes only the objects no ref names.
func keptRef(blob string) string { return "refs/prodcaptain/kept/" + blob }

// present are the commands that stop a put-back before it writes anything
// when git no longer holds one of blobs: a redirection empties its file before
// the command that would write it fails.
func present(blobs []string) []string {
	var check []string
	for _, blob := range blobs {
		check = append(check, "git cat-file -e "+blob)
	}
	return check
}

// folders are the folders, but the top one, of the files of paths that the
// worktree holds, or that are to be put back at a version only records.
func (d *delivery) folders(paths []string, only map[string]string) ([]string, error) {
	var folders []string
	for _, p := range paths {
		// A file standing where one of its folders must be is missing too.
		if _, err := os.Lstat(filepath.Join(d.git.Dir, p)); (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)) && only[p] == "" {
			continue
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return nil, err
		}
		if dir := path.Dir(p); dir != "." && !slices.Contains(folders, dir) {
			folders = append(folders, dir)
		}
	}
	return folders, nil
}

// inTheWay are what ref holds where the files of paths, which are in folders,
// must go: a file at one of folders or at a folder above, or a folder or a link
// at one of paths.
func (d *delivery) inTheWay(ctx context.Context, ref string, folders, paths []string) ([]string, error) {
	files, err := d.filesAt(ctx, ref, folders)
	if err != nil || len(paths) == 0 {
		return files, err
	}
	out, err := d.git.Run(ctx, append([]string{"ls-tree", "-z", "--full-tree", ref, "--"}, literal(paths)...)...)
	if err != nil {
		return nil, err
	}
	for _, entry := range split(out) {
		// A link too: the put-back's redirection would write through it.
		meta, p, ok := strings.Cut(entry, "\t")
		if ok && slices.Contains(paths, p) && (strings.Contains(meta, " tree ") || strings.HasPrefix(meta, "120000 ")) && !slices.Contains(files, p) {
			files = append(files, p)
		}
	}
	return files, nil
}

// filesAt are the files, not folders, that ref holds at folders or at any
// folder above them.
func (d *delivery) filesAt(ctx context.Context, ref string, folders []string) ([]string, error) {
	var above []string
	for _, f := range folders {
		for dir := f; dir != "." && dir != "/"; dir = path.Dir(dir) {
			if !slices.Contains(above, dir) {
				above = append(above, dir)
			}
		}
	}
	if len(above) == 0 {
		return nil, nil
	}
	out, err := d.git.Run(ctx, append([]string{"ls-tree", "-z", "--full-tree", ref, "--"}, literal(above)...)...)
	if err != nil {
		return nil, err
	}
	var files []string
	// Each entry is "<mode> <type> <object>\t<path>"; a folder's own files are
	// listed too, and left out.
	for _, entry := range split(out) {
		meta, p, ok := strings.Cut(entry, "\t")
		if ok && slices.Contains(above, p) && !strings.Contains(meta, " tree ") {
			files = append(files, p)
		}
	}
	return files, nil
}

// plural is one when n is 1, and many otherwise.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// quoteAll are paths as words of a POSIX shell.
func quoteAll(paths []string) string {
	quoted := make([]string, 0, len(paths))
	for _, p := range paths {
		quoted = append(quoted, shellQuote(p))
	}
	return strings.Join(quoted, " ")
}

// unusable is why the branch, which exists, can't take the uncommitted files
// dirty, or "": it is behind origin's or off origin/<base>, it changes a file
// not in only or holds another version of one than only does, it holds a file
// at one of folders, where those files are, or a folder at one of dirty, or the
// switch to it would overwrite one of dirty.
func (d *delivery) unusable(ctx context.Context, branch string, hasLocal, onOrigin, current bool, dirty, folders []string, only map[string]string) (string, error) {
	source := "refs/remotes/origin/" + branch
	if hasLocal {
		source = "refs/heads/" + branch
		if r, err := d.behindOrigin(ctx, branch, onOrigin); err != nil {
			return "", err
		} else if r != nil {
			return r.reason, nil
		}
	}
	if r, err := d.offBase(ctx, branch, source, onOrigin); err != nil {
		return "", err
	} else if r != nil {
		return r.reason, nil
	}
	if len(only) > 0 {
		changed, err := d.differ(ctx, "refs/remotes/origin/"+d.base, source, nil)
		if err != nil {
			return "", err
		}
		var other []string
		for _, c := range changed {
			if blob, ok := only[c.path]; !ok || blob != c.blob {
				other = append(other, c.path)
			}
		}
		if len(other) > 0 {
			return fmt.Sprintf("the branch %s holds other changes, or other versions of the files, which the pull request would hold too: %s", branch, strings.Join(other, ", ")), nil
		}
	}
	if current {
		return "", nil
	}
	if occupied, err := d.inTheWay(ctx, source, folders, dirty); err != nil {
		return "", err
	} else if len(occupied) > 0 {
		return fmt.Sprintf("the branch %s holds %s where a carried file or its folder must be", branch, strings.Join(occupied, ", ")), nil
	}
	over, err := d.overwritten(ctx, source, dirty)
	if err != nil || len(over) == 0 {
		return "", err
	}
	return fmt.Sprintf("the switch to the branch %s would overwrite uncommitted files that differ there: %s", branch, strings.Join(over, ", ")), nil
}

// overwritten are those of dirty, uncommitted files of the worktree, that a
// switch to ref would overwrite, which git refuses: ref holds another content
// for them than HEAD does.
func (d *delivery) overwritten(ctx context.Context, ref string, dirty []string) ([]string, error) {
	if len(dirty) == 0 {
		return nil, nil
	}
	changed, err := d.differ(ctx, "HEAD", ref, dirty)
	var paths []string
	for _, c := range changed {
		paths = append(paths, c.path)
	}
	return paths, err
}

// change is a file two commits hold otherwise, and its git blob in the second,
// "" when it has none there.
type change struct{ path, blob string }

// differ are the files that the commits a and b hold otherwise, only those
// among paths when there are any.
func (d *delivery) differ(ctx context.Context, a, b string, paths []string) ([]change, error) {
	out, err := d.git.Run(ctx, append([]string{"diff", "--raw", "--no-abbrev", "-z", "--no-renames", a, b, "--"}, literal(paths)...)...)
	if err != nil {
		return nil, err
	}
	// Each is ":<mode> <mode> <blob> <blob> <status>", then its path.
	fields := split(out)
	var changed []change
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(fields[i])
		if len(meta) != 5 {
			return nil, fmt.Errorf("git diff --raw: %q is no change", fields[i])
		}
		c := change{path: fields[i+1], blob: meta[3]}
		if strings.Trim(c.blob, "0") == "" {
			c.blob = ""
		}
		changed = append(changed, c)
	}
	return changed, nil
}

// split are the values git's -z output ends with a NUL each.
func split(out string) []string {
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
}

// checkout is the folder of another checkout of the repository that is on the
// branch; "" when none is. The caller knows that this one isn't.
func (d *delivery) checkout(ctx context.Context, branch string) (string, error) {
	out, err := d.git.Run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	dir := ""
	for _, line := range split(out) {
		if v, ok := strings.CutPrefix(line, "worktree "); ok {
			dir = v
		} else if line == "branch refs/heads/"+branch {
			return dir, nil
		}
	}
	return "", nil
}

// UpdateStep is how the operator brings the checkout of git up to origin's
// branch base: without an upstream too, and when another checkout is on base,
// which git then doesn't switch this one to.
func UpdateStep(ctx context.Context, git gitx.Repo, base string) (string, error) {
	d := &delivery{git: git, base: base}
	current, err := d.isCurrent(ctx, base)
	if err != nil {
		return "", err
	}
	other := ""
	if !current {
		if other, err = d.checkout(ctx, base); err != nil {
			return "", err
		}
	}
	if other != "" {
		return fmt.Sprintf("bring the checkout up to date with `git fetch origin +refs/heads/%s:refs/remotes/origin/%s` and `git switch --detach origin/%s`, as the checkout %s is on %s", base, base, base, other, base), nil
	}
	return fmt.Sprintf("bring the checkout up to date with `git switch %s` and `git pull origin %s`", base, base), nil
}

// shellQuote is s as one word of a POSIX shell.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// dirty are those of paths with changes in the worktree or the index, the
// untracked ones included.
func (d *delivery) dirty(ctx context.Context, paths []string) ([]string, error) {
	out, err := d.git.Run(ctx, append([]string{"--no-optional-locks", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--"}, literal(paths)...)...)
	if err != nil {
		return nil, err
	}
	var dirty []string
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) > 3 { // "XY <path>"
			dirty = append(dirty, entry[3:])
		}
	}
	return dirty, nil
}

// literal are paths as git pathspecs that match each one exactly.
func literal(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, ":(literal)"+p)
	}
	return out
}

// branch2 is deliver.branch@2: deliver.branch, with with.carry a JSON array
// of paths, so a path may hold a comma, and with.only.
func (d *delivery) branch2(ctx context.Context) (steps.Result, error) {
	d.listed = true
	return d.branch(ctx)
}

// carry are the files with.carry names: separated by commas, or for
// deliver.branch@2 a JSON array of them. deliver.branch never reads its value
// as JSON: a path may start with "[", as one the journey builder carries may.
func (d *delivery) carry() ([]string, error) {
	value := d.in.With["carry"]
	var paths []string
	if d.listed {
		if value == "" {
			return nil, nil
		}
		if err := json.Unmarshal([]byte(value), &paths); err != nil {
			return nil, fmt.Errorf("with.carry is no JSON array of paths: %w", err)
		}
		return paths, nil
	}
	for _, p := range strings.Split(value, ",") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// clean refuses a worktree with uncommitted changes, but for the files
// with.carry names: what the run wrote before its branch, such as the
// journey builder's documents, which the switch carries onto the branch.
func (d *delivery) clean(ctx context.Context) error {
	carry, err := d.carry()
	if err != nil {
		return err
	}
	dirty, err := d.run(ctx, "--no-optional-locks", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return err
	}
	var others []string
	for _, entry := range strings.Split(dirty, "\x00") {
		// Each entry is "XY <path>".
		if entry != "" && (len(entry) < 4 || !slices.Contains(carry, entry[3:])) {
			others = append(others, strings.TrimSpace(entry))
		}
	}
	if len(others) > 0 {
		fix := "commit, stash or discard them"
		if d.in.With["only"] != "" {
			// A save's files: a commit on the base branch would keep the
			// checkout from coming up to date once the save is merged.
			fix = "commit them on a branch of their own, never on " + d.base + ", or stash or discard them"
		}
		return d.refuse(fix, "the worktree has uncommitted changes: %s", strings.Join(others, ", "))
	}
	return nil
}

// readPR reads pull request n as fetch.pr recorded it in the run folder.
func readPR(runDir string, n int) (*fetch.PR, error) {
	data, err := os.ReadFile(filepath.Join(runDir, fetch.PRFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no pull request is recorded in %s: run fetch.pr first", fetch.PRFile)
	}
	if err != nil {
		return nil, err
	}
	var pr fetch.PR
	if err := json.Unmarshal(data, &pr); err != nil {
		return nil, fmt.Errorf("%s: %w", fetch.PRFile, err)
	}
	if pr.Number != n || pr.HeadBranch == "" || pr.Base == "" || pr.HeadSHA == "" {
		return nil, fmt.Errorf("%s records pull request #%d, not #%d with its branches and head", fetch.PRFile, pr.Number, n)
	}
	return &pr, nil
}

// commit is deliver.commit: it commits the worktree's candidate tree, once
// checks.require finds every required check, and always the secret scan,
// passed on it (D13). Its inputs:
//
//   - issue or pr: what the commit is for, its Factory-Issue or Factory-PR
//     trailer; neither, with a subject, for a commit of neither, such as the
//     journey builder's docs pull request's;
//   - title, the issue's, for the subject "feat: implement #<issue> - <title>",
//     or subject, which replaces it;
//   - branch and attempt (optional): see onBranch and key.
//
// When HEAD carries this step's Factory-Step trailer the commit was already
// made, and is skipped, once its tree is shown to be certified too: an amended
// commit keeps its trailers. So is the commit an earlier run left, as before a
// rerun, when the worktree has nothing to add to it. The commit's tree is the
// certified one, object for object: it is made from that tree, not from the
// files again, and no hook or filter runs. A commit for a pull request
// (with.pr), a fix round of the review, with nothing to add commits nothing:
// HEAD, still certified, is recorded as the step's commit, with the result
// unchanged (#326). A fix round's commit then brings ProdCaptain's block of
// the pull request's description into agreement with the round's handoff
// (syncDescription), with.attempt as the round. Captures: sha, tree_sha and
// result (committed, skipped or unchanged).
func (d *delivery) commit(ctx context.Context) (steps.Result, error) {
	res, err := d.commitTree(ctx)
	if err != nil || res.Outcome.Status != steps.StatusOK {
		return res, err
	}
	// A fix round of the review (with.pr, with.attempt its round): what its
	// handoff says of the description goes into ProdCaptain's block before
	// the verifier reads it (#326).
	pr, err := d.number("pr")
	if err != nil || pr == 0 {
		return res, err
	}
	round, err := d.number("attempt")
	if err != nil {
		return steps.Result{}, err
	}
	if _, err := d.syncDescription(ctx, pr, 0, max(round, 1)); err != nil {
		return steps.Result{}, err
	}
	return res, nil
}

// commitTree is deliver.commit's commit, or its decision to keep HEAD.
func (d *delivery) commitTree(ctx context.Context) (steps.Result, error) {
	message, step, err := d.message()
	if err != nil {
		return steps.Result{}, err
	}
	if _, err := d.onBranch(ctx); err != nil {
		return steps.Result{}, err
	}
	head, err := d.run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return steps.Result{}, err
	}
	headTree, err := d.run(ctx, "rev-parse", head+"^{tree}")
	if err != nil {
		return steps.Result{}, err
	}
	tree, err := d.git.WorktreeTree(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	carried, err := d.run(ctx, "log", "-1", "--no-show-signature", "--format=%(trailers:key=Factory-Step,valueonly)", head, "--")
	if err != nil {
		return steps.Result{}, err
	}
	made := slices.ContainsFunc(strings.Split(carried, "\n"), func(t string) bool { return strings.TrimSpace(t) == step })
	if made && tree != headTree {
		return steps.Result{}, d.refuse("commit or discard them",
			"HEAD already carries Factory-Step %s, but the worktree has changes since", step)
	}
	if !made && tree == headTree {
		if made, err = d.earlierRuns(ctx, head, carried, step); err != nil {
			return steps.Result{}, err
		}
		pr, err := d.number("pr")
		if err != nil {
			return steps.Result{}, err
		}
		switch {
		case !made && pr != 0:
			// A fix round of the review that changed no file, as one that only
			// corrects the description or proves a finding (#326): no commit,
			// and the head stays the one the checks passed on.
			if required, err := d.certified(ctx, tree); err != nil || required.Outcome.Status != steps.StatusOK {
				return required, err
			}
			return d.committed(Commit{Step: step, SHA: head, Tree: tree}, Unchanged)
		case !made:
			if ok, err := d.closeoutNoChange(); err != nil {
				return steps.Result{}, err
			} else if ok {
				// A closeout whose agent reports done with nothing to change
				// (#71): no commit and no pull request; the report goes on the
				// issue, which is closed.
				if required, err := d.certified(ctx, tree); err != nil || required.Outcome.Status != steps.StatusOK {
					return required, err
				}
				if err := d.report(ctx); err != nil {
					return steps.Result{}, err
				}
				return d.committed(Commit{Step: step, SHA: head, Tree: tree}, NoChange)
			}
			return steps.Result{}, d.refuse("make the change the step should deliver", "nothing to commit: the worktree has no change")
		}
	}
	// The tree committed, or the commit kept, holds what the setup run
	// recorded, and nothing else, whatever changed since an earlier step.
	if d.listed {
		if err := d.recorded(ctx, tree); err != nil {
			return steps.Result{}, err
		}
	}
	if made {
		if required, err := d.certified(ctx, tree); err != nil || required.Outcome.Status != steps.StatusOK {
			return required, err
		}
		return d.committed(Commit{Step: step, SHA: head, Tree: tree}, "skipped")
	}

	if required, err := d.certified(ctx, tree); err != nil || required.Outcome.Status != steps.StatusOK {
		return required, err
	}
	if err := d.plainFiles(ctx, head, tree); err != nil {
		return steps.Result{}, err
	}
	// The index will hold the commit's tree. It may hold it already, from this
	// step before it was stopped; anything else staged would be lost.
	staged := true
	for _, t := range []string{head, tree} {
		same, err := d.holds(ctx, "diff-index", "--cached", "--quiet", t, "--")
		if err != nil {
			return steps.Result{}, err
		}
		staged = staged && !same
	}
	if staged {
		return steps.Result{}, d.refuse("unstage them with `git restore --staged .`", "the worktree has staged changes")
	}

	args := []string{"commit-tree", tree, "-p", head, "-m", message[0], "-m", message[1]}
	sign, err := d.config(ctx, "--type=bool", "commit.gpgSign") // commit-tree doesn't read it
	if err != nil {
		return steps.Result{}, err
	}
	if sign == "true" {
		args = append(args, "-S")
	}
	sha, err := d.run(ctx, args...)
	if err != nil {
		return steps.Result{}, err
	}
	// The index goes first: stopped between the two, the step finds no commit,
	// and the index it left is the one it wants.
	if _, err := d.run(ctx, "read-tree", tree); err != nil {
		return steps.Result{}, err
	}
	// Refused when HEAD is no longer at the commit's parent.
	if err := d.write(ctx, "update-ref", "-m", "commit: "+message[0], "HEAD", sha, head); err != nil {
		return steps.Result{}, err
	}
	d.written()
	return d.committed(Commit{Step: step, SHA: sha, Tree: tree}, "committed")
}

// earlierRuns reports whether head, which carries these Factory-Step trailers,
// is a commit that an earlier run left on the delivery branch. Any step of that
// run counts, as a fix from its review cycle may be the last one it made. One
// that is in origin/<base> doesn't: it was merged, and delivers nothing here.
// Nor does one this run has already taken for another step.
func (d *delivery) earlierRuns(ctx context.Context, head, carried, step string) (bool, error) {
	for _, c := range d.ledger.Commits {
		if c.SHA == head && c.Step != step {
			return false, nil
		}
	}
	earlier := slices.ContainsFunc(strings.Split(carried, "\n"), func(t string) bool {
		run, _, ok := strings.Cut(strings.TrimSpace(t), "/")
		return ok && run != d.in.RunID()
	})
	if !earlier {
		return false, nil
	}
	merged, err := d.holds(ctx, "merge-base", "--is-ancestor", head, "refs/remotes/origin/"+d.base)
	return !merged, err
}

// certified is checks.require's result on the worktree, whose tree must be
// tree, with the secret scan always required. With.documents, which only
// save-contracts may give, requires the secret scan alone (#198).
func (d *delivery) certified(ctx context.Context, tree string) (steps.Result, error) {
	in := d.in
	in.With = map[string]string{"checks": secretscan.CheckID, "documents": d.in.With["documents"]}
	required, err := checks.Runner{Getenv: d.getenv}.Require(ctx, in)
	if err != nil || required.Outcome.Status != steps.StatusOK {
		return required, err
	}
	if got := required.Captures["tree_sha"]; got != tree {
		return steps.Result{}, d.refuse("let nothing else write in the worktree", "the worktree changed during the commit, from the tree %s to %s", tree, got)
	}
	return required, nil
}

// commit2 is deliver.commit@2: deliver.commit, but the tree it commits, or
// that of the commit it keeps, must hold each file with.carry names (a JSON
// array, as for deliver.branch@2) at its version in with.only (a JSON object of
// paths and git blobs, "" for a deleted one), and differ from where HEAD left
// origin/<base> in no other file and no other version, not even one with.only
// names and with.carry doesn't. Save the contracts
// gives it the files the setup run left pending, and all it recorded.
func (d *delivery) commit2(ctx context.Context) (steps.Result, error) {
	d.listed = true
	return d.commit(ctx)
}

// recorded refuses the tree unless it is as commit2 requires.
func (d *delivery) recorded(ctx context.Context, tree string) error {
	var only map[string]string
	if err := json.Unmarshal([]byte(d.in.With["only"]), &only); err != nil || len(only) == 0 {
		return fmt.Errorf("%s needs with.only, a JSON object of paths and git blobs: %v", Commit2Name, err)
	}
	carry, err := d.carry()
	if err != nil {
		return err
	}
	fork, err := d.run(ctx, "merge-base", "refs/remotes/origin/"+d.base, "HEAD")
	if err != nil {
		return err
	}
	changes, err := d.differ(ctx, fork, tree, nil)
	if err != nil {
		return err
	}
	// What the tree holds at each of carry, "" for none.
	held := map[string]string{}
	if len(carry) > 0 {
		out, err := d.git.Run(ctx, append([]string{"ls-tree", "-z", tree, "--"}, literal(carry)...)...)
		if err != nil {
			return err
		}
		for _, entry := range split(out) {
			// "<mode> <type> <blob>\t<path>"
			if meta, p, ok := strings.Cut(entry, "\t"); ok {
				if fields := strings.Fields(meta); len(fields) == 3 {
					held[p] = fields[2]
				}
			}
		}
	}
	var other, changed, unchanged []string
	for _, c := range changes {
		want, ok := only[c.path]
		ok = ok && slices.Contains(carry, c.path) // the save's, and no other the record holds
		switch {
		case !ok && !slices.Contains(other, c.path):
			other = append(other, c.path)
		case ok && want != c.blob && !slices.Contains(changed, c.path):
			changed = append(changed, c.path)
		}
	}
	// Each of carry is a change the pull request shows, at its version.
	for _, p := range carry {
		if slices.ContainsFunc(changes, func(c change) bool { return c.path == p }) {
			continue
		}
		if held[p] != only[p] {
			changed = append(changed, p)
		} else {
			unchanged = append(unchanged, p)
		}
	}
	again := d.in.AbandonThenRerun()
	if d.publishing {
		// The save's commit is made: the save, run again, finds the files
		// only once it is undone.
		again = d.redo(d.ledger.Branch)
	}
	if len(unchanged) > 0 {
		return &refusal{reason: fmt.Sprintf("the pull request wouldn't show %s, as origin/%s holds %s as the setup run wrote %s, so the save no longer holds what it listed",
			strings.Join(unchanged, ", "), d.base, plural(len(unchanged), "it", "them"), plural(len(unchanged), "it", "them")),
			next: "see what origin/" + d.base + " holds now; then " + again}
	}
	if len(other) == 0 && len(changed) == 0 {
		return nil
	}
	var reasons, fixes []string
	if len(changed) > 0 {
		reasons = append(reasons, strings.Join(changed, ", ")+" changed since the setup run wrote them")
		command, lost, blocking := PutBack(ctx, d.git, changed, only)
		if len(blocking) > 0 {
			fixes = append(fixes, BlockingStep(blocking))
		}
		if len(lost) > 0 {
			fixes = append(fixes, "commit "+strings.Join(changed, ", ")+" yourself, as git doesn't hold the version of "+strings.Join(lost, ", ")+" the setup run wrote")
		} else {
			fixes = append(fixes, "put back the setup run's version of "+strings.Join(changed, ", ")+" with `"+command+"`, once you have kept any edit you need")
		}
	}
	if len(other) > 0 {
		reasons = append(reasons, "the pull request would also hold "+strings.Join(other, ", ")+", which the save didn't list as the setup run's to save")
		fixes = append(fixes, "take "+strings.Join(other, ", ")+" out of the worktree and of the branch")
	}
	if d.publishing {
		// The save's commit is made: the fixes, then the commit undone, and
		// the save run again.
		return &refusal{reason: strings.Join(reasons, "; ") + ", so this run would save a version nobody approved", next: d.redo(d.ledger.Branch, fixes...)}
	}
	return &refusal{reason: strings.Join(reasons, "; ") + ", so this run would save a version nobody approved",
		next: strings.Join(fixes, "; then ") + "; then " + again}
}

// PutBack is the command that puts each of paths back as blobs records it, its
// git blob or "" for a file deleted, with nothing of it staged and its folder
// made again; it changes nothing when git no longer holds one of the blobs. Lost are those whose version git doesn't hold; blocking are what
// the worktree holds where they must go: a folder or a link at one of paths, or
// a file where a folder of theirs must be.
func PutBack(ctx context.Context, git gitx.Repo, paths []string, blobs map[string]string) (command string, lost, blocking []string) {
	var back, kept, folders, written []string
	for _, p := range paths {
		// A redirection writes through a link, into another file.
		if info, err := os.Lstat(filepath.Join(git.Dir, p)); err == nil && (info.IsDir() || info.Mode()&fs.ModeSymlink != 0) && !slices.Contains(blocking, p) {
			blocking = append(blocking, p)
		}
		blob := blobs[p]
		if blob == "" {
			kept, back = append(kept, p), append(back, "rm -f -- "+shellQuote(p))
			continue
		}
		if _, err := git.Run(ctx, "cat-file", "-e", blob+"^{blob}"); err != nil {
			lost = append(lost, p)
			continue
		}
		kept, back = append(kept, p), append(back, "git cat-file blob "+blob+" > "+shellQuote(p))
		if !slices.Contains(written, blob) {
			written = append(written, blob)
		}
		dir := path.Dir(p)
		if dir == "." || slices.Contains(folders, dir) {
			continue
		}
		folders = append(folders, dir)
		for d := dir; d != "." && d != "/"; d = path.Dir(d) {
			if info, err := os.Lstat(filepath.Join(git.Dir, d)); err == nil && !info.IsDir() && !slices.Contains(blocking, d) {
				blocking = append(blocking, d)
			}
		}
	}
	if len(kept) == 0 {
		return "", lost, blocking
	}
	commands := append(present(written), "git --literal-pathspecs reset --quiet -- "+quoteAll(kept))
	if len(folders) > 0 {
		commands = append(commands, "mkdir -p -- "+quoteAll(folders))
	}
	return strings.Join(append(commands, back...), " && "), lost, blocking
}

// BlockingStep is the step that moves blocking, which stand where files to put
// back, or their folders, must be.
func BlockingStep(blocking []string) string {
	return fmt.Sprintf("move %s out of the way, as %s where a file to put back, or its folder, must be", strings.Join(blocking, ", "), plural(len(blocking), "it stands", "they stand"))
}

// message is the commit's subject and its trailers, and the step they name.
func (d *delivery) message() (message [2]string, step string, err error) {
	if step, err = d.key("/"); err != nil {
		return message, "", err
	}
	issue, err := d.number("issue")
	if err != nil {
		return message, "", err
	}
	pr, err := d.number("pr")
	if err != nil {
		return message, "", err
	}
	// One line each: text with a newline could add a trailer.
	subject, title := oneLine(d.in.With["subject"]), oneLine(d.in.With["title"])
	switch {
	case issue != 0 && pr != 0:
		return message, "", errors.New("deliver.commit needs with.issue or with.pr, and not both")
	case issue == 0 && pr == 0 && subject == "":
		return message, "", errors.New("deliver.commit needs with.issue or with.pr, or with.subject for a commit of neither, such as a docs pull request's")
	}
	trailers := "Factory-Run: " + d.in.RunID() + "\nFactory-Step: " + step
	switch {
	case pr != 0:
		trailers += fmt.Sprintf("\nFactory-PR: #%d", pr)
	case issue != 0:
		trailers += fmt.Sprintf("\nFactory-Issue: #%d", issue)
	}
	if subject == "" {
		if issue == 0 || title == "" {
			return message, "", errors.New("deliver.commit needs with.subject, or with.issue and with.title")
		}
		subject = fmt.Sprintf("feat: implement #%d - %s", issue, title)
	}
	return [2]string{subject, trailers}, step, nil
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// committed records c as the step's commit and the run's last, the one
// deliver.push publishes.
func (d *delivery) committed(c Commit, result string) (steps.Result, error) {
	others := slices.DeleteFunc(d.ledger.Commits, func(have Commit) bool { return have.Step == c.Step })
	d.ledger.Commits = append(others, c)
	return d.done(map[string]string{"sha": c.SHA, "tree_sha": c.Tree, "result": result})
}

// config is a git setting, or "" when it isn't set.
func (d *delivery) config(ctx context.Context, args ...string) (string, error) {
	out, err := d.run(ctx, append([]string{"config", "--get"}, args...)...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return out, err
}

// plainFiles refuses a commit of files that git converts between the worktree
// and its objects, as Git LFS does, or as it does with line endings. The
// candidate tree holds files as they are on disk, so committing it would
// replace a file nobody changed with its converted content, or store one that
// git would have converted.
func (d *delivery) plainFiles(ctx context.Context, head, tree string) error {
	const why = "deliveries commit files as they are on disk, and git converts %s"
	const fix = "turn the conversion off, or deliver this change yourself"
	crlf, err := d.config(ctx, "core.autocrlf")
	if err != nil {
		return err
	}
	if strings.EqualFold(crlf, "true") {
		return d.refuse(fix, why, "every text file here (core.autocrlf is true)")
	}
	tmp, err := os.MkdirTemp("", "prodcaptain-index-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	scratch := d.git
	scratch.Env = append(slices.Clone(d.git.Env), "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	changed, present, err := d.attributeIndex(ctx, scratch, head, tree)
	if err != nil {
		return err
	}
	out, err := scratch.RunInput(ctx, changed, "check-attr", "-z", "--stdin", "filter", "ident", "working-tree-encoding", "eol")
	if err != nil {
		return err
	}
	fields := strings.Split(out, "\x00") // <path> <attribute> <value>, again and again
	for i := 0; i+2 < len(fields); i += 3 {
		path, attr, value := fields[i], fields[i+1], fields[i+2]
		if value == "unspecified" || value == "unset" || attr == "eol" && value != "crlf" {
			continue
		}
		return d.refuse(fix, why, fmt.Sprintf("%s (its %s attribute is %s)", path, attr, value))
	}

	converted, err := converted(ctx, scratch, present, tree)
	if err != nil {
		return err
	}
	if len(converted) > 0 {
		return d.refuse("give them LF line endings and run the checks again, or "+fix, why, strings.Join(converted, ", ")+" (from CRLF to LF line endings)")
	}
	return nil
}

// attributeIndex fills scratch's temporary index with head's tree, and gives
// the files tree changes from head, and those of them it still has, each ended
// by a NUL. Git reads a folder's attributes from its .gitattributes file, and
// when there is none, from the index. So the index keeps no .gitattributes that
// the candidate deleted or made a link, which git doesn't follow, and such a
// link is in neither list: every command on this index sees the attributes of
// the candidate.
func (d *delivery) attributeIndex(ctx context.Context, scratch gitx.Repo, head, tree string) (changed, present string, err error) {
	if _, err := scratch.Run(ctx, "read-tree", head); err != nil {
		return "", "", err
	}
	out, err := d.git.Run(ctx, "diff-tree", "-r", "-z", "--no-renames", "--raw", head, tree)
	if err != nil {
		return "", "", err
	}
	var all, kept, gone strings.Builder
	fields := strings.Split(out, "\x00") // :<mode> <new mode> <oid> <new oid> <status>, <path>, again and again
	for i := 0; i+1 < len(fields); i += 2 {
		meta, name := strings.Fields(fields[i]), fields[i+1]
		if len(meta) != 5 {
			return "", "", fmt.Errorf("git diff-tree printed %q", fields[i])
		}
		mode, oid := meta[1], meta[3]
		if path.Base(name) == ".gitattributes" && !strings.HasPrefix(mode, "100") {
			fmt.Fprintf(&gone, "0 %s\t%s\x00", oid, name)
			continue
		}
		all.WriteString(name + "\x00")
		if mode != "000000" {
			kept.WriteString(name + "\x00")
		}
	}
	if gone.Len() > 0 {
		if _, err := scratch.RunInput(ctx, gone.String(), "update-index", "-z", "--index-info"); err != nil {
			return "", "", err
		}
	}
	return all.String(), kept.String(), nil
}

// converted is the files of tree, among paths, that git itself would store
// otherwise, by the text and eol attributes and core.autocrlf. Git says so, as
// the answer also depends on a file's content and on what head holds: it adds
// them to scratch, the index of attributeIndex. No file may have a filter
// attribute, whose command would run.
func converted(ctx context.Context, scratch gitx.Repo, paths, tree string) ([]string, error) {
	// The candidate tree has each file's own mode and symlinks, so git keeps
	// them too; safecrlf would refuse a conversion before it is seen.
	args := []string{"-c", "core.fileMode=true", "-c", "core.symlinks=true", "-c", "core.safecrlf=false"}
	// check-attr shows a filter of one of these names as no filter at all.
	for _, name := range []string{"unset", "unspecified"} {
		args = append(args, "-c", "filter."+name+".clean=", "-c", "filter."+name+".process=", "-c", "filter."+name+".required=false")
	}
	if _, err := scratch.RunInput(ctx, paths, append(args, "update-index", "--add", "--replace", "-z", "--stdin")...); err != nil {
		return nil, err
	}
	out, err := scratch.Run(ctx, "diff-index", "--cached", "-z", "--name-only", "--diff-filter=M", tree, "--")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

// push is deliver.push: origin's branch gets the last commit deliver.commit
// made or found in this run, unless it is there already. A HEAD anywhere else
// is refused: no check certified what it holds. The branch is with.branch or
// the run's. The commit is pushed by its SHA, never with force, and never to the base branch, to
// origin's default branch or to a tag. Captures: head and result (pushed or
// skipped).
func (d *delivery) push(ctx context.Context) (steps.Result, error) {
	branch, err := d.onBranch(ctx)
	if err != nil {
		return steps.Result{}, err
	}
	if len(d.ledger.Commits) == 0 {
		return steps.Result{}, errors.New("no commit to push: run deliver.commit first")
	}
	certified := d.ledger.Commits[len(d.ledger.Commits)-1].SHA
	if err := d.originIsRepo(ctx); err != nil {
		return steps.Result{}, err
	}
	origin, err := d.origin(ctx, branch)
	if err != nil {
		return steps.Result{}, err
	}
	if branch == origin.defaultBranch {
		return steps.Result{}, d.refuse("use a feature branch", "a run never pushes origin's default branch %s", branch)
	}
	head, err := d.run(ctx, "rev-parse", "HEAD")
	if err != nil {
		return steps.Result{}, err
	}
	if head != certified {
		return steps.Result{}, d.refuse("keep any later work on another branch and run `git reset --keep "+certified+"`",
			"HEAD is at %s, not at %s, the commit the checks certified", head, certified)
	}
	result := "skipped"
	if origin.head != head {
		err := d.write(ctx, "push", "--quiet", "--no-follow-tags", "origin", head+":refs/heads/"+branch)
		var gitErr *gitx.Error
		if errors.As(err, &gitErr) && strings.Contains(gitErr.Stderr, "[rejected]") {
			// Merging them here moves HEAD off the certified commit, so only a
			// new run can deliver them.
			return steps.Result{}, &refusal{
				reason: fmt.Sprintf("origin/%s has commits HEAD doesn't, and a run never forces a push", branch),
				next: "to drop them, delete origin's branch, then `prodcaptain resume " + d.in.RunID() + "`; " +
					"to keep them, bring them into the local branch, " + d.in.AbandonThenRerun(),
			}
		}
		if err != nil {
			return steps.Result{}, err
		}
		d.written()
		result = "pushed"
	}
	d.ledger.Pushed = head
	if err := d.record(); err != nil {
		return steps.Result{}, err
	}
	// In Local CI, the result goes on the head as soon as it is there, before
	// the pull request's workflow reaches its gate (ADR-029).
	if _, err := d.postLocal(ctx, head, d.ledger.Commits[len(d.ledger.Commits)-1].Tree); err != nil {
		return steps.Result{}, err
	}
	return d.done(map[string]string{"head": head, "result": result})
}

// originIsRepo refuses an origin that isn't the profile's github.repo, where
// the pull request is looked for and opened, or that pushes to another
// repository than the one it fetches from: what the run read there would say
// nothing of what it writes.
func (d *delivery) originIsRepo(ctx context.Context) error {
	fetch, err := d.run(ctx, "remote", "get-url", "origin")
	if err != nil {
		return err
	}
	want, err := d.remoteID(fetch)
	if err != nil {
		return err
	}
	if err := d.isRepo(ctx, want); err != nil {
		return err
	}
	pushes, err := d.run(ctx, "remote", "get-url", "--push", "--all", "origin")
	if err != nil {
		return err
	}
	for _, push := range strings.Split(pushes, "\n") {
		got, err := d.remoteID(push)
		if err != nil {
			return err
		}
		// Case is ignored as in isRepo, which has found want to be GitHub's.
		if !strings.EqualFold(got, want) {
			return d.refuse("make origin's push URL name the repository it fetches from", "origin pushes to %s but fetches from %s", got, want)
		}
	}
	return nil
}

// isRepo refuses id, origin's identity, unless it is that of github.repo, by
// either URL GitHub gives for it. GitHub's names ignore case.
func (d *delivery) isRepo(ctx context.Context, id string) error {
	out, err := d.gh.Read(ctx, "repo", "view", d.repo, "--json", "url,sshUrl")
	if err != nil {
		return err
	}
	var repo struct {
		URL    string `json:"url"`
		SSHURL string `json:"sshUrl"`
	}
	if err := json.Unmarshal(out, &repo); err != nil || repo.URL == "" {
		return d.refuse("check `gh repo view "+d.repo+" --json url`", "gh printed no URL for %s, so origin can't be compared with it", d.repo)
	}
	for _, u := range []string{repo.URL, repo.SSHURL} {
		if u == "" {
			continue
		}
		if got, err := d.remoteID(u); err == nil && strings.EqualFold(got, id) {
			return nil
		}
	}
	return d.refuse("point origin at "+repo.URL+" with `git remote set-url`, or correct github.repo in the profile",
		"origin is %s, not the profile's repository %s", id, d.repo)
}

var defaultPorts = map[string]string{"ssh": "22", "git+ssh": "22", "https": "443", "http": "80", "git": "9418"}

// remoteID is the identity of a remote's URL, whatever its form: <host>/<path>
// with the host in lower case, its port when it isn't the scheme's own, and no
// user, trailing slash or .git; or the real path of a local one. It never holds
// a credential, and neither does its error.
func (d *delivery) remoteID(remote string) (string, error) {
	var host, path string
	colon := strings.Index(remote, ":")
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil || u.Host == "" && u.Scheme != "file" {
			return "", d.refuse("fix it with `git remote set-url`", "origin has a malformed URL (not shown, as it can hold a credential)")
		}
		if u.Scheme == "file" {
			return d.localID(u.Path), nil
		}
		host, path = strings.ToLower(u.Hostname()), u.Path
		if p := u.Port(); p != "" && p != defaultPorts[u.Scheme] {
			host += ":" + p
		}
	case colon > 0 && !strings.Contains(remote[:colon], "/"): // [user@]host:path
		host, path = strings.ToLower(remote[strings.LastIndex(remote[:colon], "@")+1:colon]), remote[colon+1:]
	default:
		return d.localID(remote), nil
	}
	return host + "/" + strings.TrimSuffix(strings.Trim(path, "/"), ".git"), nil
}

func (d *delivery) localID(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(d.in.ProjectRoot, path)
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}
