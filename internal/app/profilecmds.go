package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/publish"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/schema"
)

const (
	profileUsage = "usage: prodcaptain profile import <earlier-profile.json> [--network <id,...>] [--json], prodcaptain profile show [<id>] [--json], " +
		addCheckUsage + ", " + addTaskUsage + ", " + runtimeUsage + ", or " + profileSetUsage
	addCheckUsage   = "prodcaptain profile add-check <id> [<profile>] --command=<command> [--timeout=<seconds>] [--optional] [--network] [--skips=go-test-json] [--runtime] [--setup=<task,...>] [--artifacts=<path,...>] [--devices=<ios,android>] [--for=<run>] [--json]"
	profileSetUsage = "prodcaptain profile set <key> [--profile=<id>] [--] <value> [--json], where the key is roles.<role>.<cli|model|effort|label>, budgets.<name>, ci.mode (hosted|local) or github.project <owner>/<number>, or github.project.<owner|number|status> for one field of an existing Project, and an empty value removes it"
	configUsage     = "usage: prodcaptain config get [<key>] [--json], or prodcaptain config set <key> [--] <value> [--json]; a key is roles.<role>.<cli|model|effort|label>, budgets.<name>, ci.mode (hosted|local) or models.<claude|codex>.<id>.<label|efforts|family>"
)

// profileError gives an error of the profile package its kind. A fault in a
// document lists each path in the detail. A file that can't be read or written
// stays an internal error.
func profileError(err error) error {
	var faults schema.Errors
	var file *fs.PathError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &faults):
		return &Error{Kind: KindInvalidInput, Message: err.Error(), Detail: faults}
	case errors.Is(err, fs.ErrExist):
		return &Error{Kind: KindProfileExists, Message: err.Error()}
	case errors.Is(err, fs.ErrNotExist):
		return &Error{Kind: KindProfileNotFound, Message: err.Error(), Next: "prodcaptain profile import <earlier-profile.json>"}
	case errors.As(err, &file):
		return err
	default:
		return errf(KindInvalidInput, "%v", err)
	}
}

// profile runs `prodcaptain profile import`, `prodcaptain profile show`,
// `prodcaptain profile add-check` and `prodcaptain profile set`.
func (a *app) profile(args []string) (any, error) {
	for _, s := range args {
		if s == "add-check" {
			return a.profileAddCheck(args)
		}
		if s == "add-task" {
			return a.profileAddTask(args)
		}
		if s == "runtime" {
			return a.profileRuntime(args)
		}
		if s == "devices" {
			return a.profileDevices(args)
		}
		if s == "set" {
			return a.profileSet(args)
		}
		if !strings.HasPrefix(s, "-") {
			break
		}
	}
	var words, network []string
	for i := 0; i < len(args); i++ {
		s := args[i]
		ids, isNetwork := strings.CutPrefix(s, "--network=")
		switch {
		case s == "--json":
		case s == "--network" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-"):
			i++
			ids, isNetwork = args[i], true
		case !isNetwork && strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "%s", profileUsage)
		case !isNetwork:
			words = append(words, s)
		}
		if isNetwork {
			network = append(network, strings.Split(ids, ",")...)
		}
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	switch {
	case len(words) == 2 && words[0] == "import":
		return a.profileImport(home, words[1], network)
	case len(words) > 0 && len(words) <= 2 && words[0] == "show" && network == nil:
		return a.profileShow(home, words[1:])
	}
	return nil, errf(KindInvalidInput, "%s", profileUsage)
}

