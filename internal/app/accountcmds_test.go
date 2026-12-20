package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"prodcaptain/internal/accounts"
)

// fakeCLIEnv makes the test binary act as claude or codex: it appends what
// it was run with to the file fakeCLILog names, and reports a sign-in only
// when no sign-in folder variable is set, that is on account 1.
const (
	fakeCLIEnv = "PRODCAPTAIN_TEST_AS_CLI"
	fakeCLILog = "PRODCAPTAIN_TEST_CLI_LOG"
)

// cliCall is one run of the fake CLI.
type cliCall struct {
	Args            []string `json:"args"`
	ClaudeConfigDir *string  `json:"claude_config_dir"`
	CodexHome       *string  `json:"codex_home"`
	NoUpdate        string   `json:"no_update"`
}

func fakeCLI(args []string) int {
	call := cliCall{Args: args, NoUpdate: os.Getenv("DISABLE_UPDATES")}
	if v, ok := os.LookupEnv("CLAUDE_CONFIG_DIR"); ok {
		call.ClaudeConfigDir = &v
	}
	if v, ok := os.LookupEnv("CODEX_HOME"); ok {
		call.CodexHome = &v
	}
	line, _ := json.Marshal(call)
	f, err := os.OpenFile(os.Getenv(fakeCLILog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 9
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
	signedIn := call.ClaudeConfigDir == nil && call.CodexHome == nil
	rest := slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "-c" || strings.HasPrefix(s, "check_for_update") })
	switch strings.Join(rest, " ") {
	case "auth status":
		fmt.Printf(`{"loggedIn":%t,"authMethod":%q}`+"\n", signedIn, map[bool]string{true: "claude.ai", false: "none"}[signedIn])
		if !signedIn {
			return 1
		}
	case "login status":
		if !signedIn {
			fmt.Fprintln(os.Stderr, "Not logged in")
			return 1
		}
		fmt.Fprintln(os.Stderr, "Logged in using ChatGPT")
	case "auth login", "login":
	default:
		return 2
	}
	return 0
}

// accountsRun runs one account command with the fake CLI standing in for
// both providers, and a parent environment that sets both sign-in folder
// variables.
type accountsRun struct {
	home, userHome, log string
	// multiAccount stands in for the pins' qualification; nil uses the
	// real pins.
	multiAccount func(string) bool
}

func (r accountsRun) invoke(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{
		"PRODCAPTAIN_HOME": r.home, "HOME": r.userHome, "PATH": "/usr/bin:/bin",
		"PRODCAPTAIN_CLAUDE": self, "PRODCAPTAIN_CODEX": self,
	}
	environ := func() []string {
		return []string{
			"HOME=" + r.userHome, "PATH=/usr/bin:/bin",
			fakeCLIEnv + "=1", fakeCLILog + "=" + r.log,
			"CLAUDE_CONFIG_DIR=/parent/claude", "CODEX_HOME=/parent/codex",
		}
	}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr, env{goos: "darwin", goarch: "arm64", getenv: func(k string) string { return vars[k] },
		stdin: strings.NewReader(""), environ: environ, multiAccount: r.multiAccount})
	return code, stdout.String(), stderr.String()
}

