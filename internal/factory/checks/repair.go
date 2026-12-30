package checks

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/factory/prepare"
	"prodcaptain/internal/factory/sandbox"
	"prodcaptain/internal/profile"
)

// Repairs (#355; #332, J3.5): a check that failed with a setup class is
// repaired and run again, within a budget of its own that is never the
// check-repair budget. A repair changes the environment: the check home, the
// project's ignored build files or the variables a check gets. It never
// changes a check's command, its required flag or its permissions: when only
// a new command would work, the run only records a proposal in the project's
// setup file; no command shows or applies it yet. A repair that worked is saved for the
// project and applied at the start of its next run, while the versions it
// depended on are the same; when they change, it is tried again, on failure,
// before it is trusted.

// RepairRounds is the fixed budget of environment repairs for one check in
// one run. It is not the check-repair budget.
const RepairRounds = 2

// Keys of the project's setup file.
const (
	repairsKey   = "repairs"
	proposalsKey = "proposals"
)

// freshEnvironment is the id of the repair that empties the check home.
const freshEnvironment = "fresh-check-environment"

// savedRepair is a repair that worked: what the project's next run starts with.
type savedRepair struct {
	Versions string    `json:"versions"`
	Run      string    `json:"run"`
	At       time.Time `json:"at"`
}

// Proposal is a command change that would repair a check. ProdCaptain never
// makes it: `prodcaptain setup` shows it, and only the operator's
// confirmation changes the check (#356).
type Proposal struct {
	Check string `json:"check"`
	Text  string `json:"text"`
	// From is the check's command when it was proposed, and Command the one
	// that would replace it. A proposal with no Command is advice only.
	From    string `json:"from,omitempty"`
	Command string `json:"command,omitempty"`
}

// repairEnv is what a repair works on.
type repairEnv struct {
	worktree  string
	checkHome string
	check     profile.Check
	ignored   func(rel string) bool
}

// repairResult is what a repair did: whether it changed anything, the
// variables it adds to the check's environment, and a proposal when only a
// new command would work.
type repairResult struct {
	changed  bool
	env      []string
	proposal string
	// command is the command the proposal would put in the check.
	command string
}

// repairDef is a repair that ships with ProdCaptain and applies to every
// project.
type repairDef struct {
	id    string
	match func(output string) bool
	apply func(e repairEnv) (repairResult, error)
}