func (a *app) profileImport(home, file string, network []string) (any, error) {
	data, err := os.ReadFile(a.path(file))
	if err != nil {
		return nil, errf(KindInvalidInput, "the profile to import: %v", err)
	}
	r, err := profile.Import(home, data, network)
	if err != nil {
		return nil, profileError(err)
	}
	a.text("imported profile %s to %s", r.ID, r.Path)
	for _, c := range r.Changes {
		if c.To != "" {
			a.text("  %s %s into %s", c.Action, c.Key, c.To)
		} else {
			a.text("  %s %s", c.Action, c.Key)
		}
		if c.Note != "" {
			a.text("    %s", c.Note)
		}
	}
	if len(r.Network) > 0 {
		a.text("  checks that may use the network: %s", strings.Join(r.Network, ", "))
	}
	return r, nil
}

// profileShow shows the profile with the given id, else the one of the current
// checkout, with the roles and budgets a run of it would start with.
func (a *app) profileShow(home string, id []string) (any, error) {
	var p *profile.Profile
	var err error
	if len(id) == 1 {
		p, err = profile.Load(home, id[0])
	} else {
		top, gitErr := profile.Toplevel(a.env.dir)
		if gitErr != nil {
			return nil, errf(KindInvalidInput, "the current folder is not in a git checkout: name a profile with prodcaptain profile show <id>")
		}
		p, err = profile.ForWorktree(home, top)
	}
	if err != nil {
		return nil, profileError(err)
	}
	settings, err := profile.LoadSettings(home)
	if err != nil {
		return nil, profileError(err)
	}
	effective, err := profile.Resolve(profile.Layer{}, p.Layer, settings)
	if err != nil {
		return nil, profileError(err)
	}
	a.text("%s\n%s\n", p.Path, strings.TrimSpace(string(p.Doc)))
	a.text("with your settings and the built-in defaults:")
	a.layer(effective)
	return struct {
		Path      string          `json:"path"`
		Profile   json.RawMessage `json:"profile"`
		Effective profile.Layer   `json:"effective"`
	}{p.Path, p.Doc, effective}, nil
}

// configView is `prodcaptain config get` with no key: every setting as it
// applies to every project, and the accounts, each with the sign-in it
// allows (ADR-006). Config in the extension draws it.
type configView struct {
	profile.Layer
	// Keys are the keys config set takes for roles and budgets; a model's
	// key is models.<provider>.<id>.<field>, from Providers and ModelFields.
	Keys        []string        `json:"keys"`
	Providers   []string        `json:"providers"`
	ModelFields []string        `json:"model_fields"`
	Accounts    []configAccount `json:"accounts"`
	// Project is the open folder's project, whose values win over these
	// (#272). It is absent when the folder has no profile, and NoProject
	// says why.
	Project   *configProject `json:"project,omitempty"`
	NoProject string         `json:"no_project,omitempty"`
	// LocalCI is the CI setup of every project whose next run pins Local
	// CI, read now, so Settings shows each as ready or not (#81); empty when
	// none does. LocalCINotice is what the operator is told before turning
	// Local CI on.
	LocalCI       []doctor.CISetup `json:"local_ci"`
	LocalCINotice string           `json:"local_ci_notice"`
}

// configProject is what the next run of the open folder's project pins, as a
// run resolves it (profile.Explain): each key of Keys with its value and the
// layer it comes from. `profile set` changes the project's own values.
type configProject struct {
	ID     string                 `json:"id"`
	Path   string                 `json:"path"`
	Values map[string]configValue `json:"values"`
	// ModelLists are the providers the profile lists its own models for:
	// they replace the settings' lists for this project, and only an edit
	// of the profile changes them.
	ModelLists []string `json:"model_lists"`
	// Problem is why a run of the project is refused with these values.
	Problem string `json:"problem,omitempty"`
}

// configValue is one value a run pins: nil when no layer sets it, so the
// CLI's own default applies, and its source, profile.FromProject,
// FromSettings or FromDefault.
type configValue struct {
	Value  any    `json:"value"`
	Source string `json:"source"`
}

