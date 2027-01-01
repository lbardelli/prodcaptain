package schema

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain"
)

// The fixtures: those imported with the skills and schemas, and ProdCaptain's
// own for profile-1 and settings. The part of a name before the first dot is
// the document kind.
var (
	validFixtures = []string{
		"approval",
		"approval.choice",
		"backlog",
		"backlog.contract-refs",
		"challenge",
		"check-result",
		"check-result.not-run",
		"contract-manifest",
		"criteria-commands",
		"criteria-commands.none",
		"feature-brief",
		"feature-brief.direct",
		"findings",
		"findings.unbound",
		"handoff",
		"handoff.blocked",
		"issue-report",
		"journeys",
		"journeys.conversion",
		"ledger",
		"onboarding-approval",
		"onboarding-approval.merged",
		"onboarding-approval.pre-merge",
		"plan-review",
		"plan-review.blocked",
		"profile",
		"profile-1",
		"profile.inception",
		"project-shape-setup",
		"remediation",
		"round-lists",
		"roles",
		"settings",
		"summary",
		"test-audit",
		"test-audit.no-evidence",
		"test-audit-review",
		"test-audit-review.not-actionable",
		"verification",
	}

	// Each invalid fixture, with the path its first error names.
	invalidFixtures = map[string]string{
		"approval.choice-path":                            "$.choice.chosen",
		"approval.decision":                               "$.decision",
		"approval.missing-global":                         "$.global",
		"backlog.docs-without-evidence":                   "$.items[0].evidence",
		"backlog.missing-contract-refs":                   "$.items[0].contract_refs",
		"backlog.source-kind":                             "$.source.kind",
		"challenge.blank-source":                          "$.decisions[1].assumptions[0].source",
		"challenge.decision":                              "$.decisions[0].decision",
		"challenge.duplicate-id":                          "$.decisions[1]",
		"challenge.empty-invariant":                       "$.decisions[0].invariant",
		"challenge.empty-rationale":                       "$.decisions[0].rationale",
		"challenge.missing-invariant":                     "$.decisions[0].invariant",
		"challenge.needs-human":                           "$.decisions[0].decision",
		"check-result.pass-nonzero":                       "$.exit",
		"check-result.status":                             "$.status",
		"contract-manifest.role":                          "$.docs[0].role",
		"contract-manifest.sha256":                        "$.brief.sha256",
		"criteria-commands.blank-command":                 "$.criteria[0].command",
		"criteria-commands.duplicate":                     "$.criteria[1]",
		"criteria-commands.extra-key":                     "$.criteria[0].severity",
		"criteria-commands.multiline-reason":              "$.criteria[0].reason",
		"feature-brief.blank-acceptance":                  "$.acceptance[0]",
		"feature-brief.direct-with-journeys":              "$.journey_changes",
		"feature-brief.direct-with-new-boundary":          "$.architecture_areas[0].new_boundary",
		"feature-brief.direct-without-acceptance":         "$.acceptance",
		"feature-brief.empty-rationale":                   "$.recommendation.rationale",
		"feature-brief.journey-role":                      "$.journey_changes[0].role",
		"feature-brief.slug":                              "$.slug",
		"feature-brief.standard-design-with-new-boundary": "$.architecture_areas[0].new_boundary",
		"findings.extra-key":                              "$.findings[0].extra",
		"findings.half-bound":                             "$.findings[0].id",
		"findings.line-zero":                              "$.findings[0].line",
		"findings.severity":                               "$.findings[0].severity",
		"handoff.blocked-without-reason":                  "$.reason",
		"handoff.done-with-reason":                        "$.reason",
		"handoff.done-without-guide":                      "$.guide_disposition",
		"handoff.no-assumptions":                          "$.assumptions",
		"handoff.no-production-evidence":                  "$.production_evidence",
		"issue-report.duplicate":                          "$.issues[1]",
		"issue-report.multiline-why":                      "$.issues[0].why",
		"issue-report.result":                             "$.issues[0].result",
		"issue-report.zero":                               "$.issues[0].issue",
		"journeys.blank-question":                         "$.question",
		"journeys.duplicate-journey":                      "$.draft.journeys[1]",
		"journeys.duplicate-suggestion":                   "$.suggestions[1]",
		"journeys.extra-key":                              "$.personas",
		"journeys.multiline-suggestion":                   "$.suggestions[0]",
		"journeys.multiline-uncovered":                    "$.uncovered[0]",
		"journeys.step-id":                                "$.draft.journeys[0].steps[0].id",
		"journeys.unknown-persona":                        "$.draft.journeys[0].persona",
		"plan-review.blank-review":                        "$.review",
		"plan-review.blocked-without-blockers":            "$.blockers",
		"plan-review.extra-key":                           "$.plan_sha256",
		"plan-review.multiline-blocker":                   "$.blockers[0]",
		"plan-review.pass-with-blockers":                  "$.blockers",
		"plan-review.verdict":                             "$.verdict",
		"ledger.created-without-url":                      "$.items[0].url",
		"ledger.status":                                   "$.items[0].status",
		"onboarding-approval":                             "$.docs[0].sha256",
		"onboarding-approval.duplicate":                   "$.docs[2]",
		"onboarding-approval.reject":                      "$.decision",
		"profile-1.no-version":                            "$.version",
		"profile.absolute-path":                           "$.context.docs[0].path",
		"profile.active-no-repo":                          "$.github.repo",
		"profile.dotdot-path":                             "$.context.docs[0].path",
		"profile.duplicate-doc":                           "$.context.docs[3]",
		"profile.false-lifecycle":                         "$.lifecycle",
		"profile.legacy-context":                          "$.context.architecture",
		"profile.no-docs":                                 "$.context.docs",
		"profile.no-lifecycle-no-repo":                    "$.github.repo",
		"profile.null-lifecycle":                          "$.lifecycle",
		"profile.object-checks":                           "$.checks",
		"profile.string-allowed-paths":                    "$.allowed_paths",
		"profile.string-billing":                          "$.billing.allow_api_billing",
		"profile.unknown-lifecycle":                       "$.lifecycle",
		"profile.unknown-role":                            "$.context.docs[0].role",
		"project-shape-setup.bad-color":                   "$.labels[0].color",
		"project-shape-setup.duplicate-label":             "$.labels[2].name",
		"project-shape-setup.missing-family":              "$.labels[0].family",
		"project-shape-setup.newline-title":               "$.milestones[0].title",
		"project-shape-setup.semicolon-repo-name":         "$.repo.name",
		"project-shape-setup.trailing-newline-owner":      "$.repo.owner",
		"project-shape-setup.unknown-docs-label":          "$.docs_label",
		"remediation.cycle-zero":                          "$.cycle",
		"remediation.short-commit":                        "$.commit",
		"round-lists.answer":                              "$.by_hand[0].answer",
		"round-lists.blank-step":                          "$.explanation[0].step",
		"round-lists.missing-explanation":                 "$.explanation",
		"round-lists.multiline-after":                     "$.explanation[0].after",
		"round-lists.today-source":                        "$.explanation[0].today_source",
		"round-lists.duplicate-by-hand":                   "$.by_hand[1]",
		"round-lists.duplicate-no-change":                 "$.no_change[1]",
		"round-lists.by-hand":                             "$.by_hand[0]",
		"round-lists.multiline-what":                      "$.by_hand[0].what",
		"roles.model-type":                                "$.reviewer.model",
		"roles.unknown-cli":                               "$.reviewer.cli",
		"roles.unknown-role":                              "$.reviewr",
		"settings.unknown-key":                            "$.rolls",
		"summary.missing-outcome":                         "$.outcome",
		"summary.usage":                                   "$.usage",
		"test-audit.actionable-blank-preserve":            "$.findings[0].preserve",
		"test-audit.actionable-no-effort":                 "$.findings[0].effort",
		"test-audit.beyond-limit":                         "$.review.inspected[2]",
		"test-audit.finding-not-inspected":                "$.findings[0].key",
		"test-audit.findings-without-review":              "$.findings",
		"test-audit-review.actionable-no-effort":          "$.findings[0].effort",
		"test-audit-review.duplicate-inspected":           "$.inspected[1]",
		"test-audit-review.extra-key":                     "$.candidates",
		"test-audit-review.finding-not-inspected":         "$.findings[1].key",
		"test-audit-review.inspected-without-finding":     "$.inspected[0]",
		"verification.needs-human":                        "$.needs_human",
		"verification.verdict":                            "$.results[0].verdict",
	}
)

