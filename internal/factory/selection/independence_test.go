package selection

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
)

func TestModelFamily(t *testing.T) {
	for model, want := range map[string]string{
		"":                  UnknownFamily,
		"claude-opus-5-5":   "anthropic",
		"Opus":              "anthropic",
		"sonnet":            "anthropic",
		"haiku-5-5":         "anthropic",
		"fable":             "anthropic",
		"gpt-5.5":           "openai",
		"o3":                "openai",
		"gpt-5.5-codex":     "openai",
		"codex-mini-latest": "openai",
		"chatgpt-4o":        "openai",
		"gemini-3-pro":      "google",
		"omega":             UnknownFamily, // o, but not the o-series
		"llama-4":           UnknownFamily,
	} {
		if got := ModelFamily(model); got != want {
			t.Errorf("ModelFamily(%q) = %s, want %s", model, got, want)
		}
	}
}

// Independence is decided by the model family each side runs, never by the
// CLI: Claude Code and Codex can run models of one family, and a model left
// to the CLI has no family.
func TestIndependenceByModelFamily(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		reviewer, challenger config.RolePin
		status, reason       string
	}{
		{"different families", config.RolePin{Provider: Codex, Model: "gpt-5.5"}, config.RolePin{Provider: Claude, Model: "claude-opus-5-5"},
			Independent, "different model families"},
		{"one family on two CLIs", config.RolePin{Provider: Codex, Model: "claude-sonnet-5-5"}, config.RolePin{Provider: Claude, Model: "opus"},
			Reduced, "reviewer and challenger share the anthropic family"},
		{"a model left to the CLI", config.RolePin{Provider: Codex}, config.RolePin{Provider: Claude, Model: "opus"},
			Reduced, "a model family could not be determined: set the role's model in the profile or the settings"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(SideOf("reviewer", tc.reviewer), SideOf("challenger", tc.challenger))
			if d.Status != tc.status || d.Reason != tc.reason {
				t.Errorf("Decide = %s (%s), want %s (%s)", d.Status, d.Reason, tc.status, tc.reason)
			}
		})
	}
}

// independence.json follows the run's pins, with every later change: a
// resume that moves the reviewer to the challenger's family writes it again
// as reduced.
func TestWriteIndependenceFollowsThePins(t *testing.T) {
	runDir := t.TempDir()
	pins := profile.Pins{Roles: map[string]config.RolePin{
		"reviewer":   {Provider: Codex, Model: "gpt-5.5"},
		"challenger": {Provider: Claude, Model: "claude-opus-5-5"},
	}, Budgets: map[string]int{}, Changes: []profile.PinChange{}}
	if err := profile.WritePins(runDir, pins); err != nil {
		t.Fatal(err)
	}
	read := func() Independence {
		t.Helper()
		p, err := profile.ReadPins(runDir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := WriteIndependence(runDir, p); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(runDir, IndependenceFile))
		if err != nil {
			t.Fatal(err)
		}
		var d Independence
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	model := "gpt-5.5"
	if d := read(); d.Status != Independent || d.Reviewer != (Side{Role: "reviewer", CLI: Codex, Model: d.Reviewer.Model, Family: "openai"}) ||
		d.Reviewer.Model == nil || *d.Reviewer.Model != model || d.Challenger.Family != "anthropic" {
		t.Errorf("independence.json = %+v, want independent: openai reviewer, anthropic challenger", d)
	}
	for _, c := range []profile.PinChange{
		{Key: "roles.reviewer.provider", To: Claude},
		{Key: "roles.reviewer.model", To: "claude-sonnet-5-5"},
	} {
		if err := profile.AppendPinChange(runDir, c); err != nil {
			t.Fatal(err)
		}
	}
	if d := read(); d.Status != Reduced || d.Reviewer.CLI != Claude || d.Reviewer.Family != "anthropic" {
		t.Errorf("independence.json after the resume = %+v, want reduced, with the reviewer on claude", d)
	}
}

// J3.8, J5.3: a reviewer's or challenger's step that resume --role runs as
// another role is decided by that role's pin, and the reason names it: the
// review run as the challenger shares its family. Moved back, its own pin
// decides again; a step of another role, moved, changes nothing.
func TestWriteIndependenceFollowsTheStepRoles(t *testing.T) {
	runDir := t.TempDir()
	pins := profile.Pins{Roles: map[string]config.RolePin{
		"reviewer":   {Provider: Codex, Model: "gpt-5.5"},
		"challenger": {Provider: Claude, Model: "claude-opus-5-5"},
		"verifier":   {Provider: Codex, Model: "gpt-5.5"},
	}, Budgets: map[string]int{}, Changes: []profile.PinChange{}}
	if err := profile.WritePins(runDir, pins); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		change profile.PinChange
		status string
		reason string
	}{
		{profile.PinChange{Key: profile.StepRoleKey("verify"), From: "verifier", To: "challenger"}, Independent, ""},
		{profile.PinChange{Key: profile.StepRoleKey("review/review"), From: "reviewer", To: "challenger"}, Reduced, "the reviewer's step ran as the challenger"},
		{profile.PinChange{Key: profile.StepRoleKey("review/review"), From: "challenger", To: "reviewer"}, Independent, ""},
	} {
		if err := profile.AppendPinChange(runDir, tc.change); err != nil {
			t.Fatal(err)
		}
		p, err := profile.ReadPins(runDir)
		if err != nil {
			t.Fatal(err)
		}
		d, err := WriteIndependence(runDir, p)
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != tc.status || (tc.reason == "" && strings.Contains(d.Reason, "ran as")) || !strings.Contains(d.Reason, tc.reason) {
			t.Errorf("after %s %s -> %s: independence = %+v; want %s, with %q", tc.change.Key, tc.change.From, tc.change.To, d, tc.status, tc.reason)
		}
	}
}

// J3.8: once a substituted role has been applied, the review is decided by
// the role its agent last started as: the challenger while the review it
// produced stands, the reviewer once the review runs again as its own role.
// A role recorded and not started yet decides it until it starts.
func TestWriteIndependenceFollowsTheRolesThatRan(t *testing.T) {
	runDir := t.TempDir()
	pins := profile.Pins{Roles: map[string]config.RolePin{
		"reviewer":   {Provider: Codex, Model: "gpt-5.5"},
		"challenger": {Provider: Claude, Model: "claude-opus-5-5"},
	}, Budgets: map[string]int{}, Changes: []profile.PinChange{
		{Key: profile.StepRoleKey("review/review"), From: "reviewer", To: "challenger"},
	}}
	for _, tc := range []struct {
		name    string
		applied int
		ran     string // the role review/review last started as; "" for none
		status  string
	}{
		{"recorded, not started", 0, "", Reduced},
		{"started as the challenger", 1, "challenger", Reduced},
		{"run again as the reviewer", 1, "reviewer", Independent},
		{"recorded again, not started", 0, "reviewer", Reduced},
	} {
		if err := stateio.UpdateLifecycle(runDir, func(l *model.Lifecycle) {
			l.PinChangesApplied, l.StepRoles = tc.applied, nil
			if tc.ran != "" {
				l.StepRoles = map[string]string{"review/review": tc.ran}
			}
		}); err != nil {
			t.Fatal(err)
		}
		if d, err := WriteIndependence(runDir, pins); err != nil || d.Status != tc.status {
			t.Errorf("%s: independence = %+v, %v; want %s", tc.name, d, err, tc.status)
		}
	}
}
