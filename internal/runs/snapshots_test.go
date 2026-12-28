package runs_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/app"
	"prodcaptain/internal/engine/workflowcatalog"
	"prodcaptain/internal/runs"
)

// snapshotsDir holds the workflow tree of every shipped release, from v1.0.0
// (ADR-003): a run started by that release resumes from its own snapshot.
const snapshotsDir = "../../testdata/snapshots"

// TestSupportedSnapshotsPrevalidate (P14): every supported snapshot's
// workflows prevalidate (runs.Prevalidate, the check every resume makes)
// against the current registry, so a run any supported release started still
// resumes with this binary. A built-in renamed or removed while a supported
// snapshot uses it fails here.
func TestSupportedSnapshotsPrevalidate(t *testing.T) {
	app.RegisterBuiltins()
	versions, err := os.ReadDir(snapshotsDir)
	if err != nil {
		t.Fatal(err)
	}
	supported := 0
	for _, v := range versions {
		if !v.IsDir() {
			continue
		}
		supported++
		dir := filepath.Join(snapshotsDir, v.Name(), "workflows")
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("snapshot %s: %v", v.Name(), err)
		}
		checked := 0
		for _, f := range files {
			if f.IsDir() || !workflowcatalog.HasYAMLExtension(f.Name()) {
				continue
			}
			checked++
			for _, err := range runs.Prevalidate(filepath.Join(dir, f.Name())) {
				t.Errorf("snapshot %s no longer prevalidates: %v", v.Name(), err)
			}
		}
		if checked == 0 {
			t.Errorf("snapshot %s has no workflow", v.Name())
		}
	}
	if supported == 0 {
		t.Fatal("no supported snapshot: the support window starts with v1.0.0")
	}
}

// TestSnapshotPrevalidationFindsProblems: the check above fails for a
// snapshot whose workflow names a built-in the registry no longer has, and
// for one whose sub-workflow is missing.
func TestSnapshotPrevalidationFindsProblems(t *testing.T) {
	app.RegisterBuiltins()
	for name, tc := range map[string]struct{ flow, want string }{
		"retired built-in": {
			flow: "name: old\nsteps:\n  - id: gone\n    builtin: deliver.retired@9\n",
			want: "unknown builtin deliver.retired@9",
		},
		"missing sub-workflow": {
			flow: "name: old\nsteps:\n  - id: sub\n    workflow: absent-v1.0.yaml\n",
			want: "absent-v1.0.yaml",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old-v1.0.yaml")
			if err := os.WriteFile(path, []byte(tc.flow), 0o600); err != nil {
				t.Fatal(err)
			}
			errs := runs.Prevalidate(path)
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), tc.want) {
				t.Fatalf("prevalidate: got %v, want one problem naming %q", errs, tc.want)
			}
		})
	}
}
