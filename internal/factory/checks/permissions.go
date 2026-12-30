package checks

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/devices"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/prepare"
	"prodcaptain/internal/lima"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// The project's permissions, on its first run (#332; J1.8). A setup run
// (New project or Onboard existing project) on a profile at lifecycle
// inception asks them once, at its checks.confirm step, before the checks:
// which services and infrastructure the checks may use, what may be
// downloaded into ProdCaptain's folders, and, for each mobile platform,
// where evidence can come from. Only the operator writes them: the answer
// goes to the profile, and no agent step is told of them. Each permission
// given is then tried for real, in that run; one that doesn't work is
// reported in the run and recorded as an outstanding requirement of the
// project, which `prodcaptain setup --fix` tries again. A reassessment, or
// a project set up before this, is never asked: it keeps its profile and
// gains no permission by itself.

// PermissionsKind is the kind of the form checks.confirm parks with to ask
// the project's permissions.
const PermissionsKind = "permissions"

// ActionAllow is the one action of the permissions form's answer.
const ActionAllow = "allow"

// The files of the run folder: the operator's answer, and what trying each
// permission found.
const (
	PermissionsFile = "answers/permissions.json"
	TriedFile       = "permissions-tried.json"
)

// permissionsCheck is the Check of the requirements a trial records.
const permissionsCheck = "permissions"

// PermissionChoice is one permission the form offers: its flat ID, its
// group (downloads, uses or evidence), and for evidence its platform and
// source, with what it allows in plain words.
type PermissionChoice struct {
	ID       string `json:"id"`
	Group    string `json:"group"`
	Platform string `json:"platform,omitempty"`
	Source   string `json:"source,omitempty"`
	Text     string `json:"text"`
}

// PermissionsForm is what checks.confirm parks with to ask the permissions:
// every choice, the mobile platforms found in the project, and what the
// profile allows now, which the form starts from.
type PermissionsForm struct {
	Kind      string             `json:"kind"`
	Step      string             `json:"step"`
	Choices   []PermissionChoice `json:"choices"`
	Platforms []string           `json:"platforms"`
	Allowed   []string           `json:"allowed"`
}

// PermissionsAnswer is the operator's answer: the permissions allowed, by
// flat ID, none included, and when.
type PermissionsAnswer struct {
	Step       string   `json:"step"`
	Allowed    []string `json:"allowed"`
	AnsweredAt string   `json:"answered_at"`
}

// Trial is what trying one permission found: whether it works, and what
// was tried, with the fix when it doesn't.
type Trial struct {
	ID    string `json:"id"`
	Works bool   `json:"works"`
	Text  string `json:"text"`
}

// Choices are every permission the operator can give, in order.
func Choices() []PermissionChoice {
	var out []PermissionChoice
	for _, id := range profile.PermissionIDs() {
		c := PermissionChoice{ID: id, Group: "uses", Text: profile.PermissionText(id)}
		switch platform, source, ok := strings.Cut(id, "."); {
		case id == profile.PermDownloads:
			c.Group = "downloads"
		case ok:
			c.Group, c.Platform, c.Source = "evidence", platform, source
		}
		out = append(out, c)
	}
	return out
}

// asksPermissions tells whether the run in runDir asks the project's
// permissions: a setup run on a profile at lifecycle inception.
func asksPermissions(runDir string, p *profile.Profile) (bool, error) {
	run, err := runs.ReadRun(runDir)
	if err != nil {
		return false, fmt.Errorf("read the run: %w", err)
	}
	if !isSetup(run.Workflow) {
		return false, nil
	}
	pr, err := p.Project()
	if err != nil {
		return false, err
	}
	return pr.Lifecycle == profile.LifecycleInception, nil
}

