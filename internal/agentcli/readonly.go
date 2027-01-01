package agentcli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// ReadOnly makes an invocation a read-only role's (reviewer, challenger,
// verifier, drafter): the agent may read the worktree, but neither write nor
// read a credential (architecture, Agents, roles and accounts). A read-only
// session is never persisted, so a resumed step starts it over with the same
// arguments.
//
// A read-only invocation also needs BuildArgsInput.OutputSchema, the JSON
// schema the agent's answer must meet.
type ReadOnly struct {
	// Output is the file Codex writes its final answer to (-o). Claude
	// returns its answer in the stream's result event and ignores it.
	Output string
	// Deny lists the absolute paths the agent may not read:
	// CredentialPaths gives them.
	Deny []string
}

// ReadOnlyTools are the only tools a read-only Claude session may have,
// besides the answer tool --json-schema adds (VerifyReadOnly).
var ReadOnlyTools = []string{"Read", "Grep", "Glob"}

// CodexReadOnlyProfile is the name of the Codex permission profile a
// read-only role runs under. ProdCaptain passes it with -c and never writes it to
// a Codex config file.
const CodexReadOnlyProfile = "prodcaptain-read-only"

// PermissionViolation is the failure class of a read-only step that wrote to
// the worktree, or that ran with tools able to.
const PermissionViolation = "permission_violation"

// PermissionViolationError fails a read-only step.
type PermissionViolationError struct {
	Reason string
	// Unseen is a stream that shows no session tools, no init event in it
	// or it unreadable: fail closed for a turn that succeeded, it is no sign
	// of a violation in one that failed, as at launch or on quota (#68).
	Unseen bool
}

func (e *PermissionViolationError) Error() string { return PermissionViolation + ": " + e.Reason }

// IsPermissionViolation reports whether err is, or wraps, a permission
// violation.
func IsPermissionViolation(err error) bool {
	var v *PermissionViolationError
	return errors.As(err, &v)
}

// credentialFiles are the credential files and folders under the home folder
// that a read-only role may never read.
var credentialFiles = []string{
	".ssh",
	".config/gh",
	".gitconfig",
	".config/git/credentials",
	".git-credentials",
	".netrc",
}

// CredentialPaths returns the paths a read-only role may never read: the
// credential files under home, the CLIs' default sign-in folders (~/.claude
// and ~/.codex), the folder of the other accounts' sign-in folders
// (<prodcaptainHome>/accounts), and signIn, any further sign-in folder (an
// explicit CLAUDE_CONFIG_DIR or CODEX_HOME). A path under a link is listed
// both as given and resolved, because the macOS sandbox matches resolved
// paths.
func CredentialPaths(home, prodcaptainHome string, signIn ...string) ([]string, error) {
	if !filepath.IsAbs(home) {
		return nil, fmt.Errorf("read-only role: home %q is not an absolute path", home)
	}
	if prodcaptainHome == "" {
		prodcaptainHome = filepath.Join(home, ".prodcaptain")
	}
	paths := make([]string, 0, len(credentialFiles)+3+len(signIn))
	for _, rel := range credentialFiles {
		paths = append(paths, filepath.Join(home, rel))
	}
	paths = append(paths, filepath.Join(home, ".claude"), filepath.Join(home, ".codex"), filepath.Join(prodcaptainHome, "accounts"))
	for _, dir := range signIn {
		if dir != "" {
			paths = append(paths, dir)
		}
	}
	var out []string
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("read-only role: sign-in folder %q is not an absolute path", p)
		}
		for _, v := range []string{filepath.Clean(p), resolvedPath(p)} {
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// resolvedPath resolves the links in p's longest existing prefix.
func resolvedPath(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for dir := p; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(append([]string{real}, rest...)...)
		}
		if filepath.Dir(dir) == dir {
			return p
		}
		rest = append([]string{filepath.Base(dir)}, rest...)
	}
}

// validateReadOnly fails closed: a read-only invocation runs headless, with
// an output schema and a non-empty deny list of absolute paths.
func validateReadOnly(input *BuildArgsInput) error {
	r := input.ReadOnly
	switch {
	case !input.InvocationContext().IsHeadless():
		return fmt.Errorf("read-only role: runs headless only, not %s", input.InvocationContext())
	case input.OutputSchema == "":
		return errors.New("read-only role: no output schema")
	case len(r.Deny) == 0:
		return errors.New("read-only role: no credential paths to deny")
	}
	for _, p := range r.Deny {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("read-only role: deny path %q is not absolute", p)
		}
	}
	return nil
}

// claudeDenyRules are the Claude permission rules that deny reading each path
// and everything under it. "//" starts an absolute path in a rule.
func claudeDenyRules(paths []string) []string {
	rules := make([]string, 0, 2*len(paths))
	for _, p := range paths {
		rules = append(rules, "Read(/"+p+")", "Read(/"+filepath.Join(p, "**")+")")
	}
	return rules
}

