// Package contract checks that a run works from approved contract documents.
//
// Contract approvals are made at the one gate, gate.contracts, which approves
// a contract manifest: the sha256 of each contract document a design run
// left. Each approval is kept across runs at
// ~/.prodcaptain/approvals/<project>/<manifest-sha256>.contracts.json (SA,
// Storage and file layout), and this package reads them there. A document
// counts as approved at a revision when an approved manifest lists it at that
// sha256.
//
// The built-ins:
//
//   - contract.check: every contract an issue cites is approved at its
//     current revision; a changed contract parks the run as blocked (SA, A
//     blocker is a park, never a skip);
//   - contract.manifest: writes the manifest of a design run's changes;
//   - contract.require_manifest: the approved manifest still matches its
//     documents;
//   - contract.require_on_base: the plan, the manifest and its documents are
//     on origin/<base> at their approved revisions;
//   - gate.contracts: the one gate, which parks the run until the manifest is
//     approved at its sha256 and HEAD (`prodcaptain approve`, Approve);
//   - contract.continue: after an approve-contracts run's gate, continues the
//     run the approval unblocked (J11.3);
//   - contract.roles: the project has contract roles to read and write, its
//     own or the linked project's; with none, the run parks on the contract
//     setup (J2.1, #182).
//
// A project whose profile names the project that holds its contracts
// (context.contracts_project) reads that project's documents and approvals
// (Source); only a run of that project approves or changes them.
package contract

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The built-ins this package registers.
const (
	CheckName           = "contract.check"
	ManifestName        = "contract.manifest"
	RequireManifestName = "contract.require_manifest"
	RequireOnBaseName   = "contract.require_on_base"
)

// The gate whose approvals this package reads, and the files it writes in
// the run folder.
const (
	Gate         = "contracts"
	CheckFile    = "contract.json"
	StagedFile   = "contract-staged.json"
	ManifestFile = "contract-manifest.json"
)

// RunApproval is the run's own contracts approval, relative to its folder:
// gate.contracts writes it.
var RunApproval = filepath.Join("approvals", Gate+".json")

// GateStep names the gate.contracts step that passed in the run, by its full
// path from the top of the workflow, relative to the run folder: the gate
// writes it with the run's approval, and Reopen reads it.
var GateStep = filepath.Join("approvals", Gate+".step")

var registerOnce sync.Once

// Register adds this package's built-ins to the step registry, on the
// process's own environment. It is safe to call more than once.
func Register() {
	registerOnce.Do(func() {
		for name, fn := range (Checker{}).builtins() {
			steps.Register(name, fn)
		}
		runs.SetReopen(GateName, Reopen)
	})
}

// Checker runs the contract built-ins. Its zero value is the process's own.
type Checker struct {
	Env []string // git's environment, and PRODCAPTAIN_HOME or HOME; nil is the process's
}

func (c Checker) builtins() map[string]steps.Func {
	return map[string]steps.Func{
		CheckName:           c.step((*run).check),
		RolesName:           c.step((*run).roles),
		ManifestName:        c.step((*run).manifest),
		RequireManifestName: c.step((*run).requireManifest),
		RequireOnBaseName:   c.step((*run).requireOnBase),
		GateName:            c.step((*run).gate),
		ContinueName:        c.step((*run).continueRun),
		MergeName:           c.step((*run).mergeStep),
	}
}

func (c Checker) getenv(name string) string {
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	value := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			value = v // the last one wins, as exec does
		}
	}
	return value
}

// run is one run of a contract built-in.
type run struct {
	in      steps.Input
	home    string
	profile *profile.Profile
	project profile.Project
	git     gitx.Repo
	gh      ghx.Client
	schemas fs.FS
	// src is where the project's contract documents are (#182); srcErr, why
	// its link to the project that holds them can't be followed.
	src    Source
	srcErr error
}

// source is where the run's contract documents are, or the refusal of a
// link that can't be followed.
func (r *run) source() (Source, error) {
	if r.srcErr != nil {
		return Source{}, &refusal{reason: r.srcErr.Error(), next: "correct the profile " + r.profile.Path + ", then `prodcaptain resume " + r.in.RunID() + "`"}
	}
	return r.src, nil
}

