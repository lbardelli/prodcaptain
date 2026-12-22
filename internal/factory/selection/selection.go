// Package selection decides who runs a role and whether it may start: role
// resolution from the run's pins, the edit role class, the agent environment
// cleanup and the billing check before every launch (SA, Agents, roles and
// accounts; OldFactory selection.go).
package selection

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"prodcaptain/internal/engine/config"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/profile"
)

// The providers a role can run on.
const (
	Claude = "claude"
	Codex  = "codex"
)

// EditRoles are the roles that edit files. They run with AR's edit argument
// sets: Claude with --permission-mode acceptEdits, Codex with --sandbox
// workspace-write.
var EditRoles = []string{"implementer", "designer"}

// ReadOnlyRoles are the roles that only read: an agent step with read_only,
// which may neither write nor read a credential, and answers with one JSON
// document (architecture, Agents, roles and accounts). The designer is one
// too when it doesn't write: in the journey builder's turns, it answers with
// the next question (J9).
var ReadOnlyRoles = []string{"reviewer", "challenger", "verifier", "drafter", "designer"}

// EditPermissionMode is the engine's permission mode for an edit role: the
// conservative one, which gives the argument sets above, never yolo.
const EditPermissionMode = model.PermissionModeConservative

// Role is the pinned selection of one role: run override, then profile, then
// user settings, then the built-in default, field by field, as resolved when
// the run started (profile.Resolve), with every later pin change applied.
func Role(pins profile.Pins, role string) (config.RolePin, error) {
	pin, ok := pins.Effective().Roles[role]
	if !ok {
		return config.RolePin{}, fmt.Errorf("the run pinned no role %q (it pinned %s)", role, strings.Join(slices.Sorted(maps.Keys(pins.Roles)), ", "))
	}
	if pin.Provider != Claude && pin.Provider != Codex {
		return config.RolePin{}, fmt.Errorf("role %s: unknown provider %q", role, pin.Provider)
	}
	return pin, nil
}

// AllowsAPIBilling reports a profile's billing.allow_api_billing; a profile
// without it does not allow API billing.
func AllowsAPIBilling(p *profile.Profile) (bool, error) {
	if p == nil || len(p.Doc) == 0 {
		return false, nil
	}
	var doc struct {
		Billing struct {
			AllowAPIBilling bool `json:"allow_api_billing"`
		} `json:"billing"`
	}
	if err := json.Unmarshal(p.Doc, &doc); err != nil {
		return false, fmt.Errorf("profile %s: %w", p.Path, err)
	}
	return doc.Billing.AllowAPIBilling, nil
}

// billingVars are the variables that make a CLI bill an API account or a
// cloud provider instead of the operator's subscription. Each ending in "*"
// is a prefix.
var billingVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_*", "ANTHROPIC_PROFILE",
	"OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN",
}

// alwaysDropped are the variables no agent child gets: GitHub tokens, so an
// agent can't write to GitHub (P6); the enclosing Claude Code session's
// markers; Codex's state folder; and the sign-in folder variables, as account
// 1 is the CLI's default sign-in, which those variables would replace.
var alwaysDropped = []string{
	"GH_TOKEN", "GITHUB_TOKEN",
	"CLAUDECODE", "CLAUDE_CODE_*",
	"CODEX_SQLITE_HOME",
	"CLAUDE_CONFIG_DIR", "CODEX_HOME",
}

func matches(pattern, name string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(name, prefix)
	}
	return name == pattern
}

func matchesAny(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return matches(p, name) })
}

// BillingVars are the names of env's billing variables that are set, also
// to an empty value, sorted.
func BillingVars(env []string) []string {
	var set []string
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if matchesAny(billingVars, name) && !slices.Contains(set, name) {
			set = append(set, name)
		}
	}
	slices.Sort(set)
	return set
}

// Dropped are the names of env's variables an agent child must not get. The
// billing variables stay only when keepBilling is set, which only a launch
// that allows API billing and passes the billing check does.
func Dropped(env []string, keepBilling bool) []string {
	var drop []string
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		billing := matchesAny(billingVars, name)
		if (billing && !keepBilling) || (!billing && matchesAny(alwaysDropped, name)) {
			if !slices.Contains(drop, name) {
				drop = append(drop, name)
			}
		}
	}
	slices.Sort(drop)
	return drop
}

// CleanEnv is env without the variables Dropped names.
func CleanEnv(env []string, keepBilling bool) []string {
	drop := Dropped(env, keepBilling)
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(drop, name)
	})
}

// Status runs a provider CLI's sign-in status command with env, and returns
// its exit code and output. An error means the command could not run.
type Status func(ctx context.Context, env []string, name string, args ...string) (exit int, stdout, stderr string, err error)

// BillingError refuses a launch that would not bill the operator's
// subscription.
type BillingError struct {
	Provider string
	Reason   string
	Next     string
	// NoStatus marks a status command that ran without giving a status
	// document: signing in can't fix it, only another CLI build can.
	NoStatus bool
}

func (e *BillingError) Error() string {
	return fmt.Sprintf("billing check for %s: %s; %s", e.Provider, e.Reason, e.Next)
}