// codexReadOnlyProfile is the Codex permission profile, as a TOML inline
// table: read everywhere, write nowhere, no network, and no reads of the
// denied paths (deny wins over read).
func codexReadOnlyProfile(deny []string) string {
	var b strings.Builder
	b.WriteString(`{filesystem={":root"="read"`)
	for _, p := range deny {
		b.WriteString("," + tomlString(p) + `="deny"`)
	}
	b.WriteString("},network={enabled=false}}")
	return b.String()
}

// tomlString quotes s as a TOML basic string; JSON's escapes are TOML's.
func tomlString(s string) string {
	q, _ := json.Marshal(s)
	return string(q)
}

// claudeStructuredOutputTool is the tool Claude adds for the answer to
// --json-schema, which every read-only invocation passes. It returns the
// answer and touches nothing else.
const claudeStructuredOutputTool = "StructuredOutput"

// ReadOnlyVerifier is implemented by adapters whose stream shows the tools a
// session ran with. VerifyReadOnly fails closed unless they are exactly a
// read-only role's.
type ReadOnlyVerifier interface {
	VerifyReadOnly(stdout string) error
}

// VerifyReadOnly fails closed unless the stream's system/init event lists
// exactly ReadOnlyTools and StructuredOutput, the answer channel of
// --json-schema: a missing event, another tool (Bash, an MCP tool) or a
// missing one is a permission violation.
func (a *ClaudeAdapter) VerifyReadOnly(stdout string) error {
	want := slices.Sorted(slices.Values(append(slices.Clone(ReadOnlyTools), claudeStructuredOutputTool)))
	scanner := newStreamScanner(strings.NewReader(stdout))
	for scanner.Scan() {
		var event struct {
			Type    string   `json:"type"`
			Subtype string   `json:"subtype"`
			Tools   []string `json:"tools"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.Type != "system" || event.Subtype != "init" {
			continue
		}
		if got := slices.Sorted(slices.Values(event.Tools)); !slices.Equal(got, want) {
			return &PermissionViolationError{Reason: fmt.Sprintf("the session's tools are [%s], not exactly [%s]",
				strings.Join(event.Tools, " "), strings.Join(want, " "))}
		}
		return nil
	}
	if err := scanner.Err(); err != nil {
		return &PermissionViolationError{Reason: "the stream could not be read: " + err.Error(), Unseen: true}
	}
	return &PermissionViolationError{Reason: "the stream has no system/init event listing the session's tools", Unseen: true}
}

// WorktreeState is what a read-only step must leave unchanged: HEAD, and the
// sha256 of `git status --porcelain=v1 -z --untracked-files=all`.
type WorktreeState struct {
	Head   string
	Status string
}

// CaptureWorktreeState reads dir's WorktreeState. A failed git is an error:
// the step can't show it wrote nothing.
func CaptureWorktreeState(ctx context.Context, dir string) (WorktreeState, error) {
	head, err := gitOutput(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return WorktreeState{}, err
	}
	status, err := gitOutput(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return WorktreeState{}, err
	}
	sum := sha256.Sum256(status)
	return WorktreeState{Head: string(bytes.TrimSpace(head)), Status: hex.EncodeToString(sum[:])}, nil
}

// CheckUnchanged returns a PermissionViolationError when after differs from
// the state before the step.
func (before WorktreeState) CheckUnchanged(after WorktreeState) error {
	switch {
	case before.Head != after.Head:
		return &PermissionViolationError{Reason: fmt.Sprintf("HEAD moved from %s to %s", before.Head, after.Head)}
	case before.Status != after.Status:
		return &PermissionViolationError{Reason: "the worktree's git status changed"}
	}
	return nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- fixed git arguments
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s in %s: %w: %s", strings.Join(args, " "), dir, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// ReadOnlyAnswerer is implemented by adapters that can give a read-only
// session's answer, the JSON document its output schema asked for: output
// is the file ReadOnly.Output named.
type ReadOnlyAnswerer interface {
	ReadOnlyAnswer(stdout, output string) ([]byte, error)
}

// ReadOnlyAnswer is the answer to --json-schema, from the stream's result
// event. A result without one, or no result at all, is an error.
func (a *ClaudeAdapter) ReadOnlyAnswer(stdout, _ string) ([]byte, error) {
	r, err := ParseClaudeResult(stdout)
	if err != nil {
		return nil, err
	}
	if len(r.StructuredOutput) == 0 {
		return nil, errors.New("claude: the session gave no answer to --json-schema")
	}
	return r.StructuredOutput, nil
}

// ReadOnlyAnswer is the answer Codex wrote to output (-o). A missing or empty
// file is an error.
func (a *CodexAdapter) ReadOnlyAnswer(_, output string) ([]byte, error) {
	data, err := os.ReadFile(output) // #nosec G304 -- the answer file ProdCaptain named
	if err != nil {
		return nil, fmt.Errorf("codex: read the answer: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("codex: the answer file %s is empty", output)
	}
	return data, nil
}
