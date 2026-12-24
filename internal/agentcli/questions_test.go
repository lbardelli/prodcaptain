package agentcli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// ADR-019: a headless Claude step that asks in the box runs with its
// question tool's PreToolUse hook in its settings, and a permission host for
// its permission prompts; a terminal step gets the PostToolUse hook that
// records the answers given there. Both go beside the completion hook.
func TestClaudeArgsWithQuestions(t *testing.T) {
	adapter := &ClaudeAdapter{}
	args := adapter.BuildArgs(&BuildArgsInput{
		Prompt: "ask", SessionID: "s-1", Context: ContextAutonomousHeadless,
		Questions: &Questions{
			Pre:            []string{"/opt/oldfactory/prodcaptain", "internal", "ask-hook", "pre", "/runs/r 1", "assess"},
			PermissionHost: []string{"/opt/oldfactory/prodcaptain", "internal", "permission-host"},
		},
	})
	settings := args[slices.Index(args, "--settings")+1]
	var s struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct{ Type, Command string }
		}
	}
	if err := json.Unmarshal([]byte(settings), &s); err != nil {
		t.Fatalf("settings %s: %v", settings, err)
	}
	pre := s.Hooks["PreToolUse"]
	if len(pre) != 1 || pre[0].Matcher != AskTool || pre[0].Hooks[0].Command != `/opt/oldfactory/prodcaptain internal ask-hook pre '/runs/r 1' assess` {
		t.Fatalf("PreToolUse = %+v; want the question tool's hook, its arguments quoted", pre)
	}
	if _, ok := s.Hooks["PostToolUse"]; ok {
		t.Errorf("a box step got a PostToolUse hook: %s", settings)
	}
	i := slices.Index(args, "--mcp-config")
	if i < 0 || !strings.Contains(args[i+1], `"command":"/opt/oldfactory/prodcaptain"`) || !strings.Contains(args[i+1], `"args":["internal","permission-host"]`) {
		t.Fatalf("args = %q; want the permission host's MCP server", args)
	}
	if j := slices.Index(args, "--permission-prompt-tool"); j < 0 || args[j+1] != PermissionTool {
		t.Fatalf("args = %q; want the host as the permission prompt tool", args)
	}
	if args[len(args)-2] != "--" || args[len(args)-1] != "ask" {
		t.Fatalf("args = %q; want the prompt last", args)
	}

	terminal := adapter.BuildArgs(&BuildArgsInput{
		Prompt: "ask", SessionID: "s-1", Context: ContextInteractive,
		Questions: &Questions{Post: []string{"/opt/oldfactory/prodcaptain", "internal", "ask-hook", "post", "/runs/r", "assess"}},
	})
	if settings := terminal[slices.Index(terminal, "--settings")+1]; !strings.Contains(settings, `"PostToolUse"`) || strings.Contains(settings, `"PreToolUse"`) || slices.Contains(terminal, "--mcp-config") {
		t.Fatalf("terminal args = %q; want only the PostToolUse hook", terminal)
	}
	if relative := adapter.BuildArgs(&BuildArgsInput{Prompt: "ask", Context: ContextAutonomousHeadless, Questions: &Questions{Pre: []string{"prodcaptain", "internal"}}}); slices.Contains(relative, "--settings") {
		t.Fatalf("a hook with a relative executable was given: %q", relative)
	}
}

// A turn the PreToolUse hook deferred ends with stop_reason tool_deferred
// and the deferred call, which ParseClaudeResult returns.
func TestClaudeResultDeferredQuestion(t *testing.T) {
	stdout := `{"type":"result","subtype":"success","is_error":false,"stop_reason":"tool_deferred","session_id":"s-1",` +
		`"deferred_tool_use":{"id":"toolu_1","name":"AskUserQuestion","input":{"questions":[{"question":"Who?","options":[{"label":"A"}]}]}}}` + "\n"
	r, err := ParseClaudeResult(stdout)
	if err != nil || r.Failed() || r.StopReason != "tool_deferred" || r.Deferred == nil || r.Deferred.ID != "toolu_1" || r.Deferred.Name != AskTool ||
		!strings.Contains(string(r.Deferred.Input), `"question":"Who?"`) {
		t.Fatalf("ParseClaudeResult = %+v, %v; want the deferred question", r, err)
	}
	if r, _ := ParseClaudeResult(`{"type":"result","subtype":"success","stop_reason":"end_turn","result":"done"}` + "\n"); r.Deferred != nil {
		t.Fatalf("a finished turn has a deferred call: %+v", r.Deferred)
	}
}

// The permission host answers MCP's handshake and lists its one tool, and
// denies every permission prompt: no permission question is answered for the
// operator, and permissions don't grow.
func TestPermissionHostDeniesEveryPrompt(t *testing.T) {
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"permission","arguments":{"tool_name":"Bash","input":{"command":"rm -rf /"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/list"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := ServePermissionHost(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	var replies []map[string]any
	for sc := bufio.NewScanner(&out); sc.Scan(); {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("reply %q: %v", sc.Text(), err)
		}
		replies = append(replies, m)
	}
	if len(replies) != 4 {
		t.Fatalf("%d replies; want one a request, none for the notification: %v", len(replies), replies)
	}
	text := func(r map[string]any) string { b, _ := json.Marshal(r); return string(b) }
	if s := text(replies[0]); !strings.Contains(s, `"protocolVersion":"2025-06-18"`) || !strings.Contains(s, `"tools"`) {
		t.Errorf("initialize = %s", s)
	}
	if s := text(replies[1]); !strings.Contains(s, `"name":"permission"`) {
		t.Errorf("tools/list = %s", s)
	}
	if s := text(replies[2]); !strings.Contains(s, `\"behavior\":\"deny\"`) || strings.Contains(s, "allow") {
		t.Errorf("tools/call = %s; want a deny", s)
	}
	if s := text(replies[3]); !strings.Contains(s, `-32601`) {
		t.Errorf("an unknown method = %s; want method not found", s)
	}
}

// What the Run screen says the agent is doing, from each kind of event.
func TestDescribeActivity(t *testing.T) {
	for summary, want := range map[string]string{
		"tool_use: Read": "Reading the project", "tool_use: Edit": "Editing files", "tool_use: Bash": "Running a command",
		"subagent tool_use: Grep": "Reading the project", "tool_use: AskUserQuestion": "Writing a question for you",
		"tool_use: mcp__x__y": "Using a tool", "thinking": "Thinking", "session started": "Starting",
		"item.started: command_execution": "Running a command", "item.started: file_change": "Editing files",
	} {
		if got, ok := DescribeActivity(summary); !ok || got != want {
			t.Errorf("DescribeActivity(%q) = %q, %v; want %q", summary, got, ok, want)
		}
	}
	for _, summary := range []string{"tool_result", "turn finished", "item.completed: agent_message"} {
		if got, ok := DescribeActivity(summary); ok {
			t.Errorf("DescribeActivity(%q) = %q; want nothing new", summary, got)
		}
	}
}
