package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"prodcaptain/internal/schema"
)

// Holder is the project whose profile holds a project's contract documents
// (#182): the project itself, or the project its context.contracts_project
// names, whose documents and approvals then apply. Linked is true in the
// second case.
type Holder struct {
	Profile *Profile
	Project Project
	Linked  bool
}

// ID is the holder's profile id.
func (h Holder) ID() string { return h.Profile.ID }

// Worktree is the checkout that holds the contract documents.
func (h Holder) Worktree() string { return h.Profile.Worktree }

// Mapped tells whether the holder maps any contract role: with none, the
// project has no contracts to read, approve or change.
func (h Holder) Mapped() bool { return len(h.Project.Docs) > 0 }

// ErrHolder refuses a context.contracts_project that can't be followed: the
// profile it names doesn't exist or can't be read, it is the project's own,
// or it names another project in turn.
var ErrHolder = errors.New("the project that holds the contracts can't be read")

// Contracts is the holder of the contract documents of the project p, whose
// settings are pr. A link is followed once: the project it names must hold
// its own contracts.
func Contracts(home string, p *Profile, pr Project) (Holder, error) {
	if pr.ContractsProject == "" {
		return Holder{Profile: p, Project: pr}, nil
	}
	fix := "correct context.contracts_project in " + p.Path
	if pr.ContractsProject == p.ID {
		return Holder{}, fmt.Errorf("%w: the profile %s names itself as the project that holds its contracts; %s", ErrHolder, p.ID, fix)
	}
	hp, err := Load(home, pr.ContractsProject)
	if err != nil {
		return Holder{}, fmt.Errorf("%w: %v; %s, or create that project's profile", ErrHolder, err, fix)
	}
	hpr, err := hp.Project()
	if err != nil {
		return Holder{}, fmt.Errorf("%w: %v", ErrHolder, err)
	}
	if hpr.ContractsProject != "" {
		return Holder{}, fmt.Errorf("%w: the profile %s names %s for its contracts, but %s takes them from %s in turn; %s, naming the project that maps the documents",
			ErrHolder, p.ID, hp.ID, hp.ID, hpr.ContractsProject, fix)
	}
	return Holder{Profile: hp, Project: hpr, Linked: true}, nil
}

// Summary is one profile as onboarding lists it, so the operator links an
// existing project before anyone creates a second profile for it (#182).
type Summary struct {
	ID       string   `json:"id"`
	Worktree string   `json:"worktree"`
	Repo     string   `json:"repo"`
	Roles    []string `json:"roles"`
	// Linked is the project it takes its contracts from, if any.
	Linked string `json:"linked,omitempty"`
}

// List summarizes every profile under home, by id. A file that can't be read
// is skipped: it says nothing about which project holds the contracts.
func List(home string) ([]Summary, error) {
	entries, err := os.ReadDir(projectsDir(home))
	if errors.Is(err, fs.ErrNotExist) {
		return []Summary{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Summary{}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() || !ValidID(id) {
			continue
		}
		p, err := Load(home, id)
		if err != nil {
			continue
		}
		pr, err := p.Project()
		if err != nil {
			continue
		}
		repo, _, err := p.GitHub()
		if err != nil {
			continue
		}
		s := Summary{ID: p.ID, Worktree: p.Worktree, Repo: repo, Roles: []string{}, Linked: pr.ContractsProject}
		for _, d := range pr.Docs {
			if !slices.Contains(s.Roles, d.Role) {
				s.Roles = append(s.Roles, d.Role)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// DefaultDocs are the contract documents at their usual paths, as
// profile.init maps them; onboarding maps them when the operator chooses to
// create the contracts (#182).
func DefaultDocs() []Doc { return slices.Clone(newDocs) }

// SetContracts records in the profile p where its contract documents are
// (#182): docs, mapped under context.docs, or holder, the id of the project
// whose profile holds them, under context.contracts_project; exactly one of
// the two. It keeps every other field, and the profile must stay valid.
func SetContracts(home string, p *Profile, docs []Doc, holder string) error {
	if (len(docs) == 0) == (holder == "") {
		return errors.New("set the contract documents, or the project that holds them, not both or neither")
	}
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
		ctx, _ := doc["context"].(map[string]any)
		if ctx == nil {
			ctx = map[string]any{}
		}
		if holder != "" {
			ctx["contracts_project"] = holder
			ctx["docs"] = []Doc{}
		} else {
			delete(ctx, "contracts_project")
			ctx["docs"] = docs
		}
		doc["context"] = ctx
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
	if err == nil {
		p.Doc = written
	}
	return err
}
