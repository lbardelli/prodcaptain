package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/engine/textfmt"
	"prodcaptain/internal/schema"
)

// resolveReadOnly interpolates a read-only step's schema and answer paths,
// which must be absolute.
func resolveReadOnly(step *model.Step, ctx *model.ExecutionContext) (*model.ReadOnly, error) {
	out := &model.ReadOnly{}
	for _, f := range []struct {
		name     string
		from     string
		resolved *string
	}{{"schema", step.ReadOnly.Schema, &out.Schema}, {"answer", step.ReadOnly.Answer, &out.Answer}} {
		value, err := textfmt.InterpolateTyped(f.from, ctx.Params, ctx.CapturedVariables, ctx.BuiltinVarsForStep(step.ID))
		if err != nil {
			return nil, fmt.Errorf("read_only.%s: %w", f.name, err)
		}
		if !filepath.IsAbs(value) {
			return nil, fmt.Errorf("read_only.%s %q is not an absolute path", f.name, value)
		}
		*f.resolved = filepath.Clean(value)
	}
	return out, nil
}

// readOnlyStart is what a read-only step records before its session: the
// worktree's state, and another run that held the worktree's claim then.
type readOnlyStart struct {
	state  agentcli.WorktreeState
	editor string
}

// stagedAnswer is where a CLI that writes its answer to a file (Codex's -o)
// writes it: beside the answer, which is written only once the answer passed
// every check, so a failed step never leaves one there.
func stagedAnswer(answer string) string { return answer + ".staged" }

// removeStagedAnswer removes the staged answer of a read-only step.
func removeStagedAnswer(step *model.Step) {
	_ = os.Remove(stagedAnswer(step.ReadOnly.Answer))
}

// removeAnswers removes a read-only step's answer, staged or saved, which
// only an earlier attempt can have left.
func removeAnswers(step *model.Step) error {
	for _, path := range []string{step.ReadOnly.Answer, stagedAnswer(step.ReadOnly.Answer)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("read-only step: remove the earlier answer: %w", err)
		}
	}
	return nil
}

// prepareReadOnly readies a read-only step's launch: it removes an answer,
// staged or saved, an earlier attempt left, so only this session's can be
// taken, and records the worktree's state, which the session must leave
// unchanged.
func prepareReadOnly(ctx context.Context, step *model.Step, claimedByOther func() string) (readOnlyStart, error) {
	if err := removeAnswers(step); err != nil {
		return readOnlyStart{}, err
	}
	if err := os.MkdirAll(filepath.Dir(step.ReadOnly.Answer), 0o700); err != nil {
		return readOnlyStart{}, fmt.Errorf("read-only step: %w", err)
	}
	before, err := agentcli.CaptureWorktreeState(ctx, step.Workdir)
	if err != nil {
		return readOnlyStart{}, fmt.Errorf("read-only step: the worktree's state can't be read, so no write could be detected: %w", err)
	}
	return readOnlyStart{state: before, editor: editor(claimedByOther)}, nil
}

// editor is the run claimedByOther names, or "".
func editor(claimedByOther func() string) string {
	if claimedByOther == nil {
		return ""
	}
	return claimedByOther()
}

// validateAnswer checks answer against the schema the session was given,
// <snapshot>/schemas/<kind>.json, with the kind's rules: the CLI's own check
// of its output schema is not relied on.
func validateAnswer(schemaPath string, answer []byte) error {
	dir, file := filepath.Split(schemaPath)
	kind, ok := strings.CutSuffix(file, ".json")
	if !ok || filepath.Base(dir) != "schemas" {
		return fmt.Errorf("the schema %s is not a run's schemas/<kind>.json, so the answer can't be checked", schemaPath)
	}
	if err := schema.Validate(os.DirFS(filepath.Dir(filepath.Clean(dir))), kind, answer); err != nil {
		return fmt.Errorf("the answer does not meet schema %s: %w", kind, err)
	}
	return nil
}

// errWriteUnchecked is a read-only step whose worktree's state can't be read
// after its session: no write is ruled out, so it fails as a permission
// violation does, and nothing tolerates it (P7).
var errWriteUnchecked = errors.New("read-only step: the worktree's state can't be read, so no write could be ruled out")

// finishReadOnly fails a read-only step that wrote (P7): HEAD or the
// worktree's git status changed, or its session ran with tools able to
// write. A change while another run held the worktree's claim, at the start
// or the end, is not attributed to the session: that run edits it, and the
// session's tools and its CLI's read-only sandbox still bind it; the change
// is logged. A session that succeeded must also have answered with one JSON
// document that meets its schema, which is written to the step's answer path;
// the staged answer is read from stagedAnswer.
func finishReadOnly(ctx context.Context, step *model.Step, adapter agentcli.Adapter, start readOnlyStart, claimedByOther func() string,
	inv *AgentInvocationResult, log Logger) error {
	after, err := agentcli.CaptureWorktreeState(ctx, step.Workdir)
	if err != nil {
		return fmt.Errorf("%w: %w", errWriteUnchecked, err)
	}
	if err := start.state.CheckUnchanged(after); err != nil {
		run := start.editor
		if run == "" {
			run = editor(claimedByOther)
		}
		if run == "" {
			return err
		}
		log.Printf("read-only step %s: the worktree changed while run %s held its claim (%v); the change is that run's, not this session's\n", step.ID, run, err)
	}
	v, verifies := adapter.(agentcli.ReadOnlyVerifier)
	if inv.Outcome != OutcomeSuccess {
		// A failed turn that ran with a write-capable tool broke the rule
		// all the same (P7); one whose stream shows no tools, as at launch
		// or on a usage limit, is only a failure (#68).
		var violation *agentcli.PermissionViolationError
		if verifies {
			if err := v.VerifyReadOnly(inv.Stdout); errors.As(err, &violation) && !violation.Unseen {
				return err
			}
		}
		return nil
	}
	if verifies {
		if err := v.VerifyReadOnly(inv.Stdout); err != nil {
			return err
		}
	}
	a, ok := adapter.(agentcli.ReadOnlyAnswerer)
	if !ok {
		return errors.New("read-only step: this CLI's adapter can't give a read-only answer")
	}
	answer, err := a.ReadOnlyAnswer(inv.Stdout, stagedAnswer(step.ReadOnly.Answer))
	if err != nil {
		return fmt.Errorf("read-only step: %w", err)
	}
	if !json.Valid(answer) {
		return errors.New("read-only step: the answer is not one JSON document")
	}
	if err := validateAnswer(step.ReadOnly.Schema, answer); err != nil {
		return fmt.Errorf("read-only step: %w", err)
	}
	if err := stateio.WriteFileDurable(step.ReadOnly.Answer, answer); err != nil {
		return fmt.Errorf("read-only step: write the answer: %w", err)
	}
	return nil
}
