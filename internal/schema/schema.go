// Package schema validates handoffs, profiles and the other documents ProdCaptain
// reads, against their JSON Schema files and the rules a schema can't express
// (ADR-005).
//
// The schema files are the source of truth. Only the keywords they use are
// supported, and any other is an error, so a schema can't gain a constraint
// that is silently ignored.
package schema

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
)

// typeNames are the values the type keyword takes.
var typeNames = []string{"array", "boolean", "integer", "null", "number", "object", "string"}

// Schema is one parsed schema.
type Schema struct {
	types      []string
	enum       []any
	required   []string
	properties map[string]*Schema
	closed     bool // additionalProperties is false
	items      *Schema
	minimum    *float64
}

// Parse reads a schema. It checks all of it, so an unsupported keyword is
// refused even where no document would reach it.
func Parse(data []byte) (*Schema, error) {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("not one JSON document: %w", err)
	}
	var c checker
	s := c.schema(node{"$", v})
	if len(c.errs) > 0 {
		return nil, c.errs
	}
	return s, nil
}

// schema parses the schema at n and records each fault it finds.
func (c *checker) schema(n node) *Schema {
	s := &Schema{}
	if !c.object(n) {
		return s
	}
	if !n.has("type") {
		c.fail(n.at("type"), "is required")
	}
	for _, key := range n.keys() {
		kw := n.at(key)
		switch key {
		case "$schema":
			c.isString(kw)
		case "type":
			names := []node{kw}
			if _, ok := kw.value.([]any); ok {
				names = kw.items()
				if len(names) == 0 {
					c.fail(kw, "must name a type")
				}
			}
			for _, name := range names {
				c.oneOf(name, typeNames...)
				s.types = append(s.types, name.text())
			}
		case "enum":
			if s.enum, _ = kw.value.([]any); len(s.enum) == 0 {
				c.fail(kw, "must be a non-empty array")
			}
		case "required":
			c.array(kw)
			for _, name := range kw.items() {
				c.isString(name)
				s.required = append(s.required, name.text())
			}
		case "properties":
			c.object(kw)
			s.properties = map[string]*Schema{}
			for _, name := range kw.keys() {
				s.properties[name] = c.schema(kw.at(name))
			}
		case "additionalProperties":
			open, ok := kw.value.(bool)
			if !ok {
				c.fail(kw, "must be true or false")
			}
			s.closed = !open
		case "items":
			s.items = c.schema(kw)
		case "minimum":
			limit, ok := kw.value.(float64)
			if !ok {
				c.fail(kw, "must be a number")
			}
			s.minimum = &limit
		default:
			c.fail(kw, "unsupported schema keyword")
		}
	}
	return s
}

// conforms records each place where n does not satisfy s.
func (c *checker) conforms(n node, s *Schema) {
	if !slices.ContainsFunc(s.types, n.isType) {
		c.fail(n, "must be %s, not %s", strings.Join(s.types, " or "), typeOf(n.value))
		return
	}
	if s.enum != nil && !slices.ContainsFunc(s.enum, func(e any) bool { return reflect.DeepEqual(e, n.value) }) {
		c.fail(n, "must be one of %s", compact(s.enum))
	}
	switch v := n.value.(type) {
	case map[string]any:
		for _, key := range s.required {
			if !n.has(key) {
				c.fail(n.at(key), "is required")
			}
		}
		if s.closed {
			c.only(n, slices.Collect(maps.Keys(s.properties))...)
		}
		for _, key := range n.keys() {
			if property, ok := s.properties[key]; ok {
				c.conforms(n.at(key), property)
			}
		}
	case []any:
		if s.items != nil {
			for _, item := range n.items() {
				c.conforms(item, s.items)
			}
		}
	case float64:
		if s.minimum != nil && v < *s.minimum {
			c.fail(n, "must be at least %v", *s.minimum)
		}
	}
}

// isType reports whether n's value has the JSON Schema type t. As in JSON
// Schema, 1.0 is an integer.
func (n node) isType(t string) bool {
	if t == "integer" {
		v, ok := n.value.(float64)
		return ok && v == math.Trunc(v)
	}
	return typeOf(n.value) == t
}

// typeOf names the type of a decoded JSON value.
func typeOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	default:
		return "object"
	}
}

// compact renders a decoded JSON value on one line.
func compact(v any) string {
	data, _ := json.Marshal(v) // a decoded value always encodes
	return string(data)
}
