package stateio

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// snapshotRun makes a run folder with a snapshot holding the files given.
func snapshotRun(t *testing.T, files map[string]string) string {
	t.Helper()
	runDir := t.TempDir()
	for name, text := range files {
		writeFile(t, filepath.Join(runDir, SnapshotDir, name), text)
	}
	return runDir
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The hash covers every file of the snapshot, so a change to a sub-workflow or
// a skill shows although the root workflow is the same (E9).
func TestWorkflowHashCoversTheWholeSnapshot(t *testing.T) {
	files := map[string]string{
		"workflows/root-v1.0.yaml": "root", "workflows/sub/child-v1.0.yaml": "child", "skills/review/SKILL.md": "skill",
	}
	hash := func(t *testing.T, runDir string) string {
		t.Helper()
		got, err := WorkflowHash(runDir, filepath.Join(runDir, SnapshotDir, "workflows/root-v1.0.yaml"))
		if err != nil || got == "" {
			t.Fatalf("WorkflowHash = %q, %v", got, err)
		}
		return got
	}
	want := hash(t, snapshotRun(t, files))
	if got := hash(t, snapshotRun(t, files)); got != want {
		t.Fatalf("the same snapshot in another run hashes to %s, want %s", got, want)
	}
	for name, change := range map[string]func(t *testing.T, snapshot string){
		"sub-workflow changed": func(t *testing.T, snapshot string) {
			writeFile(t, filepath.Join(snapshot, "workflows/sub/child-v1.0.yaml"), "other")
		},
		"file added": func(t *testing.T, snapshot string) { writeFile(t, filepath.Join(snapshot, "schemas/new.json"), "") },
		"file renamed": func(t *testing.T, snapshot string) {
			if err := os.Rename(filepath.Join(snapshot, "skills/review"), filepath.Join(snapshot, "skills/other")); err != nil {
				t.Fatal(err)
			}
		},
		"file removed": func(t *testing.T, snapshot string) {
			if err := os.Remove(filepath.Join(snapshot, "skills/review/SKILL.md")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		runDir := snapshotRun(t, files)
		change(t, filepath.Join(runDir, SnapshotDir))
		if got := hash(t, runDir); got == want {
			t.Errorf("%s: the hash did not change", name)
		}
	}
}

func TestSnapshotRefusesWhatItsHashCannotCover(t *testing.T) {
	runDir := snapshotRun(t, map[string]string{"workflows/root-v1.0.yaml": "root"})
	outside := filepath.Join(t.TempDir(), "outside-v1.0.yaml")
	writeFile(t, outside, "outside")
	root, link := filepath.Join(runDir, SnapshotDir, "workflows/root-v1.0.yaml"), filepath.Join(runDir, SnapshotDir, "link-v1.0.yaml")
	if err := CheckInSnapshot(runDir, root); err != nil {
		t.Fatalf("a workflow of the snapshot is refused: %v", err)
	}
	if err := CheckInSnapshot(t.TempDir(), outside); err != nil {
		t.Fatalf("a run without a snapshot refuses a workflow: %v", err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{outside, link, filepath.Join(runDir, SnapshotDir, "..", "state.json")} {
		if err := CheckInSnapshot(runDir, path); err == nil {
			t.Errorf("%s is accepted, want only files of the snapshot", path)
		}
	}
	if _, err := WorkflowHash(runDir, root); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("hash of a snapshot with a link: %v, want it refused", err)
	}
}
