package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"prodcaptain/internal/doctor"
	engexec "prodcaptain/internal/engine/exec"
	"prodcaptain/internal/profile"
)

const ciUsage = "usage: prodcaptain ci status [--profile=<id>] [--json], or prodcaptain ci variable local|hosted [--profile=<id>] --confirm=<owner/repo> [--json]"

// ciReport is what choosing where CI runs affects (#81; J1.6): the mode
// chosen, what the operator is told before Local CI is on, and, read at
// once, the CI setup of each project whose next run takes the mode from the
// change, named.
type ciReport struct {
	Mode     string           `json:"mode"`
	Notice   string           `json:"notice,omitempty"`
	Projects []doctor.CISetup `json:"projects"`
}

// ciCommand runs `prodcaptain ci`. status reads the CI setup of a project,
// the current checkout's unless --profile names another, for the mode its
// next run pins, and changes nothing. variable sets the repository's Actions
// variable profile.LocalCIVariable to local, or deletes it for hosted: it
// changes the repository on GitHub, so it runs only with --confirm naming
// that repository, and otherwise says what it would change.
func (a *app) ciCommand(args []string) (any, error) {
	var words []string
	var id, confirm string
	named, confirmed := false, false
	for _, s := range args {
		switch {
		case s == "--json":
		case strings.HasPrefix(s, "--profile="):
			id, named = strings.TrimPrefix(s, "--profile="), true
		case strings.HasPrefix(s, "--confirm="):
			confirm, confirmed = strings.TrimPrefix(s, "--confirm="), true
		case strings.HasPrefix(s, "-"):
			return nil, errf(KindInvalidInput, "ci does not take %s\n%s", s, ciUsage)
		default:
			words = append(words, s)
		}
	}
	status := len(words) == 1 && words[0] == "status" && !confirmed
	variable := len(words) == 2 && words[0] == "variable" && (words[1] == profile.CILocal || words[1] == profile.CIHosted)
	if !status && !variable {
		return nil, errf(KindInvalidInput, "%s", ciUsage)
	}
	home, err := a.home()
	if err != nil {
		return nil, err
	}
	p, err := a.ciProfile(home, id, named, ciUsage)
	if err != nil {
		return nil, err
	}
	// Every local read the answer needs comes before the write, so a local failure leaves the repository as it was.
	settings, err := profile.LoadSettings(home)
	if err != nil {
		return nil, profileError(err)
	}
	merged, _, _ := profile.Explain(p.Layer, settings)
	ctx, stop := engexec.ShutdownSignalContext()
	defer stop()
	if variable {
		if err := a.setVariable(ctx, home, p, words[1], confirm, confirmed); err != nil {
			return nil, err
		}
	}
	setup := doctor.SetupFor(ctx, a.doctorEnv(home, p.Worktree), p, ciMode(merged))
	a.setupText(setup)
	return setup, nil
}

// ciProfile is the profile --profile names, else the current checkout's.
func (a *app) ciProfile(home, id string, named bool, usage string) (*profile.Profile, error) {
	var p *profile.Profile
	var err error
	if named {
		p, err = profile.Load(home, id)
	} else {
		top, gitErr := profile.Toplevel(a.env.dir)
		if gitErr != nil {
			return nil, errf(KindInvalidInput, "the current folder is not in a git checkout: name the profile with --profile=<id>\n%s", usage)
		}
		p, err = profile.ForWorktree(home, top)
	}
	if err != nil {
		return nil, profileError(err)
	}
	return p, nil
}

// setVariable sets p's repository's Actions variable for mode, once the
// operator confirmed it by naming the repository: without that, it changes
// nothing and says what it would change.
func (a *app) setVariable(ctx context.Context, home string, p *profile.Profile, mode, confirm string, confirmed bool) error {
	repo, _, err := p.GitHub()
	if err == nil && repo == "" {
		err = fmt.Errorf("the profile %s has no github.repo", p.Path)
	}
	if err != nil {
		return errf(KindInvalidInput, "%v", err)
	}
	c := doctor.VariableConfirm(repo, mode)
	if !confirmed || confirm != repo {
		said := ""
		if confirmed {
			said = fmt.Sprintf(" --confirm names %q, not the project's repository.", confirm)
		}
		return errf(KindInvalidInput, "%s%s Nothing was changed. %s To go ahead, name the repository: prodcaptain ci variable %s --profile=%s --confirm=%s",
			c.Title, said, c.Body, mode, p.ID, repo)
	}
	err = doctor.SetVariable(ctx, a.doctorEnv(home, p.Worktree), p, repo, mode)
	if err != nil {
		return errf(KindInvalidInput, "%s: %v", c.Title, err)
	}
	if mode == profile.CILocal {
		a.text("the Actions variable %s of %s is now %s", profile.LocalCIVariable, repo, profile.CILocal)
	} else {
		a.text("the Actions variable %s of %s is deleted", profile.LocalCIVariable, repo)
	}
	return nil
}

