package app

import (
	"encoding/json"
	"strings"
	"testing"

	"prodcaptain/internal/factory/publish"
)

// #260: `prodcaptain plan check` checks a plan's production criteria as
// design.plan does, before the operator accepts it: a plan whose requirements
// that don't apply are listed as "Not applicable — <requirement>: <reason>"
// passes; one that lists them as bare bullets fails with the kind
// plan_invalid, naming each line, and its next action, writing them in that
// form, clears the refusal.
func TestPlanCheckCommand(t *testing.T) {
	dir := t.TempDir()
	head := "---\ncontract_manifest: none\n---\n# Plan\n\n## Phase 1\n\n#### Production criteria:\n" +
		"- [ ] **P1 (latency).** Threshold: 1 s. Verification: a test. Owner: operator. Timing: PR checks.\n"
	bare := head + "- Reliability: availability (no service).\n- Not applicable.\n"
	listed := head + "- Not applicable — Reliability: availability: the product runs no service.\n"
	writeFiles(t, dir, map[string]string{"docs/plans/bare.md": bare, "docs/plans/listed.md": listed})

	code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, "plan", "check", "docs/plans/bare.md", "--json")
	d := decode(t, stdout)
	if code == 0 || d.Error == nil || d.Error.Kind != KindPlanInvalid ||
		!strings.Contains(d.Error.Message, `line 10: production criterion "Reliability: availability (no service)." has no **P<n>`) ||
		!strings.Contains(d.Error.Message, `line 11: "Not applicable." doesn't name a requirement and its reason`) ||
		!strings.Contains(d.Error.Next, "Not applicable — <requirement>: <reason>") {
		t.Errorf("plan check of bare bullets = %d %s; want %s naming lines 10 and 11, with the Not applicable form as its fix", code, stdout, KindPlanInvalid)
	}
	code, stdout, _ = invoke(t, "darwin", "arm64", nil, dir, "plan", "check", "docs/plans/missing.md", "--json")
	if d := decode(t, stdout); code == 0 || d.Error == nil || d.Error.Kind != KindPlanInvalid || !strings.Contains(d.Error.Message, "there is no plan at docs/plans/missing.md") {
		t.Errorf("plan check of a missing plan = %d %s", code, stdout)
	}

	// The next action: write the requirements in the form it names, then the
	// check passes.
	if code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, "plan", "check", "docs/plans/listed.md"); code != 0 ||
		!strings.Contains(stdout, "the plan at docs/plans/listed.md passes the production criteria check") {
		t.Errorf("plan check of listed requirements = %d %q; want it to pass", code, stdout)
	}
	writeFiles(t, dir, map[string]string{"docs/plans/bare.md": listed})
	if code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, "plan", "check", "docs/plans/bare.md", "--json"); code != 0 {
		t.Errorf("plan check after the fix = %d %s", code, stdout)
	}

	// #329: with --brief, the plan must carry the feature brief's check plan
	// in its Check plan section; copying the line, as the fix says, clears
	// the refusal.
	entry := publish.CheckPlan{ID: "T1", Criterion: "It works.", Check: "go-test", Outstanding: []string{}}
	brief, err := json.Marshal(map[string]any{"slug": "s", "check_plan": []publish.CheckPlan{entry}})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"docs/plans/s.brief.json": string(brief)})
	code, stdout, _ = invoke(t, "darwin", "arm64", nil, dir, "plan", "check", "docs/plans/listed.md", "--brief", "docs/plans/s.brief.json", "--json")
	if d := decode(t, stdout); code == 0 || d.Error == nil || d.Error.Kind != KindPlanInvalid ||
		!strings.Contains(d.Error.Message, "the Check plan section lacks T1 of the brief") || !strings.Contains(d.Error.Next, "## Check plan section of docs/plans/listed.md") {
		t.Errorf("plan check of a plan without the brief's check plan = %d %s; want %s naming T1", code, stdout, KindPlanInvalid)
	}
	writeFiles(t, dir, map[string]string{"docs/plans/listed.md": listed + "\n## Check plan\n\n- " + entry.Line() + "\n"})
	if code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, "plan", "check", "docs/plans/listed.md", "--brief=docs/plans/s.brief.json"); code != 0 ||
		!strings.Contains(stdout, "carries the check plan of docs/plans/s.brief.json") {
		t.Errorf("plan check after copying the line = %d %q; want it to pass", code, stdout)
	}

	for _, argv := range [][]string{{"plan"}, {"plan", "check"}, {"plan", "lint", "docs/plans/listed.md"}, {"plan", "check", "a.md", "b.md"}, {"plan", "check", "--fix"},
		{"plan", "check", "a.md", "--brief"}, {"plan", "check", "a.md", "--brief="}, {"plan", "check", "a.md", "--brief", "--json-x"}} {
		code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, append(argv, "--json")...)
		if d := decode(t, stdout); code == 0 || d.Error == nil || d.Error.Kind != KindInvalidInput {
			t.Errorf("%q = %d %s; want it refused as invalid input", argv, code, stdout)
		}
	}
}