// CheckBilling is the billing check before every launch (P9, OldFactory
// selection.go:812-859). It refuses while any API-billing variable is set,
// even to an empty value, unless allowAPIBilling; such a launch then keeps
// those variables. The provider's own status command, run with the environment
// the agent will get, must then report a sign-in, whatever is allowed:
// `claude auth status` exiting 0 with loggedIn true, or `codex login status`
// exiting 0. Without
// allowAPIBilling that sign-in must be a subscription: authMethod claude.ai,
// or "Logged in using ChatGPT". With it, any sign-in the command reports will
// do. It returns the names to drop from the agent's environment.
func CheckBilling(ctx context.Context, provider string, env []string, allowAPIBilling bool, status Status) (drop []string, err error) {
	return CheckBillingOn(ctx, provider, env, nil, allowAPIBilling, status)
}

// CheckBillingOn is CheckBilling for an agent that runs on an account other
// than the CLI's default sign-in: account is what the account adds to the
// agent's environment, its sign-in folder variable (accounts.Account.Env).
// The status command runs with it, so the check is of that account's
// sign-in.
func CheckBillingOn(ctx context.Context, provider string, env, account []string, allowAPIBilling bool, status Status) (drop []string, err error) {
	if provider != Claude && provider != Codex {
		return nil, &BillingError{Provider: provider, Reason: "unknown provider", Next: "pin the role to claude or codex"}
	}
	if set := BillingVars(env); len(set) > 0 && !allowAPIBilling {
		return nil, &BillingError{Provider: provider,
			Reason: "API billing variables are set: " + strings.Join(set, ", "),
			Next:   "unset them (`unset " + strings.Join(set, " ") + "`) to run on your subscription, or set billing.allow_api_billing in the project's profile"}
	}
	drop = Dropped(env, allowAPIBilling)
	child := append(CleanEnv(env, allowAPIBilling), account...)
	switch provider {
	case Claude:
		exit, stdout, stderr, err := status(ctx, child, Claude, "auth", "status")
		if err != nil {
			return nil, fmt.Errorf("billing check for claude: run `claude auth status`: %w", err)
		}
		var st struct {
			LoggedIn   *bool  `json:"loggedIn"`
			AuthMethod string `json:"authMethod"`
		}
		// A document that doesn't say loggedIn is no sign-in, and signing in
		// wouldn't add the field.
		if json.Unmarshal([]byte(stdout), &st) != nil || st.LoggedIn == nil {
			return nil, &BillingError{Provider: Claude, Reason: fmt.Sprintf("`claude auth status` exited %d without a status document that says loggedIn: %s", exit, firstLine(stdout, stderr)), Next: "update Claude Code, then sign in with `claude auth login`", NoStatus: true}
		}
		method := st.AuthMethod
		if method == "" {
			method = "none"
		}
		signedIn := exit == 0 && *st.LoggedIn && method != "none"
		if allowAPIBilling && !signedIn {
			return nil, &BillingError{Provider: Claude, Reason: fmt.Sprintf("Claude Code is not signed in (`claude auth status` exited %d, authMethod %s)", exit, method), Next: "sign in with `claude auth login`, or set your API key's variable to a value"}
		}
		if !allowAPIBilling && (!signedIn || method != "claude.ai") {
			return nil, &BillingError{Provider: Claude, Reason: fmt.Sprintf("Claude Code is not signed in with a Claude subscription (`claude auth status` exited %d, authMethod %s)", exit, method), Next: "sign in with `claude auth login` using your Claude subscription"}
		}
	case Codex:
		exit, stdout, stderr, err := status(ctx, child, Codex, "login", "status")
		if err != nil {
			return nil, fmt.Errorf("billing check for codex: run `codex login status`: %w", err)
		}
		// Codex reports a sign-in state as "Logged in using …" or "Not logged
		// in". Anything else, such as an unknown command, is no state, and
		// signing in wouldn't change it.
		if out := stdout + "\n" + stderr; !strings.Contains(out, "Logged in using") && !strings.Contains(out, "Not logged in") {
			return nil, &BillingError{Provider: Codex, Reason: fmt.Sprintf("`codex login status` exited %d without a sign-in state: %s", exit, firstLine(stdout, stderr)), Next: "update Codex, then sign in with `codex login`", NoStatus: true}
		}
		if allowAPIBilling && exit != 0 {
			return nil, &BillingError{Provider: Codex, Reason: fmt.Sprintf("Codex is not signed in (`codex login status` exited %d: %s)", exit, firstLine(stdout, stderr)), Next: "sign in with `codex login`, or store an API key with `codex login --with-api-key`: a key's variable alone is no sign-in"}
		}
		if !allowAPIBilling && (exit != 0 || !strings.Contains(stdout+"\n"+stderr, "Logged in using ChatGPT")) {
			return nil, &BillingError{Provider: Codex, Reason: fmt.Sprintf("Codex is not signed in with ChatGPT (`codex login status` exited %d: %s)", exit, firstLine(stdout, stderr)), Next: "sign in with `codex login` using your ChatGPT plan"}
		}
	}
	return drop, nil
}

func firstLine(outputs ...string) string {
	for _, out := range outputs {
		if line, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); line != "" {
			return line
		}
	}
	return "no output"
}
