package runs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/runner"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/engine/workflowcatalog"
	"prodcaptain/internal/profile"
)

// The files of a run folder (architecture, Storage and file layout). The
// engine writes events.jsonl, metrics.json and steps/ beside them.
const (
	RunFile      = "run.json"
	StateFile    = "state.json"
	DriverLog    = "driver.log"
	ManifestFile = "manifest.json" // in snapshot/
)

// contentRoots are the folders of the shipped content a run snapshots.
var contentRoots = []string{"workflows", "skills", "schemas"}

// Run is a run's run.json, written once when the run is created.
type Run struct {
	ID       string `json:"run_id"`
	Workflow string `json:"workflow"`
	// WorkflowFile is the workflow's path in the snapshot, with slashes.
	WorkflowFile string            `json:"workflow_file"`
	Params       map[string]string `json:"params"`
	Version      string            `json:"version"`
	Commit       string            `json:"commit,omitempty"`
	Project      string            `json:"project"`
	Worktree     string            `json:"worktree"`
	Parent       string            `json:"parent,omitempty"`
	// Within is the run this one runs under, as a milestone run runs each
	// child develop-issue run in its own driver, under its worktree claim
	// (J3b). "" for a run started on its own.
	Within    string    `json:"within,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Manifest is the snapshot's manifest.json: the sha256 of each file the run
// copied, by its path in the snapshot.
type Manifest struct {
	Files map[string]string `json:"files"`
}

// Spec is what a new run starts from.
type Spec struct {
	// Home is ProdCaptain's folder; the run goes under Home/runs/<Project>/.
	Home string
	// Content holds the workflows/, skills/ and schemas/ the run snapshots.
	Content  fs.FS
	Workflow string
	Params   map[string]string
	Project  string
	Worktree string
	// Pins are the run's first pins, resolved from the settings and profile.
	Pins            profile.Pins
	Version, Commit string
	Parent          string
	// Within is the run the new one runs under (Run.Within).
	Within string
	// Target is the branch the new run delivers to when it isn't the
	// profile's base branch (TargetFile): it is in the run's folder from the
	// start, so no driver ever finds the run without it. Nil is none.
	Target *Target
	// Prerequisites runs the checks the workflow's prerequisites field lists
	// in the worktree the run starts in, before anything is written: an error
	// refuses the start, and no run folder is made. It is called even when
	// the workflow lists none, so it may add the checks every run start runs.
	// The warnings it returns are recorded in the new run's events.jsonl. Nil
	// runs none.
	Prerequisites func(workflow, worktree string, ids []string) ([]Warning, error)
}

// Warning is a warning a run's start found, which the run records in its
// events.jsonl as a warning event.
type Warning struct {
	Check   string
	Message string
	Fix     string
}

// RunsDir is the folder of every project's runs.
func RunsDir(home string) string { return filepath.Join(home, "runs") }

// HomeOf is the ProdCaptain home that holds the run folder dir, as
// <home>/runs/<project>/<id>; ok is false for a folder elsewhere.
func HomeOf(dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	home := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	return home, filepath.Dir(filepath.Dir(dir)) == RunsDir(home)
}

// start refuses a spec no run can start from, then runs the workflow's
// prerequisites. It writes nothing, and returns the workflow's path in the
// content and the warnings the new run records.
func (s Spec) start() (file string, warnings []Warning, err error) {
	file, prerequisites, err := s.check()
	if err != nil {
		return "", nil, err
	}
	if s.Prerequisites != nil {
		if warnings, err = s.Prerequisites(s.Workflow, s.Worktree, prerequisites); err != nil {
			return "", nil, err
		}
	}
	return file, warnings, nil
}

// check refuses a spec no run can start from: a run keeps its workflow,
// parameters and pins, so one its driver refuses could never start. It writes
// nothing, and returns the workflow's path in the content and the
// prerequisites it declares.
func (s Spec) check() (file string, prerequisites []string, err error) {
	if !validName(s.Project) {
		return "", nil, fmt.Errorf("invalid project id %q", s.Project)
	}
	if info, err := os.Stat(s.Worktree); err != nil || !info.IsDir() {
		return "", nil, fmt.Errorf("the worktree %s is not a folder", s.Worktree)
	}
	if file, err = findWorkflow(s.Content, s.Workflow); err != nil {
		return "", nil, err
	}
	if prerequisites, err = checkWorkflow(s.Content, file, s.Params); err != nil {
		return "", nil, err
	}
	if _, err := config.FromPins(s.Pins.Effective().Roles); err != nil {
		return "", nil, fmt.Errorf("the run's pins, from the settings and profile: %w", err)
	}
	return file, prerequisites, nil
}

// Create makes a new run's folder before anything runs (ADR-003): the
// snapshot of the content with its manifest, run.json and the first pins. Its
// state says running, so a driver that never starts leaves it interrupted,
// and resume starts it. The spec is checked, and the workflow's prerequisites
// run, before anything is written. The folder is built under the project's
// staging folder, which Find and List don't search, and moved into place
// whole.
func Create(s Spec) (dir string, run Run, err error) {
	file, warnings, err := s.start()
	if err != nil {
		return "", Run{}, err
	}
	return create(s, file, warnings)
}

// create makes the folder of a run of the workflow at file, from a spec start
// accepted, with the warnings start found as its first events.
func create(s Spec, file string, warnings []Warning) (dir string, run Run, err error) {
	run = Run{
		ID: newID(), Workflow: s.Workflow, WorkflowFile: file,
		Params: maps.Clone(s.Params), Version: s.Version, Commit: s.Commit,
		Project: s.Project, Worktree: s.Worktree, Parent: s.Parent, Within: s.Within, CreatedAt: time.Now().UTC(),
	}
	if run.Params == nil {
		run.Params = map[string]string{}
	}
	parent := filepath.Join(RunsDir(s.Home), s.Project)
	staging := filepath.Join(parent, stagingDir)
	holders := runHolders(s.Home, parent)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return "", Run{}, err
	}
	building := filepath.Join(staging, run.ID)
	if err := os.Mkdir(building, 0o700); err != nil {
		return "", Run{}, err
	}
	defer func() { _ = os.RemoveAll(building) }() // a run is created whole, or not at all
	err = errors.Join(
		snapshot(s.Content, filepath.Join(building, stateio.SnapshotDir)),
		writeOnce(filepath.Join(building, RunFile), run),
		profile.WritePins(building, s.Pins),
		stateio.UpdateLifecycle(building, func(l *model.Lifecycle) { l.Status = model.StatusRunning }),
		recordWarnings(building, warnings),
		recordTarget(building, s.Target),
	)
	if err != nil {
		return "", Run{}, err
	}
	if err := stateio.SyncDirectory(building); err != nil {
		return "", Run{}, err
	}
	folder := filepath.Join(parent, run.ID)
	if err := os.Rename(building, folder); err != nil {
		return "", Run{}, fmt.Errorf("publish the run: %w", err)
	}
	for _, holder := range holders {
		if err := syncRunsDir(holder); err != nil {
			return folder, run, fmt.Errorf("the run %s was created but not started: %w", run.ID, err)
		}
	}
	return folder, run, nil
}

// recordWarnings writes the warnings a run's start found into the events.jsonl
// of the run being built in dir, as warning events, before the engine writes
// any: the engine's log continues after them.
func recordWarnings(dir string, warnings []Warning) error {
	if len(warnings) == 0 {
		return nil
	}
	log, err := audit.NewLogger(filepath.Join(dir, audit.EventsFile))
	if err != nil {
		return err
	}
	for _, w := range warnings {
		log.Emit(audit.Event{Type: audit.EventWarning, Data: map[string]any{"check": w.Check, "message": w.Message, "fix": w.Fix}})
	}
	log.Close()
	return nil
}

// runHolders are the folders Create syncs, so that a published run is still
// found after a reboot: the project's runs folder, each folder above it up to
// home, and, when home doesn't exist yet, those above it up to the first that
// does. Those up to home are listed even when they exist: a Create that failed
// or still runs may have made them and not synced them.
func runHolders(home, project string) []string {
	holders := []string{project, RunsDir(home), home}
	for dir := home; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		holders = append(holders, filepath.Dir(dir))
	}
	return holders
}

// syncRunsDir makes the entries of a folder that holds runs durable. It is a
// variable so a test can see what is synced, and make it fail.
var syncRunsDir = stateio.SyncDirectory

// syncSnapshotPath makes one file or folder of a snapshot durable. It is a
// variable so a test can see what is synced, and make it fail.
var syncSnapshotPath = stateio.SyncDirectory

// stagingDir is the folder, in a project's runs folder, where Create builds a
// run. Find and List look for run.json one level higher, so they never see a
// run there.
const stagingDir = ".staging"

// checkWorkflow checks the workflow at file in content, and params against
// its parameters, as the run of it will, and returns the prerequisites it
// declares.
func checkWorkflow(content fs.FS, file string, params map[string]string) ([]string, error) {
	data, err := fs.ReadFile(content, file)
	if err != nil {
		return nil, fmt.Errorf("read the workflow: %w", err)
	}
	workflow, err := loader.ParseWorkflowSource(data, file, loader.Options{})
	if err != nil {
		return nil, fmt.Errorf("workflow %s: %w", file, err)
	}
	prerequisites, err := parsePrerequisites(data, file)
	if err != nil {
		return nil, err
	}
	return prerequisites, runner.ValidateParams(&workflow, params)
}

// Prerequisites returns the prerequisites the latest version of the workflow
// in content declares: the IDs of the doctor checks a run of it needs before
// it starts.
func Prerequisites(content fs.FS, workflow string) ([]string, error) {
	file, err := findWorkflow(content, workflow)
	if err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(content, file)
	if err != nil {
		return nil, fmt.Errorf("read the workflow: %w", err)
	}
	return parsePrerequisites(data, file)
}

// Params returns the parameters the latest version of the workflow in
// content declares.
func Params(content fs.FS, workflow string) ([]model.Param, error) {
	file, err := findWorkflow(content, workflow)
	if err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(content, file)
	if err != nil {
		return nil, fmt.Errorf("read the workflow: %w", err)
	}
	w, err := loader.ParseWorkflowSource(data, file, loader.Options{})
	if err != nil {
		return nil, fmt.Errorf("workflow %s: %w", file, err)
	}
	return w.Params, nil
}

// Workflow is one workflow a run can start, as Home lists it: the latest
// version of each one the content ships that is not hidden.
type Workflow struct {
	Name          string        `json:"name"`
	File          string        `json:"file"`
	Description   string        `json:"description,omitempty"`
	Params        []model.Param `json:"params"`
	Prerequisites []string      `json:"prerequisites"`
}

// workflowFiles are the names of the workflow files content ships.
func workflowFiles(content fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(content, "workflows")
	if err != nil {
		return nil, fmt.Errorf("read the shipped workflows: %w", err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && (strings.HasSuffix(e.Name(), ".yaml") || strings.HasSuffix(e.Name(), ".yml")) {
			files = append(files, e.Name())
		}
	}
	return files, nil
}

// Ships reports whether content ships the workflow name, hidden or not, as
// a next action may name one that only a screen starts, such as
// approve-contracts.
func Ships(content fs.FS, name string) bool {
	files, err := workflowFiles(content)
	if err != nil {
		return false
	}
	for _, g := range workflowcatalog.Build(files).Groups {
		if g.CanonicalName == name && g.Err == nil && g.Selected != nil {
			return true
		}
	}
	return false
}

// Workflows lists the workflows in content a run can start, by name: the
// latest version of each, leaving out the hidden ones, which only another
// workflow runs.
func Workflows(content fs.FS) ([]Workflow, error) {
	files, err := workflowFiles(content)
	if err != nil {
		return nil, err
	}
	list := []Workflow{}
	for _, g := range workflowcatalog.Build(files).Groups {
		if g.Err != nil || g.Selected == nil {
			return nil, fmt.Errorf("workflow %q: %v", g.CanonicalName, g.Err)
		}
		file := path.Join("workflows", g.Selected.Path)
		data, err := fs.ReadFile(content, file)
		if err != nil {
			return nil, fmt.Errorf("read the workflow: %w", err)
		}
		w, err := loader.ParseWorkflowSource(data, file, loader.Options{})
		if err != nil {
			return nil, fmt.Errorf("workflow %s: %w", file, err)
		}
		if w.Hidden {
			continue
		}
		prerequisites, err := parsePrerequisites(data, file)
		if err != nil {
			return nil, err
		}
		params := w.Params
		if params == nil {
			params = []model.Param{}
		}
		if prerequisites == nil {
			prerequisites = []string{}
		}
		list = append(list, Workflow{Name: g.CanonicalName, File: file, Description: strings.TrimSpace(w.Description), Params: params, Prerequisites: prerequisites})
	}
	slices.SortFunc(list, func(a, b Workflow) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// parsePrerequisites reads a workflow's prerequisites field: when present, a
// list of check IDs, each a non-empty string named once. A null field or entry
// is refused, not dropped. The engine ignores the field; whether each ID is a
// check is for the registry that runs them.
func parsePrerequisites(data []byte, file string) ([]string, error) {
	var decl struct {
		Prerequisites yaml.Node `yaml:"prerequisites"`
	}
	if err := yaml.Unmarshal(data, &decl); err != nil {
		return nil, fmt.Errorf("workflow %s: prerequisites must be a list of check IDs: %w", file, err)
	}
	field := decl.Prerequisites
	switch field.Kind {
	case 0: // absent
		return nil, nil
	case yaml.SequenceNode:
	default:
		return nil, fmt.Errorf("workflow %s: prerequisites must be a list of check IDs (line %d)", file, field.Line)
	}
	ids := make([]string, 0, len(field.Content))
	for i, n := range field.Content {
		switch {
		case n.Kind == yaml.ScalarNode && (n.Tag == "!!null" || n.Tag == "!!str" && strings.TrimSpace(n.Value) == ""):
			return nil, fmt.Errorf("workflow %s: prerequisites: entry %d is empty", file, i+1)
		case n.Kind != yaml.ScalarNode || n.Tag != "!!str":
			return nil, fmt.Errorf("workflow %s: prerequisites: entry %d must be a check ID (line %d)", file, i+1, n.Line)
		case slices.Contains(ids, n.Value):
			return nil, fmt.Errorf("workflow %s: prerequisites: %q is listed twice", file, n.Value)
		}
		ids = append(ids, n.Value)
	}
	return ids, nil
}

// ReadRun reads the run.json of the run folder dir.
func ReadRun(dir string) (Run, error) {
	var r Run
	data, err := os.ReadFile(filepath.Join(dir, RunFile)) // #nosec G304 -- a run folder
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Join(dir, RunFile), err)
	}
	return r, nil
}

// ErrNotFound is a run ID no run folder has.
var ErrNotFound = errors.New("no such run")

// Find returns the folder of the run with the given ID, in any project.
func Find(home, id string) (string, error) {
	if !validName(id) {
		return "", fmt.Errorf("%w: %q is not a run ID", ErrNotFound, id)
	}
	matches, err := filepath.Glob(filepath.Join(escapeGlob(RunsDir(home)), "*", id, RunFile))
	if err != nil {
		return "", err
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%w: %s", ErrNotFound, id)
	case 1:
		return filepath.Dir(matches[0]), nil
	default:
		return "", fmt.Errorf("the run ID %s is in more than one project: %s", id, strings.Join(matches, ", "))
	}
}

// validName accepts one plain path element, with no pattern characters, as
// Find globs it.
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\*?[`) && filepath.IsLocal(name)
}

