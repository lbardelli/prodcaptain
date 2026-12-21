package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/factory/selection"
)

// Account command error kinds.
const (
	KindAccountRefused = "account_refused" // add or remove refused, with the reason
	KindLoginFailed    = "login_failed"    // the CLI's own login did not succeed
)

const accountUsage = `usage:
  prodcaptain account status [<provider> [<n>]] [--json]
  prodcaptain account add <provider> [--label <label>] [--billing subscription|api] [--json]
  prodcaptain account remove <provider> <n> [--json]
  prodcaptain account order <provider> <n> [<n>...] [--json]
  prodcaptain account login <provider> <n>`

// statusTimeout bounds one account's sign-in status command.
const statusTimeout = 30 * time.Second

// accountStatus is one account and the sign-in its CLI reports.
type accountStatus struct {
	accounts.Account
	SignedIn bool   `json:"signed_in"`
	Method   string `json:"method,omitempty"` // Claude's authMethod
	Detail   string `json:"detail,omitempty"` // the CLI's own words, or why it could not run
	// Refused is why the account's CLI was not run: a second or third
	// account of a provider whose pinned CLI isn't qualified for several.
	Refused string `json:"refused,omitempty"`
}

// multiAccount reports whether provider's pinned CLI is qualified for
// several accounts.
func (a *app) multiAccount(provider string) bool {
	if a.env.multiAccount != nil {
		return a.env.multiAccount(provider)
	}
	return agentcli.MultiAccount(provider)
}

// unqualified refuses account n of provider when n > 1 and the provider's
// pinned CLI isn't qualified for several accounts (P31): no command signs in
// to it or runs the CLI on it. Removing it stays possible.
func (a *app) unqualified(provider string, n int) *Error {
	if n == 1 || a.multiAccount(provider) {
		return nil
	}
	err := &accounts.UnqualifiedError{Provider: provider}
	return &Error{Kind: KindAccountRefused, Message: fmt.Sprintf("%s account %d: %s (pinned version %s)", provider, n, err, agentcli.Pins[provider].Version),
		Next: fmt.Sprintf("prodcaptain account remove %s %d", provider, n)}
}

