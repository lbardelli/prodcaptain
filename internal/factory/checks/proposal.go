package checks

import (
	"encoding/json"
	"errors"
	"slices"

	"prodcaptain/internal/profile"
)

// ErrNoCommandProposal is a check no run proposed a new command for.
var ErrNoCommandProposal = errors.New("no run proposed a new command for that check")

// ConfirmProposal makes the command change a run proposed for check id, the
// operator having confirmed it (#356): only this changes a check's command.
// A proposal made for another command than the check's now is dropped. It
// returns the proposal it applied.
func ConfirmProposal(home string, p *profile.Profile, id string) (Proposal, error) {
	all, err := ReadProposals(home, p.ID)
	if err != nil {
		return Proposal{}, err
	}
	i := slices.IndexFunc(all, func(x Proposal) bool { return x.Check == id && x.Command != "" })
	if i < 0 {
		return Proposal{}, ErrNoCommandProposal
	}
	prop := all[i]
	drop := func() error {
		return updateSetup(home, p.ID, func(f *setupFile) {
			kept := slices.DeleteFunc(slices.Clone(all), func(x Proposal) bool { return x.Check == id })
			if raw, err := json.Marshal(kept); err == nil {
				f.Other[proposalsKey] = raw
			}
		})
	}
	if err := profile.SetCheckCommand(home, p, id, prop.From, prop.Command); err != nil {
		if errors.Is(err, profile.ErrCheckChanged) {
			_ = drop()
		}
		return Proposal{}, err
	}
	return prop, drop()
}
