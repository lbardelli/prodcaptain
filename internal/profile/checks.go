package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Check is one of a profile's checks. Load has validated it.
type Check struct {
	ID       string `json:"id"`
	Command  string `json:"command"`
	Required bool   `json:"required"`
	TimeoutS int    `json:"timeout_s"`
	// NotApplicableReason, when set, says why the check is not run here.
	NotApplicableReason *string `json:"not_applicable_reason"`
	// Network lets the check reach the network from the check sandbox
	// (ADR-014). Every other check runs with none.
	Network bool `json:"network"`
}

// Checks are the profile's checks, in its order.
func (p *Profile) Checks() ([]Check, error) {
	var shape struct {
		Checks []Check `json:"checks"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return nil, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return shape.Checks, nil
}

// SHA256 is the sha256 of the profile file as it was read, in lower-case hex.
func (p *Profile) SHA256() string {
	sum := sha256.Sum256(p.Doc)
	return hex.EncodeToString(sum[:])
}
