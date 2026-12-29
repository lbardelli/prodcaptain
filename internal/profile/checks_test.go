package profile

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
)

// #198: a check the operator gives is added after the profile's own, and an
// invalid check, a check whose ID the profile holds with other values, or two
// with one ID are refused with their fix, leaving the file byte for byte.
func TestAddChecks(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeProfile(t, home, "p", `{"version": 1, "id": "p", "worktree": "/tmp/p", "lifecycle": "active", "context": {"docs": []}, "github": {"repo": "o/p", "base_branch": "main"},
  "checks": [{"id": "lint", "command": "make lint", "required": false, "timeout_s": 60}]}`)
	p, err := Load(home, "p")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := p.HasRequiredCheck(); ok || err != nil {
		t.Fatalf("HasRequiredCheck = %t, %v; want false: lint is optional", ok, err)
	}
	test := Check{ID: "test", Command: `python3 -m unittest discover -s "tests" && echo <ok>`, Required: true, TimeoutS: 120}
	added, err := AddChecks(home, p, []Check{test})
	if err != nil || len(added) != 1 || added[0].ID != "test" {
		t.Fatalf("AddChecks = %+v, %v; want test added", added, err)
	}
	again, err := Load(home, "p")
	if err != nil {
		t.Fatalf("the profile no longer loads: %v", err)
	}
	list, _ := again.Checks()
	if len(list) != 2 || list[0].ID != "lint" || !reflect.DeepEqual(list[1], Check{ID: "test", Command: test.Command, Required: true, TimeoutS: 120}) {
		t.Errorf("checks = %+v; want lint, then test as given", list)
	}
	if !strings.Contains(string(again.Doc), "&& echo <ok>") {
		t.Errorf("the command is escaped in the file:\n%s", again.Doc)
	}
	if ok, _ := again.HasRequiredCheck(); !ok {
		t.Error("HasRequiredCheck = false after adding a required check")
	}

	// The same check again changes nothing.
	if added, err := AddChecks(home, again, []Check{test}); err != nil || len(added) != 0 {
		t.Errorf("adding test again = %+v, %v; want nothing added, no error", added, err)
	}

	before, err := os.ReadFile(again.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		add  []Check
		want string
	}{
		{"empty command", []Check{{ID: "unit", Command: "  ", Required: true, TimeoutS: 60}}, "give the exact command"},
		{"no ID", []Check{{Command: "make", TimeoutS: 60}}, "give it a short ID"},
		{"ID not a word", []Check{{ID: "-rf", Command: "make", TimeoutS: 60}}, "use only letters"},
		{"reserved ID", []Check{{ID: "secret-scan", Command: "make", TimeoutS: 60}}, "choose another ID"},
		// In any case: on most Macs its record would replace the scan's (R1-1).
		{"reserved ID in another case", []Check{{ID: "Secret-Scan", Command: "make", TimeoutS: 60}}, "choose another ID"},
		{"bad timeout", []Check{{ID: "unit", Command: "make", TimeoutS: 0}}, "at least 1"},
		{"taken ID", []Check{{ID: "test", Command: "make test", Required: true, TimeoutS: 120}}, "already has a check test with other values"},
		{"duplicate ID", []Check{{ID: "unit", Command: "a", TimeoutS: 1}, {ID: "unit", Command: "b", TimeoutS: 1}}, "give each check its own ID"},
		// IDs in any letter case: on most Macs their records would collide (R2-1).
		{"taken ID in another case", []Check{{ID: "Test", Command: "make test", Required: true, TimeoutS: 120}}, "already has a check test with other values"},
		{"duplicate ID in another case", []Check{{ID: "unit", Command: "a", TimeoutS: 1}, {ID: "Unit", Command: "a", TimeoutS: 1}}, "give each check its own ID"},
		// One good check with a bad one adds neither.
		{"good then bad", []Check{{ID: "vet", Command: "go vet", TimeoutS: 60}, {ID: "x", Command: "", TimeoutS: 60}}, "has no command"},
		// The one format whose skipped tests are read (#289).
		{"unknown skips format", []Check{{ID: "unit", Command: "make", TimeoutS: 60, Skips: "junit"}}, "give --skips=go-test-json"},
	} {
		added, err := AddChecks(home, again, c.add)
		if err == nil || !strings.Contains(err.Error(), c.want) || !IsCheckError(err) || len(added) != 0 {
			t.Errorf("%s: AddChecks = %+v, %v; want refused with %q", c.name, added, err, c.want)
		}
		after, _ := os.ReadFile(again.Path)
		if !bytes.Equal(after, before) {
			t.Errorf("%s: the refused check changed the profile file", c.name)
		}
	}

	// The refusal's fix: the one format, which the profile keeps and reads.
	gotest := Check{ID: "gotest", Command: "go test -json ./...", Required: true, TimeoutS: 60, Skips: "go-test-json"}
	if added, err := AddChecks(home, again, []Check{gotest}); err != nil || len(added) != 1 {
		t.Fatalf("AddChecks with --skips=go-test-json = %+v, %v; want it added", added, err)
	}
	reread, err := Load(home, "p")
	if err != nil {
		t.Fatalf("the profile no longer loads: %v", err)
	}
	if list, _ := reread.Checks(); len(list) != 3 || list[2].Skips != "go-test-json" {
		t.Errorf("checks = %+v; want gotest with skips go-test-json", list)
	}
}
