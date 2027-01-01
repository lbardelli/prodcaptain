// Package prompt holds prompt.compose, which writes an agent's prompt: the
// pinned skill, then the FACTORY CONTRACT block that binds it to the run,
// naming prodcaptain's commands.
package prompt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"prodcaptain/internal/agentcli"
	engexec "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// ComposeName is the built-in that writes an agent's prompt.
const ComposeName = "prompt.compose"

// Compose2Name is ComposeName with the input commands_of (#68), which only it
// takes (ADR-003): the shipped snapshots keep ComposeName's inputs.
const Compose2Name = "prompt.compose@2"

// File is the composed prompt's name in the run folder.
const File = "prompt.md"

// AnswersDir is the folder of the run folder that holds the read-only roles'
// answers: an answer names a file there, never a record the run keeps.
const AnswersDir = "answers"

// The permission classes: a role that edits files, one that only reads them
// and answers with one JSON document, which the engine saves, and an edit
// role that runs interactively with the operator, in the extension's box or
// a terminal, for a skill whose capabilities include interactive (J10.2,
// ADR-009, ADR-019).
const (
	ClassEdit        = "edit"
	ClassReadOnly    = "read-only"
	ClassInteractive = "interactive"
)

// CapabilityInteractive is the capability of a skill that may run in the
// interactive class.
const CapabilityInteractive = "interactive"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(ComposeName, compose1)
		steps.Register(Compose2Name, compose)
	})
}

// compose1 is ComposeName: compose, without commands_of.
func compose1(ctx context.Context, in steps.Input) (steps.Result, error) {
	if in.With["commands_of"] != "" {
		return steps.Result{}, fmt.Errorf("with.commands_of needs %s", Compose2Name)
	}
	return compose(ctx, in)
}

var skillRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// compose is prompt.compose@2, and prompt.compose without commands_of. Its
// inputs:
//
//   - skill: the skill's name; its SKILL.md is read from the run's snapshot;
//   - class: edit, read-only or interactive. Any other is refused, and so is
//     none, and so is interactive for a skill whose front matter's
//     capabilities don't include interactive;
//   - role: an edit role (implementer by default) for the edit and the
//     interactive class, a read-only one (drafter by default) for the
//     read-only class;
//   - checks_after (edit and interactive class): true when the workflow runs the profile's
//     checks after this step, false when it doesn't; the prompt tells the
//     agent which;
//   - schema (read-only class): the kind of the answer's schema, handoff by
//     default; an edit role always writes a handoff;
//   - answer (read-only class, a schema other than handoff): where in the run
//     folder the engine saves the answer;
//   - inputs (optional): files in the worktree the agent works from, separated
//     by commas, listed with their sha256;
//   - args (optional): the skill's arguments;
//   - note (optional): what the role's inputs ask of its answer, as
//     review.inputs gives it;
//   - commands_of (optional, read-only class, Compose2Name only): an edit
//     role whose edit step's commands the block lists, as that step's block would grant them, for a
//     step that reads what that role can execute before it starts (#68).
//
// It writes <run>/prompt.md and captures it as prompt, with file (its path)
// and handoff (where an edit role writes its handoff, in the worktree). A
// read-only role's capture also has schema, the schema file in the run's
// snapshot, kind, that schema's kind (handoff when none was given), and
// answer, the absolute path its answer goes to: a handoff goes where an edit
// role's would. It also makes the agents' run folder in the
// worktree, and has git ignore .prodcaptain/ through the repository's
// info/exclude, so the agent's run files never show as changes. It fails when
// another of the repository's rules keeps that folder visible to git, or git
// tracks a file in it.
func compose(ctx context.Context, in steps.Input) (steps.Result, error) {
	skill, role, class := in.With["skill"], in.With["role"], in.With["class"]
	readOnly := class == ClassReadOnly
	if role == "" {
		role = "implementer"
		if readOnly {
			role = "drafter"
		}
	}
	kind := in.With["schema"]
	if kind == "" {
		kind = "handoff"
	}
	switch {
	case !skillRe.MatchString(skill):
		return steps.Result{}, fmt.Errorf("with.skill %q must be a skill's name", skill)
	case class != ClassEdit && class != ClassInteractive && !readOnly:
		return steps.Result{Outcome: steps.Failed(fmt.Sprintf("class %q is not a permission class: use %s, %s or %s", class, ClassEdit, ClassReadOnly, ClassInteractive),
			"end the run with `prodcaptain abandon "+in.RunID()+"`, then start a new run with class="+ClassEdit+", class="+ClassReadOnly+" or class="+ClassInteractive)}, nil
	case !readOnly && !slices.Contains(selection.EditRoles, role):
		return steps.Result{}, fmt.Errorf("with.role %q is not an edit role (%s)", role, strings.Join(selection.EditRoles, ", "))
	case readOnly && !slices.Contains(selection.ReadOnlyRoles, role):
		return steps.Result{}, fmt.Errorf("with.role %q is not a read-only role (%s)", role, strings.Join(selection.ReadOnlyRoles, ", "))
	case in.RunDir == "":
		return steps.Result{}, errors.New("prompt.compose needs a run folder")
	case !readOnly && in.With["checks_after"] != "true" && in.With["checks_after"] != "false":
		return steps.Result{}, fmt.Errorf("with.checks_after must be true or false, not %q: whether the workflow runs the checks after this step", in.With["checks_after"])
	case !readOnly && kind != "handoff":
		return steps.Result{}, fmt.Errorf("with.schema %q: an edit role writes a handoff", kind)
	case !skillRe.MatchString(kind):
		return steps.Result{}, fmt.Errorf("with.schema %q must be a schema's kind", kind)
	case in.With["commands_of"] != "" && (!readOnly || !slices.Contains(selection.EditRoles, in.With["commands_of"])):
		return steps.Result{}, fmt.Errorf("with.commands_of %q must be an edit role (%s), in the read-only class", in.With["commands_of"], strings.Join(selection.EditRoles, ", "))
	}
	schemaPath := filepath.Join(in.RunDir, stateio.SnapshotDir, "schemas", kind+".json")
	if info, err := os.Stat(schemaPath); err != nil || !info.Mode().IsRegular() {
		return steps.Result{}, fmt.Errorf("with.schema %q: the run's snapshot has no schema %s", kind, schemaPath)
	}

	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return steps.Result{}, fmt.Errorf("read the run: %w", err)
	}
	pins, err := profile.ReadPins(in.RunDir)
	if err != nil {
		return steps.Result{}, fmt.Errorf("read the run's pins: %w", err)
	}
	pin, err := selection.Role(pins, role)
	if err != nil {
		return steps.Result{}, err
	}
	prof, err := profile.Load(homeOf(in.RunDir), run.Project)
	if err != nil {
		return steps.Result{}, err
	}
	// The run may hold the worktree's claim, which would park a new run: it
	// ends first.
	abandon := "end the run with `prodcaptain abandon " + run.ID + "`, then "
	skillDir := filepath.Join(in.RunDir, stateio.SnapshotDir, "skills", skill)
	skillText, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md")) // #nosec G304 -- the run's snapshot
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{Outcome: steps.Failed("the run's snapshot has no skill "+skill, abandon+"start a new run that names a skill this build ships")}, nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	if class == ClassInteractive {
		caps, err := Capabilities(skillText)
		if err != nil {
			return steps.Result{}, fmt.Errorf("skill %s: %w", skill, err)
		}
		if !slices.Contains(caps, CapabilityInteractive) {
			return steps.Result{Outcome: steps.Failed("skill "+skill+" is not interactive: its capabilities do not include "+CapabilityInteractive,
				abandon+"start a new run with class="+ClassEdit+" or class="+ClassReadOnly)}, nil
		}
	}
	refs, absent, err := references(skillDir, skillText)
	if err != nil {
		return steps.Result{}, fmt.Errorf("skill %s: %w", skill, err)
	}
	if len(absent) > 0 {
		return steps.Result{Outcome: steps.Failed("the run's snapshot lacks "+strings.Join(absent, ", ")+", which skill "+skill+" requires",
			"install a ProdCaptain build that ships them, then "+abandon+"run it again with `prodcaptain rerun "+run.ID+"`")}, nil
	}
	inputs, missing, err := manifest(in.ProjectRoot, in.With["inputs"])
	if err != nil {
		return steps.Result{}, err
	}
	if len(missing) > 0 {
		return steps.Result{Outcome: steps.Failed("missing inputs: "+strings.Join(missing, ", "), "write each input into the worktree, then `prodcaptain resume "+run.ID+"`")}, nil
	}
	handoffRel := handoff.Rel(run.ID)
	answer := ""
	if readOnly {
		answer = filepath.Join(in.ProjectRoot, handoffRel)
		if kind != "handoff" {
			name := in.With["answer"]
			if name == "" || name != filepath.Base(name) || !filepath.IsLocal(name) {
				return steps.Result{}, fmt.Errorf("with.answer %q must be a file name, for an answer per schema %s in the run's %s folder", name, kind, AnswersDir)
			}
			answer = filepath.Join(in.RunDir, AnswersDir, name)
		}
	}
	if o, err := CheckWorkDir(ctx, in.ProjectRoot, run.ID, ""); err != nil || o != nil {
		if err != nil {
			return steps.Result{}, err
		}
		return steps.Result{Outcome: *o}, nil
	}

	b := block{
		runID: run.ID, role: role, class: class, skill: skill,
		skillSHA: sha(skillText), args: in.With["args"], inputs: inputs, handoff: handoffRel,
		checksAfter: in.With["checks_after"] == "true",
		readOnly:    readOnly, schema: kind, note: strings.TrimSpace(in.With["note"]),
	}
	if slices.Contains(DecisionRoles, role) {
		// The rules ask for notes in the handoff, which the handoff schema of a
		// snapshot from before #103 refuses.
		schemas, err := handoff.Content(in.RunDir)
		if err != nil {
			return steps.Result{}, err
		}
		if b.rules, err = schema.Declares(schemas, "handoff", "assumptions", "follow_ups"); err != nil {
			return steps.Result{}, err
		}
	}
	if b.profileJSON, b.docs, b.checks, err = profileParts(prof, in.ProjectRoot); err != nil {
		return steps.Result{}, err
	}
	linked, err := linkedDocs(homeOf(in.RunDir), prof)
	if err != nil {
		return steps.Result{Outcome: steps.Failed(err.Error(), "correct context.contracts_project in "+prof.Path+", then `prodcaptain resume "+run.ID+"`")}, nil
	}
	b.docs = append(b.docs, linked...)
	switch of := in.With["commands_of"]; {
	case !readOnly:
		if err := b.grant(ctx, prof, pin.Provider); err != nil {
			return steps.Result{}, err
		}
	case of != "":
		// What the edit role's step will grant, from its own pin (#68).
		ofPin, err := selection.Role(pins, of)
		if err != nil {
			return steps.Result{}, err
		}
		if err := b.grant(ctx, prof, ofPin.Provider); err != nil {
			return steps.Result{}, err
		}
		b.commandsOf = of
		// A check with a not_applicable_reason never runs, in the step or
		// after it: it verifies no criterion (R3-2).
		registered, err := prof.Checks()
		if err != nil {
			return steps.Result{}, err
		}
		for _, c := range registered {
			switch {
			case c.NotApplicableReason != nil:
				b.unrun = append(b.unrun, c.ID)
			case c.Runtime:
				b.vmChecks = append(b.vmChecks, c.ID)
			case c.Network:
				b.netChecks = append(b.netChecks, c.ID)
			}
		}
		// Where the check service runs each check says what it can reach
		// (ADR-024, R4-2).
		if len(b.vmChecks) > 0 {
			rt, err := prof.Runtime()
			if err != nil {
				return steps.Result{}, err
			}
			b.vmNetwork = rt != nil && rt.Network
		}
	}
	if kind == "handoff" {
		// The agent is shown the schema itself: schemas/ is a folder of
		// ProdCaptain's own repository, never of the project's worktree (#175).
		schemas, err := handoff.Content(in.RunDir)
		if err != nil {
			return steps.Result{}, err
		}
		if b.handoffSchema, err = handoff.Instructions(schemas); err != nil {
			return steps.Result{}, err
		}
	}
	if !readOnly {
		if b.handoffCheck, err = HandoffCommand(run.ID, handoffRel); err != nil {
			return steps.Result{}, err
		}
	}
	if kind == "handoff" {
		// The agent step that wrote an invalid handoff runs again: its new
		// session is told what was wrong.
		retry, ok, err := handoff.ReadRetry(in.RunDir)
		if err != nil {
			return steps.Result{}, err
		}
		if ok && retry.Path == handoffRel {
			b.retry = retry.Note(readOnly)
		}
		fixed, ok, err := handoff.ReadFixed(in.RunDir)
		if err != nil {
			return steps.Result{}, err
		}
		if ok && fixed.For(in.Path) {
			b.fixed = fixed.Note()
			defer func() { _ = handoff.ClearFixed(in.RunDir) }()
		}
	}
	var body strings.Builder
	body.WriteString(strings.TrimRight(string(skillText), "\n"))
	for _, r := range refs {
		fmt.Fprintf(&body, "\n\n---\n\nReference file `%s` of skill %s (from the run's snapshot):\n\n%s", r.path, skill, strings.TrimRight(r.text, "\n"))
	}
	text := body.String() + "\n\n---\n\n" + b.String()

	path := filepath.Join(in.RunDir, File)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return steps.Result{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return steps.Result{}, err
	}
	output := map[string]any{"file": path, "handoff": handoffRel, "skill": skill, "skill_sha256": b.skillSHA, "role": role, "class": class, "provider": pin.Provider}
	captures := map[string]string{"prompt": text, "file": path, "handoff": handoffRel}
	if readOnly {
		output["schema"], output["kind"], output["answer"] = schemaPath, kind, answer
		captures["schema"], captures["kind"], captures["answer"] = schemaPath, kind, answer
	}
	return steps.Result{Outcome: steps.OK(), Output: output, Captures: captures}, nil
}

