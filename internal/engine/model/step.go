package model

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"prodcaptain/internal/engine/flowctl"
	"prodcaptain/internal/steps"
	"gopkg.in/yaml.v3"
)

var identifierRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// StepMode defines how a step executes.
type StepMode string

// Step mode constants.
const (
	ModeInteractive StepMode = "interactive"
	ModeAutonomous  StepMode = "autonomous"
	ModeUI          StepMode = "ui"
)

// AutonomousBackendValues lists the step backends, mirroring AutonomousBackend.
var AutonomousBackendValues = []string{"headless", "interactive", "interactive-claude"}

// SessionStrategy defines how an agent session is managed.
type SessionStrategy string

// Session strategy constants.
const (
	SessionNew     SessionStrategy = "new"
	SessionResume  SessionStrategy = "resume"
	SessionInherit SessionStrategy = "inherit"
)

// RunnerTool identifies a Runner-owned tool that may be enabled for an agent
// step. AR's call_agent and submit_route were cut; check is the only one.
type RunnerTool string

// RunnerToolCheck lets the step's agent run `prodcaptain check <id>`, the
// project's check in the check sandbox (J3.4). The adapter grants exactly
// that command, where its CLI can be told to.
const RunnerToolCheck RunnerTool = "check"

// IntakeHandoffVar is the built-in template variable carrying sealed intake
// handoff text. Unlike other built-ins it is reserved: params and every capture
// sink reject it, so the sealed path cannot be shadowed. Reservation checks and
// the built-in itself share this name rather than repeating the literal.
const IntakeHandoffVar = "intake_handoff"

// RunnerTools is the list of Runner-owned tools enabled for an agent step.
// Its field-level decoder preserves explicit field presence and validates shape.
type RunnerTools []RunnerTool

// UnmarshalYAML validates the tools field shape while retaining an explicitly
// empty sequence as a non-nil slice.
func (t *RunnerTools) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.SequenceNode {
		return fmt.Errorf(`"tools" must be a sequence`)
	}

	type plainRunnerTools []RunnerTool
	decoded := make(plainRunnerTools, 0)
	if err := value.Decode(&decoded); err != nil {
		return err
	}
	*t = RunnerTools(decoded)
	return nil
}

// IsNamedSession reports whether s is a named session reference (not empty and
// not one of the reserved strategy keywords new/resume/inherit).
func IsNamedSession(s SessionStrategy) bool {
	switch s {
	case SessionNew, SessionResume, SessionInherit, "":
		return false
	default:
		return true
	}
}

// SessionDecl declares a named agent session for a workflow.
type SessionDecl struct {
	Name  string `yaml:"name" json:"name"`
	Agent string `yaml:"agent" json:"agent"`
}

// Loop defines iteration behavior for a step.
type Loop struct {
	Max      *int   `yaml:"max,omitempty" json:"max,omitempty"`
	MaxParam string `yaml:"max_param,omitempty" json:"max_param,omitempty"`
	Over     string `yaml:"over,omitempty" json:"over,omitempty"`
	As       string `yaml:"as,omitempty" json:"as,omitempty"`
	AsIndex  string `yaml:"as_index,omitempty" json:"as_index,omitempty"`
	// RequireMatches applies to "over"/"as" loops only.
	RequireMatches *bool `yaml:"require_matches,omitempty" json:"require_matches,omitempty"`
}

// UnmarshalYAML refuses a max that is not a YAML integer: decoding 2.9 into
// an int would silently lower the declared ceiling. The check reads the value
// the decoder uses, after merge keys and aliases are resolved.
func (l *Loop) UnmarshalYAML(value *yaml.Node) error {
	var declared struct {
		Max yaml.Node `yaml:"max"`
	}
	if err := value.Decode(&declared); err != nil {
		return err
	}
	if max := &declared.Max; max.Kind != 0 {
		for max.Kind == yaml.AliasNode && max.Alias != nil {
			max = max.Alias
		}
		if max.ShortTag() != "!!int" {
			return fmt.Errorf(`loop "max" must be an integer, got %q`, max.Value)
		}
	}
	type plainLoop Loop
	return value.Decode((*plainLoop)(l))
}

type UIAction struct {
	Label   string `yaml:"label" json:"label"`
	Outcome string `yaml:"outcome" json:"outcome"`
}

