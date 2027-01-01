package criteria

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/steps"
)

// checkedIssue is an issue with task list items, one of them wrapped.
const checkedIssue = "Scrape the page.\n\n- [ ] The scraper test passes against the local\n  database.\n- [ ] The page is saved."

// commandsRun is a run folder with the shipped criteria-commands schema in
// its snapshot and the issue fetch.issue saved, with body, whose read-only
// step answered answer ("" for no answer).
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
			res, err := commands(context.Background(), steps.Input{RunDir: dir, With: map[string]string{}})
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
