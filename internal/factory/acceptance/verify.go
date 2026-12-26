package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// ReportName is the report verify writes beside the binary, in dist/<tag>/,
// which the release tool publishes with the release.
const ReportName = "acceptance-report.json"

// contentRoots are the folders a run snapshots, which the skills diff
// compares with the baseline commit.
var contentRoots = []string{"workflows", "skills", "schemas"}

// Outcome is one group of checks. It passes when it has no failure.
type Outcome struct {
	OK       bool     `json:"ok"`
	Checked  int      `json:"checked"`
	Failures []string `json:"failures"`
}

func (o *Outcome) check() { o.Checked++ }
func (o *Outcome) fail(format string, args ...any) {
	o.Failures = append(o.Failures, fmt.Sprintf(format, args...))
}

func newOutcome() *Outcome { return &Outcome{Failures: []string{}} }

// Report is acceptance verify's result, and the acceptance report a release
// carries: it names the sha256 of the binary acceptance ran with, which the
// release tool checks against the bytes it publishes.
type Report struct {
	OK           bool   `json:"ok"`
	BinarySHA256 string `json:"binary_sha256"`
	Version      string `json:"version"`
	// Baseline is the commit the binary was built from, the tag's.
	Baseline string `json:"baseline"`
	// CLIs are the agent CLI versions the runs pinned, by provider: with
	// the binary's version, they replace OldFactory's agent_runner_version.
	CLIs     map[string]string   `json:"clis"`
	Targets  []TargetResult      `json:"targets"`
	Journeys map[string][]string `json:"journeys"`
	Binding  *Outcome            `json:"binding"`
	Pins     *Outcome            `json:"pins"`
	// SkillsDiff compares each run's snapshot with the baseline's
	// workflows, skills and schemas.
	SkillsDiff *Outcome  `json:"skills_diff"`
	Artifacts  *Outcome  `json:"artifacts"`
	Isolation  *Outcome  `json:"isolation"`
	Coverage   *Outcome  `json:"coverage"`
	VerifiedAt time.Time `json:"verified_at"`
}

// TargetResult is one target's runs, by run ID.
type TargetResult struct {
	Repo string   `json:"repo"`
	Runs []string `json:"runs"`
}

// Groups are the report's groups of checks, by name, in order.
func (r *Report) Groups() []Group {
	return []Group{{"binding", r.Binding}, {"pins", r.Pins}, {"skills_diff", r.SkillsDiff},
		{"artifacts", r.Artifacts}, {"isolation", r.Isolation}, {"coverage", r.Coverage}}
}

// Group is one named group of checks.
type Group struct {
	Name    string
	Outcome *Outcome
}

// Verifier checks the runs acceptance made in the acceptance folder Dir
// against the release build, with the baseline commit read from Checkout, a
// checkout of the release repository. It only reads.
type Verifier struct {
	Dir        string
	Binary     Binary
	Spec       *Spec
	SpecSHA256 string
	Checkout   string
	Now        func() time.Time
}

// scanFile is one file of a run folder, for the isolation scan.
type scanFile struct {
	run, rel string
	data     []byte
}

