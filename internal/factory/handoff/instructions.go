package handoff

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"prodcaptain/internal/schema"
)

// Check reads data as a handoff and checks it against the handoff schema in
// schemas, a run's snapshot or the schemas this build ships. fault is what
// is wrong with the handoff, nil when it is valid; err means it could not be
// checked, as with an unreadable schema, which no new handoff fixes.
func Check(schemas fs.FS, data []byte) (h Handoff, fault, err error) {
	// Parsed here first: to the validator, a document that is not JSON is an
	// error like an unreadable schema.
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return h, fmt.Errorf("not a JSON document: %w", err), nil
	}
	if err := schema.Validate(schemas, "handoff", data); err != nil {
		var faults schema.Errors
		if !errors.As(err, &faults) {
			return h, nil, err
		}
		return h, faults, nil
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return h, err, nil // a repeated key, say, whose first value has the wrong type
	}
	return h, nil, nil
}

// The minimal valid handoffs the contract block shows an agent: one done and
// one blocked, each with every key of the handoff schema.
const (
	ExampleDone = `{
  "status": "done",
  "reason": null,
  "summary": "Wrote docs/research.md. Checks: go-test passed.",
  "addressed_ids": [],
  "db_changes": [],
  "operator_actions": [],
  "assumptions": [{"text": "The CLI is the only entry point.", "source": "docs/architecture.md#Components"}],
  "follow_ups": [],
  "guide_disposition": {"status": "not_needed", "detail": "No user-facing change."},
  "production_evidence": [],
  "release_checks_due": [],
  "unfixed_problems": [],
  "criteria_not_confirmed": [],
  "review": null
}`
	ExampleBlocked = `{
  "status": "blocked",
  "reason": "missing input: docs/brief.md",
  "summary": "Stopped before any change: the brief the skill reads is missing.",
  "addressed_ids": [],
  "db_changes": [],
  "operator_actions": [],
  "assumptions": [],
  "follow_ups": [],
  "guide_disposition": null,
  "production_evidence": [],
  "release_checks_due": [],
  "unfixed_problems": [],
  "criteria_not_confirmed": [],
  "review": null
}`
)

// unreviewed drops the field of #326 from an example, and unreported the
// fields of #289, for a snapshot whose schema predates them.
var (
	unreviewed = strings.NewReplacer(",\n  \"review\": null", "")
	unreported = strings.NewReplacer(",\n  \"unfixed_problems\": [],\n  \"criteria_not_confirmed\": []", "")
)

// Instructions is what the contract block says of the handoff whenever it
// asks for one: the handoff schema in schemas, a run's snapshot, which is
// never a file of the worktree; the rules the schema alone doesn't state;
// and the two examples, each shown only while that schema accepts it, as a
// snapshot from an earlier build may not.
func Instructions(schemas fs.FS) (string, error) {
	raw, err := fs.ReadFile(schemas, "schemas/handoff.json")
	if err != nil {
		return "", fmt.Errorf("read the handoff schema: %w", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", fmt.Errorf("the handoff schema: %w", err)
	}
	var s strings.Builder
	s.WriteString("The handoff schema, `handoff`, as this run's snapshot holds it (it is not a\n")
	s.WriteString("file of the worktree: use this copy):\n\n")
	s.WriteString("```json\n" + compact.String() + "\n```\n\n")
	s.WriteString("Rules the schema alone doesn't state:\n")
	s.WriteString("- Write every key the schema requires, an empty list as [].\n")
	s.WriteString("- `summary` is not blank.\n")
	s.WriteString("- `status` \"done\": `reason` is null, and `guide_disposition` is an object,\n")
	s.WriteString("  {\"status\": \"updated\", \"detail\": \"<the sections>\"} or\n")
	s.WriteString("  {\"status\": \"not_needed\", \"detail\": \"<why>\"}, its detail not blank.\n")
	s.WriteString("- `status` \"blocked\": `reason` is one line, not blank; `guide_disposition`\n")
	s.WriteString("  may be null.\n")
	// A snapshot from an earlier build may lack these fields (#103, #25).
	if notes, err := schema.Declares(schemas, "handoff", "assumptions", "follow_ups"); err != nil {
		return "", err
	} else if notes {
		s.WriteString("- Each item of `assumptions` is an object, {\"text\": \"...\", \"source\": \"<path>#<section>\"\n")
		s.WriteString("  or null}, never a string. Each item of `follow_ups` is one line, not blank.\n")
	}
	if evidence, err := schema.Declares(schemas, "handoff", "production_evidence", "release_checks_due"); err != nil {
		return "", err
	} else if evidence {
		s.WriteString("- Every field of an item of `production_evidence` or `release_checks_due` is\n")
		s.WriteString("  not blank.\n")
	}
	reported, err := schema.Declares(schemas, "handoff", "unfixed_problems", "criteria_not_confirmed")
	if err != nil {
		return "", err
	}
	if reported {
		s.WriteString("- `unfixed_problems`: each problem you found and didn't fix, such as one\n")
		s.WriteString("  outside the issue or your findings, one line each: the review takes each\n")
		s.WriteString("  one up. Never leave one only in `summary`.\n")
		s.WriteString("- `criteria_not_confirmed`: each acceptance criterion of the issue you\n")
		s.WriteString("  couldn't confirm, such as one that needs a real device, one line each:\n")
		s.WriteString("  the pull request then doesn't close the issue.\n")
	}
	review, err := schema.Declares(schemas, "handoff", "review")
	if err != nil {
		return "", err
	}
	if review {
		s.WriteString("- `review`: null, except in a fix round of the review cycle. `description` is the Summary of ProdCaptain's block of\n")
		s.WriteString("  the pull request's description as it must read, in full, or null to leave\n")
		s.WriteString("  it: ProdCaptain writes it, never you. `proof`: for each finding whose\n")
		s.WriteString("  remedy is evidence you produced, such as a command's result, the evidence.\n")
		// A snapshot that predates #344 doesn't declare corrections.
		if raw, err := fs.ReadFile(schemas, "schemas/handoff.json"); err == nil && bytes.Contains(raw, []byte(`"corrections"`)) {
			s.WriteString("  `corrections`: to replace or remove one exact line of another section of\n")
			s.WriteString("  ProdCaptain's block, `{finding_id, section, line, replacement}` (null removes).\n")
		}
		s.WriteString("  `missing_evidence`: for each finding all that is left of which is evidence\n")
		s.WriteString("  for an acceptance criterion that no step of the run can produce (never one\n")
		s.WriteString("  a registered check can), the criterion, what is missing and why.\n")
		s.WriteString("  `operator_needed`: for each finding no step can fix, what the operator has\n")
		s.WriteString("  to do. Fix the other findings all the same, and hand off done.\n")
	}
	for _, ex := range []struct{ name, doc string }{{"done", ExampleDone}, {"blocked", ExampleBlocked}} {
		if !review {
			ex.doc = unreviewed.Replace(ex.doc)
		}
		if !reported {
			ex.doc = unreported.Replace(ex.doc)
		}
		if _, fault, err := Check(schemas, []byte(ex.doc)); err != nil {
			return "", err
		} else if fault != nil {
			continue
		}
		fmt.Fprintf(&s, "\nA minimal valid %s handoff:\n\n```json\n%s\n```\n", ex.name, ex.doc)
	}
	return strings.TrimSuffix(s.String(), "\n"), nil
}
