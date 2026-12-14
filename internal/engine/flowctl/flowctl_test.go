package flowctl

import (
	"fmt"
	"testing"
)

func strPtr(s string) *string { return &s }

// captures resolves references from a fixed map, failing on an unknown one.
func captures(values map[string]string) Resolver {
	return func(ref string) (string, error) {
		value, ok := values[ref]
		if !ok {
			return "", fmt.Errorf("undefined variable: {{%s}}", ref)
		}
		return value, nil
	}
}

func noCaptures(ref string) (string, error) {
	return "", fmt.Errorf("unexpected capture lookup {{%s}}", ref)
}

func TestShouldSkipKeyword(t *testing.T) {
	cases := []struct {
		name   string
		skipIf string
		last   *string
		want   bool
	}{
		{"no skip_if", "", strPtr("success"), false},
		{"previous success", "previous_success", strPtr("success"), true},
		{"previous failed", "previous_success", strPtr("failed"), false},
		{"no previous step", "previous_success", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ShouldSkip(tc.skipIf, tc.last, noCaptures)
			if err != nil || got != tc.want {
				t.Fatalf("ShouldSkip(%q) = %v, %v; want %v, nil", tc.skipIf, got, err, tc.want)
			}
		})
	}
}

func TestEvaluateBreakIfKeyword(t *testing.T) {
	cases := []struct {
		breakIf, outcome string
		want             bool
	}{
		{"success", "success", true},
		{"success", "failed", false},
		{"failure", "failed", true},
		{"failure", "success", false},
		{"", "success", false},
	}
	for _, tc := range cases {
		got, err := EvaluateBreakIf(tc.breakIf, tc.outcome, noCaptures)
		if err != nil || got != tc.want {
			t.Errorf("EvaluateBreakIf(%q, %q) = %v, %v; want %v, nil", tc.breakIf, tc.outcome, got, err, tc.want)
		}
	}
}

// Each accepted capture form evaluates as specified, for skip_if and break_if.
func TestCaptureExpressions(t *testing.T) {
	values := map[string]string{
		"class":                 "bug",
		"empty":                 "",
		"review.accepted_count": "0",
		"spaced":                `a "quoted" \ value`,
	}
	cases := []struct {
		expr string
		want bool
	}{
		{"{{class}}", true},
		{"{{empty}}", false},
		{"{{class}} == bug", true},
		{"{{class}} == feature", false},
		{"{{class}} != feature", true},
		{"{{class}} != bug", false},
		{"{{class}}==bug", true},
		{"  {{class}}  ==  bug  ", true},
		{"{{review.accepted_count}} == 0", true},
		{"{{review.accepted_count}} != 0", false},
		{`{{empty}} == ""`, true},
		{`{{class}} == "bug"`, true},
		{`{{spaced}} == "a \"quoted\" \\ value"`, true},
		{"{{class}} == v1.2-rc_3", false},
	}
	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			skip, err := ShouldSkip(tc.expr, strPtr("success"), captures(values))
			if err != nil || skip != tc.want {
				t.Fatalf("skip_if %q = %v, %v; want %v, nil", tc.expr, skip, err, tc.want)
			}
			brk, err := EvaluateBreakIf(tc.expr, "failed", captures(values))
			if err != nil || brk != tc.want {
				t.Fatalf("break_if %q = %v, %v; want %v, nil", tc.expr, brk, err, tc.want)
			}
		})
	}
}

// The expression is parsed before the capture is resolved, so a value that
// itself looks like an operator, a placeholder or a literal is compared as
// plain data.
func TestCapturedValueCannotChangeComparison(t *testing.T) {
	cases := []struct {
		name, value, expr string
		want              bool
	}{
		{"equality operator in value", "bug == bug", "{{class}} == bug", false},
		{"inequality operator in value", "x != y", "{{class}} != x", true},
		{"closing braces in value", "}} == bug", "{{class}} == bug", false},
		{"placeholder in value", "{{other}}", "{{class}} == secret", false},
		{"value equal to whole expression text", "{{class}} == bug", "{{class}} == bug", false},
		{"operator-looking value is not empty", "== ", "{{class}}", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolve := captures(map[string]string{"class": tc.value, "other": "secret"})
			got, err := ShouldSkip(tc.expr, nil, resolve)
			if err != nil || got != tc.want {
				t.Fatalf("skip_if %q with class=%q = %v, %v; want %v, nil", tc.expr, tc.value, got, err, tc.want)
			}
		})
	}
}

func TestRejectedForms(t *testing.T) {
	rejected := []string{
		"sh: true",
		"sh: test {{class}} = bug",
		"sh:",
		"true",
		"previous_failure",
		"{{class}} = bug",
		"{{class}} == bug extra",
		"{{class}} == bug == bug",
		"{{class}} ==",
		"{{class}} == {{other}}",
		"bug == {{class}}",
		"{{class}} && {{other}}",
		"{{ class }}",
		"{{a.b.c}}",
		"{{class}} == 'bug'",
		`{{class}} == "unterminated`,
		"!{{class}}",
		"{{class}} > 1",
		"$(true)",
	}
	for _, value := range rejected {
		if _, err := ParseSkipIf(value); err == nil {
			t.Errorf("ParseSkipIf(%q) accepted a rejected form", value)
		}
		if _, err := ParseBreakIf(value); err == nil {
			t.Errorf("ParseBreakIf(%q) accepted a rejected form", value)
		}
	}
	// Each keyword belongs to one field only.
	if _, err := ParseSkipIf("success"); err == nil {
		t.Error(`ParseSkipIf("success") accepted a break_if keyword`)
	}
	if _, err := ParseBreakIf("previous_success"); err == nil {
		t.Error(`ParseBreakIf("previous_success") accepted a skip_if keyword`)
	}
}

func TestUndefinedCaptureIsAnError(t *testing.T) {
	if _, err := ShouldSkip("{{missing}} == x", nil, captures(nil)); err == nil {
		t.Fatal("expected an error for an undefined capture")
	}
}