// local refuses a step that approves or changes the contract documents when
// they are another project's (#182): only a run of that project does.
func (r *run) local() error {
	src, err := r.source()
	if err != nil {
		return err
	}
	if src.Linked() {
		return &refusal{reason: "the contract documents of " + r.profile.ID + " are " + src.Where() + ", and only a run of that project approves or changes them",
			next: "open that project and approve or change them in a run there; " + r.in.AbandonThenRerun()}
	}
	return nil
}

// refusal stops the step for a person: it fails, and a resume tries again.
type refusal struct{ reason, next string }

func (r *refusal) Error() string { return r.reason + "; " + r.next }

func (r *run) refuse(fix, format string, a ...any) error {
	return &refusal{reason: fmt.Sprintf(format, a...), next: fix + ", then `prodcaptain resume " + r.in.RunID() + "`"}
}

// blocked is the outcome that parks the run: each reason with its next
// action, then a resume.
func (r *run) blocked(reasons, actions []string) steps.Outcome {
	return steps.Blocked(strings.Join(reasons, "; "), strings.Join(actions, "; ")+", then `prodcaptain resume "+r.in.RunID()+"`")
}

// step makes op a built-in, and turns a refusal, or a git command that
// failed, into a failed outcome with the next action.
func (c Checker) step(op func(*run, context.Context) (steps.Result, error)) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		r, err := c.open(in)
		if err != nil {
			return steps.Result{}, err
		}
		res, err := op(r, ctx)
		if err == nil {
			return res, nil
		}
		var (
			refused *refusal
			gitErr  *gitx.Error
			denied  *ghx.PermissionError
			limited *ghx.RateLimitError
			ghErr   *ghx.CommandError
		)
		switch {
		case ctx.Err() != nil:
			return steps.Result{}, err
		case errors.As(err, &refused):
			return steps.Result{Outcome: steps.Failed(refused.reason, refused.next)}, nil
		case errors.As(err, &gitErr):
			return steps.Result{Outcome: steps.Failed(err.Error(), "fix what it reports, such as the network or the repository, then `prodcaptain resume "+in.RunID()+"`")}, nil
		case errors.As(err, &denied):
			return steps.Result{Outcome: steps.Failed("gh "+strings.Join(denied.Args, " ")+": permission denied: "+denied.Message, denied.Next)}, nil
		case errors.As(err, &limited):
			return steps.Result{Outcome: steps.Failed(err.Error(), limited.Next())}, nil
		case errors.As(err, &ghErr):
			return steps.Result{Outcome: steps.Failed(err.Error(), "fix what it reports, such as the network or a sign-in, then `prodcaptain resume "+in.RunID()+"`")}, nil
		}
		return steps.Result{}, err
	}
}

func (c Checker) open(in steps.Input) (*run, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return nil, errors.New("a contract step needs a run and its worktree")
	}
	rec, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return nil, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(c.getenv)
	if err != nil {
		return nil, err
	}
	p, err := profile.Load(home, rec.Project)
	if err != nil {
		return nil, err
	}
	pr, err := p.Project()
	if err != nil {
		return nil, err
	}
	schemas, err := handoff.Content(in.RunDir)
	if err != nil {
		return nil, err
	}
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	env = append(slices.Clone(env), "LC_ALL=C")
	src, srcErr := SourceOf(home, p, pr)
	return &run{in: in, home: home, profile: p, project: pr, schemas: schemas, src: src, srcErr: srcErr,
		git: gitx.Repo{Dir: in.ProjectRoot, Env: env, NoHooks: true},
		gh:  ghx.Client{Dir: in.ProjectRoot, Env: env}}, nil
}

// SHA256 is the sha256 of data in lower-case hex.
func SHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fileSHA256 is the sha256 of the file at path, or "" when there is none.
func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- a contract document of the worktree
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return SHA256(data), nil
}

// localPath is a worktree-relative path in slash form, with ./ and doubled
// slashes folded; it refuses one outside the worktree.
func localPath(p string) (string, bool) {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(p)))
	return clean, p != "" && filepath.IsLocal(clean)
}

// ApprovalsDir is where the contract approvals of a project are kept, across
// runs.
func ApprovalsDir(home, project string) string { return filepath.Join(home, "approvals", project) }