// grant sets the commands an edit role on provider runs through the run's
// check service: the registered checks, where the check sandbox applies, and
// with them the tasks, the project's VM and the test devices, which the same
// service reaches (ADR-024, ADR-025). b.checks must be set.
func (b *block) grant(ctx context.Context, prof *profile.Profile, provider string) error {
	if len(b.checks) > 0 {
		b.checkCommand = CheckCommand(ctx, provider)
	}
	if b.checkCommand == "" {
		return nil
	}
	tasks, err := prof.Tasks()
	if err != nil {
		return err
	}
	for _, t := range tasks {
		b.tasks = append(b.tasks, t.ID)
	}
	if len(b.tasks) > 0 {
		b.taskCommand = runnerCommand(agentcli.RunnerCommandTask)
	}
	rt, err := prof.Runtime()
	if err != nil {
		return err
	}
	if rt != nil {
		b.execCommand = runnerCommand(agentcli.RunnerCommandExec)
	}
	list, err := prof.Checks()
	if err != nil {
		return err
	}
	if b.platforms = profile.MobilePlatforms(list); len(b.platforms) > 0 {
		b.deviceCommand = runnerCommand(agentcli.RunnerCommandDevice)
	}
	return nil
}

// sandboxUsable reports whether the check sandbox can be applied where the
// agent runs, as this process runs it: not inside another sandbox, which the
// seatbelt can't nest in. Tests replace it.
var sandboxUsable = func(ctx context.Context) bool {
	return os.Getenv(sandbox.EnvInSandbox) == "" && sandbox.Probe(ctx, sandbox.Exec) == nil
}

// CheckCommand is the command an edit role on provider runs a check with,
// `prodcaptain check` as the step's check tool grants it, or "" when the role
// runs none: where the run's driver can't apply the seatbelt. Claude and Codex
// alike ask the run's check service, which runs the check outside the agent's
// own sandbox, so the seatbelt never nests inside Codex's (ADR-024).
func CheckCommand(ctx context.Context, provider string) string {
	if (provider != selection.Claude && provider != selection.Codex) || !sandboxUsable(ctx) {
		return ""
	}
	return runnerCommand(agentcli.RunnerCommandCheck)
}

// runnerCommand is the shell command of the runner command kind, or "" when
// this binary's path can't be had.
func runnerCommand(kind agentcli.RunnerCommandKind) string {
	exe, err := engexec.ProdCaptainExecutable()
	if err != nil {
		return ""
	}
	return agentcli.RunnerCommand{Kind: kind, Executable: exe}.ShellCommand()
}

