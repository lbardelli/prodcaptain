package app

import (
	"os/exec"
	"strings"
	"testing"
)

// prodcaptain secret-scan has secret-scan.sh's exit codes and output: nothing
// when clean, else each path:line on stdout, and never the value, in text or
// in JSON.
func TestSecretScan(t *testing.T) {
	t.Parallel()
	planted := "hunter2" + "hunter2"
	root := gitRepo(t, map[string]string{"a.txt": "ok\n"})
	vars := map[string]string{"HOME": t.TempDir()}
	scan := func(dir string, args ...string) (int, string, string) {
		return invoke(t, "darwin", "arm64", vars, dir, append([]string{"secret-scan"}, args...)...)
	}

	// gitRepo stages its files, which the scan refuses.
	if code, stdout, stderr := scan(root); code != 3 || stdout != "" || !strings.Contains(stderr, KindSecretScanStaged) {
		t.Errorf("staged: exit %d, %q, %q; want exit 3 and %s", code, stdout, stderr, KindSecretScanStaged)
	}
	cmd := exec.Command("git", "rm", "-q", "--cached", "a.txt")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git rm: %v\n%s", err, out)
	}
	if code, stdout, stderr := scan(root); code != 0 || stdout != "" || stderr != "" {
		t.Errorf("clean: exit %d, %q, %q; want exit 0 and no output", code, stdout, stderr)
	}

	writeFiles(t, root, map[string]string{"conf/db.yaml": "a: 1\npassword: " + planted + "\n"})
	code, stdout, stderr := scan(root)
	if code != 1 || stdout != "conf/db.yaml:2\n" || !strings.Contains(stderr, KindSecretFound) || strings.Contains(stderr, planted) {
		t.Errorf("planted: exit %d, %q, %q; want exit 1 and only conf/db.yaml:2", code, stdout, stderr)
	}
	code, stdout, stderr = scan(root, "--json")
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindSecretFound || string(d.Error.Detail) != `{"hits":[{"path":"conf/db.yaml","line":2}]}` || strings.Contains(stdout+stderr, planted) {
		t.Errorf("planted, --json: exit %d, %q, %q; want exit 1 and the hit, without its value", code, stdout, stderr)
	}

	if code, _, stderr := scan(t.TempDir()); code != 2 || !strings.Contains(stderr, KindSecretScanError) {
		t.Errorf("outside a checkout: exit %d, %q; want exit 2 and %s", code, stderr, KindSecretScanError)
	}
	if code, _, stderr := scan(root, "extra"); code != 2 || !strings.Contains(stderr, KindInvalidInput) {
		t.Errorf("an argument: exit %d, %q; want exit 2 and %s", code, stderr, KindInvalidInput)
	}
}

// A git failure is reported without git's message, which quotes the value of
// a broken setting, in text and in JSON. The commands the report names show
// that message, and the scan runs once the setting is fixed.
func TestSecretScanHidesGitMessages(t *testing.T) {
	t.Parallel()
	planted := "hunter2" + "hunter2"
	vars := map[string]string{"HOME": t.TempDir()}
	for _, c := range []struct{ setting, command string }{
		{"core.filemode", "rev-parse"}, // refused by every git command
		{"grep.threads", "grep"},       // refused by git grep only
	} {
		root := gitRepo(t, nil)
		git := func(args ...string) (string, error) {
			cmd := exec.Command("git", args...)
			cmd.Dir = root
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		if out, err := git("config", c.setting, planted); err != nil {
			t.Fatalf("git config: %v\n%s", err, out)
		}
		for _, args := range [][]string{{"secret-scan"}, {"secret-scan", "--json"}} {
			code, stdout, stderr := invoke(t, "darwin", "arm64", vars, root, args...)
			if all := stdout + stderr; code != 2 || strings.Contains(all, planted) || !strings.Contains(all, "git "+c.command+": exit status 128") ||
				!strings.Contains(all, KindSecretScanError) || !strings.Contains(all, "`git status` and `git grep -q x`") {
				t.Errorf("%s, %v: exit %d, %q, %q; want exit 2, git %s's failure and no value", c.setting, args, code, stdout, stderr, c.command)
			}
		}
		status, _ := git("status")
		if grep, _ := git("grep", "-q", "x"); !strings.Contains(status+grep, c.setting) {
			t.Errorf("%s: the commands named print %q and %q; want the setting named", c.setting, status, grep)
		}
		if out, err := git("config", "-f", ".git/config", "--unset", c.setting); err != nil {
			t.Fatalf("git config --unset: %v\n%s", err, out)
		}
		if code, stdout, stderr := invoke(t, "darwin", "arm64", vars, root, "secret-scan"); code != 0 {
			t.Errorf("%s fixed: exit %d, %q, %q; want exit 0", c.setting, code, stdout, stderr)
		}
	}
}