type UIInput struct {
	Kind    string   `yaml:"kind" json:"kind"`
	ID      string   `yaml:"id" json:"id"`
	Prompt  string   `yaml:"prompt" json:"prompt"`
	Options []string `yaml:"options,omitempty" json:"options,omitempty"`
	Default string   `yaml:"default,omitempty" json:"default,omitempty"`
}

type UIStepRequest struct {
	StepID  string
	Title   string
	Body    string
	Actions []UIAction
	Inputs  []UIInput
}

type UIStepResult struct {
	Outcome  string
	Inputs   map[string]string
	Canceled bool
	// Park, with Canceled, parks the run with this typed park; the engine
	// fills in its step. Canceled alone stops the run.
	Park *Park
}

// Validate checks that a Loop has valid field combinations.
//
// Every loop declares a literal "max", its fixed ceiling (P17). A counted
// loop runs at most max iterations; "max_param" may lower that budget at run
// time but never raise it. A for-each loop ("over" and "as") fails before its
// first iteration when more files match than max.
func (l *Loop) Validate() error {
	if l.Max == nil {
		return fmt.Errorf(`loop requires "max"`)
	}
	if *l.Max <= 0 {
		return fmt.Errorf(`loop "max" must be a positive integer`)
	}

	hasOver := l.Over != ""
	hasAs := l.As != ""

	if l.MaxParam != "" && (hasOver || hasAs) {
		return fmt.Errorf(`loop "max_param" cannot be combined with "over" and "as"`)
	}

	if hasOver != hasAs {
		return fmt.Errorf(`loop requires both "over" and "as"`)
	}

	if l.AsIndex != "" && l.AsIndex == l.As {
		return fmt.Errorf(`loop "as_index" must differ from "as"`)
	}

	return nil
}

// Step defines a single workflow step.
type Step struct {
	ID                string            `yaml:"id" json:"id"`
	Prompt            string            `yaml:"prompt,omitempty" json:"prompt,omitempty"`
	Command           string            `yaml:"command,omitempty" json:"command,omitempty"`
	Script            string            `yaml:"script,omitempty" json:"script,omitempty"`
	ScriptInputs      map[string]string `yaml:"script_inputs,omitempty" json:"script_inputs,omitempty"`
	CaptureFormat     string            `yaml:"capture_format,omitempty" json:"capture_format,omitempty"`
	Agent             string            `yaml:"agent,omitempty" json:"agent,omitempty"`
	Mode              StepMode          `yaml:"mode,omitempty" json:"mode,omitempty"`
	AutonomousBackend string            `yaml:"autonomous_backend,omitempty" json:"autonomous_backend,omitempty"`
	Session           SessionStrategy   `yaml:"session,omitempty" json:"session,omitempty"`
	CLI               string            `yaml:"cli,omitempty" json:"cli,omitempty"`
	Capture           string            `yaml:"capture,omitempty" json:"capture,omitempty"`
	CaptureStderr     bool              `yaml:"capture_stderr,omitempty" json:"capture_stderr,omitempty"`
	ContinueOnFailure bool              `yaml:"continue_on_failure,omitempty" json:"continue_on_failure,omitempty"`
	// WarnOnFailure converts a terminal failed or exhausted outcome into a
	// non-blocking warning while preserving that raw outcome in audit evidence.
	WarnOnFailure bool `yaml:"warn_on_failure,omitempty" json:"warn_on_failure,omitempty"`
	// WarnOnQuota makes a quota failure a warning too, on a step with
	// warn_on_failure: the run goes on, where it would otherwise park on
	// quota (ADR-008). Only for a step whose result nothing depends on, such
	// as a milestone run's report on its issues (ADR-021).
	WarnOnQuota    bool              `yaml:"warn_on_quota,omitempty" json:"warn_on_quota,omitempty"`
	SkipIf         string            `yaml:"skip_if,omitempty" json:"skip_if,omitempty"`
	BreakIf        string            `yaml:"break_if,omitempty" json:"break_if,omitempty"`
	Model          string            `yaml:"model,omitempty" json:"model,omitempty"`
	Workdir        string            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Workflow       string            `yaml:"workflow,omitempty" json:"workflow,omitempty"`
	Loop           *Loop             `yaml:"loop,omitempty" json:"loop,omitempty"`
	Params         map[string]string `yaml:"params,omitempty" json:"params,omitempty"`
	Steps          []Step            `yaml:"steps,omitempty" json:"steps,omitempty"`
	Title          string            `yaml:"title,omitempty" json:"title,omitempty"`
	Body           string            `yaml:"body,omitempty" json:"body,omitempty"`
	Actions        []UIAction        `yaml:"actions,omitempty" json:"actions,omitempty"`
	Inputs         []UIInput         `yaml:"inputs,omitempty" json:"inputs,omitempty"`
	OutcomeCapture string            `yaml:"outcome_capture,omitempty" json:"outcome_capture,omitempty"`
	Tools          RunnerTools       `yaml:"tools,omitempty" json:"tools,omitempty"`
	// Builtin names a registered built-in step, such as deliver.commit@2.
	Builtin string `yaml:"builtin,omitempty" json:"builtin,omitempty"`
	// With holds a built-in step's inputs, interpolated before the call.
	With map[string]string `yaml:"with,omitempty" json:"with,omitempty"`
	// Repair declares how a failed shell or script check may be repaired.
	Repair *Repair `yaml:"repair,omitempty" json:"repair,omitempty"`

	// ReadOnly runs an agent step as a read-only role (see ReadOnly).
	ReadOnly *ReadOnly `yaml:"read_only,omitempty" json:"read_only,omitempty"`
}

