package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers (architecture, Built-in steps): the first step of
// both setup workflows, the onboarding check and the end of inception.
const (
	InitName     = "profile.init"
	VerifyName   = "profile.verify"
	ActivateName = "profile.activate"
)

var registerOnce sync.Once

// Register adds profile.init, profile.verify and profile.activate to the step
// registry. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		steps.Register(InitName, func(ctx context.Context, in steps.Input) (steps.Result, error) {
			return step(in, os.Getenv, func(home, dir string) (any, map[string]string, []Problem, error) {
				r, problems, err := Init(ctx, home, dir, InitOptions{ID: in.With["id"], Repo: in.With["repo"], BaseBranch: in.With["base_branch"]})
				if r == nil {
					return nil, nil, problems, err
				}
				return r, map[string]string{"id": r.ID, "path": r.Path, "lifecycle": r.Lifecycle, "created": strconv.FormatBool(r.Created)}, nil, nil
			})
		})
		steps.Register(VerifyName, func(ctx context.Context, in steps.Input) (steps.Result, error) {
			return step(in, os.Getenv, func(home, dir string) (any, map[string]string, []Problem, error) {
				p, problems, err := Verify(ctx, home, dir)
				if err != nil || len(problems) > 0 {
					return nil, nil, problems, err
				}
				return map[string]any{"id": p.ID, "path": p.Path, "problems": []Problem{}}, map[string]string{"id": p.ID}, nil, nil
			})
		})
		steps.Register(ActivateName, func(ctx context.Context, in steps.Input) (steps.Result, error) {
			return step(in, os.Getenv, func(home, dir string) (any, map[string]string, []Problem, error) {
				r, problems, err := Activate(ctx, home, dir)
				if r == nil {
					return nil, nil, problems, err
				}
				return r, map[string]string{"id": r.ID, "lifecycle": LifecycleActive, "changed": strconv.FormatBool(r.Changed)}, nil, nil
			})
		})
	})
}

// Problem is one thing a profile step found wrong, and its fix (J1b.7).
type Problem struct {
	Message string `json:"message"`
	Fix     string `json:"fix"`
	// NewRun marks a problem in a launch-form value. A resume runs the step
	// again with the same values, so only a new run can clear it.
	NewRun bool `json:"-"`
}

// newRun marks each problem as one only a new run can clear.
func newRun(problems []Problem) []Problem {
	for i := range problems {
		problems[i].NewRun = true
	}
	return problems
}

// step runs a profile built-in in the run's worktree. Problems park the run as
// blocked, each named with its fix, so a resume after the fix re-runs the step,
// or, for a launch-form value, a new run with another value replaces it.
func step(in steps.Input, getenv func(string) string, do func(home, dir string) (any, map[string]string, []Problem, error)) (steps.Result, error) {
	dir := in.ProjectRoot
	if dir == "" {
		dir = in.WorkingDir
	}
	if dir == "" {
		return steps.Result{}, errors.New("a profile step needs the run's worktree")
	}
	home, err := Home(getenv)
	if err != nil {
		return steps.Result{}, err
	}
	out, captures, problems, err := do(home, dir)
	if err != nil {
		return steps.Result{}, err
	}
	if len(problems) > 0 {
		return steps.Result{Outcome: blocked(in, problems), Output: map[string]any{"problems": problems}}, nil
	}
	return steps.Result{Outcome: steps.OK(), Output: out, Captures: captures}, nil
}

// blocked names every problem in the reason and every fix in the next action.
// The next action resumes the run only when a resume, with the run's
// unchanged launch-form values, can pass once the fixes are made; otherwise
// it ends the run, for a new one with another value.
func blocked(in steps.Input, problems []Problem) steps.Outcome {
	var reasons, fixes []string
	again := false
	for _, p := range problems {
		reasons = append(reasons, p.Message)
		fixes = append(fixes, p.Fix)
		again = again || p.NewRun
	}
	next := strings.Join(fixes, "; ")
	id := in.RunID()
	switch {
	case again && id != "":
		next += ", then end this run with `prodcaptain abandon " + id + "` and start the workflow again with the new value"
	case again:
		next += ", then start the workflow again with the new value"
	case id != "":
		next += ", then `prodcaptain resume " + id + "`"
	}
	return steps.Blocked(strings.Join(reasons, "; "), next)
}

