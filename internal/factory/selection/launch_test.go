package selection

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// recorder is an executable that appends its DISABLE_UPDATES and its
// arguments to a file, and prints out.
func recorder(t *testing.T, out string) (path, log string) {
	t.Helper()
	dir := t.TempDir()
	path, log = filepath.Join(dir, "cli"), filepath.Join(dir, "log")
	script := "#!/bin/sh\necho \"DISABLE_UPDATES=$DISABLE_UPDATES $*\" >> '" + log + "'\nprintf '%s\\n' '" + out + "'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, log
}

// The billing check runs the CLI the run recorded, with that provider's
// update-disabling setting (ADR-015).
func TestRunStatusWithRunsTheRecordedCLIWithUpdatesOff(t *testing.T) {
	t.Parallel()
	claude, claudeLog := recorder(t, claudeSubscription)
	codex, codexLog := recorder(t, "Logged in using ChatGPT")
	status := RunStatusWith(map[string]string{"claude": claude, "codex": codex})
	for _, p := range []string{Claude, Codex} {
		if _, err := CheckBilling(context.Background(), p, []string{"PATH=/usr/bin:/bin"}, false, status); err != nil {
			t.Fatalf("billing check for %s: %v", p, err)
		}
	}
	for log, want := range map[string]string{
		claudeLog: "DISABLE_UPDATES=1 auth status\n",
		codexLog:  "DISABLE_UPDATES= -c check_for_update_on_startup=false login status\n",
	} {
		if got, _ := os.ReadFile(log); string(got) != want {
			t.Errorf("the status command ran as %q, want %q", got, want)
		}
	}
}

// In a run, a CLI its pins don't record is refused, even when one has been
// installed since; the refusal says how to get one recorded: a resume does.
func TestRunStatusWithRefusesAnUnrecordedCLI(t *testing.T) {
	t.Parallel()
	_, err := CheckBilling(context.Background(), Codex, []string{"PATH=/usr/bin:/bin"}, false, RunStatusWith(map[string]string{}))
	if err == nil || !strings.Contains(err.Error(), "prodcaptain install-cli codex, then resume the run") {
		t.Errorf("billing check = %v, want refused, naming install-cli and a resume", err)
	}
}
