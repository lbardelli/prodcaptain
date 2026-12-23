package testaudit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"prodcaptain/internal/schema"
)

// Review statuses a merge can record.
const (
	StatusDone   = "done"
	StatusNotRun = "not_run"
	StatusFailed = "failed"
)

// Encode is the report as JSON, indented, with a final newline.
func Encode(a *Audit) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(a); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Merge adds a review to a draft report: with StatusDone, the review's
// {inspected, findings} (a JSON document); otherwise why the review did not
// run or failed, with no findings. The result must pass the test-audit schema,
// read from content.
func Merge(content fs.FS, draft []byte, status string, review []byte, reason string) (*Audit, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(draft, &doc); err != nil || doc == nil {
		return nil, fmt.Errorf("merge: the draft is not a JSON object")
	}
	var rv map[string]any
	if err := json.Unmarshal(doc["review"], &rv); err != nil || rv == nil {
		rv = map[string]any{} // the schema refuses the result
	}
	switch status {
	case StatusDone:
		var r struct {
			Inspected json.RawMessage `json:"inspected"`
			Findings  json.RawMessage `json:"findings"`
		}
		if err := json.Unmarshal(review, &r); err != nil {
			return nil, fmt.Errorf("merge: unreadable review: %v", err)
		}
		rv["status"], rv["reason"], rv["inspected"] = StatusDone, nil, raw(r.Inspected)
		doc["findings"] = raw(r.Findings)
	case StatusNotRun, StatusFailed:
		rv["status"], rv["reason"], rv["inspected"] = status, reason, []string{}
		doc["findings"] = json.RawMessage("[]")
	default:
		return nil, fmt.Errorf("merge: unknown review status %q", status)
	}
	var err error
	if doc["review"], err = json.Marshal(rv); err != nil {
		return nil, err
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(content, "test-audit", out); err != nil {
		return nil, fmt.Errorf("merge: the report fails schemas/test-audit.json: %v", err)
	}
	// The schema is closed at every level, so the report loses nothing here.
	var a Audit
	if err := json.Unmarshal(out, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// raw is a JSON value, null when absent.
func raw(m json.RawMessage) json.RawMessage {
	if len(m) == 0 {
		return json.RawMessage("null")
	}
	return m
}

// Read reads a report that passes the test-audit schema, read from content.
func Read(content fs.FS, data []byte, name string) (*Audit, error) {
	if err := schema.Validate(content, "test-audit", data); err != nil {
		return nil, fmt.Errorf("%s fails schemas/test-audit.json: %v", name, err)
	}
	var a Audit
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// cell is text for one line of Markdown: no pipe that ends a table cell, and
// no line break.
func cell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", `\|`), "\n", " ")
}

func orDash(v *int) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprint(*v)
}

func pctText(v *float64) string {
	if v == nil {
		return "-"
	}
	return num(*v) + "%"
}

func (w *Where) at() string {
	image := ""
	if w.Image != nil {
		image = " " + *w.Image
	}
	commit := "unknown"
	if w.Commit != nil {
		commit = *w.Commit
	}
	return fmt.Sprintf("%s/%s%s at %s; groups: %s", w.OS, w.Arch, image, prefix(commit, 12), strings.Join(w.Groups, ", "))
}

// prefix is the first n characters of s.
func prefix(s string, n int) string {
	r := []rune(s)
	return string(r[:min(n, len(r))])
}

// effortOrder lists the efforts cheapest first.
var effortOrder = []string{"config", "code", "refactor"}

// Render is the report as Markdown.
func Render(a *Audit) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	ev, s := a.Evidence, a.Suite
	line("# Test audit, %s (%s)", prefix(a.GeneratedAt, 10), a.Mode)
	line("")
	commit := "unknown"
	if a.Commit != nil {
		commit = *a.Commit
	}
	line("- Commit: %s", commit)
	line("- Evidence: **%s**, %d comparable run(s) of %d report(s), %d from a bounded run", ev.Status, ev.ComparableRuns, ev.ReportsRead, ev.BoundedRuns)
	switch {
	case ev.Baseline == nil:
		line("- Runner: none")
	case ev.Current != nil:
		line("- Runner (regressions, suite growth): %s", ev.Baseline.at())
	default:
		line("- Runner: %s", ev.Baseline.at())
	}
	if c := ev.Current; c != nil {
		line("- Current runner (slow tests, %s bounded run(s)): %s", orDash(c.Runs), c.at())
	}
	line("")
	line("## Evidence gaps")
	line("")
	if len(ev.Gaps) == 0 {
		line("None.")
	}
	for _, g := range ev.Gaps {
		line("- %s", g)
	}
	line("")
	line("## Suite")
	line("")
	line("- Median %s, latest %s, older half %s -> newer half %s (%s)", secs(s.MedianMS), secs(s.LatestMS), secs(s.BaselineMS), secs(s.RecentMS), pctText(s.GrowthPct))
	line("- Executed scenarios: %s -> %d", orDash(s.ScenariosBaseline), s.ScenariosLatest)
	if c := s.Concurrency; c != nil {
		cpus, target := "", ""
		if c.CPUs != nil {
			cpus = " on " + num(*c.CPUs) + " CPUs"
		}
		if c.TargetJobs != nil {
			target = fmt.Sprintf(", %s at %s jobs", secs(c.TargetFloorMS), num(*c.TargetJobs))
		}
		line("- Concurrency: %s job(s)%s, %s busy on average; floor %s%s", num(c.Jobs), cpus, num(c.Overlap), secs(&c.FloorMS), target)
	}
	line("")
	line("## Candidates")
	line("")
	if len(a.Candidates) == 0 {
		line("No candidates.")
	} else {
		line("| Rank | Key | Signals | Median | Latest | Older -> newer | Growth | Share | Runs |")
		line("|---|---|---|---|---|---|---|---|---|")
		for _, c := range a.Candidates {
			line("| %d | `%s` | %s | %s | %s | %s -> %s | %s | %s | %d |", c.Rank, c.Key, strings.Join(c.Signals, ", "),
				secs(c.MedianMS), secs(c.LatestMS), secs(c.BaselineMS), secs(c.RecentMS), pctText(c.GrowthPct), pctText(c.SharePct), c.Runs)
		}
	}
	line("")
	line("## Review")
	line("")
	reason := ""
	if a.Review.Reason != nil {
		reason = ", " + *a.Review.Reason
	}
	line("- Status: **%s**%s", a.Review.Status, reason)
	inspected := "none"
	if len(a.Review.Inspected) > 0 {
		keys := make([]string, 0, len(a.Review.Inspected))
		for _, k := range a.Review.Inspected {
			keys = append(keys, "`"+k+"`")
		}
		inspected = strings.Join(keys, ", ")
	}
	line("- Inspected (limit %d): %s", a.Review.Limit, inspected)
	line("")
	line("## Findings")
	line("")
	var actionable, other []Finding
	for _, f := range a.Findings {
		if f.Actionable {
			actionable = append(actionable, f)
		} else {
			other = append(other, f)
		}
	}
	slices.SortStableFunc(actionable, func(x, y Finding) int {
		return slices.Index(effortOrder, deref(x.Effort)) - slices.Index(effortOrder, deref(y.Effort))
	})
	if len(actionable) == 0 {
		line("No actionable findings.")
	}
	for _, f := range actionable {
		line("### `%s`", f.Key)
		line("")
		line("- Effort: %s", deref(f.Effort))
		line("- Timing evidence: %s", cell(f.TimingEvidence))
		line("- Simplification: %s", cell(f.Simplification))
		line("- Behavior to preserve: %s", cell(f.Preserve))
		line("- Verify before and after: %s", cell(f.Verify))
		line("")
	}
	if len(other) > 0 {
		line("")
		line("Inspected, not actionable:")
		for _, f := range other {
			line("- `%s`: %s", f.Key, cell(f.Simplification))
		}
	}
	return b.String()
}

func deref(s *string) string {
	if s == nil {
		return "null"
	}
	return *s
}
