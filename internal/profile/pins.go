package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/schema"
)

// PinsFile is a run's pins, in its run folder.
const PinsFile = "pins.json"

// Pins are the selections a run starts with (ADR-003, P4): each role's agent,
// every loop budget and each provider's model list, resolved once from the
// merged settings and profile, and the sha256 of the profile they came from.
// The first version is written before the first step. A later change is
// appended to Changes, and the rest is never rewritten.
type Pins struct {
	Roles   map[string]config.RolePin `json:"roles"`
	Budgets map[string]int            `json:"budgets"`
	// Models are each provider's model list, as the run started with it: a
	// later change of a role's model or effort is checked against it, and
	// review independence takes a listed model's family from it.
	Models        map[string][]Model `json:"models,omitempty"`
	ProfileSHA256 string             `json:"profile_sha256"`
	// CLIs are the agent CLIs the run launches, by provider: the path, the
	// version and where it came from (agentcli.Resolve, ADR-015). A provider
	// the run found no CLI for has none, and its launch fails.
	CLIs map[string]CLIPin `json:"clis,omitempty"`
	// Accounts are each provider's accounts the run may use, in the order it
	// uses them (ADR-008): the registry's accounts when the provider's pinned
	// CLI is qualified for several, else its account 1. The run starts on
	// the first; a quota switch or resume --account moves it to another,
	// recorded as a change of accounts.<provider>. A provider with none
	// listed has its account 1 only.
	Accounts map[string][]AccountPin `json:"accounts,omitempty"`
	// CI is where the run's CI runs (ADR-029), CILocal, or "" for CIHosted:
	// a run started before the setting existed, or by a build without it,
	// keeps the hosted CI it had. Nothing changes it after the start.
	CI      string      `json:"ci,omitempty"`
	Changes []PinChange `json:"changes"`
}

// CIMode is the CI mode the run pinned: CILocal, else CIHosted.
func (p Pins) CIMode() string {
	if p.CI == CILocal {
		return CILocal
	}
	return CIHosted
}

// AccountPin is one account a run may use: its number and how it bills.
type AccountPin struct {
	N       int    `json:"n"`
	Billing string `json:"billing"`
}

// AccountKey is the key of the pin that names the account provider's agents
// run on.
func AccountKey(provider string) string { return "accounts." + provider }

// AccountOrder is provider's accounts the run may use, in order: account 1
// alone when the pins list none.
func (p Pins) AccountOrder(provider string) []AccountPin {
	if order := p.Accounts[provider]; len(order) > 0 {
		return order
	}
	return []AccountPin{{N: 1, Billing: "subscription"}}
}

// Account is the account provider's agents run on now: the last change of
// accounts.<provider>, else the first in the order.
func (p Pins) Account(provider string) AccountPin {
	order := p.AccountOrder(provider)
	current := order[0]
	for _, c := range p.Changes {
		if c.Key != AccountKey(provider) {
			continue
		}
		if n, err := strconv.Atoi(c.To); err == nil {
			if i := slices.IndexFunc(order, func(a AccountPin) bool { return a.N == n }); i >= 0 {
				current = order[i]
			}
		}
	}
	return current
}

// CLIPin is the agent CLI a run launches for one provider.
type CLIPin struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Source  string `json:"source"`
}

// Executables are the CLIs' paths, by provider.
func (p Pins) Executables() map[string]string {
	out := make(map[string]string, len(p.CLIs))
	for provider, c := range p.CLIs {
		if c.Path != "" {
			out[provider] = c.Path
		}
	}
	return out
}

// PinChange is one later change of a pin: the key, as Get names it, and the
// value it takes from then on. Values are strings, as a command gives them.
type PinChange struct {
	At     time.Time `json:"at"`
	Key    string    `json:"key"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason,omitempty"`
}

// NewPins pins the resolved layer of a run's profile. profileDoc is the
// profile file as it was read.
func NewPins(resolved Layer, profileDoc []byte) Pins {
	p := Pins{Roles: map[string]config.RolePin{}, Budgets: maps.Clone(resolved.Budgets), Changes: []PinChange{}}
	if len(resolved.Models) > 0 {
		p.Models = maps.Clone(resolved.Models)
	}
	if p.Budgets == nil {
		p.Budgets = map[string]int{}
	}
	for name, role := range resolved.Roles {
		p.Roles[name] = config.RolePin{Provider: role.CLI, Model: role.Model, Effort: role.Effort}
	}
	if resolved.CI.Mode == CILocal {
		p.CI = CILocal
	}
	sum := sha256.Sum256(profileDoc)
	p.ProfileSHA256 = hex.EncodeToString(sum[:])
	return p
}