// configProject is the open folder's project for Settings, or why there is
// none.
func (a *app) configProject(home string, settings profile.Layer) (*configProject, string) {
	top, err := profile.Toplevel(a.env.dir)
	if err != nil {
		return nil, "The open folder is not in a git checkout, so only your settings for all projects show here. Open a project's folder to see and change its own values."
	}
	p, err := profile.ForWorktree(home, top)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "No profile names the open folder, " + top + ", so only your settings for all projects show here. Set the project up from Home to give it its own values."
	case err != nil:
		return nil, "The open folder's profile can't be read, so only your settings for all projects show here: " + err.Error()
	}
	merged, sources, err := profile.Explain(p.Layer, settings)
	out := &configProject{ID: p.ID, Path: p.Path, Values: map[string]configValue{}, ModelLists: slices.Sorted(maps.Keys(p.Models))}
	if out.ModelLists == nil {
		out.ModelLists = []string{}
	}
	for _, key := range profile.Keys() {
		value, _ := merged.Get(key)
		out.Values[key] = configValue{Value: value, Source: sources[key]}
	}
	if err != nil {
		out.Problem = "A run of " + p.ID + " is refused with these values: " + err.Error()
	}
	return out, ""
}

// projectText prints the values the open folder's project sets itself, or
// why there is no project.
func (a *app) projectText(p *configProject, none string) {
	if p == nil {
		a.text("%s", none)
		return
	}
	a.text("this project, %s (%s), sets for its runs, over your settings:", p.ID, p.Path)
	for _, key := range profile.Keys() {
		if v := p.Values[key]; v.Source == profile.FromProject {
			a.setting("  "+key, v.Value)
		}
	}
	for _, provider := range p.ModelLists {
		a.text("  its own %s model list, which replaces yours: edit it in %s", provider, p.Path)
	}
	if p.Problem != "" {
		a.text("%s", p.Problem)
	}
}

// projectSetting is `prodcaptain profile set`'s result: the profile, the key,
// the project's own value, nil once removed, and what its next run pins,
// with where that comes from.
type projectSetting struct {
	Profile string `json:"profile"`
	Path    string `json:"path"`
	Key     string `json:"key"`
	Own     any    `json:"own"`
	Value   any    `json:"value"`
	Source  string `json:"source"`
	// CI is, for ci.mode, the project's CI setup for the mode its next run
	// now pins, read at once (#81).
	CI *ciReport `json:"ci,omitempty"`
}

