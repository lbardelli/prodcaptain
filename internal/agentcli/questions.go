package agentcli

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

// AskTool is Claude's question tool, which an interactive step asks the
// operator with.
const AskTool = "AskUserQuestion"

// PermissionServer and PermissionTool name the permission host a step that
// asks in the box runs with (ADR-019): `claude -p` offers AskTool only to a
// run with a host for its permission prompts. The host denies every prompt:
// no permission question is answered for the operator.
const (
	PermissionServer = "prodcaptain"
	PermissionTool   = "mcp__" + PermissionServer + "__permission"
)

// Questions are the hooks of an interactive step's question tool (ADR-019),
// each the argv of a runner command with its absolute executable:
//   - Pre answers AskTool before it runs: with the operator's answers when
//     the run has them, else it defers the call, which ends a `claude -p`
//     turn with the questions (an interactive terminal ignores the defer and
//     asks them itself);
//   - Post records the answers the operator gave in a terminal;
//   - PermissionHost is the MCP server of the permission host, for a
//     headless step that asks in the box.
//
// Only Claude takes them: Codex has no hooks, and its step ends its turn with
// its questions in a block instead (ask.ParseBlock).
type Questions struct {
	Pre            []string
	Post           []string
	PermissionHost []string
}

// claudeArgs adds the hooks to hooks, as Claude's settings take them, and
// returns the flags of the permission host.
func (q *Questions) claudeArgs(hooks map[string]any) ([]string, error) {
	add := func(event string, argv []string) error {
		if len(argv) == 0 {
			return nil
		}
		if !filepath.IsAbs(argv[0]) {
			return errors.New("a question hook must name its executable by absolute path")
		}
		hooks[event] = append(asList(hooks[event]), map[string]any{
			"matcher": AskTool,
			"hooks":   []any{map[string]string{"type": "command", "command": shellWords(argv)}},
		})
		return nil
	}
	if err := add("PreToolUse", q.Pre); err != nil {
		return nil, err
	}
	if err := add("PostToolUse", q.Post); err != nil {
		return nil, err
	}
	if len(q.PermissionHost) == 0 {
		return nil, nil
	}
	if !filepath.IsAbs(q.PermissionHost[0]) {
		return nil, errors.New("the permission host must name its executable by absolute path")
	}
	config, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		PermissionServer: map[string]any{"type": "stdio", "command": q.PermissionHost[0], "args": q.PermissionHost[1:]},
	}})
	if err != nil {
		return nil, err
	}
	return []string{"--mcp-config", string(config), "--permission-prompt-tool", PermissionTool}, nil
}

func asList(v any) []any {
	list, _ := v.([]any)
	return list
}

// shellWords renders argv as one shell command, each word quoted as needed.
func shellWords(argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = shellQuote(a)
	}
	return strings.Join(words, " ")
}
