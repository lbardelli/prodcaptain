package exec

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/ask"
	"prodcaptain/internal/engine/model"
)

// boxTurn is one turn of an interactive step that asks in the box
// (ADR-019): the driver runs it headless, and each time its agent asks, or
// proposes to finish, the run parks at a question the operator answers in
// the box. The step's record (ask.Record) holds its session, so the next
// turn continues it with the operator's reply.
type boxTurn struct {
	runDir string
	path   string
	rec    ask.Record
	// resume is set when the turn continues the record's session.
	resume bool
}

// beginBox starts a turn of the interactive step in the box. A step whose
// pause still waits for a reply parks the run there again, with no agent:
// handled is then true, with the step's outcome. Otherwise it returns the
// turn. A step the operator accepted never gets here (acceptedStep).
func beginBox(ctx *model.ExecutionContext, step *model.Step, prefix string, startTime time.Time, log Logger) (turn *boxTurn, outcome StepOutcome, handled bool) {
	if ctx.SessionDir == "" {
		emitAgentFailure(ctx, prefix, startTime, string(model.ModeInteractive), step, "an interactive step asks in the box only in a run", log)
		return nil, OutcomeFailed, true
	}
	path := stepPathString(ctx, step)
	rec, err := ask.Load(ctx.SessionDir, path)
	if err != nil {
		emitAgentFailure(ctx, prefix, startTime, string(model.ModeInteractive), step, err.Error(), log)
		return nil, OutcomeFailed, true
	}
	// A step that runs again, in a later loop iteration, a rerun, or after a
	// resume moved the run back (ask.CloseAll), starts over.
	if rec.Done {
		rec = ask.Record{Step: path, Answered: []ask.Answered{}}
	}
	// An accept was taken up before the step got here (acceptedStep).
	if p := rec.Pause; p != nil && p.Reply == nil {
		return nil, parkBox(ctx, step, prefix, startTime, &rec, log), true
	}
	return &boxTurn{runDir: ctx.SessionDir, path: path, rec: rec}, "", false
}

// acceptedStep completes, with no agent, an interactive step whose proposal
// to finish the operator accepted in the box, and that no driver completed
// yet: handled is then true, with the step's outcome. It comes before the
// box, a terminal park and an attach alike, since only an accept ends the
// step, whichever way the step is taken up next (ADR-019).
func acceptedStep(ctx *model.ExecutionContext, step *model.Step, prefix string, startTime time.Time, log Logger) (StepOutcome, bool) {
	if ctx.SessionDir == "" {
		return "", false
	}
	rec, err := ask.Load(ctx.SessionDir, stepPathString(ctx, step))
	if err != nil {
		emitAgentFailure(ctx, prefix, startTime, string(model.ModeInteractive), step, err.Error(), log)
		return OutcomeFailed, true
	}
	if p := rec.Pause; rec.Done || p == nil || p.Reply == nil || p.Reply.Action != ask.ActionAccept {
		return "", false
	}
	rec.Done = true
	if err := ask.Save(ctx.SessionDir, &rec); err != nil {
		emitAgentFailure(ctx, prefix, startTime, string(model.ModeInteractive), step, err.Error(), log)
		return OutcomeFailed, true
	}
	emitStepStart(ctx, prefix, startTime, map[string]any{"mode": string(model.ModeInteractive), "questions": ask.ViaBox})
	log.Printf("  agent step %s: the operator accepted it\n", step.ID)
	emitStepEnd(ctx, prefix, startTime, string(OutcomeSuccess), map[string]any{"accepted": true}, step)
	ctx.LastSessionStepID = step.ID
	if profile := stepProfileName(step, ctx); profile != "" {
		ctx.SessionProfiles[step.ID] = profile
	}
	return OutcomeSuccess, true
}

// goesOn reports whether the turn goes on with the step after the operator
// replied to its question or proposal: the handoff an earlier turn wrote is
// then the step's own, and its launch keeps it. A first turn, or one after a
// turn that failed, starts the step over. A nil turn is not in the box.
func (t *boxTurn) goesOn() bool {
	return t != nil && t.rec.Pause != nil && t.rec.Pause.Reply != nil
}