func containsAny(output string, marks ...string) bool {
	lower := strings.ToLower(output)
	for _, m := range marks {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// tempRefused matches a temp folder the sandbox refuses: a tool that writes
// the shared /tmp, or a folder outside its own TMPDIR.
func tempRefused(output string) bool {
	for _, line := range strings.Split(strings.ToLower(output), "\n") {
		if !containsAny(line, "operation not permitted", "permission denied", "could not create", "failed to create") {
			continue
		}
		// Java's File.createTempFile, which ignores TMPDIR, names no path.
		if containsAny(line, "/tmp", "/var/folders", "java.io.tmpdir", "temporary", "tmpdir", "java.io.ioexception: operation not permitted") {
			return true
		}
	}
	return false
}

// removeStaleCMakeCaches removes the CMake caches git ignores that were made
// for another folder, so the build makes a new one.
func removeStaleCMakeCaches(e repairEnv) (repairResult, error) {
	var res repairResult
	err := filepath.WalkDir(e.worktree, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || d.Name() != "CMakeCache.txt" {
			return nil
		}
		rel, err := filepath.Rel(e.worktree, p)
		if err != nil || !e.ignored(rel) {
			return nil
		}
		data, err := os.ReadFile(p) // #nosec G304 -- the project's own ignored file
		if err != nil || strings.Contains(string(data), "CMAKE_HOME_DIRECTORY:INTERNAL="+e.worktree+"\n") {
			return nil
		}
		if os.Remove(p) == nil {
			res.changed = true
			_ = os.RemoveAll(filepath.Join(filepath.Dir(p), "CMakeFiles"))
		}
		return nil
	})
	return res, err
}

// sharedTmp matches a command that names the shared /tmp itself.
var sharedTmp = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])/tmp($|[^A-Za-z0-9_.-])`)

// useCheckHomeTemp points the tools at a temp folder in the check home.
func useCheckHomeTemp(e repairEnv) (repairResult, error) {
	if sharedTmp.MatchString(e.check.Command) {
		// Only a new command would work: propose it.
		return repairResult{proposal: "Change check " + e.check.ID + " to write its temporary files under $TMPDIR, not /tmp: " +
			"the sandbox refuses the shared /tmp, and ProdCaptain doesn't change a check's command without your confirmation.",
			command: sharedTmp.ReplaceAllString(e.check.Command, "${1}$$TMPDIR${2}")}, nil
	}
	dir := filepath.Join(e.checkHome, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return repairResult{}, err
	}
	opt := "-Djava.io.tmpdir=" + dir
	return repairResult{changed: true, env: []string{"JAVA_TOOL_OPTIONS=" + opt, sandbox.GradleOpts + " " + opt, "TMP=" + dir, "TEMP=" + dir}}, nil
}

// emptyCheckHome gives the check a fresh environment: the check home is safe
// to delete (the user guide).
func emptyCheckHome(e repairEnv) (repairResult, error) {
	entries, err := os.ReadDir(e.checkHome)
	if err != nil || len(entries) == 0 {
		return repairResult{}, nil
	}
	for _, en := range entries {
		if err := os.RemoveAll(filepath.Join(e.checkHome, en.Name())); err != nil {
			return repairResult{}, err
		}
	}
	return repairResult{changed: true}, nil
}

// repairDefs are the repairs for failures seen across projects, most specific
// first; the fresh environment is the last resort.
var repairDefs = []repairDef{
	{id: "stale-build-files", apply: removeStaleCMakeCaches,
		match: func(o string) bool {
			return containsAny(o, "cmakecache.txt", "does not match the source", "different than the directory")
		}},
	{id: "temp-folder", match: tempRefused, apply: useCheckHomeTemp},
	{id: freshEnvironment, match: func(string) bool { return true }, apply: emptyCheckHome},
}

// ignoredIn reports whether git ignores a path of worktree.
func ignoredIn(ctx context.Context, worktree string) func(string) bool {
	return func(rel string) bool {
		cmd := exec.CommandContext(ctx, "git", "check-ignore", "-q", "--", rel) // #nosec G204 -- fixed arguments
		cmd.Dir = worktree
		return cmd.Run() == nil
	}
}

// versionsOf are the versions of the tools the project's checks need now.
func versionsOf(ctx context.Context, worktree string) string {
	plan, err := prepare.Detect(worktree, prepare.Options{Ignored: ignoredIn(ctx, worktree)})
	if err != nil {
		return ""
	}
	return plan.Versions()
}

func readSaved(home, project string) map[string]savedRepair {
	saved := map[string]savedRepair{}
	if f, err := readSetup(SetupPath(home, project)); err == nil {
		if raw, ok := f.Other[repairsKey]; ok {
			_ = json.Unmarshal(raw, &saved)
		}
	}
	if saved == nil {
		saved = map[string]savedRepair{}
	}
	return saved
}

// applySaved starts a check with the project's saved repairs whose versions
// are still the ones they worked with. One whose versions changed is not
// trusted: it is tried again, on failure, and saved again.
func applySaved(ctx context.Context, home, project string, c profile.Check, spec sandbox.Spec) sandbox.Spec {
	saved := readSaved(home, project)
	if len(saved) == 0 {
		return spec
	}
	versions := versionsOf(ctx, spec.Worktree)
	e := repairEnv{worktree: spec.Worktree, checkHome: spec.CheckHome, check: c, ignored: ignoredIn(ctx, spec.Worktree)}
	for _, d := range repairDefs {
		s, ok := saved[d.id]
		if !ok || s.Versions != versions || d.id == freshEnvironment {
			continue
		}
		if res, err := d.apply(e); err == nil && len(res.env) > 0 {
			spec.Env = append(slices.Clone(spec.Env), res.env...)
		}
	}
	return spec
}

// updateRepairs edits the project's saved repairs.
func updateRepairs(home, project string, change func(map[string]savedRepair)) error {
	return updateSetup(home, project, func(f *setupFile) {
		saved := map[string]savedRepair{}
		if raw, ok := f.Other[repairsKey]; ok {
			_ = json.Unmarshal(raw, &saved)
		}
		if saved == nil {
			saved = map[string]savedRepair{}
		}
		change(saved)
		if raw, err := json.Marshal(saved); err == nil {
			f.Other[repairsKey] = raw
		}
	})
}

// ReadProposals are the command changes the runs proposed for the project.
func ReadProposals(home, project string) ([]Proposal, error) {
	f, err := readSetup(SetupPath(home, project))
	if err != nil {
		return nil, err
	}
	var out []Proposal
	if raw, ok := f.Other[proposalsKey]; ok {
		_ = json.Unmarshal(raw, &out)
	}
	return out, nil
}

func recordProposal(home, project string, p Proposal) error {
	return updateSetup(home, project, func(f *setupFile) {
		var all []Proposal
		if raw, ok := f.Other[proposalsKey]; ok {
			_ = json.Unmarshal(raw, &all)
		}
		if !slices.Contains(all, p) {
			all = append(all, p)
		}
		if raw, err := json.Marshal(all); err == nil {
			f.Other[proposalsKey] = raw
		}
	})
}
