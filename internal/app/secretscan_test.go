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

// secret-scan allow accepts a hit for the scans after its commit, says what to
// commit, and prints no value. An agent step can't run it, and what is no hit
// is refused; neither writes the list.
func TestSecretScanAllow(t *testing.T) {
	t.Parallel()
	planted := "hunter2" + "hunter2"
	root := gitRepo(t, map[string]string{"dev.yaml": "password: " + planted + "\n"})
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("commit", "-q", "-m", "first")
	vars := map[string]string{"HOME": t.TempDir()}
	scan := func(vars map[string]string, args ...string) (int, string, string) {
		code, stdout, stderr := invoke(t, "darwin", "arm64", vars, root, append([]string{"secret-scan"}, args...)...)
		if strings.Contains(stdout+stderr, planted) {
			t.Errorf("%v prints the value: %q, %q", args, stdout, stderr)
		}
		return code, stdout, stderr
	}

	if code, _, stderr := scan(vars); code != 1 || !strings.Contains(stderr, "secret-scan allow <path>:<line>") {
		t.Errorf("the hit: exit %d, %q; want exit 1, saying how to accept it", code, stderr)
	}
	agent := map[string]string{"HOME": vars["HOME"], "PRODCAPTAIN_EXECUTABLE": "/bin/prodcaptain"}
	if code, _, stderr := scan(agent, "allow", "dev.yaml:1"); code != 2 || !strings.Contains(stderr, KindSecretAllowRefused) {
		t.Errorf("an agent: exit %d, %q; want exit 2 and %s", code, stderr, KindSecretAllowRefused)
	}
	if code, _, stderr := scan(vars, "allow", "dev.yaml:2"); code != 2 || !strings.Contains(stderr, KindSecretAllowRefused) {
		t.Errorf("no hit: exit %d, %q; want exit 2 and %s", code, stderr, KindSecretAllowRefused)
	}
	if _, stdout, _ := scan(vars); stdout != "dev.yaml:1\n" {
		t.Errorf("after the refusals: %q; want the hit alone", stdout)
	}

	code, stdout, _ := scan(vars, "allow", "dev.yaml:1", "--json")
	if d := decode(t, stdout); code != 0 || d.Error != nil || !strings.Contains(stdout, `"added":true`) || !strings.Contains(stdout, "git add -f .secret-scan-allow") {
		t.Errorf("allow: exit %d, %q; want it added, with the commit to make", code, stdout)
	}
	if code, _, stderr := scan(vars); code != 1 || !strings.Contains(stderr, "not committed") {
		t.Errorf("uncommitted: exit %d, %q; want exit 1, saying the list has no effect yet", code, stderr)
	}
	git("add", "-f", ".secret-scan-allow")
	git("commit", "-q", "-m", "accept")
	if code, stdout, stderr := scan(vars); code != 0 || stdout != "" || !strings.Contains(stderr, "accepted in .secret-scan-allow: dev.yaml:1") {
		t.Errorf("committed: exit %d, %q, %q; want exit 0, and the accepted line on stderr", code, stdout, stderr)
	}
	if _, stdout, _ := scan(vars, "--json"); !strings.Contains(stdout, `"accepted":[{"path":"dev.yaml","line":1}]`) {
		t.Errorf("committed, --json: %q; want the accepted line", stdout)
	}
}
