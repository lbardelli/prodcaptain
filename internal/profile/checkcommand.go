package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"prodcaptain/internal/schema"
)

// ErrCheckChanged is a check whose command is not the one a change was made
// for.
var ErrCheckChanged = errors.New("the check's command is not the one the change was proposed for")

// SetCheckCommand changes the command of check id from `from` to `to`, only
// when the check still has `from` (#356; J1.7): the operator confirmed it
// with `prodcaptain setup`, and nothing else of the check changes. It keeps
// every other key of the profile and refreshes p.
func SetCheckCommand(home string, p *Profile, id, from, to string) error {
	var written []byte
	err := update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, fs.ErrNotExist)
		}
		dec := json.NewDecoder(strings.NewReader(string(old)))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		list, _ := doc["checks"].([]any)
		done := false
		for _, e := range list {
			entry, _ := e.(map[string]any)
			if entry == nil || entry["id"] != id {
				continue
			}
			if entry["command"] != from {
				return nil, fmt.Errorf("check %s: %w", id, ErrCheckChanged)
			}
			entry["command"] = to
			done = true
		}
		if !done {
			return nil, fmt.Errorf("profile %s has no check %s", p.Path, id)
		}
		out, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := schema.Validate(nil, "profile-1", out); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		written = out
		return out, nil
	})
	if err != nil {
		return err
	}
	p.Doc = written
	return nil
}