// session is the session the turn runs in: the record's, when the operator
// replied to its pause and the turn runs on the same CLI and account, unless
// fresh; else a new one, which is told the answers so far. A Claude session
// is named before it starts; a Codex one is found after.
func (t *boxTurn) session(cliName string, account int, fresh bool) (sessionID string, resume bool) {
	// The reply's answers and changed answers join the answers so far first:
	// a new session is told them (ask.Carried), so none is asked again.
	t.rec.Settle()
	r := &t.rec
	if !fresh && r.Session != "" && r.CLI == cliName && r.Account == account && r.Pause != nil && r.Pause.Reply != nil {
		t.resume = true
		return r.Session, true
	}
	t.resume = false
	r.CLI, r.Account, r.Session = cliName, account, ""
	if cliName == "claude" {
		r.Session = uuid.New().String()
	}
	return r.Session, false
}

// prompt is what the turn sends its agent. A new session gets the step's
// prompt with the box's preamble and the answers so far, and a change the
// operator asked for. A continued one gets the operator's reply, except a
// Claude answer, which its question tool's hook gives (ask.Pre).
func (t *boxTurn) prompt(base, cliName string) string {
	p := t.rec.Pause
	if t.resume {
		if cliName == "claude" && p.Reply.Action == ask.ActionAnswer {
			return ""
		}
		return ask.AnswersText(p)
	}
	prompt := ask.Preamble(cliName) + base + ask.Carried(&t.rec)
	if p != nil && p.Reply != nil && p.Reply.Action == ask.ActionChange {
		prompt += "\n\n" + ask.AnswersText(p)
	} else if t.rec.Change != "" {
		prompt += "\n\n" + ask.ChangeText(t.rec.Change)
	}
	return prompt
}

// start records the reply's answers in the answers so far (session settled
// them), and the session the turn runs in, before the agent starts. A new
// session leaves the pause behind: the answers so far carry it.
func (t *boxTurn) start() error {
	if !t.resume && t.rec.Pause != nil && t.rec.Pause.Reply != nil && t.rec.Pause.Reply.Action == ask.ActionAnswer {
		t.rec.Pause = nil
	}
	return ask.Save(t.runDir, &t.rec)
}

// questions is the hooks of the step's question tool, for Claude: the
// PreToolUse hook that answers or defers it, and the permission host that
// makes `claude -p` offer it.
func (t *boxTurn) questions(cliName string) (*agentcli.Questions, error) {
	if cliName != "claude" {
		return nil, nil
	}
	exe, err := ProdCaptainExecutable()
	if err != nil {
		return nil, fmt.Errorf("resolve the question hook's executable: %w", err)
	}
	return &agentcli.Questions{
		Pre:            []string{exe, "internal", "ask-hook", "pre", t.runDir, t.path},
		PermissionHost: []string{exe, "internal", "permission-host"},
	}, nil
}