// WritePins writes a run's first pins into its folder. It refuses when the
// folder already has pins: they are written once.
func WritePins(runDir string, p Pins) error {
	if p.Changes == nil {
		p.Changes = []PinChange{}
	}
	data, err := encode(p)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(runDir, PinsFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the run's own folder
	if err != nil {
		return fmt.Errorf("pin the run: %w", err)
	}
	_, err = f.Write(data)
	if syncErr := f.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// ReadPins reads a run's pins.
func ReadPins(runDir string) (Pins, error) {
	var p Pins
	data, err := os.ReadFile(filepath.Join(runDir, PinsFile)) // #nosec G304 -- the run's own folder
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, fmt.Errorf("%s: %w", filepath.Join(runDir, PinsFile), err)
	}
	return p, nil
}

// AppendPinChange records a change of one pin, roles.<role>.<provider|model|
// effort> or budgets.<name>, in the run's pins. Only Changes grows: the pins
// the run started with stay as they were written. The change's From is the
// value the pins had until now.
func AppendPinChange(runDir string, c PinChange) error {
	return AppendPinChanges(runDir, []PinChange{c})
}

// AppendPinChanges records changes as AppendPinChange does, in order, all or
// none: the pins they leave must still build an agent for every role, so a
// provider and the model for it change together.
func AppendPinChanges(runDir string, cs []PinChange) error {
	return appendPinChanges(runDir, cs, false)
}

// AddCLIs records the agent CLIs a run found none of until now, by provider.
// One the pins record already stays as it is: a run never moves to another
// build.
func AddCLIs(runDir string, clis map[string]CLIPin) error {
	path := filepath.Join(runDir, PinsFile)
	return update(path, path+".lock", func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("the run has no pins: %w", fs.ErrNotExist)
		}
		var p Pins
		if err := json.Unmarshal(old, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if p.CLIs == nil {
			p.CLIs = map[string]CLIPin{}
		}
		for provider, c := range clis {
			if _, recorded := p.CLIs[provider]; !recorded {
				p.CLIs[provider] = c
			}
		}
		return encode(p)
	})
}

// CompletePinChanges is AppendPinChanges for changes an unfinished resume
// recorded, each with its time: those the pins hold already, by time, key and
// value, are not recorded again.
func CompletePinChanges(runDir string, cs []PinChange) error {
	return appendPinChanges(runDir, cs, true)
}

// CheckPinChanges refuses changes AppendPinChanges would refuse, and records
// nothing.
func CheckPinChanges(runDir string, cs []PinChange) error {
	p, err := ReadPins(runDir)
	if err != nil {
		return err
	}
	_, err = p.withChanges(cs, false)
	return err
}

func appendPinChanges(runDir string, cs []PinChange, skipRecorded bool) error {
	path := filepath.Join(runDir, PinsFile)
	return update(path, path+".lock", func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("the run has no pins: %w", fs.ErrNotExist)
		}
		var p Pins
		if err := json.Unmarshal(old, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		next, err := p.withChanges(cs, skipRecorded)
		if err != nil {
			return nil, err
		}
		return encode(next)
	})
}

// withChanges is p with cs recorded after its changes, each with the value it
// replaces; with skipRecorded, a change p records already is left out.
func (p Pins) withChanges(cs []PinChange, skipRecorded bool) (Pins, error) {
	current := p.Effective()
	p.Changes = slices.Clone(p.Changes)
	now := time.Now().UTC()
	for _, c := range cs {
		if skipRecorded && slices.ContainsFunc(p.Changes, func(r PinChange) bool {
			return r.At.Equal(c.At) && r.Key == c.Key && r.To == c.To
		}) {
			continue
		}
		if step, ok := StepOfRoleKey(c.Key); ok {
			// The role a step runs as: From is the role it ran as, which
			// the caller knows from the run's state.
			if _, pinned := current.Roles[c.To]; !pinned || step == "" {
				return p, fmt.Errorf("%s: the run pinned no role %q", c.Key, c.To)
			}
		} else {
			from, err := current.get(c.Key)
			if err != nil {
				return p, err
			}
			if err := current.set(c.Key, c.To); err != nil {
				return p, err
			}
			c.From = from
		}
		if c.At.IsZero() {
			c.At = now
		}
		p.Changes = append(p.Changes, c)
		// The account is read from the changes: a later change in cs takes
		// its From from this one.
		current.Changes = append(current.Changes, c)
	}
	if _, err := config.FromPins(current.Roles); err != nil {
		return p, err
	}
	for _, name := range slices.Sorted(maps.Keys(current.Roles)) {
		r := current.Roles[name]
		if err := checkModel(p.Models, name, r.Provider, r.Model, r.Effort); err != nil {
			return p, err
		}
	}
	return p, nil
}

