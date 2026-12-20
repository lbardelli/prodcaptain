package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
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
// leave the file invalid, such as a budget above its ceiling, is refused and
// writes nothing. The file's other keys, such as the accounts, stay as they
// are.
func Set(home, key, value string) error {
	return UpdateSettings(home, func(doc map[string]json.RawMessage) error {
		var l Layer
		if raw, ok := doc["roles"]; ok {
			if err := json.Unmarshal(raw, &l.Roles); err != nil {
				return err
			}
		}
		if raw, ok := doc["budgets"]; ok {
			if err := json.Unmarshal(raw, &l.Budgets); err != nil {
				return err
			}
		}
		if err := l.set(key, value); err != nil {
			return err
		}
		data, err := json.Marshal(l)
		if err != nil {
			return err
		}
		var layer map[string]json.RawMessage
		if err := json.Unmarshal(data, &layer); err != nil {
			return err
		}
		delete(doc, "roles")
		delete(doc, "budgets")
		maps.Copy(doc, layer)
		return nil
	})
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
