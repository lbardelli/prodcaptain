package checks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"prodcaptain/internal/devices"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// trialWorld is a Runner whose trials reach nothing real: Dial reaches the
// hosts not in down, and Output gives each tool's canned output, an error
// for one in broken. It counts what it was asked.
type trialWorld struct {
	mu     sync.Mutex
	vars   map[string]string
	down   map[string]bool
	tools  map[string]string
	broken map[string]bool
	dialed []string
	ran    []string
}

func newTrialWorld(userHome string) *trialWorld {
	// No PATH: no tool of this Mac is found unless a variable names it.
	return &trialWorld{vars: map[string]string{"HOME": userHome, "PATH": ""}, down: map[string]bool{}, tools: map[string]string{}, broken: map[string]bool{}}
}

func (w *trialWorld) runner() Runner {
	return Runner{
		Getenv: func(k string) string { return w.vars[k] },
		Dial: func(_ context.Context, host string) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.dialed = append(w.dialed, host)
			if w.down[host] {
				return errors.New("dial tcp: lookup " + host + ": no such host")
			}
			return nil
		},
		Output: func(_ context.Context, name string, args ...string) ([]byte, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.ran = append(w.ran, filepath.Base(name)+" "+strings.Join(args, " "))
			if w.broken[filepath.Base(name)] {
				return []byte("error: it can't start"), errors.New("exit status 1")
			}
			return []byte(w.tools[filepath.Base(name)]), nil
		},
	}
}

func (w *trialWorld) asked() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.dialed) + len(w.ran)
}

// asSetupRun makes the fixture's run a setup run, as New project or Onboard
// existing project starts it.
func asSetupRun(t *testing.T, f fixture, workflow string) {
	t.Helper()
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: workflow, Project: "demo", Worktree: f.in.ProjectRoot})
	writeFile(t, filepath.Join(f.in.RunDir, runs.RunFile), string(run))
}

// trial is the result for id in tried.
func trial(tried []Trial, id string) (Trial, bool) {
	i := slices.IndexFunc(tried, func(t Trial) bool { return t.ID == id })
	if i < 0 {
		return Trial{}, false
	}
	return tried[i], true
}