// account runs `prodcaptain account login|status|add|remove|order` (ADR-008). Sign-in
// and status go only through the CLI's own commands, run with the account's
// sign-in folder variable; ProdCaptain never opens a file in a sign-in folder.
func (a *app) account(args []string) (any, error) {
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	if len(args) == 0 {
		return nil, errf(KindInvalidInput, "%s", accountUsage)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	switch args[0] {
	case "status":
		return a.accountStatus(home, args[1:])
	case "add":
		return a.accountAdd(home, args[1:])
	case "remove":
		provider, n, err := accountArgs(args[1:])
		if err != nil {
			return nil, err
		}
		removed, err := accounts.Remove(home, a.env.getenv, provider, n)
		if err != nil {
			return nil, &Error{Kind: KindAccountRefused, Message: err.Error()}
		}
		a.text("%s account %d removed; its sign-in folder %s is left as it is: delete it yourself to remove the sign-in in it", provider, n, removed.Dir)
		return removed, nil
	case "login":
		provider, n, err := accountArgs(args[1:])
		if err != nil {
			return nil, err
		}
		return a.accountLogin(home, provider, n)
	case "order":
		return a.accountOrder(home, args[1:])
	}
	return nil, errf(KindInvalidInput, "%s", accountUsage)
}

// accountOrder runs `prodcaptain account order <provider> <n>...`: the order in
// which the next runs use provider's accounts. A run started already keeps
// the order it pinned.
func (a *app) accountOrder(home string, args []string) (any, error) {
	if len(args) < 2 || !slices.Contains(accounts.Providers, args[0]) {
		return nil, errf(KindInvalidInput, "%s", accountUsage)
	}
	order := make([]int, len(args)-1)
	for i, s := range args[1:] {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > accounts.MaxPerProvider {
			return nil, errf(KindInvalidInput, "an account number is 1 to %d, not %q", accounts.MaxPerProvider, s)
		}
		order[i] = n
	}
	mine, err := accounts.SetOrder(home, a.env.getenv, args[0], order)
	if err != nil {
		return nil, &Error{Kind: KindAccountRefused, Message: err.Error()}
	}
	for _, acct := range mine {
		label := ""
		if acct.Label != "" {
			label = " (" + acct.Label + ")"
		}
		a.text("%d. %s account %d%s", acct.Order, acct.Provider, acct.N, label)
	}
	return mine, nil
}

// accountArgs reads <provider> <n>.
func accountArgs(args []string) (string, int, error) {
	if len(args) != 2 || !slices.Contains(accounts.Providers, args[0]) {
		return "", 0, errf(KindInvalidInput, "%s", accountUsage)
	}
	n, err := strconv.Atoi(args[1])
	if err != nil || n < 1 || n > accounts.MaxPerProvider {
		return "", 0, errf(KindInvalidInput, "an account number is 1 to %d, not %q", accounts.MaxPerProvider, args[1])
	}
	return args[0], n, nil
}

func (a *app) accountAdd(home string, args []string) (any, error) {
	if len(args) == 0 || !slices.Contains(accounts.Providers, args[0]) {
		return nil, errf(KindInvalidInput, "%s", accountUsage)
	}
	provider, label, billing := args[0], "", ""
	for rest := args[1:]; len(rest) > 0; rest = rest[2:] {
		if len(rest) < 2 {
			return nil, errf(KindInvalidInput, "%s", accountUsage)
		}
		switch rest[0] {
		case "--label":
			label = rest[1]
		case "--billing":
			billing = rest[1]
		default:
			return nil, errf(KindInvalidInput, "%s", accountUsage)
		}
	}
	added, err := accounts.Add(home, a.env.getenv, provider, label, billing, a.multiAccount)
	var unqualified *accounts.UnqualifiedError
	if errors.As(err, &unqualified) {
		return nil, &Error{Kind: KindAccountRefused, Message: fmt.Sprintf("%s (pinned version %s)", err, agentcli.Pins[provider].Version), Next: "prodcaptain doctor"}
	}
	if err != nil {
		return nil, &Error{Kind: KindAccountRefused, Message: err.Error()}
	}
	a.text("%s account %d added, signing in at %s", provider, added.N, added.Dir)
	a.text("sign in with: prodcaptain account login %s %d", provider, added.N)
	return added, nil
}

// accountStatus runs each account's status command: `claude auth status` or
// `codex login status`, with that account's sign-in folder variable.
func (a *app) accountStatus(home string, args []string) (any, error) {
	all, err := accounts.Load(home)
	if err != nil {
		return nil, profileError(err)
	}
	switch len(args) {
	case 0:
	case 1, 2:
		if !slices.Contains(accounts.Providers, args[0]) {
			return nil, errf(KindInvalidInput, "%s", accountUsage)
		}
		all = accounts.Of(all, args[0])
		if len(args) == 2 {
			provider, n, err := accountArgs(args)
			if err != nil {
				return nil, err
			}
			one, ok := accounts.Find(all, provider, n)
			if !ok {
				return nil, errf(KindInvalidInput, "%s has no account %d", provider, n)
			}
			all = []accounts.Account{one}
		}
	default:
		return nil, errf(KindInvalidInput, "%s", accountUsage)
	}
	out := make([]accountStatus, 0, len(all))
	for _, acct := range all {
		name := fmt.Sprintf("%s %d", acct.Provider, acct.N)
		if acct.Label != "" {
			name += " (" + acct.Label + ")"
		}
		if refused := a.unqualified(acct.Provider, acct.N); refused != nil {
			out = append(out, accountStatus{Account: acct, Refused: refused.Message})
			a.text("%s: refused: %s; fix: %s", name, refused.Message, refused.Next)
			continue
		}
		st := a.signInStatus(acct)
		out = append(out, st)
		switch {
		case st.SignedIn && st.Method != "":
			a.text("%s: signed in (%s)", name, st.Method)
		case st.SignedIn:
			a.text("%s: signed in: %s", name, st.Detail)
		default:
			a.text("%s: not signed in: %s; sign in with: prodcaptain account login %s %d", name, st.Detail, acct.Provider, acct.N)
		}
	}
	return map[string]any{"accounts": out}, nil
}

// signInStatus asks acct's CLI for its sign-in.
func (a *app) signInStatus(acct accounts.Account) accountStatus {
	st := accountStatus{Account: acct}
	ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
	defer cancel()
	args := []string{"login", "status"}
	if acct.Provider == accounts.Claude {
		args = []string{"auth", "status"}
	}
	cmd := a.cliCommand(ctx, acct, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exitErr) {
		st.Detail = fmt.Sprintf("could not run `%s %s`: %v", acct.Provider, strings.Join(args, " "), runErr)
		return st
	}
	if acct.Provider == accounts.Claude {
		var doc struct {
			LoggedIn   bool   `json:"loggedIn"`
			AuthMethod string `json:"authMethod"`
		}
		if json.Unmarshal([]byte(stdout.String()), &doc) != nil {
			st.Detail = "`claude auth status` printed no status document: " + firstLine(stdout.String(), stderr.String())
			return st
		}
		st.SignedIn = runErr == nil && doc.LoggedIn
		st.Method = doc.AuthMethod
		if !st.SignedIn {
			st.Method, st.Detail = "", "`claude auth status` reports no sign-in"
		}
		return st
	}
	st.SignedIn = runErr == nil
	st.Detail = firstLine(stdout.String(), stderr.String())
	return st
}

// accountLogin runs the CLI's own login for account n of provider, in the
// operator's terminal, with that account's sign-in folder variable. Account
// 2 or 3's folder is made first when it is missing, empty.
func (a *app) accountLogin(home, provider string, n int) (any, error) {
	all, err := accounts.Load(home)
	if err != nil {
		return nil, profileError(err)
	}
	acct, ok := accounts.Find(all, provider, n)
	if !ok {
		return nil, errf(KindInvalidInput, "%s has no account %d: add it with prodcaptain account add %s", provider, n, provider)
	}
	if refused := a.unqualified(provider, n); refused != nil {
		return nil, refused
	}
	// Under --json the caller has no terminal to sign in from, such as the
	// extension: the answer is the terminal that runs this same command,
	// which then makes the folder and runs the login.
	if a.json {
		cwd, err := a.cwd()
		if err != nil {
			return nil, err
		}
		return a.terminal(fmt.Sprintf("Sign in: %s account %d", provider, n), cwd, "account", "login", provider, strconv.Itoa(n))
	}
	if n > 1 {
		if _, err := accounts.NewGuard(home, a.env.getenv).MakeAccountFolder(provider, n); err != nil {
			return nil, &Error{Kind: KindAccountRefused, Message: err.Error()}
		}
	}
	args := []string{"login"}
	if provider == accounts.Claude {
		args = []string{"auth", "login"}
	}
	cmd := a.cliCommand(context.Background(), acct, args...)
	cmd.Stdin = a.env.stdin
	if cmd.Stdin == nil {
		cmd.Stdin = os.Stdin
	}
	cmd.Stdout, cmd.Stderr = a.out, a.errOut
	if err := cmd.Run(); err != nil {
		return nil, &Error{Kind: KindLoginFailed, Message: fmt.Sprintf("`%s %s` for %s account %d did not succeed: %v", provider, strings.Join(args, " "), provider, n, err),
			Next: fmt.Sprintf("prodcaptain account login %s %d", provider, n)}
	}
	a.text("%s account %d: login finished; check it with: prodcaptain account status %s %d", provider, n, provider, n)
	return map[string]any{"provider": provider, "n": n}, nil
}

// cliCommand is provider's CLI, as a run finds it, with args, in an
// environment cleaned as an agent's is and set to acct's sign-in folder.
func (a *app) cliCommand(ctx context.Context, acct accounts.Account, args ...string) *exec.Cmd {
	executable := agentcli.Executable(acct.Provider, a.env.getenv)
	noUpdateEnv, noUpdateArgs := agentcli.NoUpdate(acct.Provider)
	cmd := exec.CommandContext(ctx, executable, append(noUpdateArgs, args...)...) // #nosec G204 -- the pinned agent CLI
	environ := a.env.environ
	if environ == nil {
		environ = os.Environ
	}
	env := accounts.ChildEnv(selection.CleanEnv(environ(), false), acct)
	cmd.Env = slices.Concat(env, noUpdateEnv, agentcli.CopyEnv(executable, a.env.getenv("PATH")))
	return cmd
}

// firstLine is the first non-blank line of the outputs, in order.
func firstLine(outputs ...string) string {
	for _, out := range outputs {
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				return line
			}
		}
	}
	return "no output"
}
