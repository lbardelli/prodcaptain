package profile

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/schema"
)

// Role selects the agent of one role. An empty field is not set: the next layer
// decides, and after the last one the CLI's own default applies. Label names
// the sign-in for people; it never selects one.
type Role struct {
	CLI    string `json:"cli,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Label  string `json:"label,omitempty"`
}

// roleFields are the fields of a role, each resolved on its own.
var roleFields = []string{"cli", "model", "effort", "label"}

// field is the named one of roleFields, or nil.
func (r *Role) field(name string) *string {
	switch name {
	case "cli":
		return &r.CLI
	case "model":
		return &r.Model
	case "effort":
		return &r.Effort
	case "label":
		return &r.Label
	}
	return nil
}

// Layer is one source of selections: a run override, a profile, the user
// settings or the built-in defaults. A budget that is present is set, also
// when it is 0.
type Layer struct {
	Roles   map[string]Role `json:"roles,omitempty"`
	Budgets map[string]int  `json:"budgets,omitempty"`
}

// Defaults are the built-in defaults. They set the CLI of every role and every
// budget, so they also name all the roles and budgets there are.
func Defaults() Layer {
	l := Layer{Roles: map[string]Role{
		"implementer": {CLI: "claude"},
		"designer":    {CLI: "claude"},
		"reviewer":    {CLI: "codex"},
		"challenger":  {CLI: "claude"},
		"verifier":    {CLI: "claude"},
		"drafter":     {CLI: "claude"},
	}, Budgets: map[string]int{}}
	for name, b := range schema.Budgets {
		l.Budgets[name] = b.Default
	}
	return l
}

// Resolve merges the layers field by field: the run override, then the profile,
// then the settings, then the built-in defaults. So a profile that sets only a
// role's CLI keeps the model the settings give that role.
//
// Load and LoadSettings have validated their layers. The override comes from a
// command, so it is validated here, budget ceilings included.
func Resolve(override, profile, settings Layer) (Layer, error) {
	data, err := json.Marshal(override)
	if err != nil {
		return Layer{}, err
	}
	if err := schema.Validate(nil, "settings", data); err != nil {
		return Layer{}, fmt.Errorf("run override: %w", err)
	}
	merged := Defaults()
	for _, layer := range []Layer{settings, profile, override} { // the last one wins
		for name, role := range merged.Roles {
			from := layer.Roles[name]
			for _, f := range roleFields {
				if v := *from.field(f); v != "" {
					*role.field(f) = v
				}
			}
			merged.Roles[name] = role
		}
		maps.Copy(merged.Budgets, layer.Budgets)
	}
	return merged, nil
}

// Keys are the names Get and set take: roles.<role>.<field> and budgets.<name>.
func Keys() []string {
	var keys []string
	d := Defaults()
	for _, role := range slices.Sorted(maps.Keys(d.Roles)) {
		for _, f := range roleFields {
			keys = append(keys, "roles."+role+"."+f)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Budgets)) {
		keys = append(keys, "budgets."+name)
	}
	return keys
}

// Get returns the value at key: a string or an int, or nil when it is not set.
func (l Layer) Get(key string) (any, error) {
	if !slices.Contains(Keys(), key) {
		return nil, unknownKey(key)
	}
	parts := strings.Split(key, ".")
	if parts[0] == "budgets" {
		if n, ok := l.Budgets[parts[1]]; ok {
			return n, nil
		}
		return nil, nil
	}
	role := l.Roles[parts[1]]
	if v := *role.field(parts[2]); v != "" {
		return v, nil
	}
	return nil, nil
}

// set sets the value at key; an empty value removes it. It checks only what
// the document's validation can't see.
func (l *Layer) set(key, value string) error {
	if !slices.Contains(Keys(), key) {
		return unknownKey(key)
	}
	parts := strings.Split(key, ".")
	name := parts[1]
	if parts[0] == "budgets" {
		if value == "" {
			delete(l.Budgets, name)
			return nil
		}
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s takes a whole number, not %q", key, value)
		}
		if l.Budgets == nil {
			l.Budgets = map[string]int{}
		}
		l.Budgets[name] = n
		return nil
	}
	role := l.Roles[name]
	*role.field(parts[2]) = value
	if role == (Role{}) {
		delete(l.Roles, name)
		return nil
	}
	if l.Roles == nil {
		l.Roles = map[string]Role{}
	}
	l.Roles[name] = role
	return nil
}

func unknownKey(key string) error {
	d := Defaults()
	return fmt.Errorf("unknown setting %q: use roles.<role>.<%s>, where the role is %s, or budgets.<name>, where the name is %s", key,
		strings.Join(roleFields, "|"),
		strings.Join(slices.Sorted(maps.Keys(d.Roles)), ", "),
		strings.Join(slices.Sorted(maps.Keys(d.Budgets)), ", "))
}