// Verify checks the evidence. It refuses, with an error, when there is
// nothing to check: no ledger, a ledger another binary or spec wrote, or a
// checkout without the baseline commit. Otherwise it returns the report,
// whose OK says whether every check passed.
func (v *Verifier) Verify() (*Report, error) {
	ledger, err := ReadLedger(v.Dir)
	if errors.Is(err, ErrNoLedger) {
		return nil, fmt.Errorf("acceptance has not run in %s: run acceptance run --spec <spec> --wait first", v.Dir)
	}
	if err != nil {
		return nil, err
	}
	if err := ledger.matches(v.Binary, v.SpecSHA256, v.Dir); err != nil {
		return nil, err
	}
	children, err := v.children()
	if err != nil {
		return nil, err
	}
	baseline, err := v.baseline()
	if err != nil {
		return nil, err
	}
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	r := &Report{BinarySHA256: v.Binary.SHA256, Version: v.Binary.Version, Baseline: v.Binary.Commit,
		CLIs: map[string]string{}, Targets: []TargetResult{}, Journeys: map[string][]string{},
		Binding: newOutcome(), Pins: newOutcome(), SkillsDiff: newOutcome(), Artifacts: newOutcome(),
		Isolation: newOutcome(), Coverage: newOutcome(), VerifiedAt: now().UTC()}
	cliRuns := map[string]map[string][]string{} // provider → version → run IDs
	texts := make([][]scanFile, len(v.Spec.Targets))
	projects := make([]map[string]bool, len(v.Spec.Targets))
	for i, t := range v.Spec.Targets {
		var ts TargetState
		if i < len(ledger.Targets) {
			ts = ledger.Targets[i]
		}
		tr := TargetResult{Repo: t.Repo, Runs: []string{}}
		projects[i] = map[string]bool{}
		if ts.Profile != "" {
			projects[i][ts.Profile] = true
		}
		for j, spec := range t.Runs {
			id := ""
			if j < len(ts.Runs) {
				id = ts.Runs[j]
			}
			where := fmt.Sprintf("%s run %d (%s)", t.Repo, j+1, spec.Workflow)
			r.Binding.check()
			if id == "" {
				r.Binding.fail("%s was never started", where)
				continue
			}
			tr.Runs = append(tr.Runs, id)
			dir, run, bound := v.bind(r.Binding, where, id, spec, ts, projects[i])
			if dir == "" {
				continue
			}
			v.pins(r.Pins, id, dir, cliRuns)
			v.skillsDiff(r.SkillsDiff, id, dir, baseline)
			texts[i] = append(texts[i], v.artifacts(r.Artifacts, id, dir, spec.Expected(), spec.Artifacts)...)
			// The runs that ran within this one, as a milestone run's
			// children do its delivery, are checked as it is, but for
			// the workflow and the state the spec gives it alone.
			for _, child := range descendants(children, id) {
				cwhere := fmt.Sprintf("%s, within run %s", where, id)
				tr.Runs = append(tr.Runs, child.ID)
				r.Binding.check()
				if !v.bindBuild(r.Binding, cwhere, child.ID, child.Run, ts, projects[i]) {
					bound = false
				}
				v.pins(r.Pins, child.ID, child.Dir, cliRuns)
				v.skillsDiff(r.SkillsDiff, child.ID, child.Dir, baseline)
				texts[i] = append(texts[i], v.artifacts(r.Artifacts, child.ID, child.Dir, child.Status, nil)...)
			}
			if bound {
				for _, jn := range spec.Journeys {
					r.Journeys[jn] = append(r.Journeys[jn], run.ID)
				}
			}
		}
		r.Targets = append(r.Targets, tr)
	}
	for _, provider := range slices.Sorted(maps.Keys(cliRuns)) {
		versions := cliRuns[provider]
		r.Pins.check()
		if len(versions) > 1 {
			var each []string
			for _, ver := range slices.Sorted(maps.Keys(versions)) {
				each = append(each, fmt.Sprintf("%s by %s", ver, strings.Join(versions[ver], ", ")))
			}
			r.Pins.fail("the runs pinned more than one %s version: %s; acceptance holds for one version of each CLI", provider, strings.Join(each, "; "))
		}
		r.CLIs[provider] = strings.Join(slices.Sorted(maps.Keys(versions)), ", ")
	}
	v.isolation(r.Isolation, texts, projects)
	for _, jn := range Journeys {
		r.Coverage.check()
		if len(r.Journeys[jn]) == 0 {
			r.Coverage.fail("journey %s has no verified run on any target: the spec assigns it none, or its runs failed binding", jn)
		}
	}
	r.OK = true
	for _, g := range r.Groups() {
		g.Outcome.OK = len(g.Outcome.Failures) == 0
		r.OK = r.OK && g.Outcome.OK
	}
	return r, nil
}