func readFixture(t *testing.T, folder, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", folder, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func kindOf(fixture string) string {
	name, _, _ := strings.Cut(fixture, ".")
	return name
}

// wantPath checks that err blames the document, first at path.
func wantPath(t *testing.T, err error, path string) {
	t.Helper()
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("got error %v; want one at %s", err, path)
	}
	if errs[0].Path != path {
		t.Errorf("got %v; want the first error at %s", errs, path)
	}
}

func TestValidFixtures(t *testing.T) {
	t.Parallel()
	for _, name := range validFixtures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := Validate(prodcaptain.Content, kindOf(name), readFixture(t, "valid", name)); err != nil {
				t.Errorf("refused: %v", err)
			}
		})
	}
}

func TestInvalidFixtures(t *testing.T) {
	t.Parallel()
	for name, path := range invalidFixtures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wantPath(t, Validate(prodcaptain.Content, kindOf(name), readFixture(t, "invalid", name)), path)
		})
	}
}

// A fixture outside the tables would never run, and a kind without fixtures or
// a schema without rules would go unchecked.
func TestNothingIsLeftOut(t *testing.T) {
	t.Parallel()
	names := func(fsys fs.FS, pattern string) []string {
		files, err := fs.Glob(fsys, pattern)
		if err != nil {
			t.Fatal(err)
		}
		for i, file := range files {
			files[i] = strings.TrimSuffix(filepath.Base(file), ".json")
		}
		slices.Sort(files)
		return files
	}
	var invalid []string
	for name := range invalidFixtures {
		invalid = append(invalid, name)
	}
	slices.Sort(invalid)
	for folder, listed := range map[string][]string{"valid": validFixtures, "invalid": invalid} {
		if got := names(os.DirFS("testdata"), folder+"/*.json"); !slices.Equal(got, slices.Sorted(slices.Values(listed))) {
			t.Errorf("testdata/%s holds %v; the table lists %v", folder, got, listed)
		}
		for name := range kinds {
			if !slices.ContainsFunc(listed, func(f string) bool { return kindOf(f) == name }) {
				t.Errorf("%s has no %s fixture", name, folder)
			}
		}
	}

	var withSchema []string
	for name, k := range kinds {
		if !k.noSchema {
			withSchema = append(withSchema, name)
		}
	}
	slices.Sort(withSchema)
	if got := names(prodcaptain.Content, "schemas/*.json"); !slices.Equal(got, withSchema) {
		t.Errorf("schemas/ holds %v; the kinds with a schema are %v", got, withSchema)
	}
}

