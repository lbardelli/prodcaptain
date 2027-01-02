package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/schema"
)

// settingsPath is the user settings file. It applies to every project.
func settingsPath(home string) string { return filepath.Join(home, "config.json") }

// LoadSettings reads the user settings. With no file, nothing is set.
func LoadSettings(home string) (Layer, error) {
	path := settingsPath(home)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Layer{}, nil
	}
	if err != nil {
		return Layer{}, err
	}
	return parseSettings(path, data)
}

func parseSettings(path string, data []byte) (Layer, error) {
	var l Layer
	if err := decode("settings", data, &l); err != nil {
		return Layer{}, fmt.Errorf("settings %s: %w", path, err)
	}
	return l, nil
}

// Set changes one user setting; an empty value removes it. A change that would
// leave the file invalid, such as a budget above its ceiling, or a role on an
// effort its listed model doesn't support, is refused and writes nothing. The
// file's other keys, such as the accounts, stay as they are.
func Set(home, key, value string) error {
	return UpdateSettings(home, func(doc map[string]json.RawMessage) error {
		var l, old Layer
		// The file's keys that hold its Layer.
		fields := map[string]any{"roles": &l.Roles, "budgets": &l.Budgets, "models": &l.Models, "ci": &l.CI}
		for k, into := range fields {
			if raw, ok := doc[k]; ok {
				if err := json.Unmarshal(raw, into); err != nil {
					return err
				}
			}
		}
		if data, err := json.Marshal(l); err != nil {
			return err
		} else if err := json.Unmarshal(data, &old); err != nil {
			return err
		}
		if err := l.set(key, value); err != nil {
			return err
		}
		data, err := json.Marshal(l)
		if err != nil {
			return err
		}
		if err := schema.Validate(nil, "settings", data); err != nil {
			return err
		}
		if err := checkWrite(merge(Layer{}, Layer{}, old), merge(Layer{}, Layer{}, l)); err != nil {
			return err
		}
		if err := checkProjects(home, key, old, l); err != nil {
			return err
		}
		var layer map[string]json.RawMessage
		if err := json.Unmarshal(data, &layer); err != nil {
			return err
		}
		for k := range fields {
			delete(doc, k)
		}
		maps.Copy(doc, layer)
		return nil
	})
}

// checkWrite checks the roles a write leaves, after, as Resolve does, with
// before the roles as they were: a role whose model belongs to another
// provider (#93) refuses the write only when the write made it so, so the
// fix of one such role is taken while another is still to fix, and run and
// doctor report that one. Any other error refuses the write.
func checkWrite(before, after Layer) error {
	for _, name := range slices.Sorted(maps.Keys(after.Roles)) {
		if err := newRoleError(before, after, name); err != nil {
			return err
		}
	}
	return nil
}

// newRoleError is the error CheckRole gives role name in after, unless it
// is the same model mismatch (#93) the role had in before.
func newRoleError(before, after Layer, name string) error {
	err := CheckRole(after.Models, name, after.Roles[name])
	var now, was *ModelError
	if errors.As(err, &now) && errors.As(CheckRole(before.Models, name, before.Roles[name]), &was) && *now == *was {
		return nil
	}
	return err
}

// checkProjects refuses settings, from old, that give a project's role, as
// the project's next run merges it, a model of another provider than the one
// the role runs (#93), when key is a role's CLI or model or a model list's:
// the projects the change affects. A role the settings already gave such a
// model is left to run and doctor to report. A profile that can't be read is
// the profiles check's to report.
func checkProjects(home, key string, old, settings Layer) error {
	parts := strings.Split(key, ".")
	roleKey := len(parts) == 3 && parts[0] == "roles" && (parts[2] == "cli" || parts[2] == "model")
	if !roleKey && parts[0] != "models" {
		return nil
	}
	entries, err := os.ReadDir(projectsDir(home))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		id, isProfile := strings.CutSuffix(e.Name(), ".json")
		if !isProfile || e.IsDir() {
			continue
		}
		p, err := Load(home, id)
		if err != nil {
			continue
		}
		before, after := merge(Layer{}, p.Layer, old), merge(Layer{}, p.Layer, settings)
		for _, name := range slices.Sorted(maps.Keys(after.Roles)) {
			var me *ModelError
			if err := newRoleError(before, after, name); errors.As(err, &me) {
				return fmt.Errorf("project %s: %w", p.ID, err)
			}
		}
	}
	return nil
}

