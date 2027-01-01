package criteria

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/steps"
)

// checkedIssue is an issue with task list items, one of them wrapped.
const checkedIssue = "Scrape the page.\n\n- [ ] The scraper test passes against the local\n  database.\n- [ ] The page is saved."

// commandsRun is a run folder with the shipped criteria-commands schema in
// its snapshot and the issue fetch.issue saved, with body, whose read-only
// step, commands, ended with success and answered answer ("" for no answer).
func commandsRun(t *testing.T, body, answer string) string {
	t.Helper()
	dir := t.TempDir()
	shipped, err := fs.ReadFile(prodcaptain.Content, "schemas/criteria-commands.json")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(stateio.SnapshotDir, "schemas", CommandsKind+".json"): string(shipped),
	}
	issue, err := json.Marshal(map[string]any{"number": 7, "title": "Scrape", "body": body, "url": "https://github.com/o/r/issues/7"})
	if err != nil {
		t.Fatal(err)
	}
	files[issueFile] = string(issue)
	files[audit.EventsFile] = stepEnds([]string{"commands"}, "success")
	if answer != "" {
		files[filepath.Join(answersDir, CommandsFile)] = answer
	}
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// stepEnds is an events.jsonl in which the step at path ended once with
// each outcome, in turn.
func stepEnds(path []string, outcomes ...string) string {
	var s strings.Builder
	for i, o := range outcomes {
		line, _ := json.Marshal(map[string]any{"seq": i + 1, "ts": "2027-01-01T00:00:00Z", "type": audit.EventStepEnd, "path": path, "data": map[string]any{"outcome": o}})
		s.Write(append(line, '\n'))
	}
	return s.String()
}

// commandsIn is criteria.commands' input in dir, the step unrunnable of the
// workflow's top level, reading the answer of its step commands.
func commandsIn(dir string) steps.Input {
	return steps.Input{StepID: "unrunnable", Path: "unrunnable", RunDir: dir, With: map[string]string{"from": "commands"}}
}

const composeCommand = `printf 'services: {}' > /tmp/o.yml && docker compose -f /tmp/o.yml run --rm scraper go test ./...`