// permissionsFirst is the permissions part of checks.confirm: in a run that
// asks them, it parks at the permissions form until the answer is recorded,
// then tries each one given, once per run. park is the result to return
// when the run waits; tried is what the trial found, nil when the run asks
// nothing.
func (r Runner) permissionsFirst(ctx context.Context, in steps.Input, home string, p *profile.Profile) (park *steps.Result, tried []Trial, err error) {
	ask, err := asksPermissions(in.RunDir, p)
	if err != nil || !ask {
		return nil, nil, err
	}
	if _, ok, err := ReadPermissionsAnswer(in.RunDir); err != nil {
		return nil, nil, err
	} else if !ok {
		perm, err := p.Permissions()
		if err != nil {
			return nil, nil, err
		}
		list, err := p.Checks()
		if err != nil {
			return nil, nil, err
		}
		allowed := perm.Granted()
		if allowed == nil {
			allowed = []string{}
		}
		form := PermissionsForm{Kind: PermissionsKind, Step: in.Path, Choices: Choices(),
			Platforms: MobilePlatformsOf(in.ProjectRoot, list), Allowed: allowed}
		o := steps.Blocked("the project's permissions wait for you: what its checks may use, what may be downloaded, and where each platform's evidence can come from",
			"answer with `prodcaptain answer "+in.RunID()+` -- '{"action": "allow", "allowed": […]}'`+"`, each permission by its ID ("+
				strings.Join(profile.PermissionIDs(), ", ")+"), [] for none")
		o.ParkKind = steps.ParkForm
		return &steps.Result{Outcome: o, Output: form}, nil, nil
	}
	path := filepath.Join(in.RunDir, TriedFile)
	if data, err := os.ReadFile(path); err == nil { // #nosec G304 -- the run's own folder
		if json.Unmarshal(data, &tried) == nil {
			return nil, tried, nil
		}
	}
	tried = r.TryPermissions(ctx, home, p, in.ProjectRoot)
	if err := stateio.WriteJSONDurable(path, tried); err != nil {
		return nil, nil, err
	}
	if err := recordTrials(home, p.ID, tried); err != nil {
		return nil, nil, err
	}
	return nil, tried, nil
}

// TriedLine says, in one line, what trying the permissions found.
func TriedLine(tried []Trial) string {
	if len(tried) == 0 {
		return "No permission was given, so there was nothing to try."
	}
	var failed []string
	for _, t := range tried {
		if !t.Works {
			failed = append(failed, t.ID+": "+t.Text)
		}
	}
	if len(failed) == 0 {
		return fmt.Sprintf("Each of the %d permissions you gave was tried, and works.", len(tried))
	}
	return fmt.Sprintf("Of the %d permissions you gave, %d didn't work when tried, each now an outstanding requirement: %s.",
		len(tried), len(failed), strings.Join(failed, "; "))
}

// recordTrials replaces the project's outstanding requirements from the
// permissions with one per permission that didn't work.
func recordTrials(home, project string, tried []Trial) error {
	return updateSetup(home, project, func(f *setupFile) { f.Requirements = withTrials(f.Requirements, tried) })
}

// withTrials is list with its permissions requirements replaced by one per
// trial that failed, in place of the old ones. Each names the permission it
// tried.
func withTrials(list []Requirement, tried []Trial) []Requirement {
	kept := slices.DeleteFunc(slices.Clone(list), func(q Requirement) bool { return q.Check == permissionsCheck })
	for _, t := range tried {
		if !t.Works {
			kept = append(kept, Requirement{Text: oneSentence(t.Text, ""), Check: permissionsCheck, Permission: t.ID, Deliveries: []Delivery{}})
		}
	}
	return kept
}

// DropTrial removes the requirement a failed trial of the permission id
// recorded: the operator no longer allows it, so nothing is tried, and
// nothing is outstanding for it. A requirement recorded before trials named
// their permission is replaced on the next trial.
func DropTrial(home, project, id string) error {
	list, err := ReadRequirements(home, project)
	if err != nil {
		return err
	}
	trial := func(q Requirement) bool { return q.Check == permissionsCheck && q.Permission == id }
	if !slices.ContainsFunc(list, trial) {
		return nil
	}
	return updateSetup(home, project, func(f *setupFile) { f.Requirements = slices.DeleteFunc(f.Requirements, trial) })
}

// HostedCICheck is the Check of the requirement a run records when it would
// run GitHub-hosted CI jobs and the project doesn't allow hosted_ci.
const HostedCICheck = "hosted-ci"

// allowRe finds the permission a sentence asks the operator to allow.
var allowRe = regexp.MustCompile("setup --allow=([a-z_]+(?:\\.[a-z_]+)?)")

// AllowAsked is the permission whose `prodcaptain setup --allow=<id>` answers
// text, the sentence of a requirement or what resolves a check; "" when it
// asks for none.
func AllowAsked(text string) string {
	m := allowRe.FindStringSubmatch(text)
	if m == nil || !slices.Contains(profile.PermissionIDs(), m[1]) {
		return ""
	}
	return m[1]
}

