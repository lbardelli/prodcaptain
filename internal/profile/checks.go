package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"prodcaptain/internal/schema"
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
	// Skips names the format of the check's output, from which its skipped
	// tests are read (#289): gotest.Format, for `go test -json`. With none,
	// its skipped tests are unknown, never none.
	Skips string `json:"skips,omitempty"`
	// Runtime runs the check in the project's VM, which the profile's
	// runtime gives it (ADR-024), instead of under the seatbelt.
	Runtime bool `json:"runtime,omitempty"`
	// Setup are the IDs of the profile's tasks that certification runs, in
	// order, before the check, such as a database reset, so the check starts
	// from clean service state whatever an agent did with the services.
	Setup []string `json:"setup,omitempty"`
	// Artifacts are files or folders, relative to the worktree, that the
	// check leaves as evidence, such as screenshots. Certification copies
	// them into the check's record, with their sha256.
	Artifacts []string `json:"artifacts,omitempty"`
	// Devices makes the check a mobile check (ADR-025): the test devices it
	// uses, ios, android or both, which the run assigns it. Its build runs
	// under the seatbelt; it reaches a device only through `prodcaptain
	// device`.
	Devices []string `json:"devices,omitempty"`
	// Runner, Services and Seed are what the operator confirmed in
	// `prodcaptain setup` (#349): the tool that runs the tests, the services
	// they need, such as a database, and the commands that seed their data.
	Runner   string   `json:"runner,omitempty"`
	Services []string `json:"services,omitempty"`
	Seed     []string `json:"seed,omitempty"`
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

