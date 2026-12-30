// Package content_test checks the whole module: the content it embeds, its
// dependencies, its build and its formatting. Its tests are outside the root
// package, so the root holds no test files.
package content_test

import (
	"bytes"
	"encoding/json"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The dependency allowlist (architecture, Repository and package layout; P11,
// P22). Tool modules may appear only in go.mod, never in the binary or the
// tests.
var (
	binaryModules = []string{
		"gopkg.in/yaml.v3",
		"github.com/pelletier/go-toml/v2",
		"github.com/google/uuid",
		"github.com/mattn/go-isatty",
		"golang.org/x/sys",
		"github.com/rogpeppe/go-internal",
	}
	testModules = append(slices.Clone(binaryModules), "github.com/google/go-cmp")
	toolModules = []string{
		"golang.org/x/vuln",
		"golang.org/x/mod",
		"golang.org/x/sync",
		"golang.org/x/telemetry",
		"golang.org/x/tools",
	}
)

// moduleRoot is the module's root, from this package's folder.
var moduleRoot = filepath.Join("..", "..")

// goCmd runs the go command in the module root and returns its output.
func goCmd(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = moduleRoot
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

// outside returns the modules that are not allowed, without duplicates.
func outside(modules, allowed []string) []string {
	var bad []string
	for _, m := range modules {
		if m != "" && m != "prodcaptain" && !slices.Contains(allowed, m) && !slices.Contains(bad, m) {
			bad = append(bad, m)
		}
	}
	return bad
}

func TestDependencyAllowlist(t *testing.T) {
	t.Parallel()
	const listModules = "{{with .Module}}{{.Path}}{{end}}"

	binary := strings.Split(goCmd(t, nil, "list", "-deps", "-f", listModules, "./cmd/prodcaptain"), "\n")
	if bad := outside(binary, binaryModules); len(bad) > 0 {
		t.Errorf("the binary depends on %v; allowed: %v", bad, binaryModules)
	}

	tests := strings.Split(goCmd(t, nil, "list", "-deps", "-test", "-f", listModules, "./..."), "\n")
	if bad := outside(tests, testModules); len(bad) > 0 {
		t.Errorf("the tests depend on %v; allowed: %v", bad, testModules)
	}

	var mod struct{ Require []struct{ Path string } }
	if err := json.Unmarshal([]byte(goCmd(t, nil, "mod", "edit", "-json")), &mod); err != nil {
		t.Fatal(err)
	}
	var required []string
	for _, r := range mod.Require {
		required = append(required, r.Path)
	}
	if bad := outside(required, append(slices.Clone(testModules), toolModules...)); len(bad) > 0 {
		t.Errorf("go.mod requires %v; allowed: %v and the tool modules %v", bad, testModules, toolModules)
	}
}

// The binary builds without cgo (P22).
func TestBuildNoCgo(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "prodcaptain")
	goCmd(t, []string{"CGO_ENABLED=0"}, "build", "-trimpath", "-o", bin, "./cmd/prodcaptain")
	if info := goCmd(t, nil, "version", "-m", bin); !strings.Contains(info, "\tbuild\tCGO_ENABLED=0\n") {
		t.Errorf("the binary's build settings lack CGO_ENABLED=0:\n%s", info)
	}
}

// No Go file in the repository is changed by gofmt. Hidden folders (git and
// run scratch) and node_modules are not the module's source.
func TestGofmt(t *testing.T) {
	t.Parallel()
	var unformatted []string
	err := filepath.WalkDir(moduleRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != moduleRoot && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if out, err := format.Source(src); err != nil || !bytes.Equal(out, src) {
			unformatted = append(unformatted, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(unformatted) > 0 {
		t.Errorf("gofmt would change %v; run gofmt -w on them", unformatted)
	}
}