// ReadOnly makes an agent step a read-only role's (architecture, Agents, roles
// and accounts): the agent may read the worktree but neither write nor read a
// credential, and answers with one JSON document. The engine fails the step
// with permission_violation when the worktree's HEAD or git status changed, or
// when the session ran with tools able to write; otherwise it writes the
// answer to Answer. Both fields are interpolated.
type ReadOnly struct {
	// Schema is the absolute path of the JSON schema the answer must meet.
	Schema string `yaml:"schema" json:"schema"`
	// Answer is the absolute path the engine writes the answer to.
	Answer string `yaml:"answer" json:"answer"`
}

// validate checks a read-only block: it is only for a headless agent step
// that starts its own session, with no runner tool, since a read-only session
// is never persisted and runs no command.
func (r *ReadOnly) validate(s *Step, isAgent bool) error {
	switch {
	case !isAgent || s.Command != "" || s.Script != "" || s.Mode == ModeUI:
		return fmt.Errorf(`"read_only" is only allowed on agent steps`)
	case r.Schema == "" || r.Answer == "":
		return fmt.Errorf(`"read_only" requires "schema" and "answer"`)
	case s.Mode != ModeAutonomous || s.AutonomousBackend != "headless":
		return fmt.Errorf(`"read_only" requires mode: autonomous and autonomous_backend: headless`)
	case s.Session != SessionNew:
		return fmt.Errorf(`"read_only" requires session: new: a read-only session is never persisted`)
	case s.Tools != nil:
		return fmt.Errorf(`"read_only" allows no "tools"`)
	}
	return nil
}

// HasTool reports whether the step enables a Runner-owned tool.
func (s *Step) HasTool(tool RunnerTool) bool {
	return s != nil && slices.Contains(s.Tools, tool)
}

// ApplyDefaults sets default values for fields that were not specified.
// For individual steps; see Workflow.ApplyDefaults for session strategy defaults.
func (s *Step) ApplyDefaults() {
	// No-op for individual steps. Session defaults are applied at the workflow level.
}

// StepType returns the classification of this step based on which fields are set.
func (s *Step) StepType() string {
	if s.Builtin != "" {
		return "builtin"
	}
	if s.Command != "" {
		return "shell"
	}
	if s.Script != "" {
		return "script"
	}
	if s.Mode == ModeUI {
		return "ui"
	}
	if s.Prompt != "" || s.Agent != "" {
		return "agent"
	}
	if s.Loop != nil && len(s.Steps) > 0 {
		return "loop"
	}
	if s.Workflow != "" {
		return "sub-workflow"
	}
	if s.Loop == nil && len(s.Steps) > 0 {
		return "group"
	}
	return ""
}