// #68: criteria.commands records each criterion of the issue that needs a
// command the implementer can't execute, warns of it in its ok outcome, and
// gives the implementer's prompt a note of it; it never stops the run. A
// criterion not in the issue is left out, named in the warning; a missing or
// invalid answer is a warning that the criteria were not checked. With none
// to report, it warns of nothing.
func TestCommandsRecordsTheCriteriaAndWarns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body   string // body "" for checkedIssue
		answer       string
		checked      bool
		count        string
		reason, note []string // in the outcome's reason and the note; nil for none
	}{
		{"one criterion and one not of the issue", "",
			`{"criteria": [{"criterion": "The scraper test passes against the local database.", "command": "` + strings.ReplaceAll(composeCommand, `"`, `\"`) + `", "reason": "No check or task runs it, and the project has no runtime."},
			  {"criterion": "The scraper runs nightly.", "command": "cron", "reason": "No check runs it."}]}`,
			true, "1",
			[]string{"warning: 1 acceptance criterion needs a command the implementer can't execute: the run goes on, and reports it as not confirmed",
				"The scraper test passes against the local database.: needs `" + composeCommand + "`, which the implementer can't execute: No check or task runs it",
				`left out, as not word for word an acceptance criterion of the issue: "The scraper runs nightly."`},
			[]string{"Don't try the command or a variant of it", "adds each one to `criteria_not_confirmed` itself", "list them in neither `criteria_not_confirmed` nor `unfixed_problems`",
				"- The scraper test passes against the local database.: needs `" + composeCommand + "`"}},
		// R1-3: of an issue with task list items, only a whole item is one of
		// its criteria, and each is recorded once.
		{"a fragment of an item, a phrase of the body, and an item twice", "",
			`{"criteria": [{"criterion": "The page is saved.", "command": "x", "reason": "r"},
			  {"criterion": "The page  is\tsaved.", "command": "y", "reason": "r"},
			  {"criterion": "The scraper test passes", "command": "x", "reason": "r"},
			  {"criterion": "Scrape the page.", "command": "x", "reason": "r"}]}`,
			true, "1",
			[]string{"The page is saved.: needs `x`",
				`left out, as not word for word an acceptance criterion of the issue: "The scraper test passes", "Scrape the page."`},
			[]string{"- The page is saved.: needs `x`"}},
		{"an issue with no task list", "Scrape the page, and save it.\nThe scraper test passes against the local database.",
			`{"criteria": [{"criterion": "The scraper test passes against the local database.", "command": "x", "reason": "r"},
			  {"criterion": "The scraper  test passes against the local database.", "command": "y", "reason": "r"}]}`,
			true, "1", []string{"The scraper test passes against the local database.: needs `x`"},
			[]string{"- The scraper test passes against the local database.: needs `x`"}},
		// A task list in a fenced example is no criterion; an ordered item is.
		{"a fenced example and an ordered item", "Do it.\n\n````md\n- [ ] The example passes.\n```\n- [ ] Still the example.\n````\n\n1. [ ] The page is saved.\n2) [x] The log is kept.",
			`{"criteria": [{"criterion": "The example passes.", "command": "x", "reason": "r"},
			  {"criterion": "Still the example.", "command": "x", "reason": "r"},
			  {"criterion": "The page is saved.", "command": "x", "reason": "r"},
			  {"criterion": "The log is kept.", "command": "y", "reason": "r"}]}`,
			true, "2",
			[]string{"The page is saved.: needs `x`", "The log is kept.: needs `y`",
				`left out, as not word for word an acceptance criterion of the issue: "The example passes.", "Still the example."`},
			[]string{"- The page is saved.: needs `x`"}},
		// R1-3: a task list in a fence nested under an ordered item, its
		// content indented four, is an example too; the real item is kept.
		{"a fence nested under an ordered item", "Do it.\n\n1.  Example of the format:\n\n    ```md\n    - [ ] The example passes.\n    ```\n\n- [ ] The page is saved.",
			`{"criteria": [{"criterion": "The example passes.", "command": "x", "reason": "r"},
			  {"criterion": "The page is saved.", "command": "x", "reason": "r"}]}`,
			true, "1",
			[]string{"The page is saved.: needs `x`", `left out, as not word for word an acceptance criterion of the issue: "The example passes."`},
			[]string{"- The page is saved.: needs `x`"}},
		// An issue whose only task items are ordered has criteria, so a
		// fragment of one is left out.
		{"only ordered items", "Do it.\n\n1. [ ] The scraper test passes against the local database.",
			`{"criteria": [{"criterion": "The scraper test passes", "command": "x", "reason": "r"}]}`,
			true, "0", []string{`left out, as not word for word an acceptance criterion of the issue: "The scraper test passes"`}, nil},
		{"none", "", `{"criteria": []}`, true, "0", nil, nil},
		{"no answer", "", "", false, "0", []string{"warning: the acceptance criteria were not checked", "their step gave no answer"}, nil},
		{"an invalid answer", "", `{"criteria": [{"criterion": "The page is saved.", "command": "x", "reason": "one\ntwo"}]}`, false, "0",
			[]string{"warning: the acceptance criteria were not checked", "their step's answer is not valid", "$.criteria[0].reason"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := tc.body
			if body == "" {
				body = checkedIssue
			}
			dir := commandsRun(t, body, tc.answer)
			res, err := commands(context.Background(), commandsIn(dir))
			if err != nil || res.Outcome.Status != steps.StatusOK {
				t.Fatalf("criteria.commands = %+v, %v; want ok", res.Outcome, err)
			}
			if tc.reason == nil && res.Outcome.Reason != "" {
				t.Errorf("reason = %q; want none", res.Outcome.Reason)
			}
			for _, w := range tc.reason {
				if !strings.Contains(res.Outcome.Reason, w) {
					t.Errorf("reason = %q; want it to hold %q", res.Outcome.Reason, w)
				}
			}
			note := res.Captures["note"]
			if tc.note == nil && note != "" {
				t.Errorf("note = %q; want none", note)
			}
			for _, w := range tc.note {
				if !strings.Contains(note, w) {
					t.Errorf("note = %q; want it to hold %q", note, w)
				}
			}
			if got := res.Captures["count"]; got != tc.count {
				t.Errorf("count = %s; want %s", got, tc.count)
			}
			c, ok, err := ReadCommands(dir)
			if err != nil || !ok || c.Checked != tc.checked || c.Criteria == nil || strconv.Itoa(len(c.Criteria)) != tc.count {
				t.Fatalf("record = %+v (%v, %v); want checked %v with %s criteria", c, ok, err, tc.checked, tc.count)
			}
			if len(c.Criteria) == 1 && c.NotConfirmed()[0] != c.Criteria[0].Line() {
				t.Errorf("not confirmed = %q; want the criterion's line", c.NotConfirmed())
			}
		})
	}
}

