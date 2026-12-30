package profile

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"prodcaptain/internal/schema"
)

// Permissions are what the operator allowed for the project (#332; J1.7):
// only the operator writes them. A profile with no `permissions` key grants
// nothing, and no agent step is told of them.
type Permissions struct {
	// Downloads lets a run's preparation download tools, packages and
	// dependencies into ProdCaptain's folders for the project.
	Downloads bool `json:"downloads,omitempty"`
}

// Permissions are the profile's permissions: none granted when it has none.
func (p *Profile) Permissions() (Permissions, error) {
	var shape struct {
		Permissions Permissions `json:"permissions"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return Permissions{}, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return shape.Permissions, nil
}

// SetDownloads records the operator's answer to the downloads permission
// (#349; J1.7): only the operator writes it, with `prodcaptain setup`. It
// keeps every other key of the profile and refreshes p.
func SetDownloads(home string, p *Profile, allowed bool) error {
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
		perm, _ := doc["permissions"].(map[string]any)
		if perm == nil {
			perm = map[string]any{}
		}
		if allowed {
			perm["downloads"] = true
		} else {
			delete(perm, "downloads")
		}
		if len(perm) == 0 {
			delete(doc, "permissions")
		} else {
			doc["permissions"] = perm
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