// NeedsPermission is the refusal of what needs the permission id, which the
// project doesn't allow (J1.8): what is the one sentence of what it is, and
// the answer is `prodcaptain setup --allow=<id>`.
func NeedsPermission(id, what string) *lima.Refusal {
	return &lima.Refusal{Reason: what + ", and the project's permissions don't allow " + id,
		Next: "allow it with `prodcaptain setup --allow=" + id + "`"}
}

// simulatorOf is the evidence source a mobile check runs on for platform:
// the iOS Simulator or the Android emulator (ADR-025).
func simulatorOf(platform string) string { return platform + "." + profile.SourceSimulator }

// permissionRefusal is the refusal of check c when it needs what the
// project's permissions don't allow (J1.8): the project's VM for a runtime
// check, and for a mobile check the simulator or emulator of each of its
// platforms. nil when they allow it.
func permissionRefusal(perm profile.Permissions, c profile.Check) *lima.Refusal {
	if c.Runtime && !perm.Allows(profile.UseRuntime) {
		return NeedsPermission(profile.UseRuntime, "the check "+c.ID+" runs in the project's VM")
	}
	for _, platform := range c.Devices {
		if id := simulatorOf(platform); !perm.Allows(id) {
			return NeedsPermission(id, "the mobile check "+c.ID+" runs on "+deviceWords[platform])
		}
	}
	return nil
}

// deviceWords name the test device of each platform (ADR-025).
var deviceWords = map[string]string{profile.PlatformIOS: "the iOS Simulator", profile.PlatformAndroid: "an Android emulator"}

// ReadPermissionsAnswer reads the operator's answer to the permissions form
// of the run in runDir, if there is one.
func ReadPermissionsAnswer(runDir string) (PermissionsAnswer, bool, error) {
	var a PermissionsAnswer
	data, err := os.ReadFile(filepath.Join(runDir, PermissionsFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return a, false, nil
	}
	if err != nil {
		return a, false, err
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return a, false, fmt.Errorf("%s: %w", filepath.Join(runDir, PermissionsFile), err)
	}
	return a, true, nil
}

// PermissionsFormOf is the permissions form a park shows, if it is one.
func PermissionsFormOf(p *model.Park) (PermissionsForm, bool) {
	var f PermissionsForm
	if p == nil || p.Kind != model.ParkForm || p.Data == nil {
		return f, false
	}
	data, err := json.Marshal(p.Data)
	if err != nil || json.Unmarshal(data, &f) != nil || f.Kind != PermissionsKind {
		return PermissionsForm{}, false
	}
	return f, true
}

// WaitingPermissions tells whether the run waits at the permissions form.
func WaitingPermissions(info runs.Info) bool {
	_, ok := PermissionsFormOf(info.Park)
	return ok && info.Status == string(model.ParkForm)
}

// RecordPermissions records the operator's answer to the permissions form
// the run in runDir waits at, given as {"action": "allow", "allowed": […]}:
// it checks every ID, writes the permissions to the profile, and records
// the answer, under the run lock and only while the run still waits there,
// so a second answer is refused. An unknown permission is refused, the
// profile is unchanged, and the run keeps waiting. Starting the driver from
// the run it returns (runs.ResumeAt) is the caller's.
func RecordPermissions(home, runDir string, reply []byte) (PermissionsAnswer, string, runs.Info, error) {
	var r struct {
		Action  string   `json:"action"`
		Allowed []string `json:"allowed"`
	}
	dec := json.NewDecoder(bytes.NewReader(reply))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return PermissionsAnswer{}, "", runs.Info{}, fmt.Errorf(`the answer must be a JSON object {"action": "allow", "allowed": ["<permission>", …]}: %w`, err)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return PermissionsAnswer{}, "", runs.Info{}, errors.New("the answer must be one JSON object, with nothing after it")
	}
	if r.Action != ActionAllow {
		return PermissionsAnswer{}, "", runs.Info{}, fmt.Errorf("the permissions take the action allow, not %q", r.Action)
	}
	if r.Allowed == nil {
		return PermissionsAnswer{}, "", runs.Info{}, errors.New(`allow needs "allowed": the permissions you give, [] for none`)
	}
	perm, err := profile.PermissionsOf(r.Allowed)
	if err != nil {
		return PermissionsAnswer{}, "", runs.Info{}, err
	}
	info, err := runs.Status(runDir)
	if err != nil {
		return PermissionsAnswer{}, "", info, err
	}
	form, ok := PermissionsFormOf(info.Park)
	if !ok || info.Status != string(model.ParkForm) {
		return PermissionsAnswer{}, "", info, fmt.Errorf("%w: run %s is %s", ErrNotWaitingPermissions, info.ID, info.Status)
	}
	p, err := profile.Load(home, info.Project)
	if err != nil {
		return PermissionsAnswer{}, "", info, err
	}
	allowed := perm.Granted()
	if allowed == nil {
		allowed = []string{}
	}
	a := PermissionsAnswer{Step: form.Step, Allowed: allowed, AnsweredAt: time.Now().UTC().Format(time.RFC3339)}
	path := filepath.Join(runDir, PermissionsFile)
	info, err = runs.Record(info, func() error {
		if err := profile.SetPermissions(home, p, perm); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return stateio.WriteJSONDurable(path, a)
	})
	if err != nil {
		return PermissionsAnswer{}, "", info, err
	}
	return a, path, info, nil
}

