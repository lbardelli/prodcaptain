package schema

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Error is one fault and where it is, as a JSON path ($.items[0].sha256). It
// never repeats the value it refuses.
type Error struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (e Error) Error() string { return e.Path + ": " + e.Message }

// Errors are the faults of one document, at least one.
type Errors []Error

func (e Errors) Error() string {
	lines := make([]string, len(e))
	for i, err := range e {
		lines[i] = err.Error()
	}
	return strings.Join(lines, "; ")
}

// node is a decoded JSON value and its path. A missing key is a node whose
// value is nil, as null is; has tells the two apart.
type node struct {
	path  string
	value any
}

// plainKey is a key that needs no quotes in a JSON path.
var plainKey = regexp.MustCompile(`\A[A-Za-z_][A-Za-z0-9_]*\z`)

func (n node) at(key string) node {
	path := n.path + "." + key
	if !plainKey.MatchString(key) {
		path = n.path + "[" + compact(key) + "]"
	}
	m, _ := n.value.(map[string]any)
	return node{path, m[key]}
}

func (n node) has(key string) bool {
	m, _ := n.value.(map[string]any)
	_, ok := m[key]
	return ok
}

// keys are an object's keys, sorted, so errors come in a fixed order.
func (n node) keys() []string {
	m, _ := n.value.(map[string]any)
	return slices.Sorted(maps.Keys(m))
}

func (n node) items() []node {
	list, _ := n.value.([]any)
	nodes := make([]node, len(list))
	for i, v := range list {
		nodes[i] = node{n.path + "[" + strconv.Itoa(i) + "]", v}
	}
	return nodes
}

func (n node) text() string {
	s, _ := n.value.(string)
	return s
}

func (n node) number() float64 {
	f, _ := n.value.(float64)
	return f
}

func (n node) isTrue() bool { return n.value == true }

// isBlank reports whether n is not a string with a visible character.
func (n node) isBlank() bool {
	return !strings.ContainsFunc(n.text(), func(r rune) bool { return !unicode.IsSpace(r) })
}

// checker collects the faults of one document.
type checker struct{ errs Errors }

func (c *checker) fail(n node, format string, args ...any) {
	c.errs = append(c.errs, Error{n.path, fmt.Sprintf(format, args...)})
}

func (c *checker) object(n node) bool {
	_, ok := n.value.(map[string]any)
	if !ok {
		c.fail(n, "must be an object")
	}
	return ok
}

func (c *checker) array(n node) {
	if _, ok := n.value.([]any); !ok {
		c.fail(n, "must be an array")
	}
}

func (c *checker) isString(n node) {
	if _, ok := n.value.(string); !ok {
		c.fail(n, "must be a string")
	}
}

func (c *checker) isBool(n node) {
	if _, ok := n.value.(bool); !ok {
		c.fail(n, "must be true or false")
	}
}

func (c *checker) isNull(n node, when string) {
	if n.value != nil {
		c.fail(n, "must be null %s", when)
	}
}

func (c *checker) nonblank(nodes ...node) {
	for _, n := range nodes {
		if n.isBlank() {
			c.fail(n, "must be a non-blank string")
		}
	}
}

// integer checks for a whole number of at least least.
func (c *checker) integer(n node, least float64) {
	if !n.isType("integer") || n.number() < least {
		c.fail(n, "must be an integer of at least %v", least)
	}
}

func (c *checker) oneOf(n node, allowed ...string) {
	if s, ok := n.value.(string); !ok || !slices.Contains(allowed, s) {
		c.fail(n, "must be one of %s", compact(allowed))
	}
}

// only checks for an object with no key outside allowed.
func (c *checker) only(n node, allowed ...string) bool {
	if !c.object(n) {
		return false
	}
	for _, key := range n.keys() {
		if !slices.Contains(allowed, key) {
			c.fail(n.at(key), "is not allowed")
		}
	}
	return true
}

// distinct checks that no two nodes have the same value, and names the later
// one. With fields, it compares those fields instead of the whole node.
func (c *checker) distinct(nodes []node, fields ...string) {
	seen := map[string]string{}
	for _, n := range nodes {
		value := n.value
		if len(fields) > 0 {
			values := make([]any, len(fields))
			for i, f := range fields {
				values[i] = n.at(f).value
			}
			value = values
		}
		key := compact(value)
		if first, ok := seen[key]; ok {
			what := strings.Join(fields, ", ")
			if what == "" {
				what = "value"
			}
			c.fail(n, "has the same %s as %s", what, first)
			continue
		}
		seen[key] = n.path
	}
}

// pattern is what a whole string must match, and how an error names it.
type pattern struct {
	re   *regexp.Regexp
	want string
}

func full(want, expr string) pattern {
	return pattern{regexp.MustCompile(`\A(?:` + expr + `)\z`), want}
}

func (c *checker) match(p pattern, nodes ...node) {
	for _, n := range nodes {
		if s, ok := n.value.(string); !ok || !p.re.MatchString(s) {
			c.fail(n, "must be %s", p.want)
		}
	}
}

// asciiLower lowers A to Z only. strings.ToLower also maps other letters onto
// ASCII ones, such as the Kelvin sign onto k, and would equate different names.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}
