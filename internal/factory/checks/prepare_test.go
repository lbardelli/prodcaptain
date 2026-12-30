package checks

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/steps"
)

// prepareFixture is a project whose lockfile asks for `npm ci`, with a
// stand-in npm and node on PATH that log each call, so no real download
// happens. permit writes the project's downloads permission.
func prepareFixture(t *testing.T, permit bool) (f fixture, npmLog string) {
	t.Helper()
	f = setup(t, check("ok", "true", true, ""))
	wt := f.in.ProjectRoot
	writeFile(t, filepath.Join(wt, "package.json"), "{\"name\": \"demo\"}\n")
	writeFile(t, filepath.Join(wt, "package-lock.json"), "{}\n")
	writeFile(t, filepath.Join(wt, ".nvmrc"), "20\n")
	gittest.Git(t, wt, "add", "-A")
	gittest.Git(t, wt, "commit", "-q", "-m", "lock")
	bin := t.TempDir()
	npmLog = filepath.Join(f.userHome, "npm.log")
	writeFile(t, filepath.Join(bin, "npm"), "#!/bin/sh\necho \"$@\" >> '"+npmLog+"'\nmkdir -p node_modules\n")
	writeFile(t, filepath.Join(bin, "node"), "#!/bin/sh\n")
	for _, n := range []string{"npm", "node"} {
		if err := os.Chmod(filepath.Join(bin, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// node_modules is the project's own ignored folder.
	writeFile(t, filepath.Join(wt, ".git", "info", "exclude"), "node_modules\n")
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	get := f.r.Getenv
	f.r.Getenv = func(k string) string {
		if k == "PATH" {
			return path
		}
		return get(k)
	}
	f.r.Exe = stub(t, passthrough)
	if permit {
		data, err := os.ReadFile(filepath.Join(f.home, "projects", "demo.json"))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(f.home, "projects", "demo.json"),
			strings.Replace(string(data), `"lifecycle"`, `"permissions": {"downloads": true}, "lifecycle"`, 1))
	}
	return f, npmLog
}

// Before its checks, the run prepares what the lockfile asks for within the
// project's permission, once while the lockfile and the versions are the
// same, and never records its own failure as the checks' result (#348).
func TestRunPreparesBeforeTheChecksWithinPermission(t *testing.T) {
	t.Parallel()
	f, npmLog := prepareFixture(t, true)
	ctx := context.Background()
	for run := 1; run <= 2; run++ {
		res, err := f.r.Run(ctx, f.in)
		if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["failed"] != "0" {
			t.Fatalf("run %d: %+v, %v; want the checks passed after the preparation", run, res, err)
		}
	}
	log, err := os.ReadFile(npmLog)
	if err != nil || strings.TrimSpace(string(log)) != "ci" {
		t.Errorf("npm was called as %q (%v); want `npm ci` once, the second run finding it current", log, err)
	}
	reqs, err := ReadRequirements(f.home, "demo")
	if err != nil || len(reqs) != 0 {
		t.Errorf("the outstanding requirements %+v, %v; want none", reqs, err)
	}

	// A changed lockfile is prepared again with no operator action.
	writeFile(t, filepath.Join(f.in.ProjectRoot, "package-lock.json"), "{\"lockfileVersion\": 3}\n")
	if res, err := f.r.Run(ctx, f.in); err != nil || res.Outcome.Status != steps.StatusOK {
		t.Fatalf("after the lockfile changed: %+v, %v", res, err)
	}
	if log, _ := os.ReadFile(npmLog); strings.Count(string(log), "ci") != 2 {
		t.Errorf("npm was called as %q; want `npm ci` again after the lockfile changed", log)
	}
}

// With no downloads permission nothing is downloaded: the run records one
// outstanding requirement, once, and the checks still run and decide their
// own result, as a check that didn't run is never a pass.
func TestPreparationNeverDownloadsWithoutPermission(t *testing.T) {
	t.Parallel()
	f, npmLog := prepareFixture(t, false)
	ctx := context.Background()
	for run := 1; run <= 2; run++ {
		if res, err := f.r.Run(ctx, f.in); err != nil || res.Outcome.Status != steps.StatusOK {
			t.Fatalf("run %d: %+v, %v", run, res, err)
		}
	}
	if _, err := os.Stat(npmLog); err == nil {
		t.Errorf("npm ran without the downloads permission")
	}
	reqs, err := ReadRequirements(f.home, "demo")
	if err != nil || len(reqs) != 1 || reqs[0].Check != prepareCheck || !strings.Contains(reqs[0].Text, "Allow downloads") {
		t.Fatalf("the outstanding requirements %+v, %v; want the one downloads requirement, once", reqs, err)
	}
}

// Once setup repair is exhausted, a failure is still a code failure. Its
// next action must address the command that actually failed.
func TestSetupDiagnosisIsCodeWhenNothingWasRepaired(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, command, task, wantNext string
	}{
		{
			name:     "quoted network error",
			command:  "echo 'want error: no such host, got nil'; exit 1",
			wantNext: "read the check's output in ",
		},
		{
			name:     "check denied network access",
			command:  "echo 'connect: Operation not permitted'; exit 1",
			wantNext: NetworkHint,
		},
		{
			name:     "npm's name lookup refused",
			command:  "echo 'npm error network reason: getaddrinfo ENOTFOUND registry.npmjs.org'; exit 1",
			wantNext: NetworkHint,
		},
		{
			name:     "Gradle's local socket refused",
			command:  "echo '   > java.net.SocketException: Operation not permitted'; exit 1",
			wantNext: NetworkHint,
		},
		{
			name:     "go's name lookup refused",
			command:  "echo 'dial tcp: lookup proxy.golang.org: no such host'; exit 1",
			wantNext: NetworkHint,
		},
		{
			name:     "pip's name lookup refused on macOS",
			command:  "echo \"WARNING: Retrying after connection broken by 'NewConnectionError(': Failed to establish a new connection: [Errno 8] nodename nor servname provided, or not known')': /simple/requests/\"; exit 1",
			wantNext: NetworkHint,
		},
		{
			name:     "Ruby's name lookup refused on macOS",
			command:  "echo 'getaddrinfo: nodename nor servname provided, or not known (SocketError)'; exit 1",
			wantNext: NetworkHint,
		},
		{
			name:     "Java's unresolved address",
			command:  "echo 'Caused by: java.nio.channels.UnresolvedAddressException'; exit 1",
			wantNext: NetworkHint,
		},
		{
			name:     "quoted macOS lookup error",
			command:  "echo \"want error containing 'nodename nor servname', got nil\"; exit 1",
			wantNext: "read the check's output in ",
		},
		{
			name:     "quoted Java unresolved address",
			command:  "echo 'expected UnresolvedAddressException to be thrown'; exit 1",
			wantNext: "read the check's output in ",
		},
		{
			name:     "setup task denied network access",
			command:  "true",
			task:     "echo 'connect: Operation not permitted'; exit 1",
			wantNext: "the setup task seed of check verify failed, so the check did not run",
		},
		{
			name:     "network error from a successful setup task",
			command:  "echo 'assertion failed'; exit 1",
			task:     "echo 'connect: Operation not permitted'",
			wantNext: "read the check's output in ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t, check("verify", tc.command, true, ""))
			// Run real shell commands with controlled output. The live
			// sandbox denial is covered by TestNetworkDeniedByDefault.
			f.r.Exe = stub(t, passthrough)
			if tc.task != "" {
				writeProfile(t, f.home, f.in.ProjectRoot, check("verify", tc.command, true, `,"setup":["seed"]`))
				path := filepath.Join(f.home, "projects", "demo.json")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				task := `"tasks": [{"id":"seed","command":` + strconv.Quote(tc.task) + `,"timeout_s":60}], "checks":`
				writeFile(t, path, strings.Replace(string(data), `"checks":`, task, 1))
			}
			res, err := f.r.Run(context.Background(), f.in)
			if err != nil {
				t.Fatal(err)
			}
			got := res.Output.(RunOutput).Checks[1]
			if got.Status != StatusFail || got.Class != ClassCode || !strings.HasPrefix(got.Next, tc.wantNext) {
				t.Errorf("check = %+v; want FAIL classified as code with next action starting %q", got, tc.wantNext)
			}
		})
	}
}

// The other setup causes are recognised by their words, also on a check with
// network: true, and an unclear failure stays a code failure.
func TestClassifyOutputSetupCauses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		output  string
		network bool
		want    string
	}{
		{"sh: gradle: command not found", false, ClassSetup},
		{"exec: xcodebuild: executable file not found in $PATH", true, ClassSetup},
		{"missing go.sum entry for module providing package x", true, ClassSetup},
		{"npm ERR! lockfile out of date", true, ClassSetup},
		{"Failed to download https://x/y.zip", true, ClassSetup},
		{"error: no devices/emulators found", true, ClassSetup},
		{"dial tcp: no such host", false, ClassSetup},
		{"dial tcp: no such host", true, ClassCode},
		{"--- FAIL: TestX\n x_test.go:9: got 1, want 2", true, ClassCode},
	} {
		if got := classifyOutput(c.output, c.network); got.Class != c.want {
			t.Errorf("classifyOutput(%q, network=%v) = %+v; want %s", c.output, c.network, got, c.want)
		}
	}
}
