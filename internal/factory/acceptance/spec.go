// Package acceptance runs release acceptance and verifies its evidence
// (architecture, Release, signing and acceptance; D14). acceptance run takes a
// spec of targets, clones each one fresh under a temporary ProdCaptain home and
// starts its runs in order; acceptance verify checks those runs against the
// release build: binding, pins, artifacts, isolation, the skills diff and
// journey coverage, and writes the report the release tool publishes.
//
// The spec names private repositories, so it stays on the operator's machine,
// outside every repository (~/.prodcaptain/acceptance.json): the leak check fails
// on a file of that name under a scanned folder.
package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"prodcaptain/internal/doctor"
)

// SpecName is the spec's file name, which the leak check refuses under a
// scanned folder.
const SpecName = doctor.AcceptanceSpecName

// Journeys are the journeys acceptance covers (docs/journeys.md): each needs
// at least one run, on some target, that verifies.
var Journeys = []string{"J1", "J1b", "J2", "J3", "J3b", "J4", "J5", "J6", "J7", "J8", "J9", "J10", "J11"}

// The states a spec may expect a run to end in. J5 keeps a run the operator
// stopped or abandoned on purpose.
var expectedStates = []string{"completed", "failed", "stopped", "interrupted", "abandoned"}

// Spec is the acceptance spec: the targets, each with the runs it takes in
// order.
type Spec struct {
	Targets []Target `json:"targets"`
}

// Target is one repository acceptance runs on, as owner/name.
type Target struct {
	Repo string `json:"repo"`
	// Profile is a profile to import into the runs' ProdCaptain home, with its
	// worktree set to the fresh clone: for a target whose first run does not
	// make its profile, as J8 and J1b do. Relative to the spec's folder.
	Profile string `json:"profile,omitempty"`
	// Network are the checks of the imported profile that may use the
	// network, as profile import --network takes them.
	Network []string `json:"network,omitempty"`
	// IdentityTerms are more words that name this target, which no other
	// target's runs may hold (isolation).
	IdentityTerms []string `json:"identity_terms,omitempty"`
	Runs          []Run    `json:"runs"`
}

// Run is one run of a target: the journeys it covers, the workflow and its
// parameters, the state it must end in and any more files it must leave.
type Run struct {
	Journeys []string          `json:"journeys"`
	Workflow string            `json:"workflow"`
	Params   map[string]string `json:"params,omitempty"`
	// ExpectedState is the state the run must end in; completed when empty.
	ExpectedState string `json:"expected_state,omitempty"`
	// Artifacts are more files, relative to the run folder, the run must
	// leave.
	Artifacts []string `json:"artifacts,omitempty"`
}

// Expected is the state the run must end in.
func (r Run) Expected() string {
	if r.ExpectedState == "" {
		return "completed"
	}
	return r.ExpectedState
}

// Owner and Name split the target's repository.
func (t Target) Owner() string { o, _, _ := strings.Cut(t.Repo, "/"); return o }
func (t Target) Name() string  { _, n, _ := strings.Cut(t.Repo, "/"); return n }

var (
	repoPattern     = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	workflowPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
)

// SpecError is a spec acceptance refuses, with each problem it found.
type SpecError struct{ Problems []string }

func (e *SpecError) Error() string {
	return "the acceptance spec is not valid: " + strings.Join(e.Problems, "; ")
}

// LoadSpec reads and checks the spec at file, and returns it with its
// sha256. releaseRepo is the repository the binary is released from, which
// the spec may not name: ProdCaptain itself is not an acceptance project (D14).
// A profile path is made absolute against the spec's folder.
func LoadSpec(file, releaseRepo string) (*Spec, string, error) {
	data, err := os.ReadFile(file) // #nosec G304 -- the operator's spec
	if err != nil {
		return nil, "", fmt.Errorf("read the acceptance spec: %w", err)
	}
	sum := sha256.Sum256(data)
	var s Spec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, "", &SpecError{[]string{err.Error()}}
	}
	if err := s.check(data, releaseRepo); err != nil {
		return nil, "", err
	}
	dir, err := filepath.Abs(filepath.Dir(file))
	if err != nil {
		return nil, "", err
	}
	for i := range s.Targets {
		if p := s.Targets[i].Profile; p != "" && !filepath.IsAbs(p) {
			s.Targets[i].Profile = filepath.Join(dir, p)
		}
	}
	return &s, hex.EncodeToString(sum[:]), nil
}

