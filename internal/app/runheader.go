package app

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/audit"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/runs"
)

// runIssue is the GitHub issue a run works on, as the Run screen's header
// names it (#320): its number, from the run's issue parameter, and its title
// once the run's saved files give it. Every value is read from local files,
// so a refresh makes no GitHub request.
type runIssue struct {
	Number int    `json:"number"`
	Title  string `json:"title,omitempty"`
}

// issueOf is the issue the run info works on, or nil for a run without a
// single issue, as a milestone run or a journey builder. The title is the
// one fetch.issue saved in the run's folder; before that, as for a run that
// blocks at preflight, a milestone child's comes from its milestone run's
// ledger, among all, and a run with neither shows its number only.
func issueOf(info runs.Info, all []runs.Info) *runIssue {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(info.Params["issue"]), "#"))
	if err != nil || n <= 0 {
		return nil
	}
	is := &runIssue{Number: n}
	if info.Dir != "" {
		if saved, err := fetch.ReadIssue(info.Dir); err == nil && saved.Number == n && saved.Title != "" {
			is.Title = saved.Title
			return is
		}
	}
	if info.Within == "" {
		return is
	}
	for _, parent := range all {
		if parent.ID != info.Within || parent.Project != info.Project || parent.Dir == "" {
			continue
		}
		led, err := milestone.ReadLedger(parent.Dir)
		if err != nil {
			break
		}
		for _, it := range led.Items {
			if it.Issue == n && it.Title != "" {
				is.Title = it.Title
			}
		}
		break
	}
	return is
}

// startedAt is when the run first started, as the first run_start event of
// its event log records it: a resume records another, which doesn't move
// the run's start (#320). "" when the log records none, as for a run whose
// driver hasn't started, or a log that can't be read.
func startedAt(log []byte) string {
	lines := bufio.NewScanner(bytes.NewReader(log))
	lines.Buffer(nil, 32*1024*1024)
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		record, err := audit.ParseRecord(lines.Bytes())
		if err != nil {
			return ""
		}
		if record.Type == audit.EventRunStart && len(record.Path) == 0 {
			return record.Timestamp
		}
	}
	return ""
}