// The rules the imported fixtures don't reach. Each case edits one valid fixture.
func TestRulesWithoutFixture(t *testing.T) {
	t.Parallel()
	const repo = `"repo": "owner/repo"`
	profileWith := func(field string) string { return field + `, "github"` }
	for _, tc := range []struct{ name, fixture, old, new, path string }{
		{"trailing newline", "handoff.blocked", `"status": "blocked"`, `"status": "blocked\n"`, "$.status"},
		// #329: a brief's check plan.
		{"check plan of no criterion", "feature-brief.direct", `"criterion": "export downloads a file"`, `"criterion": "export opens a file"`, "$.check_plan[0].criterion"},
		{"check plan without its T-number", "feature-brief.direct", `"id": "T1"`, `"id": "1"`, "$.check_plan[0].id"},
		{"check plan without a check", "feature-brief.direct", `"check": "db-test"`, `"check": ""`, "$.check_plan[0].check"},
		{"test plan without a runner", "feature-brief.direct", `"runner": "scripts/dev.sh test, in the project VM"`, `"runner": " "`, "$.check_plan[0].test_plan.runner"},
		{"external data without access", "feature-brief.direct", `"data_source": "fixture"`, `"data_source": "external"`, "$.check_plan[0].test_plan.access"},
		{"blank outstanding requirement", "feature-brief.direct", `"outstanding": []`, `"outstanding": [" "]`, "$.check_plan[0].outstanding[0]"},
		{"testing technology outside the set on the direct path", "feature-brief.direct", `"technology": null`, `"technology": "Playwright"`, "$.check_plan[0].test_plan.technology"},
		{"PR of another repo", "onboarding-approval.merged", repo, `"repo": "owner/other"`, "$.pr_url"},
		{"merge without a PR", "onboarding-approval", `"merge_sha": null`, `"merge_sha": "` + strings.Repeat("a", 40) + `"`, "$.merge_sha"},
		{"check with no limit", "profile", `"github"`, profileWith(`"checks": [{"id": "a", "command": "true", "required": true}]`), "$.checks[0].timeout_s"},
		{"check required as a string", "profile", `"github"`, profileWith(`"checks": [{"id": "a", "command": "true", "required": "yes", "timeout_s": 1}]`), "$.checks[0].required"},
		{"check with an empty reason", "profile", `"github"`, profileWith(`"checks": [{"id": "a", "command": "false", "required": true, "timeout_s": 1, "not_applicable_reason": ""}]`), "$.checks[0].not_applicable_reason"},
		{"check with a reason that is not text", "profile", `"github"`, profileWith(`"checks": [{"id": "a", "command": "false", "required": true, "timeout_s": 1, "not_applicable_reason": false}]`), "$.checks[0].not_applicable_reason"},
		{"same check twice", "profile", `"github"`, profileWith(`"checks": [{"id": "a", "command": "true", "required": true, "timeout_s": 1}, {"id": "a", "command": "false", "required": true, "timeout_s": 1}]`), "$.checks[1]"},
		{"null deny_paths", "profile", `"github"`, profileWith(`"deny_paths": null`), "$.deny_paths"},
		{"negative quota retries", "profile", `"github"`, profileWith(`"milestone_runner": {"quota_retries": -1}`), "$.milestone_runner.quota_retries"},
		{"unknown profile key", "profile", `"github"`, profileWith(`"deny-paths": []`), `$["deny-paths"]`},
		{"format 1 key in an earlier profile", "profile", `"github"`, profileWith(`"budgets": {}`), "$.budgets"},
		{"network in an earlier profile", "profile", `"github"`, profileWith(`"checks": [{"id": "a", "command": "true", "required": true, "timeout_s": 1, "network": true}]`), "$.checks[0].network"},
		{"implementer in an earlier profile", "profile", `"github"`, profileWith(`"roles": {"implementer": {"cli": "claude"}}`), "$.roles.implementer"},
		{"later profile format", "profile-1", `"version": 1`, `"version": 2`, "$.version"},
		{"earlier key in format 1", "profile-1", `"version": 1`, `"version": 1, "agent_runner_profile": "default"`, "$.agent_runner_profile"},
		{"earlier quota retries in format 1", "profile-1", `"merge_method": "squash"`, `"quota_retries": 3`, "$.milestone_runner.quota_retries"},
		{"check with a blank reason in format 1", "profile-1", `"not_applicable_reason": null`, `"not_applicable_reason": " \t"`, "$.checks[1].not_applicable_reason"},
		{"network as a string", "profile-1", `"network": true`, `"network": "yes"`, "$.checks[0].network"},
		{"skips in an unknown format", "profile-1", `"network": true`, `"network": true, "skips": "junit-xml"`, "$.checks[0].skips"},
		{"no doc triage items", "profile-1", `"doc_triage_max_items": 20`, `"doc_triage_max_items": 0`, "$.doc_triage_max_items"},
		{"misspelled GitHub key", "profile-1", `"docs_label"`, `"doc_label"`, "$.github.doc_label"},
		{"unknown Project key", "profile-1", `"status"`, `"state"`, "$.github.project.state"},
		{"label family that is not a list", "profile-1", `["feature", "bug"]`, `"feature"`, "$.github.labels.type"},
		{"unknown timeout", "profile-1", `"agent_s"`, `"agent"`, "$.timeouts.agent"},
		{"budget that is not whole", "settings", `"research": 1`, `"research": 1.5`, "$.budgets.research"},
		{"negative budget", "settings", `"research": 1`, `"research": -1`, "$.budgets.research"},
		{"unknown budget", "settings", `"research"`, `"reserch"`, "$.budgets.reserch"},
		{"blank settings cli", "settings", `"cli": "codex"`, `"cli": ""`, "$.roles.reviewer.cli"},
		{"fourth account", "settings", `"n": 2`, `"n": 4`, "$.accounts[1].n"},
		{"token in an account", "settings", `"label": "work"`, `"label": "work", "token": "secret"`, "$.accounts[1].token"},
		{"account 1 with a folder", "settings", `"n": 1, "label": "mine"`, `"n": 1, "dir": "/Users/someone/.claude", "label": "mine"`, "$.accounts[0].dir"},
		{"account 2 without a folder", "settings", `"dir": "/Users/someone/.prodcaptain/accounts/codex/2", `, ``, "$.accounts[1].dir"},
		{"unknown billing", "settings", `"billing": "subscription", "order": 2`, `"billing": "free", "order": 2`, "$.accounts[1].billing"},
		{"same account twice", "settings", `"provider": "claude", "n": 1, "label": "mine"`, `"provider": "codex", "n": 2, "label": "mine", "dir": "/a"`, "$.accounts[1]"},
		{"blank global cli", "roles", `"cli": "codex"`, `"cli": ""`, "$.reviewer.cli"},
		{"rank out of order", "test-audit", `"rank": 2`, `"rank": 3`, "$.candidates[1].rank"},
		{"signal of another candidate", "test-audit", `["suite-growth"]`, `["slow"]`, "$.candidates[0].signals[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			valid := string(readFixture(t, "valid", tc.fixture))
			if !strings.Contains(valid, tc.old) {
				t.Fatalf("valid/%s.json does not hold %s", tc.fixture, tc.old)
			}
			doc := strings.Replace(valid, tc.old, tc.new, 1)
			wantPath(t, Validate(prodcaptain.Content, kindOf(tc.fixture), []byte(doc)), tc.path)
		})
	}

	// Repositories compare without case, but only for ASCII letters: the Kelvin
	// sign, which Unicode lowers to k, names another repository.
	for name, path := range map[string]string{"KIT": "", "\u212Ait": "$.pr_url"} {
		doc := strings.NewReplacer(`"owner/repo"`, `"owner/kit"`, "github.com/owner/repo", "github.com/owner/"+name).
			Replace(string(readFixture(t, "valid", "onboarding-approval.merged")))
		err := Validate(prodcaptain.Content, "onboarding-approval", []byte(doc))
		if path != "" {
			wantPath(t, err, path)
		} else if err != nil {
			t.Errorf("a PR of owner/%s is refused for owner/kit: %v", name, err)
		}
	}

	// A check may say why it doesn't apply.
	reasoned := strings.Replace(string(readFixture(t, "valid", "profile-1")), `"not_applicable_reason": null`, `"not_applicable_reason": "no docs here"`, 1)
	if err := Validate(prodcaptain.Content, "profile-1", []byte(reasoned)); err != nil {
		t.Errorf("a check with a reason is refused: %v", err)
	}

	// A profile's blank cli falls through to the next layer.
	doc := strings.Replace(string(readFixture(t, "valid", "profile")), `"github"`, profileWith(`"roles": {"drafter": {"cli": ""}}`), 1)
	if err := Validate(prodcaptain.Content, "profile", []byte(doc)); err != nil {
		t.Errorf("a profile with a blank cli is refused: %v", err)
	}
}