// HandoffCommand is the command an edit role checks its handoff at rel
// with, against the handoff schema of the run runID's snapshot: `prodcaptain
// handoff validate`, as the agent step's grant names it (#175).
func HandoffCommand(runID, rel string) (string, error) {
	exe, err := engexec.ProdCaptainExecutable()
	if err != nil {
		return "", fmt.Errorf("resolve the handoff check command's executable: %w", err)
	}
	return agentcli.RunnerCommand{Kind: agentcli.RunnerCommandHandoffValidate, Executable: exe}.ShellCommand() + " " + rel + " --run " + runID, nil
}

// PlanCheckCommand is the command an edit role checks the plan it writes at
// rel with, before the operator accepts it: `prodcaptain plan check`, as the
// agent step's grant names it (#260).
func PlanCheckCommand(rel string) (string, error) {
	exe, err := engexec.ProdCaptainExecutable()
	if err != nil {
		return "", fmt.Errorf("resolve the plan check command's executable: %w", err)
	}
	return agentcli.RunnerCommand{Kind: agentcli.RunnerCommandPlanCheck, Executable: exe}.ShellCommand() + " " + rel, nil
}

// reference is one file of a skill's references/ folder, inlined in its
// prompt.
type reference struct{ path, text string }

// Requirement is one entry of a skill's requires front matter.
type Requirement struct {
	Path     string `yaml:"path"`
	Optional bool   `yaml:"optional"`
}

// references reads the references/ files the skill's front matter requires,
// from the skill's folder dir in the run's snapshot, in the order it lists
// them. absent names each required one the snapshot lacks; a missing optional
// one is left out. Other requires entries (scripts, files of other skills or
// of the project) are not the skill's references, and are not inlined.
func references(dir string, skillText []byte) (refs []reference, absent []string, err error) {
	reqs, err := Requires(skillText)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range reqs {
		p := path.Clean(r.Path)
		if !strings.HasPrefix(p, "references/") {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(p)) {
			return nil, nil, fmt.Errorf("requires path %q must be inside the skill's folder", r.Path)
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p))) // #nosec G304 -- the run's snapshot
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if !r.Optional {
				absent = append(absent, path.Join("skills", filepath.Base(dir), p))
			}
		case err != nil:
			return nil, nil, err
		default:
			refs = append(refs, reference{p, string(data)})
		}
	}
	return refs, absent, nil
}

// FrontMatter is a SKILL.md's front matter: the lines between its first
// line, "---", and the next line that is exactly "---". ok is false without
// both, so a line such as "---note" never closes it.
func FrontMatter(skillText []byte) (front string, ok bool) {
	rest, ok := strings.CutPrefix(strings.ReplaceAll(string(skillText), "\r\n", "\n"), "---\n")
	if !ok {
		return "", false
	}
	var lines []string
	for _, line := range strings.SplitAfter(rest, "\n") {
		if strings.TrimSuffix(line, "\n") == "---" {
			return strings.Join(lines, "\n"), true
		}
		lines = append(lines, strings.TrimSuffix(line, "\n"))
	}
	return "", false
}

// Requires reads the requires list of a SKILL.md's front matter. Only that
// key is parsed: the other keys are free text, which need not be valid YAML.
func Requires(skillText []byte) ([]Requirement, error) {
	front, ok := FrontMatter(skillText)
	if !ok {
		return nil, nil
	}
	var block []string
	inRequires := false
	for _, line := range strings.Split(front, "\n") {
		if line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "-") {
			inRequires = strings.HasPrefix(line, "requires:")
		}
		if inRequires {
			block = append(block, line)
		}
	}
	var doc struct {
		Requires []Requirement `yaml:"requires"`
	}
	if err := yaml.Unmarshal([]byte(strings.Join(block, "\n")), &doc); err != nil {
		return nil, fmt.Errorf("the front matter's requires: %w", err)
	}
	return doc.Requires, nil
}

// Capabilities reads the capabilities list of a SKILL.md's front matter, such
// as [read-repo, edit-repo, interactive]. Only that key is parsed, as
// Requires parses only its own.
func Capabilities(skillText []byte) ([]string, error) {
	front, ok := FrontMatter(skillText)
	if !ok {
		return nil, nil
	}
	for _, line := range strings.Split(front, "\n") {
		if strings.HasPrefix(line, "capabilities:") {
			var doc struct {
				Capabilities []string `yaml:"capabilities"`
			}
			if err := yaml.Unmarshal([]byte(line), &doc); err != nil {
				return nil, fmt.Errorf("the front matter's capabilities: %w", err)
			}
			return doc.Capabilities, nil
		}
	}
	return nil, nil
}

// homeOf is ProdCaptain's home of the run folder dir, <home>/runs/<project>/<id>.
func homeOf(dir string) string { return filepath.Dir(filepath.Dir(filepath.Dir(dir))) }

// input is one file of the input manifest.
type input struct{ path, sha256 string }

// manifest reads the inputs, relative to the worktree, with their sha256.
func manifest(worktree, list string) (inputs []input, missing []string, err error) {
	for _, p := range strings.Split(list, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if !filepath.IsLocal(p) {
			return nil, nil, fmt.Errorf("input %q must be a path inside the worktree", p)
		}
		data, err := os.ReadFile(filepath.Join(worktree, p)) // #nosec G304 -- a file in the run's worktree
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, p)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		inputs = append(inputs, input{filepath.ToSlash(p), sha(data)})
	}
	return inputs, missing, nil
}

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// contractDoc is one contract document of the profile, and whether it exists.
// project and worktree name the project that holds it, when it is another
// one (#182): ref is then its path there.
type contractDoc struct {
	role, ref         string
	present           bool
	project, worktree string
}

