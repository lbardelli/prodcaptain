package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"prodcaptain/internal/accounts"
)

var ownedClaudePathFn = ownedClaudePath

// settingsRootTimeout bounds each git rev-parse that finds the repository
// whose .claude settings apply, so a hung git is an error rather than a hung
// step. It was 2 s, which a loaded Mac exceeded: the Stage 6 test audit (#76)
// saw git killed at 2 s in 3 of 5 full go test runs. 10 s matches doctor's
// versionTimeout.
const settingsRootTimeout = 10 * time.Second

func ownedClaudePath(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, errors.New("cannot determine Claude settings ownership")
	}
	return stat.Uid == uint32(os.Getuid()), nil // #nosec G115 -- OS uid is non-negative
}

func claudeSettingsRoot(work, home string, env []string) (string, error) {
	run := func(arg string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), settingsRootTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", "rev-parse", arg) // #nosec G204 -- arg is one of two fixed rev-parse options supplied below
		cmd.Dir = work
		cmd.Env = append(append([]string(nil), env...), "LC_ALL=C")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	top, err := run("--show-toplevel")
	if err != nil {
		// Only a genuine non-repository falls back. Broken repositories and a
		// missing git executable must not silently choose another user's command.
		dir := work
		for {
			_, statErr := os.Lstat(filepath.Join(dir, ".git"))
			if statErr == nil || !os.IsNotExist(statErr) {
				return "", err
			}
			next := filepath.Dir(dir)
			if next == dir {
				break
			}
			dir = next
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || !strings.Contains(string(exit.Stderr), "not a git repository") {
			return "", err
		}
		return work, nil
	}
	common, err := run("--git-common-dir")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(work, common)
	}
	root := top
	if filepath.Clean(common) != filepath.Join(top, ".git") {
		root = filepath.Dir(common)
	}
	if filepath.Clean(root) == filepath.Clean(home) {
		return work, nil
	}
	for _, path := range []string{root, filepath.Join(root, ".git"), filepath.Join(root, ".claude")} {
		owned, err := ownedClaudePathFn(path)
		if err != nil {
			return "", err
		}
		if !owned {
			return work, nil
		}
	}
	return root, nil
}

func resolveClaudeStatusLine(uc *UsageContext) (map[string]any, error) {
	work := uc.Workdir
	if work == "" {
		work, _ = os.Getwd()
	}
	work, err := filepath.Abs(work)
	if err != nil {
		return nil, err
	}
	home, config, err := claudeConfigHome(*uc)
	if err != nil {
		return nil, err
	}
	env := uc.Env
	if env == nil {
		env = os.Environ()
	}
	root, err := claudeSettingsRoot(work, home, env)
	if err != nil {
		return nil, err
	}
	paths := []string{filepath.Join(root, ".claude", "settings.local.json")}
	if root != work {
		paths = append(paths, filepath.Join(work, ".claude", "settings.local.json"))
	}
	userSettings := filepath.Join(config, "settings.json")
	if err := checkSignInRead(env, "claude", config, userSettings); err != nil {
		return nil, err
	}
	paths = append(paths, filepath.Join(work, ".claude", "settings.json"), userSettings)
	// Every candidate passes the machine-wide path guard first: a project's
	// .claude can link into a sign-in folder, or be one, when the workdir is
	// the home folder (P5).
	guard := signInGuard(env)
	for _, path := range paths {
		if err := guard.CheckRead(path); err != nil {
			return nil, err
		}
	}
	var selected map[string]any
	for _, path := range paths {
		line, err := readClaudeStatusLine(guard, path)
		if err != nil {
			return nil, err
		}
		if selected == nil {
			selected = line
		}
	}
	return selected, nil
}