// SetProject changes one role field, budget or the CI mode of the profile p,
// roles.<role>.<field>, budgets.<name> or ci.mode, as Set changes a user
// setting; an
// empty value removes it, so the settings or the default apply to the project
// again (#272). It is checked as Set checks a setting: an unknown key, effort
// or number, a budget above its ceiling, and a role that, merged with the user
// settings as a run merges them, runs a model the lists give another provider
// or an effort its listed model doesn't support. A project's model lists are
// not changed here. A refusal writes nothing. Every other key of the profile
// keeps its value, and the file its permissions. p is read again.
func SetProject(home string, p *Profile, key, value string) error {
	if field, ok := strings.CutPrefix(key, GitHubProjectKey+"."); ok {
		if field == "" {
			// Only the exact key github.project changes the whole Project.
			return fmt.Errorf("%s: the keys of the Project are %s.owner, %s.number and %s.status, or %s <owner>/<number> for the whole Project", key, GitHubProjectKey, GitHubProjectKey, GitHubProjectKey, GitHubProjectKey)
		}
		return setGitHubProject(home, p, key, field, value)
	}
	if key == GitHubProjectKey {
		return setGitHubProject(home, p, key, "", value)
	}
	if _, _, _, ok := modelKey(key); ok {
		return fmt.Errorf("%s: a project's own model lists are not changed here: edit them in %s, or list the model in your settings with prodcaptain config set", key, p.Path)
	}
	var check Layer
	if err := check.set(key, value); err != nil {
		return err
	}
	settings, err := LoadSettings(home)
	if err != nil {
		return err
	}
	parts := strings.Split(key, ".")
	next := &Profile{Path: p.Path}
	err = update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, fs.ErrNotExist)
		}
		prev := &Profile{}
		if err := decode("profile-1", old, prev); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		before, err := encode(doc)
		if err != nil {
			return nil, err
		}
		group, _ := doc[parts[0]].(map[string]any)
		if group == nil {
			group = map[string]any{}
		}
		switch parts[0] {
		case "budgets", "ci":
			if value == "" {
				delete(group, parts[1])
			} else if parts[0] == "budgets" {
				group[parts[1]] = check.Budgets[parts[1]]
			} else {
				group[parts[1]] = value
			}
		default:
			role, _ := group[parts[1]].(map[string]any)
			if role == nil {
				role = map[string]any{}
			}
			if value == "" {
				delete(role, parts[2])
			} else {
				role[parts[2]] = value
			}
			if len(role) == 0 {
				delete(group, parts[1])
			} else {
				group[parts[1]] = role
			}
		}
		if len(group) == 0 {
			delete(doc, parts[0])
		} else {
			doc[parts[0]] = group
		}
		out, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := decode("profile-1", out, next); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		if err := checkWrite(merge(Layer{}, prev.Layer, settings), merge(Layer{}, next.Layer, settings)); err != nil {
			return nil, err
		}
		if bytes.Equal(out, before) {
			// Nothing changed: the file stays byte for byte.
			out = old
		}
		next.Doc = out
		return out, nil
	})
	if err != nil {
		return err
	}
	*p = *next
	return nil
}

// UpdateSettings changes the user settings file as change says, under its
// lock. change gets the file's top-level keys, none when there is no file,
// and changes them in place. A result the settings rules refuse writes
// nothing.
func UpdateSettings(home string, change func(doc map[string]json.RawMessage) error) error {
	path := settingsPath(home)
	return update(path, path+".lock", func(old []byte) ([]byte, error) {
		doc := map[string]json.RawMessage{}
		if old != nil {
			if _, err := parseSettings(path, old); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(old, &doc); err != nil {
				return nil, fmt.Errorf("settings %s: %w", path, err)
			}
		}
		if err := change(doc); err != nil {
			return nil, err
		}
		data, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := decode("settings", data, &Layer{}); err != nil {
			return nil, err
		}
		return data, nil
	})
}