// InitOptions are the values the launch form gives profile.init. Each is
// optional: the id defaults to the checkout's folder name, and the repository
// and base branch to what origin says.
type InitOptions struct {
	ID, Repo, BaseBranch string
}

// Initialized is the profile profile.init wrote, or the one it found.
type Initialized struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Worktree   string `json:"worktree"`
	Lifecycle  string `json:"lifecycle"`
	Repo       string `json:"repo,omitempty"`
	BaseBranch string `json:"base_branch,omitempty"`
	// Created is false when a profile named the checkout already: a resume, or
	// a reassessment of an active project, which keeps its profile (J1b.2).
	Created bool `json:"created"`
}

// The contract documents a new profile maps, at the paths the setup skills
// write them to.
var newDocs = []Doc{
	{Role: "brief", Path: "docs/brief.md"},
	{Role: "user_journey", Path: "docs/journeys.md"},
	{Role: "architecture", Path: "docs/architecture.md"},
	{Role: "adr_dir", Path: "docs/adr/"},
}

// newProfile is a format-1 profile as profile.init writes it, in the order
// people read it. Allowed and denied paths, the plans, research and
// architecture folders and the roles keep their defaults.
type newProfile struct {
	Version   int    `json:"version"`
	ID        string `json:"id"`
	Worktree  string `json:"worktree"`
	Lifecycle string `json:"lifecycle"`
	Context   struct {
		Docs []Doc `json:"docs"`
	} `json:"context"`
	Checks []any      `json:"checks"`
	GitHub *newGitHub `json:"github,omitempty"`
}

type newGitHub struct {
	Repo       string `json:"repo,omitempty"`
	BaseBranch string `json:"base_branch,omitempty"`
}

var (
	notSlug  = regexp.MustCompile(`[^a-z0-9]+`)
	idRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	repoName = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
)

// Init writes a format-1 profile, at lifecycle inception, for the git checkout
// that holds dir (J1.1, J8.2, J1b.2): its id from opt or the checkout's folder
// name, its repository and base branch from opt or origin, and the contract
// documents at their usual paths. A profile that names the checkout already is
// kept as it is, active or not. Problems the operator can fix are returned
// with their fixes; nothing is written then.
func Init(ctx context.Context, home, dir string, opt InitOptions) (*Initialized, []Problem, error) {
	top, problem := checkoutRoot(dir)
	if problem != nil {
		return nil, []Problem{*problem}, nil
	}
	if git(ctx, top, "rev-parse", "--verify", "--quiet", "HEAD^{commit}") == "" {
		return nil, []Problem{{Message: "the checkout " + top + " has no commit", Fix: "commit once there, as with `git commit --allow-empty -m init`"}}, nil
	}
	ids, _, err := naming(home, top)
	if err != nil {
		return nil, nil, err
	}
	switch len(ids) {
	case 0:
	case 1:
		p, err := Load(home, ids[0])
		if err != nil {
			return nil, []Problem{{Message: err.Error(), Fix: "correct the profile " + filepath.Join(projectsDir(home), ids[0]+".json")}}, nil
		}
		return initialized(p, false)
	default:
		return nil, []Problem{{Message: fmt.Sprintf("the profiles %s all name the checkout %s", strings.Join(ids, ", "), top), Fix: "keep one of them, and delete the others from " + projectsDir(home)}}, nil
	}

	np := newProfile{Version: Version, ID: opt.ID, Worktree: top, Lifecycle: LifecycleInception, Checks: []any{}}
	np.Context.Docs = newDocs
	if np.ID == "" {
		np.ID = DefaultID(top)
	}
	gh := newGitHub{Repo: opt.Repo, BaseBranch: opt.BaseBranch}
	if gh.Repo == "" {
		gh.Repo = OriginRepo(ctx, top)
	}
	if gh.BaseBranch == "" {
		gh.BaseBranch = strings.TrimPrefix(git(ctx, top, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"), "origin/")
	}
	if gh != (newGitHub{}) {
		np.GitHub = &gh
	}
	// Format 1 checks the repository only on an active profile; profile.init
	// checks the form's value now, so activation can't fail on it later.
	if gh.Repo != "" && !repoName.MatchString(gh.Repo) {
		return nil, []Problem{{Message: fmt.Sprintf("$.github.repo: must be owner/name, not %q", gh.Repo), Fix: "choose another value in the form", NewRun: true}}, nil
	}
	out, err := encode(np)
	if err != nil {
		return nil, nil, err
	}
	var p Profile
	if err := decode("profile-1", out, &p); err != nil {
		return nil, newRun(faultProblems(err, "choose another value in the form")), nil
	}
	p.Path, p.Doc = filepath.Join(projectsDir(home), p.ID+".json"), out
	if err := add(home, &p, out, "profile.init never replaces a profile", "a checkout has one profile"); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, []Problem{{Message: err.Error(), Fix: "choose another project id", NewRun: true}}, nil
		}
		return nil, nil, err
	}
	return initialized(&p, true)
}

