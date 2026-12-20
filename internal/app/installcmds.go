package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"prodcaptain/internal/agentcli"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/install"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// KindInstallRefused is an install-cli that refused to install a CLI.
const KindInstallRefused = "install_refused"

// installResult is what install-cli answers.
type installResult struct {
	CLIs   []install.Result `json:"clis"`
	Pruned []string         `json:"pruned,omitempty"`
}

// installCLI runs `prodcaptain install-cli [claude|codex] [--prune]` (ADR-015):
// it installs the pinned build of each CLI named, or of both, into
// ~/.prodcaptain/cli/, and prints one line per CLI. With --prune it then deletes
// the version folders no current pin and no unfinished run's pins name. A
// refusal fails the command, with every CLI's result as the error's detail.
func (a *app) installCLI(args []string) (any, error) {
	const use = "usage: prodcaptain install-cli [claude|codex] [--prune] [--json]"
	var providers []string
	prune := false
	for _, s := range args {
		switch {
		case s == "--json":
		case s == "--prune":
			prune = true
		case slices.Contains(agentcli.Providers, s) && !slices.Contains(providers, s):
			providers = append(providers, s)
		default:
			return nil, errf(KindInvalidInput, "%s", use)
		}
	}
	if len(providers) == 0 {
		providers = agentcli.Providers
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	in := &install.Installer{Home: home, Getenv: a.env.getenv, GH: &ghx.Client{Path: ghx.Executable(a.env.getenv)}}
	res := installResult{}
	var refused []string
	for _, p := range providers {
		r := in.Install(context.Background(), p)
		res.CLIs = append(res.CLIs, r)
		switch r.Status {
		case install.Installed:
			a.text("%s %s: installed at %s", r.Provider, r.Version, r.Path)
		case install.AlreadyInstalled:
			a.text("%s %s: already installed at %s", r.Provider, r.Version, r.Path)
		default:
			a.text("%s %s: refused: %s", r.Provider, r.Version, r.Reason)
			refused = append(refused, r.Provider)
		}
	}
	if len(refused) > 0 {
		return nil, &Error{
			Kind:    KindInstallRefused,
			Message: fmt.Sprintf("install-cli installed nothing for %s: see each CLI's reason for what happened and what to fix, then run it again", strings.Join(refused, " and ")),
			Next:    "prodcaptain install-cli " + strings.Join(refused, " "),
			Detail:  res,
		}
	}
	if prune {
		keep, err := unfinishedCLIs(home)
		if err != nil {
			return nil, err
		}
		if res.Pruned, err = in.Prune(keep); err != nil {
			return nil, err
		}
		for _, dir := range res.Pruned {
			a.text("pruned %s", dir)
		}
	}
	return res, nil
}

// unfinishedCLIs are the version folders under home's cli/ that an unfinished
// run's pins name, or that a CLI they name resolves into: --prune keeps them.
func unfinishedCLIs(home string) (map[string]bool, error) {
	infos, err := runs.List(home)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, info := range infos {
		if info.Status == runs.Completed || info.Status == runs.Abandoned {
			continue
		}
		pins, err := profile.ReadPins(info.Dir)
		if err != nil {
			return nil, fmt.Errorf("run %s: %w", info.ID, err)
		}
		for _, c := range pins.CLIs {
			for _, dir := range install.VersionFolders(home, c.Path) {
				keep[dir] = true
			}
		}
	}
	return keep, nil
}