// Approval is an approval record, per schemas/approval.json.
type Approval struct {
	Gate      string          `json:"gate"`
	Artifact  string          `json:"artifact"`
	SHA256    string          `json:"sha256"`
	GitBlob   string          `json:"git_blob"`
	GitSHA    string          `json:"git_sha"`
	Decision  string          `json:"decision"`
	DecidedAt string          `json:"decided_at"`
	RunID     *string         `json:"run_id"`
	Choice    json.RawMessage `json:"choice"`
	Global    bool            `json:"global"`
	Warning   *string         `json:"warning,omitempty"`
}

// readApproval reads and validates the approval record at path.
func readApproval(schemas fs.FS, path string) (Approval, error) {
	var a Approval
	data, err := os.ReadFile(path) // #nosec G304 -- an approval record under ProdCaptain's home or the run folder
	if err != nil {
		return a, err
	}
	if err := schema.Validate(schemas, "approval", data); err != nil {
		return a, fmt.Errorf("%s: %w", path, err)
	}
	return a, json.Unmarshal(data, &a)
}

// Manifest is a contract manifest, per schemas/contract-manifest.json.
type Manifest struct {
	FeatureSlug string        `json:"feature_slug"`
	Brief       ManifestBrief `json:"brief"`
	Docs        []ManifestDoc `json:"docs"`
	BaseGitSHA  string        `json:"base_git_sha"`
	CreatedAt   string        `json:"created_at"`
}

// ManifestBrief is the brief a manifest's feature was designed from.
type ManifestBrief struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// ManifestDoc is one contract document a manifest lists.
type ManifestDoc struct {
	Role    string  `json:"role"`
	Path    string  `json:"path"`
	Section *string `json:"section"`
	SHA256  string  `json:"sha256"`
	GitSHA  string  `json:"git_sha"`
	Changed bool    `json:"changed"`
}

func decodeManifest(schemas fs.FS, data []byte) (Manifest, error) {
	var m Manifest
	if err := schema.Validate(schemas, "contract-manifest", data); err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

// Approved are the documents the project's approved manifests list: by
// path, then sha256, the approval record that approved that revision.
type Approved map[string]map[string]string

// Record is the approval of path at sha256, or "" when there is none.
func (a Approved) Record(path, sum string) string { return a[path][sum] }

func (a Approved) add(path, sum, record string) {
	if a[path] == nil {
		a[path] = map[string]string{}
	}
	if _, ok := a[path][sum]; !ok {
		a[path][sum] = record
	}
}

// ReadApproved reads the project's contract approvals in dir
// (ApprovalsDir). A record counts when it is valid, approves the contracts
// gate at the sha256 its name gives, and its manifest's text is found at that
// sha256: by the record's git blob in git, else in the copy beside it,
// <sha256>.contracts.artifact. Any other record approves nothing.
func ReadApproved(ctx context.Context, git gitx.Repo, schemas fs.FS, dir string) (Approved, error) {
	approved := Approved{}
	err := eachApproved(ctx, git, schemas, dir, func(record string, _ Approval, m Manifest) {
		for _, d := range m.Docs {
			approved.add(d.Path, d.SHA256, record)
		}
		approved.add(m.Brief.Path, m.Brief.SHA256, record)
	})
	if err != nil {
		return nil, err
	}
	return approved, nil
}

// eachApproved calls fn with each approval record in dir that counts (see
// ReadApproved), its approval and the manifest it approved.
func eachApproved(ctx context.Context, git gitx.Repo, schemas fs.FS, dir string, fn func(record string, a Approval, m Manifest)) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		sum, ok := strings.CutSuffix(e.Name(), "."+Gate+".json")
		if !ok || e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		a, err := readApproval(schemas, path)
		if err != nil || a.Gate != Gate || a.Decision != "approve" || a.SHA256 != sum {
			continue
		}
		text, ok := approvedText(ctx, git, a, filepath.Join(dir, sum+"."+Gate+".artifact"))
		if !ok {
			continue
		}
		m, err := decodeManifest(schemas, text)
		if err != nil {
			continue
		}
		fn(path, a, m)
	}
	return nil
}

// Revision is a document's revision an approval approved: its sha256 and
// git blob, and when it was approved.
type Revision struct {
	SHA256    string
	GitBlob   string
	DecidedAt string
}