func hasExactlyOneStepType(s *Step) bool {
	isBuiltin := s.Builtin != ""
	isShell := s.Command != ""
	isScript := s.Script != ""
	isUI := s.Mode == ModeUI
	isAgent := s.Prompt != "" || s.Agent != ""
	isLoop := s.Loop != nil && len(s.Steps) > 0
	isSubWorkflow := s.Workflow != ""
	isGroup := s.Loop == nil && len(s.Steps) > 0

	count := 0
	for _, b := range []bool{isBuiltin, isShell, isScript, isUI, isAgent, isLoop, isSubWorkflow, isGroup} {
		if b {
			count++
		}
	}
	return count == 1
}

// isAgentContext returns true if the step is an agent step (has a prompt or
// an agent field), as opposed to a shell, loop, sub-workflow, or group step.
func (s *Step) isAgentContext() bool {
	return s.Prompt != "" || s.Agent != ""
}

func validateAgentOnlyField(fieldName string, isAgent bool) error {
	if !isAgent {
		return fmt.Errorf(`%q is only allowed on agent steps`, fieldName)
	}
	return nil
}

func validateCLIName(cliValue string, knownCLIs []string) error {
	if knownCLIs == nil {
		return nil
	}
	if slices.Contains(knownCLIs, cliValue) {
		return nil
	}
	return fmt.Errorf(`unknown cli adapter: %q`, cliValue)
}

// Validate checks that a Step has a valid configuration.
// knownCLIs is the list of registered CLI adapter names; if nil, CLI name
// validation is skipped (useful for tests that don't care about CLI names).
func (s *Step) Validate(knownCLIs []string) error {
	if s.Mode == ModeUI {
		if err := s.validateUIExclusiveFields(); err != nil {
			return err
		}
	}

	if !hasExactlyOneStepType(s) {
		return fmt.Errorf(`step must have exactly one of: builtin, command, script, mode: ui, prompt/mode, loop+steps, workflow, or steps (group)`)
	}

	if err := s.validateBuiltinFields(); err != nil {
		return err
	}

	if s.WarnOnQuota && !s.WarnOnFailure {
		return fmt.Errorf(`"warn_on_quota" needs "warn_on_failure"`)
	}

	if err := s.validateFieldConstraints(knownCLIs); err != nil {
		return err
	}

	if s.ReadOnly != nil {
		if err := s.ReadOnly.validate(s, s.isAgentContext()); err != nil {
			return err
		}
	}

	if s.Repair != nil {
		isCheckStep := s.Command != "" || s.Script != ""
		if err := s.Repair.validate(isCheckStep); err != nil {
			return err
		}
	}

	if s.Loop != nil {
		if err := s.Loop.Validate(); err != nil {
			return err
		}
	}

	for i := range s.Steps {
		if err := s.Steps[i].Validate(knownCLIs); err != nil {
			return fmt.Errorf("steps[%d]: %w", i, err)
		}
	}

	return nil
}

func (s *Step) validateUIExclusiveFields() error {
	switch {
	case s.Agent != "":
		return fmt.Errorf(`"agent" is not valid on ui steps`)
	case s.Command != "":
		return fmt.Errorf(`"command" is not valid on ui steps`)
	case s.Prompt != "":
		return fmt.Errorf(`"prompt" is not valid on ui steps`)
	case s.Session != "":
		return fmt.Errorf(`"session" is not valid on ui steps`)
	case s.Workflow != "":
		return fmt.Errorf(`"workflow" is not valid on ui steps`)
	case s.Loop != nil:
		return fmt.Errorf(`"loop" is not valid on ui steps`)
	case len(s.Steps) > 0:
		return fmt.Errorf(`"steps" is not valid on ui steps`)
	}
	return nil
}

// validateAgentField checks that the agent field is used correctly:
// required on session:new agent steps, forbidden on resume/inherit/named and shell steps.
// Named session values (not new/resume/inherit) are accepted; agent: is forbidden on them.
func (s *Step) validateAgentField(isAgent, isShell bool) error {
	if isAgent {
		switch {
		case s.Session == SessionNew:
			if s.Agent == "" {
				return fmt.Errorf(`"agent" is required on agent steps with session "new"`)
			}
		case s.Session == SessionResume || s.Session == SessionInherit:
			if s.Agent != "" {
				return fmt.Errorf(`"agent" cannot be specified on %s steps`, s.Session)
			}
		case IsNamedSession(s.Session):
			if s.Agent != "" {
				return fmt.Errorf(`"agent" cannot be specified on named session steps; it is pinned by the session declaration`)
			}
		default:
			if s.Session != "" {
				return fmt.Errorf(`invalid session strategy %q (must be new, resume, inherit, or a declared session name)`, s.Session)
			}
		}
	}
	if isShell && s.Agent != "" {
		return fmt.Errorf(`"agent" is not valid on shell steps`)
	}
	return nil
}

