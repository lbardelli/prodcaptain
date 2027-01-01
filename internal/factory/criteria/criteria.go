// Package criteria keeps the acceptance criteria a delivery couldn't confirm
// (J3.10, #289): one record per issue, in
// ~/.prodcaptain/criteria/<project>/<issue>.json, with the run and the pull
// request that left them, and each one's outcome once the operator records
// it. The record outlives the run: deleting the run folder leaves it.
//
// deliver.pr writes it, and readiness again, from the implementation's
// handoff; `prodcaptain criteria` records an outcome. Every write is atomic,
// under the project's lock.
package criteria

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"prodcaptain/internal/engine/stateio"
)

// The outcomes of a criterion not confirmed (J3.10).
const (
	Confirmed = "confirmed"
	NotMet    = "not-met"
)

// Criterion is one acceptance criterion the run couldn't confirm, and its
// outcome once recorded: confirmed or not met, with the operator's note.
// Recorded counts the outcomes recorded for it, each a new one: the marker of
// the comment that posts an outcome on the issue carries it, so a retry of
// the same outcome never posts it twice.
type Criterion struct {
	N         int    `json:"n"`
	Criterion string `json:"criterion"`
	// Finding is the ID of the accepted review finding the criterion was
	// left from (#326): its fix step said what evidence no step of the run
	// can produce, and the verifier agreed. Empty for one the implementation
	// listed.
	Finding  string  `json:"finding,omitempty"`
	Outcome  *string `json:"outcome"`
	Note     string  `json:"note"`
	Recorded int     `json:"recorded,omitempty"`
}

// Item is a criterion to record: its text, and the finding it was left from,
// if any.
type Item struct {
	Criterion string
	Finding   string
}

// Line is a criterion as the readiness comment and status list it. Its text
// is joined onto one line, and spaces within it are kept: a command it
// names, as one criteria.commands records (#68), reads as it was given.
func (x Criterion) Line() string {
	text := JoinLines(x.Criterion)
	if x.Finding != "" {
		text += " (finding " + x.Finding + ")"
	}
	if x.Outcome == nil {
		return fmt.Sprintf("%d. %s: not confirmed", x.N, text)
	}
	line := fmt.Sprintf("%d. %s: %s", x.N, text, *x.Outcome)
	if strings.TrimSpace(x.Note) != "" {
		line += " (" + oneLine(x.Note) + ")"
	}
	return line
}

// Record is <issue>.json: the criteria the delivery of Issue, in Repo, by
// pull request PR and run Run, couldn't confirm.
type Record struct {
	Repo     string      `json:"repo"`
	Issue    int         `json:"issue"`
	PR       int         `json:"pr"`
	Run      string      `json:"run"`
	Criteria []Criterion `json:"criteria"`
}

// Open is the criteria with no outcome yet.
func (r Record) Open() []Criterion {
	var out []Criterion
	for _, x := range r.Criteria {
		if x.Outcome == nil {
			out = append(out, x)
		}
	}
	return out
}

// AllConfirmed tells whether every criterion is confirmed: the issue then
// closes.
func (r Record) AllConfirmed() bool {
	for _, x := range r.Criteria {
		if x.Outcome == nil || *x.Outcome != Confirmed {
			return false
		}
	}
	return len(r.Criteria) > 0
}

// Dir is the folder of a project's records.
func Dir(home, project string) string { return filepath.Join(home, "criteria", project) }

// Path is the record of a project's issue.
func Path(home, project string, issue int) string {
	return filepath.Join(Dir(home, project), strconv.Itoa(issue)+".json")
}

// lockName is the project's lock, beside its records.
const lockName = "criteria.lock"

// Read reads the record of a project's issue; ok is false when it has none.
func Read(home, project string, issue int) (r Record, ok bool, err error) {
	path := Path(home, project, issue)
	data, err := os.ReadFile(path) // #nosec G304 -- ProdCaptain's own record
	if errors.Is(err, fs.ErrNotExist) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, false, fmt.Errorf("%s: %w", path, err)
	}
	return r, true, nil
}