// ciMode is the CI mode a merged layer gives a run: hosted when no layer
// sets it.
func ciMode(merged profile.Layer) string {
	if merged.CI.Mode == profile.CILocal {
		return profile.CILocal
	}
	return profile.CIHosted
}

// chosenCI is the report of a change of ci.mode (#81): the CI setup of each
// project whose next run takes the mode from it, read at once, for the mode
// it now pins. For config set (only nil), every project that sets no mode of
// its own; for profile set, that project.
func (a *app) chosenCI(home string, only *profile.Profile) (*ciReport, error) {
	settings, err := profile.LoadSettings(home)
	if err != nil {
		return nil, profileError(err)
	}
	var list []*profile.Profile
	if only != nil {
		list = append(list, only)
	} else {
		if list, err = allProfiles(home); err != nil {
			return nil, profileError(err)
		}
		list = slices.DeleteFunc(list, func(p *profile.Profile) bool { return p.CI.Mode != "" })
	}
	modes := make([]string, len(list))
	for i, p := range list {
		merged, _, _ := profile.Explain(p.Layer, settings)
		modes[i] = ciMode(merged)
	}
	out := &ciReport{Mode: profile.CIHosted, Projects: []doctor.CISetup{}}
	if only != nil {
		out.Mode = modes[0]
	} else if settings.CI.Mode == profile.CILocal {
		out.Mode = profile.CILocal
	}
	if out.Mode == profile.CILocal {
		out.Notice = doctor.LocalCINotice
	}
	ctx, stop := engexec.ShutdownSignalContext()
	defer stop()
	out.Projects = doctor.SetupsFor(ctx, a.doctorEnv(home, ""), list, modes)
	return out, nil
}

// localSetups is, for Settings and config get, the CI setup of every project
// whose next run pins Local CI, read now; none reads GitHub when no project
// does.
func (a *app) localSetups(home string, settings profile.Layer) []doctor.CISetup {
	list, err := allProfiles(home)
	if err != nil {
		return []doctor.CISetup{}
	}
	list = slices.DeleteFunc(list, func(p *profile.Profile) bool {
		merged, _, _ := profile.Explain(p.Layer, settings)
		return ciMode(merged) != profile.CILocal
	})
	modes := make([]string, len(list))
	for i := range modes {
		modes[i] = profile.CILocal
	}
	ctx, stop := engexec.ShutdownSignalContext()
	defer stop()
	return doctor.SetupsFor(ctx, a.doctorEnv(home, ""), list, modes)
}

// allProfiles are the profiles under home, by id; one that can't be read is
// the profiles check's to report.
func allProfiles(home string) ([]*profile.Profile, error) {
	sums, err := profile.List(home)
	if err != nil {
		return nil, err
	}
	var list []*profile.Profile
	for _, s := range sums {
		if p, err := profile.Load(home, s.ID); err == nil {
			list = append(list, p)
		}
	}
	return list, nil
}

// noticeFirst prints, before a ci.mode command saves value, what Local CI
// means for the repository's pull requests, when the value makes a run use
// it: local, or, for a project (own), no mode of its own while the settings
// choose local. Settings asks first, with the same notice in the report.
func (a *app) noticeFirst(home, value string, own bool) error {
	local := value == profile.CILocal
	if !local && own && value == "" {
		settings, err := profile.LoadSettings(home)
		if err != nil {
			return profileError(err)
		}
		local = settings.CI.Mode == profile.CILocal
	}
	if local {
		a.text("%s", doctor.LocalCINotice)
	}
	return nil
}

// reportText prints a change of ci.mode's report: each affected project's
// setup. noticeFirst printed the notice before the change.
func (a *app) reportText(r *ciReport, all bool) {
	if all && len(r.Projects) == 0 {
		a.text("no project takes ci.mode from your settings: each sets its own")
	}
	for _, s := range r.Projects {
		a.setupText(s)
	}
}

// setupText prints one project's CI setup: whether it is ready, then each
// step that isn't done, with its fix, and the text a pull request adds.
func (a *app) setupText(s doctor.CISetup) {
	name := "project " + s.Project
	if s.Repo != "" {
		name += " (" + s.Repo + ")"
	}
	switch {
	case s.Mode == profile.CILocal && s.Ready:
		a.text("%s: Local CI is ready", name)
	case s.Mode == profile.CILocal:
		a.text("%s: Local CI is not ready", name)
	case s.Ready:
		a.text("%s: GitHub-hosted CI", name)
	default:
		a.text("%s: GitHub-hosted CI, and the repository is still set up for Local CI", name)
	}
	for _, st := range s.Steps {
		if st.Status == doctor.StepDone {
			continue
		}
		a.text("  %s: %s", st.Status, st.Message)
		if st.Fix != "" {
			a.text("    fix: %s", st.Fix)
		}
		if st.Text != "" {
			a.text("    text to add, in a pull request:\n%s", st.Text)
		}
	}
}
