package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/engine/textfmt"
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

// prepareReadOnly readies a read-only step's launch: it removes an answer an
// earlier attempt left, so only this session's can be taken, and records the
// worktree's state, which the session must leave unchanged.
func prepareReadOnly(ctx context.Context, step *model.Step) (agentcli.WorktreeState, error) {
	if err := os.Remove(step.ReadOnly.Answer); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return agentcli.WorktreeState{}, fmt.Errorf("read-only step: remove the earlier answer: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(step.ReadOnly.Answer), 0o700); err != nil {
		return agentcli.WorktreeState{}, fmt.Errorf("read-only step: %w", err)
	}
	before, err := agentcli.CaptureWorktreeState(ctx, step.Workdir)
	if err != nil {
		return agentcli.WorktreeState{}, fmt.Errorf("read-only step: the worktree's state can't be read, so no write could be detected: %w", err)
	}
	return before, nil
}

// finishReadOnly fails a read-only step that wrote (P7): HEAD or the
// worktree's git status changed, or its session ran with tools able to
// write. A session that succeeded must also have answered with one JSON
// document, which is written to the step's answer path.
func finishReadOnly(ctx context.Context, step *model.Step, adapter agentcli.Adapter, before agentcli.WorktreeState, inv *AgentInvocationResult) error {
	after, err := agentcli.CaptureWorktreeState(ctx, step.Workdir)
	if err != nil {
		return fmt.Errorf("read-only step: the worktree's state can't be read, so no write could be ruled out: %w", err)
	}
	if err := before.CheckUnchanged(after); err != nil {
		return err
	}
	if inv.Outcome != OutcomeSuccess {
		return nil
	}
	if v, ok := adapter.(agentcli.ReadOnlyVerifier); ok {
		if err := v.VerifyReadOnly(inv.Stdout); err != nil {
			return err
		}
	}
	a, ok := adapter.(agentcli.ReadOnlyAnswerer)
	if !ok {
		return errors.New("read-only step: this CLI's adapter can't give a read-only answer")
	}
	answer, err := a.ReadOnlyAnswer(inv.Stdout, step.ReadOnly.Answer)
	if err != nil {
		return fmt.Errorf("read-only step: %w", err)
	}
	if !json.Valid(answer) {
		return errors.New("read-only step: the answer is not one JSON document")
	}
	if err := stateio.WriteFileDurable(step.ReadOnly.Answer, answer); err != nil {
		return fmt.Errorf("read-only step: write the answer: %w", err)
	}
	return nil
}
