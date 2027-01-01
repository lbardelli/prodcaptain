package content_test

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
)

// The shipped content: the imported skills and schemas, and ProdCaptain's
// own: the user-journeys, milestone-report, milestone-contracts and
// criteria-commands skills, the journeys schema (J9), the plan-review
// schema (J2.7), the issue-report schema (J3b.5), the round-lists schema
// (J3b.8), the test-audit-review schema (J10) and the criteria-commands
// schema (#68). A skill or schema added or
// removed changes these lists.
var (
	wantSkills = []string{
		"audit-tests", "challenge-cr", "code-review", "contract-doc-update",
		"criteria-commands", "develop-gh", "feature-intake", "implement-cr", "implementation-plan",
		"implementation-plan-review", "milestone-contracts", "milestone-report", "onboard-project", "plan-to-issues",
		"project-intake", "project-shape", "project-status-doc-triage",
		"research-codebase", "security-baseline", "solution-architecture",
		"user-journeys",
	}
	wantSchemas = []string{
		"approval.json", "backlog.json", "challenge.json", "check-result.json",
		"contract-manifest.json", "criteria-commands.json", "feature-brief.json", "findings.json",
		"handoff.json", "issue-report.json", "journeys.json", "ledger.json", "onboarding-approval.json",
		"plan-review.json", "remediation.json", "round-lists.json", "summary.json", "test-audit.json", "test-audit-review.json", "verification.json",
	}
)

// names lists a folder of Content, sorted.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := fs.ReadDir(prodcaptain.Content, dir)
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
		if data, err := fs.ReadFile(prodcaptain.Content, p); err != nil || len(data) == 0 {
			t.Errorf("%s: %d bytes, err %v; want a non-empty file", p, len(data), err)
		}
	}
}

// legacyScope is the whole clause a skill uses to read an older brief's
// heading, reading words included: the one place a skill may name MVP (#241).
const legacyScope = "a brief headed `## MVP scope`, written before that section was renamed, read the same way"

var mvpWord = regexp.MustCompile(`(?i)\bMVPs?\b`)

// namesMVP reports whether a skill line names MVP, or minimum viable, outside
// the legacy-reading clause. One copy of the clause is exempt, and only as a
// reading instruction, after "in" or "item of" as the skills write it: a
// second copy, or the clause after other words, such as an instruction to
// copy the old heading, still fails.
func namesMVP(line string) bool {
	if strings.Contains(strings.ToLower(line), "minimum viable") {
		return true
	}
	rest := line
	if strings.Count(line, legacyScope) == 1 {
		at := strings.Index(line, legacyScope)
		if lead := line[:at]; strings.HasSuffix(lead, "In ") || strings.HasSuffix(lead, "in ") || strings.HasSuffix(lead, "item of ") {
			rest = lead + line[at+len(legacyScope):]
		}
	}
	return mvpWord.MatchString(rest)
}

// statesRule reports whether a skill line states the rule: the first release
// is the complete, production-ready product, and only the operator defers.
func statesRule(line string) bool {
	return strings.Contains(line, "complete, production-ready product") && strings.Contains(line, "only the operator defers")
}

// operativeLines returns a skill's text outside fenced code blocks, which hold
// the templates of the documents a skill writes, and outside HTML comments.
// A fence is three or more backticks or tildes. One with an info string opens
// a level, even inside a fence of the same character, as the skills nest a
// mermaid or code block in a markdown template; a bare one of the same
// character, at least as long, closes the innermost level. Inside a fence, a
// fence line of the other character is content.
func operativeLines(text string) []string {
	type fence struct {
		ch byte
		n  int
	}
	var open []fence
	var out []string
	comment := false
	for _, line := range strings.Split(text, "\n") {
		if !comment {
			t := strings.TrimLeft(line, " \t")
			if t != "" && (t[0] == '`' || t[0] == '~') {
				ch := t[0]
				if n := len(t) - len(strings.TrimLeft(t, string(ch))); n >= 3 {
					bare := strings.TrimSpace(t[n:]) == ""
					switch {
					case len(open) > 0 && open[len(open)-1].ch != ch:
						continue // the other character's fence line is content
					case bare && len(open) > 0 && n >= open[len(open)-1].n:
						open = open[:len(open)-1]
					default:
						open = append(open, fence{ch, n})
					}
					continue
				}
			}
			if len(open) > 0 {
				continue
			}
		}
		var visible strings.Builder
		for rest := line; rest != ""; {
			if comment {
				end := strings.Index(rest, "-->")
				if end < 0 {
					break
				}
				rest, comment = rest[end+3:], false
				continue
			}
			start := strings.Index(rest, "<!--")
			if start < 0 {
				visible.WriteString(rest)
				break
			}
			visible.WriteString(rest[:start])
			rest, comment = rest[start+4:], true
		}
		out = append(out, visible.String())
	}
	return out
}