// bind checks one run against its spec entry and the release build, and
// returns its folder ("" when it can't be read), its run.json, and whether
// every binding check passed.
func (v *Verifier) bind(o *Outcome, where, id string, spec Run, ts TargetState, projects map[string]bool) (string, runs.Run, bool) {
	before := len(o.Failures)
	dir, err := runs.Find(HomeOf(v.Dir), id)
	if err != nil {
		o.fail("%s: run %s: %v", where, id, err)
		return "", runs.Run{}, false
	}
	if i, err := os.Lstat(dir); err != nil || !i.IsDir() {
		o.fail("%s: run %s: the run folder is not a plain folder", where, id)
		return "", runs.Run{}, false
	}
	run, err := runs.ReadRun(dir)
	if err != nil {
		o.fail("%s: run %s: run.json can't be read: %v", where, id, err)
		return "", runs.Run{}, false
	}
	v.bindBuild(o, where, id, run, ts, projects)
	if run.Workflow != spec.Workflow {
		o.fail("%s: run %s is of workflow %q, and the spec expects %q", where, id, run.Workflow, spec.Workflow)
	}
	info, err := runs.Status(dir)
	switch {
	case err != nil:
		o.fail("%s: run %s: its status can't be read: %v", where, id, err)
	case info.Status != spec.Expected():
		o.fail("%s: run %s is %s, and the spec expects %s", where, id, info.Status, spec.Expected())
	}
	return dir, run, len(o.Failures) == before
}

// bindBuild checks what binds any run of the target to the release: its
// run.json names it, this release made it, in the target's fresh clone, for
// the target's one project. It reports whether every check passed.
func (v *Verifier) bindBuild(o *Outcome, where, id string, run runs.Run, ts TargetState, projects map[string]bool) bool {
	before := len(o.Failures)
	o.check()
	if run.ID != id {
		o.fail("%s: run %s: run.json names run %q", where, id, run.ID)
	}
	if run.Version != v.Binary.Version || run.Commit != v.Binary.Commit {
		o.fail("%s: run %s was made by prodcaptain %s at %s, not by this release, %s at %s", where, id, run.Version, short(run.Commit), v.Binary.Version, short(v.Binary.Commit))
	}
	if !samePath(run.Worktree, ts.Clone) {
		o.fail("%s: run %s ran in %s, not in the target's fresh clone %s", where, id, run.Worktree, ts.Clone)
	}
	if len(projects) > 0 && !projects[run.Project] {
		o.fail("%s: run %s is of project %q, and the target's other runs of %s", where, id, run.Project, strings.Join(slices.Sorted(maps.Keys(projects)), ", "))
	}
	projects[run.Project] = true
	return len(o.Failures) == before
}

// children are the runs of the runs' ProdCaptain home that ran within another, by
// the ID of that run (runs.Run.Within).
func (v *Verifier) children() (map[string][]runs.Info, error) {
	all, err := runs.List(HomeOf(v.Dir))
	if err != nil {
		return nil, fmt.Errorf("list the acceptance runs: %w", err)
	}
	out := map[string][]runs.Info{}
	for _, info := range all {
		if info.Within != "" {
			out[info.Within] = append(out[info.Within], info)
		}
	}
	for _, list := range out {
		slices.SortFunc(list, func(a, b runs.Info) int { return strings.Compare(a.ID, b.ID) })
	}
	return out, nil
}

// descendants are the runs that ran within the run id, at any depth.
func descendants(children map[string][]runs.Info, id string) []runs.Info {
	var out []runs.Info
	seen := map[string]bool{id: true}
	todo := []string{id}
	for len(todo) > 0 {
		next := todo[0]
		todo = todo[1:]
		for _, c := range children[next] {
			if !seen[c.ID] {
				seen[c.ID] = true
				out = append(out, c)
				todo = append(todo, c.ID)
			}
		}
	}
	return out
}

