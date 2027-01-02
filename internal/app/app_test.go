package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"prodcaptain/internal/doctor/doctortest"
	"prodcaptain/internal/factory/sandbox"
)

// doc is the envelope as a caller reads it.
type doc struct {
	V      int             `json:"v"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Kind    string          `json:"kind"`
		Message string          `json:"message"`
		Next    string          `json:"next"`
		Detail  json.RawMessage `json:"detail"`
	} `json:"error"`
}

// invoke runs one command with the platform and environment given, and
// returns its exit code and output.
func invoke(t *testing.T, goos, goarch string, vars map[string]string, dir string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr, env{goos: goos, goarch: goarch, getenv: func(k string) string { return vars[k] }, dir: dir})
	return code, stdout.String(), stderr.String()
}

// decode reads stdout, which must hold exactly one JSON document.
func decode(t *testing.T, stdout string) doc {
	t.Helper()
	var d doc
	if err := json.Unmarshal([]byte(stdout), &d); err != nil || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout is not one JSON document (%v): %q", err, stdout)
	}
	return d
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for path, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// gitRepo makes a git repository with the files tracked, and returns its root.
func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, files)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

// Every command, --json or not, is refused anywhere but darwin/arm64 (P1).
func TestPlatformGuard(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"HOME": t.TempDir()}

	code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", "version", "--json")
	if d := decode(t, stdout); code != 0 || d.V != 1 || d.Error != nil || !strings.Contains(string(d.Result), `"version":`) {
		t.Fatalf("darwin/arm64: exit %d, %s; want exit 0 and a version result", code, stdout)
	}

	for _, p := range [][2]string{{"darwin", "amd64"}, {"linux", "arm64"}, {"linux", "amd64"}, {"windows", "amd64"}} {
		for _, args := range [][]string{{"version"}, {"doctor", "--leak-check"}, {"no-such-command"}} {
			code, stdout, _ := invoke(t, p[0], p[1], vars, "", append(args, "--json")...)
			d := decode(t, stdout)
			if code != 1 || d.Error == nil || d.Error.Kind != KindUnsupportedPlatform || !strings.Contains(d.Error.Message, p[0]+"/"+p[1]) || d.Result != nil {
				t.Errorf("%s/%s %v --json: exit %d, %s; want exit 1 and an %s error naming the platform", p[0], p[1], args, code, stdout, KindUnsupportedPlatform)
			}
			code, stdout, stderr := invoke(t, p[0], p[1], vars, "", args...)
			if code != 1 || stdout != "" || !strings.Contains(stderr, p[0]+"/"+p[1]) || !strings.Contains(stderr, "("+KindUnsupportedPlatform+")") {
				t.Errorf("%s/%s %v: exit %d, stdout %q, stderr %q; want exit 1 and the refusal on stderr", p[0], p[1], args, code, stdout, stderr)
			}
		}
	}
}

// doctor --leak-check reads PRODCAPTAIN_HOME (else ~/.prodcaptain) and ~/.factory,
// answers in the envelope, and fails with the report as the error's detail
// and a fix action that, once followed, makes the check pass.
func TestDoctorLeakCheck(t *testing.T) {
	t.Parallel()
	home, override := t.TempDir(), t.TempDir()
	writeFiles(t, home, map[string]string{
		".factory/leak-terms.txt":     "factory-term\n",
		".prodcaptain/leak-terms.txt": "default-term\n",
	})
	writeFiles(t, override, map[string]string{"leak-terms.txt": "override-term\n"})
	// The terms are staged at the top of the file, far from its last line.
	const filler = "\n\n\n\n\n\n\n\n\n\n"
	leaky := gitRepo(t, map[string]string{"cmd/a.go": "// factory-term\n// override-term\n// default-term\npackage a\n" + filler + "var x = 1\n"})

	for _, c := range []struct {
		name string
		vars map[string]string
		want []string
	}{
		{"PRODCAPTAIN_HOME set", map[string]string{"HOME": home, "PRODCAPTAIN_HOME": override}, []string{"factory-term", "override-term"}},
		{"PRODCAPTAIN_HOME unset", map[string]string{"HOME": home}, []string{"default-term", "factory-term"}},
	} {
		code, stdout, _ := invoke(t, "darwin", "arm64", c.vars, leaky, "doctor", "--leak-check", "--json")
		d := decode(t, stdout)
		if code != 1 || d.Error == nil || d.Error.Kind != KindLeakFound || !strings.Contains(d.Error.Message, leakFix) {
			t.Fatalf("%s: exit %d, %s; want exit 1 and a %s error with its fix", c.name, code, stdout, KindLeakFound)
		}
		var report struct {
			Status  string `json:"status"`
			Matches []struct {
				Term   string `json:"term"`
				Source string `json:"source"`
			} `json:"matches"`
		}
		if err := json.Unmarshal(d.Error.Detail, &report); err != nil {
			t.Fatalf("%s: detail: %v", c.name, err)
		}
		var got, want []string
		for _, m := range report.Matches {
			got = append(got, m.Term+" ("+m.Source+")")
		}
		for _, term := range c.want {
			want = append(want, term+" (staged)", term+" (working copy)")
		}
		sort.Strings(got)
		sort.Strings(want)
		if report.Status != "FAIL" || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: status %s, matched %v; want FAIL, matched %v", c.name, report.Status, got, want)
		}
	}

	// The terms removed from the working copy only, beside an unrelated
	// unstaged edit: the report names the staged lines as staged.
	writeFiles(t, leaky, map[string]string{"cmd/a.go": "package a\n" + filler + "var x = 2\n"})
	code, stdout, stderr := invoke(t, "darwin", "arm64", map[string]string{"HOME": home}, leaky, "doctor", "--leak-check")
	if want := "  cmd/a.go:1: factory-term (staged)\n  cmd/a.go:3: default-term (staged)\n"; code != 1 || !strings.HasSuffix(stdout, want) || !strings.Contains(stderr, leakFix) {
		t.Fatalf("partly staged: exit %d, stdout %q, stderr %q; want exit 1, the staged matches %q and the fix", code, stdout, stderr, want)
	}
	// The fix, followed from a subfolder: stage only the change that removes
	// the terms. The machine's git settings are shut out, because some
	// (diff.context, diff.interHunkContext) would merge the two hunks.
	add := exec.Command("git", "add", "-p", ":/cmd/a.go")
	add.Dir = filepath.Join(leaky, "cmd")
	add.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	add.Stdin = strings.NewReader("y\nn\n")
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add -p: %v\n%s", err, out)
	}
	code, stdout, stderr = invoke(t, "darwin", "arm64", map[string]string{"HOME": home}, leaky, "doctor", "--leak-check")
	if code != 0 || stdout != "leak check: PASS (2 terms)\n" || stderr != "" {
		t.Errorf("terms removed: exit %d, stdout %q, stderr %q; want exit 0 and one PASS line", code, stdout, stderr)
	}
	if out, err := exec.Command("git", "-C", leaky, "diff").Output(); err != nil || !strings.Contains(string(out), "+var x = 2") {
		t.Errorf("the unrelated edit must stay unstaged: git diff %q, %v", out, err)
	}

	// A profile that is not a JSON object stops the scan, in both modes.
	profile := filepath.Join(override, "projects", "p.json")
	writeFiles(t, override, map[string]string{"projects/p.json": "null"})
	vars := map[string]string{"HOME": home, "PRODCAPTAIN_HOME": override}
	const fix = "make the terms source it names (a projects folder, profile or leak-terms.txt) readable and valid, or remove it"
	code, stdout, _ = invoke(t, "darwin", "arm64", vars, leaky, "doctor", "--leak-check", "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindLeakCheckError || !strings.Contains(d.Error.Message, profile) || !strings.Contains(d.Error.Message, fix) {
		t.Errorf("null profile --json: exit %d, %s; want exit 1 and a %s error naming %s with its fix", code, stdout, KindLeakCheckError, profile)
	}
	code, stdout, stderr = invoke(t, "darwin", "arm64", vars, leaky, "doctor", "--leak-check")
	if code != 1 || !strings.HasPrefix(stdout, "leak check: ERROR") || !strings.Contains(stderr, profile) || !strings.Contains(stderr, fix) {
		t.Errorf("null profile: exit %d, stdout %q, stderr %q; want exit 1, ERROR, and the fix naming %s on stderr", code, stdout, stderr, profile)
	}
	// The fix: correct the profile.
	writeFiles(t, override, map[string]string{"projects/p.json": `{"id": "projid"}`})
	code, stdout, stderr = invoke(t, "darwin", "arm64", vars, leaky, "doctor", "--leak-check")
	if code != 0 || stdout != "leak check: PASS (3 terms)\n" || stderr != "" {
		t.Errorf("profile corrected: exit %d, stdout %q, stderr %q; want exit 0 and one PASS line", code, stdout, stderr)
	}
}

// doctor runs the shared registry's checks and lists each problem with its
// fix. A problem fails it, with the report as the error's detail; once fixed,
// only warnings are left and it passes.
func TestDoctor(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	// Claude Code and Codex also answer their sign-in status: signed in with
	// a subscription.
	signedIn := map[string]string{"claude": `*"auth status"*) echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit 0;;`, "codex": `*"login status"*) echo 'Logged in using ChatGPT'; exit 0;;`}
	stub := func(name, version string) {
		writeFiles(t, bin, map[string]string{name: "#!/bin/sh\ncase \"$*\" in " + signedIn[name] + " esac\necho '" + version + "'\n"})
		if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, version := range map[string]string{"git": "git version 2.50.1", "claude": "2.1.332 (Claude Code)"} {
		stub(name, version)
	}
	// gh answers its version and, signed in with both scopes, gh auth status.
	writeFiles(t, bin, map[string]string{"gh": "#!/bin/sh\nif [ \"$1\" = auth ]; then echo \"  - Token scopes: 'project', 'repo'\"; else echo 'gh version 2.107.0'; fi\n"})
	if err := os.Chmod(filepath.Join(bin, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"HOME": t.TempDir(), "PATH": bin}
	doctortest.CurrentReleases(t, filepath.Join(vars["HOME"], ".prodcaptain")) // the newer-release check asks no vendor
	// A checkout of ProdCaptain's source, which the leak check scans.
	dir := gitRepo(t, map[string]string{"go.mod": "module prodcaptain\n", "cmd/a.go": "package a\n"})
	// The check sandbox holds here: whether the real seatbelt applies depends
	// on where the test runs, as it can't nest.
	doctorCmd := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := run(append([]string{"doctor"}, args...), &stdout, &stderr, env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] }, dir: dir,
			environ: func() []string { return nil }, // no API-billing variable, whatever this machine sets
			sandboxSelfTest: func(context.Context) ([]sandbox.Boundary, error) {
				return []sandbox.Boundary{{Name: "network", Held: true}}, nil
			}})
		return code, stdout.String(), stderr.String()
	}

	code, stdout, _ := doctorCmd("--json")
	d := decode(t, stdout)
	if code != 1 || d.Error == nil || d.Error.Kind != KindSetupProblem {
		t.Fatalf("codex missing --json: exit %d, %s; want exit 1 and %s", code, stdout, KindSetupProblem)
	}
	var rep struct {
		Checks []struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			Problems []struct {
				Fix string `json:"fix"`
			} `json:"problems"`
		} `json:"checks"`
		Problems int `json:"problems"`
	}
	if err := json.Unmarshal(d.Error.Detail, &rep); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]string{}
	for _, c := range rep.Checks {
		statuses[c.ID] = c.Status
		for _, p := range c.Problems {
			if p.Fix == "" {
				t.Errorf("%s has a problem without a fix", c.ID)
			}
		}
	}
	want := map[string]string{"platform": "ok", "home": "ok", "tool.git": "ok", "tool.gh": "ok", "tool.claude": "ok", "tool.codex": "problem", "tool.node": "warning",
		"gh.auth": "ok", "gh.project": "ok", "profiles": "warning", "leak_check": "warning", "sandbox": "ok", "cli.newer_release": "ok", "accounts": "ok",
		"cli.unused": "ok", "api_keys": "ok", "skills": "ok", "profiles.documents": "ok", "accounts.signin": "ok", "runtime": "skipped", "devices": "skipped", "ci.local": "skipped", "models": "skipped"}
	if rep.Problems != 1 || !reflect.DeepEqual(statuses, want) {
		t.Errorf("checks %v with %d problems; want %v with 1", statuses, rep.Problems, want)
	}

	code, stdout, stderr := doctorCmd()
	if code != 1 || !strings.Contains(stdout, "problem  tool.codex: codex not found on PATH, and ProdCaptain has no copy\n           fix: prodcaptain install-cli codex") || !strings.Contains(stderr, "("+KindSetupProblem+")") {
		t.Errorf("codex missing: exit %d, stdout %q, stderr %q; want the problem and its fix", code, stdout, stderr)
	}

	stub("codex", "codex-cli 0.177.4")
	code, stdout, stderr = doctorCmd()
	if code != 0 || !strings.Contains(stdout, "ok       tool.codex: codex-cli 0.177.4 at ") || !strings.HasSuffix(stdout, "0 problems, 3 warnings\n") || stderr != "" {
		t.Errorf("codex installed: exit %d, stdout %q, stderr %q; want exit 0 with warnings only", code, stdout, stderr)
	}
}

// Malformed commands are refused as invalid input, in the envelope.
func TestUsageErrors(t *testing.T) {
	t.Parallel()
	vars := map[string]string{"HOME": t.TempDir()}
	for _, c := range []struct {
		args []string
		next string
	}{
		{args: nil},
		{args: []string{"no-such-command"}},
		{args: []string{"version", "--verbose"}},
		{args: []string{"version", "extra"}},
		{args: []string{"version", "--leak-check"}},
		{args: []string{"doctor", "extra"}},
		{args: []string{"step"}},
		{args: []string{"step", "complete", "extra"}},
		{args: []string{"check"}},
		{args: []string{"check", "go-test", "extra"}},
		{args: []string{"internal"}},
		{args: []string{"internal", "no-such-command"}},
	} {
		code, stdout, _ := invoke(t, "darwin", "arm64", vars, "", append(c.args, "--json")...)
		d := decode(t, stdout)
		if code != 1 || d.Error == nil || d.Error.Kind != KindInvalidInput || d.Error.Next != c.next {
			t.Errorf("%v: exit %d, %s; want exit 1 and %s with next %q", c.args, code, stdout, KindInvalidInput, c.next)
		}
	}
}
