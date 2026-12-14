package agentcli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoCredentialAccess guards P5: ProdCaptain never reads a CLI's login
// tokens. No Go file in the module may name a CLI credential file or call the
// macOS credential store. The terms are split so this file does not match.
func TestNoCredentialAccess(t *testing.T) {
	terms := []string{
		"auth" + ".json",              // Codex login
		".credentials" + ".json",      // Claude login
		"key" + "chain",               // the macOS credential store and its Go bindings
		"Sec" + "Item",                // Security framework item calls
		"find-generic" + "-password",  // the security CLI's reads
		"find-internet" + "-password", // the security CLI's reads
	}
	root := moduleRoot(t)
	scanned := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "vendor", ".factory":
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		text := strings.ToLower(string(data))
		for _, term := range terms {
			if strings.Contains(text, strings.ToLower(term)) {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s names %q; ProdCaptain must not touch CLI credentials (P5)", rel, term)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned == 0 {
		t.Fatalf("scanned no Go files under %s", root)
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the package directory")
		}
		dir = parent
	}
}