// Family is the family the run's model lists give provider's model, "" when
// the lists don't name one.
func (p Pins) Family(provider, model string) string {
	m, _ := Listed(p.Models, provider, model)
	return m.Family
}

// StepRoleKey is the key of a change that runs the step at path, its step IDs
// from the top of the workflow (checks/repair), as another pinned role on
// resume (J5.3). It changes no role's pin.
func StepRoleKey(path string) string { return "steps." + path + ".role" }

// StepOfRoleKey is the step path of a StepRoleKey.
func StepOfRoleKey(key string) (string, bool) {
	rest, ok := strings.CutPrefix(key, "steps.")
	if !ok {
		return "", false
	}
	return strings.CutSuffix(rest, ".role")
}

// PendingStepRole is the step role resume --role recorded and no agent has
// started as yet: the last step role among the changes after the first
// applied, its step's path and the role. "" when there is none.
func (p Pins) PendingStepRole(applied int) (path, role string) {
	for _, c := range p.Changes[min(max(applied, 0), len(p.Changes)):] {
		if s, ok := StepOfRoleKey(c.Key); ok {
			path, role = s, c.To
		}
	}
	return path, role
}

// Effective are the pins with every change applied, in order.
func (p Pins) Effective() Pins {
	out := Pins{Roles: maps.Clone(p.Roles), Budgets: maps.Clone(p.Budgets), Models: maps.Clone(p.Models), ProfileSHA256: p.ProfileSHA256, CLIs: maps.Clone(p.CLIs), Accounts: maps.Clone(p.Accounts), CI: p.CI, Changes: slices.Clone(p.Changes)}
	if out.Roles == nil {
		out.Roles = map[string]config.RolePin{}
	}
	if out.Budgets == nil {
		out.Budgets = map[string]int{}
	}
	for _, c := range p.Changes {
		_ = out.set(c.Key, c.To) // AppendPinChange checked each one
	}
	return out
}

// pinField is the field of a role pin a key names.
func pinField(pin *config.RolePin, name string) *string {
	switch name {
	case "provider":
		return &pin.Provider
	case "model":
		return &pin.Model
	case "effort":
		return &pin.Effort
	}
	return nil
}

func (p Pins) get(key string) (string, error) {
	parts := strings.Split(key, ".")
	switch {
	case len(parts) == 2 && parts[0] == "budgets":
		if n, ok := p.Budgets[parts[1]]; ok {
			return strconv.Itoa(n), nil
		}
	case len(parts) == 3 && parts[0] == "roles":
		if pin, ok := p.Roles[parts[1]]; ok && pinField(&pin, parts[2]) != nil {
			return *pinField(&pin, parts[2]), nil
		}
	case len(parts) == 2 && parts[0] == "accounts" && (parts[1] == "claude" || parts[1] == "codex"):
		return strconv.Itoa(p.Account(parts[1]).N), nil
	}
	return "", fmt.Errorf("unknown pin %q: use roles.<role>.<provider|model|effort>, budgets.<name> or accounts.<claude|codex>, for a role or budget the run pinned", key)
}

func (p *Pins) set(key, value string) error {
	if _, err := p.get(key); err != nil {
		return err
	}
	parts := strings.Split(key, ".")
	if parts[0] == "accounts" {
		// The account is read from the changes (Account): set only checks
		// that the run may use it.
		n, err := strconv.Atoi(value)
		if err != nil || !slices.ContainsFunc(p.AccountOrder(parts[1]), func(a AccountPin) bool { return a.N == n }) {
			return fmt.Errorf("%s: the run may use no %s account %q (its accounts: %s)", key, parts[1], value, AccountNumbers(p.AccountOrder(parts[1])))
		}
		return nil
	}
	if parts[0] == "budgets" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return fmt.Errorf("%s takes a whole number, not %q", key, value)
		}
		if b, known := schema.Budgets[parts[1]]; known && n > b.Ceiling {
			return fmt.Errorf("%s may be at most %d, not %d", key, b.Ceiling, n)
		}
		p.Budgets[parts[1]] = n
		return nil
	}
	pin := p.Roles[parts[1]]
	*pinField(&pin, parts[2]) = value
	p.Roles[parts[1]] = pin
	return nil
}

// AccountNumbers is the numbers of order, comma-separated.
func AccountNumbers(order []AccountPin) string {
	ns := make([]string, len(order))
	for i, a := range order {
		ns[i] = strconv.Itoa(a.N)
	}
	return strings.Join(ns, ", ")
}