// readClaudeStatusLine reads the statusLine of the settings file at path,
// which the path guard has passed. A settings file may be a link, such as a
// user settings.json linked into a dotfiles repository: it is read where it
// resolves, once the guard passes that file too, so a link that leads into a
// sign-in folder is still refused (P5). The resolved file is opened through
// its own folder's os.Root, so no further link is followed.
func readClaudeStatusLine(guard *accounts.Guard, path string) (map[string]any, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claude settings %s: %w", path, err)
	}
	if err := guard.CheckRead(resolved); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(resolved))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claude settings %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(filepath.Base(resolved))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claude settings %s: %w", path, err)
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(raw, &settings) != nil || settings == nil {
		return nil, fmt.Errorf("invalid Claude settings %s", path)
	}
	value, ok := settings["statusLine"]
	if !ok {
		return nil, nil
	}
	var line map[string]any
	if json.Unmarshal(value, &line) != nil || line == nil {
		return nil, fmt.Errorf("invalid Claude statusLine %s", path)
	}
	command, ok := line["command"].(string)
	if !ok || command == "" || line["type"] != "command" {
		return nil, fmt.Errorf("unsupported Claude statusLine %s", path)
	}
	return line, nil
}

// MergeInteractiveUsageSettings replaces only the status-line command in the
// invocation's existing settings JSON. Display fields and Stop hooks survive.
func MergeInteractiveUsageSettings(args []string, p *InteractiveUsagePlan, executable string) []string {
	if !p.ReportEnabled || !filepath.IsAbs(executable) {
		return args
	}
	line := map[string]any{"type": "command"}
	for k, v := range p.StatusLine {
		line[k] = v
	}
	command := shellQuote(executable) + " internal statusline-record --report " + shellQuote(p.ReportPath)
	if delegate, ok := line["command"].(string); ok && delegate != "" {
		command += " --delegate " + shellQuote(delegate)
	}
	line["command"] = command
	settings := map[string]any{}
	result := append([]string(nil), args...)
	for i := 1; i < len(result)-1; i++ {
		if result[i] == "--" {
			break
		}
		if result[i] == "--settings" {
			if json.Unmarshal([]byte(result[i+1]), &settings) != nil || settings == nil {
				return args
			}
			settings["statusLine"] = line
			raw, _ := json.Marshal(settings)
			result[i+1] = string(raw)
			return result
		}
	}
	settings["statusLine"] = line
	raw, _ := json.Marshal(settings)
	for i := 1; i < len(result); i++ {
		if result[i] == "--" {
			tail := append([]string(nil), result[i:]...)
			return append(append(result[:i], "--settings", string(raw)), tail...)
		}
	}
	return append(result, "--settings", string(raw))
}

// RecordClaudeStatusLine appends what Claude's status-line payload says of
// the session's usage to the report at path, as one ClaudeStatusReport line
// (change E13): the session, the prompt, the total cost, the current usage
// and the context window. No other field of the payload is kept. A payload
// that is not JSON, or a report that can't be written, records nothing: the
// status line must never fail on it, and the step's usage then says the
// report is missing.
func RecordClaudeStatusLine(path string, payload []byte, now time.Time) {
	var input struct {
		SessionID string `json:"session_id"`
		PromptID  string `json:"prompt_id"`
		Cost      struct {
			Total *float64 `json:"total_cost_usd"`
		} `json:"cost"`
		Context struct {
			Usage  json.RawMessage `json:"current_usage"`
			Window json.RawMessage `json:"context_window_size"`
		} `json:"context_window"`
	}
	if json.Unmarshal(payload, &input) != nil {
		return
	}
	record := ClaudeStatusReport{RecordedAt: now.UTC(), SessionID: input.SessionID, PromptID: input.PromptID, TotalCostUSD: input.Cost.Total, CurrentUsage: input.Context.Usage, ContextWindowSize: claudeContextWindow(input.Context.Window)}
	raw, err := json.Marshal(record)
	if err != nil {
		return
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(filepath.Base(path), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.Write(append(raw, '\n'))
}

// claudeContextWindow is the payload's context window size, a positive whole
// number, or nil. The window is optional: a form it can't read must not
// discard the report's usage and cost.
func claudeContextWindow(raw json.RawMessage) *int64 {
	var integer *int64
	if json.Unmarshal(raw, &integer) == nil && integer != nil && *integer > 0 {
		return integer
	}
	var number *float64
	if json.Unmarshal(raw, &number) != nil || number == nil || *number <= 0 || *number >= float64(1<<63) || math.Trunc(*number) != *number {
		return nil
	}
	value := int64(*number)
	return &value
}
