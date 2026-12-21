package runner

import (
	"os"
	"testing"
)

// TestMain gives the tests a ProdCaptain home that can't exist. On a Mac where
// `prodcaptain install-cli` has run, they would otherwise launch its real,
// signed-in agent CLIs instead of the `claude` and `codex` they stub on PATH.
func TestMain(m *testing.M) {
	if err := os.Setenv("PRODCAPTAIN_HOME", "/dev/null/prodcaptain"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}
