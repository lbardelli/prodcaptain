package prepare

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/gitx/gittest"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func allTools(string) (string, error) { return "/bin/x", nil }

func stepByID(p Plan, id string) (Step, bool) {
	for _, s := range p.Steps {
		if s.ID == id {
			return s, true
		}
	}
	return Step{}, false
}

// The plan comes from the repository's files: the lockfile's install, the
// toolchain file's version, the Gradle wrapper's version, and the generated
// native projects of an Expo app.
func TestDetectReadsLockfilesToolchainsAndGenerators(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, "package.json", `{"dependencies": {"expo": "^52"}}`)
	write(t, root, "package-lock.json", "{}")
	write(t, root, ".nvmrc", "v20.11.0\n")
	write(t, root, "android/gradle/wrapper/gradle-wrapper.properties", "distributionUrl=https\\://services.gradle.org/distributions/gradle-8.10.2-bin.zip\n")
	write(t, root, "go.mod", "module x\n\ngo 1.23\n")
	p, err := Detect(root, Options{LookPath: allTools, Ignored: allIgnored})
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := stepByID(p, "node-root"); !ok || s.Command != "npm ci" || !s.Download {
		t.Errorf("node step %+v, %v; want npm ci as a download", s, ok)
	}
	if s, ok := stepByID(p, "native-projects-root"); !ok || s.Command != "npx expo prebuild --no-install" {
		t.Errorf("native projects step %+v, %v; want the generated iOS and Android projects", s, ok)
	}
	if s, ok := stepByID(p, "gradle-android"); !ok || s.Command != "cd android && ./gradlew --version" {
		t.Errorf("gradle step %+v, %v", s, ok)
	}
	if _, ok := stepByID(p, "go-mod-root"); !ok {
		t.Errorf("no go mod download step in %+v", p.Steps)
	}
	versions := p.Versions()
	for _, want := range []string{"node=20.11.0", "gradle=8.10.2", "go=1.23"} {
		if !strings.Contains(versions, want) {
			t.Errorf("versions %q lack %s", versions, want)
		}
	}
	// A Gradle upgrade changes the fingerprint, so the step runs again.
	s, _ := stepByID(p, "gradle-android")
	before := Fingerprint(root, s, p.Versions())
	write(t, root, "android/gradle/wrapper/gradle-wrapper.properties", "distributionUrl=https\\://services.gradle.org/distributions/gradle-8.11-bin.zip\n")
	p2, _ := Detect(root, Options{LookPath: allTools, Ignored: allIgnored})
	s2, _ := stepByID(p2, "gradle-android")
	if after := Fingerprint(root, s2, p2.Versions()); after == before {
		t.Errorf("the fingerprint didn't change when the Gradle version did")
	}
}

// CI and docs give a version only where nothing else does.
func TestDetectTakesVersionsFromCIAndDocs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, ".github/workflows/ci.yml", "jobs:\n  t:\n    steps:\n      - with:\n          python-version: '3.12'\n")
	write(t, root, "README.md", "Needs Node 18+ and Python 3.9.\n")
	p, err := Detect(root, Options{LookPath: allTools})
	if err != nil {
		t.Fatal(err)
	}
	v := p.Versions()
	if !strings.Contains(v, "python=3.12") || strings.Contains(v, "python=3.9") || !strings.Contains(v, "node=18") {
		t.Errorf("versions %q; want python from CI (3.12), node from the README (18)", v)
	}
}

// A missing tool is an outstanding requirement in one sentence, never
// installed.
func TestDetectMissingToolIsARequirement(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, "package.json", "{}")
	write(t, root, ".nvmrc", "20\n")
	p, err := Detect(root, Options{LookPath: func(string) (string, error) { return "", errors.New("not found") }})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Requirements) != 1 || !strings.Contains(p.Requirements[0], "Install node 20") || !strings.Contains(p.Requirements[0], "doesn't install it") {
		t.Errorf("requirements %q; want one sentence naming node 20", p.Requirements)
	}
}

func allIgnored(string) bool { return true }