// R1-5: criteria.commands reads the answer only when the answering step's
// last end, in the run's events, is a success. An answer an earlier attempt
// left, when the last attempt failed or has not ended, is never taken for
// the attempt the run went on from: the criteria were not checked. A step in
// a nested scope reads its sibling's ends; without with.from it refuses.
func TestCommandsReadsOnlyTheLastAttemptsAnswer(t *testing.T) {
	t.Parallel()
	const answer = `{"criteria": [{"criterion": "The page is saved.", "command": "x", "reason": "r"}]}`
	for _, tc := range []struct {
		name    string
		events  string
		path    string // the step's path; "" for unrunnable
		checked bool
		reason  string
	}{
		{"the last attempt succeeded", stepEnds([]string{"commands"}, "failed", "success"), "", true, "needs `x`"},
		{"the last attempt failed", stepEnds([]string{"commands"}, "success", "failed"), "", false, "their step didn't succeed (failed)"},
		{"the step never ended", stepEnds([]string{"other"}, "success"), "", false, "their step didn't succeed (it has not ended)"},
		{"another scope's step of that ID", stepEnds([]string{"review", "commands"}, "success"), "", false, "it has not ended"},
		{"a nested scope", stepEnds([]string{"review", "commands"}, "success"), "review/unrunnable", true, "needs `x`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := commandsRun(t, checkedIssue, answer)
			if err := os.WriteFile(filepath.Join(dir, audit.EventsFile), []byte(tc.events), 0o600); err != nil {
				t.Fatal(err)
			}
			in := commandsIn(dir)
			if tc.path != "" {
				in.Path = tc.path
			}
			res, err := commands(context.Background(), in)
			if err != nil || res.Outcome.Status != steps.StatusOK || !strings.Contains(res.Outcome.Reason, tc.reason) {
				t.Fatalf("criteria.commands = %+v, %v; want ok, with %q", res.Outcome, err, tc.reason)
			}
			if c, _, err := ReadCommands(dir); err != nil || c.Checked != tc.checked || (len(c.Criteria) == 1) != tc.checked {
				t.Errorf("record = %+v (%v); want checked %v", c, err, tc.checked)
			}
		})
	}
	in := commandsIn(commandsRun(t, checkedIssue, answer))
	delete(in.With, "from")
	if _, err := commands(context.Background(), in); err == nil || !strings.Contains(err.Error(), "with.from") {
		t.Errorf("criteria.commands without with.from = %v; want a refusal", err)
	}
}

// A run with no record, as one of another workflow, has none to read.
func TestReadCommandsWithoutARecord(t *testing.T) {
	t.Parallel()
	if c, ok, err := ReadCommands(t.TempDir()); err != nil || ok || len(c.Criteria) != 0 {
		t.Errorf("ReadCommands = %+v, %v, %v; want no record", c, ok, err)
	}
}

// R1-6: a criterion's line keeps its command as the drafter gave it, the
// spaces in its quoted arguments included, as the Run screen shows it; one
// with a line break is a Go quoted string, which keeps every character.
func TestUnrunnableLineKeepsTheCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ command, want string }{
		{`grep -q "a  b" out.txt`, "`grep -q \"a  b\" out.txt`"},
		{"printf 'services:\\n  app: {}' > /tmp/o.yml\ndocker compose -f /tmp/o.yml up", "`" + strconv.Quote("printf 'services:\\n  app: {}' > /tmp/o.yml\ndocker compose -f /tmp/o.yml up") + "`"},
	} {
		u := Unrunnable{Criterion: "The  app\nruns.", Command: tc.command, Reason: "No check\nruns it."}
		want := "The app runs.: needs " + tc.want + ", which the implementer can't execute: No check runs it."
		if got := u.Line(); got != want {
			t.Errorf("Line() = %q; want %q", got, want)
		}
		if got := u.Line(); strings.Contains(got, "\n") {
			t.Errorf("Line() = %q; want one line", got)
		}
		if tc.command != `grep -q "a  b" out.txt` {
			unquoted, err := strconv.Unquote(strings.TrimSuffix(strings.TrimPrefix(tc.want, "`"), "`"))
			if err != nil || unquoted != tc.command {
				t.Errorf("the quoted command gives back %q (%v); want %q", unquoted, err, tc.command)
			}
		}
	}
}

