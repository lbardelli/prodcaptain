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
	return escapeTicks(oneLine(u.Criterion)) + ": needs " + codeSpan(command) + ", which the implementer can't execute: " + escapeTicks(oneLine(u.Reason))
}

// escapeTicks is text with each backtick and backslash escaped, as
// Markdown reads them (CommonMark 2.4): no backtick of it can open or close
// a code span, so the command's span beside it holds the command, and no
// more; GitHub shows the text as it was.
var escapeTicks = strings.NewReplacer(`\`, `\\`, "`", "\\`").Replace

// Names reports whether entry, a criterion not confirmed as an agent wrote
// it, is criterion: the criterion's whole text, with or without its closing
// period, stands in it as a unit. Before it, the entry starts, or a colon,
// dash, parenthesis, quote or sentence ends; after it, the entry ends, or
// one of those follows, or its sentence ends. A hyphen is a dash only with a
// space on its far side, so a hyphenated word goes on with the criterion.
// "Not run: The DB test passes. It needs Docker." names "The DB test
// passes."; "The smoke test passes on Linux: not run" and "Run smoke-test:
// skipped" name other criteria than "The smoke test passes" and "Run smoke".
func Names(entry, criterion string) bool {
	e, c := oneLine(entry), strings.TrimRight(oneLine(criterion), ".!?")
	if c == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(e[from:], c)
		if i < 0 {
			return false
		}
		i += from
		before := strings.TrimRight(e[:i], " ")
		rest := e[i+len(c):]
		ended := strings.IndexAny(rest, ".!?") == 0
		rest = strings.TrimLeft(rest, ".!?")
		rest = strings.TrimLeft(rest, "\"'`”’")
		after := strings.TrimLeft(rest, " ")
		opens := before == "" || strings.ContainsAny(before[len(before)-1:], ":;,(\"'`.!?") ||
			strings.HasSuffix(before, "—") || strings.HasSuffix(before, "–") || strings.HasSuffix(before, "“") || strings.HasSuffix(before, "‘") ||
			strings.HasSuffix(e[:i], "- ")
		spaced := rest != after
		closes := after == "" || (ended && spaced) || strings.ContainsRune(":;,—–(", []rune(after)[0]) ||
			(after[0] == '-' && (spaced || len(after) == 1 || after[1] == ' '))
		if opens && closes {
			return true
		}
		from = i + 1
	}
}

// Holds reports whether text, a criterion as a step named it, is one c
// records (Which).
func (c Commands) Holds(text string) bool { return c.Which(text) >= 0 }

// Which is the index in c.Criteria of the criterion text stands for: the
// line the run itself lists it with (Unrunnable.Line), or an entry that
// names it (Names), the longest criterion first; -1 for none.
func (c Commands) Which(text string) int {
	best := -1
	for i, u := range c.Criteria {
		if oneLine(text) == u.Line() {
			return i
		}
		if Names(text, u.Criterion) && (best < 0 || len(u.Criterion) > len(c.Criteria[best].Criterion)) {
			best = i
		}
	}
	return best
}

// Consolidate is items with each criterion c records once (#68): the first
// item that stands for it (Which) is kept, with the finding IDs of the
// others that do, and they are dropped, whichever step listed them, so the
// operator records one outcome for it (J3.10). Any other item is kept.
func (c Commands) Consolidate(items []Item) []Item {
	var out []Item
	kept := map[int]int{} // a recorded criterion's index: its item's index in out
	for _, x := range items {
		i := c.Which(x.Criterion)
		if i < 0 {
			out = append(out, x)
			continue
		}
		at, ok := kept[i]
		if !ok {
			kept[i] = len(out)
			out = append(out, x)
			continue
		}
		if x.Finding != "" && !slices.Contains(strings.Split(out[at].Finding, ", "), x.Finding) {
			out[at].Finding = strings.TrimPrefix(out[at].Finding+", "+x.Finding, ", ")
		}
	}
	return out
}

// FixNote is what a review fix step is told of the criteria c records, ""
// for none: a finding whose only gap is proof from one of their commands
// leaves its criterion not confirmed, as it already is, and never waits for
// the operator (#68).
func (c Commands) FixNote() string {
	if len(c.Criteria) == 0 {
		return ""
	}
	var s strings.Builder
	s.WriteString("Before the implementation, ProdCaptain found that these acceptance criteria need a command no step of this run can execute, and lists each as not confirmed for the operator (J3.10):\n")
	for _, u := range c.Criteria {
		s.WriteString("- " + u.Line() + "\n")
	}
	s.WriteString("Don't try those commands or a variant of them. For a finding all that is left of which is proof from one of them, give `review.missing_evidence` naming that criterion, word for word; never `review.operator_needed`. Fix the other findings, and what else such a finding asks, all the same.")
	return s.String()
}

// VerifyNote is what a fix round's verifier is told of the criteria c
// records, "" for none (#68).
func (c Commands) VerifyNote() string {
	if len(c.Criteria) == 0 {
		return ""
	}
	var s strings.Builder
	s.WriteString("These acceptance criteria need a command no step of this run can execute, as ProdCaptain found before the implementation; each is already listed as not confirmed:")
	for _, u := range c.Criteria {
		s.WriteString(" " + strconv.Quote(oneLine(u.Criterion)) + ";")
	}
	s.WriteString(" a finding whose only gap left is proof from one of their commands, which fix-handoff.json's review.missing_evidence or review.operator_needed lists, is not_confirmable, with criterion naming that criterion word for word.")
	return s.String()
}

