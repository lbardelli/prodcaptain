package checks

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/profile"
)

// requiredRe is an issue's line that adds checks to the profile's required
// ones (J3.1): "Required checks: sql, e2e", as a list item too.
var requiredRe = regexp.MustCompile(`(?mi)^[ \t]*(?:[-*][ \t]+)?Required checks:[ \t]*(.*)$`)

// RequiredByIssue are the check IDs the issue body lists on its
// "Required checks:" lines, in order, each once: separated by commas or
// spaces, in backticks or not. "none" lists none.
func RequiredByIssue(body string) []string {
	var ids []string
	for _, m := range requiredRe.FindAllStringSubmatch(strings.ReplaceAll(body, "\r", ""), -1) {
		for _, id := range strings.FieldsFunc(m[1], func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '`' }) {
			id = strings.TrimRight(id, ".;")
			if id != "" && !strings.EqualFold(id, "none") && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// IssueRequired are the check IDs the run's issues require: develop-issue's
// issue, as fetch.issue wrote it, or the issues review-pr's pull request
// closes, as fetch.pr wrote them. A run that fetched neither has none.
func IssueRequired(runDir string) ([]string, error) {
	issue, err := fetch.ReadIssue(runDir)
	if err == nil {
		return RequiredByIssue(issue.Body), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	closing, ok, err := fetch.ReadClosingIssues(runDir)
	if err != nil || !ok {
		return nil, err
	}
	var ids []string
	for _, c := range closing {
		for _, id := range RequiredByIssue(c.Body) {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

// UnknownRequired names each of ids that no check of list is, or that list
// marks not applicable: a check the issue requires must be one the profile
// runs.
func UnknownRequired(ids []string, list []profile.Check) []string {
	var bad []string
	for _, id := range ids {
		i := slices.IndexFunc(list, func(c profile.Check) bool { return c.ID == id })
		switch {
		case i < 0:
			bad = append(bad, fmt.Sprintf("%s (the profile has no such check)", id))
		case list[i].NotApplicableReason != nil:
			bad = append(bad, fmt.Sprintf("%s (the profile marks it not applicable: %s)", id, *list[i].NotApplicableReason))
		}
	}
	return bad
}

// requiredSet are the IDs of the checks the run must pass: the profile's
// required ones and those its issues add.
func requiredSet(runDir string, list []profile.Check) (map[string]bool, []string, error) {
	extra, err := IssueRequired(runDir)
	if err != nil {
		return nil, nil, err
	}
	set := map[string]bool{}
	for _, c := range list {
		if c.Required {
			set[c.ID] = true
		}
	}
	for _, id := range extra {
		set[id] = true
	}
	return set, extra, nil
}