// profileSet runs `prodcaptain profile set` (#272): it sets one role field or
// budget of the profile named by --profile, else the current checkout's, or
// with an empty value removes it, so the user settings or the default apply
// again. It is checked as `config set` checks a setting, and a refusal
// changes nothing. Arguments after "--" are taken as given.
func (a *app) profileSet(args []string) (any, error) {
	var values []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, values = args[:i], args[i+1:]
	}
	var words []string
	var id string
	named := false
	for i := 0; i < len(args); i++ {
		s := args[i]
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "--profile="):
			id, named = strings.TrimPrefix(s, "--profile="), true
		case s == "--profile" && i+1 < len(args):
			i++
			id, named = args[i], true
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "profile set does not take %s\nusage: %s", s, profileSetUsage)
		default:
			words = append(words, s)
		}
	}
	words = append(words, values...)
	if len(words) != 3 || words[0] != "set" {
		return nil, errf(KindInvalidInput, "usage: %s", profileSetUsage)
	}
	key, value := words[1], words[2]
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	var p *profile.Profile
	if named {
		p, err = profile.Load(home, id)
	} else {
		top, gitErr := profile.Toplevel(a.env.dir)
		if gitErr != nil {
			return nil, errf(KindInvalidInput, "the current folder is not in a git checkout: name the profile with --profile=<id>\nusage: %s", profileSetUsage)
		}
		p, err = profile.ForWorktree(home, top)
	}
	if err != nil {
		return nil, profileError(err)
	}
	if key == profile.CIModeKey {
		if err := a.noticeFirst(home, value, true); err != nil {
			return nil, err
		}
	}
	if err := profile.SetProject(home, p, key, value); err != nil {
		return nil, profileError(err)
	}
	if key == profile.GitHubProjectKey || strings.HasPrefix(key, profile.GitHubProjectKey+".") {
		// The Project is the profile's own: no settings layer holds it.
		owner, number, status, _ := p.GitHubProject()
		var own any
		switch key {
		case profile.GitHubProjectKey:
			if owner != "" && number > 0 {
				own = fmt.Sprintf("%s/%d", owner, number)
			}
		case profile.GitHubProjectKey + ".owner":
			own = owner
		case profile.GitHubProjectKey + ".number":
			own = number
		case profile.GitHubProjectKey + ".status":
			own = status
		}
		if own == "" || own == 0 {
			own = nil
		}
		out := projectSetting{Profile: p.ID, Path: p.Path, Key: key, Source: profile.FromProject, Own: own, Value: own}
		switch {
		case owner == "" || number < 1:
			a.text("%s is not set in %s: publication places no issue on a Project unless a plan names one", key, p.Path)
		case own == nil:
			a.text("%s is not set in %s: the Project %d of %s stays, and its Status defaults to %s", key, p.Path, number, owner, publish.DefaultStatus)
		default:
			a.text("%s = %v in %s: the issues of %s go to Project %d of %s with Status %s, for each plan that names no Project of its own", key, own, p.Path, p.ID, number, owner, cmp.Or(status, publish.DefaultStatus))
		}
		return out, nil
	}
	settings, err := profile.LoadSettings(home)
	if err != nil {
		return nil, profileError(err)
	}
	merged, sources, _ := profile.Explain(p.Layer, settings)
	out := projectSetting{Profile: p.ID, Path: p.Path, Key: key, Source: sources[key]}
	out.Own, _ = p.Layer.Get(key)
	out.Value, _ = merged.Get(key)
	if out.Own == nil {
		a.text("%s is not set in %s: the next run of %s takes it from %s", key, p.Path, p.ID, sourceWords[out.Source])
	} else {
		a.text("%s = %v in %s: the next run of %s takes it from this project", key, out.Own, p.Path, p.ID)
	}
	if out.Source != profile.FromProject {
		a.setting("  "+key, out.Value)
	}
	if key == profile.CIModeKey {
		if out.CI, err = a.chosenCI(home, p); err != nil {
			return nil, err
		}
		a.reportText(out.CI, false)
	}
	return out, nil
}

// sourceWords are the layers a run's value comes from, as people read them.
var sourceWords = map[string]string{
	profile.FromProject:  "this project",
	profile.FromSettings: "your settings",
	profile.FromDefault:  "the default",
}

// configAccount is one account of the registry. Its sign-in status is not
// asked here, as that runs each CLI: `account status` asks it.
type configAccount struct {
	accounts.Account
	// Refused is why no command runs this account's CLI (P31).
	Refused string   `json:"refused,omitempty"`
	Actions []action `json:"actions"`
}

