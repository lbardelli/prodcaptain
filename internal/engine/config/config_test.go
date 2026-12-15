package config

import (
	"strings"
	"testing"
)

// A pinned role resolves to its pin under its own name: AR mapped "reviewer"
// to another agent, so it is one of the roles here (E11).
func TestFromPinsResolvesEachRoleToItsPin(t *testing.T) {
	pins := map[string]RolePin{
		"reviewer":   {Provider: "codex", Model: "gpt-5.2", Effort: "xhigh"},
		"challenger": {Provider: "claude"},
	}
	cfg, err := FromPins(pins)
	if err != nil {
		t.Fatal(err)
	}
	for role, pin := range pins {
		got, err := cfg.Resolve(role)
		if err != nil {
			t.Fatal(err)
		}
		if want := (ResolvedAgent{DefaultMode: "autonomous", CLI: pin.Provider, Model: pin.Model, Effort: pin.Effort}); *got != want {
			t.Errorf("%s = %+v, want %+v", role, *got, want)
		}
	}
	if _, err := cfg.Resolve("lead"); err == nil {
		t.Error("a role without a pin resolved")
	}
}

func TestFromPinsRefusesPinNoAgentCanRun(t *testing.T) {
	for want, roles := range map[string]map[string]RolePin{
		"no name":              {"": {Provider: "claude"}},
		"invalid provider":     {"author": {Provider: "copilot"}},
		`provider ""`:          {"author": {Model: "opus"}},
		`invalid effort "max"`: {"author": {Provider: "claude", Effort: "max"}},
	} {
		if _, err := FromPins(roles); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("FromPins(%v) error = %v, want %q", roles, err, want)
		}
	}
}

func TestResolve_ChildOverridesOneField(t *testing.T) {
	cfg := &Config{
		ActiveAgents: map[string]*Agent{
			"parent": {
				DefaultMode:  "interactive",
				CLI:          "claude",
				Model:        "opus",
				Effort:       "high",
				SystemPrompt: "be helpful",
			},
			"child": {
				Extends: "parent",
				Model:   "sonnet",
			},
		},
	}

	rp, err := cfg.Resolve("child")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rp.DefaultMode != "interactive" {
		t.Fatalf("expected inherited default_mode 'interactive', got %q", rp.DefaultMode)
	}
	if rp.CLI != "claude" {
		t.Fatalf("expected inherited cli 'claude', got %q", rp.CLI)
	}
	if rp.Model != "sonnet" {
		t.Fatalf("expected overridden model 'sonnet', got %q", rp.Model)
	}
	if rp.Effort != "high" {
		t.Fatalf("expected inherited effort 'high', got %q", rp.Effort)
	}
	if rp.SystemPrompt != "be helpful" {
		t.Fatalf("expected inherited system_prompt 'be helpful', got %q", rp.SystemPrompt)
	}
}

func TestResolve_EffortUnsetAfterMerge(t *testing.T) {
	cfg := &Config{
		ActiveAgents: map[string]*Agent{
			"parent": {
				DefaultMode: "autonomous",
				CLI:         "claude",
			},
			"child": {
				Extends: "parent",
			},
		},
	}

	rp, err := cfg.Resolve("child")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rp.Effort != "" {
		t.Fatalf("expected effort to be empty, got %q", rp.Effort)
	}
}

func TestResolve_SystemPromptInherited(t *testing.T) {
	cfg := &Config{
		ActiveAgents: map[string]*Agent{
			"parent": {
				DefaultMode:  "interactive",
				CLI:          "claude",
				SystemPrompt: "inherited prompt",
			},
			"child": {
				Extends: "parent",
			},
		},
	}

	rp, err := cfg.Resolve("child")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rp.SystemPrompt != "inherited prompt" {
		t.Fatalf("expected inherited system_prompt, got %q", rp.SystemPrompt)
	}
}

func TestResolve_MultiLevelInheritance(t *testing.T) {
	cfg := &Config{
		ActiveAgents: map[string]*Agent{
			"a": {
				DefaultMode: "autonomous",
				CLI:         "codex",
			},
			"b": {
				Extends: "a",
				Model:   "o3",
			},
			"c": {
				Extends: "b",
				Effort:  "low",
			},
		},
	}

	rp, err := cfg.Resolve("c")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rp.DefaultMode != "autonomous" {
		t.Fatalf("expected default_mode from A, got %q", rp.DefaultMode)
	}
	if rp.CLI != "codex" {
		t.Fatalf("expected cli from A, got %q", rp.CLI)
	}
	if rp.Model != "o3" {
		t.Fatalf("expected model from B, got %q", rp.Model)
	}
	if rp.Effort != "low" {
		t.Fatalf("expected effort from C, got %q", rp.Effort)
	}
}

func TestResolve_AgentNotFound(t *testing.T) {
	cfg := &Config{
		ActiveAgents: map[string]*Agent{},
	}

	_, err := cfg.Resolve("missing")
	if err == nil {
		t.Fatal("expected error for missing agent")
	}
	if !strings.Contains(err.Error(), "not pinned for this run") {
		t.Fatalf("expected 'not pinned' error, got: %v", err)
	}
}

func TestResolve_CycleInResolve(t *testing.T) {
	cfg := &Config{
		ActiveAgents: map[string]*Agent{
			"a": {Extends: "b"},
			"b": {Extends: "a"},
		},
	}

	_, err := cfg.Resolve("a")
	if err == nil {
		t.Fatal("expected cycle error")
	}
	if !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got: %v", err)
	}
}
