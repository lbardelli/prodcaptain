package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// testdataDir is the engine's shared testdata folder, as an absolute path:
// the tests don't run in this package's folder (see TestMain).
var testdataDir string

// TestMain gives the tests a ProdCaptain home that can't exist. On a Mac where
// `prodcaptain install-cli` has run, they would otherwise launch its real,
// signed-in agent CLIs instead of the `claude` and `codex` they stub on PATH.
//
// It also runs them in a new empty folder outside any repository. A run with
// no project root takes the repository its working folder is in, and records
// a Git checkpoint of it around each step: from this package's folder, that
// was the developer's checkout, so each step started several git processes,
// more for each changed file, and what a test saw depended on the checkout.
// A test that needs a repository makes its own and passes it as ProjectRoot.
func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	if err := os.Setenv("PRODCAPTAIN_HOME", "/dev/null/prodcaptain"); err != nil {
		panic(err)
	}
	var err error
	if testdataDir, err = filepath.Abs(filepath.Join("..", "testdata")); err != nil {
		panic(err)
	}
	dir, err := os.MkdirTemp("", "prodcaptain-runner-test-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chdir(dir); err != nil {
		panic(err)
	}
	return m.Run()
}