// validateCaptureFields checks capture and capture_stderr constraints.
func (s *Step) validateCaptureFields(isAgent, isShell bool) error {
	if s.Capture == IntakeHandoffVar {
		return fmt.Errorf(`"capture" name %q is reserved`, IntakeHandoffVar)
	}
	if s.Capture != "" {
		if isShell && s.Mode == ModeInteractive {
			return fmt.Errorf(`"capture" cannot be combined with "mode: interactive" on shell steps`)
		}
		switch {
		case isShell, s.Script != "", s.Mode == ModeUI, s.Builtin != "":
			// ok
		case !isAgent:
			return fmt.Errorf(`"capture" is only allowed on builtin, shell, script, ui, and autonomous steps`)
		default:
			// When mode is explicit, validate it directly. When mode is unset and
			// a profile is configured (s.Agent), the profile's default_mode may
			// resolve to autonomous at execution time — defer the check.
			if s.Mode != "" && s.Mode != ModeAutonomous {
				return fmt.Errorf(`"capture" is only allowed on shell, script, ui, and autonomous steps`)
			}
			if s.Mode == "" && s.Agent == "" && s.Session != SessionResume && s.Session != SessionInherit && !IsNamedSession(s.Session) {
				return fmt.Errorf(`"capture" is only allowed on shell, script, ui, and autonomous steps`)
			}
		}
	}
	if s.CaptureStderr && s.Capture == "" {
		return fmt.Errorf(`"capture_stderr" requires "capture"`)
	}
	if s.CaptureStderr && !isShell && s.Script == "" {
		return fmt.Errorf(`"capture_stderr" is only allowed on shell and script steps`)
	}
	return nil
}

func (s *Step) validateAutonomousBackendField(isAgent, isScript, isUI bool) error {
	if s.AutonomousBackend == "" {
		return nil
	}
	switch {
	case !isAgent || isScript || isUI:
		return fmt.Errorf(`"autonomous_backend" is only allowed on agent steps`)
	case !slices.Contains(AutonomousBackendValues, s.AutonomousBackend):
		return fmt.Errorf("invalid autonomous_backend %q (valid values: %s)", s.AutonomousBackend, strings.Join(AutonomousBackendValues, ", "))
	case s.Mode == ModeInteractive:
		return fmt.Errorf(`"autonomous_backend" requires autonomous mode`)
	case s.Capture != "" && s.AutonomousBackend != "headless":
		return fmt.Errorf(`"capture" cannot be combined with an interactive "autonomous_backend"`)
	}
	return nil
}

func (s *Step) validateFieldConstraints(knownCLIs []string) error {
	isAgent := s.isAgentContext()
	isShell := s.Command != ""
	isScript := s.Script != ""
	isUI := s.Mode == ModeUI
	if err := s.validateTools(isAgent); err != nil {
		return err
	}
	if isAgent && s.Prompt == "" {
		return fmt.Errorf(`agent steps require "prompt"`)
	}

	if err := s.validateAgentField(isAgent, isShell); err != nil {
		return err
	}

	if err := s.validateCaptureFields(isAgent, isShell); err != nil {
		return err
	}

	if s.Workdir != "" && !isShell && !isAgent && !isScript {
		return fmt.Errorf(`"workdir" is only allowed on shell, script, and agent steps`)
	}

	if err := s.validateAutonomousBackendField(isAgent, isScript, isUI); err != nil {
		return err
	}

	if err := s.validateAgentAdapterFields(knownCLIs, isAgent, isScript, isUI); err != nil {
		return err
	}

	if s.Loop != nil && len(s.Steps) == 0 {
		return fmt.Errorf(`"loop" requires a non-empty "steps" array`)
	}

	if s.Params != nil && s.Workflow == "" {
		return fmt.Errorf(`"params" is only allowed on sub-workflow steps`)
	}

	if err := s.validateScriptFields(isScript); err != nil {
		return err
	}

	if err := s.validateUIFields(isUI); err != nil {
		return err
	}

	if s.SkipIf != "" {
		if _, err := flowctl.ParseSkipIf(s.SkipIf); err != nil {
			return err
		}
	}

	if s.BreakIf != "" {
		if _, err := flowctl.ParseBreakIf(s.BreakIf); err != nil {
			return err
		}
	}

	if s.Mode != "" && s.Mode != ModeInteractive && s.Mode != ModeAutonomous && s.Mode != ModeUI {
		if s.Mode == "headless" {
			return fmt.Errorf(`invalid mode: %q (renamed to %q)`, s.Mode, ModeAutonomous)
		}
		return fmt.Errorf(`invalid mode: %q`, s.Mode)
	}

	return nil
}