// Every fault is reported in one pass, in a fixed order.
func TestValidateReportsEveryFault(t *testing.T) {
	t.Parallel()
	err := Validate(prodcaptain.Content, "roles", []byte(`{"verifier": {"model": 1}, "drafter": {"cli": "other", "x": 1}}`))
	want := `$.drafter.x: is not allowed; $.drafter.cli: must be one of ["claude","codex"]; $.verifier.model: must be a string`
	if err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %s", err, want)
	}
}

// What can't be checked is never a pass, and never blamed on the document.
func TestValidateFailsClosed(t *testing.T) {
	t.Parallel()
	handoff := string(readFixture(t, "valid", "handoff"))
	badSchema := fstest.MapFS{"schemas/handoff.json": {Data: []byte(`{"type": "object", "pattern": "x"}`)}}
	for _, tc := range []struct {
		name    string
		content fs.FS
		kind    string
		doc     string
		want    string
	}{
		{"empty input", prodcaptain.Content, "handoff", "", "not one JSON document"},
		{"two documents", prodcaptain.Content, "handoff", handoff + handoff, "not one JSON document"},
		{"unknown kind", prodcaptain.Content, "nothing", handoff, `unknown document kind "nothing"`},
		{"missing schema", fstest.MapFS{}, "handoff", handoff, "read the handoff schema"},
		{"invalid schema", badSchema, "handoff", handoff, "schemas/handoff.json: $.pattern: unsupported schema keyword"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := Validate(tc.content, tc.kind, []byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got error %v; want one with %q", err, tc.want)
			}
			if errs := (Errors)(nil); errors.As(err, &errs) {
				t.Errorf("%v blames the document", err)
			}
		})
	}
}