// A step that generates files in the worktree runs only when git ignores
// them; otherwise it is an outstanding requirement and nothing is planned.
func TestDetectSkipsGeneratingStepsGitDoesNotIgnore(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, "package.json", `{"dependencies": {"expo": "^52"}}`)
	write(t, root, "package-lock.json", "{}")
	notNative := func(rel string) bool {
		rel = strings.TrimSuffix(rel, "/")
		return rel != "ios" && rel != "android"
	}
	p, err := Detect(root, Options{LookPath: allTools, Ignored: notNative})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stepByID(p, "native-projects-root"); ok {
		t.Errorf("native projects planned with ios and android not ignored: %+v", p.Steps)
	}
	if _, ok := stepByID(p, "node-root"); !ok {
		t.Errorf("node step missing though node_modules is ignored: %+v", p.Steps)
	}
	if len(p.Requirements) != 1 || !strings.Contains(p.Requirements[0], "git doesn't ignore ios") {
		t.Errorf("requirements %q; want one sentence naming ios", p.Requirements)
	}
}

// A fresh checkout has no node_modules yet, and most projects ignore it with
// a pattern that matches only folders: git, asked for real, ignores it.
func TestDetectPlansFoldersIgnoredByAFolderPattern(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	gittest.Git(t, "", "init", "-q", root)
	write(t, root, ".gitignore", "node_modules/\n")
	write(t, root, "app/package.json", `{}`)
	write(t, root, "app/package-lock.json", "{}")
	p, err := Detect(root, Options{LookPath: allTools, Ignored: func(rel string) bool {
		cmd := exec.Command("git", "check-ignore", "-q", "--", rel)
		cmd.Dir = root
		return cmd.Run() == nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stepByID(p, "node-app"); !ok || len(p.Requirements) != 0 {
		t.Errorf("steps %+v, requirements %q; want npm ci planned in app", p.Steps, p.Requirements)
	}
}

// An Expo app in a folder of its own generates its Android project there:
// its Gradle is prepared too.
func TestDetectFindsTheNativeProjectOfAnAppInAFolder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, "app/android/gradle/wrapper/gradle-wrapper.properties", "distributionUrl=https\\://services.gradle.org/distributions/gradle-8.14.3-bin.zip\n")
	p, err := Detect(root, Options{LookPath: allTools, Ignored: allIgnored})
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := stepByID(p, "gradle-app-android"); !ok || s.Command != "cd app/android && ./gradlew --version" {
		t.Errorf("steps %+v; want Gradle prepared in app/android", p.Steps)
	}
}

// The local environment file is made from the example when git ignores it;
// a key the example leaves empty is an outstanding requirement naming the
// key, never a value, and a file the operator made is left alone.
func TestDetectEnvFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, ".env.example", "API_URL=http://localhost\nAPI_TOKEN=\n")
	ignored := func(rel string) bool { return rel == ".env" }
	p, err := Detect(root, Options{LookPath: allTools, Ignored: ignored})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, ".env"))
	if err != nil || !strings.Contains(string(got), "API_URL=http://localhost") {
		t.Fatalf(".env: %q, %v; want the example's copy", got, err)
	}
	if len(p.Requirements) != 1 || !strings.Contains(p.Requirements[0], "API_TOKEN") || strings.Contains(p.Requirements[0], "localhost") {
		t.Errorf("requirements %q; want one naming API_TOKEN only", p.Requirements)
	}

	// The operator's value is read for its key, never copied out, and the
	// file is not changed.
	write(t, root, ".env", "API_TOKEN=s3cret-value\n")
	p, err = Detect(root, Options{LookPath: allTools, Ignored: ignored})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(root, ".env"))
	if len(p.Requirements) != 0 || string(after) != "API_TOKEN=s3cret-value\n" {
		t.Errorf("with the token set: requirements %q, .env %q; want none, and the file unchanged", p.Requirements, after)
	}

	// Not ignored: nothing is written where a commit could carry it.
	other := t.TempDir()
	write(t, other, ".env.example", "A=1\n")
	p, _ = Detect(other, Options{LookPath: allTools})
	if _, err := os.Stat(filepath.Join(other, ".env")); err == nil || len(p.Requirements) != 1 {
		t.Errorf(".env written where git doesn't ignore it (%v), requirements %q", err, p.Requirements)
	}
}
