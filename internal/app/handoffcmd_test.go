package app

import (
	"strings"
	"testing"

	"prodcaptain/internal/factory/handoff"
)

// #175: `prodcaptain handoff validate` checks a handoff as the run's
// handoff.validate does, and changes nothing: a valid one passes, a missing
// or invalid one fails with the kind handoff_invalid and each fault, and its
// next action, fixing the file, clears the refusal.
func TestHandoffValidateCommand(t *testing.T) {
	dir := t.TempDir()
	invalid := strings.Replace(handoff.ExampleDone, `[{"text": "The CLI is the only entry point.", "source": "docs/architecture.md#Components"}]`, `["the CLI is the entry point"]`, 1)
	if invalid == handoff.ExampleDone {
		t.Fatal("the done example changed: update the invalid handoff")
	}
	writeFiles(t, dir, map[string]string{"h/done.json": handoff.ExampleDone, "h/blocked.json": handoff.ExampleBlocked, "h/bad.json": invalid})

	for _, tc := range []struct{ file, status string }{{"h/done.json", "done"}, {"h/blocked.json", "blocked"}} {
		code, stdout, stderr := invoke(t, "darwin", "arm64", nil, dir, "handoff", "validate", tc.file, "--json")
		d := decode(t, stdout)
		if code != 0 || d.Error != nil || !strings.Contains(string(d.Result), `"status":"`+tc.status+`"`) || !strings.Contains(string(d.Result), `"valid":true`) {
			t.Errorf("handoff validate %s = %d %s %s; want it valid", tc.file, code, stdout, stderr)
		}
	}
	if code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, "handoff", "validate", "h/done.json"); code != 0 || !strings.Contains(stdout, "the handoff at h/done.json is valid (status done)") {
		t.Errorf("handoff validate as text = %d %q", code, stdout)
	}

	for _, tc := range []struct{ file, message string }{
		{"h/bad.json", "$.assumptions[0]"},
		{"h/missing.json", "there is no handoff at h/missing.json"},
	} {
		code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, "handoff", "validate", tc.file, "--json")
		d := decode(t, stdout)
		if code == 0 || d.Error == nil || d.Error.Kind != KindHandoffInvalid || !strings.Contains(d.Error.Message, tc.message) {
			t.Errorf("handoff validate %s = %d %s; want %s with %q", tc.file, code, stdout, KindHandoffInvalid, tc.message)
		}
	}
	// The next action: fix the file, then the check passes.
	writeFiles(t, dir, map[string]string{"h/bad.json": handoff.ExampleDone})
	if code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, "handoff", "validate", "h/bad.json", "--json"); code != 0 {
		t.Errorf("handoff validate after the fix = %d %s", code, stdout)
	}

	for _, argv := range [][]string{
		{"handoff"}, {"handoff", "validate"}, {"handoff", "check", "h/done.json"},
		{"handoff", "validate", "h/done.json", "h/blocked.json"}, {"handoff", "validate", "h/done.json", "--run"},
		{"handoff", "validate", "h/done.json", "--run=a", "--run", "b"}, {"handoff", "validate", "h/done.json", "--fix"},
	} {
		code, stdout, _ := invoke(t, "darwin", "arm64", nil, dir, append(argv, "--json")...)
		if d := decode(t, stdout); code == 0 || d.Error == nil || d.Error.Kind != KindInvalidInput {
			t.Errorf("%q = %d %s; want it refused as invalid input", argv, code, stdout)
		}
	}
}
