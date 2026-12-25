package prodcaptain

import (
	"encoding/json"
	"io/fs"
	"path"
	"slices"
	"testing"
)

// The shipped content: the imported skills and schemas (docs/imports.md),
// and ProdCaptain's own: the user-journeys and milestone-report skills, the
// journeys schema (J9), the plan-review schema (J2.7), the issue-report
// schema (J3b.5) and the test-audit-review schema (J10). A skill or schema
// added or removed changes
// these lists.
var (
	wantSkills = []string{
		"audit-tests", "challenge-cr", "code-review", "contract-doc-update",
		"develop-gh", "feature-intake", "implement-cr", "implementation-plan",
		"implementation-plan-review", "milestone-report", "onboard-project", "plan-to-issues",
		"project-intake", "project-shape", "project-status-doc-triage",
		"research-codebase", "security-baseline", "solution-architecture",
		"user-journeys",
	}
	wantSchemas = []string{
		"approval.json", "backlog.json", "challenge.json", "check-result.json",
		"contract-manifest.json", "feature-brief.json", "findings.json",
		"handoff.json", "issue-report.json", "journeys.json", "ledger.json", "onboarding-approval.json",
		"plan-review.json", "remediation.json", "summary.json", "test-audit.json", "test-audit-review.json", "verification.json",
	}
)

// names lists a folder of Content, sorted.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := fs.ReadDir(Content, dir)
	if err != nil {
		t.Fatalf("Content has no %s: %v", dir, err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	return got
}

// Content holds exactly the shipped skills, each with its SKILL.md.
func TestContentSkills(t *testing.T) {
	t.Parallel()
	if got := names(t, "skills"); !slices.Equal(got, slices.Sorted(slices.Values(wantSkills))) {
		t.Errorf("skills/ holds %v; want %v", got, wantSkills)
	}
	for _, name := range wantSkills {
		p := path.Join("skills", name, "SKILL.md")
		if data, err := fs.ReadFile(Content, p); err != nil || len(data) == 0 {
			t.Errorf("%s: %d bytes, err %v; want a non-empty file", p, len(data), err)
		}
	}
}

// Content holds exactly the shipped schemas, each one valid JSON.
func TestContentSchemas(t *testing.T) {
	t.Parallel()
	if got := names(t, "schemas"); !slices.Equal(got, slices.Sorted(slices.Values(wantSchemas))) {
		t.Errorf("schemas/ holds %v; want %v", got, wantSchemas)
	}
	for _, name := range wantSchemas {
		p := path.Join("schemas", name)
		data, err := fs.ReadFile(Content, p)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		if !json.Valid(data) {
			t.Errorf("%s is not valid JSON", p)
		}
	}
}