// end records how the turn ended: the questions the agent asked, or its
// proposal to finish, as the step's next pause, and the session it ran in.
// It returns the pause to park the run at. A turn that failed or was stopped
// keeps no session: the step goes on in a new one, which is told the answers
// so far (J5.3).
func (t *boxTurn) end(cliName, sessionID string, inv *AgentInvocationResult, runErr error) (bool, error) {
	r := &t.rec
	if runErr != nil || inv.Outcome != OutcomeSuccess {
		t.drop()
		return false, ask.Save(t.runDir, r)
	}
	if inv.DiscoveredSessionID != "" {
		r.Session = inv.DiscoveredSessionID
	} else if sessionID != "" {
		r.Session = sessionID
	}
	var asked []ask.Question
	var toolUseID string
	switch cliName {
	case "claude":
		res, _ := agentcli.ParseClaudeResult(inv.Stdout)
		if res.SessionID != "" {
			r.Session = res.SessionID
		}
		if res.StopReason == "tool_deferred" && res.Deferred != nil {
			if res.Deferred.Name != agentcli.AskTool {
				t.drop()
				return false, errors.Join(fmt.Errorf("the agent's call to %s was deferred: only %s asks the operator", res.Deferred.Name, agentcli.AskTool), ask.Save(t.runDir, r))
			}
			questions, err := ask.DecodeQuestions(res.Deferred.Input)
			if err != nil {
				t.drop()
				return false, errors.Join(fmt.Errorf("the agent's questions: %w", err), ask.Save(t.runDir, r))
			}
			asked, toolUseID = questions, res.Deferred.ID
		}
	default:
		questions, ok, err := ask.ParseBlock(inv.Response)
		if err != nil {
			t.drop()
			return false, errors.Join(err, ask.Save(t.runDir, r))
		}
		if ok {
			asked = questions
		}
	}
	if r.Session == "" {
		// A session that can't be found can't be continued: the step goes
		// on in a new one with the answers so far, and the change asked
		// for, if any.
		t.drop()
		return false, errors.Join(errors.New("the agent's session could not be found, so its turn can't be continued"), ask.Save(t.runDir, r))
	}
	if asked != nil {
		if err := r.Ask(asked, toolUseID); err != nil {
			t.drop()
			return false, errors.Join(err, ask.Save(t.runDir, r))
		}
	} else {
		r.Propose(inv.Response)
	}
	// The turn got any change asked for, and ended well with it.
	r.Change = ""
	return true, ask.Save(t.runDir, r)
}

// drop leaves the turn's session and pause behind, after a turn that failed
// or was stopped: the step goes on in a new session with the answers so
// far, and a change the pause's reply asked for is kept for it (Leave).
func (t *boxTurn) drop() { t.rec.Leave() }

// parkBox parks the run at the step's pause, which the box shows: its
// questions, or its proposal to finish. The step ends aborted, so it stays
// incomplete, and the reply's resume runs it again.
func parkBox(ctx *model.ExecutionContext, step *model.Step, prefix string, startTime time.Time, rec *ask.Record, log Logger) StepOutcome {
	park := BoxPark(filepath.Base(ctx.SessionDir), rec)
	ctx.Halt.SetPark(park)
	emitStepStart(ctx, prefix, startTime, map[string]any{"mode": string(model.ModeInteractive), "questions": ask.ViaBox})
	log.Printf("  agent step %s parked the run (%s): %s\n", step.ID, park.Kind, park.Reason)
	emitStepEnd(ctx, prefix, startTime, string(OutcomeAborted), map[string]any{"park": string(park.Kind)}, step)
	return OutcomeAborted
}

// BoxPark is the form park of a step waiting in the box at its record's
// pause, in the run runID.
func BoxPark(runID string, rec *ask.Record) model.Park {
	p := rec.Pause
	reason := "step " + rec.Step + " proposes to finish: accept it, or ask for a change"
	if !p.Finish() {
		reason = "step " + rec.Step + " asks: " + p.Questions[0].Question
		if n := len(p.Questions); n > 1 {
			reason += fmt.Sprintf(" (and %d more)", n-1)
		}
	}
	return model.Park{
		Kind: model.ParkForm, Step: rec.Step, Reason: firstLine(reason),
		Next: "answer it in the extension's box or with `prodcaptain answer " + runID + " -- <reply>`, or run `prodcaptain resume " + runID + " --attach` to go on in a terminal",
		Data: ask.ViewOf(rec),
	}
}