// CheckSHA256 is the sha256, in lower-case hex, of the profile a check record
// was certified under: the profile as it was read, without its `permissions`
// key, in canonical JSON (keys sorted, no spacing). Answering an outstanding
// requirement by allowing or denying a permission so never makes the run's
// certified checks stale (J1.7, J5.7); any other change to the profile does.
// A run's pins keep the sha256 of the whole file.
func (p *Profile) CheckSHA256() string {
	dec := json.NewDecoder(strings.NewReader(string(p.Doc)))
	dec.UseNumber()
	var doc map[string]any
	data := p.Doc
	if err := dec.Decode(&doc); err == nil {
		delete(doc, "permissions")
		if canonical, err := json.Marshal(doc); err == nil {
			data = canonical
		}
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ReservedCheckID is the secret scan's check, which ProdCaptain runs on every
// delivery whatever the profile says (D13): no profile check takes its ID.
const ReservedCheckID = "secret-scan"

// DefaultTimeoutS is the timeout of a check added with none given.
const DefaultTimeoutS = 600

// checkIDRe is a check's ID: it names its record file, and is one word on a
// command line.
var checkIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CheckError is a check the operator gave that can't be added, with the fix.
type CheckError struct {
	ID      string
	Message string
	Fix     string
}

func (e *CheckError) Error() string { return e.Message + ": " + e.Fix }

// ValidateCheck refuses a check the operator gives that no profile may hold
// (#198): an ID that isn't one word of letters, digits, dots, hyphens and
// underscores, or is the reserved secret-scan; an empty command; a timeout
// under 1 second. The rest is the profile's schema.
func ValidateCheck(c Check) error {
	refuse := func(message, fix string) error { return &CheckError{ID: c.ID, Message: message, Fix: fix} }
	switch {
	case strings.TrimSpace(c.ID) == "":
		return refuse("the check has no ID", "give it a short ID, such as test")
	case !checkIDRe.MatchString(c.ID):
		return refuse(fmt.Sprintf("the check ID %q is not one word", c.ID), "use only letters, digits, dots, hyphens and underscores, starting with a letter or digit")
	case strings.EqualFold(c.ID, ReservedCheckID):
		// In any case: on most Macs its record would replace the scan's, as
		// checks.run refuses it.
		return refuse("the check ID "+ReservedCheckID+" is reserved: ProdCaptain runs its own secret scan on every delivery", "choose another ID")
	case strings.TrimSpace(c.Command) == "":
		return refuse("the check "+c.ID+" has no command", "give the exact command that runs it, as you would type it in the project's folder")
	case c.TimeoutS < 1:
		return refuse(fmt.Sprintf("the check %s has the timeout %d", c.ID, c.TimeoutS), "give its timeout as a whole number of seconds, at least 1")
	case c.Network && c.Runtime:
		return refuse("the check "+c.ID+" has both --network and --runtime", "leave out --network: a runtime check reaches the internet only when the runtime has network on, as prodcaptain profile runtime lima --network sets")
	case len(c.Devices) > 0 && c.Runtime:
		return refuse("the check "+c.ID+" has both --devices and --runtime", "leave out --runtime: a mobile check builds its app under the seatbelt on the Mac, and its services run as tasks")
	}
	if c.Skips != "" && !slices.Contains(schema.SkipsFormats, c.Skips) {
		return refuse(fmt.Sprintf("the check %s names the output format %q", c.ID, c.Skips),
			"give --skips="+strings.Join(schema.SkipsFormats, " or ")+" for a command that runs go test -json, or leave it out: its skipped tests then show as unknown")
	}
	seenDevice := map[string]bool{}
	for _, d := range c.Devices {
		if !slices.Contains(Platforms, d) {
			return refuse(fmt.Sprintf("the check %s names the device %q", c.ID, d), "give ios, android or both, separated by a comma")
		}
		if seenDevice[d] {
			return refuse("the check "+c.ID+" names the device "+d+" twice", "name each device once")
		}
		seenDevice[d] = true
	}
	for _, id := range c.Setup {
		if !checkIDRe.MatchString(id) {
			return refuse(fmt.Sprintf("the setup task %q of the check %s is not one word", id, c.ID), "name each setup task by its ID, as prodcaptain profile add-task gave it")
		}
	}
	for _, path := range c.Artifacts {
		if !filepath.IsLocal(path) {
			return refuse(fmt.Sprintf("the artifact %q of the check %s is not a path inside the worktree", path, c.ID), "give each artifact as a path relative to the worktree, with no .. segment")
		}
	}
	return nil
}

// sameCheck tells whether a check the profile holds is c, as the operator
// gives it: the same ID, command, timeout, required, network, runtime, setup
// and artifacts, and run.
func sameCheck(have, c Check) bool {
	return have.ID == c.ID && have.Command == c.Command && have.TimeoutS == c.TimeoutS &&
		have.Required == c.Required && have.Network == c.Network && have.Skips == c.Skips && have.NotApplicableReason == nil &&
		have.Runtime == c.Runtime && slices.Equal(have.Setup, c.Setup) && slices.Equal(have.Artifacts, c.Artifacts) &&
		slices.Equal(have.Devices, c.Devices) && have.Runner == c.Runner && slices.Equal(have.Services, c.Services) &&
		slices.Equal(have.Seed, c.Seed)
}

// AddChecks adds the checks add to the profile p, in order, after its own
// (#198). It only adds: a check the profile already holds, the same in every
// value, is left as it is, and a check whose ID the profile holds with other
// values is refused, as are an invalid check and two of add with one ID. Any
// refusal leaves the file as it was. It returns the checks it added, and
// refreshes p.
func AddChecks(home string, p *Profile, add []Check) ([]Check, error) {
	var added []Check
	var written []byte
	err := update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		added = nil
		if old == nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, fs.ErrNotExist)
		}
		current := &Profile{Path: p.Path, Doc: old}
		have, err := current.Checks()
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, c := range add {
			if err := ValidateCheck(c); err != nil {
				return nil, err
			}
			// IDs are compared in any letter case: a check's record is a file
			// named after its ID, and on most Macs Test's would replace test's.
			key := strings.ToLower(c.ID)
			if seen[key] {
				return nil, &CheckError{ID: c.ID, Message: "two checks have the ID " + c.ID, Fix: "give each check its own ID"}
			}
			seen[key] = true
			same, other, taken := false, false, c.ID
			for _, h := range have {
				if strings.EqualFold(h.ID, c.ID) {
					same, other, taken = sameCheck(h, c), !sameCheck(h, c), h.ID
				}
			}
			switch {
			case other:
				return nil, &CheckError{ID: c.ID, Message: "the profile " + p.Path + " already has a check " + taken + " with other values",
					Fix: "choose another ID; to change that check, edit it in " + p.Path}
			case !same:
				c.NotApplicableReason = nil
				added = append(added, c)
			}
		}
		if len(added) == 0 {
			// Nothing to add: the file stays byte for byte.
			written = old
			return old, nil
		}
		dec := json.NewDecoder(strings.NewReader(string(old)))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		list, _ := doc["checks"].([]any)
		for _, c := range added {
			entry := map[string]any{"id": c.ID, "command": c.Command, "required": c.Required, "timeout_s": c.TimeoutS, "network": c.Network}
			if c.Skips != "" {
				entry["skips"] = c.Skips
			}
			if c.Runtime {
				entry["runtime"] = true
			}
			if len(c.Setup) > 0 {
				entry["setup"] = c.Setup
			}
			if len(c.Artifacts) > 0 {
				entry["artifacts"] = c.Artifacts
			}
			if len(c.Devices) > 0 {
				entry["devices"] = c.Devices
			}
			if c.Runner != "" {
				entry["runner"] = c.Runner
			}
			if len(c.Services) > 0 {
				entry["services"] = c.Services
			}
			if len(c.Seed) > 0 {
				entry["seed"] = c.Seed
			}
			list = append(list, entry)
		}
		doc["checks"] = list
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
		return nil, err
	}
	p.Doc = written
	return added, nil
}

// HasRequiredCheck tells whether the profile requires at least one check: a
// delivery needs one, since a missing check is never a pass (P8).
func (p *Profile) HasRequiredCheck() (bool, error) {
	list, err := p.Checks()
	if err != nil {
		return false, err
	}
	for _, c := range list {
		if c.Required {
			return true, nil
		}
	}
	return false, nil
}

// IsCheckError tells whether err refuses a check the operator gave, and so is
// theirs to fix, not a fault of the file.
func IsCheckError(err error) bool {
	var c *CheckError
	return errors.As(err, &c)
}