// R1-3 (#68): the task items are read with their blocks, as GitHub renders
// them: code blocks, fenced or indented, at any list depth, hold none.
func TestCheckboxItemsReadTheBlocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"a fence nested under an ordered item", "1.  Example:\n\n    ```md\n    - [ ] Example.\n    ```\n\n- [ ] Real.", []string{"Real."}},
		{"a fence nested under a bullet", "- Example:\n  ~~~\n  - [ ] Example.\n  ~~~\n- [ ] Real.", []string{"Real."}},
		{"indented code", "Intro.\n\n    - [ ] Example.\n\n- [ ] Real.", []string{"Real."}},
		{"indented code in an item", "- Example:\n\n      - [ ] Example.\n\n- [ ] Real.", []string{"Real."}},
		{"a fence its item's end closes", "- Example:\n  ```\n  - [ ] Example.\n- [ ] Real.", []string{"Real."}},
		{"nested items", "- [ ] Outer.\n  - [x] Inner.\n    1. [ ] Deepest.", []string{"Outer.", "Inner.", "Deepest."}},
		{"wrapped text", "- [ ] The page is\nsaved,\n      even offline.\n- [ ] Next.", []string{"The page is saved, even offline.", "Next."}},
		{"a heading ends an item", "- [ ] The page is saved.\n# Notes\nMore.", []string{"The page is saved."}},
		{"CRLF and tabs", "-\t[ ] Saved.\r\n1. [x] Kept.\r\n", []string{"Saved.", "Kept."}},
		{"no task items", "Do it.\n\n- Not a task.", nil},
		// R1-3, round 4: a fence opened on the marker's own line.
		{"a fence on the marker's line", "- ```\n  - [ ] Example.\n  ```\n- [ ] Real.", []string{"Real."}},
		{"a fence on a numbered marker's line", "1. ~~~md\n   - [ ] Example.\n   ~~~\n2. [ ] Real.", []string{"Real."}},
		{"a fence on a nested marker's line", "- - ```\n    - [ ] Example.\n    ```\n- [ ] Real.", []string{"Real."}},
		{"nested markers on one line", "- - [ ] Nested.\n- [ ] Real.", []string{"Nested.", "Real."}},
		{"code five spaces after the marker", "-      - [ ] Example.\n- [ ] Real.", []string{"Real."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := checkboxItems(tc.body); !slices.Equal(got, tc.want) {
				t.Errorf("checkboxItems(%q) = %q; want %q", tc.body, got, tc.want)
			}
		})
	}
}

// R1-6 (#68): a command is a Markdown code span that GitHub shows byte for
// byte, backticks and edge spaces included. spanText reads a span as
// CommonMark 6.1 does.
func TestCodeSpanKeepsTheCommand(t *testing.T) {
	t.Parallel()
	spanText := func(span string) string {
		n := len(span) - len(strings.TrimLeft(span, "`"))
		inner := span[n : len(span)-n]
		if len(inner) > 1 && inner[0] == ' ' && inner[len(inner)-1] == ' ' && strings.TrimSpace(inner) != "" {
			inner = inner[1 : len(inner)-1]
		}
		return inner
	}
	for _, command := range []string{
		"make test",
		"echo `date`",
		"`which go` test",
		"sh -c 'echo ``a``'",
		"echo a`",
		" padded ",
		`grep -q "a  b" out.txt`,
	} {
		span := codeSpan(command)
		if got := spanText(span); got != command {
			t.Errorf("codeSpan(%q) = %q, which shows %q", command, span, got)
		}
		fence := span[:len(span)-len(strings.TrimLeft(span, "`"))]
		if inner := span[len(fence) : len(span)-len(fence)]; strings.Contains(inner, fence) {
			t.Errorf("codeSpan(%q) = %q: its fence %q occurs inside and closes it early", command, span, fence)
		}
	}
	u := Unrunnable{Criterion: "The clock test passes.", Command: "test \"`date +%Y`\" = 2027", Reason: "No check runs it."}
	if want := "The clock test passes.: needs ``test \"`date +%Y`\" = 2027``, which the implementer can't execute: No check runs it."; u.Line() != want {
		t.Errorf("Line() = %q; want %q", u.Line(), want)
	}
}

// R1-4 (#68): an entry names a criterion only when the criterion's whole
// text stands in it as a unit.
func TestNamesMatchesTheWholeCriterion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		entry, criterion string
		want             bool
	}{
		{"The smoke test passes: not run.", "The smoke test passes", true},
		{"The smoke test passes on Linux: not run.", "The smoke test passes", false},
		{"Not run: The DB test\npasses. It needs Docker.", "The DB test passes.", true},
		{"The page is saved — needs a browser.", "The page is saved.", true},
		{"“The page is saved.” needs a browser.", "The page is saved.", true},
		{"The page is saved offline: not run.", "The page is saved.", false},
		{"Whether the page is saved: not run.", "The page is saved.", false},
		{"The page is saved (needs a browser).", "The page is saved.", true},
		{"The smoke test passes on Linux; The smoke test passes: not run.", "The smoke test passes", true},
		{"anything", "", false},
		// R1-4, round 4: a hyphen is a dash only with a space beyond it.
		{"Run smoke-test: skipped.", "Run smoke", false},
		{"Run smoke - skipped.", "Run smoke", true},
		{"Skipped - Run smoke.", "Run smoke", true},
		{"Pre-Run smoke: skipped.", "Run smoke", false},
		{"Run smoke -- skipped.", "Run smoke", true},
	} {
		if got := Names(tc.entry, tc.criterion); got != tc.want {
			t.Errorf("Names(%q, %q) = %v; want %v", tc.entry, tc.criterion, got, tc.want)
		}
	}
}