// pins checks the run's pins and its snapshot's integrity, and records the
// CLI versions it pinned.
func (v *Verifier) pins(o *Outcome, id, dir string, cliRuns map[string]map[string][]string) {
	o.check()
	p, err := profile.ReadPins(dir)
	if err != nil {
		o.fail("run %s: pins.json can't be read: %v", id, err)
	} else {
		for _, provider := range slices.Sorted(maps.Keys(p.CLIs)) {
			ver := p.CLIs[provider].Version
			if ver == "" {
				o.fail("run %s: the pinned %s CLI has no version", id, provider)
				continue
			}
			o.check()
			if want, ok := agentcli.Pins[provider]; !ok || ver != want.Version {
				o.fail("run %s ran %s %s, not the version this release pins, %s: install it with prodcaptain install-cli %s, or put it first on PATH, then run the run again", id, provider, ver, want.Version, provider)
			}
			if cliRuns[provider] == nil {
				cliRuns[provider] = map[string][]string{}
			}
			cliRuns[provider][ver] = append(cliRuns[provider][ver], id)
		}
	}
	o.check()
	m, err := runs.ReadManifest(dir)
	if err != nil {
		o.fail("run %s: the snapshot manifest can't be read: %v", id, err)
		return
	}
	diffs, err := runs.SnapshotDiffs(dir, m)
	if err != nil {
		o.fail("run %s: %v", id, err)
	}
	for _, d := range diffs {
		o.fail("run %s: its snapshot differs from its manifest: %s", id, d)
	}
}

// skillsDiff compares the run's snapshot manifest with the baseline.
func (v *Verifier) skillsDiff(o *Outcome, id, dir string, baseline map[string]string) {
	o.check()
	m, err := runs.ReadManifest(dir)
	if err != nil {
		o.fail("run %s: the snapshot manifest can't be read: %v", id, err)
		return
	}
	for _, d := range diffHashes(baseline, m.Files) {
		o.fail("run %s: %s", id, d)
	}
}

// requiredArtifacts are the files every run leaves, and the ones a run that
// ran its steps leaves too.
func requiredArtifacts(state string) []string {
	req := []string{runs.RunFile, profile.PinsFile, runs.StateFile, stateio.SnapshotDir + "/" + runs.ManifestFile}
	if state == "completed" {
		req = append(req, "events.jsonl")
	}
	return req
}

// artifacts checks the files the run must leave, refuses a link anywhere in
// its folder, and returns its files outside the snapshot, which every target
// shares, for the isolation scan.
func (v *Verifier) artifacts(o *Outcome, id, dir, state string, extra []string) []scanFile {
	required := map[string]bool{}
	for _, rel := range requiredArtifacts(state) {
		required[rel] = true
	}
	for _, a := range extra {
		c, _ := cleanRel(a)
		required[c] = true
	}
	for _, rel := range slices.Sorted(maps.Keys(required)) {
		o.check()
		i, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
		switch {
		case err != nil:
			o.fail("run %s: required artifact %s is missing", id, rel)
		case i.Mode()&fs.ModeSymlink != 0:
			o.fail("run %s: artifact %s is a link", id, rel)
		case !i.Mode().IsRegular():
			o.fail("run %s: required artifact %s is not a file", id, rel)
		}
	}
	snapshot := filepath.Join(dir, stateio.SnapshotDir)
	var out []scanFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		switch {
		case err != nil:
			o.fail("run %s: %s can't be read", id, rel)
			return nil
		case p == snapshot && d.IsDir():
			return filepath.SkipDir
		case d.Type()&fs.ModeSymlink != 0:
			o.fail("run %s: artifact %s is a link", id, rel)
			return nil
		case !d.Type().IsRegular():
			return nil
		}
		data, err := os.ReadFile(p) // #nosec G304 -- a file of a run folder
		if err != nil {
			o.fail("run %s: artifact %s can't be read", id, rel)
			return nil
		}
		out = append(out, scanFile{run: id, rel: rel, data: data})
		return nil
	})
	if err != nil {
		o.fail("run %s: the run folder can't be read: %v", id, err)
	}
	return out
}