// ForRun is the record run left for its issue, the run's own: none when the
// issue has no record, or when a later run of the issue wrote it, which then
// carries them.
func ForRun(home, project string, issue int, run string) (Record, bool, error) {
	if issue <= 0 {
		return Record{}, false, nil
	}
	r, ok, err := Read(home, project, issue)
	if err != nil || !ok || r.Run != run {
		return Record{}, false, err
	}
	return r, true, nil
}

// List is every record of a project, by issue.
func List(home, project string) ([]Record, error) {
	entries, err := os.ReadDir(Dir(home, project))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, e := range entries {
		n, err := strconv.Atoi(strings.TrimSuffix(e.Name(), ".json"))
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || err != nil || n <= 0 {
			continue
		}
		r, ok, err := Read(home, project, n)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Record) int { return a.Issue - b.Issue })
	return out, nil
}

// Save records the criteria the delivery of issue by pull request pr, in run,
// couldn't confirm, from its handoff's texts. Each outcome already recorded
// for the same criterion of the same pull request is kept, as after a re-run
// that reuses it; a record of another pull request is replaced, as a new
// delivery's criteria are tried again. With no text, a record of the same
// pull request is removed, as its body closes the issue again; one of another
// is left. It returns the record as written.
func Save(home, project, repo string, issue, pr int, run string, texts []string) (Record, error) {
	items := make([]Item, 0, len(texts))
	for _, t := range texts {
		items = append(items, Item{Criterion: t})
	}
	return SaveItems(home, project, repo, issue, pr, run, items)
}

// SaveItems is Save for criteria that may each name the finding they were
// left from. The same text from the same finding, or with no finding, counts
// once.
func SaveItems(home, project, repo string, issue, pr int, run string, items []Item) (Record, error) {
	if issue <= 0 {
		return Record{}, nil
	}
	var unique []Item
	for _, x := range items {
		if !slices.Contains(unique, x) {
			unique = append(unique, x)
		}
	}
	items = unique
	if len(items) == 0 {
		// Nothing to record: only a record already there is looked at.
		if _, had, err := Read(home, project, issue); err != nil || !had {
			return Record{}, err
		}
	}
	unlock, err := lock(home, project)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	old, had, err := Read(home, project, issue)
	if err != nil {
		return Record{}, err
	}
	same := had && old.PR == pr && strings.EqualFold(old.Repo, repo)
	if len(items) == 0 {
		if same {
			if err := os.Remove(Path(home, project, issue)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return Record{}, err
			}
		}
		return Record{}, nil
	}
	r := Record{Repo: repo, Issue: issue, PR: pr, Run: run, Criteria: []Criterion{}}
	for i, item := range items {
		x := Criterion{N: i + 1, Criterion: item.Criterion, Finding: item.Finding}
		if same {
			// The outcome of the same criterion and finding; else of the
			// same criterion before it gained or lost its findings' IDs, as
			// when a moved finding names a recorded criterion (#68).
			for _, o := range old.Criteria {
				if o.Criterion == item.Criterion && o.Finding == item.Finding {
					x.Outcome, x.Note, x.Recorded = o.Outcome, o.Note, o.Recorded
				}
			}
			for _, o := range old.Criteria {
				if x.Outcome == nil && o.Criterion == item.Criterion && (o.Finding == "" || item.Finding == "" || strings.HasPrefix(item.Finding, o.Finding+", ")) &&
					!slices.ContainsFunc(items, func(y Item) bool { return y.Criterion == o.Criterion && y.Finding == o.Finding }) {
					x.Outcome, x.Note, x.Recorded = o.Outcome, o.Note, o.Recorded
				}
			}
		}
		r.Criteria = append(r.Criteria, x)
	}
	if same && sameRecord(old, r) {
		return old, nil
	}
	return r, stateio.WriteJSONDurable(Path(home, project, issue), r)
}

