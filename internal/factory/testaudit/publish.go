package testaudit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"prodcaptain/internal/ghx"
)

// PublishOptions say where Publish opens its issues.
type PublishOptions struct {
	Repo, Label string
	RunURL      string // the job run that made the report, or ""
	DryRun      bool   // write nothing: say what would change
}

// Marker is the line that ties an issue to a finding's stable key.
func Marker(key string) string { return "<!-- test-audit-key: " + key + " -->" }

// Publish opens one issue per actionable finding of a, by its stable key
// (scenario:<id>, suite or runner), and returns one line per key: CREATED
// <key> <url>, UPDATED <key> #<n> or UNCHANGED <key> #<n>, or with DryRun
// WOULD-CREATE <key> or WOULD-UPDATE <key> #<n>; with no actionable finding,
// NONE and no writes.
//
// An open issue with the label and the key's marker is updated in place,
// and left alone when its title and body already say the same, so a
// repeated publication of one report writes nothing; otherwise a new issue
// is opened with the label. Closed issues are left
// alone, so a finding that returns after its issue was closed opens a new
// one.
func Publish(ctx context.Context, gh *ghx.Client, a *Audit, o PublishOptions) ([]string, error) {
	var keys []string
	for _, f := range a.Findings {
		if f.Actionable {
			keys = append(keys, f.Key)
		}
	}
	if len(keys) == 0 {
		return []string{"NONE no actionable findings"}, nil
	}
	data, err := gh.Read(ctx, "issue", "list", "--repo", o.Repo, "--label", o.Label, "--state", "open", "--limit", "500", "--json", "number,title,body")
	if err != nil {
		return nil, fmt.Errorf("could not list open issues in %s: %w", o.Repo, err)
	}
	var open []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal(data, &open); err != nil {
		return nil, fmt.Errorf("could not list open issues in %s: %w", o.Repo, err)
	}
	var out []string
	for _, key := range keys {
		marker := Marker(key)
		body, title := issueBody(a, key, o.RunURL), issueTitle(key)
		var numbers []int
		same := map[int]bool{}
		for _, i := range open {
			if strings.Contains(i.Body, marker) {
				numbers = append(numbers, i.Number)
				same[i.Number] = i.Title == title && strings.TrimSpace(i.Body) == strings.TrimSpace(body)
			}
		}
		switch {
		case len(numbers) > 0 && same[slices.Min(numbers)]:
			out = append(out, fmt.Sprintf("UNCHANGED %s #%d", key, slices.Min(numbers)))
		case len(numbers) > 0 && o.DryRun:
			out = append(out, fmt.Sprintf("WOULD-UPDATE %s #%d", key, slices.Min(numbers)))
		case len(numbers) > 0:
			n := slices.Min(numbers)
			_, err := gh.Do(ctx, ghx.Request{Write: true, Stdin: []byte(body),
				Args: []string{"issue", "edit", fmt.Sprint(n), "--repo", o.Repo, "--title", title, "--body-file", "-"}})
			if err != nil {
				return out, fmt.Errorf("could not update #%d for %s: %w", n, key, err)
			}
			out = append(out, fmt.Sprintf("UPDATED %s #%d", key, n))
		case o.DryRun:
			out = append(out, "WOULD-CREATE "+key)
		default:
			url, err := gh.Do(ctx, ghx.Request{Write: true, Stdin: []byte(body),
				Args: []string{"issue", "create", "--repo", o.Repo, "--label", o.Label, "--title", title, "--body-file", "-"}})
			if err != nil {
				return out, fmt.Errorf("could not open an issue for %s: %w", key, err)
			}
			out = append(out, fmt.Sprintf("CREATED %s %s", key, strings.TrimSpace(string(url))))
		}
	}
	return out, nil
}

func issueTitle(key string) string {
	switch key {
	case "suite":
		return "Test audit: reduce test suite runtime growth"
	case "runner":
		return "Test audit: run the test suite faster"
	}
	return "Test audit: simplify " + strings.TrimPrefix(key, "scenario:")
}

// issueBody is the issue text of the finding with key: its evidence, the
// change and how to verify it.
func issueBody(a *Audit, key, runURL string) string {
	var f Finding
	var c Candidate
	for _, x := range a.Findings {
		if x.Key == key {
			f = x
			break
		}
	}
	for _, x := range a.Candidates {
		if x.Key == key {
			c = x
			break
		}
	}
	commit := "unknown"
	if a.Commit != nil {
		commit = *a.Commit
	}
	run := ""
	if runURL != "" {
		run = fmt.Sprintf(" ([run](%s))", runURL)
	}
	ev := a.Evidence
	runners := ""
	if ev.Current != nil {
		runners = fmt.Sprintf(" (regressions, suite growth: %s at %s; slow tests: %s bounded run(s) on %s at %s)",
			imageText(ev.Baseline), prefix(commitText(ev.Baseline), 12), orDash(ev.Current.Runs), imageText(ev.Current), prefix(commitText(ev.Current), 12))
	}
	lines := []string{
		Marker(key),
		fmt.Sprintf("Test audit finding for `%s` (%s), from the audit of %s at commit %s%s.", key, strings.Join(c.Signals, ", "), prefix(a.GeneratedAt, 10), commit, run),
		"",
		"- **Timing evidence:** " + f.TimingEvidence,
		"- **Ranked signal:** " + c.Reason,
		"- **Effort:** " + deref(f.Effort),
		"- **Simplification:** " + f.Simplification,
		"- **Behavior to preserve:** " + f.Preserve,
		"- **Verify before and after:** " + f.Verify,
		"",
		fmt.Sprintf("Evidence: %s, %d comparable run(s)%s. Make the change through the regular pull request workflow. The next audit updates this issue while the finding remains.",
			ev.Status, ev.ComparableRuns, runners),
	}
	return strings.Join(lines, "\n") + "\n"
}

func imageText(w *Where) string {
	if w == nil || w.Image == nil {
		return "unknown image"
	}
	return *w.Image
}

func commitText(w *Where) string {
	if w == nil || w.Commit == nil {
		return "unknown"
	}
	return *w.Commit
}