// config runs `prodcaptain config get` and `prodcaptain config set`. get shows each
// setting as it applies to every project: what is set, else the default.
// Arguments after "--" are taken as given, so a value can start with "-".
func (a *app) config(args []string) (any, error) {
	var values []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, values = args[:i], args[i+1:]
	}
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	args = append(args, values...)
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	set := len(args) == 3 && args[0] == "set"
	get := len(args) > 0 && len(args) <= 2 && args[0] == "get"
	if !set && !get {
		return nil, errf(KindInvalidInput, "%s", configUsage)
	}
	if set {
		if args[1] == profile.CIModeKey {
			if err := a.noticeFirst(home, args[2], false); err != nil {
				return nil, err
			}
		}
		if err := profile.Set(home, args[1], args[2]); err != nil {
			return nil, profileError(err)
		}
	}
	settings, err := profile.LoadSettings(home)
	if err != nil {
		return nil, profileError(err)
	}
	effective, err := profile.Resolve(profile.Layer{}, profile.Layer{}, settings)
	if err != nil {
		return nil, profileError(err)
	}
	if len(args) == 1 {
		all, err := accounts.Load(home)
		if err != nil {
			return nil, profileError(err)
		}
		v := configView{Layer: effective, Keys: profile.Keys(), Providers: schema.Providers, ModelFields: schema.ModelFields,
			Accounts: make([]configAccount, 0, len(all))}
		for _, acct := range all {
			c := configAccount{Account: acct, Actions: []action{}}
			if refused := a.unqualified(acct.Provider, acct.N); refused != nil {
				c.Refused = refused.Message
			} else {
				c.Actions = append(c.Actions, action{ID: "login", Argv: []string{"account", "login", acct.Provider, strconv.Itoa(acct.N)}})
			}
			v.Accounts = append(v.Accounts, c)
		}
		v.Project, v.NoProject = a.configProject(home, settings)
		v.LocalCI, v.LocalCINotice = a.localSetups(home, settings), doctor.LocalCINotice
		a.layer(effective)
		for _, c := range v.Accounts {
			if c.Refused != "" {
				a.text("account %s %d: refused: %s", c.Provider, c.N, c.Refused)
			} else {
				a.text("account %s %d: %s billing; sign in with: prodcaptain account login %s %d", c.Provider, c.N, c.Billing, c.Provider, c.N)
			}
		}
		a.projectText(v.Project, v.NoProject)
		for _, setup := range v.LocalCI {
			a.setupText(setup)
		}
		return v, nil
	}
	value, err := effective.Get(args[1])
	if err != nil {
		return nil, profileError(err)
	}
	a.setting(args[1], value)
	out := map[string]any{"key": args[1], "value": value}
	if set && args[1] == profile.CIModeKey {
		// Every project that takes the mode from the settings, named, with
		// its setup read at once (#81).
		report, err := a.chosenCI(home, nil)
		if err != nil {
			return nil, err
		}
		a.reportText(report, true)
		out["ci"] = report
	}
	return out, nil
}

// layer prints every setting of l, then each provider's listed models.
func (a *app) layer(l profile.Layer) {
	for _, key := range profile.Keys() {
		if value, _ := l.Get(key); value != nil {
			a.setting(key, value)
		}
	}
	for _, provider := range slices.Sorted(maps.Keys(l.Models)) {
		for _, m := range l.Models[provider] {
			a.setting("models."+provider+"."+m.ID, m)
		}
	}
}

func (a *app) setting(key string, value any) {
	switch v := value.(type) {
	case nil:
		a.text("%s is not set", key)
	case profile.Model:
		a.text("%s = %s", key, modelText(v))
	case []profile.Model:
		for _, m := range v {
			a.text("%s.%s = %s", key, m.ID, modelText(m))
		}
	case []string:
		a.text("%s = %s", key, strings.Join(v, ","))
	default:
		a.text("%s = %v", key, value)
	}
}

// modelText is a listed model's fields that are set, as people read them.
func modelText(m profile.Model) string {
	var parts []string
	if m.Label != "" {
		parts = append(parts, "label "+strconv.Quote(m.Label))
	}
	if len(m.Efforts) > 0 {
		parts = append(parts, "efforts "+strings.Join(m.Efforts, ","))
	}
	if m.Family != "" {
		parts = append(parts, "family "+m.Family)
	}
	if len(parts) == 0 {
		return "listed"
	}
	return strings.Join(parts, "; ")
}

const dismissUsage = "usage: prodcaptain dismiss newer-release <key> [--json], with the key Home's newer_release_dismiss action gives"