// A snapshot's schema may be laxer than the bundled one. The test-audit rule
// slices by the review limit, so it checks both bounds itself.
func TestReviewLimitUnderLaxSchema(t *testing.T) {
	t.Parallel()
	bundled, err := fs.ReadFile(prodcaptain.Content, "schemas/test-audit.json")
	if err != nil {
		t.Fatal(err)
	}
	lax := fstest.MapFS{"schemas/test-audit.json": {
		Data: []byte(strings.ReplaceAll(string(bundled), `"minimum": 0`, `"minimum": -1`)),
	}}
	valid := string(readFixture(t, "valid", "test-audit"))
	if err := Validate(lax, "test-audit", []byte(valid)); err != nil {
		t.Fatalf("the lax schema refuses the valid fixture: %v", err)
	}
	for _, limit := range []string{"-1", "1000"} {
		doc := strings.Replace(valid, `"limit": 2`, `"limit": `+limit, 1)
		wantPath(t, Validate(lax, "test-audit", []byte(doc)), "$.review.limit")
	}
}

// A schema is refused as a whole, at the path of the keyword at fault.
func TestParseRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, schema, path string }{
		{"unsupported keyword at the root", `{"type": "object", "oneOf": []}`, "$.oneOf"},
		{"unsupported keyword in a property", `{"type": "object", "properties": {"id": {"type": "string", "pattern": "x"}}}`, "$.properties.id.pattern"},
		{"unsupported keyword in items", `{"type": "array", "items": {"type": "object", "properties": {"a-b": {"type": "string", "maxLength": 1}}}}`, `$.items.properties["a-b"].maxLength`},
		{"unsupported $ keyword", `{"type": "object", "$ref": "x"}`, `$["$ref"]`},
		{"no type", `{"enum": ["a"]}`, "$.type"},
		{"unknown type", `{"type": ["string", "date"]}`, "$.type[1]"},
		{"enum that is not a list", `{"type": "string", "enum": "a"}`, "$.enum"},
		{"required that is not a list", `{"type": "object", "required": "a"}`, "$.required"},
		{"schema for additionalProperties", `{"type": "object", "additionalProperties": {"type": "string"}}`, "$.additionalProperties"},
		{"list of schemas for items", `{"type": "array", "items": [{"type": "string"}]}`, "$.items"},
		{"minimum that is not a number", `{"type": "number", "minimum": "1"}`, "$.minimum"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]byte(tc.schema))
			wantPath(t, err, tc.path)
		})
	}
	// A property may have the name of a keyword.
	if _, err := Parse([]byte(`{"type": "object", "properties": {"pattern": {"type": "string"}}}`)); err != nil {
		t.Errorf("a property named pattern is refused: %v", err)
	}
}

