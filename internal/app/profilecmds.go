package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/schema"
)

const (
	profileUsage = "usage: prodcaptain profile import <oldfactory-profile.json> [--network <id,...>] [--json], or prodcaptain profile show [<id>] [--json]"
	configUsage  = "usage: prodcaptain config get [<key>] [--json], or prodcaptain config set <key> [--] <value> [--json]; a key is roles.<role>.<cli|model|effort|label>, budgets.<name> or models.<claude|codex>.<id>.<label|efforts|family>"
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
		return &Error{Kind: KindProfileNotFound, Message: err.Error(), Next: "prodcaptain profile import <oldfactory-profile.json>"}
	case errors.As(err, &file):
		return err
	default:
		return errf(KindInvalidInput, "%v", err)
	}
}

// profile runs `prodcaptain profile import` and `prodcaptain profile show`.
func (a *app) profile(args []string) (any, error) {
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
		a.layer(effective)
		for _, c := range v.Accounts {
			if c.Refused != "" {
				a.text("account %s %d: refused: %s", c.Provider, c.N, c.Refused)
			} else {
				a.text("account %s %d: %s billing; sign in with: prodcaptain account login %s %d", c.Provider, c.N, c.Billing, c.Provider, c.N)
			}
		}
		return v, nil
	}
	value, err := effective.Get(args[1])
	if err != nil {
		return nil, profileError(err)
	}
	a.setting(args[1], value)
	return map[string]any{"key": args[1], "value": value}, nil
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
