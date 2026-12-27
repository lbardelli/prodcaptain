package prodcaptain

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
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

// The setup and design skills state that the first release is always
// product-ready (#241): MVP is named only on a line that says how to read
// an older brief's "## MVP scope", one written "before that section was
// renamed", and no skill asks for a minimum viable anything. Each of the six
// skills keeps a line with the rule and who may defer, the operator, which
// a template line alone doesn't hold.
func TestSkillsAlwaysProductReady(t *testing.T) {
	t.Parallel()
	mvp := regexp.MustCompile(`(?i)\bMVPs?\b`)
	err := fs.WalkDir(Content, "skills", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(Content, p)
		if err != nil {
			return err
		}
		for n, line := range strings.Split(string(data), "\n") {
			if strings.Contains(strings.ToLower(line), "minimum viable") {
				t.Errorf("%s:%d says minimum viable: %s", p, n+1, line)
			}
			rest := line
			if strings.Contains(line, "before that section was renamed") {
				rest = strings.ReplaceAll(line, "`## MVP scope`", "")
			}
			if mvp.MatchString(rest) {
				t.Errorf("%s:%d names MVP other than an older brief's `## MVP scope`: %s", p, n+1, line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"project-intake", "solution-architecture", "contract-doc-update",
		"project-shape", "implementation-plan", "implementation-plan-review",
	} {
		p := path.Join("skills", name, "SKILL.md")
		data, err := fs.ReadFile(Content, p)
		if err != nil {
			t.Fatal(err)
		}
		stated := false
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "complete, production-ready product") && strings.Contains(line, "operator") {
				stated = true
				break
			}
		}
		if !stated {
			t.Errorf("%s has no line stating that the first release is the complete, production-ready product and that only the operator defers", p)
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