// P28: the handoff carries the delivery evidence, the user guide's
// disposition, the production evidence and the release checks due, in a
// Codex-strict schema: every object closed, with each of its properties
// required, and a missing value written as null, never left out. Each field is
// refused when missing or blank, and a done handoff must say what happened to
// the guide. A handoff of a run whose snapshot predates the fields is still
// read by that snapshot's schema.
func TestHandoffEvidenceFields(t *testing.T) {
	t.Parallel()
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/handoff.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"guide_disposition", "production_evidence", "release_checks_due"} {
		if !slices.Contains(s.required, field) {
			t.Errorf("the handoff schema doesn't require %s", field)
		}
	}
	codexStrict(t, "$", s)

	valid := string(readFixture(t, "valid", "handoff"))
	for _, tc := range []struct{ name, old, new, path string }{
		{"no guide disposition", `"guide_disposition": {`, `"guide_dispositions": {`, "$.guide_disposition"},
		{"guide disposition of another status", `"status": "updated"`, `"status": "skipped"`, "$.guide_disposition.status"},
		{"blank guide detail", `"detail": "docs/user-guide.md: Runs, the new --wait flag"`, `"detail": " "`, "$.guide_disposition.detail"},
		{"guide disposition with another key", `"status": "updated",`, `"status": "updated", "path": "docs/user-guide.md",`, "$.guide_disposition.path"},
		{"done with no guide disposition", `"guide_disposition": {
    "status": "updated",
    "detail": "docs/user-guide.md: Runs, the new --wait flag"
  }`, `"guide_disposition": null`, "$.guide_disposition"},
		{"evidence with no result", `"result": "PASS"`, `"outcome": "PASS"`, "$.production_evidence[0].result"},
		{"blank evidence", `"requirement": "P8 (certification)"`, `"requirement": ""`, "$.production_evidence[0].requirement"},
		{"release check with no timing", `"timing": "before release"`, `"when": "before release"`, "$.release_checks_due[0].timing"},
		{"blank release check", `"timing": "before release"`, `"timing": "\n"`, "$.release_checks_due[0].timing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(valid, tc.old) {
				t.Fatalf("valid/handoff.json does not hold %s", tc.old)
			}
			wantPath(t, Validate(prodcaptain.Content, "handoff", []byte(strings.Replace(valid, tc.old, tc.new, 1))), tc.path)
		})
	}

	// Only a blocked handoff may leave the guide's disposition null.
	if err := Validate(prodcaptain.Content, "handoff", readFixture(t, "valid", "handoff.blocked")); err != nil {
		t.Errorf("a blocked handoff with no guide disposition is refused: %v", err)
	}

	// A run started before the fields validates by its snapshot's schema,
	// which doesn't know them.
	var earlier map[string]any
	if err := json.Unmarshal(data, &earlier); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"guide_disposition", "production_evidence", "release_checks_due", "unfixed_problems", "criteria_not_confirmed", "review"} {
		delete(earlier["properties"].(map[string]any), field)
		earlier["required"] = slices.DeleteFunc(earlier["required"].([]any), func(r any) bool { return r == field })
	}
	old := fstest.MapFS{"schemas/handoff.json": {Data: []byte(compact(earlier))}}
	doc := `{"status":"done","reason":null,"summary":"s","addressed_ids":[],"db_changes":[],"operator_actions":[],"assumptions":[],"follow_ups":[]}`
	if err := Validate(old, "handoff", []byte(doc)); err != nil {
		t.Errorf("a handoff of a run started before the evidence fields is refused by its own schema: %v", err)
	}
}