// LastApproved is the revision of the document at path that the project's
// newest approval listing it approved, among the records in dir that count
// (see ReadApproved). ok is false when no approval lists it.
func LastApproved(ctx context.Context, git gitx.Repo, schemas fs.FS, dir, path string) (rev Revision, ok bool, err error) {
	err = eachApproved(ctx, git, schemas, dir, func(_ string, a Approval, m Manifest) {
		for _, d := range m.Docs {
			// RFC 3339 times in UTC order as text; a tie keeps the first.
			if d.Path == path && (!ok || a.DecidedAt > rev.DecidedAt) {
				rev, ok = Revision{SHA256: d.SHA256, GitBlob: d.GitSHA, DecidedAt: a.DecidedAt}, true
			}
		}
	})
	return rev, ok, err
}

// ApprovedManifest is the manifest at the worktree path manifest, whose text
// is data, when the project's contracts approval of that revision is on
// record in dir (ApprovalsDir): a valid record of the contracts gate,
// approving manifest at data's sha256. ok is false when there is none.
// Whether the documents it lists are still at their approved sha256 is the
// caller's to check.
func ApprovedManifest(schemas fs.FS, dir, manifest string, data []byte) (m Manifest, ok bool, err error) {
	sum := SHA256(data)
	a, err := readApproval(schemas, filepath.Join(dir, sum+"."+Gate+".json"))
	if err != nil || a.Gate != Gate || a.Decision != "approve" || a.SHA256 != sum || a.Artifact != manifest {
		return Manifest{}, false, nil
	}
	if m, err = decodeManifest(schemas, data); err != nil {
		return Manifest{}, false, fmt.Errorf("%s does not satisfy schemas/contract-manifest.json: %w", manifest, err)
	}
	return m, true, nil
}

// approvedText is the text a record approved: its git blob, else the copy
// at copyPath, with the approved sha256.
func approvedText(ctx context.Context, git gitx.Repo, a Approval, copyPath string) ([]byte, bool) {
	if out, err := git.Run(ctx, "cat-file", "blob", a.GitBlob); err == nil && SHA256([]byte(out)) == a.SHA256 {
		return []byte(out), true
	}
	data, err := os.ReadFile(copyPath) // #nosec G304 -- the copy beside an approval record
	if err == nil && SHA256(data) == a.SHA256 {
		return data, true
	}
	return nil, false
}

// Ref is a contract an issue cites in its Contract refs section, with the
// sha256 the planner recorded.
type Ref struct {
	Role    string  `json:"role"`
	Path    string  `json:"path"`
	Section *string `json:"section"`
	Cited   string  `json:"cited_sha256"`
}

var refRe = regexp.MustCompile("^- ([a-z_]*) `([^`#]*)(#[^`]*)?` sha256:([0-9a-f]{64})\\s*$")

// Refs are the contract refs of an issue body: the lines
// "- <role> `<path>[#<section>]` sha256:<hex>" of its "## Contract refs"
// section, up to the next "## " heading.
func Refs(body string) []Ref {
	var refs []Ref
	in := false
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(nil, len(body)+1)
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		switch {
		case strings.TrimRight(line, " \t") == "## Contract refs":
			in = true
			continue
		case strings.HasPrefix(line, "## "):
			in = false
		}
		if !in {
			continue
		}
		if m := refRe.FindStringSubmatch(line); m != nil {
			ref := Ref{Role: m[1], Path: m[2], Cited: m[4]}
			if section := strings.TrimPrefix(m[3], "#"); section != "" {
				ref.Section = &section
			}
			refs = append(refs, ref)
		}
	}
	return refs
}

// citedRe is the first path in backticks of a Contract refs line.
var citedRe = regexp.MustCompile("^\\s*[-*] .*?`([^`#]+)(#[^`]*)?`")

// CitedPaths are the worktree paths an issue body's "## Contract refs"
// section cites, each once, in order: the first path in backticks on each
// list line, with or without a role, a section or a sha256, as planners and
// people write them (J11.1). It reads more than Refs, which the contract
// check needs exact; a path outside the worktree is left out.
func CitedPaths(body string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case strings.TrimRight(line, " \t") == "## Contract refs":
			in = true
			continue
		case strings.HasPrefix(line, "## "):
			in = false
		}
		if !in {
			continue
		}
		if m := citedRe.FindStringSubmatch(line); m != nil {
			if p, ok := localPath(strings.TrimSpace(m[1])); ok && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}
