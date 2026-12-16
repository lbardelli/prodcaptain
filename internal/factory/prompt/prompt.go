// Package prompt holds prompt.compose, which writes an agent's prompt: the
// pinned skill, then the FACTORY CONTRACT block that binds it to the run
// (OldFactory compose-prompt.sh:89-170), naming prodcaptain's commands.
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
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/selection"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// ComposeName is the built-in that writes an agent's prompt.
const ComposeName = "prompt.compose"

// File is the composed prompt's name in the run folder.
const File = "prompt.md"

// ClassEdit is the permission class of a role that edits files. The
// read-only class comes with Stage 2.
const ClassEdit = "edit"

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry. It is safe to
// call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(ComposeName, compose)
	})
}

var skillRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// compose is prompt.compose. Its inputs:
//
//   - skill: the skill's name; its SKILL.md is read from the run's snapshot;
//   - role (implementer by default) and class (edit, the only one so far);
//   - inputs (optional): files in the worktree the agent works from, separated
//     by commas, listed with their sha256;
//   - args (optional): the skill's arguments.
//
// It writes <run>/prompt.md and captures it as prompt, with file (its path)
// and handoff (where the agent writes its handoff, in the worktree). It also
// makes that folder, and has git ignore .prodcaptain/ through the repository's
// info/exclude, so the agent's run files never show as changes.
func compose(ctx context.Context, in steps.Input) (steps.Result, error) {
	skill, role, class := in.With["skill"], in.With["role"], in.With["class"]
	if role == "" {
		role = "implementer"
	}
	if class == "" {
		class = ClassEdit
	}
	switch {
	case !skillRe.MatchString(skill):
		return steps.Result{}, fmt.Errorf("with.skill %q must be a skill's name", skill)
	case class != ClassEdit:
		return steps.Result{Outcome: steps.Failed("the "+class+" class is not available yet: this build runs edit roles only",
			"run the skill with an edit role (implementer or designer)")}, nil
	case !slices.Contains(selection.EditRoles, role):
		return steps.Result{}, fmt.Errorf("with.role %q is not an edit role (%s)", role, strings.Join(selection.EditRoles, ", "))
	case in.RunDir == "":
		return steps.Result{}, errors.New("prompt.compose needs a run folder")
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
	skillText, err := os.ReadFile(filepath.Join(in.RunDir, stateio.SnapshotDir, "skills", skill, "SKILL.md")) // #nosec G304 -- the run's snapshot
	if errors.Is(err, fs.ErrNotExist) {
		return steps.Result{Outcome: steps.Failed("the run's snapshot has no skill "+skill, "name a skill this build ships, and start a new run")}, nil
	}
	if err != nil {
		return steps.Result{}, err
	}
	inputs, missing, err := manifest(in.ProjectRoot, in.With["inputs"])
	if err != nil {
		return steps.Result{}, err
	}
	if len(missing) > 0 {
		return steps.Result{Outcome: steps.Failed("missing inputs: "+strings.Join(missing, ", "), "write each input into the worktree, then `prodcaptain resume "+run.ID+"`")}, nil
	}
	handoffRel := handoff.Rel(run.ID)
	if err := prepareWorkDir(ctx, in.ProjectRoot, filepath.Dir(handoffRel)); err != nil {
		return steps.Result{}, err
	}

	b := block{
		runID: run.ID, role: role, class: class, provider: pin.Provider, skill: skill,
		skillSHA: sha(skillText), args: in.With["args"], inputs: inputs, handoff: handoffRel,
	}
	if b.profileJSON, b.docs, b.checks, err = profileParts(prof, in.ProjectRoot); err != nil {
		return steps.Result{}, err
	}
	text := strings.TrimRight(string(skillText), "\n") + "\n\n---\n\n" + b.String()

	path := filepath.Join(in.RunDir, File)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return steps.Result{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return steps.Result{}, err
	}
	return steps.Result{
		Outcome:  steps.OK(),
		Output:   map[string]any{"file": path, "handoff": handoffRel, "skill": skill, "skill_sha256": b.skillSHA, "role": role, "class": class, "provider": pin.Provider},
		Captures: map[string]string{"prompt": text, "file": path, "handoff": handoffRel},
	}, nil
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
type contractDoc struct {
	role, ref string
	present   bool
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

// prepareWorkDir makes the agent's run folder in the worktree, and has git
// ignore .prodcaptain/ through info/exclude, as OldFactory did for .factory/.
func prepareWorkDir(ctx context.Context, worktree, rel string) error {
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
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		data = append(data, '\n')
	}
	data = append(data, line+"\n"...)
	tmp := exclude + ".prodcaptain-tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil { // #nosec G306 -- git's own file mode
		return err
	}
	return os.Rename(tmp, exclude)
}

// block is the FACTORY CONTRACT block.
type block struct {
	runID       string
	role        string
	class       string
	provider    string
	skill       string
	skillSHA    string
	args        string
	profileJSON string
	docs        []contractDoc
	checks      []string
	inputs      []input
	handoff     string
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
		if d.present {
			state = "present"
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
	p("")
	p("Output: write `%s` as one JSON document per schema `handoff`.", b.handoff)
	p("")
	p("Tool and output rules:")
	p("- Use the available file-reading tools first. If your adapter exposes a shell")
	p("  tool instead, use it only for read-only inspection of the named inputs and")
	p("  files in the current worktree relevant to the task.")
	switch {
	case len(b.checks) == 0:
		p("- Do not use the shell to write files, execute project code, or access the")
		p("  network. The profile registers no checks.")
	case b.provider == selection.Codex:
		// The check sandbox can't nest inside Codex's (OldFactory #240, #243).
		p("- Do not use the shell to write files, execute project code, or access the")
		p("  network. Run no checks: `prodcaptain check` can't run inside this sandbox.")
		p("  ProdCaptain runs every registered check after this step, and only those")
		p("  results count. The registered check IDs: %s.", strings.Join(b.checks, " "))
	default:
		p("- Do not use the shell to write files, execute project code, or access the")
		p("  network, except for the registered checks: run each with exactly")
		p("  `prodcaptain check <id>` from the worktree, one ID per command, with a shell")
		p("  timeout no shorter than the check's timeout_s, or your shell's longest when")
		p("  that is shorter. If your shell stops a check before it ends, the check has no")
		p("  result: do not run it again, report that in your output and go on.")
		p("  The registered check IDs: %s. ProdCaptain runs the profile's", strings.Join(b.checks, " "))
		p("  command in its sandbox (no network, no git metadata, no credentials) and")
		p("  refuses any other ID. Its result is your feedback only: ProdCaptain runs every")
		p("  check again after this step, and only those results count for delivery.")
	}
	p("- No `git add`, commit, push, branch change or any `gh` write. ProdCaptain runs those afterwards.")
	p("- Do not truncate findings, criteria or paths.")
	p("- Use editing tools for changes, only inside allowed_paths and outside deny_paths.")
	p("")
	p("Blocked protocol: when the work cannot be completed (ambiguous requirements, a")
	p("needed edit outside the allowed paths, a missing input or document), write the")
	p("output with status \"blocked\" and a one-line reason, and stop. Never invent a")
	p("missing document or value.")
	return s.String()
}
