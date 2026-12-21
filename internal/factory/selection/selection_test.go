package selection

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/config"
	engine "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/profile"
)

// statusStub answers the sign-in status commands, and records each call.
type statusStub struct {
	exit   int
	stdout string
	err    error
	calls  []string
	envs   [][]string
}

func (s *statusStub) run(_ context.Context, env []string, name string, args ...string) (int, string, string, error) {
	s.calls = append(s.calls, name+" "+strings.Join(args, " "))
	s.envs = append(s.envs, env)
	return s.exit, s.stdout, "", s.err
}

const (
	claudeSubscription = `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}`
	claudeAPIKey       = `{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","apiKeySource":"ANTHROPIC_API_KEY"}`
	codexSubscription  = "Logged in using ChatGPT\n"
)

// TestBillingRefusesAPIKey: a launch is refused while any API-billing
// variable is set, even to an empty value, unless billing.allow_api_billing
// is set. The provider must then report a sign-in: a subscription, or with
// billing.allow_api_billing any sign-in (P9).
func TestBillingRefusesAPIKey(t *testing.T) {
	base := []string{"PATH=/usr/bin:/bin", "HOME=/home/op"}
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_VERTEX", "ANTHROPIC_PROFILE", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN",
	} {
		for _, provider := range []string{Claude, Codex} {
			for _, value := range []string{"", "sk-test"} {
				env := append(slices.Clone(base), name+"="+value)
				t.Run(fmt.Sprintf("%s %s=%q refused", provider, name, value), func(t *testing.T) {
					stub := &statusStub{stdout: claudeSubscription}
					_, err := CheckBilling(context.Background(), provider, env, false, stub.run)
					var be *BillingError
					if !errors.As(err, &be) || !strings.Contains(be.Reason, name) || !strings.Contains(be.Next, "allow_api_billing") {
						t.Fatalf("CheckBilling = %v, want a BillingError naming %s and allow_api_billing", err, name)
					}
					if len(stub.calls) != 0 {
						t.Errorf("a refused launch ran %v", stub.calls)
					}
				})
				t.Run(fmt.Sprintf("%s %s=%q allowed", provider, name, value), func(t *testing.T) {
					// Each provider's own API-key sign-in, as its status reports it.
					stub := &statusStub{stdout: map[string]string{Claude: claudeAPIKey, Codex: "Logged in using an API key - sk-***\n"}[provider]}
					drop, err := CheckBilling(context.Background(), provider, env, true, stub.run)
					if err != nil {
						t.Fatalf("CheckBilling with allow_api_billing = %v", err)
					}
					// Its own provider's status decided it, in the environment the
					// agent gets.
					if len(stub.calls) != 1 || !strings.HasPrefix(stub.calls[0], provider+" ") || !slices.Contains(stub.envs[0], name+"="+value) {
						t.Errorf("status calls = %v with %v, want one of %s with %s", stub.calls, stub.envs, provider, name)
					}
					if slices.Contains(drop, name) {
						t.Errorf("allowed API billing still drops %s: %v", name, drop)
					}
				})
			}
		}
	}

	for _, tc := range []struct {
		name, provider string
		stub           statusStub
		refused        string // in the reason; "" passes
		refusedAPI     string // the same, with billing.allow_api_billing
	}{
		{"claude subscription", Claude, statusStub{stdout: claudeSubscription}, "", ""},
		{"claude API key sign-in", Claude, statusStub{stdout: claudeAPIKey}, "authMethod api_key", ""},
		{"claude cloud provider", Claude, statusStub{stdout: `{"loggedIn":true,"authMethod":"third_party","apiProvider":"bedrock"}`}, "authMethod third_party", ""},
		{"claude signed out", Claude, statusStub{exit: 1, stdout: `{"loggedIn":false,"authMethod":"none"}`}, "not signed in", "not signed in"},
		{"claude signed out, exit 0", Claude, statusStub{stdout: `{"loggedIn":false,"authMethod":"none"}`}, "not signed in", "not signed in"},
		{"claude status failed with subscription output", Claude, statusStub{exit: 1, stdout: claudeSubscription}, "exited 1", "exited 1"},
		{"claude signed out with a subscription's authMethod", Claude, statusStub{stdout: `{"loggedIn":false,"authMethod":"claude.ai"}`}, "not signed in", "not signed in"},
		{"claude status without loggedIn", Claude, statusStub{stdout: `{"authMethod":"claude.ai"}`}, "says loggedIn", "says loggedIn"},
		{"claude status with a null loggedIn", Claude, statusStub{stdout: `{"loggedIn":null,"authMethod":"claude.ai"}`}, "says loggedIn", "says loggedIn"},
		{"claude status not JSON", Claude, statusStub{exit: 1, stdout: "error: unknown command\n"}, "without a status document", "without a status document"},
		{"codex ChatGPT", Codex, statusStub{stdout: codexSubscription}, "", ""},
		{"codex API key", Codex, statusStub{stdout: "Logged in using an API key - sk-***\n"}, "not signed in with ChatGPT", ""},
		{"codex signed out", Codex, statusStub{exit: 1, stdout: "Not logged in\n"}, "exited 1", "exited 1"},
		{"codex status unknown command", Codex, statusStub{exit: 2, stdout: "error: unrecognized subcommand 'login'\n"}, "without a sign-in state", "without a sign-in state"},
	} {
		for allow, refused := range map[bool]string{false: tc.refused, true: tc.refusedAPI} {
			t.Run(fmt.Sprintf("%s, API billing allowed %v", tc.name, allow), func(t *testing.T) {
				stub := tc.stub
				env := append(slices.Clone(base), "GH_TOKEN=gho_x")
				drop, err := CheckBilling(context.Background(), tc.provider, env, allow, stub.run)
				if refused == "" {
					if err != nil {
						t.Fatalf("CheckBilling = %v, want a pass", err)
					}
					if !slices.Contains(drop, "GH_TOKEN") {
						t.Errorf("drop = %v, want GH_TOKEN", drop)
					}
				} else {
					var be *BillingError
					if !errors.As(err, &be) || !strings.Contains(be.Reason, refused) {
						t.Fatalf("CheckBilling = %v, want a BillingError with %q", err, refused)
					}
				}
				want := map[string]string{Claude: "claude auth status", Codex: "codex login status"}[tc.provider]
				if len(stub.calls) != 1 || stub.calls[0] != want {
					t.Fatalf("status calls = %v, want [%s]", stub.calls, want)
				}
				if slices.ContainsFunc(stub.envs[0], func(e string) bool { return strings.HasPrefix(e, "GH_TOKEN=") }) {
					t.Errorf("the status command got GH_TOKEN: %v", stub.envs[0])
				}
			})
		}
	}

	t.Run("status command that can't run", func(t *testing.T) {
		stub := &statusStub{err: errors.New("exec: claude: not found")}
		if _, err := CheckBilling(context.Background(), Claude, base, false, stub.run); err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("CheckBilling = %v, want the run error", err)
		}
	})
	t.Run("unknown provider", func(t *testing.T) {
		if _, err := CheckBilling(context.Background(), "copilot", base, false, (&statusStub{}).run); err == nil {
			t.Fatal("CheckBilling passed an unknown provider")
		}
	})
}

