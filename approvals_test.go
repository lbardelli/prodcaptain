package prodcaptain_test

import (
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/doctor"
	"prodcaptain/internal/engine/loader"
	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/engine/workflowcatalog"
	"prodcaptain/internal/factory/contract"
)

// approvalCheckers are the built-ins that check that contracts are approved
// at their current revision and park the run blocked when one isn't. Each
// records the documents an approval resolves in its park's data, which
// Go's next step reads (contract.Approvable) to make Review and approve n
// documents the run's main action (J11.3). Each is tested by the test named.
var approvalCheckers = map[string]string{
	contract.CheckName:   "internal/factory/contract TestApproveForBlockedRun, TestCheckImplementedDrift",
	doctor.PreflightName: "internal/doctor TestPreflightRunChecks; internal/factory TestDevelopIssueContinuesAfterApproval",
}

// approvalSteps are the shipped steps that check contract approvals, as
// "<file> <step>", each with the test that shows its park leads to Review and
// approve: a step added to a workflow fails TestEveryApprovalCheckLeadsToApproval
// until it is listed here with its test.
var approvalSteps = map[string]string{
	"workflows/develop-issue-v1.0.yaml preflight":            "internal/factory TestDevelopIssueContinuesAfterApproval",
	"workflows/develop-issue-v1.0.yaml contract":             "internal/factory/contract TestApproveForBlockedRun",
	"workflows/develop-issue-v1.0.yaml contract-implemented": "internal/factory/contract TestCheckImplementedDrift",
	"workflows/review-pr-v1.0.yaml contract":                 "internal/factory/contract TestApproveForBlockedRun",
	"workflows/review-cycle-v1.0.yaml contract-implemented":  "internal/factory/contract TestCheckImplementedDrift",
}

// checksApprovals reports whether a step checks contract approvals and parks
// on them: contract.check, unless approvable (the onboarding hand-off's,
// which never parks), or preflight with contracts.approved among its checks.
func checksApprovals(s *model.Step) bool {
	switch s.Builtin {
	case contract.CheckName:
		return s.With["approvable"] != "true"
	case doctor.PreflightName:
		for c := range strings.SplitSeq(s.With["checks"], ",") {
			if strings.TrimSpace(c) == doctor.ContractsCheck {
				return true
			}
		}
	}
	return false
}

// J11.3: every shipped workflow step that checks contract approvals is one
// of the built-ins that record what an approval resolves, and is listed with
// the test that covers it, so none ships whose blocked run offers only
// Resume.
func TestEveryApprovalCheckLeadsToApproval(t *testing.T) {
	t.Parallel()
	found := map[string]bool{}
	err := fs.WalkDir(prodcaptain.Content, "workflows", func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !workflowcatalog.HasYAMLExtension(file) {
			return err
		}
		for _, f := range flatten(t, prodcaptain.Content, file, parse(t, prodcaptain.Content, file).Steps, map[string]bool{}) {
			if checksApprovals(f.step) {
				found[f.file+" "+f.step.ID] = true
				if _, ok := approvalCheckers[f.step.Builtin]; !ok {
					t.Errorf("%s: %s checks contract approvals with %s, which records no approvable documents", f.file, f.step.ID, f.step.Builtin)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range slices.Sorted(maps.Keys(found)) {
		if _, ok := approvalSteps[step]; !ok {
			t.Errorf("%s checks contract approvals and no test covers its Review and approve: add it to approvalSteps with one", step)
		}
	}
	for _, step := range slices.Sorted(maps.Keys(approvalSteps)) {
		if !found[step] {
			t.Errorf("approvalSteps lists %s, which no shipped workflow has", step)
		}
	}

	// The walk finds each kind of step that checks approvals, and leaves the
	// hand-off's approvable check out.
	probe := "name: probe\nsteps:\n  - id: pre\n    builtin: preflight.run\n    with:\n      checks: gh.auth, contracts.approved\n" +
		"  - id: check\n    builtin: contract.check\n" +
		"  - id: handoff\n    builtin: contract.check\n    with:\n      approvable: \"true\"\n" +
		"  - id: other\n    builtin: preflight.run\n    with:\n      checks: gh.auth\n"
	w, err := loader.ParseWorkflowSource([]byte(probe), "probe-v1.0.yaml", loader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range flatten(t, prodcaptain.Content, "probe-v1.0.yaml", w.Steps, map[string]bool{}) {
		if checksApprovals(f.step) {
			got = append(got, f.step.ID)
		}
	}
	if !slices.Equal(got, []string{"pre", "check"}) {
		t.Errorf("the probe's steps that check approvals: %v; want pre and check", got)
	}
}
