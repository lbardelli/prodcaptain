package exec

import (
	"os"
	"path/filepath"
	"testing"

	"prodcaptain/internal/engine/model"
)

func chdirTo(t *testing.T, dir string) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
}

func TestResolveScriptPath_DiskWorkflowUsesContainingDirectory(t *testing.T) {
	workflowDir := t.TempDir()
	workflowPath := filepath.Join(workflowDir, "deploy-v1.0.yaml")
	scriptPath := filepath.Join(workflowDir, "helper.sh")
	if err := os.WriteFile(workflowPath, []byte("name: deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho disk\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := model.NewRootContext(&model.RootContextOptions{WorkflowFile: workflowPath})

	got, err := resolveScriptPath("helper.sh", ctx)
	if err != nil {
		t.Fatalf("resolveScriptPath: %v", err)
	}
	want, err := filepath.EvalSymlinks(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("script path = %q, want %q", got, want)
	}
}