// validateBuiltinFields checks a built-in step: a static, versioned name, and
// none of the fields that belong to other step types. with: is only allowed
// on built-in steps.
func (s *Step) validateBuiltinFields() error {
	if s.Builtin == "" {
		if s.With != nil {
			return fmt.Errorf(`"with" is only allowed on builtin steps`)
		}
		return nil
	}
	if !steps.ValidName(s.Builtin) {
		return fmt.Errorf(`invalid builtin name %q: use <family>.<name>, with @<n> for a later version`, s.Builtin)
	}
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"mode", s.Mode != ""},
		{"session", s.Session != ""},
		{"cli", s.CLI != ""},
		{"model", s.Model != ""},
		{"autonomous_backend", s.AutonomousBackend != ""},
		{"capture_stderr", s.CaptureStderr},
		{"capture_format", s.CaptureFormat != ""},
		{"script_inputs", s.ScriptInputs != nil},
		{"params", s.Params != nil},
		{"tools", s.Tools != nil},
		{"repair", s.Repair != nil},
		{"read_only", s.ReadOnly != nil},
		{"outcome_capture", s.OutcomeCapture != ""},
		{"title", s.Title != ""},
		{"body", s.Body != ""},
		{"actions", len(s.Actions) > 0},
		{"inputs", len(s.Inputs) > 0},
	} {
		if f.set {
			return fmt.Errorf(`%q is not valid on builtin steps`, f.name)
		}
	}
	for key := range s.With {
		if !identifierRe.MatchString(key) {
			return fmt.Errorf(`with key %q must match ^[a-z][a-z0-9_]*$`, key)
		}
	}
	return nil
}

func (s *Step) validateTools(isAgent bool) error {
	if s.Tools != nil && !isAgent {
		return fmt.Errorf(`"tools" is only allowed on agent steps`)
	}
	// check is the only runner tool; agent_call and submit_route were cut.
	for _, tool := range s.Tools {
		if tool != RunnerToolCheck {
			return fmt.Errorf(`unknown tool in "tools": %q`, tool)
		}
	}
	return nil
}

func (s *Step) validateAgentAdapterFields(knownCLIs []string, isAgent, isScript, isUI bool) error {
	if err := validateModelField(s.Model, isAgent, isScript, isUI); err != nil {
		return err
	}
	if s.CLI == "" {
		return nil
	}
	if isUI {
		return fmt.Errorf(`"cli" is not valid on ui steps`)
	}
	if isScript {
		return fmt.Errorf(`"cli" is not valid on script steps`)
	}
	if err := validateAgentOnlyField("cli", isAgent); err != nil {
		return err
	}
	return validateCLIName(s.CLI, knownCLIs)
}

func validateModelField(modelValue string, isAgent, isScript, isUI bool) error {
	if modelValue == "" {
		return nil
	}
	if isUI {
		return fmt.Errorf(`"model" is not valid on ui steps`)
	}
	if isScript {
		return fmt.Errorf(`"model" is not valid on script steps`)
	}
	return validateAgentOnlyField("model", isAgent)
}