// linkedDocs are the contract documents of the project that holds the
// contracts of p, when p's context.contracts_project names one (#182): the
// agent reads them there, and changes none.
func linkedDocs(home string, p *profile.Profile) ([]contractDoc, error) {
	pr, err := p.Project()
	if err != nil {
		return nil, err
	}
	if pr.ContractsProject == "" {
		return nil, nil
	}
	h, err := profile.Contracts(home, p, pr)
	if err != nil {
		return nil, err
	}
	var docs []contractDoc
	for _, d := range h.Project.Docs {
		ref := d.Path
		if d.Section != "" {
			ref += "#" + d.Section
		}
		_, statErr := os.Stat(filepath.Join(h.Worktree(), filepath.FromSlash(d.Path)))
		docs = append(docs, contractDoc{role: d.Role, ref: ref, present: statErr == nil, project: h.ID(), worktree: h.Worktree()})
	}
	return docs, nil
}

// profileParts are what the block takes from the profile: its document,
// indented; its contract documents; and its check IDs.
func profileParts(p *profile.Profile, worktree string) (indented string, docs []contractDoc, checks []string, err error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, p.Doc, "", "  "); err != nil {
		return "", nil, nil, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	var shape struct {
		Context struct {
			Docs []struct {
				Role    string `json:"role"`
				Path    string `json:"path"`
				Section string `json:"section"`
			} `json:"docs"`
		} `json:"context"`
		Checks []struct {
			ID string `json:"id"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return "", nil, nil, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	for _, d := range shape.Context.Docs {
		ref := d.Path
		if d.Section != "" {
			ref += "#" + d.Section
		}
		_, statErr := os.Stat(filepath.Join(worktree, filepath.FromSlash(d.Path)))
		docs = append(docs, contractDoc{role: d.Role, ref: ref, present: statErr == nil})
	}
	for _, c := range shape.Checks {
		checks = append(checks, c.ID)
	}
	return buf.String(), docs, checks, nil
}

// PrepareWorkDir makes the agents' run folder rel in the worktree, and has git
// ignore .prodcaptain/ through info/exclude, as native skills do for .factory/.
func PrepareWorkDir(ctx context.Context, worktree, rel string) error {
	if err := os.MkdirAll(filepath.Join(worktree, rel), 0o700); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	cmd.Dir = worktree
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("find the git folder of %s: %w: %s", worktree, err, strings.TrimSpace(stderr.String()))
	}
	exclude := filepath.Join(strings.TrimSpace(string(out)), "info", "exclude")
	line := handoff.WorkDir + "/"
	data, err := os.ReadFile(exclude) // #nosec G304 -- the repository's own exclude file
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if slices.Contains(strings.Split(string(data), "\n"), line) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		return err
	}
	// Added in place, in one appending write, never by replacing the file:
	// linked worktrees share it, and their runs, or another tool, may add a
	// line at once. Two runs can then both add this one, which is harmless. The
	// newline before it ends a last line that has none.
	f, err := os.OpenFile(exclude, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) // #nosec G302 G304 -- git's own file and mode
	if err != nil {
		return err
	}
	_, err = f.WriteString("\n" + line + "\n")
	return errors.Join(err, f.Close())
}

// CheckWorkDir makes the agents' run folder of the run runID in worktree
// (PrepareWorkDir), and the folder sub inside it when given, and checks that
// git tracks no file in it and ignores it, so a run file never changes a
// tracked file or shows as a change. No folder on the way, from .prodcaptain to
// sub, may be a symbolic link, which would send a write elsewhere; a file in
// it is written by rename (stateio), which replaces a link rather than follow
// it. A problem is a failed outcome, with the recovery and the resume of the
// run; nil means the folder is ready. Every step that writes into the folder
// calls it first.
func CheckWorkDir(ctx context.Context, worktree, runID, sub string) (*steps.Outcome, error) {
	workDir := filepath.Dir(handoff.Rel(runID))
	dirs := filepath.Join(workDir, sub)
	rel := ""
	for _, part := range strings.Split(dirs, string(filepath.Separator)) {
		rel = filepath.Join(rel, part)
		info, err := os.Lstat(filepath.Join(worktree, rel))
		if errors.Is(err, fs.ErrNotExist) {
			break // made below, as a folder
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			o := steps.Failed(rel+" is a symbolic link, in the way to the folder where the agent writes its run files, so a write could change a file outside it",
				"remove the link with `rm "+rel+"` in the worktree, then `prodcaptain resume "+runID+"`")
			return &o, nil
		}
	}
	if err := PrepareWorkDir(ctx, worktree, workDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(worktree, dirs), 0o700); err != nil {
		return nil, err
	}
	// No ignore rule hides a file git tracks, so that cause comes first. In the
	// recovery, -f is for a file that changed after it was staged; --cached
	// keeps the files themselves.
	tracked, err := gitTracked(ctx, worktree, workDir)
	if err != nil {
		return nil, err
	}
	if len(tracked) > 0 {
		o := steps.Failed("git tracks "+strings.Join(tracked, ", ")+", in the folder where the agent writes its run files, so they would show as changes",
			"run `git rm -r -f --cached -- "+workDir+"` in the worktree, which stops tracking them and keeps the files, then `prodcaptain resume "+runID+"`")
		return &o, nil
	}
	// The folder, not only the handoff: git then ignores every file in it.
	ignored, err := gitIgnores(ctx, worktree, workDir)
	if err != nil {
		return nil, err
	}
	if !ignored {
		// The rule can be on the folder or on a parent, which git names only
		// when asked about that one; and without --no-index it names none for
		// a folder that holds a tracked file.
		o := steps.Failed("git does not ignore "+workDir+", where the agent writes its run files, so they would show as changes: another ignore rule overrides the "+handoff.WorkDir+"/ line of the repository's info/exclude",
			"run `git check-ignore -v --no-index "+strings.Join([]string{handoff.WorkDir, filepath.Dir(workDir), workDir}, " ")+"` in the worktree to see the rules, remove each that starts with ! or add a "+handoff.WorkDir+"/ line at the end of the worktree's .gitignore, then `prodcaptain resume "+runID+"`")
		return &o, nil
	}
	return nil, nil
}

// gitTracked lists the files under path, relative to the worktree, that are
// in git's index.
func gitTracked(ctx context.Context, worktree, path string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--", path)
	cmd.Dir = worktree
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ask git which files of %s it tracks: %w: %s", path, err, strings.TrimSpace(stderr.String()))
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), nil
}

// gitIgnores reports whether git ignores path, relative to the worktree, by
// all its rules: a .gitignore takes precedence over info/exclude.
func gitIgnores(ctx context.Context, worktree, path string) (bool, error) {
	cmd := exec.CommandContext(ctx, "git", "check-ignore", "-q", "--", path)
	cmd.Dir = worktree
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // 1 is not ignored; more is a failure
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ask git whether it ignores %s: %w: %s", path, err, strings.TrimSpace(stderr.String()))
	}
	return true, nil
}

// block is the FACTORY CONTRACT block.
type block struct {
	runID       string
	role        string
	class       string
	skill       string
	skillSHA    string
	args        string
	profileJSON string
	docs        []contractDoc
	checks      []string
	// unrun are the checks, of checks, with a not_applicable_reason, which
	// never run; vmChecks those the check service runs in the project's VM,
	// whose network is vmNetwork; netChecks those it runs in the check
	// sandbox with the network. Set only for commandsOfRole.
	unrun       []string
	vmChecks    []string
	netChecks   []string
	vmNetwork   bool
	checksAfter bool
	inputs      []input
	handoff     string
	// rules is whether the block carries the decision rules: a delivery
	// role, whose snapshot's handoff schema takes their notes.
	rules bool
	// readOnly is a read-only role's block, whose answer is a JSON document
	// per schema, which the engine saves; note is what its inputs ask of it.
	readOnly bool
	schema   string
	note     string

	// checkCommand is the command the agent runs a check with, before its
	// ID; "" when it runs none.
	checkCommand string
	// tasks are the profile's task IDs, and taskCommand the command the
	// agent runs one with; execCommand is the one it runs a command in the
	// project's VM with, "" when the project has no runtime.
	tasks       []string
	taskCommand string
	execCommand string
	// platforms are the test devices of the profile's mobile checks, and
	// deviceCommand the command the agent operates one with.
	platforms     []string
	deviceCommand string
	// commandsOf is the edit role whose edit step's commands a read-only
	// block lists (#68), "" for none.
	commandsOf string
	// handoffSchema is what the block says of the handoff schema, when the
	// output is a handoff; handoffCheck, the command an edit role checks its
	// handoff with; retry, what was wrong with the handoff this agent step's
	// earlier session wrote, when it runs again for it.
	handoffSchema string
	handoffCheck  string
	retry         string
	// fixed is what a setup fix changed for an agent step that stopped as
	// blocked on something it couldn't run (#357).
	fixed string
}

func (b block) String() string {
	var s strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&s, format+"\n", a...) }
	p("FACTORY CONTRACT")
	p("")
	p("Run: %s", b.runID)
	p("Role: %s", b.role)
	p("Permission class: %s", b.class)
	p("Skill: %s (pinned, sha256 %s)", b.skill, b.skillSHA)
	if b.args != "" {
		p("Arguments: %s", b.args)
	}
	p("")
	p("Profile values (this project only):")
	p("%s", b.profileJSON)
	p("")
	p("Contract documents (by role; a missing one is reported, never invented):")
	if len(b.docs) == 0 {
		p("- none: the profile lists no contract documents")
	}
	for _, d := range b.docs {
		state := "missing"
		switch {
		case d.present:
			state = "present"
		case d.role == "adr_dir":
			// #191: an ADR folder that doesn't exist holds no ADR yet.
			state = "no ADR yet; the first ADR written there creates the folder"
		}
		if d.project != "" {
			p("- %s `%s`: %s, in the ProdCaptain project %s at %s, which holds this project's contracts: read it there; only a run of that project changes it", d.role, d.ref, state, d.project, d.worktree)
			continue
		}
		p("- %s `%s`: %s", d.role, d.ref, state)
	}
	p("")
	p("Input manifest (repo-relative path and sha256):")
	if len(b.inputs) == 0 {
		p("- none")
	}
	for _, in := range b.inputs {
		p("- `%s` sha256:%s", in.path, in.sha256)
	}
	if b.note != "" {
		p("")
		p("Role inputs (read them; they are where this step starts):")
		p("%s", b.note)
	}
	p("")
	if b.readOnly {
		p("Output: answer with one JSON document per schema `%s`, as your final answer.", b.schema)
		p("ProdCaptain saves it. Write no file.")
		p("")
		if b.handoffSchema != "" {
			p("%s", b.handoffSchema)
			p("")
		}
		b.commandsOfRole(p)
		p("Tool and output rules:")
		p("- This role is read-only: it edits no file, runs no project code or check,")
		p("  and uses no network. A write fails the step.")
		// Codex has no file-reading tool besides its shell, which the read-only
		// profile confines: told to run no command, it reads nothing (#83). Git is
		// not offered: the profile denies ~/.gitconfig, which git stops on.
		p("- Read files with the available file-reading tools. If your adapter exposes")
		p("  only a shell tool, use it for read-only inspection alone: commands that")
		p("  read, list or search files, such as cat, sed -n, ls and rg.")
		p("- No `git add`, commit, push, branch change or any `gh` write. They are not this")
		p("  step's work: a workflow that delivers the change does them itself.")
		p("- Do not truncate findings, criteria or paths.")
		b.blocked(p)
		b.retryNote(p)
		return s.String()
	}
	p("Output: write `%s` as one JSON document per schema `handoff`.", b.handoff)
	p("")
	p("%s", b.handoffSchema)
	p("")
	p("Before you end, check the handoff with exactly `%s` from", b.handoffCheck)
	p("the worktree. It reads the file and changes nothing. Fix the file and run it again")
	p("until it passes: after this step, ProdCaptain validates the handoff the same way.")
	p("")
	p("Tool and output rules:")
	p("- Use the available file-reading tools first. If your adapter exposes a shell")
	p("  tool instead, use it only for read-only inspection of the named inputs and")
	p("  files in the current worktree relevant to the task.")
	// An edit role runs checks with `prodcaptain check`, which its step's check
	// tool grants, where the check sandbox applies: the run's check service
	// runs them outside the agent's own sandbox, Claude's or Codex's (ADR-024).
	// A read-only role runs none.
	switch {
	case len(b.checks) == 0:
		p("- Do not use the shell to write files, execute project code, or access the")
		p("  network. The profile registers no checks.")
	case b.checkCommand != "":
		p("- Do not use the shell to write files, execute project code, or access the")
		p("  network, except for the registered checks: run each with exactly")
		p("  `%s <id>` from the worktree, one ID per command. It runs the", b.checkCommand)
		p("  check in the check sandbox, with no network, no git metadata and no")
		p("  credentials, and its result is your feedback only, never delivery")
		p("  evidence. Run no check any other way.")
		if b.checksAfter {
			p("  ProdCaptain runs every registered check after this step, and only those")
			p("  results count. The registered check IDs: %s.", strings.Join(b.checks, " "))
		} else {
			p("  This workflow runs no checks after this step, so say in your output which")
			p("  checks you ran and their results. The registered check IDs: %s.", strings.Join(b.checks, " "))
		}
		if b.taskCommand != "" {
			p("- Run a registered task, such as a database reset, with exactly")
			p("  `%s <id>` from the worktree, one ID per command. The task IDs: %s.", b.taskCommand, strings.Join(b.tasks, " "))
		}
		if b.execCommand != "" {
			p("- To build, test or diagnose, run a command in the project's VM with exactly")
			p("  `%s -- <command>` from the worktree. It sees the worktree's files,", b.execCommand)
			p("  without git metadata, and the services the run started; and of the")
			p("  network only what the project's runtime allows.")
		}
		if b.deviceCommand != "" {
			p("- To install, launch, drive or look at the app on the run's test device,")
			p("  run `%s <%s> <operation> [<arg>...]` from the worktree: install <app>,", b.deviceCommand, strings.Join(b.platforms, "|"))
			p("  launch <app-id>, open-url <url>, tap <x> <y>, swipe <x1> <y1> <x2> <y2>,")
			p("  type <text>, ui, screenshot <path>, logs, reset <app-id>, info, and for")
			p("  android reverse <port>. Paths are in the worktree. It reaches only the")
			p("  device the run assigned; never run xcrun simctl, idb, emulator or adb.")
		}
		if b.taskCommand != "" || b.execCommand != "" || b.deviceCommand != "" {
			p("  The run's check service runs these too, only during this step: read the")
			p("  output and the exit status, fix the cause and run them again.")
		}
	default:
		p("- Do not use the shell to write files, execute project code, or access the")
		if b.checksAfter {
			p("  network. Run no checks: ProdCaptain runs every registered check after this")
			p("  step, and only those results count. The registered check IDs: %s.", strings.Join(b.checks, " "))
		} else {
			p("  network. Run no checks: this workflow runs none after this step either, so")
			p("  say in your output that none ran. The registered check IDs: %s.", strings.Join(b.checks, " "))
		}
	}
	p("- No `git add`, commit, push, branch change or any `gh` write. They are not this")
	p("  step's work: a workflow that delivers the change does them itself.")
	p("- A command the rules above don't list, such as a test command a project")
	p("  document gives, needs an approval nobody can give in this step: don't run it,")
	p("  or a variant of it. Run what the document means through the commands listed")
	p("  above when one fits; otherwise list the criterion it would verify in")
	p("  `criteria_not_confirmed` and the reason in `unfixed_problems`.")
	p("- Do not truncate findings, criteria or paths.")
	p("- Use editing tools for changes, only inside allowed_paths and outside deny_paths.")
	b.blocked(p)
	b.retryNote(p)
	return s.String()
}

// commandsOfRole lists, in a read-only block, the commands the edit role
// commandsOf can execute in its edit step, as that step's block grants them
// (#68); nothing when the block names no such role.
func (b block) commandsOfRole(p func(string, ...any)) {
	if b.commandsOf == "" {
		return
	}
	p("Commands the %s can execute in its edit step (it runs no other: any other", b.commandsOf)
	p("command is refused, for an approval nobody can give in an unattended step):")
	p("- Reading, searching and editing the worktree's files.")
	checks := slices.DeleteFunc(slices.Clone(b.checks), func(id string) bool { return slices.Contains(b.unrun, id) })
	other := func(ids ...[]string) []string {
		return slices.DeleteFunc(slices.Clone(checks), func(id string) bool {
			return slices.ContainsFunc(ids, func(list []string) bool { return slices.Contains(list, id) })
		})
	}
	switch {
	case len(b.checks) == 0:
		p("- No check: the profile registers none.")
	case len(checks) == 0:
		p("- No check: every registered check is not applicable here, so none runs.")
	case b.checkCommand == "":
		p("- No check: the check sandbox can't apply where the run's driver runs, so the")
		p("  %s runs none. ProdCaptain runs the registered checks after the step: %s.", b.commandsOf, strings.Join(checks, " "))
	default:
		p("- Each registered check, with `prodcaptain check <id>`, where the run's check")
		p("  service runs it, with no git metadata and no credentials:")
		if sandbox := other(b.vmChecks, b.netChecks); len(sandbox) > 0 {
			p("  - in the check sandbox, with no network: %s.", strings.Join(sandbox, " "))
		}
		if len(b.netChecks) > 0 {
			p("  - in the check sandbox, with the network: %s.", strings.Join(b.netChecks, " "))
		}
		if len(b.vmChecks) > 0 {
			reach := "and of the network only the guest's own services"
			if b.vmNetwork {
				reach = "and the internet, as the project's runtime allows"
			}
			p("  - in the project's VM, with the services the run started %s: %s.", reach, strings.Join(b.vmChecks, " "))
		}
	}
	if len(b.unrun) > 0 {
		p("- Never a check registered as not applicable here, which no step runs, in the")
		p("  step or after it, so it verifies no criterion: %s.", strings.Join(b.unrun, " "))
	}
	if b.taskCommand != "" {
		p("- Each registered task, with `prodcaptain task <id>`: %s.", strings.Join(b.tasks, " "))
	} else {
		p("- No task: the profile registers none the %s can run.", b.commandsOf)
	}
	if b.execCommand != "" {
		p("- Any command in the project's VM, with `prodcaptain exec -- <command>`: it sees")
		p("  the worktree's files, without git metadata, the guest's own disk, such as its")
		p("  /tmp, which it can read and write, and the services the run started; and of")
		p("  the network only what the project's runtime allows (ADR-024). It never reaches")
		p("  the operator's Docker, a host network or the host's files outside the worktree.")
	} else {
		p("- No command in a VM: the project has no runtime the %s can use.", b.commandsOf)
	}
	if b.deviceCommand != "" {
		p("- The run's test devices (%s), with `prodcaptain device`: install, launch,", strings.Join(b.platforms, ", "))
		p("  drive and look at the app; never a real device.")
	}
	p("")
}

// retryNote ends the block of an agent step that runs again for its invalid
// handoff with what was wrong with it.
func (b block) retryNote(p func(string, ...any)) {
	if b.fixed != "" {
		p("")
		p("Setup fixed:")
		p("%s", b.fixed)
	}
	if b.retry == "" {
		return
	}
	p("")
	p("Handoff to write again:")
	p("%s", b.retry)
}

// blocked ends the block: the decision rules, for a delivery role, and what
// the agent does when the work can't be completed.
func (b block) blocked(p func(string, ...any)) {
	if b.rules {
		p("%s", strings.TrimSuffix(decisionRules, "\n"))
	}
	p("")
	switch {
	case b.readOnly && b.schema != "handoff":
		p("Missing inputs: when an input or document the work needs is missing, say so in")
		p("the answer as the skill's output rules say. Never invent a missing document or")
		p("value.")
	case b.readOnly && b.rules:
		p("Blocked protocol: when the work cannot be completed (a missing input or")
		p("document), answer with status \"blocked\" and a one-line reason. An ambiguous")
		p("requirement is never a blocker: the decision rules settle it. Never invent a")
		p("missing document or value.")
	case b.readOnly:
		p("Blocked protocol: when the work cannot be completed (ambiguous requirements, a")
		p("missing input or document), answer with status \"blocked\" and a one-line")
		p("reason. Never invent a missing document or value.")
	case b.rules:
		p("Blocked protocol: when the work cannot be completed (a needed edit outside the")
		p("allowed paths, a missing input or document, work that contradicts a cited")
		p("contract or changes or drops a SEC-<n>), write the output with status")
		p("\"blocked\" and a one-line reason, and stop. An edit of a contract document the")
		p("work needs, a new ADR included, is no blocker: make it in this change, where it")
		p("is approved before it is merged; only contract documents another project holds")
		p("stay unchanged. An ambiguous requirement is never a blocker: the decision rules")
		p("settle it. Never invent a missing document or value.")
	default:
		p("Blocked protocol: when the work cannot be completed (ambiguous requirements, a")
		p("needed edit outside the allowed paths, a missing input or document), write the")
		p("output with status \"blocked\" and a one-line reason, and stop. Never invent a")
		p("missing document or value.")
	}
}

// DecisionRoles are the delivery roles, whose contract block carries the
// decision rules: they never ask the operator a question or leave a decision
// to them. A run whose snapshot predates the rules (#103) keeps the
// earlier block.
var DecisionRoles = []string{"implementer", "reviewer", "challenger", "verifier"}

// decisionRules is the one statement of the decision rules.
const decisionRules = `
Decision rules (never ask the operator a question or leave a decision to them):
1. The documents decide. Read the documents that bear on the question before
   you decide (the contract documents and rules files above, and the inputs),
   and cite the section you used.
2. Order: the one the project's rules files give. Without one: journeys for
   behaviour; ADRs, then the architecture, for design; the issue's scope (the
   PR description's, without an issue) for what this PR delivers.
3. Documents silent or ambiguous: take the smallest option that contradicts no
   document, record it as an assumption, and continue.
4. Outside that scope: don't do it in this PR. Record it as a follow-up.
5. A finding backed by a journey step, a ` + "`SEC-<n>`" + ` or a secret-scan hit is
   always accepted. Rules 3 and 4 never reject one.
Record them in the output's ` + "`assumptions` (`text`, and `source`" + `: the document
section as ` + "`<path>#<section>`" + `, or null when the documents are silent) and
` + "`follow_ups`" + ` (one line each), both [] when there are none. One stated
elsewhere, as in the evidence, is not recorded. A defect or a risk in this
change is a finding or a new risk, never a follow-up.
`
