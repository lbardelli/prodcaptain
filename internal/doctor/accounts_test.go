package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
)

// doctor says why a provider has one account: its pinned CLI isn't qualified
// for several (P31). An unqualified provider that lists a second account, as
// a hand-edited config.json can, is a problem whose fix removes it.
func TestAccountsCheckSaysWhy(t *testing.T) {
	home := t.TempDir()
	res := checkAccounts(context.Background(), Env{Home: home})
	if res.Status != StatusOK {
		t.Fatalf("with no accounts: %+v; want ok", res)
	}
	for _, p := range accounts.Providers {
		if !agentcli.MultiAccount(p) && !strings.Contains(res.Summary, p+": 1 of 1 (one until its pinned CLI is qualified, ADR-008)") {
			t.Errorf("summary %q doesn't say why %s has one account", res.Summary, p)
		}
	}

	dir := accounts.Folder(home, accounts.Codex, 2)
	config := `{"accounts":[{"provider":"codex","n":2,"dir":"` + dir + `","billing":"subscription","order":2}]}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	res = checkAccounts(context.Background(), Env{Home: home})
	if agentcli.MultiAccount(accounts.Codex) {
		t.Skip("the codex pin is qualified for several accounts")
	}
	if res.Status != StatusProblem || len(res.Problems) != 1 || res.Problems[0].Fix != "prodcaptain account remove codex 2" || !strings.Contains(res.Problems[0].Message, "multi_account false") {
		t.Fatalf("codex with account 2 on an unqualified pin: %+v; want one problem saying why, with its fix", res)
	}

	// Account 1 ordered after account 2: still only account 2 is flagged.
	config = `{"accounts":[{"provider":"codex","n":1,"billing":"subscription","order":3},{"provider":"codex","n":2,"dir":"` + dir + `","billing":"subscription","order":1}]}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	res = checkAccounts(context.Background(), Env{Home: home})
	if res.Status != StatusProblem || len(res.Problems) != 1 || res.Problems[0].Fix != "prodcaptain account remove codex 2" {
		t.Fatalf("account 1 ordered last: %+v; want only account 2 flagged", res)
	}

	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"accounts":[{"provider":"codex","n":4}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if res = checkAccounts(context.Background(), Env{Home: home}); res.Status != StatusProblem || len(res.Problems) != 1 || res.Problems[0].Fix == "" {
		t.Fatalf("an invalid registry: %+v; want a problem with a fix", res)
	}
}
