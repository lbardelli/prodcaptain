package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// docTriage is the doc triage workflow (J6). It runs on demand only: no
// workflow, hook or timer starts it (D2, TestDocTriageHasNoSchedule).
const docTriage = onboarding.DocTriage

// neverTriaged is the last triage date of a project with no completed
// doc-triage run.
const neverTriaged = "never"

// homeDocs is Home's Docs progress (J6, D2): the open issues that carry the
// profile's docs label, and the date of the last completed doc-triage run,
// with the workflows whose cards the part shows.
type homeDocs struct {
	// Label is github.docs_label. OpenIssues counts the open issues that
	// carry it in every profile repository doc triage publishes to,
	// github.repo and each github.repos[]; it is null when any of them
	// couldn't be read, and Problem then says which and why.
	Label      string `json:"label,omitempty"`
	OpenIssues *int   `json:"open_issues"`
	Problem    string `json:"problem,omitempty"`
	// LastTriage is the local date, YYYY-MM-DD, the last completed
	// doc-triage run of the project ended, or "never"; LastTriageRun is
	// that run.
	LastTriage    string   `json:"last_triage"`
	LastTriageRun string   `json:"last_triage_run,omitempty"`
	Cards         []string `json:"cards"`
}

// docsProgress is the Docs progress of p's project, from its runs and a read
// of each profile repository's issues, which it asks for only when the
// profile names a docs label. github.repo's read is read, Home's one read of
// it, which the citations share.
func docsProgress(p *profile.Profile, projectRuns []runs.Info, read *issueRead) *homeDocs {
	d := &homeDocs{LastTriage: neverTriaged, Cards: []string{docTriage}}
	var last time.Time
	for _, r := range projectRuns {
		if r.Workflow != docTriage || r.Status != runs.Completed {
			continue
		}
		if at := endedAt(r); d.LastTriageRun == "" || at.After(last) {
			last, d.LastTriageRun = at, r.ID
		}
	}
	if d.LastTriageRun != "" {
		d.LastTriage = last.Local().Format(time.DateOnly)
	}
	var shape struct {
		GitHub struct {
			DocsLabel string `json:"docs_label"`
			Repos     []struct {
				Repo string `json:"repo"`
			} `json:"repos"`
		} `json:"github"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		d.Problem = err.Error()
		return d
	}
	if d.Label = strings.TrimSpace(shape.GitHub.DocsLabel); d.Label == "" {
		d.Problem = "the profile names no docs label (github.docs_label)"
		return d
	}
	// The repositories publish.issues may file a docs issue in: github.repo,
	// then each github.repos[], as publish reads them.
	reads := []*issueRead{read}
	seen := []string{read.repo}
	for _, r := range shape.GitHub.Repos {
		if r.Repo != "" && !slices.Contains(seen, r.Repo) {
			seen = append(seen, r.Repo)
			reads = append(reads, &issueRead{a: read.a, worktree: read.worktree, repo: r.Repo})
		}
	}
	var all [][]ghIssue
	for _, r := range reads {
		if r.repo == "" && len(reads) > 1 {
			continue // github.repos[] alone names the repositories
		}
		pages, problem := r.issues()
		if r.noGH {
			problem += ": install GitHub's CLI to count the open documentation issues"
		}
		if problem != "" {
			d.Problem = problem
			return d
		}
		all = append(all, pages...)
	}
	n := 0
	for _, page := range all {
		for _, it := range page {
			if it.PR != nil || !strings.EqualFold(it.State, "open") {
				continue
			}
			for _, l := range it.Labels {
				// GitHub matches label names regardless of case.
				if strings.EqualFold(strings.TrimSpace(l.Name), d.Label) {
					n++
					break
				}
			}
		}
	}
	d.OpenIssues = &n
	return d
}

// endedAt is when run r last completed: the time of its event log's last
// successful run_end; its creation time when the log has none.
func endedAt(r runs.Info) time.Time {
	at := r.CreatedAt
	log, err := r.EventLog()
	if err != nil {
		return at
	}
	lines := bufio.NewScanner(bytes.NewReader(log))
	lines.Buffer(nil, len(log)+1)
	for lines.Scan() {
		rec, err := audit.ParseRecord(lines.Bytes())
		if err != nil || rec.Type != audit.EventRunEnd || rec.Data["outcome"] != "success" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, rec.Timestamp); err == nil {
			at = t
		}
	}
	return at
}