func sameRecord(a, b Record) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

// SetOutcome records criterion n's outcome, confirmed or not-met, with the
// operator's note, in the record run left for issue (J3.10). The same outcome
// and note again change nothing, so a retry finds what the first try
// recorded. An outcome is input, never an approval.
func SetOutcome(home, project string, issue int, run string, n int, outcome, note string) (Record, error) {
	if outcome != Confirmed && outcome != NotMet {
		return Record{}, fmt.Errorf("the outcome must be %s or %s, not %q", Confirmed, NotMet, outcome)
	}
	unlock, err := lock(home, project)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	r, ok, err := Read(home, project, issue)
	switch {
	case err != nil:
		return r, err
	case !ok || issue <= 0 || len(r.Criteria) == 0:
		return r, errors.New("the run lists no criterion as not confirmed")
	case r.Run != run:
		return r, fmt.Errorf("the criteria of #%d are run %s's now, a later delivery of the issue: record their outcomes there", issue, r.Run)
	case n < 1 || n > len(r.Criteria):
		return r, fmt.Errorf("the run lists criteria 1 to %d, not %d", len(r.Criteria), n)
	}
	x := &r.Criteria[n-1]
	note = strings.TrimSpace(note)
	if x.Outcome != nil && *x.Outcome == outcome && x.Note == note {
		return r, nil
	}
	x.Outcome, x.Note = &outcome, note
	x.Recorded++
	return r, stateio.WriteJSONDurable(Path(home, project, issue), r)
}

// Marker is the marker of the comment that posts criterion x's outcome on its
// issue: one comment for each outcome recorded, found again by it.
func (r Record) Marker(x Criterion) string {
	return fmt.Sprintf("<!-- prodcaptain-criterion:%d:%d:%d -->", r.PR, x.N, x.Recorded)
}

// Comment is the comment that posts criterion x's outcome on the issue.
// staged is the release-candidate branch that holds the issue's change until
// its promotion, which the issue then waits for too; "" when there is none.
func (r Record) Comment(x Criterion, staged string) string {
	var b strings.Builder
	b.WriteString(r.Marker(x) + "\n")
	if r.PR == 0 {
		fmt.Fprintf(&b, "**Criterion not confirmed by run %s, which changed nothing: outcome recorded**\n\n", r.Run)
	} else {
		fmt.Fprintf(&b, "**Criterion not confirmed by pull request #%d: outcome recorded**\n\n", r.PR)
	}
	fmt.Fprintf(&b, "- %s\n", x.Line())
	switch open := len(r.Open()); {
	case r.AllConfirmed() && staged != "":
		fmt.Fprintf(&b, "\nEvery criterion is confirmed: the issue closes once %s is promoted.\n", staged)
	case r.AllConfirmed():
		b.WriteString("\nEvery criterion is confirmed: the issue closes.\n")
	case open > 0:
		fmt.Fprintf(&b, "\n%d criteria still have no outcome: the issue stays open.\n", open)
	default:
		b.WriteString("\nA criterion is not met: the issue stays open for a new delivery.\n")
	}
	return b.String()
}

// lock holds an exclusive flock on the project's lock, beside its records, so
// one process at a time reads and writes them.
func lock(home, project string) (func(), error) {
	dir := Dir(home, project)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, lockName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600) // #nosec G304 -- ProdCaptain's own lock file
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { // #nosec G115 -- live file descriptor
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) // #nosec G115 -- live file descriptor
		_ = f.Close()
	}, nil
}

// oneLine is text on one line, its runs of white space each one space.
func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// lineBreaks is a line break with the whitespace around it.
var lineBreaks = regexp.MustCompile(`[ \t]*[\r\n][\s]*`)

// JoinLines is text on one line: each line break, with the whitespace around
// it, becomes one space, and the ends are trimmed. Unlike oneLine, it keeps
// the spaces within a line.
func JoinLines(text string) string {
	return strings.TrimSpace(lineBreaks.ReplaceAllString(text, " "))
}