// recordingRunner is the engine's process runner, recording each agent
// launch instead of starting a CLI.
type recordingRunner struct{ agents []engine.AgentProcessOptions }

func (r *recordingRunner) RunShell(string, bool, string) (engine.ProcessResult, error) {
	return engine.ProcessResult{}, nil
}

func (r *recordingRunner) RunScript(string, []byte, bool, string) (engine.ProcessResult, error) {
	return engine.ProcessResult{}, nil
}

func (r *recordingRunner) RunAgent(o *engine.AgentProcessOptions) (engine.ProcessResult, error) {
	r.agents = append(r.agents, *o)
	return engine.ProcessResult{Stdout: `{"type":"result","result":"done"}` + "\n"}, nil
}

type quietLog struct{}

func (quietLog) Println(...any)        {}
func (quietLog) Printf(string, ...any) {}
func (quietLog) Errorf(string, ...any) {}

// TestAgentEnvCleaned: an agent's environment carries no GitHub token, no
// API-billing variable, no enclosing Claude Code session marker and no
// sign-in folder variable, so account 1 is the CLI's default sign-in (P6).
func TestAgentEnvCleaned(t *testing.T) {
	env := []string{
		"PATH=/usr/bin:/bin", "HOME=/home/op", "LANG=C", "BASH_DEFAULT_TIMEOUT_MS=5",
		"GH_TOKEN=gho_x", "GITHUB_TOKEN=ghp_x",
		"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=a", "CLAUDE_CODE_OAUTH_TOKEN=o", "CLAUDE_CODE_USE_BEDROCK=1",
		"ANTHROPIC_PROFILE=p", "OPENAI_API_KEY=k", "CODEX_API_KEY=k", "CODEX_ACCESS_TOKEN=t", "CODEX_SQLITE_HOME=/tmp/s",
		"CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CODE_SESSION_ID=s",
		"CLAUDE_CONFIG_DIR=/home/op/.claude", "CODEX_HOME=/home/op/.codex",
	}
	kept := []string{"PATH=/usr/bin:/bin", "HOME=/home/op", "LANG=C", "BASH_DEFAULT_TIMEOUT_MS=5"}
	if got := CleanEnv(env, false); !slices.Equal(got, kept) {
		t.Fatalf("CleanEnv = %v, want %v", got, kept)
	}
	billing := []string{"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=a", "CLAUDE_CODE_OAUTH_TOKEN=o", "CLAUDE_CODE_USE_BEDROCK=1",
		"ANTHROPIC_PROFILE=p", "OPENAI_API_KEY=k", "CODEX_API_KEY=k", "CODEX_ACCESS_TOKEN=t"}
	if got := CleanEnv(env, true); !slices.Equal(got, append(slices.Clone(kept[:4]), billing...)) {
		t.Fatalf("CleanEnv keeping billing = %v", got)
	}

	// Through the engine: the drop list reaches the launch, and the
	// environment the agent gets has none of the variables.
	t.Setenv("HOME", t.TempDir())
	driverEnv := []string{"GH_TOKEN=gho_x", "GITHUB_TOKEN=ghp_x", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CONFIG_DIR=/elsewhere", "PATH=/usr/bin"}
	stub := &statusStub{stdout: claudeSubscription}
	runner := &recordingRunner{}
	ctx := model.NewRootContext(&model.RootContextOptions{
		Params: map[string]string{}, WorkflowFile: "test.yaml",
		AutonomousPermissionMode: string(EditPermissionMode),
		AgentLaunch:              Launch(false, func() []string { return driverEnv }, stub.run, nil),
	})
	step := model.Step{ID: "implement", CLI: Claude, Mode: model.ModeAutonomous, Session: model.SessionNew, Prompt: "implement"}
	outcome, err := engine.ExecuteAgentStep(&step, ctx, runner, quietLog{})
	if err != nil || outcome != engine.OutcomeSuccess {
		t.Fatalf("ExecuteAgentStep = %q, %v", outcome, err)
	}
	if len(runner.agents) != 1 {
		t.Fatalf("agent launches = %d, want 1", len(runner.agents))
	}
	launch := runner.agents[0]
	// The environment the agent gets is the driver's, less DropEnv, plus Env.
	got := engine.BuildAgentEnvironment(driverEnv, launch.DropEnv, launch.Env)
	if !slices.Contains(got, "PATH=/usr/bin") {
		t.Errorf("the agent's environment = %v, want PATH kept", got)
	}
	for _, entry := range got {
		name, _, _ := strings.Cut(entry, "=")
		if slices.Contains([]string{"GH_TOKEN", "GITHUB_TOKEN", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CONFIG_DIR"}, name) {
			t.Errorf("the agent's environment has %s", entry)
		}
	}
	if mode := argAfter(launch.Args, "--permission-mode"); mode != "acceptEdits" {
		t.Errorf("edit role --permission-mode = %q, want acceptEdits: %v", mode, launch.Args)
	}
}

func TestBillingRefusalStopsTheLaunch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stub := &statusStub{stdout: claudeSubscription}
	runner := &recordingRunner{}
	ctx := model.NewRootContext(&model.RootContextOptions{
		Params: map[string]string{}, WorkflowFile: "test.yaml",
		AgentLaunch: Launch(false, func() []string { return []string{"ANTHROPIC_API_KEY="} }, stub.run, nil),
	})
	step := model.Step{ID: "implement", CLI: Claude, Mode: model.ModeAutonomous, Session: model.SessionNew, Prompt: "implement"}
	outcome, err := engine.ExecuteAgentStep(&step, ctx, runner, quietLog{})
	if err != nil || outcome != engine.OutcomeFailed {
		t.Fatalf("ExecuteAgentStep = %q, %v; want failed", outcome, err)
	}
	if len(runner.agents) != 0 {
		t.Fatalf("a refused launch started the agent: %v", runner.agents[0].Args)
	}
}

// providerStatus answers each provider's sign-in status command with its own
// answer, and records each call.
type providerStatus struct {
	answers map[string]statusStub
	calls   []string
}

func (s *providerStatus) run(_ context.Context, _ []string, name string, args ...string) (int, string, string, error) {
	s.calls = append(s.calls, name+" "+strings.Join(args, " "))
	a := s.answers[name]
	return a.exit, a.stdout, "", a.err
}

// TestBillingPerRole: P9. Before every agent launch, for every role, the
// billing check runs on the provider the run's pins give that role, with each
// later change applied: a role moved to another provider on resume is checked,
// and launched, on that one. A refused check stops that role's launch only.
func TestBillingPerRole(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	pins := profile.NewPins(profile.Defaults(), []byte(`{"id": "p"}`))
	roles := slices.Sorted(maps.Keys(pins.Roles))
	signedIn := map[string]statusStub{Claude: {stdout: claudeSubscription}, Codex: {stdout: codexSubscription}}
	statusOf := map[string]string{Claude: "claude auth status", Codex: "codex login status"}

	// launchAll runs one agent step as each role, and returns which roles
	// launched, and the status commands run, in order.
	launchAll := func(t *testing.T, pins profile.Pins, answers map[string]statusStub) (launched map[string]bool, calls []string) {
		t.Helper()
		cfg, err := config.FromPins(pins.Effective().Roles)
		if err != nil {
			t.Fatal(err)
		}
		stub := &providerStatus{answers: answers}
		launched = map[string]bool{}
		for _, role := range roles {
			runner := &recordingRunner{}
			ctx := model.NewRootContext(&model.RootContextOptions{
				Params: map[string]string{}, WorkflowFile: "test.yaml", ProfileStore: cfg,
				AutonomousPermissionMode: string(EditPermissionMode),
				AgentLaunch:              Launch(false, func() []string { return []string{"PATH=/usr/bin:/bin"} }, stub.run, nil),
			})
			step := model.Step{ID: role, Agent: role, Mode: model.ModeAutonomous, Session: model.SessionNew, Prompt: "p"}
			_, _ = engine.ExecuteAgentStep(&step, ctx, runner, quietLog{})
			if len(runner.agents) > 1 {
				t.Fatalf("%s launched %d agents", role, len(runner.agents))
			}
			if len(runner.agents) == 1 {
				launched[role] = true
				// Codex runs as `codex exec`; Claude has no exec.
				want := pins.Effective().Roles[role].Provider
				if got := map[bool]string{true: Codex, false: Claude}[slices.Contains(runner.agents[0].Args, "exec")]; got != want {
					t.Errorf("%s launched %s, want %s: %v", role, got, want, runner.agents[0].Args)
				}
			}
		}
		return launched, stub.calls
	}
	wantChecks := func(t *testing.T, pins profile.Pins, calls []string) {
		t.Helper()
		var want []string
		for _, role := range roles {
			want = append(want, statusOf[pins.Effective().Roles[role].Provider])
		}
		if !slices.Equal(calls, want) {
			t.Errorf("billing checks %q; want one before each launch, on its role's provider: %q", calls, want)
		}
	}

	launched, calls := launchAll(t, pins, signedIn)
	wantChecks(t, pins, calls)
	if len(launched) != len(roles) || !slices.Contains(roles, "reviewer") {
		t.Fatalf("launched %v; want every role of %v", launched, roles)
	}

	// The reviewer moved to Claude on resume is checked on Claude.
	moved := pins
	moved.Changes = []profile.PinChange{{Key: "roles.reviewer.provider", From: Codex, To: Claude}}
	launched, calls = launchAll(t, moved, signedIn)
	wantChecks(t, moved, calls)
	if len(launched) != len(roles) {
		t.Fatalf("launched %v after the move; want every role", launched)
	}

	// Codex signed in with an API key: only the Codex role is refused, after
	// its own check.
	apiKey := map[string]statusStub{Claude: {stdout: claudeSubscription}, Codex: {stdout: "Logged in using an API key - sk-***\n"}}
	launched, calls = launchAll(t, pins, apiKey)
	wantChecks(t, pins, calls)
	for _, role := range roles {
		if refused := pins.Roles[role].Provider == Codex; launched[role] == refused {
			t.Errorf("%s on %s launched = %v; want refused only on Codex", role, pins.Roles[role].Provider, launched[role])
		}
	}
}

// TestEditRolesUseEditArguments: Claude edits with acceptEdits, and Codex in
// the workspace-write sandbox.
func TestEditRolesUseEditArguments(t *testing.T) {
	for provider, want := range map[string][2]string{Claude: {"--permission-mode", "acceptEdits"}, Codex: {"--sandbox", "workspace-write"}} {
		adapter, err := agentcli.Get(provider)
		if err != nil {
			t.Fatal(err)
		}
		args, err := agentcli.BuildInvocationArgs(adapter, &agentcli.BuildArgsInput{
			Prompt: "p", SessionID: "0b9d7a4e-8c1f-4d3a-9e2b-6f5c4d3b2a10", Context: agentcli.ContextAutonomousHeadless,
			PermissionMode: EditPermissionMode,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := argAfter(args, want[0]); got != want[1] {
			t.Errorf("%s %s = %q, want %q: %v", provider, want[0], got, want[1], args)
		}
	}
}

func TestRoleResolvesFromPins(t *testing.T) {
	pins := profile.Pins{Roles: map[string]config.RolePin{
		"implementer": {Provider: Claude, Model: "opus"},
		"reviewer":    {Provider: Codex},
	}}
	pins.Changes = []profile.PinChange{{Key: "roles.implementer.model", To: "sonnet"}}
	if pin, err := Role(pins, "implementer"); err != nil || pin.Provider != Claude || pin.Model != "sonnet" {
		t.Fatalf("Role(implementer) = %+v, %v; want claude with the changed model", pin, err)
	}
	if _, err := Role(pins, "designer"); err == nil || !strings.Contains(err.Error(), "implementer, reviewer") {
		t.Fatalf("Role(designer) = %v, want an error naming the pinned roles", err)
	}
}

func TestAllowsAPIBilling(t *testing.T) {
	for _, tc := range []struct {
		doc  string
		want bool
	}{
		{`{"id":"p"}`, false},
		{`{"id":"p","billing":{}}`, false},
		{`{"id":"p","billing":{"allow_api_billing":false}}`, false},
		{`{"id":"p","billing":{"allow_api_billing":true}}`, true},
	} {
		if got, err := AllowsAPIBilling(&profile.Profile{Doc: []byte(tc.doc)}); err != nil || got != tc.want {
			t.Errorf("AllowsAPIBilling(%s) = %v, %v; want %v", tc.doc, got, err, tc.want)
		}
	}
	if got, err := AllowsAPIBilling(nil); err != nil || got {
		t.Errorf("AllowsAPIBilling(nil) = %v, %v", got, err)
	}
}

func argAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}