func (s *Step) validateScriptFields(isScript bool) error {
	if s.ScriptInputs != nil && !isScript {
		return fmt.Errorf(`"script_inputs" is only allowed on script steps`)
	}
	if !isScript {
		if s.CaptureFormat != "" {
			return fmt.Errorf(`"capture_format" requires a script step with "capture"`)
		}
		return nil
	}
	if s.Mode != "" {
		return fmt.Errorf(`"mode" is not valid on script steps`)
	}
	if s.Session != "" {
		return fmt.Errorf(`"session" is not valid on script steps`)
	}
	if err := validateScriptPath(s.Script); err != nil {
		return err
	}
	if s.CaptureFormat == "" {
		return nil
	}
	if s.Capture == "" {
		return fmt.Errorf(`"capture_format" requires a script step with "capture"`)
	}
	if s.CaptureFormat != "text" && s.CaptureFormat != "json" {
		return fmt.Errorf(`invalid capture_format: %q`, s.CaptureFormat)
	}
	return nil
}

func validateScriptPath(script string) error {
	if strings.Contains(script, "{{") || strings.Contains(script, "}}") {
		return fmt.Errorf(`"script" must be a static path`)
	}
	// Normalize backslashes to forward slashes before validation to prevent
	// bypass via paths like "..\outside\evil.sh".
	normalized := strings.ReplaceAll(script, `\`, "/")
	clean := path.Clean(normalized)
	if clean == "." {
		return fmt.Errorf(`"script" path is required`)
	}
	if path.IsAbs(clean) || filepath.IsAbs(script) {
		return fmt.Errorf(`absolute script paths are not allowed`)
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." {
			return fmt.Errorf(`script path traversal is not allowed`)
		}
	}
	return nil
}

func (s *Step) validateUIFields(isUI bool) error {
	if s.OutcomeCapture != "" && !isUI {
		return fmt.Errorf(`"outcome_capture" is only allowed on ui steps`)
	}
	if s.OutcomeCapture == IntakeHandoffVar {
		return fmt.Errorf(`"outcome_capture" name %q is reserved`, IntakeHandoffVar)
	}
	if !isUI {
		if s.Title != "" || s.Body != "" || len(s.Actions) > 0 || len(s.Inputs) > 0 {
			return fmt.Errorf(`ui fields are only allowed on ui steps`)
		}
		return nil
	}
	if s.Title == "" {
		return fmt.Errorf(`"title" is required on ui steps`)
	}
	if len(s.Actions) == 0 {
		return fmt.Errorf(`"actions" is required on ui steps`)
	}
	if s.Capture != "" && len(s.Inputs) == 0 {
		return fmt.Errorf(`"capture" requires "inputs" on ui steps`)
	}
	if s.Capture != "" && s.Capture == s.OutcomeCapture {
		return fmt.Errorf(`"capture" and "outcome_capture" must name distinct variables`)
	}

	if err := validateUIActions(s.Actions); err != nil {
		return err
	}
	return validateUIInputs(s.Inputs)
}

func validateUIActions(actions []UIAction) error {
	outcomes := make(map[string]struct{}, len(actions))
	for i, action := range actions {
		if err := validateUIAction(i, action, outcomes); err != nil {
			return err
		}
	}
	return nil
}

func validateUIAction(i int, action UIAction, outcomes map[string]struct{}) error {
	if action.Label == "" || action.Outcome == "" {
		return fmt.Errorf(`actions[%d] requires label and outcome`, i)
	}
	if strings.Contains(action.Outcome, "{{") || strings.Contains(action.Outcome, "}}") {
		return fmt.Errorf(`actions[%d].outcome must be static identifiers`, i)
	}
	if !identifierRe.MatchString(action.Outcome) {
		return fmt.Errorf(`actions[%d].outcome must match ^[a-z][a-z0-9_]*$`, i)
	}
	if _, exists := outcomes[action.Outcome]; exists {
		return fmt.Errorf(`duplicate outcome %q`, action.Outcome)
	}
	outcomes[action.Outcome] = struct{}{}
	return nil
}

func validateUIInputs(inputs []UIInput) error {
	seen := make(map[string]struct{}, len(inputs))
	for i := range inputs {
		if err := validateUIInput(i, &inputs[i], seen); err != nil {
			return err
		}
	}
	return nil
}

func validateUIInput(i int, input *UIInput, seen map[string]struct{}) error {
	if input.Kind != "single_select" {
		return fmt.Errorf(`inputs[%d]: only single_select inputs are supported`, i)
	}
	if input.ID == "" {
		return fmt.Errorf(`inputs[%d].id is required`, i)
	}
	if !identifierRe.MatchString(input.ID) {
		return fmt.Errorf(`inputs[%d].id must match ^[a-z][a-z0-9_]*$`, i)
	}
	if _, exists := seen[input.ID]; exists {
		return fmt.Errorf(`duplicate input id %q`, input.ID)
	}
	seen[input.ID] = struct{}{}
	if input.Prompt == "" {
		return fmt.Errorf(`inputs[%d].prompt is required`, i)
	}
	if len(input.Options) == 0 {
		return fmt.Errorf(`inputs[%d].options is required`, i)
	}
	if input.Default != "" && !isDynamicOptions(input.Options) && !slices.Contains(input.Options, input.Default) {
		return fmt.Errorf(`inputs[%d].default is not among declared options`, i)
	}
	return nil
}

func isDynamicOptions(options []string) bool {
	return len(options) == 1 && strings.HasPrefix(options[0], "{{") && strings.HasSuffix(options[0], "}}")
}

// Param defines a workflow parameter.
type Param struct {
	Name     string `yaml:"name" json:"name"`
	Required *bool  `yaml:"required,omitempty" json:"required,omitempty"`
	Default  string `yaml:"default,omitempty" json:"default,omitempty"`
	// Long marks a value of several lines, such as a feature's goal: Start
	// a run gives it a large box, and the run command also reads it from a
	// file, as <name>-file=<path> (#189).
	Long bool `yaml:"long,omitempty" json:"long,omitempty"`
}

// IsRequired returns whether this param is required (defaults to true).
func (p *Param) IsRequired() bool {
	if p.Required == nil {
		return true
	}
	return *p.Required
}

// Workflow defines a complete workflow.
type Workflow struct {
	Name        string        `yaml:"name" json:"name"`
	Description string        `yaml:"description,omitempty" json:"description,omitempty"`
	Hidden      bool          `yaml:"hidden,omitempty" json:"hidden,omitempty"`
	Params      []Param       `yaml:"params,omitempty" json:"params,omitempty"`
	Sessions    []SessionDecl `yaml:"sessions,omitempty" json:"sessions,omitempty"`
	Steps       []Step        `yaml:"steps" json:"steps"`
}

// ApplyDefaults sets default values for Workflow fields.
// For agent steps, the first agentic step (one with a prompt) defaults to
// session: new; all subsequent agentic steps default to session: resume.
// Explicit session values are never overwritten.
func (w *Workflow) ApplyDefaults() {
	if w.Params == nil {
		w.Params = []Param{}
	}
	seenFirstAgentic := false
	applyStepDefaults(w.Steps, &seenFirstAgentic)
}

// applyStepDefaults recursively applies session strategy defaults.
func applyStepDefaults(steps []Step, seenFirstAgentic *bool) {
	for i := range steps {
		s := &steps[i]
		isAgentic := s.Prompt != "" || s.Agent != ""
		if isAgentic && s.Session == "" {
			if !*seenFirstAgentic {
				s.Session = SessionNew
				*seenFirstAgentic = true
			} else {
				s.Session = SessionResume
			}
		} else if isAgentic && s.Session != "" {
			if !*seenFirstAgentic {
				*seenFirstAgentic = true
			}
		}
		// Recurse into nested steps (groups/loops).
		if len(s.Steps) > 0 {
			applyStepDefaults(s.Steps, seenFirstAgentic)
		}
	}
}

// Validate checks that a Workflow has a valid configuration.
// knownCLIs is the list of registered CLI adapter names; if nil, CLI name
// validation is skipped.
func (w *Workflow) Validate(knownCLIs []string) error {
	if w.Name == "" {
		return fmt.Errorf("workflow name is required")
	}

	if len(w.Steps) == 0 {
		return fmt.Errorf("workflow must have at least one step")
	}

	for _, param := range w.Params {
		if param.Name == IntakeHandoffVar {
			return fmt.Errorf(`parameter name %q is reserved`, IntakeHandoffVar)
		}
	}

	var errs []string
	for i := range w.Steps {
		if err := w.Steps[i].Validate(knownCLIs); err != nil {
			errs = append(errs, fmt.Sprintf("steps[%d]: %v", i, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("workflow validation failed: %s", strings.Join(errs, "; "))
	}

	if err := validateRepairTargets(w.Steps); err != nil {
		return err
	}

	return nil
}
