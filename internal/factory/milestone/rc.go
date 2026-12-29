package milestone

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"prodcaptain/internal/runs"
)

// The release-candidate branch (J3b.9, ADR-028): before its round, a
// milestone run creates RC/<slug> on origin from the base branch, or reuses
// the one it, or an earlier run of the milestone, recorded. It records the
// branch in its ledger, in its run folder's runs.TargetFile, which each of
// its children gets too, and as a marker line in the milestone's
// description on GitHub, which a rename keeps.

// RCPrefix starts the name of every release-candidate branch.
const RCPrefix = "RC/"

// rcMarker is the line of a milestone's description that records its
// release-candidate branch.
var rcMarker = regexp.MustCompile(`(?m)^<!-- prodcaptain:rc (\S+) -->[ \t]*$`)

// RCMarker is the line of a milestone's description that records branch as
// its release-candidate branch.
func RCMarker(branch string) string { return "<!-- prodcaptain:rc " + branch + " -->" }

// RecordedRC is the release-candidate branch a milestone's description
// records: the last marker line's; "" when it has none.
func RecordedRC(description string) string {
	all := rcMarker.FindAllStringSubmatch(description, -1)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1][1]
}

// notRCSlug is a run of characters a slug doesn't hold.
var notRCSlug = regexp.MustCompile(`[^a-z0-9]+`)

// RCSlug is the slug of a milestone's title: in lowercase, each run of
// characters other than letters and digits one "-", none at either end. A
// title with no letter or digit gives milestone-<number>.
func RCSlug(title string, number int) string {
	slug := strings.Trim(notRCSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if slug == "" {
		slug = "milestone-" + strconv.Itoa(number)
	}
	return slug
}

// CompareURL is the link that compares branch with base on GitHub.
func CompareURL(repo, base, branch string) string {
	return "https://github.com/" + repo + "/compare/" + base + "..." + branch
}

// milestoneDescription reads the milestone's description.
func (m *milestoneRun) milestoneDescription(ctx context.Context) (string, error) {
	n := m.ledger.Milestone.Number
	out, err := m.gh.Read(ctx, "api", "repos/"+m.ledger.Repo+"/milestones/"+strconv.Itoa(n))
	if err != nil {
		return "", err
	}
	var ms struct {
		Number      int     `json:"number"`
		Description *string `json:"description"`
	}
	if err := json.Unmarshal(out, &ms); err != nil || ms.Number != n {
		return "", fmt.Errorf("gh api milestones/%d printed no milestone", n)
	}
	if ms.Description == nil {
		return "", nil
	}
	return *ms.Description, nil
}

// onOrigin is the commit branch is at on origin; "" when origin has no such
// branch.
func (m *milestoneRun) onOrigin(ctx context.Context, branch string) (string, error) {
	out, err := m.git.Run(ctx, "ls-remote", "--heads", "origin", "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if sha, ref, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && ref == "refs/heads/"+branch {
			return sha, nil
		}
	}
	return "", nil
}

// stageRC chooses the milestone's release-candidate branch, creates it on
// origin from the base branch when origin doesn't have it, and records it
// (J3b.9): in the ledger first, so a resume, which reuses it, finishes what
// a stop left half-way; then in the run folder's target; then in the
// milestone's description. The branch is the one the ledger records, else
// the one the milestone's description records, else RC/<slug>, or
// RC/<slug>-<number> when RC/<slug> holds a branch the milestone didn't
// record. With both taken, the run fails before its round, naming both, and
// changes neither.
func (m *milestoneRun) stageRC(ctx context.Context) error {
	if m.ledger.Milestone.Number <= 0 {
		return fmt.Errorf("the run has no milestone yet: milestone.issues comes first")
	}
	base := m.settings.GitHub.BaseBranch
	description, err := m.milestoneDescription(ctx)
	if err != nil {
		return err
	}
	if m.ledger.RC == nil {
		branch := RecordedRC(description)
		if branch == "" {
			slug := RCSlug(m.ledger.Milestone.Title, m.ledger.Milestone.Number)
			first, second := RCPrefix+slug, RCPrefix+slug+"-"+strconv.Itoa(m.ledger.Milestone.Number)
			for _, name := range []string{first, second} {
				sha, err := m.onOrigin(ctx, name)
				if err != nil {
					return err
				}
				if sha == "" {
					branch = name
					break
				}
			}
			if branch == "" {
				return m.refuse("rename or remove one of the two branches on GitHub, or record the one to use as a line `"+RCMarker("<branch>")+"` in the milestone's description",
					"the release-candidate branches %s and %s both hold a branch milestone %d didn't record, so the run can't stage the milestone, and changed neither", first, second, m.ledger.Milestone.Number)
			}
		}
		m.ledger.RC = &RC{Branch: branch, Base: base, Compare: CompareURL(m.ledger.Repo, base, branch)}
		if err := m.save(); err != nil {
			return err
		}
	}
	rc := m.ledger.RC
	sha, err := m.onOrigin(ctx, rc.Branch)
	if err != nil {
		return err
	}
	if sha == "" {
		tracking := "refs/remotes/origin/" + base
		if _, err := m.git.Run(ctx, "fetch", "--quiet", "--no-tags", "origin", "+refs/heads/"+base+":"+tracking); err != nil {
			return err
		}
		from, err := m.git.Run(ctx, "rev-parse", "--verify", tracking+"^{commit}")
		if err != nil {
			return err
		}
		if _, err := m.git.Run(ctx, "push", "--quiet", "origin", strings.TrimSpace(from)+":refs/heads/"+rc.Branch); err != nil {
			return err
		}
	}
	if err := runs.WriteTarget(m.in.RunDir, rc.Branch, m.in.RunID()); err != nil {
		return err
	}
	if !rc.Described {
		if RecordedRC(description) != rc.Branch {
			text := strings.TrimRight(description, "\n")
			if text != "" {
				text += "\n\n"
			}
			text += RCMarker(rc.Branch) + "\n"
			if _, err := m.gh.Write(ctx, "api", "-X", "PATCH", "repos/"+m.ledger.Repo+"/milestones/"+strconv.Itoa(m.ledger.Milestone.Number),
				"-f", "description="+text); err != nil {
				return err
			}
		}
		rc.Described = true
		if err := m.save(); err != nil {
			return err
		}
	}
	return nil
}
