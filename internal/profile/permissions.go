package profile

import (
	"encoding/json"
	"fmt"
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