// #332, J1.8: on a project's first run, checks.confirm asks the project's
// permissions before its checks, and nothing is allowed before the answer.
// Once given, each one is tried for real, once per run: one that works is
// said so, and one that doesn't is reported in the run, on the checks form
// and in the step's note, and recorded once as an outstanding requirement.
// The operator still confirms each check's command once.
func TestFirstRunAsksPermissionsBeforeTheChecks(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.in.Path, f.in.StepID = "checks", "checks"
	asSetupRun(t, f, "onboard-project")
	// A mobile project: an Expo app, which has both platforms.
	writeFile(t, filepath.Join(f.in.ProjectRoot, "app.json"), `{"expo": {"name": "demo"}}`)
	writeFile(t, filepath.Join(f.in.ProjectRoot, ".prodcaptain", "checks.json"), `{"v": 1, "candidates": [
  {"id": "unit", "command": "npm test", "timeout_s": 120, "required": true, "network": false, "source": "package.json"}]}`)
	f.in.With = map[string]string{"candidates": ".prodcaptain/checks.json", "source": "the assessment"}
	w := newTrialWorld(f.userHome)
	r := w.runner()
	before, _ := os.ReadFile(filepath.Join(f.home, "projects", "demo.json"))

	res, err := r.Confirm(context.Background(), f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked || res.Outcome.ParkKind != steps.ParkForm ||
		!strings.Contains(res.Outcome.Next, `prodcaptain answer run-1 -- '{"action": "allow", "allowed": […]}'`) {
		t.Fatalf("Confirm = %+v, %v; want parked at the permissions form, with the answer command", res.Outcome, err)
	}
	form, _ := res.Output.(PermissionsForm)
	if form.Kind != PermissionsKind || len(form.Choices) != len(profile.PermissionIDs()) || len(form.Allowed) != 0 ||
		!slices.Equal(form.Platforms, []string{profile.PlatformIOS, profile.PlatformAndroid}) {
		t.Errorf("form = %+v; want every permission offered, none allowed, and both platforms found", form)
	}
	data, _ := json.Marshal(res.Output)
	var asMap map[string]any
	_ = json.Unmarshal(data, &asMap)
	if got, ok := PermissionsFormOf(&model.Park{Kind: model.ParkForm, Data: asMap}); !ok || got.Choices[0].ID != "downloads" {
		t.Errorf("PermissionsFormOf the park = %+v, %t; want the form", got, ok)
	}
	if _, ok := FormOf(&model.Park{Kind: model.ParkForm, Data: asMap}); ok {
		t.Error("the permissions form reads as the checks form")
	}
	if after, _ := os.ReadFile(filepath.Join(f.home, "projects", "demo.json")); string(after) != string(before) || w.asked() != 0 {
		t.Errorf("before the answer the profile changed or %d trials ran; want neither", w.asked())
	}

	// The answer: what the operator allowed, as RecordPermissions writes it.
	// Xcode isn't installed: the iOS Simulator is an unavailable verifier.
	w.vars[devices.EnvEmulator] = "/sdk/emulator/emulator"
	w.tools["emulator"] = "Pixel_8_API_35\n"
	give(t, f, "downloads", "runtime", "ios.simulator", "ios.person", "android.simulator")
	res, err = r.Confirm(context.Background(), f.in)
	if err != nil || res.Outcome.Status != steps.StatusBlocked {
		t.Fatalf("Confirm after the answer = %+v, %v; want parked at the checks", res.Outcome, err)
	}
	checksForm, _ := res.Output.(Form)
	if checksForm.Kind != FormKind || len(checksForm.Candidates) != 1 {
		t.Fatalf("form = %+v; want the checks the assessment found, still to confirm", checksForm)
	}
	tried := checksForm.Tried
	want := map[string]bool{"downloads": true, "runtime": false, "ios.simulator": false, "ios.person": true, "android.simulator": true}
	for id, works := range want {
		if got, ok := trial(tried, id); !ok || got.Works != works || got.Text == "" {
			t.Errorf("trial of %s = %+v (%t); want works %t, with what was tried", id, got, ok, works)
		}
	}
	if got, _ := trial(tried, "runtime"); !strings.Contains(got.Text, "brew install lima") {
		t.Errorf("runtime's trial says %q; want the fix, as ProdCaptain never installs Lima", got.Text)
	}
	if got, _ := trial(tried, "ios.simulator"); !strings.Contains(got.Text, "install Xcode") {
		t.Errorf("ios.simulator's trial says %q; want Xcode's fix", got.Text)
	}
	reqs, err := ReadRequirements(f.home, "demo")
	if err != nil || len(reqs) != 2 || reqs[0].Check != permissionsCheck || !strings.Contains(reqs[0].Text, "Lima") || !strings.Contains(reqs[1].Text, "Xcode") {
		t.Errorf("requirements = %+v, %v; want Lima and Xcode, each once", reqs, err)
	}

	// The checks are confirmed as before; the trial isn't made again, and
	// the run goes on, saying what didn't work.
	asked := w.asked()
	if err := stateio.WriteJSONDurable(filepath.Join(f.in.RunDir, ConfirmedFile), Confirmed{Step: "checks", Checks: []Candidate{{ID: "unit", Command: "npm test", TimeoutS: 120, Required: true}}}); err != nil {
		t.Fatal(err)
	}
	res, err = r.Confirm(context.Background(), f.in)
	out, _ := res.Output.(map[string]any)
	if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["required"] != "1" || !strings.Contains(res.Outcome.Reason, "2 didn't work") ||
		out["permissions_line"] != res.Outcome.Reason {
		t.Errorf("Confirm after the checks = %+v %v %v, %v; want ok, one required check, and what didn't work", res.Outcome, res.Captures, out, err)
	}
	if w.asked() != asked {
		t.Errorf("the permissions were tried again on resume (%d asks, then %d); want once per run", asked, w.asked())
	}
	if reqs, _ := ReadRequirements(f.home, "demo"); len(reqs) != 2 {
		t.Errorf("requirements after resume = %+v; want the two, once each", reqs)
	}
}

// give records the operator's answer allowing ids, as RecordPermissions
// does: the profile, then the answer file.
func give(t *testing.T, f fixture, ids ...string) {
	t.Helper()
	p, err := profile.Load(f.home, "demo")
	if err != nil {
		t.Fatal(err)
	}
	perm, err := profile.PermissionsOf(ids)
	if err != nil {
		t.Fatal(err)
	}
	if err := profile.SetPermissions(f.home, p, perm); err != nil {
		t.Fatal(err)
	}
	if err := stateio.WriteJSONDurable(filepath.Join(f.in.RunDir, PermissionsFile), PermissionsAnswer{Step: "checks", Allowed: perm.Granted()}); err != nil {
		t.Fatal(err)
	}
}

// J1.8: a project set up before this, or a reassessment, isn't asked, and
// gains no permission by itself; nor is a run that isn't a setup run.
func TestPermissionsNotAskedOfAnActiveProject(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, workflow, lifecycle string }{
		{"a reassessment", "onboard-project", profile.LifecycleActive},
		{"a delivery", "develop-issue", profile.LifecycleInception},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t, check("unit", "make test", true, ""))
			asSetupRun(t, f, c.workflow)
			path := filepath.Join(f.home, "projects", "demo.json")
			doc, _ := os.ReadFile(path)
			// An active profile names its repository.
			writeFile(t, path, strings.Replace(string(doc), `"lifecycle": "inception"`,
				`"lifecycle": "`+c.lifecycle+`", "github": {"repo": "o/demo", "base_branch": "main"}`, 1))
			w := newTrialWorld(f.userHome)
			res, err := w.runner().Confirm(context.Background(), f.in)
			if err != nil || res.Outcome.Status != steps.StatusOK || res.Captures["asked"] != "false" {
				t.Errorf("Confirm = %+v %v, %v; want ok without asking anything", res.Outcome, res.Captures, err)
			}
			p, err := profile.Load(f.home, "demo")
			if err != nil {
				t.Fatal(err)
			}
			if perm, _ := p.Permissions(); perm.Granted() != nil || w.asked() != 0 {
				t.Errorf("the profile allows %v, and %d trials ran; want nothing", perm.Granted(), w.asked())
			}
		})
	}
}