// DefaultID is the id profile.init gives the profile of the checkout at top
// when the launch form names none: the checkout folder's name, in lower case,
// with each run of other characters than letters and digits made one hyphen.
// A setup run that starts before the profile exists is that project's.
func DefaultID(top string) string {
	id := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(filepath.Base(top)), "-"), "-")
	if len(id) > 63 {
		id = strings.TrimRight(id[:63], "-")
	}
	return id
}

// ValidID reports whether id is a profile id format 1 takes: 1 to 63
// lower-case letters, digits and hyphens, not starting with a hyphen.
func ValidID(id string) bool { return idRe.MatchString(id) }

func initialized(p *Profile, created bool) (*Initialized, []Problem, error) {
	pr, err := p.Project()
	if err != nil {
		return nil, nil, err
	}
	repo, base, err := p.GitHub()
	if err != nil {
		return nil, nil, err
	}
	return &Initialized{ID: p.ID, Path: p.Path, Worktree: p.Worktree, Lifecycle: pr.Lifecycle, Repo: repo, BaseBranch: base, Created: created}, nil, nil
}

// add writes a new profile's file, out, for p's worktree. It never replaces a
// profile and never adds a second one for a checkout: either is an
// fs.ErrExist, its message ending in the note given. One lock for the folder
// keeps two writers from both adding the same checkout.
func add(home string, p *Profile, out []byte, replaceNote, secondNote string) error {
	return update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old != nil {
			return nil, fmt.Errorf("profile %s: %w; %s", p.Path, fs.ErrExist, replaceNote)
		}
		ids, _, err := naming(home, p.Worktree)
		if err != nil {
			return nil, err
		}
		if len(ids) > 0 {
			other := filepath.Join(projectsDir(home), ids[0]+".json")
			return nil, fmt.Errorf("profile %s: %w for the worktree %s; %s", other, fs.ErrExist, p.Worktree, secondNote)
		}
		return out, nil
	})
}