// ErrNotWaitingPermissions refuses an answer for a run that doesn't wait at
// the permissions form.
var ErrNotWaitingPermissions = errors.New("the run is not waiting at its permissions")

// MobilePlatformsOf are the mobile platforms the project has, in
// profile.Platforms order: those its checks use, and those its folder
// shows, at its root or one folder down: an ios or android folder, an Xcode
// project, a Podfile, an Android Gradle build, or an Expo app, which has
// both.
func MobilePlatformsOf(worktree string, list []profile.Check) []string {
	found := map[string]bool{}
	for _, platform := range profile.MobilePlatforms(list) {
		found[platform] = true
	}
	dirs := []string{worktree}
	if entries, err := os.ReadDir(worktree); err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "node_modules" {
				dirs = append(dirs, filepath.Join(worktree, e.Name()))
			}
		}
	}
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			switch {
			case e.IsDir() && name == "ios", strings.HasSuffix(name, ".xcodeproj"), strings.HasSuffix(name, ".xcworkspace"), name == "Podfile":
				found[profile.PlatformIOS] = true
			case e.IsDir() && name == "android":
				found[profile.PlatformAndroid] = true
			case name == "build.gradle" || name == "build.gradle.kts":
				if data, err := os.ReadFile(filepath.Join(d, name)); err == nil && bytes.Contains(data, []byte("com.android")) { // #nosec G304 -- the project's own file
					found[profile.PlatformAndroid] = true
				}
			case name == "app.json":
				if data, err := os.ReadFile(filepath.Join(d, name)); err == nil && bytes.Contains(data, []byte(`"expo"`)) { // #nosec G304 -- the project's own file
					found[profile.PlatformIOS], found[profile.PlatformAndroid] = true, true
				}
			}
		}
	}
	out := []string{}
	for _, platform := range profile.Platforms {
		if found[platform] {
			out = append(out, platform)
		}
	}
	return out
}

// downloadHosts are the hosts each kind of preparation step downloads from,
// by the prefix of its ID.
var downloadHosts = []struct{ prefix, host string }{
	{"go-mod-", "proxy.golang.org"},
	{"node-", "registry.npmjs.org"},
	{"gradle-", "services.gradle.org"},
	{"pods-", "cdn.cocoapods.org"},
	{"uv-", "pypi.org"},
	{"poetry-", "pypi.org"},
}

// trialTimeout bounds each command or connection a trial makes.
const trialTimeout = 30 * time.Second

