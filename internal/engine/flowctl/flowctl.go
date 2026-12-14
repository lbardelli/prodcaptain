// Package flowctl provides skip and break condition evaluation for workflow steps.
//
// A condition is a keyword or a capture expression (change E12):
//
//	{{capture}} == literal
//	{{capture}} != literal
//	{{capture}}               true when the value is not empty
//
// skip_if accepts the keyword previous_success, and break_if accepts success
// or failure. A literal is a bare word or a double-quoted string. The
// expression is parsed before any interpolation, and only the capture
// reference is ever resolved, so a captured value can never change the
// comparison. Every other form, sh: included, is rejected.
package flowctl

import (
	"fmt"
	"regexp"
	"strings"
)

// Op is the comparison a capture expression makes.
type Op string

// The capture expression operators.
const (
	OpNotEmpty Op = ""
	OpEqual    Op = "=="
	OpNotEqual Op = "!="
)

// Condition is a parsed skip_if or break_if value.
type Condition struct {
	// Keyword is previous_success, success or failure; empty for a capture
	// expression.
	Keyword string
	// Ref is the capture reference without braces, such as class or
	// review.accepted_count.
	Ref     string
	Op      Op
	Literal string
}

// Resolver returns the current value of a capture reference.
type Resolver func(ref string) (string, error)

const (
	keywordPreviousSuccess = "previous_success"
	keywordSuccess         = "success"
	keywordFailure         = "failure"
)

// The reference grammar matches the interpolation placeholder: a name, with
// one optional field of a map capture.
var exprRe = regexp.MustCompile(
	`^\{\{(\w+(?:\.\w+)?)\}\}` + // the capture reference
		`(?:\s*(==|!=)\s*` + // an optional comparison
		`([A-Za-z0-9_.\-]+|"(?:[^"\\]|\\["\\])*"))?$`) // a bare word or a quoted string

// ParseSkipIf parses a skip_if value.
func ParseSkipIf(value string) (Condition, error) {
	return parse("skip_if", value, keywordPreviousSuccess)
}

// ParseBreakIf parses a break_if value.
func ParseBreakIf(value string) (Condition, error) {
	return parse("break_if", value, keywordSuccess, keywordFailure)
}

func parse(field, value string, keywords ...string) (Condition, error) {
	trimmed := strings.TrimSpace(value)
	for _, keyword := range keywords {
		if trimmed == keyword {
			return Condition{Keyword: keyword}, nil
		}
	}
	m := exprRe.FindStringSubmatch(trimmed)
	if m == nil {
		return Condition{}, fmt.Errorf(`invalid %s value %q: use %s, "{{capture}}", "{{capture}} == literal" or "{{capture}} != literal"`,
			field, value, strings.Join(keywords, " or "))
	}
	cond := Condition{Ref: m[1], Op: Op(m[2])}
	if cond.Op != OpNotEmpty {
		cond.Literal = unquote(m[3])
	}
	return cond, nil
}

func unquote(literal string) string {
	if !strings.HasPrefix(literal, `"`) {
		return literal
	}
	inner := literal[1 : len(literal)-1]
	return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(inner)
}

// evalExpression compares the resolved capture; keywords are evaluated by
// the caller.
func (c Condition) evalExpression(resolve Resolver) (bool, error) {
	value, err := resolve(c.Ref)
	if err != nil {
		return false, err
	}
	switch c.Op {
	case OpEqual:
		return value == c.Literal, nil
	case OpNotEqual:
		return value != c.Literal, nil
	default:
		return value != "", nil
	}
}

// ShouldSkip evaluates a skip_if value. lastStepOutcome is the previous
// step's outcome, or nil when there is none.
func ShouldSkip(skipIf string, lastStepOutcome *string, resolve Resolver) (bool, error) {
	if skipIf == "" {
		return false, nil
	}
	cond, err := ParseSkipIf(skipIf)
	if err != nil {
		return false, err
	}
	if cond.Keyword == keywordPreviousSuccess {
		return lastStepOutcome != nil && *lastStepOutcome == "success", nil
	}
	return cond.evalExpression(resolve)
}

// EvaluateBreakIf evaluates whether a loop should break after a body step
// that ended with outcome.
func EvaluateBreakIf(breakIf, outcome string, resolve Resolver) (bool, error) {
	if breakIf == "" {
		return false, nil
	}
	cond, err := ParseBreakIf(breakIf)
	if err != nil {
		return false, err
	}
	switch cond.Keyword {
	case keywordSuccess:
		return outcome == "success", nil
	case keywordFailure:
		return outcome == "failed", nil
	}
	return cond.evalExpression(resolve)
}
