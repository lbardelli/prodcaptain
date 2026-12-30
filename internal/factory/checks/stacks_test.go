package checks

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/steps"
)

// #347: three neutral projects, in Python, in Go and a mobile app, go
// through the same setup. In a fresh check environment the run prepares the
// toolchain the repository names, once; when the toolchain is upgraded it
// prepares it again, with no operator action; and when a required check's
// verifier, the project's VM, isn't available, that delivery is pending with
// its patch kept, and the project's next run isn't stopped.
func TestStacksFreshUpgradedAndWithoutTheirVerifier(t *testing.T) {
	t.Parallel()
	const wrapper = "distributionUrl=https\\://services.gradle.org/distributions/gradle-"
	for _, tc := range []struct {
		name string
		// files are the project's, and upgrade the one a new toolchain
		// version changes, with its new text.
		files         map[string]string
		upgrade, text string
		// tool is the stand-in on PATH that a step runs, and call how.
		tool, call string
	}{
		{"python", map[string]string{"uv.lock": "version = 1\n", ".python-version": "3.12\n", ".gitignore": ".venv/\n"},
			".python-version", "3.13\n", "uv", "sync --frozen"},
		{"go", map[string]string{"go.mod": "module example.com/demo\n\ngo 1.26.0\n"},
			"go.mod", "module example.com/demo\n\ngo 1.27.0\n", "go", "mod download"},
		{"mobile", map[string]string{"app/android/gradle/wrapper/gradle-wrapper.properties": wrapper + "8.14.2-bin.zip\n"},
			"app/android/gradle/wrapper/gradle-wrapper.properties", wrapper + "8.14.3-bin.zip\n", "gradlew", "--version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			wt := f.in.ProjectRoot
			for name, text := range tc.files {
				writeFile(t, filepath.Join(wt, name), text)
			}
			log := filepath.Join(f.userHome, "calls.log")
			// The stand-in records its call, and makes the folder uv makes.
			tool := filepath.Join(t.TempDir(), tc.tool)
			if tc.tool == "gradlew" {
				tool = filepath.Join(wt, "app", "android", "gradlew") // the project's own
			}
			writeFile(t, tool, "#!/bin/sh\necho \"$@\" >> '"+log+"'\n[ "+tc.tool+" != uv ] || mkdir -p .venv\n")
			if err := os.Chmod(tool, 0o700); err != nil {
				t.Fatal(err)
			}
			gittest.Git(t, wt, "add", "-A")
			gittest.Git(t, wt, "commit", "-q", "-m", "the project")
			get := f.r.Getenv
			f.r.Getenv = func(k string) string {
				if k == "PATH" {
					return filepath.Dir(tool) + string(os.PathListSeparator) + get(k)
				}
				return get(k)
			}
			f.r.Exe = stub(t, passthrough)
			writeProfile(t, f.home, wt, check("unit", "true", true, ""))
			f.setPermission(t, "downloads", true)
			ctx := context.Background()
			prepared := func() int {
				data, _ := os.ReadFile(log)
				return strings.Count(string(data), tc.call+"\n")
			}
			pass := func(when string, calls int) {
				t.Helper()
				res, err := f.r.Run(ctx, f.in)
				if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" {
					t.Fatalf("%s: %+v, %v; want the check passed", when, res, err)
				}
				if got := prepared(); got != calls {
					t.Fatalf("%s: `%s %s` ran %d times; want %d", when, tc.tool, tc.call, got, calls)
				}
			}
			pass("a fresh check environment", 1)
			pass("the same environment again", 1)
			writeFile(t, filepath.Join(wt, tc.upgrade), tc.text)
			pass("an upgraded toolchain", 2)

			// The verifier isn't available: the VM may not be used.
			writeProfile(t, f.home, wt, check("unit", "true", true, ""), check("sql", "true", true, `, "runtime": true`))
			profilePath := filepath.Join(f.home, "projects", "demo.json")
			data, err := os.ReadFile(profilePath)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, profilePath, strings.Replace(string(data), `"lifecycle"`, `"runtime": {"kind": "lima"}, "lifecycle"`, 1))
			f.setPermission(t, "downloads", true)
			writeFile(t, filepath.Join(wt, "feature.txt"), "the patch\n")
			res, err := f.r.Run(ctx, f.in)
			if err != nil || res.Outcome.Status != steps.StatusBlocked || !strings.Contains(res.Outcome.Reason, "the delivery is pending") {
				t.Fatalf("a required check with no verifier: %+v, %v; want blocked, with the delivery pending", res.Outcome, err)
			}
			// The saved patch holds the worktree's change.
			if patch, err := os.ReadFile(filepath.Join(f.in.RunDir, pendingDir, pendingPatch)); err != nil ||
				!strings.Contains(string(patch), "feature.txt") || !strings.Contains(string(patch), "+the patch") {
				t.Errorf("the saved patch %q, %v; want it to add feature.txt with \"the patch\"", patch, err)
			}
			if status := gittest.Git(t, wt, "status", "--porcelain"); strings.TrimSpace(status) != "" {
				t.Errorf("the worktree after the park holds %q; want it clean, for the project's next run", status)
			}
			reqs, err := ReadRequirements(f.home, "demo")
			// Preparation looks for the tools on the test's own PATH, so a
			// Mac without uv has a requirement for it too.
			reqs = slices.DeleteFunc(reqs, func(q Requirement) bool { return q.Check == prepareCheck })
			if err != nil || len(reqs) != 1 || reqs[0].Check != "sql" || AllowAsked(reqs[0].Text) != "runtime" ||
				len(reqs[0].Deliveries) != 1 || reqs[0].Deliveries[0].Run != f.in.RunID() {
				t.Errorf("the outstanding requirements %+v, %v; want one for sql, answered by allowing runtime, naming this run", reqs, err)
			}
		})
	}
}
