package criteria

import (
	"bufio"
	"cmp"
	"context"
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
	"sync"
	"unicode"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// CommandsName is the built-in that records, before an issue's
// implementation, the acceptance criteria whose verification needs a command
// the implementer can't execute (#68).
const CommandsName = "criteria.commands"

// CommandsFile is where criteria.commands records them, in the run folder.
const CommandsFile = "criteria-commands.json"

// CommandsKind is the schema of the answer of the read-only step that lists
// them, schemas/criteria-commands.json.
const CommandsKind = "criteria-commands"

// issueFile is the issue as fetch.issue saved it in the run folder
// (fetch.IssueFile; this package can't import fetch, which needs it).
const issueFile = "issue.json"

// answersDir is the run folder's folder of the read-only roles' answers
// (prompt.AnswersDir).
const answersDir = "answers"

// Unrunnable is an acceptance criterion whose verification needs a command the
// implementer can't execute: the criterion, the command and why.
type Unrunnable struct {
	Criterion string `json:"criterion"`
	Command   string `json:"command"`
	Reason    string `json:"reason"`
}

// Line is the criterion on one line, with its command and the reason, as the
// run's warning and the criteria not confirmed give it. The command is the
// drafter's, unchanged: one with a line break or another control character is
// written as a Go quoted string, which keeps every character.
func (u Unrunnable) Line() string {
	command := u.Command
	if strings.ContainsFunc(command, unicode.IsControl) {
		command = strconv.Quote(command)
	}
	return oneLine(u.Criterion) + ": needs `" + command + "`, which the implementer can't execute: " + oneLine(u.Reason)
}

// Commands is CommandsFile: whether the step that reads the criteria
// answered (Checked), the criteria it listed that the run reports, and
// Warning, what kept it from checking or what it left out. Criteria is
// never nil.
type Commands struct {
	Checked  bool         `json:"checked"`
	Criteria []Unrunnable `json:"criteria"`
	Warning  string       `json:"warning,omitempty"`
}

// NotConfirmed is each criterion as the implementation's criteria not
// confirmed list it.
func (c Commands) NotConfirmed() []string {
	out := make([]string, 0, len(c.Criteria))
	for _, u := range c.Criteria {
		out = append(out, u.Line())
	}
	return out
}

// Lines are the warning the run shows, one line each: nothing when the step
// answered and listed no criterion.
func (c Commands) Lines() []string {
	var out []string
	if n := len(c.Criteria); n > 0 {
		out = append(out, fmt.Sprintf("%d acceptance %s %s a command the implementer can't execute: the run goes on, and reports %s as not confirmed",
			n, plural(n, "criterion", "criteria"), plural(n, "needs", "need"), plural(n, "it", "them")))
		for _, u := range c.Criteria {
			out = append(out, u.Line())
		}
	}
	if c.Warning != "" {
		out = append(out, c.Warning)
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// ReadCommands reads the run folder's CommandsFile; ok is false when the run
// has none, as a run of another workflow, or one whose snapshot predates it.
func ReadCommands(runDir string) (c Commands, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(runDir, CommandsFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, false, fmt.Errorf("%s: %w", filepath.Join(runDir, CommandsFile), err)
	}
	return c, true, nil
}

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(CommandsName, commands)
	})
}

