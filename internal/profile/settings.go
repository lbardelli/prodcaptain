package profile

import (
	"errors"
	"fmt"
	"io/fs"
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
// writes nothing.
func Set(home, key, value string) error {
	path := settingsPath(home)
	return update(path, path+".lock", func(old []byte) ([]byte, error) {
		var l Layer
		if old != nil {
			var err error
			if l, err = parseSettings(path, old); err != nil {
				return nil, err
			}
		}
		if err := l.set(key, value); err != nil {
			return nil, err
		}
		data, err := encode(l)
		if err != nil {
			return nil, err
		}
		if err := decode("settings", data, &Layer{}); err != nil {
			return nil, err
		}
		return data, nil
	})
}
