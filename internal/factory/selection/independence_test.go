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

// Before the review and the challenge run, independence.json follows the
// run's pins, with every later change: a resume that moves the reviewer to
// the challenger's family writes it again as reduced.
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
	// Together, as resume records them: a Claude reviewer on gpt-5.5 is
	// refused (#93).
	if err := profile.AppendPinChanges(runDir, []profile.PinChange{
		{Key: "roles.reviewer.provider", To: Claude},
		{Key: "roles.reviewer.model", To: "claude-sonnet-5-5"},
	}); err != nil {
		t.Fatal(err)
	}
	if d := read(); d.Status != Reduced || d.Reviewer.CLI != Claude || d.Reviewer.Family != "anthropic" {
		t.Errorf("independence.json after the resume = %+v, want reduced, with the reviewer on claude", d)
	}
}

// A model the run's model list names has the family listed there, which the
// ID alone can't tell; the same model unlisted is of no known family, so the
// review is reduced.
func TestWriteIndependenceTakesTheListedFamily(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		reviewer string // the reviewer's model
		models   map[string][]profile.Model
		family   string
	}{
		{"listed", "house-model", map[string][]profile.Model{Codex: {{ID: "house-model", Family: "openai"}}}, "openai"},
		{"listed without a family", "house-model", map[string][]profile.Model{Codex: {{ID: "house-model"}}}, UnknownFamily},
		{"listed for another provider", "house-model", map[string][]profile.Model{Claude: {{ID: "house-model", Family: "openai"}}}, UnknownFamily},
		{"unlisted", "house-model", nil, UnknownFamily},
		// gpt-5.5's ID tells openai; the listed family wins.
		{"listed against the ID", "gpt-5.5", map[string][]profile.Model{Codex: {{ID: "gpt-5.5", Family: "anthropic"}}}, "anthropic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runDir := t.TempDir()
			roles := map[string]config.RolePin{
				"reviewer":   {Provider: Codex, Model: tc.reviewer},
				"challenger": {Provider: Claude, Model: "claude-opus-5-5"},
			}
			pins := profile.Pins{Roles: roles, Budgets: map[string]int{}, Models: tc.models, Changes: []profile.PinChange{}}
			if err := profile.WritePins(runDir, pins); err != nil {
				t.Fatal(err)
			}
			read, err := profile.ReadPins(runDir)
			if err != nil {
				t.Fatal(err)
			}
			d, err := WriteIndependence(runDir, read)
			if err != nil {
				t.Fatal(err)
			}
			wantStatus := Reduced
			if tc.family == "openai" {
				wantStatus = Independent
			}
			if d.Reviewer.Family != tc.family || d.Status != wantStatus {
				t.Errorf("independence = %s, reviewer family %q; want %s, %q", d.Status, d.Reviewer.Family, wantStatus, tc.family)
			}
		})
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

// J3.8: once a step has run, the review is decided by the role, provider and
// model its agent last started as and on: the challenger's while the review
// it produced stands, the reviewer's once the review runs again as its own
// role. A role recorded and not started yet decides it only while the step
// hasn't run.
func TestWriteIndependenceFollowsTheRolesThatRan(t *testing.T) {
	runDir := t.TempDir()
	pins := profile.Pins{Roles: map[string]config.RolePin{
		"reviewer":   {Provider: Codex, Model: "gpt-5.5"},
		"challenger": {Provider: Claude, Model: "claude-opus-5-5"},
	}, Budgets: map[string]int{}, Changes: []profile.PinChange{
		{Key: profile.StepRoleKey("review/review"), From: "reviewer", To: "challenger"},
	}}
	asChallenger := &model.AgentRun{Role: "challenger", CLI: Claude, Model: "claude-opus-5-5"}
	asReviewer := &model.AgentRun{Role: "reviewer", CLI: Codex, Model: "gpt-5.5"}
	for _, tc := range []struct {
		name    string
		applied int
		ran     *model.AgentRun // the agent review/review last started; nil for none
		status  string
	}{
		{"recorded, not started", 0, nil, Reduced},
		{"started as the challenger", 1, asChallenger, Reduced},
		{"run again as the reviewer", 1, asReviewer, Independent},
		{"recorded again, not started", 0, asReviewer, Independent},
	} {
		if err := stateio.UpdateLifecycle(runDir, func(l *model.Lifecycle) {
			l.PinChangesApplied, l.AgentRuns = tc.applied, nil
			if tc.ran != nil {
				l.AgentRuns = map[string]model.AgentRun{"review/review": *tc.ran}
			}
		}); err != nil {
			t.Fatal(err)
		}
		if d, err := WriteIndependence(runDir, pins); err != nil || d.Status != tc.status {
			t.Errorf("%s: independence = %+v, %v; want %s", tc.name, d, err, tc.status)
		}
	}
}

// J3.8: a resume that moves the reviewer to another family after its review
// ran leaves the review decided by the model that produced it: two reviews of
// one family stay reduced until the review runs again on the new pin. The
// challenger, not run yet, follows its pin.
func TestWriteIndependenceKeepsTheModelsThatRan(t *testing.T) {
	runDir := t.TempDir()
	pins := profile.Pins{Roles: map[string]config.RolePin{
		"reviewer":   {Provider: Claude, Model: "claude-sonnet-5-5"},
		"challenger": {Provider: Claude, Model: "claude-opus-5-5"},
	}, Budgets: map[string]int{}, Changes: []profile.PinChange{
		{Key: "roles.reviewer.provider", From: Claude, To: Codex},
		{Key: "roles.reviewer.model", From: "claude-sonnet-5-5", To: "gpt-5.5"},
	}}
	ran := func(runs map[string]model.AgentRun) Independence {
		t.Helper()
		if err := stateio.UpdateLifecycle(runDir, func(l *model.Lifecycle) { l.AgentRuns = runs }); err != nil {
			t.Fatal(err)
		}
		d, err := WriteIndependence(runDir, pins)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	review := model.AgentRun{Role: "reviewer", CLI: Claude, Model: "claude-sonnet-5-5"}
	d := ran(map[string]model.AgentRun{"review/review": review})
	if d.Status != Reduced || d.Reviewer.CLI != Claude || d.Reviewer.Model == nil || *d.Reviewer.Model != "claude-sonnet-5-5" || strings.Contains(d.Reason, "ran as") {
		t.Errorf("independence after the reviewer moved to codex = %+v; want reduced, decided by the claude review that ran", d)
	}
	d = ran(map[string]model.AgentRun{"review/review": review, "review/challenge": {Role: "challenger", CLI: Claude, Model: "claude-opus-5-5"}})
	if d.Status != Reduced || d.Challenger.Family != "anthropic" {
		t.Errorf("independence with both run on claude = %+v; want reduced", d)
	}
	d = ran(map[string]model.AgentRun{"review/review": {Role: "reviewer", CLI: Codex, Model: "gpt-5.5"}})
	if d.Status != Independent || d.Reviewer.CLI != Codex || d.Challenger.Model == nil || *d.Challenger.Model != "claude-opus-5-5" {
		t.Errorf("independence once the review ran again on codex = %+v; want independent", d)
	}
}