// Verify checks the profile of the git checkout that holds dir (J1b.7): that
// it is valid, that every contract document it maps exists, an adr_dir that
// doesn't exist aside (no ADR yet, #191), and that it names
// the github.com repository origin points at and a base branch origin has.
// Each problem comes with its fix.
func Verify(ctx context.Context, home, dir string) (*Profile, []Problem, error) {
	top, problem := checkoutRoot(dir)
	if problem != nil {
		return nil, []Problem{*problem}, nil
	}
	p, err := ForWorktree(home, top)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, []Problem{{Message: "no profile names the checkout " + top, Fix: "create it with profile.init: start New project or Onboard existing project"}}, nil
	}
	if err != nil {
		return nil, faultProblems(err, "correct the profile file"), nil
	}
	pr, err := p.Project()
	if err != nil {
		return nil, nil, err
	}
	var problems []Problem
	if pr.ContractsProject != "" {
		// The contracts are the linked project's (#182): it must be there.
		if _, err := Contracts(home, p, pr); err != nil {
			problems = append(problems, Problem{Message: err.Error(), Fix: "correct context.contracts_project in " + p.Path})
		}
	}
	where := " under context.docs in " + p.Path
	for _, d := range pr.Docs {
		info, err := os.Stat(filepath.Join(top, filepath.FromSlash(d.Path)))
		switch {
		case err != nil && d.Role == "adr_dir" && errors.Is(err, fs.ErrNotExist):
			// No ADR yet: the folder comes with the first one (#191), as git
			// keeps no empty folder.
		case err != nil:
			problems = append(problems, Problem{Message: fmt.Sprintf("the %s document %s is missing", d.Role, d.Path), Fix: "write " + d.Path + ", or correct its path" + where})
		case d.Role == "adr_dir" && !info.IsDir():
			problems = append(problems, Problem{Message: fmt.Sprintf("the adr_dir %s is not a folder", d.Path), Fix: "make it the folder of the ADRs, or correct its path" + where})
		case d.Role != "adr_dir" && info.IsDir():
			problems = append(problems, Problem{Message: fmt.Sprintf("the %s document %s is a folder", d.Role, d.Path), Fix: "name its file" + where})
		}
	}
	repo, base, err := p.GitHub()
	if err != nil {
		return nil, nil, err
	}
	origin := OriginRepo(ctx, top)
	switch {
	case repo == "":
		fix := "set github.repo to owner/name in " + p.Path
		if origin != "" {
			fix = fmt.Sprintf("set github.repo to %q, origin's repository, in %s", origin, p.Path)
		}
		problems = append(problems, Problem{Message: "the profile names no GitHub repository", Fix: fix})
	case origin == "":
		// Without origin's repository, nothing shows that github.repo is the
		// one the checkout delivers to, as delivery requires.
		msg, fix := "the checkout has no origin remote", fmt.Sprintf("add it with `git remote add origin https://github.com/%s.git`", repo)
		if git(ctx, top, "remote", "get-url", "origin") != "" {
			// The URL is not shown: it can hold a credential.
			msg, fix = "origin is not a github.com repository, so it can't be compared with github.repo "+repo, fmt.Sprintf("point origin at github.com/%s with `git remote set-url origin https://github.com/%s.git`", repo, repo)
		}
		problems = append(problems, Problem{Message: msg, Fix: fix})
	case !strings.EqualFold(origin, repo):
		problems = append(problems, Problem{Message: fmt.Sprintf("the profile names the repository %s, but origin is %s", repo, origin), Fix: fmt.Sprintf("set github.repo to %q in %s, or point origin at %s", origin, p.Path, repo)})
	}
	switch {
	case base == "":
		problems = append(problems, Problem{Message: "the profile names no base branch", Fix: "set github.base_branch in " + p.Path})
	case git(ctx, top, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base) == "":
		problems = append(problems, Problem{Message: "origin has no branch " + base + " in this checkout", Fix: "run `git fetch origin` there, or set github.base_branch in " + p.Path + " to origin's default branch"})
	}
	return p, problems, nil
}

// Activated is the profile profile.activate made active.
type Activated struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Lifecycle string `json:"lifecycle"`
	// Changed is false when the profile was active already.
	Changed bool `json:"changed"`
}

