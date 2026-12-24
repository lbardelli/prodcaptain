package app

import (
	"slices"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/factory/design"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/factory/onboarding"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
)

// runContract is one contract document as the Run screen of a completed
// onboarding lists it (J1b.8, #182): its role, path and approval state now,
// whether it is missing, whether the run drafted it, and the project that
// holds it.
type runContract struct {
	Role    string `json:"role"`
	Path    string `json:"path"`
	State   string `json:"state"`
	Missing bool   `json:"missing,omitempty"`
	Drafted bool   `json:"drafted,omitempty"`
	Project string `json:"project"`
}

// contractsFacts are the project's contracts as a run's next step reads them
// now (#182): for a completed onboarding, each document and the action that
// sets them up, nil when every one is mapped, exists and is approved; for a
// run blocked on the contract setup, whether the setup is done.
type contractsFacts struct {
	list  []runContract
	setup *contract.SetupAction
	// mapped is true when the project, or the one holding its contracts,
	// maps a contract role now.
	mapped bool
	// planThere is Plan it in <holder>, for a design run blocked by an agent
	// whose step runs again, when another project holds the contracts now:
	// the step, which changes them, can't succeed here.
	planThere *contract.SetupAction
}

// runContracts are the contracts facts of the run info: those of a
// completed onboarding, of a run parked on the contract setup, and of a run
// blocked by an agent whose step runs again; nil for any other run, or when
// the project's contracts can't be read, so the run's own record is shown.
func (a *app) runContracts(info runs.Info) *contractsFacts {
	_, parkSetup := contract.SetupOf(info.Park)
	_, rerun := handoff.RerunOf(info.Park)
	blocked := info.Status == string(model.ParkBlocked) && (parkSetup || rerun)
	completed := info.Status == runs.Completed && info.Workflow == onboardProject && info.Dir != ""
	if !blocked && !completed {
		return nil
	}
	home, err := a.home()
	if err != nil {
		return nil
	}
	p, err := profile.Load(home, info.Project)
	if err != nil {
		return nil
	}
	pr, err := p.Project()
	if err != nil {
		return nil
	}
	src, docs, err := a.contractSource(home, p, pr)
	if err != nil {
		return nil
	}
	c := &contractsFacts{setup: contract.Setup(src, docs), mapped: src.Mapped(), list: []runContract{}}
	if rerun && src.Linked() && info.Workflow == onboarding.FeatureIntake && info.Dir != "" {
		if a, err := design.PlanThere(src, p.ID, info.Dir); err == nil {
			c.planThere = &a
		}
	}
	if !completed {
		return c
	}
	n, ok, err := onboarding.ReadNext(info.Dir)
	if err != nil || !ok {
		return nil
	}
	drafted := map[string]bool{}
	for _, d := range n.Contracts {
		drafted[d.Path] = d.Drafted
	}
	for _, d := range docs {
		c.list = append(c.list, runContract{Role: d.Role, Path: d.Path, State: d.State, Missing: d.Missing, Drafted: drafted[d.Path], Project: src.ID()})
	}
	return c
}

// withContracts sets f's contracts facts to c, and, for a completed
// onboarding, its next actions to what the contracts allow now (#182): the
// contract setup first, in the project that holds them, while one isn't
// mapped, written or approved, and Feature intake only once every one is
// approved: any Feature intake action, recorded by this build or an older
// one. Without facts, the actions the run recorded stay.
func withContracts(f runFacts, c *contractsFacts) runFacts {
	f.contracts = c
	if c == nil || len(f.next) == 0 {
		return f
	}
	var next []nextAction
	for _, n := range f.next {
		if n.ID == onboarding.ContractsID || n.Workflow == onboarding.FeatureIntake && c.setup != nil {
			continue
		}
		next = append(next, n)
	}
	if s := c.setup; s != nil {
		n := nextAction{ID: onboarding.ContractsID, Label: s.Label, Workflow: s.Workflow, Values: s.Values, Why: s.Why}
		if s.Linked {
			n.Project, n.Worktree = s.Project, s.Worktree
			n.Label += " in " + s.Project
		}
		first := ""
		if len(next) > 0 {
			first = next[0].Workflow
		}
		next = slices.Insert(next, onboarding.SetupAt(s.Workflow, first), n)
	}
	f.next = next
	return f
}

// facts are the run info's facts beyond its row (rowFacts): the documents it
// still needs approved, and its project's contracts now.
func (a *app) facts(f runFacts, info runs.Info) runFacts {
	return withContracts(withPending(f, a.pendingApprovals(info)), a.runContracts(info))
}