func (r accountsRun) calls(t *testing.T) []cliCall {
	t.Helper()
	data, err := os.ReadFile(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []cliCall
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c cliCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	_ = os.Remove(r.log)
	return out
}

// TestAccountCommands: status and login run the CLI's own commands, with the
// account's sign-in folder variable (account 1: none, whatever the parent
// set) and the CLI's update switch off; add refuses a provider whose pinned
// CLI isn't qualified for several accounts, and says where to look; remove
// leaves the sign-in folder as it is.
func TestAccountCommands(t *testing.T) {
	r := accountsRun{home: t.TempDir(), userHome: t.TempDir()}
	r.log = filepath.Join(t.TempDir(), "calls.jsonl")

	code, stdout, stderr := r.invoke(t, "account", "status", "--json")
	var status struct {
		Accounts []accountStatus `json:"accounts"`
	}
	if d := decode(t, stdout); code != 0 || json.Unmarshal(d.Result, &status) != nil {
		t.Fatalf("account status: exit %d, %s%s", code, stdout, stderr)
	}
	if len(status.Accounts) != 2 || !status.Accounts[0].SignedIn || status.Accounts[0].Method != "claude.ai" || !status.Accounts[1].SignedIn || status.Accounts[1].Detail != "Logged in using ChatGPT" {
		t.Fatalf("account status = %+v; want both accounts 1 signed in", status.Accounts)
	}
	calls := r.calls(t)
	if len(calls) != 2 {
		t.Fatalf("status ran %d CLI commands; want 2", len(calls))
	}
	for _, c := range calls {
		if c.ClaudeConfigDir != nil || c.CodexHome != nil {
			t.Errorf("account 1's %q ran with CLAUDE_CONFIG_DIR %v, CODEX_HOME %v; want both unset", c.Args, c.ClaudeConfigDir, c.CodexHome)
		}
	}
	if want := []string{"auth", "status"}; !slices.Equal(calls[0].Args, want) || calls[0].NoUpdate != "1" {
		t.Errorf("claude status ran %q with DISABLE_UPDATES=%q; want %q with updates off", calls[0].Args, calls[0].NoUpdate, want)
	}
	if want := []string{"-c", "check_for_update_on_startup=false", "login", "status"}; !slices.Equal(calls[1].Args, want) {
		t.Errorf("codex status ran %q; want %q", calls[1].Args, want)
	}

	// The pinned CLIs aren't qualified for several accounts yet (P31).
	for _, p := range accounts.Providers {
		code, stdout, _ = r.invoke(t, "account", "add", p, "--json")
		if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindAccountRefused || d.Error.Next != "prodcaptain doctor" || !strings.Contains(d.Error.Message, "one account") {
			t.Fatalf("account add %s: exit %d, %s; want %s, pointing at doctor", p, code, stdout, KindAccountRefused)
		}
	}
	if _, err := os.Stat(filepath.Join(r.home, "accounts")); !os.IsNotExist(err) {
		t.Fatalf("a refused add made the accounts folder (%v)", err)
	}

	// Account 2 in a registry edited by hand, on the real, unqualified pin:
	// no command signs in to it or runs the CLI on it (P31), and the fix it
	// gives, remove, clears the refusal.
	getenv := func(k string) string { return map[string]string{"HOME": r.userHome}[k] }
	two, err := accounts.Add(r.home, getenv, accounts.Codex, "work", "", func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(two.Dir); err != nil { // login makes it again
		t.Fatal(err)
	}
	code, stdout, _ = r.invoke(t, "account", "login", "codex", "2", "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindAccountRefused || d.Error.Next != "prodcaptain account remove codex 2" {
		t.Fatalf("account login codex 2 on an unqualified pin: exit %d, %s; want %s with the remove fix", code, stdout, KindAccountRefused)
	}
	if _, err := os.Stat(two.Dir); !os.IsNotExist(err) {
		t.Fatalf("a refused login made account 2's folder (%v)", err)
	}
	code, stdout, _ = r.invoke(t, "account", "status", "--json")
	if d := decode(t, stdout); code != 0 || json.Unmarshal(d.Result, &status) != nil || len(status.Accounts) != 3 || status.Accounts[2].N != 2 || status.Accounts[2].Refused == "" || status.Accounts[2].SignedIn {
		t.Fatalf("account status with an unqualified account 2: exit %d, %s; want it listed as refused", code, stdout)
	}
	if calls := r.calls(t); len(calls) != 2 || slices.ContainsFunc(calls, func(c cliCall) bool { return c.CodexHome != nil }) {
		t.Fatalf("status ran the CLI on the unqualified account 2: %+v", calls)
	}
	if code, _, _ = r.invoke(t, "account", "remove", "codex", "2"); code != 0 {
		t.Fatalf("account remove codex 2, the refusal's fix: exit %d", code)
	}
	code, stdout, _ = r.invoke(t, "account", "status", "--json")
	if d := decode(t, stdout); code != 0 || json.Unmarshal(d.Result, &status) != nil || len(status.Accounts) != 2 || slices.ContainsFunc(status.Accounts, func(s accountStatus) bool { return s.Refused != "" }) {
		t.Fatalf("account status after the fix: exit %d, %s; want accounts 1 only, none refused", code, stdout)
	}
	r.calls(t)

	// On a qualified pin, account 2 signs in with its own folder.
	r.multiAccount = func(string) bool { return true }
	if two, err = accounts.Add(r.home, getenv, accounts.Codex, "work", "", r.multiAccount); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(two.Dir); err != nil { // login makes it again
		t.Fatal(err)
	}
	if code, stdout, stderr = r.invoke(t, "account", "login", "codex", "2"); code != 0 {
		t.Fatalf("account login codex 2: exit %d, %s%s", code, stdout, stderr)
	}
	calls = r.calls(t)
	if len(calls) != 1 || calls[0].CodexHome == nil || *calls[0].CodexHome != two.Dir || calls[0].ClaudeConfigDir != nil || calls[0].Args[len(calls[0].Args)-1] != "login" {
		t.Fatalf("login codex 2 ran %+v; want `codex login` with CODEX_HOME=%s only", calls, two.Dir)
	}
	if info, err := os.Stat(two.Dir); err != nil || !info.IsDir() {
		t.Fatalf("login didn't make account 2's folder: %v", err)
	}
	if code, _, _ = r.invoke(t, "account", "login", "claude", "1"); code != 0 {
		t.Fatalf("account login claude 1: exit %d", code)
	}
	if calls = r.calls(t); len(calls) != 1 || calls[0].ClaudeConfigDir != nil || calls[0].CodexHome != nil || !slices.Equal(calls[0].Args, []string{"auth", "login"}) {
		t.Fatalf("login claude 1 ran %+v; want `claude auth login` with no sign-in folder variable", calls)
	}

	code, stdout, _ = r.invoke(t, "account", "status", "codex", "2", "--json")
	if d := decode(t, stdout); code != 0 || json.Unmarshal(d.Result, &status) != nil || len(status.Accounts) != 1 || status.Accounts[0].SignedIn || status.Accounts[0].Label != "work" {
		t.Fatalf("account status codex 2: exit %d, %s; want account 2, not signed in", code, stdout)
	}
	r.calls(t)

	// account order puts account 2 first, for the next runs; status lists
	// it first. It runs no CLI.
	code, stdout, _ = r.invoke(t, "account", "order", "codex", "2", "1", "--json")
	var ordered []accounts.Account
	if d := decode(t, stdout); code != 0 || json.Unmarshal(d.Result, &ordered) != nil || len(ordered) != 2 || ordered[0].N != 2 || ordered[0].Order != 1 || ordered[1].N != 1 {
		t.Fatalf("account order codex 2 1: exit %d, %s; want account 2, then 1", code, stdout)
	}
	code, stdout, _ = r.invoke(t, "account", "status", "codex", "--json")
	if d := decode(t, stdout); code != 0 || json.Unmarshal(d.Result, &status) != nil || len(status.Accounts) != 2 || status.Accounts[0].N != 2 {
		t.Fatalf("account status codex after the order: exit %d, %s; want account 2 first", code, stdout)
	}
	r.calls(t)
	code, stdout, _ = r.invoke(t, "account", "order", "codex", "2", "--json")
	if d := decode(t, stdout); code != 1 || d.Error == nil || d.Error.Kind != KindAccountRefused || !strings.Contains(d.Error.Message, "the accounts 2, 1") {
		t.Fatalf("account order codex 2: exit %d, %s; want %s naming the accounts in their order", code, stdout, KindAccountRefused)
	}
	if code, _, _ = r.invoke(t, "account", "order", "codex", "1", "2"); code != 0 {
		t.Fatalf("account order codex 1 2: exit %d", code)
	}

	for _, args := range [][]string{{"login", "codex", "3"}, {"login", "codex", "4"}, {"login", "gemini", "1"}, {"status", "codex", "3"}, {"remove", "codex", "1"}, {"order", "codex"}, {"order", "codex", "x"}, {"order", "gemini", "1"}, {"frobnicate"}, {}} {
		if code, _, _ = r.invoke(t, append([]string{"account"}, args...)...); code == 0 {
			t.Errorf("account %q succeeded; want a refusal", args)
		}
	}
	if code, stdout, stderr = r.invoke(t, "account", "remove", "codex", "2"); code != 0 || !strings.Contains(stdout, "left as it is") {
		t.Fatalf("account remove codex 2: exit %d, %s%s", code, stdout, stderr)
	}
	if _, err := os.Stat(two.Dir); err != nil {
		t.Fatalf("remove deleted account 2's sign-in folder: %v", err)
	}
	if calls := r.calls(t); len(calls) != 0 {
		t.Fatalf("the refusals and remove ran the CLI: %+v", calls)
	}
}
