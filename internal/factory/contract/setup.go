package contract

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/steps"
)

// RolesName is the built-in that checks, before any agent step, that the
// project has contract roles to read and write: its own, or the linked
// project's (#182).
const RolesName = "contract.roles"

// The labels of the contract setup actions (#182): never Plan a new feature,
// which the contracts must be approved for first.
const (
	SetupLabel   = "Set up contracts"
	ApproveLabel = "Review and approve the contracts"
)

// OnboardWorkflow is the workflow that creates or maps a project's contracts,
// or links the project that holds them: Onboard existing project, which
// reassesses an active project (J1b).
const OnboardWorkflow = "onboard-project"

// SetupAction is the action that sets up a project's contracts (#182): Start
// a run of Workflow, prefilled with Values, in the project Project, whose
// checkout is Worktree. Linked marks a project other than the one whose
// screen or run offers it: the action opens there.
type SetupAction struct {
	Label    string            `json:"label"`
	Workflow string            `json:"workflow"`
	Values   map[string]string `json:"values"`
	Project  string            `json:"project"`
	Worktree string            `json:"worktree"`
	Linked   bool              `json:"linked"`
	Why      string            `json:"why"`
}

// Command is the CLI command that starts the action, in its project.
func (a SetupAction) Command() string {
	cmd := "prodcaptain run " + a.Workflow
	for _, k := range slices.Sorted(maps.Keys(a.Values)) {
		cmd += " " + ShellWord(k+"="+a.Values[k])
	}
	if a.Linked {
		return "in " + a.Worktree + ", `" + cmd + "`"
	}
	return "`" + cmd + "`"
}

// ShellWord is s as one shell word: as it is when the shell reads it so,
// else in single quotes.
func ShellWord(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.,/:=@+", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Setup is what a project's contracts need before a feature can be planned
// on them (#182): nil when every document is mapped, exists and is approved
// at its current revision. docs are the source's documents (Documents).
//
//   - With no contract role mapped, onboarding (a reassessment) creates the
//     contracts, maps the documents the project has, or links the project
//     that holds them.
//   - With a mapped document missing, onboarding drafts it.
//   - With documents that need approval, approve-contracts reviews them.
//
// Each opens in the project that holds the contracts.
func Setup(src Source, docs []Doc) *SetupAction {
	a := SetupAction{Values: map[string]string{}, Project: src.ID(), Worktree: src.Worktree(), Linked: src.Linked()}
	where := ""
	if src.Linked() {
		where = " " + src.Where()
	}
	var missing, need []string
	for _, d := range docs {
		switch {
		case d.Missing:
			missing = append(missing, d.Path)
		case d.NeedsApproval():
			need = append(need, d.Path)
		}
	}
	switch {
	case !src.Mapped():
		a.Label, a.Workflow = SetupLabel, OnboardWorkflow
		a.Why = "No contract documents are mapped" + where + ". Onboarding creates them from its assessment, maps the documents the project has, or links the project that holds them."
	case len(missing) > 0:
		a.Label, a.Workflow = SetupLabel, OnboardWorkflow
		a.Why = fmt.Sprintf("%d contract documents are missing%s: %s. Onboarding drafts them, and its contracts gate approves them.", len(missing), where, strings.Join(missing, ", "))
		if len(missing) == 1 {
			a.Why = "The contract document " + missing[0] + " is missing" + where + ". Onboarding drafts it, and its contracts gate approves it."
		}
	case len(need) > 0:
		a.Label, a.Workflow = ApproveLabel, ApproveWorkflow
		a.Values["documents"] = strings.Join(need, ",")
		a.Why = fmt.Sprintf("%d contract documents need approval%s: %s.", len(need), where, strings.Join(need, ", "))
		if len(need) == 1 {
			a.Why = "The contract document " + need[0] + " needs approval" + where + "."
		}
	default:
		return nil
	}
	return &a
}

// SetupPark is what contract.roles' blocked outcome records as the run's park
// data: the action that sets the contracts up.
type SetupPark struct {
	ContractSetup *SetupAction `json:"contract_setup"`
}

// SetupOf is the contract setup a blocked run's park p records, if any.
func SetupOf(p *model.Park) (SetupAction, bool) {
	if p == nil || p.Kind != model.ParkBlocked || p.Data == nil {
		return SetupAction{}, false
	}
	data, err := json.Marshal(p.Data)
	if err != nil {
		return SetupAction{}, false
	}
	var park SetupPark
	if json.Unmarshal(data, &park) != nil || park.ContractSetup == nil || park.ContractSetup.Workflow == "" {
		return SetupAction{}, false
	}
	return *park.ContractSetup, true
}

// roles is contract.roles (J2.1), feature intake's first step, before its
// claim and every agent step: the project, or the project that holds its
// contracts, must map contract roles, so that the design has documents to
// read and write. With none, the run parks as blocked on the contract setup
// (SetupPark), which a resume checks again: the run keeps its goal or issue.
// A link that can't be followed fails the step with its fix. Captures:
// project, the id of the project that holds the contracts, and linked.
func (r *run) roles(_ context.Context) (steps.Result, error) {
	src, err := r.source()
	if err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"project": src.ID(), "linked": fmt.Sprint(src.Linked())}
	if src.Mapped() {
		return steps.Result{Outcome: steps.OK(), Output: captures, Captures: captures}, nil
	}
	setup := Setup(src, nil)
	whose := "the profile " + r.profile.ID + " maps no contract documents (context.docs is empty) and names no project that holds them (context.contracts_project)"
	if src.Linked() {
		whose = "the profile " + src.ID() + ", which holds the contracts of " + r.profile.ID + ", maps no contract documents"
	}
	reason := whose + ", so the design has no contracts to read or write"
	next := "set up the contracts with " + SetupLabel + ": " + setup.Command() + ", then `prodcaptain resume " + r.in.RunID() + "`, which keeps the run's goal"
	return steps.Result{Outcome: steps.Blocked(reason, next), Output: SetupPark{ContractSetup: setup}}, nil
}