// J1.8, #332: the trial of each permission on neutral projects of three
// stacks. Downloads reach the host the project's own preparation downloads
// from, and only that one; a refused download is reported with its fix.
// The platforms the form shows are those the project has.
func TestTryPermissionsByStack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		files     map[string]string
		host      string
		platforms []string
	}{
		{"python", map[string]string{"pyproject.toml": "[project]\nname = \"demo\"\n", "uv.lock": "version = 1\n"}, "pypi.org", []string{}},
		{"go", map[string]string{"go.mod": "module demo\n\ngo 1.25\n"}, "proxy.golang.org", []string{}},
		{"mobile", map[string]string{
			"app/package.json":      `{"dependencies": {"expo": "^54.0.0"}}`,
			"app/package-lock.json": `{}`,
			"app/app.json":          `{"expo": {"name": "demo"}}`,
			"app/ios/Podfile":       "platform :ios\n",
		}, "registry.npmjs.org", []string{"ios", "android"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			for rel, text := range c.files {
				writeFile(t, filepath.Join(f.in.ProjectRoot, rel), text)
			}
			if got := MobilePlatformsOf(f.in.ProjectRoot, nil); !slices.Equal(got, c.platforms) {
				t.Errorf("platforms = %v; want %v", got, c.platforms)
			}
			give(t, f, "downloads")
			p, _ := profile.Load(f.home, "demo")
			// A fresh check environment: nothing prepared, no setup file.
			w := newTrialWorld(f.userHome)
			tried := w.runner().TryPermissions(context.Background(), f.home, p, f.in.ProjectRoot)
			if len(tried) != 1 || !tried[0].Works || !slices.Equal(w.dialed, []string{c.host}) {
				t.Errorf("trial = %+v, dialed %v; want downloads working, %s reached", tried, w.dialed, c.host)
			}
			if _, err := os.Stat(filepath.Join(f.in.ProjectRoot, ".env")); err == nil {
				t.Error("the trial wrote a file in the worktree")
			}
			// The download is refused: the trial says so, with the fix.
			w.down[c.host] = true
			tried = w.runner().TryPermissions(context.Background(), f.home, p, f.in.ProjectRoot)
			if len(tried) != 1 || tried[0].Works || !strings.Contains(tried[0].Text, c.host) || !strings.Contains(tried[0].Text, "prodcaptain setup --fix") {
				t.Errorf("trial with %s down = %+v; want it not working, naming the host and the fix", c.host, tried)
			}
		})
	}
}

// J1.8: hosted CI is asked of GitHub once, for the use and each platform's
// evidence; a person always works; a real device needs its tool.
func TestTryHostedCIDevicesAndPerson(t *testing.T) {
	t.Parallel()
	f := setup(t)
	path := filepath.Join(f.home, "projects", "demo.json")
	doc, _ := os.ReadFile(path)
	writeFile(t, path, strings.Replace(string(doc), `"context"`, `"github": {"repo": "o/demo", "base_branch": "main"}, "context"`, 1))
	give(t, f, "hosted_ci", "ios.hosted_ci", "android.device", "android.person")
	p, _ := profile.Load(f.home, "demo")
	w := newTrialWorld(f.userHome)
	bin := filepath.Join(f.userHome, "bin")
	writeFile(t, filepath.Join(bin, "gh"), "")
	if err := os.Chmod(filepath.Join(bin, "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.vars["PATH"] = bin
	w.vars[devices.EnvADB] = "/sdk/platform-tools/adb"
	w.tools["gh"] = "false\n"
	tried := w.runner().TryPermissions(context.Background(), f.home, p, f.in.ProjectRoot)
	var got []string
	for _, x := range tried {
		got = append(got, x.ID+"="+map[bool]string{true: "works", false: "fails"}[x.Works])
	}
	if want := []string{"hosted_ci=fails", "ios.hosted_ci=fails", "android.device=works", "android.person=works"}; !slices.Equal(got, want) {
		t.Errorf("trials = %v; want %v", got, want)
	}
	if !strings.Contains(tried[0].Text, "Actions is turned off for o/demo") {
		t.Errorf("hosted CI's trial says %q; want that Actions is off, with the fix", tried[0].Text)
	}
	if !slices.Equal(w.ran, []string{"gh api repos/o/demo/actions/permissions --jq .enabled", "adb devices"}) {
		t.Errorf("ran %v; want GitHub asked once, and adb", w.ran)
	}
}