// dismiss runs `prodcaptain dismiss newer-release <key>`: Home stops showing the
// newer-release warning with that key, until its words change (SEC-2).
func (a *app) dismiss(args []string) (any, error) {
	var words []string
	for _, s := range args {
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "%s", dismissUsage)
		default:
			words = append(words, s)
		}
	}
	if len(words) != 2 || words[0] != "newer-release" || !doctor.IsNoticeKey(words[1]) {
		return nil, errf(KindInvalidInput, "%s", dismissUsage)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	if err := doctor.DismissNewerRelease(home, words[1]); err != nil {
		return nil, err
	}
	a.text("Home no longer shows this newer-release warning; doctor and every run start still give it")
	return map[string]string{"dismissed": "newer_release", "key": words[1]}, nil
}

// checkAdded is `prodcaptain profile add-check`'s result: the profile, the check
// as it holds it, whether it was added (false when the profile already held
// it), and, with --for, the run and whether it continued.
type checkAdded struct {
	Profile   string        `json:"profile"`
	Check     profile.Check `json:"check"`
	Added     bool          `json:"added"`
	For       string        `json:"for,omitempty"`
	Continued bool          `json:"continued"`
	Run       *runs.Info    `json:"run,omitempty"`
	Line      string        `json:"line"`
}

// flagBool reads an on-off flag given as --name or --name=<true|false>.
func flagBool(s, name string) (value, ok bool, err error) {
	switch {
	case s == "--"+name:
		return true, true, nil
	case strings.HasPrefix(s, "--"+name+"="):
		v, err := strconv.ParseBool(strings.TrimPrefix(s, "--"+name+"="))
		if err != nil {
			return false, true, errf(KindInvalidInput, "--%s takes true or false, not %q\nusage: %s", name, strings.TrimPrefix(s, "--"+name+"="), addCheckUsage)
		}
		return v, true, nil
	}
	return false, false, nil
}