// terminalQuestions prepares an interactive step that runs in a terminal
// (ADR-009, ADR-019): its prompt is told the answers given so far in the
// step, and the questions the box was asking, and for Claude its question
// tool's PostToolUse hook records the answers the operator gives in the
// terminal. The terminal takes the step over: the box's session and pause
// are left behind. Outside a run it does nothing.
func terminalQuestions(ctx *model.ExecutionContext, step *model.Step, cliName string) (string, *agentcli.Questions, error) {
	if ctx.SessionDir == "" {
		return "", nil, nil
	}
	path := stepPathString(ctx, step)
	rec, err := ask.Load(ctx.SessionDir, path)
	if err != nil {
		return "", nil, err
	}
	reset := rec.Done
	if reset {
		rec = ask.Record{Step: path, Answered: []ask.Answered{}}
	}
	// A reply the box recorded and no session has taken goes with the
	// terminal's session: its answers and changed answers join the answers
	// so far, and a change it asks for is passed on.
	rec.Settle()
	carried := ask.Carried(&rec)
	if p := rec.Pause; p != nil && p.Reply != nil && p.Reply.Action == ask.ActionChange {
		carried += "\n\n" + ask.AnswersText(p)
	} else if rec.Change != "" {
		carried += "\n\n" + ask.ChangeText(rec.Change)
	}
	if p := rec.Pause; p != nil && p.Reply == nil && !p.Finish() {
		var b strings.Builder
		b.WriteString("\n\nThe operator had not yet answered these questions of the step; ask them here:\n")
		for _, q := range p.Questions {
			b.WriteString("- " + q.Question + "\n")
		}
		carried += b.String()
	}
	// The terminal's session takes the step over; a change it is told stays
	// recorded until the step completes, should that session not complete it.
	if reset || rec.Session != "" || rec.Pause != nil {
		rec.Leave()
		if err := ask.Save(ctx.SessionDir, &rec); err != nil {
			return "", nil, err
		}
	}
	if cliName != "claude" {
		return carried, nil, nil
	}
	exe, err := ProdCaptainExecutable()
	if err != nil {
		return "", nil, fmt.Errorf("resolve the question hook's executable: %w", err)
	}
	return carried, &agentcli.Questions{Post: []string{exe, "internal", "ask-hook", "post", ctx.SessionDir, path}}, nil
}

// finishTerminalQuestions marks the record of an interactive step that
// completed in a terminal done, so the step starts over if it runs again.
func finishTerminalQuestions(ctx *model.ExecutionContext, step *model.Step) error {
	if ctx.SessionDir == "" {
		return nil
	}
	path := stepPathString(ctx, step)
	rec, err := ask.Load(ctx.SessionDir, path)
	if err != nil || rec.Done || (len(rec.Answered) == 0 && rec.Pause == nil && rec.Session == "" && rec.Change == "") {
		return err
	}
	rec.Done = true
	return ask.Save(ctx.SessionDir, &rec)
}

// activityWriter records what the turn's agent is doing, from its headless
// stream's events, each time it changes (ask.SetActivity).
type activityWriter struct {
	runDir, step string
	summarize    agentcli.HeadlessActivitySummarizer
	buf          []byte
	last         string
}

func (w *activityWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := w.buf[:i]
		w.buf = w.buf[i+1:]
		summary, ok := w.summarize.SummarizeActivity(line)
		if !ok {
			continue
		}
		if doing, ok := agentcli.DescribeActivity(summary); ok && doing != w.last {
			w.last = doing
			_ = ask.SetActivity(w.runDir, w.step, doing) // what it shows is a hint: a failed write changes nothing else
		}
	}
	// A line longer than any event keeps only its start.
	if len(w.buf) > 1<<20 {
		w.buf = w.buf[:0]
	}
	return len(p), nil
}

// watchActivity adds the activity record to the invocation's stdout, for an
// adapter that summarizes its events, and returns what clears it.
func (t *boxTurn) watchActivity(inv *AgentInvocation, adapter agentcli.Adapter) func() {
	summarize, ok := adapter.(agentcli.HeadlessActivitySummarizer)
	if !ok {
		return func() {}
	}
	base := inv.StdoutWrapper
	if base == nil {
		if wrapper, ok := adapter.(agentcli.StdoutWrapper); ok {
			base = wrapper.WrapStdout
		}
	}
	activity := &activityWriter{runDir: t.runDir, step: t.path, summarize: summarize}
	inv.StdoutWrapper = func(w io.Writer) io.Writer {
		if base != nil {
			w = base(w)
		}
		return io.MultiWriter(w, activity)
	}
	_ = ask.SetActivity(t.runDir, t.path, "Starting")
	return func() { _ = ask.SetActivity(t.runDir, t.path, "") }
}