// commands is criteria.commands. Its inputs: answer (optional) names the
// read-only step's answer in the run's answers folder, CommandsFile by
// default; from, that step's ID, in this step's scope. It records the criteria the answer lists in CommandsFile, and never
// stops the run (#68):
//
//   - a criterion that is not, word for word, one of the issue's acceptance
//     criteria is left out, and the warning names it: a whole task list item,
//     its wrapped lines joined, when the issue has any, else text of its
//     body. Each is recorded once, however its whitespace differs;
//   - with no valid answer of this attempt, as when its step failed or hit a
//     usage limit, it records that the criteria were not checked, as a
//     warning: an answer is read only when the step's last end in the run's
//     events is a success, so one an earlier attempt left is never taken
//     for the attempt the run went on from;
//   - its ok outcome's reason is the warning, which the run's events and
//     driver log show.
//
// Captures: count, the number of criteria recorded, and note, what the
// implementer's prompt says of them, "" when there are none.
func commands(_ context.Context, in steps.Input) (steps.Result, error) {
	if in.RunDir == "" {
		return steps.Result{}, errors.New(CommandsName + " needs a run folder")
	}
	name := in.With["answer"]
	if name == "" {
		name = CommandsFile
	}
	if name != filepath.Base(name) || !filepath.IsLocal(name) {
		return steps.Result{}, fmt.Errorf("with.answer %q must be a file name in the run's %s folder", name, answersDir)
	}
	from := in.With["from"]
	if from == "" || strings.Contains(from, "/") {
		return steps.Result{}, errors.New("with.from must name the answering step, by its ID in this step's scope")
	}
	if i := strings.LastIndex(in.Path, "/"); i >= 0 {
		from = in.Path[:i+1] + from
	}
	outcome, err := lastOutcome(in.RunDir, from)
	if err != nil {
		return steps.Result{}, err
	}
	c, err := read(in.RunDir, name, outcome)
	if err != nil {
		return steps.Result{}, err
	}
	if err := stateio.WriteJSONDurable(filepath.Join(in.RunDir, CommandsFile), c); err != nil {
		return steps.Result{}, err
	}
	o := steps.OK()
	if lines := c.Lines(); len(lines) > 0 {
		o.Reason = "warning: " + strings.Join(lines, "; ")
	}
	return steps.Result{Outcome: o, Output: c,
		Captures: map[string]string{"count": strconv.Itoa(len(c.Criteria)), "note": c.note()}}, nil
}

