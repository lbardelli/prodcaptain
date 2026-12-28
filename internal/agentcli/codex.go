package agentcli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"prodcaptain/internal/engine/model"
)

// CodexAdapter constructs invocation args for the Codex CLI.
type CodexAdapter struct{}

// BuildArgs constructs Codex CLI args.
//
// Patterns:
//   - Fresh interactive:  codex --no-alt-screen <prompt>
//   - Fresh headless:     codex --sandbox workspace-write exec --skip-git-repo-check --json <prompt>
//   - Resume interactive: codex resume --no-alt-screen <uuid> <prompt>
//   - Resume headless:    codex --sandbox workspace-write exec --skip-git-repo-check resume --json <uuid> <prompt>
//   - Model override:     appends -m <m>
//   - Effort override:    appends -c model_reasoning_effort="<effort>"
//
// -m is passed on resume as well as fresh sessions. Codex warns and resumes
// with its current default model when the flag is omitted, even if the thread
// was recorded with a different model. Passing the resolved model preserves
// the model selected by the workflow/profile across session resume.
func (a *CodexAdapter) BuildArgs(input *BuildArgsInput) []string {
	args, _ := a.BuildArgsWithError(input)
	return args
}

// BuildArgsWithError constructs Codex args. Codex currently has no fallible
// argv construction, but implementing ArgsBuilderWithError keeps this adapter
// on the shared pre-spawn error path.
func (a *CodexAdapter) BuildArgsWithError(input *BuildArgsInput) ([]string, error) {
	if input.ReadOnly != nil {
		return codexReadOnlyArgs(input)
	}
	if input.OutputSchema != "" {
		return nil, errors.New("codex: an output schema is supported for read-only roles only")
	}
	args := append([]string{"codex"}, CodexNoUpdateArgs...)
	context := input.InvocationContext()

	sessionID := normalizeCodexSessionID(input.SessionID)
	resuming := sessionID != ""

	if context.IsAutonomous() {
		yolo := model.EffectiveAutonomousPermissionMode(input.PermissionMode) == model.PermissionModeYOLO
		switch {
		case yolo:
			args = append(args, "--sandbox", "danger-full-access")
		case input.CheckSocket != "" || len(input.CredentialDeny) > 0:
			// The run's check service: the workspace's writes, and of the
			// network only that socket, or nothing with no service, and no
			// reads of the credential paths (architecture, Agents, roles
			// and accounts). No --sandbox flag, with which Codex ignores
			// permission profiles.
			args = append(args, CodexEditArgs(input.CheckSocket, input.CredentialDeny)...)
		default:
			args = append(args, "--sandbox", "workspace-write")
		}
	}

	if context.IsHeadless() {
		args = append(args, "exec", "--skip-git-repo-check")
		if resuming {
			args = append(args, "resume", "--json")
		} else {
			args = append(args, "--json")
		}
	} else {
		if resuming {
			args = append(args, "resume", "--no-alt-screen")
		} else {
			args = append(args, "--no-alt-screen")
		}
	}

	if input.Model != "" {
		args = append(args, "-m", input.Model)
	}
	if input.Effort != "" {
		args = append(args, "-c", `model_reasoning_effort="`+input.Effort+`"`)
	}
	if completionCommandEnabled(input) {
		notify, _ := json.Marshal([]string{input.CompletionCommand.Executable, "internal", "turn-committed"})
		args = append(args, "-c", "notify="+string(notify))
	}

	args = append(args, "--")
	if resuming {
		args = append(args, sessionID)
	}
	args = append(args, input.Prompt)
	return args, nil
}

// CodexEditProfile is the name of the Codex permission profile an edit step
// runs under. ProdCaptain passes it with -c and
// never writes it to a Codex config file.
const CodexEditProfile = "prodcaptain-edit"