// The line checks catch the review's counterexamples (#243): a new-heading
// instruction on a legacy-reading line, and a line that names the operator
// without saying that only the operator defers.
func TestProductReadyLineChecks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		line      string
		mvp, rule bool
	}{
		{"- The brief's scope is its `## Release scope`. In " + legacyScope + ", each `### Later` item is a deferral.", false, false},
		{"In " + legacyScope + ", each item stays. In a new brief, write the scope under `## MVP scope`.", true, false},
		{"In " + legacyScope + ", each item stays. For new briefs, reuse the heading `## MVP scope`, written before that section was renamed.", true, false},
		{"In " + legacyScope + ", each item stays. For a new brief, copy the heading from " + legacyScope + ".", true, false},
		{"For a new brief, copy the heading from " + legacyScope + ".", true, false},
		{"- the items the operator deferred, or with none for an item of " + legacyScope + ".", false, false},
		{"(in " + legacyScope + ", that section).", false, false},
		{"In a brief headed `## MVP scope`, read the same way.", true, false},
		{"## MVP scope", true, false},
		{"     [minimum viable architecture]", true, false},
		{"**Production requirements.** The first release is the complete, production-ready product. For each item the operator defers to `Later`, get an answer.", false, false},
		{"The first release is the complete, production-ready product. Every later increment is production-quality within its scope.", false, false},
		{"- Always product-ready. The first release is the complete, production-ready product, and only the operator defers an item.", false, true},
	} {
		if got := namesMVP(c.line); got != c.mvp {
			t.Errorf("namesMVP(%q) = %v; want %v", c.line, got, c.mvp)
		}
		if got := statesRule(c.line); got != c.rule {
			t.Errorf("statesRule(%q) = %v; want %v", c.line, got, c.rule)
		}
	}
}

// Only a rule outside every fenced template counts (#243): a template line,
// even in a fence nested in another, never stands for the skill's rule.
func TestOperativeLinesSkipFencedTemplates(t *testing.T) {
	t.Parallel()
	rule := "- The first release is the complete, production-ready product, and only the operator defers an item."
	for name, c := range map[string]struct {
		text string
		want bool
	}{
		"rule outside":        {"# Skill\n" + rule + "\n```md\n## Release scope\n```\n", true},
		"template only":       {"# Skill\n```md\n" + rule + "\n```\n", false},
		"after nested fence":  {"````markdown\n```go\nx\n```\n````\n" + rule + "\n", true},
		"in nested template":  {"     ```markdown\n     ```mermaid\n     a\n     ```\n" + rule + "\n     ```\n", false},
		"tilde template only": {"# Skill\n~~~markdown\n" + rule + "\n~~~\n", false},
		"after tilde fence":   {"~~~markdown\n```go\nx\n~~~\n" + rule + "\n", true},
		"comment only":        {"# Skill\n<!-- " + rule + " -->\n", false},
		"multi-line comment":  {"# Skill\n<!--\n" + rule + "\n-->\n", false},
		"after a comment":     {"<!-- note -->" + rule + "\n", true},
	} {
		if got := slices.ContainsFunc(operativeLines(c.text), statesRule); got != c.want {
			t.Errorf("%s: a rule line outside the fences = %v; want %v", name, got, c.want)
		}
	}
}

// The setup and design skills state that the first release is always
// product-ready (#241): MVP is named only in the clause that reads an older
// brief's "## MVP scope", no skill asks for a minimum viable anything, and
// each of the six skills keeps a line with the rule and that only the
// operator defers, which no template or production-requirements line holds.
func TestSkillsAlwaysProductReady(t *testing.T) {
	t.Parallel()
	err := fs.WalkDir(prodcaptain.Content, "skills", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(prodcaptain.Content, p)
		if err != nil {
			return err
		}
		for n, line := range strings.Split(string(data), "\n") {
			if namesMVP(line) {
				t.Errorf("%s:%d names MVP or minimum viable outside %q: %s", p, n+1, legacyScope, line)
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
		data, err := fs.ReadFile(prodcaptain.Content, p)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(operativeLines(string(data)), statesRule) {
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
		data, err := fs.ReadFile(prodcaptain.Content, p)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		if !json.Valid(data) {
			t.Errorf("%s is not valid JSON", p)
		}
	}
}
