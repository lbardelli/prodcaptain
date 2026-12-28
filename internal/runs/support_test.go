package runs

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"prodcaptain/internal/engine/model"
)

// folderFiles is every file of the run folder dir, by its path in it, with
// its contents.
func folderFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 -- the test's own run folder
		files[strings.TrimPrefix(path, dir)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// J5.3: a run whose snapshot names a built-in this binary doesn't register,
// here in a sub-workflow, as a release that dropped the snapshot leaves it, is
// refused by resume, resume --from and resume --attach before any step runs.
// The refusal names the version that started the run and abandon, leaves the
// run folder as it was, and abandon then closes the run.
func TestResumeRefusesAnUnsupportedSnapshot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	spec := f.spec("", nil)
	spec.Version = "v1.0.0"
	spec.Content = fstest.MapFS{
		"workflows/flow-v1.0.yaml": {Data: []byte(`name: flow
params:
  - name: gate
  - name: out
steps:
  - id: first
    command: "echo first >> {{out}}"
  - id: gate
    builtin: test_runs.gate
    with:
      path: "{{gate}}"
  - id: old
    workflow: old-v1.0.yaml
`)},
		"workflows/old-v1.0.yaml": {Data: []byte("name: old\nsteps:\n  - id: gone\n    builtin: test_runs.retired@9\n")},
		"skills/sample/SKILL.md":  {Data: []byte("a skill\n")},
		"schemas/sample.json":     {Data: []byte("{}\n")},
	}
	dir, run, err := Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	stopOnCleanup(t, dir)
	info, err := Launch(dir, LaunchOptions{Wait: true})
	wantStatus(t, info, err, string(model.ParkBlocked))
	wantOut(t, f, "first\n")
	if err := os.WriteFile(f.gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := folderFiles(t, dir)

	for name, resume := range map[string]func() (Info, error){
		"resume":          func() (Info, error) { return Resume(dir, LaunchOptions{Wait: true}) },
		"resume --from":   func() (Info, error) { return ResumeWith(dir, Changes{From: "gate"}, LaunchOptions{Wait: true}) },
		"resume --attach": func() (Info, error) { return Attach(dir, nil) },
	} {
		_, err := resume()
		if !errors.Is(err, ErrSnapshotUnsupported) {
			t.Fatalf("%s = %v, want ErrSnapshotUnsupported", name, err)
		}
		for _, want := range []string{
			"this run needs prodcaptain ≤ v1.0.0; finish it with that version or abandon it",
			"prodcaptain abandon " + run.ID,
			"unknown builtin test_runs.retired@9",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s = %q, want it to say %q", name, err, want)
			}
		}
		after := folderFiles(t, dir)
		for path := range maps.Keys(after) {
			if old, ok := before[path]; !ok || old != after[path] {
				t.Errorf("%s wrote %s in the run folder: %q", name, path, after[path])
			}
		}
		for path := range maps.Keys(before) {
			if _, ok := after[path]; !ok {
				t.Errorf("%s removed %s from the run folder", name, path)
			}
		}
		wantOut(t, f, "first\n")
	}
	info, err = Status(dir)
	wantStatus(t, info, err, string(model.ParkBlocked))

	r, err := Abandon(dir)
	wantStatus(t, r.Info, err, Abandoned)
}