// CodexEditArgs are the arguments that give a Codex session the workspace's
// writes, no reads of the paths deny, and, of the network, the Unix socket
// socket alone: the permission profile allows it, and the experimental
// network_proxy refuses every other socket, the internet and the Mac's own
// ports, which the same profile without it opens (research note, Codex and
// the socket). socket is the resolved path, as /private/tmp/…, not /tmp/…;
// with "", the session has no network at all.
//
// deny holds ~/.gitconfig, and git stops when it can't read its global
// settings, so the agent's commands are told to have none.
func CodexEditArgs(socket string, deny []string) []string {
	var p strings.Builder
	p.WriteString(`={extends=":workspace"`)
	if len(deny) > 0 {
		p.WriteString(",filesystem={")
		for i, path := range deny {
			if i > 0 {
				p.WriteString(",")
			}
			p.WriteString(tomlString(path) + `="deny"`)
		}
		p.WriteString("}")
	}
	var args []string
	if socket == "" {
		p.WriteString(",network={enabled=false}}")
	} else {
		args = append(args, "--enable", "network_proxy")
		p.WriteString(`,network={enabled=true,mode="limited",unix_sockets={` + tomlString(socket) + `="allow"},domains={}}}`)
	}
	args = append(args,
		"-c", "permissions."+CodexEditProfile+p.String(),
		"-c", "default_permissions="+tomlString(CodexEditProfile),
		"-c", `approval_policy="never"`)
	if len(deny) > 0 {
		args = append(args, "-c", `shell_environment_policy.set.GIT_CONFIG_GLOBAL="/dev/null"`)
	}
	return args
}

// codexReadOnlyArgs builds a read-only role's arguments (architecture,
// Agents, roles and accounts): an ephemeral exec turn in the worktree under
// ProdCaptain's permission profile, which reads everywhere except the
// credential paths and writes nowhere, with no web search and no approvals.
// It passes no --sandbox flag: with one, Codex ignores permission profiles.
// A resumed step starts over, since the ephemeral session was not saved.
func codexReadOnlyArgs(input *BuildArgsInput) ([]string, error) {
	if err := validateReadOnly(input); err != nil {
		return nil, fmt.Errorf("codex: %w", err)
	}
	switch {
	case input.ReadOnly.Output == "":
		return nil, errors.New("codex: read-only role: no output file")
	case !filepath.IsAbs(input.Workdir):
		return nil, fmt.Errorf("codex: read-only role: the worktree %q is not an absolute path", input.Workdir)
	}
	if _, err := readSchema(input.OutputSchema); err != nil {
		return nil, fmt.Errorf("codex: %w", err)
	}
	args := append([]string{"codex"}, CodexNoUpdateArgs...)
	args = append(args, "exec", "--json", "--ephemeral",
		"--output-schema", input.OutputSchema, "-o", input.ReadOnly.Output, "-C", input.Workdir,
		"-c", "default_permissions="+tomlString(CodexReadOnlyProfile),
		"-c", "permissions."+CodexReadOnlyProfile+"="+codexReadOnlyProfile(input.ReadOnly.Deny),
		"-c", `web_search="disabled"`, "-c", `approval_policy="never"`)
	if input.Model != "" {
		args = append(args, "-m", input.Model)
	}
	if input.Effort != "" {
		args = append(args, "-c", `model_reasoning_effort="`+input.Effort+`"`)
	}
	return append(args, "--", input.Prompt), nil
}

// SupportsSystemPrompt returns false — Codex CLI has no native system prompt flag.
func (a *CodexAdapter) SupportsSystemPrompt() bool {
	return false
}

func (a *CodexAdapter) ProbeModel(modelName, effort string) (ProbeStrength, error) {
	return BinaryOnly, nil
}

// FilterOutput extracts the final assistant text from Codex JSONL output.
func (a *CodexAdapter) FilterOutput(stdout string) string {
	return extractCodexAgentMessages(stdout)
}

// WrapStdout parses Codex JSONL and forwards only assistant text to the TUI.
func (a *CodexAdapter) WrapStdout(downstream io.Writer) io.Writer {
	return newCodexStreamFilter(downstream)
}

// WrapStderr suppresses Codex's persistent-exec rollout bookkeeping warning
// from live display. The post-run result filter still decides whether the
// process failed based on exit status, stdout, and raw stderr.
func (a *CodexAdapter) WrapStderr(downstream io.Writer) io.Writer {
	return &codexStderrFilter{downstream: downstream}
}