// Activate sets lifecycle: active on the profile of the git checkout that
// holds dir, once it verifies (J8.12). An active profile is left as it is.
func Activate(ctx context.Context, home, dir string) (*Activated, []Problem, error) {
	p, problems, err := Verify(ctx, home, dir)
	if err != nil || len(problems) > 0 {
		return nil, problems, err
	}
	pr, err := p.Project()
	if err != nil {
		return nil, nil, err
	}
	r := &Activated{ID: p.ID, Path: p.Path, Lifecycle: LifecycleActive}
	if pr.Lifecycle == LifecycleActive {
		return r, nil, nil
	}
	err = update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		dec := json.NewDecoder(strings.NewReader(string(old)))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		doc["lifecycle"] = LifecycleActive
		out, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := schema.Validate(nil, "profile-1", out); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		return out, nil
	})
	if err != nil {
		return nil, faultProblems(err, "correct the profile file "+p.Path), nil
	}
	r.Changed = true
	return r, nil, nil
}

// SetGitHub records in the profile p the labels by family, the docs label and
// the milestones its repository has (J8.11), as inception.apply found them on
// GitHub, and keeps every other field. The profile must stay valid.
func SetGitHub(home string, p *Profile, labels map[string][]string, docsLabel string, milestones []string) error {
	return update(p.Path, filepath.Join(projectsDir(home), ".lock"), func(old []byte) ([]byte, error) {
		if old == nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, fs.ErrNotExist)
		}
		dec := json.NewDecoder(strings.NewReader(string(old)))
		dec.UseNumber()
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		gh, _ := doc["github"].(map[string]any)
		if gh == nil {
			gh = map[string]any{}
		}
		gh["labels"], gh["docs_label"], gh["milestones"] = labels, docsLabel, milestones
		doc["github"] = gh
		out, err := encode(doc)
		if err != nil {
			return nil, err
		}
		if err := schema.Validate(nil, "profile-1", out); err != nil {
			return nil, fmt.Errorf("profile %s: %w", p.Path, err)
		}
		return out, nil
	})
}

// checkoutRoot is the root of the git checkout that holds dir.
func checkoutRoot(dir string) (string, *Problem) {
	top, err := Toplevel(dir)
	if err != nil {
		return "", &Problem{Message: dir + " is not in a git checkout", Fix: "open the project's git checkout, or make one there with `git init`"}
	}
	return top, nil
}

// faultProblems is a refused profile as problems: one for each faulty path
// when the error lists them, else the error itself, each with the fix given.
func faultProblems(err error, fix string) []Problem {
	var faults schema.Errors
	if !errors.As(err, &faults) {
		return []Problem{{Message: err.Error(), Fix: fix}}
	}
	out := make([]Problem, 0, len(faults))
	for _, f := range faults {
		out = append(out, Problem{Message: f.Path + ": " + f.Message, Fix: fix})
	}
	return out
}

// githubPorts are the URL schemes a GitHub remote can use, each with its
// default port.
var githubPorts = map[string]string{"https": "443", "http": "80", "ssh": "22", "git+ssh": "22"}

// OriginRepo is the GitHub repository, as owner/name, that the checkout's
// origin remote points at; "" when it has no origin or one elsewhere.
func OriginRepo(ctx context.Context, top string) string {
	return githubRepo(git(ctx, top, "remote", "get-url", "origin"))
}

// githubRepo is the owner/name of a github.com remote URL, in any of the forms
// delivery reads (deliver.remoteID): a URL with any user and the scheme's own
// port, or the scp-like [user@]host:path, the host's case ignored. It is ""
// for any other remote.
func githubRepo(remote string) string {
	var host, path string
	colon := strings.Index(remote, ":")
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		port, ok := githubPorts[u.Scheme]
		if !ok || u.Port() != "" && u.Port() != port {
			return ""
		}
		host, path = u.Hostname(), u.Path
	case colon > 0 && !strings.Contains(remote[:colon], "/"):
		host, path = remote[strings.LastIndex(remote[:colon], "@")+1:colon], remote[colon+1:]
	default:
		return ""
	}
	repo := strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if !strings.EqualFold(host, "github.com") || !repoName.MatchString(repo) {
		return ""
	}
	return repo
}

// git runs a read-only git command in dir, and gives its output without the
// last newline, or "" when it fails.
func git(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- fixed git subcommands
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(out), "\n")
}
