package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Lifecycles a profile can be in: an active project delivers issues, and a
// project in inception is still being set up.
const (
	LifecycleActive    = "active"
	LifecycleInception = "inception"
)

// DefaultPlansDir is where plans and their contract manifests go when the
// profile names no context.plans_dir.
const DefaultPlansDir = "docs/plans/"

// Doc is one of a profile's contract documents, by its role. An adr_dir
// role's path is a folder.
type Doc struct {
	Role    string `json:"role"`
	Path    string `json:"path"`
	Section string `json:"section,omitempty"`
}

// Project is what a profile says about the project's content: its
// lifecycle, the paths a step may change, its contract documents, and whether
// an issue needs an approved contract. Load has validated each value.
type Project struct {
	Lifecycle               string
	AllowedPaths, DenyPaths []string
	RequireContractApproval bool
	Docs                    []Doc
	// ContractsProject is the id of the profile that holds this project's
	// contract documents (context.contracts_project, #182), "" when the
	// project holds its own.
	ContractsProject string
	// PlansDir ends with a slash.
	PlansDir string
}

// Project reads the profile's project content settings, with their defaults:
// an active lifecycle and DefaultPlansDir.
func (p *Profile) Project() (Project, error) {
	var shape struct {
		Lifecycle               string   `json:"lifecycle"`
		AllowedPaths            []string `json:"allowed_paths"`
		DenyPaths               []string `json:"deny_paths"`
		RequireContractApproval bool     `json:"require_contract_approval"`
		Context                 struct {
			Docs             []Doc  `json:"docs"`
			PlansDir         string `json:"plans_dir"`
			ContractsProject string `json:"contracts_project"`
		} `json:"context"`
	}
	if err := json.Unmarshal(p.Doc, &shape); err != nil {
		return Project{}, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	pr := Project{
		Lifecycle: shape.Lifecycle, AllowedPaths: shape.AllowedPaths, DenyPaths: shape.DenyPaths,
		RequireContractApproval: shape.RequireContractApproval, Docs: shape.Context.Docs,
		ContractsProject: shape.Context.ContractsProject,
		PlansDir:         strings.TrimRight(shape.Context.PlansDir, "/") + "/",
	}
	if pr.Lifecycle == "" {
		pr.Lifecycle = LifecycleActive
	}
	if shape.Context.PlansDir == "" {
		pr.PlansDir = DefaultPlansDir
	}
	return pr, nil
}

// Doc is the project's document with the given role, if it has one.
func (pr Project) Doc(role string) (Doc, bool) {
	for _, d := range pr.Docs {
		if d.Role == role {
			return d, true
		}
	}
	return Doc{}, false
}

// Home is ProdCaptain's folder for an environment: PRODCAPTAIN_HOME, else
// ~/.prodcaptain. With neither PRODCAPTAIN_HOME nor HOME set there is none.
func Home(getenv func(string) string) (string, error) {
	if home := getenv("PRODCAPTAIN_HOME"); home != "" {
		return home, nil
	}
	if h := getenv("HOME"); h != "" {
		return filepath.Join(h, ".prodcaptain"), nil
	}
	return "", errors.New("neither PRODCAPTAIN_HOME nor HOME is set, so there is no ProdCaptain home: set HOME, or PRODCAPTAIN_HOME to ProdCaptain's folder")
}