// SettingsValue is the value of one top-level key of the user settings file,
// nil when the file or the key is absent. The file is validated first.
func SettingsValue(home, key string) (json.RawMessage, error) {
	path := settingsPath(home)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := parseSettings(path, data); err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("settings %s: %w", path, err)
	}
	return doc[key], nil
}

// SettingsPath is the user settings file in ProdCaptain's folder home.
func SettingsPath(home string) string { return settingsPath(home) }

// GitHubProjectKey is the prefix of the keys profile set takes for the
// GitHub Project issues are placed on: github.project.owner, .number and
// .status (#65).
const GitHubProjectKey = "github.project"

// setGitHubProject changes one field of the profile's github.project: owner,
// number or status. An empty status removes the status; an empty owner or
// number removes the Project, which names nothing without either. The number is a whole number from 1. Every
// other key of the profile keeps its value, and the file its permissions.
func setGitHubProject(home string, p *Profile, key, field, value string) error {
	owner, num, whole := "", 0, field == ""
	switch field {
	case "":
		// github.project <owner>/<number>: the whole Project at once, which
		// is the way to set one on a profile that has none (#65).
		if value != "" {
			o, n, ok := strings.Cut(value, "/")
			v, err := strconv.Atoi(n)
			if !ok || o == "" || strings.TrimSpace(o) != o || strings.ContainsAny(o, "\r\n/") || err != nil || v < 1 || strconv.Itoa(v) != n {
				return fmt.Errorf("%s: %q is not <owner>/<number>, as the Project's link gives them", key, value)
			}
			owner, num = o, v
		}
	case "owner":
		if value != strings.TrimSpace(value) || strings.ContainsAny(value, "\r\n/") {
			return fmt.Errorf("%s: give the name as it is, without spaces around it or a slash", key)
		}
	case "status":
		// Any non-blank name the profile schema accepts, a slash or
		// surrounding space included; the schema refuses a blank one below.
	case "number":
		if n, err := strconv.Atoi(value); value != "" && (err != nil || n < 1 || strconv.Itoa(n) != value) {
			return fmt.Errorf("%s: %q is not a Project number: give a whole number from 1, as the Project's link ends", key, value)
		}
	default:
		return fmt.Errorf("%s: the keys of the Project are %s.owner, %s.number and %s.status", key, GitHubProjectKey, GitHubProjectKey, GitHubProjectKey)
	}
	next := &Profile{Path: p.Path}
	err := update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, fs.ErrNotExist)
		}
		if err := decode("profile-1", old, &Profile{}); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		before, err := encode(doc)
		if err != nil {
			return nil, err
		}
		gh, _ := doc["github"].(map[string]any)
		if gh == nil {
			gh = map[string]any{}
		}
		proj, _ := gh["project"].(map[string]any)
		if proj == nil {
			proj = map[string]any{}
		}
		switch {
		case whole && value == "":
			proj = nil
		case whole:
			proj["owner"], proj["number"] = owner, json.Number(strconv.Itoa(num))
		case value == "" && field != "status":
			// Without its owner or number a Project names nothing.
			proj = nil
		case value == "":
			delete(proj, field)
		case field == "number":
			n, _ := strconv.Atoi(value)
			proj[field] = json.Number(strconv.Itoa(n))
		default:
			proj[field] = value
		}
		if len(proj) == 0 {
			delete(gh, "project")
		} else {
			gh["project"] = proj
		}
		doc["github"] = gh
		out, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := decode("profile-1", out, next); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		if bytes.Equal(out, before) {
			out = old
		}
		next.Doc = out
		return out, nil
	})
	if err != nil {
		return err
	}
	*p = *next
	return nil
}

// GitHubProject is the github.project of the profile's document: its owner,
// number and Status, with ok false when it names none.
func (p *Profile) GitHubProject() (owner string, number int, status string, ok bool) {
	var shape struct {
		GitHub struct {
			Project *struct {
				Owner  string `json:"owner"`
				Number int    `json:"number"`
				Status string `json:"status"`
			} `json:"project"`
		} `json:"github"`
	}
	if json.Unmarshal(p.Doc, &shape) != nil || shape.GitHub.Project == nil {
		return "", 0, "", false
	}
	c := shape.GitHub.Project
	return c.Owner, c.Number, c.Status, true
}