// profileAddCheck runs `prodcaptain profile add-check` (J1.4, #198): it adds one
// check to the profile, by default the current checkout's, required unless
// --optional. It only adds: the same check again changes nothing, and an
// invalid check, or an ID the profile holds with other values, is refused
// with its fix, the file unchanged. With --for, it then resumes that run,
// when it is still blocked because no check is required: the check is saved
// first, so it stays when the run can't continue.
func (a *app) profileAddCheck(args []string) (any, error) {
	var words []string
	c := profile.Check{Required: true, TimeoutS: profile.DefaultTimeoutS}
	var forRun string
	var hasCommand bool
	for i := 0; i < len(args); i++ {
		s := args[i]
		if v, ok, err := flagBool(s, "optional"); ok {
			if err != nil {
				return nil, err
			}
			c.Required = !v
			continue
		}
		if v, ok, err := flagBool(s, "network"); ok {
			if err != nil {
				return nil, err
			}
			c.Network = v
			continue
		}
		if v, ok, err := flagBool(s, "runtime"); ok {
			if err != nil {
				return nil, err
			}
			c.Runtime = v
			continue
		}
		if v, ok := strings.CutPrefix(s, "--setup="); ok {
			c.Setup = splitList(v)
			continue
		}
		if v, ok := strings.CutPrefix(s, "--artifacts="); ok {
			c.Artifacts = splitList(v)
			continue
		}
		if v, ok := strings.CutPrefix(s, "--devices="); ok {
			c.Devices = splitList(v)
			continue
		}
		if v, ok := strings.CutPrefix(s, "--skips="); ok {
			c.Skips = strings.TrimSpace(v)
			continue
		}
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "--command="):
			c.Command, hasCommand = strings.TrimPrefix(s, "--command="), true
		case s == "--command" && i+1 < len(args):
			i++
			c.Command, hasCommand = args[i], true
		case strings.HasPrefix(s, "--timeout="), s == "--timeout" && i+1 < len(args):
			v := strings.TrimPrefix(s, "--timeout=")
			if s == "--timeout" {
				i++
				v = args[i]
			}
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, errf(KindInvalidInput, "--timeout takes a whole number of seconds, not %q\nusage: %s", v, addCheckUsage)
			}
			c.TimeoutS = n
		case strings.HasPrefix(s, "--for="):
			forRun = strings.TrimPrefix(s, "--for=")
		case s == "--for" && i+1 < len(args):
			i++
			forRun = args[i]
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "add-check does not take %s\nusage: %s", s, addCheckUsage)
		default:
			words = append(words, s)
		}
	}
	if len(words) < 2 || len(words) > 3 || words[0] != "add-check" {
		return nil, errf(KindInvalidInput, "add-check takes the check's ID, and optionally the profile's\nusage: %s", addCheckUsage)
	}
	if !hasCommand {
		return nil, &Error{Kind: KindInvalidInput, Message: "add-check needs the check's command", Next: "give it with --command=<command>, exactly as you would type it in the project's folder"}
	}
	c.ID = words[1]
	if err := profile.ValidateCheck(c); err != nil {
		return nil, checkRefused(err)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	var p *profile.Profile
	if len(words) == 3 {
		p, err = profile.Load(home, words[2])
	} else {
		top, gitErr := profile.Toplevel(a.env.dir)
		if gitErr != nil {
			return nil, errf(KindInvalidInput, "the current folder is not in a git checkout: name the profile with %s", addCheckUsage)
		}
		p, err = profile.ForWorktree(home, top)
	}
	if err != nil {
		return nil, profileError(err)
	}
	// The run is checked first: a run of another project is refused
	// before anything is written.
	var runDir string
	if forRun != "" {
		if runDir, err = a.runDir(forRun); err != nil {
			return nil, err
		}
		info, err := runs.Status(runDir)
		if err != nil {
			return nil, runError(err, forRun)
		}
		if info.Project != p.ID {
			return nil, &Error{Kind: KindInvalidInput, Message: "run " + forRun + " is a run of " + info.Project + ", not of " + p.ID,
				Next: "add the check to " + info.Project + "'s profile: " + addCheckUsage}
		}
	}
	added, err := profile.AddChecks(home, p, []profile.Check{c})
	if err != nil {
		return nil, checkRefused(err)
	}
	out := checkAdded{Profile: p.Path, Check: c, Added: len(added) == 1, For: forRun}
	out.Line = "The profile " + p.Path + " holds the check " + c.ID + "."
	if !out.Added {
		out.Line = "The profile " + p.Path + " already holds the check " + c.ID + ": nothing changed."
	}
	a.text("%s", out.Line)
	if forRun == "" {
		return out, nil
	}
	info, err := runs.Status(runDir)
	if err != nil {
		return nil, runError(err, forRun)
	}
	if info.Status != string(model.ParkBlocked) || !checks.NeedsCheck(info.Park) {
		out.Run = &info
		out.Line += fmt.Sprintf(" Run %s is %s, no longer blocked because no check is required, so nothing more was needed.", forRun, info.Status)
		a.text("run %s is %s, not blocked on its checks: nothing more to do", forRun, info.Status)
		return out, nil
	}
	after, err := runs.Resume(runDir, runs.LaunchOptions{Out: a.errOut, Asking: a.asking()})
	if err != nil {
		e := toError(runError(err, forRun))
		e.Message = "the check " + c.ID + " is saved in " + p.Path + ", but run " + forRun + " could not continue: " + e.Message
		return nil, e
	}
	out.Run, out.Continued = &after, true
	out.Line += " Run " + forRun + " continues: it runs its preflight again, with the profile as it is now."
	a.report(after)
	return out, nil
}

// checkRefused gives a refused check its kind, its message and its fix.
func checkRefused(err error) error {
	var refused *profile.CheckError
	if errors.As(err, &refused) {
		return &Error{Kind: KindInvalidInput, Message: refused.Message, Next: refused.Fix}
	}
	return profileError(err)
}

// toError is err as an *Error, an internal one when it isn't.
func toError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Kind: KindInternal, Message: err.Error()}
}
