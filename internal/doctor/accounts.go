package doctor

import (
	"context"
	"fmt"
	"strings"

	"prodcaptain/internal/accounts"
	"prodcaptain/internal/agentcli"
)

// AccountsCheck is the account registry check (ADR-008, P31).
const AccountsCheck = "accounts"

// accountsDetail is one provider's accounts, and why it may or may not have
// more than one.
type accountsDetail struct {
	Provider     string `json:"provider"`
	Accounts     int    `json:"accounts"`
	Version      string `json:"version"`
	MultiAccount bool   `json:"multi_account"`
	Why          string `json:"why"`
}

// checkAccounts reads the account registry and says, for each provider, how
// many accounts it has and why it may have more or not. A provider whose
// pinned CLI isn't qualified for several accounts (multi_account false) but
// lists more than one is a problem: it stays at one account (P31).
func checkAccounts(_ context.Context, e Env) Result {
	all, err := accounts.Load(e.Home)
	if err != nil {
		return problem(StatusProblem, "the account registry can't be read: "+err.Error(), "fix the accounts list in "+e.Home+"/config.json, or remove it to keep each provider's account 1")
	}
	res := Result{Status: StatusOK}
	var details []accountsDetail
	var parts []string
	for _, p := range accounts.Providers {
		pin := agentcli.Pins[p]
		mine := accounts.Of(all, p)
		d := accountsDetail{Provider: p, Accounts: len(mine), Version: pin.Version, MultiAccount: pin.MultiAccount}
		if pin.MultiAccount {
			d.Why = fmt.Sprintf("%s %s is qualified for up to %d accounts (ADR-008)", p, pin.Version, accounts.MaxPerProvider)
		} else {
			d.Why = fmt.Sprintf("%s %s is not qualified for several accounts yet (multi_account false): it stays at one account until a pinned version passes the account spike (ADR-008)", p, pin.Version)
			for _, a := range mine {
				if a.N == 1 {
					continue
				}
				res.Status = StatusProblem
				res.Problems = append(res.Problems, Problem{
					Message: fmt.Sprintf("%s lists account %d, but %s", p, a.N, d.Why),
					Fix:     fmt.Sprintf("prodcaptain account remove %s %d", p, a.N),
				})
			}
		}
		details = append(details, d)
		parts = append(parts, fmt.Sprintf("%s: %d of %d (%s)", p, len(mine), allowed(pin.MultiAccount), qualified(pin.MultiAccount)))
	}
	res.Summary = "accounts " + strings.Join(parts, "; ")
	res.Detail = details
	return res
}

func allowed(multi bool) int {
	if multi {
		return accounts.MaxPerProvider
	}
	return 1
}

func qualified(multi bool) string {
	if multi {
		return "qualified for several"
	}
	return "one until its pinned CLI is qualified, ADR-008"
}