// FilterHeadlessResult suppresses known non-fatal Codex diagnostics emitted
// after a completed turn. Other non-zero exits and stderr are preserved.
func (a *CodexAdapter) FilterHeadlessResult(exitCode int, stdout, stderr string) (filteredExitCode int, filteredStderr string) {
	turnCompleted := codexTurnCompleted(stdout)
	filteredStderr = filterCodexStderr(stderr, exitCode == 0 || turnCompleted)
	if exitCode != 0 && turnCompleted && strings.TrimSpace(filteredStderr) == "" {
		return 0, ""
	}
	return exitCode, filteredStderr
}

// DiscoverSessionID returns the session ID after a Codex process exits.
// For headless mode, it parses the thread_id from the thread.started JSONL event.
// For interactive mode, it scans the sessions/ folder of the child's CODEX_HOME
// for the most recent session file.
func (a *CodexAdapter) DiscoverSessionID(opts *DiscoverOptions) string {
	if opts.Headless {
		if id := discoverCodexHeadlessSession(opts.ProcessOutput); id != "" {
			return id
		}
		return normalizeCodexSessionID(opts.PresetID)
	}
	if opts.PresetID != "" {
		return normalizeCodexSessionID(opts.PresetID)
	}
	return discoverCodexInteractiveSession(opts.SpawnTime, opts.ExcludeSessionIDs, opts.Env)
}

// discoverCodexHeadlessSession parses the thread_id from the first JSONL event
// with type "thread.started".
func discoverCodexHeadlessSession(output string) string {
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		var event struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			continue
		}
		if event.Type == "thread.started" && event.ThreadID != "" {
			return event.ThreadID
		}
	}
	return ""
}

type codexStreamFilter struct {
	lineBufferedWriter
	wrote    bool
	lastText string
}

func newCodexStreamFilter(d io.Writer) *codexStreamFilter {
	f := &codexStreamFilter{}
	f.downstream = d
	f.onLine = f.processLine
	return f
}

func (f *codexStreamFilter) processLine(line []byte) error {
	text := codexDisplayText(line)
	if text == "" || text == f.lastText {
		return nil
	}
	if f.wrote {
		if err := f.writeDownstream([]byte("\n")); err != nil {
			return err
		}
	}
	if err := f.writeDownstream([]byte(text)); err != nil {
		return err
	}
	f.wrote = true
	f.lastText = text
	return nil
}

type codexStderrFilter struct {
	downstream io.Writer
	buf        []byte
	err        error
	state      codexIgnoredStderrState
}

func (f *codexStderrFilter) Write(p []byte) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	n := len(p)
	f.buf = append(f.buf, p...)
	for {
		idx := bytes.IndexByte(f.buf, '\n')
		if idx < 0 {
			break
		}
		line := f.buf[:idx]
		f.buf = f.buf[idx+1:]
		if err := f.processLine(line, true); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (f *codexStderrFilter) Close() error {
	if f.err != nil {
		return f.err
	}
	if len(f.buf) > 0 {
		if err := f.processLine(f.buf, false); err != nil {
			return err
		}
		f.buf = nil
	}
	return nil
}

func (f *codexStderrFilter) processLine(line []byte, addNewline bool) error {
	if isCodexIgnoredStderrLine(string(line), &f.state) {
		return nil
	}
	out := line
	if addNewline {
		out = append(append([]byte(nil), line...), '\n')
	}
	return f.writeDownstream(out)
}

func (f *codexStderrFilter) writeDownstream(p []byte) error {
	n, err := f.downstream.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		f.err = err
	}
	return err
}

func extractCodexAgentMessages(output string) string {
	scanner := newStreamScanner(strings.NewReader(output))
	var messages []string
	for scanner.Scan() {
		if text := codexDisplayText(scanner.Bytes()); text != "" {
			if len(messages) > 0 && messages[len(messages)-1] == text {
				continue
			}
			messages = append(messages, text)
		}
	}
	return strings.Join(messages, "\n")
}