// newID is a run ID: the UTC time it was created, which sorts, and a random
// suffix, which keeps two runs of one second apart.
func newID() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// findWorkflow returns the path in content of the workflow's latest version.
func findWorkflow(content fs.FS, name string) (string, error) {
	entries, err := fs.ReadDir(content, "workflows")
	if err != nil {
		return "", fmt.Errorf("read the shipped workflows: %w", err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && (strings.HasSuffix(e.Name(), ".yaml") || strings.HasSuffix(e.Name(), ".yml")) {
			files = append(files, e.Name())
		}
	}
	catalog := workflowcatalog.Build(files)
	group, ok := catalog.Lookup(name)
	if !ok {
		var names []string
		for _, g := range catalog.Groups {
			names = append(names, g.CanonicalName)
		}
		available := "none yet"
		if len(names) > 0 {
			available = strings.Join(names, ", ")
		}
		return "", fmt.Errorf("there is no workflow %q (this build has: %s)", name, available)
	}
	if group.Err != nil || group.Selected == nil {
		return "", fmt.Errorf("workflow %q: %v", name, group.Err)
	}
	return path.Join("workflows", group.Selected.Path), nil
}

// snapshot copies the content's roots into dir, writes the manifest, and
// makes every file and folder of dir durable: resume loads nothing else.
func snapshot(content fs.FS, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	m := Manifest{Files: map[string]string{}}
	for _, root := range contentRoots {
		err := fs.WalkDir(content, root, func(name string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			if !e.Type().IsRegular() {
				return fmt.Errorf("snapshot: %s is not a regular file", name)
			}
			sum, err := copyFile(content, name, filepath.Join(dir, filepath.FromSlash(name)))
			m.Files[name] = sum
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("snapshot the run's content: %w", err)
		}
	}
	if err := writeOnce(filepath.Join(dir, ManifestFile), m); err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return syncSnapshotPath(path)
	})
}

func copyFile(content fs.FS, name, to string) (string, error) {
	in, err := content.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return "", err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- a new file in the run's snapshot
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, sum), in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return hex.EncodeToString(sum.Sum(nil)), err
}

// writeOnce writes v as indented JSON to a file that must not exist yet.
func writeOnce(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- a new file in a run folder
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if syncErr := f.Sync(); err == nil {
		err = syncErr
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// ReadManifest reads the run's snapshot manifest.
func ReadManifest(dir string) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(filepath.Join(dir, stateio.SnapshotDir, ManifestFile)) // #nosec G304 -- a run folder
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}
