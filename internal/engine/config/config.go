// Package config holds the agent role configuration of one run. It is built
// from the run's pins and from nothing else: no settings file is read here.
package config

import (
	"fmt"
	"slices"
	"strings"

	"prodcaptain/internal/schema"
)

// RolePin is the selection a run pinned for one role, as pins.json records it.
type RolePin struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

// Agent is a named agent. All fields are optional; an agent without Extends
// must supply at least DefaultMode and CLI.
type Agent struct {
	DefaultMode  string
	CLI          string
	Model        string
	Effort       string
	SystemPrompt string
	Extends      string
}

// ResolvedAgent is a fully-merged agent after walking the extends chain.
// Model, Effort, and SystemPrompt may be empty (meaning "not set").
type ResolvedAgent struct {
	DefaultMode  string
	CLI          string
	Model        string
	Effort       string
	SystemPrompt string
}

// Config holds the agents a run's steps name.
type Config struct {
	ActiveAgents map[string]*Agent
	// Executables are the agent CLIs the run's pins recorded, by CLI name:
	// the program each agent launch runs (ADR-015). A run always sets it, if
	// only to an empty map, and a CLI it doesn't name is refused. Nil outside
	// a run: a CLI then runs as agentcli.Executable finds it.
	Executables map[string]string
}

// Executable is the program the run's pins recorded for the CLI called name.
// inRun reports whether the configuration is a run's: in one, an empty path
// is a CLI the pins don't record, which may not run.
func (c *Config) Executable(name string) (path string, inRun bool) {
	if c == nil || c.Executables == nil {
		return "", false
	}
	return c.Executables[name], true
}

var (
	validProviders = []string{"claude", "codex"}
	validEfforts   = schema.Efforts
)

// FromPins builds the configuration from the run's pins, one agent per role
// (change E11). A pinned role runs autonomously; an interactive step says so
// with its own mode. It refuses a pin no agent CLI could run.
func FromPins(roles map[string]RolePin) (*Config, error) {
	agents := make(map[string]*Agent, len(roles))
	for role, pin := range roles {
		if role == "" {
			return nil, fmt.Errorf("a pinned role has no name")
		}
		if !slices.Contains(validProviders, pin.Provider) {
			return nil, fmt.Errorf("role %q: invalid provider %q (must be %s)", role, pin.Provider, strings.Join(validProviders, " or "))
		}
		if pin.Effort != "" && !slices.Contains(validEfforts, pin.Effort) {
			return nil, fmt.Errorf("role %q: invalid effort %q (must be one of %s)", role, pin.Effort, strings.Join(validEfforts, ", "))
		}
		agents[role] = &Agent{DefaultMode: "autonomous", CLI: pin.Provider, Model: pin.Model, Effort: pin.Effort}
	}
	return &Config{ActiveAgents: agents}, nil
}

// Resolve walks the extends chain for the named agent and returns a
// fully-merged ResolvedAgent. Child fields override parent fields.
func (c *Config) Resolve(name string) (*ResolvedAgent, error) {
	if _, ok := c.ActiveAgents[name]; !ok {
		return nil, fmt.Errorf("agent %q is not pinned for this run", name)
	}

	var chain []string
	visited := map[string]bool{}
	cur := name
	for cur != "" {
		if visited[cur] {
			return nil, fmt.Errorf("cycle in extends chain: %s", strings.Join(append(chain, cur), " -> "))
		}
		visited[cur] = true
		chain = append(chain, cur)

		a, ok := c.ActiveAgents[cur]
		if !ok {
			return nil, fmt.Errorf("agent %q (referenced by extends) is not pinned for this run", cur)
		}
		if a == nil {
			return nil, fmt.Errorf("agent %q is nil", cur)
		}
		cur = a.Extends
	}

	ra := &ResolvedAgent{}
	for i := len(chain) - 1; i >= 0; i-- {
		a := c.ActiveAgents[chain[i]]
		if a.DefaultMode != "" {
			ra.DefaultMode = a.DefaultMode
		}
		if a.CLI != "" {
			ra.CLI = a.CLI
		}
		if a.Model != "" {
			ra.Model = a.Model
		}
		if a.Effort != "" {
			ra.Effort = a.Effort
		}
		if a.SystemPrompt != "" {
			ra.SystemPrompt = a.SystemPrompt
		}
	}
	return ra, nil
}
