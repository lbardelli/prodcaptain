package prodcaptain_test

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"prodcaptain"
)

// shellName is a file name ending in .sh, as skill text names a script.
var shellName = regexp.MustCompile(`[A-Za-z0-9_./-]*\.sh\b`)

// projectScripts are scripts of the project a skill works in, which it runs
// only if the project has them: not shipped content.
var projectScripts = []string{"hack/spec_metadata.sh"}

// TestNoShellScripts: the shipped content holds no shell script, and no skill
// names one to run (P22, D11). The skills run `prodcaptain` subcommands in place
// of their bundled scripts (ADR-013).
func TestNoShellScripts(t *testing.T) {
	t.Parallel()
	for _, root := range []string{"skills", "workflows", "schemas"} {
		err := fs.WalkDir(prodcaptain.Content, root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(p, ".sh") {
				t.Errorf("%s is a shell script", p)
			}
			if d.IsDir() || root != "skills" {
				return nil
			}
			data, err := fs.ReadFile(prodcaptain.Content, p)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(data), "\n") {
				for _, name := range shellName.FindAllString(line, -1) {
					if !isProjectScript(name) {
						t.Errorf("%s:%d names the shell script %s", p, i+1, strconv.Quote(name))
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func isProjectScript(name string) bool {
	for _, s := range projectScripts {
		if name == s {
			return true
		}
	}
	return false
}
