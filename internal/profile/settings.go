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
		var l Layer
		// The file's keys that hold its Layer.
		fields := map[string]any{"roles": &l.Roles, "budgets": &l.Budgets, "models": &l.Models, "ci": &l.CI}
		for k, into := range fields {
			if raw, ok := doc[k]; ok {
				if err := json.Unmarshal(raw, into); err != nil {
					return err
				}
			}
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
		if _, err := Resolve(Layer{}, Layer{}, l); err != nil {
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
		if _, err := Resolve(Layer{}, next.Layer, settings); err != nil {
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