// R1-4 and R4-3 (#68): the items of the outcome record hold each recorded
// criterion once, whichever step listed it and in whatever words, with the
// finding IDs of the review's entries for it; other items are kept.
func TestConsolidateKeepsEachRecordedCriterionOnce(t *testing.T) {
	t.Parallel()
	c := Commands{Checked: true, Criteria: []Unrunnable{
		{Criterion: "Run smoke", Command: "make smoke", Reason: "r"},
		{Criterion: "The DB test passes.", Command: "make db", Reason: "r"},
	}}
	items := []Item{
		{Criterion: c.Criteria[0].Line()},
		{Criterion: "Run smoke-test: skipped"},
		{Criterion: c.Criteria[1].Line()},
		{Criterion: "The DB test passes: not run in the fix round."},
		{Criterion: "The DB test passes.", Finding: "F-1"},
		{Criterion: "The DB test passes.", Finding: "F-2"},
		{Criterion: "The DB test passes.", Finding: "F-1"},
		{Criterion: "The page is saved.", Finding: "F-3"},
	}
	want := []Item{
		{Criterion: c.Criteria[0].Line()},
		{Criterion: "Run smoke-test: skipped"},
		{Criterion: c.Criteria[1].Line(), Finding: "F-1, F-2"},
		{Criterion: "The page is saved.", Finding: "F-3"},
	}
	if got := c.Consolidate(items); !slices.Equal(got, want) {
		t.Errorf("Consolidate = %q;\nwant %q", got, want)
	}
}

// markdownInline reads text as CommonMark's inlines of backslash escapes
// and code spans (2.4, 6.1): the code spans, and the text around them with
// its escapes read.
func markdownInline(text string) (spans []string, plain string) {
	var out strings.Builder
	for i := 0; i < len(text); {
		switch {
		case text[i] == '\\' && i+1 < len(text) && strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", rune(text[i+1])):
			out.WriteByte(text[i+1])
			i += 2
		case text[i] == '`':
			n := len(text[i:]) - len(strings.TrimLeft(text[i:], "`"))
			end := -1
			for j := i + n; j < len(text); {
				if text[j] != '`' {
					j++
					continue
				}
				m := len(text[j:]) - len(strings.TrimLeft(text[j:], "`"))
				if m == n {
					end = j
					break
				}
				j += m
			}
			if end < 0 {
				out.WriteString(text[i : i+n])
				i += n
				continue
			}
			inner := text[i+n : end]
			if len(inner) > 1 && inner[0] == ' ' && inner[len(inner)-1] == ' ' && strings.TrimSpace(inner) != "" {
				inner = inner[1 : len(inner)-1]
			}
			spans = append(spans, inner)
			out.WriteString("<code>")
			i = end + n
		default:
			out.WriteByte(text[i])
			i++
		}
	}
	return spans, out.String()
}

// R1-6, round 4 (#68): the whole line, as GitHub's Markdown reads it, holds
// the command in one code span, exactly, and the criterion and reason as
// they were, whatever backticks or backslashes stand beside it.
func TestUnrunnableLineRendersTheCommandWhole(t *testing.T) {
	t.Parallel()
	for _, u := range []Unrunnable{
		{Criterion: "The ` stray tick passes.", Command: "printf 'a  b'", Reason: "No check runs it."},
		{Criterion: "Run `make db` on a clean box.", Command: "make  db", Reason: "Needs `docker`."},
		{Criterion: `A path C:\dir\ ends with a backslash\`, Command: "echo `date`", Reason: `a \` + "`" + ` pair`},
	} {
		spans, plain := markdownInline(u.Line())
		if len(spans) != 1 || spans[0] != u.Command {
			t.Errorf("Line() = %q reads as the code spans %q; want the command %q alone", u.Line(), spans, u.Command)
		}
		if want := u.Criterion + ": needs <code>, which the implementer can't execute: " + u.Reason; plain != want {
			t.Errorf("Line() = %q reads as %q; want %q", u.Line(), plain, want)
		}
	}
}