// terms are a target's identity terms, lowercased: its repository, as
// owner/name and as name, its profile IDs and the spec's identity_terms.
func terms(t Target, projects map[string]bool) []string {
	var out []string
	add := func(s string) {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	add(t.Repo)
	add(t.Name())
	for _, p := range slices.Sorted(maps.Keys(projects)) {
		add(p)
	}
	for _, it := range t.IdentityTerms {
		add(it)
	}
	return out
}

// isolation looks, for each pair of targets, for one target's terms in the
// other's runs. A term that one of the scanned target's own terms holds,
// such as a shared prefix, is not a sign of a leak and is left out.
func (v *Verifier) isolation(o *Outcome, texts [][]scanFile, projects []map[string]bool) {
	sets := make([][]string, len(v.Spec.Targets))
	for i, t := range v.Spec.Targets {
		sets[i] = terms(t, projects[i])
	}
	for src := range v.Spec.Targets {
		o.check()
		if len(texts[src]) == 0 {
			o.fail("%s has no readable run to scan", v.Spec.Targets[src].Repo)
			continue
		}
		for dst := range v.Spec.Targets {
			if dst == src {
				continue
			}
			var look []string
			for _, t := range sets[dst] {
				own := slices.ContainsFunc(sets[src], func(ot string) bool { return strings.Contains(ot, t) })
				if !own {
					look = append(look, t)
				}
			}
			if len(look) == 0 {
				o.fail("%s has no term that tells it from %s: add identity_terms", v.Spec.Targets[dst].Repo, v.Spec.Targets[src].Repo)
				continue
			}
			for _, f := range texts[src] {
				for n, line := range bytes.Split(f.data, []byte("\n")) {
					low := strings.ToLower(string(line))
					for _, t := range look {
						if strings.Contains(low, t) {
							o.fail("leak: %s's %q is in %s's run %s, %s:%d", v.Spec.Targets[dst].Repo, t, v.Spec.Targets[src].Repo, f.run, f.rel, n+1)
						}
					}
				}
			}
		}
	}
}

// Publish writes the report beside the binary, in dist/<tag>/, where the
// release tool reads it, and returns its path. It writes only a report that
// passed: for one that failed it removes any earlier report, so the release
// tool can't publish bytes whose last verify failed.
func Publish(r *Report, binaryPath string) (string, error) {
	file := filepath.Join(filepath.Dir(binaryPath), ReportName)
	if !r.OK {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return file, err
		}
		return file, nil
	}
	if err := stateio.WriteJSONDurable(file, r); err != nil {
		return file, fmt.Errorf("write the acceptance report: %w", err)
	}
	return file, nil
}

// baseline is the sha256 of each file of the baseline commit's workflows,
// skills and schemas that the binary embeds, by its path: go:embed leaves
// out a file or folder whose name starts with . or _.
func (v *Verifier) baseline() (map[string]string, error) {
	commit := v.Binary.Commit
	if _, err := git(v.Checkout, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return nil, fmt.Errorf("the checkout %s does not hold the release commit %s: run verify in a checkout of the release repository, after git fetch --tags", v.Checkout, short(commit))
	}
	out, err := git(v.Checkout, append([]string{"ls-tree", "-r", "-z", "--format=%(objectname) %(path)", commit, "--"}, contentRoots...)...)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, entry := range strings.Split(string(out), "\x00") {
		object, name, ok := strings.Cut(entry, " ")
		if !ok || !embedded(name) {
			continue
		}
		blob, err := git(v.Checkout, "cat-file", "blob", object)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(blob)
		files[name] = hex.EncodeToString(sum[:])
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("the release commit %s has no workflows, skills or schemas", short(commit))
	}
	return files, nil
}

// embedded reports whether go:embed takes the file name from a folder it
// embeds: no element under the root starts with . or _.
func embedded(name string) bool {
	parts := strings.Split(name, "/")
	for _, p := range parts[1:] {
		if strings.HasPrefix(p, ".") || strings.HasPrefix(p, "_") {
			return false
		}
	}
	return true
}

func git(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- fixed git subcommands
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// diffHashes lists how got differs from want, by path.
func diffHashes(want, got map[string]string) []string {
	var out []string
	for k, h := range want {
		switch g, ok := got[k]; {
		case !ok:
			out = append(out, "missing "+k)
		case g != h:
			out = append(out, "changed "+k)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			out = append(out, "extra "+k)
		}
	}
	sort.Strings(out)
	return out
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