// codexStrict checks that s is Codex-strict: every object closed, with each
// of its properties required, so a missing value is written as null.
func codexStrict(t *testing.T, path string, s *Schema) {
	t.Helper()
	if s.properties != nil {
		if !s.closed {
			t.Errorf("%s: additionalProperties must be false", path)
		}
		for name, p := range s.properties {
			if !slices.Contains(s.required, name) {
				t.Errorf("%s.%s is not required", path, name)
			}
			codexStrict(t, path+"."+name, p)
		}
	}
	if s.items != nil {
		codexStrict(t, path+"[]", s.items)
	}
}

// J2.7: the plan reviewer's answer is Codex-strict, as a read-only role's
// answer must be for Codex's --output-schema.
func TestPlanReviewSchema(t *testing.T) {
	t.Parallel()
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/plan-review.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	codexStrict(t, "$", s)
}

// J9: a designer turn's answer is Codex-strict, as a read-only role's answer
// must be for Codex's --output-schema. Its rules hold what the schema can't:
// a suggestion is one line, a draft (only from a conversion) has well-formed,
// distinct IDs, each step under its journey's ID and each persona one of the
// draft's.
func TestJourneysSchema(t *testing.T) {
	t.Parallel()
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/journeys.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	codexStrict(t, "$", s)

	valid := string(readFixture(t, "valid", "journeys.conversion"))
	for _, tc := range []struct{ name, old, new, path string }{
		{"persona ID", `"id": "P2"`, `"id": "Q2"`, "$.draft.personas[1].id"},
		{"duplicate persona", `"id": "P2"`, `"id": "P1"`, "$.draft.personas[1]"},
		{"journey ID", `"id": "J1b",`, `"id": "J0",`, "$.draft.journeys[1].id"},
		{"step of another journey", `{"id": "J1b.1"`, `{"id": "J1.1"`, "$.draft.journeys[1].steps[0].id"},
		{"duplicate step", `{"id": "J1.3"`, `{"id": "J1.1"`, "$.draft.journeys[0].steps[1]"},
		{"blank step", `"text": "Install it"`, `"text": ""`, "$.draft.journeys[0].steps[1].text"},
		{"blank description", `"description": "Runs ProdCaptain on their projects."`, `"description": " "`, "$.draft.personas[0].description"},
		{"blank trigger", `"trigger": "A new Mac"`, `"trigger": ""`, "$.draft.journeys[0].trigger"},
		{"blank decision", `"Install the extension too?"`, `""`, "$.draft.journeys[0].decisions[0]"},
		{"blank open question", `"Who merges the docs PR?"`, `"\t"`, "$.draft.open_questions[0]"},
		{"two-line title", `"title": "Install ProdCaptain"`, `"title": "Install\nProdCaptain"`, "$.draft.journeys[0].title"},
		{"missing success", `"success": null
      }
    ],`, `"done": null
      }
    ],`, "$.draft.journeys[1].success"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(valid, tc.old) {
				t.Fatalf("valid/journeys.conversion.json does not hold %s", tc.old)
			}
			wantPath(t, Validate(prodcaptain.Content, "journeys", []byte(strings.Replace(valid, tc.old, tc.new, 1))), tc.path)
		})
	}
	long := `{"question": "q", "suggestions": ["` + strings.Repeat("x", 201) + `"], "draft": null, "uncovered": []}`
	wantPath(t, Validate(prodcaptain.Content, "journeys", []byte(long)), "$.suggestions[0]")
}

// projectShapeSetup has no required list, so each value's check must refuse a
// missing field.
func TestProjectShapeSetupRequiresEveryField(t *testing.T) {
	t.Parallel()
	var doc any
	if err := json.Unmarshal(readFixture(t, "valid", "project-shape-setup"), &doc); err != nil {
		t.Fatal(err)
	}
	removed := 0
	var walk func(n node)
	walk = func(n node) {
		for _, item := range n.items() {
			walk(item)
		}
		for _, key := range n.keys() {
			field, object := n.at(key), n.value.(map[string]any)
			delete(object, key)
			if err := Validate(nil, "project-shape-setup", []byte(compact(doc))); err == nil {
				t.Errorf("accepted without %s", field.path)
			}
			removed++
			object[key] = field.value
			walk(field)
		}
	}
	walk(node{"$", doc})
	if removed == 0 {
		t.Error("the fixture has no field to remove")
	}
}
