package app

import (
	"fmt"
	"time"

	"prodcaptain/internal/engine/model"
	"prodcaptain/internal/factory/milestone"
	"prodcaptain/internal/runs"
)

// quotaWait is a milestone run's wait for its account's usage limit to reset
// (J3b.3, #218): the issue whose child run parked on quota, that run, and
// when the milestone run resumes it.
type quotaWait struct {
	Issue   int    `json:"issue"`
	Title   string `json:"title"`
	Child   string `json:"child"`
	RetryAt string `json:"retry_at,omitempty"`
}

// quotaWaitOf is the wait of the milestone run info, or nil: while it runs,
// the item of items it delivers whose child run is parked on quota. A
// milestone run that doesn't run waits no more.
func quotaWaitOf(info runs.Info, items []milestone.Item) *quotaWait {
	if info.Workflow != milestone.Workflow || info.Status != runs.Running {
		return nil
	}
	home, ok := runs.HomeOf(info.Dir)
	if !ok {
		return nil
	}
	for _, it := range items {
		if it.State != milestone.StateDelivering || it.Child == "" {
			continue
		}
		dir, err := runs.Find(home, it.Child)
		if err != nil {
			continue
		}
		if child, err := runs.Status(dir); err == nil && child.Status == string(model.ParkQuota) {
			return &quotaWait{Issue: it.Issue, Title: it.Title, Child: it.Child, RetryAt: it.RetryAt}
		}
	}
	return nil
}

// waitedOnBy is the running milestone run that waits out the usage limit the
// run info is parked on, and then resumes it by itself, with that wait: ""
// and nil for any other run. Its operator has nothing to resume (#218).
func waitedOnBy(info runs.Info) (string, *quotaWait) {
	if info.Within == "" || info.Status != string(model.ParkQuota) {
		return "", nil
	}
	home, ok := runs.HomeOf(info.Dir)
	if !ok {
		return "", nil
	}
	dir, err := runs.Find(home, info.Within)
	if err != nil {
		return "", nil
	}
	parent, err := runs.Status(dir)
	if err != nil || parent.Workflow != milestone.Workflow || parent.Status != runs.Running {
		return "", nil
	}
	led, err := milestone.ReadLedger(dir)
	if err != nil {
		return "", nil
	}
	for _, it := range led.Items {
		if it.Child == info.ID && it.State == milestone.StateDelivering {
			return parent.ID, &quotaWait{Issue: it.Issue, Title: it.Title, Child: it.Child, RetryAt: it.RetryAt}
		}
	}
	return "", nil
}

// at is when the wait ends, in local time, or "" when the ledger doesn't say.
func (w *quotaWait) at() string {
	t, err := time.Parse(time.RFC3339, w.RetryAt)
	if err != nil {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04 MST")
}

// until is ", until <time>", or "" when the time is unknown.
func (w *quotaWait) until() string {
	if at := w.at(); at != "" {
		return ", until " + at
	}
	return ""
}

// reason is the waiting issue's line in the milestone run's output.
func (w *quotaWait) reason() string {
	return fmt.Sprintf("the run waits for the account's usage limit to reset%s; then it resumes %s, which delivers #%d, by itself. Stop ends the wait", w.until(), w.Child, w.Issue)
}

// step is the next step of the milestone run that waits.
func (w *quotaWait) step(f runFacts) nextStep {
	return nextStep{Headline: "Waiting for the account's usage limit to reset",
		Line: fmt.Sprintf("%sIt waits%s, then resumes #%d %s by itself. Nothing for you to do; Stop ends the wait.", f.position(), w.until(), w.Issue, w.Title),
		Tone: toneWorking}
}

// childStep is the next step of the run the milestone run parent waits on.
func (w *quotaWait) childStep(parent string) nextStep {
	return nextStep{Headline: "The milestone run resumes this run",
		Line: fmt.Sprintf("The run %s waits for the account's usage limit to reset%s, then resumes this run by itself. Nothing for you to do; Stop on %s ends the wait.", parent, w.until(), parent),
		Tone: toneWorking}
}

// childNext is the next action status prints for the run the milestone run
// parent waits on.
func (w *quotaWait) childNext(parent string) string {
	return fmt.Sprintf("nothing for you to do: the milestone run %s waits for the account's usage limit to reset%s, then resumes this run by itself (`prodcaptain status %s`)", parent, w.until(), parent)
}

// displayOf is the run's display status: a run a milestone run waits on is
// ProdCaptain's to resume, so it shows as running, not as waiting for you.
func displayOf(info runs.Info, f runFacts) string {
	if f.waitedBy != "" {
		return displayRunning
	}
	return displayStatus(info.Status)
}
