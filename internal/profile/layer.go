package profile

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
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

// Model is one model of a provider's list: its ID, as the CLI takes it, a
// label for people, the efforts it supports and its family, which review
// independence compares. An empty field is not known: an unlisted effort is
// then not refused, and the family is told from the ID.
type Model struct {
	ID      string   `json:"id"`
	Label   string   `json:"label,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
	Family  string   `json:"family,omitempty"`
}

// Layer is one source of selections: a run override, a profile, the user
// settings or the built-in defaults. A budget that is present is set, also
// when it is 0. Models are listed by provider, and a layer that lists a
// provider replaces the list of the layers below it.
type Layer struct {
	Roles   map[string]Role    `json:"roles,omitempty"`
	Budgets map[string]int     `json:"budgets,omitempty"`
	Models  map[string][]Model `json:"models,omitempty"`
	CI      CI                 `json:"ci,omitzero"`
}

// CI is where a project's CI runs (J1.6, ADR-029): its mode, CIHosted or
// CILocal, "" when the layer doesn't set it.
type CI struct {
	Mode string `json:"mode,omitempty"`
}

// The CI modes (ADR-029). CIHosted, the default, keeps the repository's
// hosted workflow for every pull request. CILocal has a pull request from one
// of the repository's own branches count the checks a run certified on the
// operator's Mac, posted on its head as a commit status, in place of the
// hosted jobs that would run them again.
const (
	CIHosted = "hosted"
	CILocal  = "local"

	// CIModeKey is the CI mode's key, as config set and profile set take it.
	CIModeKey = "ci.mode"

	// LocalCIContext is the commit status a run in Local CI posts on the
	// head it certified, which the repository's workflow reads.
	LocalCIContext = "prodcaptain/local-ci"
	// LocalCIVariable is the repository's Actions variable that, set to
	// CILocal by the operator, has its workflow leave the checks a run
	// certifies to the operator's Mac, for its own pull requests.
	LocalCIVariable = "PRODCAPTAIN_CI"
)

// CIModes are the CI modes, in the order people choose from them.
var CIModes = schema.CIModes

// Listed is the model with the given ID in provider's list.
func Listed(models map[string][]Model, provider, id string) (Model, bool) {
	i := slices.IndexFunc(models[provider], func(m Model) bool { return m.ID == id })
	if i < 0 {
		return Model{}, false
	}
	return models[provider][i], true
}

// UnknownFamily is the family of a model ID ModelFamily can't place.
const UnknownFamily = "unknown"

var oSeries = regexp.MustCompile(`^o[0-9]`)

// ModelFamily is the family of a model ID: anthropic, openai or google, or
// UnknownFamily. Review independence compares it, and ModelProvider tells a
// model's provider from it.
func ModelFamily(model string) string {
	m := strings.ToLower(model)
	switch {
	case m == "":
		return UnknownFamily
	case strings.Contains(m, "claude") || strings.HasPrefix(m, "opus") || strings.HasPrefix(m, "sonnet") ||
		strings.HasPrefix(m, "haiku") || strings.HasPrefix(m, "fable"):
		return "anthropic"
	case strings.HasPrefix(m, "gpt") || oSeries.MatchString(m) ||
		strings.Contains(m, "codex") || strings.HasPrefix(m, "chatgpt"):
		return "openai"
	case strings.HasPrefix(m, "gemini"):
		return "google"
	}
	return UnknownFamily
}

// ModelProvider is the provider whose models the ID clearly names (#93), as
// its family tells: claude for an Anthropic model, such as claude-opus-5-5
// or sonnet, and codex for an OpenAI one, such as gpt-6.2-sol or o3. It is
// "" for any other ID, whose provider can't be told.
func ModelProvider(id string) string {
	switch ModelFamily(id) {
	case "anthropic":
		return "claude"
	case "openai":
		return "codex"
	}
	return ""
}

// ModelError is a role whose model belongs to another provider than the one
// the role runs: the lists name it under that provider, or its ID does.
type ModelError struct {
	Role, Model string
	// Of is the provider the model belongs to, and Runs the one the role runs.
	Of, Runs string
}

func (e *ModelError) Error() string {
	return fmt.Sprintf("roles.%s.model: %s is a %s model, and the role runs %s", e.Role, e.Model, e.Of, e.Runs)
}

// CheckRole is checkModel for one role of a merged layer's.
func CheckRole(models map[string][]Model, name string, r Role) error {
	return checkModel(models, name, r.CLI, r.Model, r.Effort)
}

// checkModel refuses a role's model that belongs to another provider, as the
// lists say or, when no list names it, as its ID tells (ModelProvider), and
// an effort its listed model doesn't support. Any other model is the CLI's to
// accept or refuse. A model listed under the role's provider is taken.
func checkModel(models map[string][]Model, role, provider, model, effort string) error {
	if model == "" {
		return nil
	}
	m, listed := Listed(models, provider, model)
	if !listed {
		for _, other := range slices.Sorted(maps.Keys(models)) {
			if _, ok := Listed(models, other, model); ok && other != provider {
				return &ModelError{Role: role, Model: model, Of: other, Runs: provider}
			}
		}
		if of := ModelProvider(model); of != "" && of != provider {
			return &ModelError{Role: role, Model: model, Of: of, Runs: provider}
		}
		return nil
	}
	if effort != "" && len(m.Efforts) > 0 && !slices.Contains(m.Efforts, effort) {
		return fmt.Errorf("roles.%s.effort: %s supports %s, not %s", role, model, strings.Join(m.Efforts, ", "), effort)
	}
	return nil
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
	}, Budgets: map[string]int{}, CI: CI{Mode: CIHosted}}
	for name, b := range schema.Budgets {
		l.Budgets[name] = b.Default
	}
	return l
}

// Resolve merges the layers field by field: the run override, then the profile,
// then the settings, then the built-in defaults. So a profile that sets only a
// role's CLI keeps the model the settings give that role. A provider's model
// list comes whole from the first layer that lists the provider.
//
// Load and LoadSettings have validated their layers. The override comes from a
// command, so it is validated here, budget ceilings included. The merged roles
// are checked against the merged model lists.
func Resolve(override, profile, settings Layer) (Layer, error) {
	data, err := json.Marshal(override)
	if err != nil {
		return Layer{}, err
	}
	if err := schema.Validate(nil, "settings", data); err != nil {
		return Layer{}, fmt.Errorf("run override: %w", err)
	}
	merged := merge(override, profile, settings)
	if err := checkRoles(merged); err != nil {
		return Layer{}, err
	}
	return merged, nil
}

// The layers a value of the next run comes from, as Explain names them. The
// default is the built-in one, or the CLI's own when Defaults sets none.
const (
	FromProject  = "project"
	FromSettings = "settings"
	FromDefault  = "default"
)

// Explain is what the next run of a project would pin, as Resolve gives it
// with no run override: the merged layer, the layer each key of Keys comes
// from (FromProject, FromSettings or FromDefault), and the error Resolve would
// refuse the run with, nil when none. The merged layer is given also with an
// error, so the operator sees what to change (#272).
func Explain(profile, settings Layer) (merged Layer, sources map[string]string, err error) {
	merged = merge(Layer{}, profile, settings)
	sources = make(map[string]string, len(Keys()))
	for _, key := range Keys() {
		sources[key] = FromDefault
		if v, _ := profile.Get(key); v != nil {
			sources[key] = FromProject
		} else if v, _ := settings.Get(key); v != nil {
			sources[key] = FromSettings
		}
	}
	return merged, sources, checkRoles(merged)
}

// merge is Resolve's merge, unchecked.
func merge(override, profile, settings Layer) Layer {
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
		if layer.CI.Mode != "" {
			merged.CI.Mode = layer.CI.Mode
		}
		if len(layer.Models) > 0 && merged.Models == nil {
			merged.Models = map[string][]Model{}
		}
		maps.Copy(merged.Models, layer.Models)
	}
	return merged
}

// checkRoles checks the merged roles against the merged model lists.
func checkRoles(merged Layer) error {
	for _, name := range slices.Sorted(maps.Keys(merged.Roles)) {
		r := merged.Roles[name]
		if err := checkModel(merged.Models, name, r.CLI, r.Model, r.Effort); err != nil {
			return err
		}
	}
	return nil
}

// Keys are the fixed names Get and set take: roles.<role>.<field>,
// budgets.<name> and ci.mode. They also take models.<provider>, for a provider's list,
// and models.<provider>.<id>[.<label|efforts|family>], for one model.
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
	return append(keys, CIModeKey)
}

// modelKey splits models.<provider>[.<id>[.<field>]]. A model ID may hold
// dots, so a last segment that names a field is the field: the schema refuses
// an ID that ends in one, so each key names one model and field.
func modelKey(key string) (provider, id, field string, ok bool) {
	rest, ok := strings.CutPrefix(key, "models.")
	if !ok {
		return "", "", "", false
	}
	provider, id, _ = strings.Cut(rest, ".")
	if !slices.Contains(schema.Providers, provider) {
		return "", "", "", false
	}
	if i := strings.LastIndex(id, "."); i >= 0 && slices.Contains(schema.ModelFields, id[i+1:]) {
		id, field = id[:i], id[i+1:]
	}
	if field != "" && id == "" {
		return "", "", "", false
	}
	return provider, id, field, true
}

// Get returns the value at key: a string, an int, a list of strings, a model or
// a provider's model list, or nil when it is not set.
func (l Layer) Get(key string) (any, error) {
	if provider, id, field, ok := modelKey(key); ok {
		if id == "" {
			if list, listed := l.Models[provider]; listed {
				return list, nil
			}
			return nil, nil
		}
		m, listed := Listed(l.Models, provider, id)
		switch {
		case !listed:
			return nil, nil
		case field == "":
			return m, nil
		case field == "label" && m.Label != "":
			return m.Label, nil
		case field == "efforts" && len(m.Efforts) > 0:
			return m.Efforts, nil
		case field == "family" && m.Family != "":
			return m.Family, nil
		}
		return nil, nil
	}
	if !slices.Contains(Keys(), key) {
		return nil, unknownKey(key)
	}
	if key == CIModeKey {
		if l.CI.Mode != "" {
			return l.CI.Mode, nil
		}
		return nil, nil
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

// setModel sets one field of a listed model, adding the model last to its
// provider's list when it isn't listed. efforts takes a comma-separated list.
// An empty value removes the field, or with no field the model; the last
// model removed removes the provider's list.
func (l *Layer) setModel(key, provider, id, field, value string) error {
	if id == "" {
		return fmt.Errorf("%s: name a model, as models.%s.<id>.<%s>", key, provider, strings.Join(schema.ModelFields, "|"))
	}
	list := slices.Clone(l.Models[provider])
	i := slices.IndexFunc(list, func(m Model) bool { return m.ID == id })
	switch {
	case field == "" && value != "":
		return fmt.Errorf("%s: set one of the model's fields, as %s.<%s>, or give an empty value to remove the model", key, key, strings.Join(schema.ModelFields, "|"))
	case field == "" && i < 0:
		return nil
	case field == "":
		list = slices.Delete(list, i, i+1)
	default:
		if i < 0 {
			if value == "" {
				return nil
			}
			list = append(list, Model{ID: id})
			i = len(list) - 1
		}
		m := &list[i]
		switch field {
		case "label":
			m.Label = value
		case "family":
			m.Family = value
		case "efforts":
			m.Efforts = nil
			for e := range strings.SplitSeq(value, ",") {
				if e = strings.TrimSpace(e); e != "" {
					m.Efforts = append(m.Efforts, e)
				}
			}
		}
	}
	if l.Models == nil {
		l.Models = map[string][]Model{}
	}
	if len(list) == 0 {
		delete(l.Models, provider)
		return nil
	}
	l.Models[provider] = list
	return nil
}

// set sets the value at key; an empty value removes it. It checks only what
// the document's validation can't see.
func (l *Layer) set(key, value string) error {
	if provider, id, field, ok := modelKey(key); ok {
		return l.setModel(key, provider, id, field, value)
	}
	if !slices.Contains(Keys(), key) {
		return unknownKey(key)
	}
	if key == CIModeKey {
		if value != "" && !slices.Contains(CIModes, value) {
			return fmt.Errorf("%s: %q is not a CI mode: use %s, for GitHub-hosted CI, or %s, for Local CI", key, value, CIHosted, CILocal)
		}
		l.CI.Mode = value
		return nil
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
	// The document's validation takes any effort: a run refuses an unknown
	// one, so a setting refuses it first (#272).
	if parts[2] == "effort" && value != "" && !slices.Contains(schema.Efforts, value) {
		return fmt.Errorf("%s: %q is not an effort: use %s", key, value, strings.Join(schema.Efforts, ", "))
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
	return fmt.Errorf("unknown setting %q: use roles.<role>.<%s>, where the role is %s; budgets.<name>, where the name is %s; %s, which is %s; or models.<provider>.<id>.<%s>, where the provider is %s", key,
		strings.Join(roleFields, "|"),
		strings.Join(slices.Sorted(maps.Keys(d.Roles)), ", "),
		strings.Join(slices.Sorted(maps.Keys(d.Budgets)), ", "),
		CIModeKey, strings.Join(CIModes, " or "),
		strings.Join(schema.ModelFields, "|"),
		strings.Join(schema.Providers, ", "))
}