// lastOutcome is the outcome the run's events give the last end of the step
// at path, as success or failed, or "" when it has none.
func lastOutcome(runDir, path string) (string, error) {
	f, err := os.Open(filepath.Join(runDir, audit.EventsFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	outcome := ""
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	for scanner.Scan() {
		r, err := audit.ParseRecord(scanner.Bytes())
		if err != nil || r.Type != audit.EventStepEnd {
			continue
		}
		ids := make([]string, 0, len(r.Path))
		for _, s := range r.Steps() {
			ids = append(ids, s.ID)
		}
		if strings.Join(ids, "/") == path {
			outcome, _ = r.Data["outcome"].(string)
		}
	}
	return outcome, scanner.Err()
}

// read is the record of the answer name, given by a step whose last outcome
// was outcome: its criteria of the issue, or a warning for a step that didn't
// succeed, or an answer that is missing, invalid or lists other text.
func read(runDir, name, outcome string) (Commands, error) {
	c := Commands{Criteria: []Unrunnable{}}
	if outcome != "success" {
		c.Warning = "the acceptance criteria were not checked for a command the implementer can't execute: their step didn't succeed (" + cmp.Or(outcome, "it has not ended") + "), such as when it failed or hit a usage limit (see its step in the run); the implementation still lists each criterion it couldn't confirm"
		return c, nil
	}
	answer, err := os.ReadFile(filepath.Join(runDir, answersDir, name)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		c.Warning = "the acceptance criteria were not checked for a command the implementer can't execute: their step gave no answer (see its step in the run); the implementation still lists each criterion it couldn't confirm"
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := schema.Validate(os.DirFS(filepath.Join(runDir, stateio.SnapshotDir)), CommandsKind, answer); err != nil {
		c.Warning = "the acceptance criteria were not checked for a command the implementer can't execute: their step's answer is not valid (" + oneLine(err.Error()) + "); the implementation still lists each criterion it couldn't confirm"
		return c, nil
	}
	var got struct {
		Criteria []Unrunnable `json:"criteria"`
	}
	if err := json.Unmarshal(answer, &got); err != nil {
		return c, err
	}
	data, err := os.ReadFile(filepath.Join(runDir, issueFile)) // #nosec G304 -- the run's own folder
	if err != nil {
		return c, fmt.Errorf("read the issue the run fetched: %w", err)
	}
	var issue struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(data, &issue); err != nil {
		return c, fmt.Errorf("%s: %w", filepath.Join(runDir, issueFile), err)
	}
	items := checkboxItems(issue.Body)
	body := oneLine(issue.Body)
	var others []string
	seen := map[string]bool{}
	c.Checked = true
	for _, u := range got.Criteria {
		key := oneLine(u.Criterion)
		of := strings.Contains(body, key)
		if len(items) > 0 {
			of = slices.Contains(items, key)
		}
		switch {
		case !of:
			others = append(others, strconv.Quote(key))
		case !seen[key]:
			// Once each, however its whitespace differs.
			seen[key] = true
			c.Criteria = append(c.Criteria, u)
		}
	}
	if len(others) > 0 {
		c.Warning = "left out, as not word for word an acceptance criterion of the issue: " + strings.Join(others, ", ")
	}
	return c, nil
}

// checkboxItem is a task list item's first line: its marker, bullet or
// ordered, the box, checked or not, and its text.
var checkboxItem = regexp.MustCompile(`^\s*(?:[-*+]|\d{1,9}[.)])\s+\[[ xX]\]\s+(.*)$`)

// listOrBlock starts a line that ends a task list item's text: another list
// item, a heading, a fence or a quote.
var listOrBlock = regexp.MustCompile(`^\s*(?:[-*+]\s|\d+[.)]\s|#|` + "```" + `|~~~|>)`)

// fence opens or closes a fenced code block: three or more backticks or
// tildes, indented at most three spaces.
var fence = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")

// checkboxItems is the acceptance criteria of an issue that has task list
// items: each item's text, with the lines it wraps onto joined, whitespace
// collapsed. A line in a fenced code block, as an example of a task list, is
// no item. It is nil for an issue with none.
func checkboxItems(body string) []string {
	var items []string
	open := false
	inFence := "" // the fence a code block opened with, or ""
	for _, line := range strings.Split(body, "\n") {
		if m := fence.FindStringSubmatch(line); m != nil {
			switch {
			case inFence == "":
				inFence = m[1]
			case m[1][0] == inFence[0] && len(m[1]) >= len(inFence) && strings.TrimSpace(line[len(m[0]):]) == "":
				inFence = ""
			}
			open = false
			continue
		}
		if inFence != "" {
			continue
		}
		if m := checkboxItem.FindStringSubmatch(line); m != nil {
			items = append(items, oneLine(m[1]))
			open = true
			continue
		}
		if strings.TrimSpace(line) == "" || listOrBlock.MatchString(line) {
			open = false
			continue
		}
		if open {
			items[len(items)-1] = oneLine(items[len(items)-1] + " " + line)
		}
	}
	return items
}

// note is what the implementer's prompt says of the criteria: each one, and
// that ProdCaptain lists it as not confirmed itself.
func (c Commands) note() string {
	if len(c.Criteria) == 0 {
		return ""
	}
	var s strings.Builder
	s.WriteString("Before this step, ProdCaptain found that these acceptance criteria need a command you can't execute in this step. ")
	s.WriteString("Don't try the command or a variant of it. ProdCaptain adds each one to `criteria_not_confirmed` itself, with its command and reason. ")
	s.WriteString("The rule on a command you can't run doesn't apply to these criteria: list them in neither `criteria_not_confirmed` nor `unfixed_problems`. ")
	s.WriteString("Still make every change the issue asks for, these criteria's included: only their verification is out of this step's reach.\n")
	for _, u := range c.Criteria {
		s.WriteString("- " + u.Line() + "\n")
	}
	return s.String()
}