func codexDisplayText(line []byte) string {
	var event struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Item    *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &event); err != nil {
		return ""
	}
	if event.Type == "item.completed" && event.Item != nil && event.Item.Type == "agent_message" {
		return event.Item.Text
	}
	if event.Type == "error" {
		return event.Message
	}
	if event.Type == "turn.failed" && event.Error != nil {
		return event.Error.Message
	}
	return ""
}

func codexTurnCompleted(output string) bool {
	scanner := newStreamScanner(strings.NewReader(output))
	for scanner.Scan() {
		var event struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			continue
		}
		if event.Type == "turn.completed" {
			return true
		}
	}
	return false
}

// ExtractUsage returns the last completed turn's session-cumulative usage
// snapshot. The metrics collector attributes the difference to each step.
func (a *CodexAdapter) ExtractUsage(rawStdout string) (UsageExtraction, error) {
	var (
		lastUsage json.RawMessage
		modelName string
	)
	scanner := newStreamScanner(strings.NewReader(rawStdout))
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		var event struct {
			Type  string          `json:"type"`
			Model string          `json:"model"`
			Usage json.RawMessage `json:"usage"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return UsageExtraction{}, fmt.Errorf("codex: parse JSONL: %w", err)
		}
		if event.Model != "" {
			modelName = event.Model
		}
		if event.Type == "turn.completed" {
			lastUsage = event.Usage
		}
	}
	if err := scanner.Err(); err != nil {
		return UsageExtraction{}, fmt.Errorf("codex: scan JSONL: %w", err)
	}
	if len(lastUsage) == 0 || string(lastUsage) == "null" {
		return UsageExtraction{Usage: unavailableUsage("codex", "codex:turn.completed", model.UnavailableNoUsageEvent)}, nil
	}

	tokens, complete, err := tokenCountsFromObject(lastUsage, map[string]string{
		"input_tokens":            model.TokenInput,
		"cached_input_tokens":     model.TokenCachedInput,
		"output_tokens":           model.TokenOutput,
		"reasoning_output_tokens": model.TokenReasoning,
	})
	if err != nil {
		return UsageExtraction{}, fmt.Errorf("codex: parse turn.completed usage: %w", err)
	}
	usage := model.UsageRecord{
		Status: model.UsageCollected, CLI: "codex", Provider: "openai", Model: modelName,
		RawCumulative: tokens, Source: "codex:turn.completed", Completeness: completeness(complete),
	}
	if complete {
		input := tokens[model.TokenInput]
		// Codex reports cached input and reasoning output as details within the
		// input_tokens and output_tokens totals, respectively. Adding either
		// detail again would double-count it.
		output := tokens[model.TokenOutput]
		usage.RawCumulativeTokenTotals = &model.TokenTotals{Input: input, Output: output, Total: input + output}
	}
	return UsageExtraction{Usage: usage}, nil
}

func filterCodexStderr(stderr string, suppressApplyPatch bool) string {
	scanner := bufio.NewScanner(strings.NewReader(stderr))
	var lines []string
	state := codexIgnoredStderrState{suppressApplyPatch: suppressApplyPatch}
	for scanner.Scan() {
		line := scanner.Text()
		if isCodexIgnoredStderrLine(line, &state) {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

type codexIgnoredStderrState struct {
	skippedRollout     bool
	skippedApplyPatch  bool
	suppressApplyPatch bool
}

// TODO: If more recoverable Codex diagnostics need filtering, replace this
// ad hoc state machine with named rules that declare start matching,
// continuation matching, and when the diagnostic may be suppressed.
func isCodexIgnoredStderrLine(line string, state *codexIgnoredStderrState) bool {
	lower := strings.ToLower(line)
	trimmed := strings.TrimSpace(lower)
	if state.skippedApplyPatch {
		rawTrimmed := strings.TrimSpace(line)
		if rawTrimmed == "" || rawTrimmed == "}" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			return true
		}
		state.skippedApplyPatch = false
	}
	if strings.TrimSpace(lower) == "reading additional input from stdin..." {
		state.skippedRollout = false
		return true
	}
	if strings.Contains(lower, "failed to record rollout items") {
		state.skippedRollout = true
		return true
	}
	if state.skippedRollout && strings.HasPrefix(trimmed, "thread ") && strings.HasSuffix(trimmed, " not found") {
		state.skippedRollout = false
		return true
	}
	if state.suppressApplyPatch &&
		strings.Contains(lower, "codex_core::tools::router") &&
		strings.Contains(lower, "apply_patch verification failed") {
		state.skippedApplyPatch = true
		return true
	}
	// Reset skippedRollout on any non-matching line. The rollout error often
	// arrives as a single self-contained line ("...failed to record rollout
	// items: thread <uuid> not found"), which leaves skippedRollout=true even
	// though there is no continuation to suppress; clearing here keeps a
	// stale flag from accidentally swallowing an unrelated future line.
	state.skippedRollout = false
	return false
}

// discoverCodexInteractiveSession scans <CODEX_HOME>/sessions/YYYY/MM/DD/ for
// the most recent .jsonl file created after spawn time, matching CWD from the
// session_meta payload and skipping sub-agent threads. CODEX_HOME is the
// sign-in folder of a child started with env (E5).
func discoverCodexInteractiveSession(spawnTime time.Time, excludeIDs, env []string) string {
	home, sessionsDir, err := codexSignInPath(env, "sessions")
	if err != nil || checkSignInStore(env, sessionsDir) != nil {
		return ""
	}

	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}

	type candidate struct {
		path    string
		modTime time.Time
	}
	var candidates []candidate

	_ = filepath.Walk(sessionsDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		if info.ModTime().Before(spawnTime) || checkSignInRead(env, "codex", home, path) != nil {
			return nil
		}
		candidates = append(candidates, candidate{path: path, modTime: info.ModTime()})
		return nil
	})

	// Sort most recent first.
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].modTime.After(candidates[j].modTime)
	})

	excluded := excludedSessionIDSet(excludeIDs)
	for _, c := range candidates {
		if matchesSessionCwd(c.path, cwd) {
			id := codexSessionID(c.path)
			if id == "" {
				id = normalizeCodexSessionID(strings.TrimSuffix(filepath.Base(c.path), ".jsonl"))
			}
			if _, skip := excluded[id]; skip {
				continue
			}
			return id
		}
	}

	return ""
}

func normalizeCodexSessionID(id string) string {
	if !strings.HasPrefix(id, "rollout-") || len(id) < 36 {
		return id
	}
	suffix := id[len(id)-36:]
	if looksLikeUUID(suffix) {
		return suffix
	}
	return id
}

func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
				return false
			}
		}
	}
	return true
}

func codexSessionID(sessionFile string) string {
	f, err := os.Open(sessionFile) // #nosec G304 -- scanning known Codex session directory
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var meta struct {
			Type    string `json:"type"`
			ID      string `json:"id"`
			Payload struct {
				ID string `json:"id"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &meta); err != nil {
			continue
		}
		if meta.Type == "session_meta" {
			if meta.Payload.ID != "" {
				return meta.Payload.ID
			}
			return meta.ID
		}
	}
	return ""
}

// matchesSessionCwd checks whether a Codex session file's session_meta payload
// matches the given working directory.
func matchesSessionCwd(sessionFile, cwd string) bool {
	f, err := os.Open(sessionFile) // #nosec G304 -- scanning known Codex session directory
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var meta struct {
			Type    string `json:"type"`
			Cwd     string `json:"cwd"`
			Payload struct {
				Cwd            string `json:"cwd"`
				ParentThreadID string `json:"parent_thread_id"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &meta); err != nil {
			continue
		}
		if meta.Type == "session_meta" {
			// Sub-agent threads share the parent's cwd and can be written
			// after it, so they must never be taken for the spawned session.
			// User forks have no parent thread and stay eligible.
			if meta.Payload.ParentThreadID != "" {
				return false
			}
			return meta.Cwd == cwd || meta.Payload.Cwd == cwd
		}
	}
	return false
}

func (*CodexAdapter) AppliesResumeModel() bool { return true }
