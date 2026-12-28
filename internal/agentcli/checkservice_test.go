package agentcli

import (
	"slices"
	"strings"
	"testing"
)

// ADR-024: an edit step with the run's check service runs Codex under a
// permission profile that allows the service's socket alone, through the
// network proxy, with no --sandbox flag, with which Codex would ignore the
// profile; with no service it keeps workspace-write. Claude is granted the
// task and exec commands, each followed by its arguments.
func TestCheckServiceArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	socket := "/private/tmp/prodcaptain-501/abc.check.sock"
	input := &BuildArgsInput{Prompt: "work", Context: ContextAutonomousHeadless, CheckSocket: socket}
	args := (&CodexAdapter{}).BuildArgs(input)
	joined := strings.Join(args, "\n")
	if slices.Contains(args, "--sandbox") || !hasFlagValue(args, "--enable", "network_proxy") ||
		!strings.Contains(joined, `unix_sockets={"`+socket+`"="allow"}`) || !strings.Contains(joined, `mode="limited"`) ||
		!hasFlagValue(args, "-c", `default_permissions="`+CodexEditProfile+`"`) || slices.Index(args, "exec") < slices.Index(args, "--enable") {
		t.Errorf("Codex with the check service: %q; want the permission profile before exec, and no --sandbox", args)
	}
	input.CheckSocket = ""
	if args := (&CodexAdapter{}).BuildArgs(input); !hasFlagValue(args, "--sandbox", "workspace-write") || slices.Contains(args, "--enable") {
		t.Errorf("Codex with no check service: %q; want workspace-write", args)
	}

	exe := "/opt/prodcaptain/bin/prodcaptain"
	claude := (&ClaudeAdapter{}).BuildArgs(&BuildArgsInput{Prompt: "work", Context: ContextAutonomousHeadless, RunnerCommands: []RunnerCommand{
		{Kind: RunnerCommandCheck, Executable: exe}, {Kind: RunnerCommandTask, Executable: exe}, {Kind: RunnerCommandExec, Executable: exe}}})
	joined = strings.Join(claude, "\n")
	for _, rule := range []string{"Bash(" + exe + " check:*)", "Bash(" + exe + " task:*)", "Bash(" + exe + " exec:*)"} {
		if !strings.Contains(joined, rule) {
			t.Errorf("Claude's arguments lack %s: %q", rule, claude)
		}
	}
}