// codeSpan is text as a Markdown code span that GitHub shows as text, byte
// for byte (CommonMark 6.1): fenced by more backticks than the longest run
// in it, and padded with one space each side when it starts or ends with a
// backtick, or both starts and ends with a space, which the span strips.
func codeSpan(text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") ||
		(len(text) > 1 && strings.HasPrefix(text, " ") && strings.HasSuffix(text, " ") && strings.TrimSpace(text) != "") {
		text = " " + text + " "
	}
	return fence + text + fence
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

// listMarker starts a list item, after its indentation: a bullet or an
// ordered marker, then spaces or tabs, or the line's end (CommonMark 5.2).
var listMarker = regexp.MustCompile(`^([-*+]|\d{1,9}[.)])([ \t]+|$)`)

// taskBox is a list item's task box, checked or not, and its text.
var taskBox = regexp.MustCompile(`^\[[ xX]\]\s+(.*)$`)

// fence opens or closes a fenced code block, after its indentation: three or
// more backticks or tildes.
var fence = regexp.MustCompile("^(`{3,}|~{3,})")

// blockStart is a heading, a quote or a thematic break, after indentation:
// each ends a paragraph, as a list item or a fence does.
var blockStart = regexp.MustCompile(`^(?:#{1,6}(?:\s|$)|>|(?:[-*_][ \t]*){3,}$)`)

// indentOf is line's indentation, in columns, tabs to the next multiple of
// four, and the rest of the line.
func indentOf(line string) (int, string) {
	col := 0
	for i, r := range line {
		switch r {
		case ' ':
			col++
		case '\t':
			col += 4 - col%4
		default:
			return col, line[i:]
		}
	}
	return col, ""
}

// checkboxItems is the acceptance criteria of an issue that has task list
// items: each item's text, with the lines it wraps onto joined, whitespace
// collapsed. It reads the body's blocks as GitHub's Markdown does: list
// items, bullet or ordered, nest by their content's column, and a line in a
// fenced or indented code block, as an example of a task list, is no item,
// however deep in a list the block is. It is nil for an issue with none.
func checkboxItems(body string) []string {
	var items []string
	var lists []int            // the content column of each open list item, innermost last
	open := false              // the last line is a task item's text, so a line may continue it
	para := false              // the last line is paragraph text
	inFence, fenceCol := "", 0 // the open fence, and its container's content column
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r", ""), "\n") {
		indent, rest := indentOf(line)
		blank := strings.TrimSpace(line) == ""
		if inFence != "" {
			if !blank && indent < fenceCol {
				// The list item holding the fence ended, and the fence with it.
				inFence = ""
			} else {
				if m := fence.FindStringSubmatch(rest); m != nil && indent-fenceCol <= 3 &&
					m[1][0] == inFence[0] && len(m[1]) >= len(inFence) && strings.TrimSpace(rest[len(m[1]):]) == "" {
					inFence = ""
				}
				continue
			}
		}
		if blank {
			open, para = false, false
			continue
		}
		container := func() int {
			if len(lists) == 0 {
				return 0
			}
			return lists[len(lists)-1]
		}
		// A line indented less than the innermost item's content leaves that
		// item, unless it continues a paragraph lazily.
		if !para || listMarker.MatchString(rest) || fence.MatchString(rest) || blockStart.MatchString(rest) {
			for len(lists) > 0 && indent < container() {
				lists = lists[:len(lists)-1]
			}
		}
		rel := indent - container()
		switch {
		case rel >= 4:
			// Indented code, or a paragraph's continuation: never an item.
			if open {
				items[len(items)-1] = oneLine(items[len(items)-1] + " " + rest)
			}
			continue
		case fence.MatchString(rest):
			inFence, fenceCol = fence.FindStringSubmatch(rest)[1], container()
			open, para = false, false
			continue
		}
		if m := listMarker.FindStringSubmatch(rest); m != nil {
			// The item's content, after its marker, is read as a block of
			// its own: another list marker nests, a box makes it a task, a
			// fence opens code in the item, and content five or more spaces
			// in is code (R1-3).
			content := ""
			for ; m != nil; m = listMarker.FindStringSubmatch(content) {
				width := len(m[1]) + len(m[2])
				code := len(m[2]) > 4
				if code || len(m[2]) == 0 {
					width = len(m[1]) + 1
				}
				lists = append(lists, indent+width)
				indent += width
				content = rest[len(m[0]):]
				if code {
					content = ""
					break
				}
				rest = content
			}
			switch t := taskBox.FindStringSubmatch(content); {
			case t != nil:
				items = append(items, oneLine(t[1]))
				open, para = true, true
			case fence.MatchString(content):
				inFence, fenceCol = fence.FindStringSubmatch(content)[1], container()
				open, para = false, false
			default:
				open, para = false, strings.TrimSpace(content) != "" && !blockStart.MatchString(content)
			}
			continue
		}
		if blockStart.MatchString(rest) {
			open, para = false, false
			continue
		}
		if open {
			items[len(items)-1] = oneLine(items[len(items)-1] + " " + rest)
		}
		para = true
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