// check finds every problem of the spec, whose bytes are data.
func (s *Spec) check(data []byte, releaseRepo string) error {
	var bad []string
	need := func(ok bool, format string, args ...any) {
		if !ok {
			bad = append(bad, fmt.Sprintf(format, args...))
		}
	}
	if releaseRepo != "" {
		names := strings.Contains(strings.ToLower(string(data)), strings.ToLower(releaseRepo))
		for _, v := range s.values() {
			names = names || strings.Contains(strings.ToLower(v), strings.ToLower(releaseRepo))
		}
		need(!names, "it names the release repository %s: ProdCaptain itself is not an acceptance project (D14)", releaseRepo)
	}
	need(len(s.Targets) >= 2, "it needs at least two targets, so isolation can be checked between them, and has %d", len(s.Targets))
	repos := map[string]bool{}
	for i, t := range s.Targets {
		where := fmt.Sprintf("targets[%d]", i)
		need(repoPattern.MatchString(t.Repo), "%s: repo %q is not owner/name", where, t.Repo)
		need(!repos[strings.ToLower(t.Repo)], "%s: repo %s is named twice", where, t.Repo)
		repos[strings.ToLower(t.Repo)] = true
		need(len(t.Runs) > 0, "%s has no runs", where)
		for j, r := range t.Runs {
			where := fmt.Sprintf("targets[%d].runs[%d]", i, j)
			need(workflowPattern.MatchString(r.Workflow), "%s: workflow %q is not a workflow name", where, r.Workflow)
			need(len(r.Journeys) > 0, "%s covers no journey", where)
			for _, jn := range r.Journeys {
				need(slices.Contains(Journeys, jn), "%s: %q is not a journey (%s)", where, jn, strings.Join(Journeys, ", "))
			}
			need(slices.Contains(expectedStates, r.Expected()), "%s: expected_state %q is not one of %s", where, r.ExpectedState, strings.Join(expectedStates, ", "))
			for name := range r.Params {
				need(name != "" && !strings.ContainsAny(name, "= "), "%s: parameter name %q is not valid", where, name)
			}
			for _, a := range r.Artifacts {
				_, err := cleanRel(a)
				need(err == nil, "%s: artifact %q: %v", where, a, err)
			}
		}
	}
	if len(bad) > 0 {
		return &SpecError{bad}
	}
	return nil
}

// values are the spec's strings, as decoded.
func (s *Spec) values() []string {
	var out []string
	for _, t := range s.Targets {
		out = append(out, t.Repo, t.Profile)
		out = append(out, t.IdentityTerms...)
		for _, r := range t.Runs {
			out = append(out, r.Workflow)
			for k, v := range r.Params {
				out = append(out, k, v)
			}
			out = append(out, r.Artifacts...)
		}
	}
	return out
}

// Uncovered are the journeys no run of the spec covers.
func (s *Spec) Uncovered() []string {
	var out []string
	for _, j := range Journeys {
		covered := false
		for _, t := range s.Targets {
			for _, r := range t.Runs {
				covered = covered || slices.Contains(r.Journeys, j)
			}
		}
		if !covered {
			out = append(out, j)
		}
	}
	return out
}

// cleanRel accepts only a relative path that stays inside its root.
func cleanRel(p string) (string, error) {
	if p == "" || filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("must be a relative path inside the run folder")
	}
	c := path.Clean(filepath.ToSlash(p))
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("must stay inside the run folder")
	}
	return c, nil
}
