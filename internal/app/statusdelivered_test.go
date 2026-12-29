package app

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"prodcaptain"
	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/checks"
	"prodcaptain/internal/factory/review"
)

// J3.5 and J3.10 (#289): `prodcaptain status <run>` prints each check of the
// run's last certified tree with its skipped tests, and the criteria the run
// couldn't confirm, until each has its outcome; its --json view carries
// check_tree, checks[].skipped and criteria.
func TestStatusShowsSkippedTestsAndCriteria(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	snapshot := filepath.Join(dir, stateio.SnapshotDir, "schemas")
	if err := os.MkdirAll(snapshot, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(prodcaptain.Content, "schemas/check-result.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, sha := strings.Repeat("b", 40), strings.Repeat("a", 40)
	exit := 0
	result, err := json.Marshal(checks.Result{ID: "go-test", Command: "go test -json ./...", Exit: &exit, Status: checks.StatusPass,
		HeadSHA: sha, TreeSHA: tree, ProfileSHA256: strings.Repeat("c", 64)})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	files[filepath.Join(stateio.SnapshotDir, "schemas", "check-result.json")] = string(data)
	files[filepath.Join(checks.CertDir, tree, "go-test.json")] = string(result)
	files[filepath.Join(checks.CertDir, tree, "go-test.skipped.json")] = `{"known": true, "tests": ["TestDevicesLive (prodcaptain/internal/device)"]}`
	files[review.CriteriaFile] = `{"issue": 7, "pr": 12, "criteria": [{"n": 1, "criterion": "The app launches on a real Mac", "outcome": null, "note": ""}]}`
	writeFiles(t, dir, files)

	var out strings.Builder
	view := runView{}
	if err := (&app{out: &out}).showDelivered(&view, "r1", dir); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"checks on the tree " + tree + ":",
		"go-test: PASS; 1 test skipped: TestDevicesLive (prodcaptain/internal/device)",
		"1 criteria not confirmed: record each outcome with `prodcaptain criteria r1 <n> confirmed|not-met [--note=<text>]`",
		"1. The app launches on a real Mac: not confirmed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, out.String())
		}
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		CheckTree string `json:"check_tree"`
		Checks    []struct {
			ID      string `json:"id"`
			Skipped *struct {
				Known bool     `json:"known"`
				Tests []string `json:"tests"`
			} `json:"skipped"`
		} `json:"checks"`
		Criteria []struct {
			Outcome *string `json:"outcome"`
		} `json:"criteria"`
	}
	if err := json.Unmarshal(encoded, &back); err != nil {
		t.Fatal(err)
	}
	known := len(back.Checks) == 1 && back.Checks[0].Skipped != nil && back.Checks[0].Skipped.Known &&
		len(back.Checks[0].Skipped.Tests) == 1 && back.Checks[0].Skipped.Tests[0] == "TestDevicesLive (prodcaptain/internal/device)"
	if back.CheckTree != tree || !known {
		t.Errorf("--json = %s; want check_tree %s and go-test's skipped test", encoded, tree)
	}
	if len(back.Criteria) != 1 || back.Criteria[0].Outcome != nil {
		t.Errorf("--json criteria = %s; want criterion 1 not confirmed", encoded)
	}

	// Once its outcome is recorded, status shows it in place of not confirmed.
	if _, err := review.RecordCriterion(dir, 1, review.CriterionNotMet, "fails on macOS 26"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := (&app{out: &out}).showDelivered(&runView{}, "r1", dir); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); strings.Contains(text, "not confirmed") || !strings.Contains(text, "1. The app launches on a real Mac: not-met (fails on macOS 26)") {
		t.Errorf("status after the outcome:\n%s", text)
	}
}
