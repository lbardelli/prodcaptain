package profile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// #332, J1.8: the operator's permissions round-trip through the profile by
// their flat IDs, keep every other key, and an unknown one is refused with
// the list, the file unchanged. A profile with none grants nothing, and
// allows nothing by itself.
func TestPermissions(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	const doc = `{"version": 1, "id": "sample", "worktree": "/w", "lifecycle": "active", "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}}`
	writeProfile(t, home, "sample", doc)
	path := filepath.Join(projectsDir(home), "sample.json")
	p, err := Load(home, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if perm, err := p.Permissions(); err != nil || perm.Granted() != nil {
		t.Fatalf("a profile set up before #332 allows %v (%v); want nothing", perm.Granted(), err)
	}
	// J1.7, J5.7: an answer to a permission keeps the run's certified checks
	// current, though the rewrite reformats the file.
	certified := p.CheckSHA256()
	sameChecks := func(when string) {
		t.Helper()
		if got := p.CheckSHA256(); got != certified {
			t.Errorf("%s, the checks' profile sha256 is %s; want %s, as before any permission", when, got, certified)
		}
	}

	given := []string{"ios.person", "downloads", "hosted_ci", "android.simulator"}
	perm, err := PermissionsOf(given)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetPermissions(home, p, perm); err != nil {
		t.Fatal(err)
	}
	p, _ = Load(home, "sample")
	got, _ := p.Permissions()
	if want := []string{"downloads", "hosted_ci", "ios.person", "android.simulator"}; !slices.Equal(got.Granted(), want) {
		t.Errorf("after the first run's answer the profile allows %v; want %v, in order", got.Granted(), want)
	}
	if !strings.Contains(string(p.Doc), `"github"`) {
		t.Errorf("the profile lost its other keys: %s", p.Doc)
	}
	sameChecks("after the first run's answer")

	// One at a time, as `prodcaptain setup --allow` and `--deny` change them.
	if err := SetPermission(home, p, "runtime", true); err != nil {
		t.Fatal(err)
	}
	if err := SetPermission(home, p, "ios.person", false); err != nil {
		t.Fatal(err)
	}
	got, _ = p.Permissions()
	if want := []string{"downloads", "runtime", "hosted_ci", "android.simulator"}; !slices.Equal(got.Granted(), want) {
		t.Errorf("after allowing runtime and denying ios.person: %v; want %v", got.Granted(), want)
	}
	if got.Allows("ios.person") || !got.Allows("android.simulator") || !got.Allows("downloads") {
		t.Errorf("Allows disagrees with %v", got.Granted())
	}
	sameChecks("after allowing runtime and denying ios.person")

	before, _ := os.ReadFile(path)
	for _, id := range []string{"accounts", "ios.cloud", "web.person", ""} {
		if err := SetPermission(home, p, id, true); err == nil || !strings.Contains(err.Error(), "the permissions are downloads, runtime, hosted_ci, ios.simulator") {
			t.Errorf("allow %q: %v; want a refusal that lists the permissions", id, err)
		}
		if _, err := PermissionsOf([]string{id}); err == nil {
			t.Errorf("PermissionsOf(%q) took an unknown permission", id)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("a refused permission changed the profile")
	}

	// Denying the last one leaves no permissions key.
	for _, id := range got.Granted() {
		if err := SetPermission(home, p, id, false); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(string(p.Doc), `"permissions"`) {
		t.Errorf("a profile that allows nothing still has permissions: %s", p.Doc)
	}
	sameChecks("after denying every permission")

	// Any other change, such as a check's, makes them stale.
	writeProfile(t, home, "sample", strings.TrimSuffix(doc, "}")+`, "checks": [{"id": "go-test", "command": "go test ./...", "required": true, "timeout_s": 600, "not_applicable_reason": null, "network": false}]}`)
	if p, err = Load(home, "sample"); err != nil {
		t.Fatal(err)
	}
	if p.CheckSHA256() == certified {
		t.Errorf("a profile with a new check keeps the checks' profile sha256 %s; want another", certified)
	}
}

// The profile format refuses a permission it doesn't know, or one given
// twice, naming the path.
func TestPermissionsFormat(t *testing.T) {
	t.Parallel()
	const head = `{"version": 1, "id": "sample", "worktree": "/w", "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}, "permissions": `
	for _, c := range [][2]string{
		{`{"uses": ["cloud"]}`, "$.permissions.uses[0]"},
		{`{"uses": ["runtime", "runtime"]}`, "$.permissions.uses[1]"},
		{`{"evidence": {"web": ["person"]}}`, "$.permissions.evidence.web"},
		{`{"evidence": {"ios": ["emulator"]}}`, "$.permissions.evidence.ios[0]"},
		{`{"accounts": ["aws"]}`, "$.permissions.accounts"},
		{`{"downloads": "yes"}`, "$.permissions.downloads"},
	} {
		home := t.TempDir()
		writeProfile(t, home, "sample", head+c[0]+`}`)
		if _, err := Load(home, "sample"); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("permissions %s: %v; want a refusal at %s", c[0], err, c[1])
		}
	}
	home := t.TempDir()
	writeProfile(t, home, "sample", head+`{"downloads": true, "uses": ["runtime", "hosted_ci"], "evidence": {"ios": ["simulator", "person"], "android": ["device", "hosted_ci"]}}}`)
	if _, err := Load(home, "sample"); err != nil {
		t.Errorf("every permission given: %v; want the profile loaded", err)
	}
}