// dial reaches host's HTTPS port: r.Dial, else a TLS connection.
func (r Runner) dial(ctx context.Context, host string) error {
	if r.Dial != nil {
		return r.Dial(ctx, host)
	}
	ctx, cancel := context.WithTimeout(ctx, trialTimeout)
	defer cancel()
	d := tls.Dialer{NetDialer: &net.Dialer{}, Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
	if err != nil {
		return err
	}
	return conn.Close()
}

// output runs a tool and gives its output: r.Output, else the tool itself.
func (r Runner) output(ctx context.Context, name string, args ...string) ([]byte, error) {
	if r.Output != nil {
		return r.Output(ctx, name, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, trialTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- a device, Lima or gh tool, with fixed arguments
	cmd.WaitDelay = 5 * time.Second
	return cmd.CombinedOutput()
}

// lookPath finds name on the PATH of the runner's environment.
func (r Runner) lookPath(name string) string {
	for _, dir := range filepath.SplitList(r.getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// lastOf is the last non-blank line of a tool's output.
func lastOf(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// orText is s, or otherwise when s is blank.
func orText(s, otherwise string) string {
	if strings.TrimSpace(s) == "" {
		return otherwise
	}
	return s
}

var limaVersionRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

// TryPermissions tries, for real, each permission the project's profile
// gives (J1.8), in order, and says what each found. It never installs
// anything: a tool that is missing (Lima, Xcode, the Android SDK, gh) makes
// its permission not work, with the fix.
func (r Runner) TryPermissions(ctx context.Context, home string, p *profile.Profile, worktree string) []Trial {
	perm, err := p.Permissions()
	if err != nil {
		return []Trial{{ID: "permissions", Text: "the profile's permissions can't be read: " + err.Error()}}
	}
	tried := []Trial{}
	// Hosted CI is tried once, for the use and every platform's evidence.
	var hosted *Trial
	tools := devices.Find(r.getenv)
	for _, id := range perm.Granted() {
		var t Trial
		switch platform, source, _ := strings.Cut(id, "."); {
		case id == profile.PermDownloads:
			t = r.tryDownloads(ctx, worktree)
		case id == profile.UseRuntime:
			t = r.tryRuntime(ctx)
		case id == profile.UseHostedCI || source == profile.SourceHostedCI:
			if hosted == nil {
				h := r.tryHostedCI(ctx, p)
				hosted = &h
			}
			t = *hosted
		case source == profile.SourceSimulator:
			t = r.trySimulator(ctx, tools, platform)
		case source == profile.SourceDevice:
			t = r.tryDevice(ctx, tools, platform)
		case source == profile.SourcePerson:
			t = Trial{Works: true, Text: "nothing to try: a person records the outcome of each criterion no check confirms, with Record outcomes"}
		}
		t.ID = id
		tried = append(tried, t)
	}
	return tried
}

// tryDownloads reaches each host the project's preparation downloads from.
func (r Runner) tryDownloads(ctx context.Context, worktree string) Trial {
	// Only the hosts matter here: every generated path counts as ignored, so
	// each download step is planned, except the local environment file, so
	// that none is written.
	plan, err := prepare.Detect(worktree, prepare.Options{
		LookPath: func(string) (string, error) { return "", nil },
		Ignored:  func(rel string) bool { return rel != ".env" },
	})
	if err != nil {
		return Trial{Text: "the project's preparation can't be worked out: " + err.Error()}
	}
	var hosts, cmds []string
	for _, s := range plan.Steps {
		if !s.Download {
			continue
		}
		for _, h := range downloadHosts {
			if strings.HasPrefix(s.ID, h.prefix) && !slices.Contains(hosts, h.host) {
				hosts, cmds = append(hosts, h.host), append(cmds, s.Command)
			}
		}
	}
	if len(hosts) == 0 {
		return Trial{Works: true, Text: "nothing to download yet: the project's files name no download; a run downloads what they name once they do"}
	}
	for i, host := range hosts {
		if err := r.dial(ctx, host); err != nil {
			return Trial{Text: fmt.Sprintf("ProdCaptain couldn't reach %s, where `%s` downloads from (%v); check this Mac's network and proxy, then run `prodcaptain setup --fix`", host, cmds[i], err)}
		}
	}
	return Trial{Works: true, Text: "reached " + strings.Join(hosts, ", ") + ", where the project's preparation downloads from"}
}

// tryRuntime runs the Lima a project's VM needs, at its minimum version.
func (r Runner) tryRuntime(ctx context.Context) Trial {
	limactl, err := lima.Find(r.getenv)
	if err != nil {
		return Trial{Text: fmt.Sprintf("Lima, which the project's VM runs on, is not installed, and ProdCaptain never installs it; %s", lima.InstallFix)}
	}
	out, err := r.output(ctx, limactl, "--version")
	version := limaVersionRe.FindString(string(out))
	switch {
	case err != nil:
		return Trial{Text: fmt.Sprintf("limactl --version failed (%s); %s", lastOf(out), lima.InstallFix)}
	case !lima.AtLeast(version, agentcli.MinLimaVersion):
		return Trial{Text: fmt.Sprintf("the installed Lima %s is older than %s, the oldest the project's VM runs on; %s", orText(version, "of no version"), agentcli.MinLimaVersion, lima.InstallFix)}
	}
	return Trial{Works: true, Text: "Lima " + version + " runs; the project's VM is created when a run first needs it"}
}

// tryHostedCI asks GitHub whether Actions runs on the project's repository,
// with the account gh is signed in to.
func (r Runner) tryHostedCI(ctx context.Context, p *profile.Profile) Trial {
	repo, _, err := p.GitHub()
	if err != nil || repo == "" {
		return Trial{Text: "the profile names no GitHub repository for hosted CI to run on; set github.repo in the profile"}
	}
	gh := r.lookPath("gh")
	if gh == "" {
		return Trial{Text: "gh is not installed, and ProdCaptain never installs it; install it from https://cli.github.com, sign in with gh auth login, then run `prodcaptain setup --fix`"}
	}
	out, err := r.output(ctx, gh, "api", "repos/"+repo+"/actions/permissions", "--jq", ".enabled")
	switch {
	case err != nil:
		return Trial{Text: fmt.Sprintf("GitHub didn't say whether Actions runs on %s (%s); check gh auth status, then run `prodcaptain setup --fix`", repo, lastOf(out))}
	case strings.TrimSpace(string(out)) != "true":
		return Trial{Text: fmt.Sprintf("GitHub Actions is turned off for %s; turn it on in the repository's Settings, Actions, then run `prodcaptain setup --fix`", repo)}
	}
	return Trial{Works: true, Text: "GitHub Actions runs on " + repo}
}

// trySimulator asks the Mac's simulator tools for an iOS runtime, or the
// Android emulator for an AVD.
func (r Runner) trySimulator(ctx context.Context, tools devices.Tools, platform string) Trial {
	if platform == profile.PlatformAndroid {
		if tools.Emulator == "" {
			return Trial{Text: "the Android emulator is not installed, and ProdCaptain never installs it; " + devices.AndroidFix}
		}
		out, err := r.output(ctx, tools.Emulator, "-list-avds")
		if err != nil {
			return Trial{Text: fmt.Sprintf("emulator -list-avds failed (%s); %s", lastOf(out), devices.AndroidFix)}
		}
		if avds := strings.Fields(string(out)); len(avds) > 0 {
			return Trial{Works: true, Text: "the Android emulator runs, with the AVD " + strings.Join(avds, ", ")}
		}
		return Trial{Text: "the Android emulator has no AVD; make one in Android Studio's Device Manager, then run `prodcaptain setup --fix`"}
	}
	if tools.Xcrun == "" {
		return Trial{Text: "Xcode's simulator tools are not installed, and ProdCaptain never installs them; " + devices.XcodeFix}
	}
	out, err := r.output(ctx, tools.Xcrun, "simctl", "list", "-j", "runtimes")
	if err != nil {
		return Trial{Text: fmt.Sprintf("xcrun simctl list runtimes failed (%s); %s", lastOf(out), devices.XcodeFix)}
	}
	var list struct {
		Runtimes []struct {
			Name        string `json:"name"`
			Identifier  string `json:"identifier"`
			IsAvailable bool   `json:"isAvailable"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return Trial{Text: "xcrun simctl list runtimes gave no list; " + devices.XcodeFix}
	}
	for _, rt := range list.Runtimes {
		if rt.IsAvailable && strings.Contains(rt.Identifier, "iOS") {
			return Trial{Works: true, Text: "the iOS Simulator runs, with " + orText(rt.Name, rt.Identifier)}
		}
	}
	return Trial{Text: "the iOS Simulator has no iOS runtime available; add one in Xcode's Settings, Components, then run `prodcaptain setup --fix`"}
}

// tryDevice runs the tool that reaches a real device.
func (r Runner) tryDevice(ctx context.Context, tools devices.Tools, platform string) Trial {
	exe, args, fix, name := tools.Xcrun, []string{"devicectl", "list", "devices"}, devices.XcodeFix, "xcrun devicectl"
	if platform == profile.PlatformAndroid {
		exe, args, fix, name = tools.ADB, []string{"devices"}, devices.AndroidFix, "adb"
	}
	if exe == "" {
		return Trial{Text: name + ", which reaches a real device, is not installed, and ProdCaptain never installs it; " + fix}
	}
	if out, err := r.output(ctx, exe, args...); err != nil {
		return Trial{Text: fmt.Sprintf("%s failed (%s); %s", name, lastOf(out), fix)}
	}
	return Trial{Works: true, Text: name + " runs; connect the device when a run needs it"}
}
