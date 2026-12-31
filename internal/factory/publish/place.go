package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/steps"
)

// projectItem is one item of a Project, as gh project item-list gives it.
type projectItem struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Content struct {
		URL string `json:"url"`
	} `json:"content"`
}

// place is publish.place (J7.3): it adds each
// published issue that isn't in the profile's github.project yet, and sets
// an empty Status to github.project.status (Backlog by default). It needs a
// complete ledger, of the record still current. Without a github.project
// nothing is placed. A gh failure, such as a token without the project
// scope, which doctor checks, fails the step: a resume places the rest once
// it is fixed, and the issues stay published.
// It records the Project, its link and the Status in PlacementFile (#190).
// With: kind, and plan and review for a plan. Captures: added, status_set and
// result (placed, or skipped without a Project).
func (p *publication) place(ctx context.Context) (steps.Result, error) {
	rec, err := p.approved()
	if err != nil {
		return steps.Result{}, err
	}
	led, err := ReadLedger(p.in.RunDir)
	complete := err == nil && !led.Partial && len(led.Items) == len(rec.Items)
	for i := 0; complete && i < len(led.Items); i++ {
		complete = done(led.Items[i].Status) && matches(rec.Items[i], led.Items[i])
	}
	if !complete {
		return steps.Result{}, p.refuse("publish every item with publish.issues first", "the ledger is partial: every item must be created or reused before Project placement")
	}
	c := p.projectFor(rec.Binding)
	if c == nil || c.Owner == "" || c.Number < 1 {
		return ok(map[string]string{"added": "0", "status_set": "0", "result": "skipped"}, nil), nil
	}
	status := c.Status
	if status == "" {
		status = DefaultStatus
	}
	number := strconv.Itoa(c.Number)
	out, err := p.gh.Read(ctx, "project", "view", number, "--owner", c.Owner, "--format", "json")
	if err != nil {
		return steps.Result{}, err
	}
	var proj struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal(out, &proj); err != nil || proj.ID == "" {
		return steps.Result{}, p.refuse("check `gh project view "+number+" --owner "+c.Owner+"`", "gh printed no Project ID")
	}
	out, err = p.gh.Read(ctx, "project", "item-list", number, "--owner", c.Owner, "--format", "json", "--limit", "10000")
	if err != nil {
		return steps.Result{}, err
	}
	var list struct {
		Items []projectItem `json:"items"`
	}
	if err := json.Unmarshal(out, &list); err != nil || list.Items == nil {
		return steps.Result{}, p.refuse("check `gh project item-list "+number+" --owner "+c.Owner+"`", "gh printed no list of the Project's items")
	}
	present := map[string]projectItem{}
	for _, it := range list.Items {
		present[it.Content.URL] = it
	}
	added := 0
	var empty []string // the items of ours with no Status
	for _, li := range led.Items {
		it, ok := present[*li.URL]
		if !ok {
			out, err := p.gh.Do(ctx, ghx.Request{Args: []string{"project", "item-add", number, "--owner", c.Owner, "--url", *li.URL, "--format", "json"}, Write: true})
			if err != nil {
				return steps.Result{}, err
			}
			p.written()
			if err := json.Unmarshal(out, &it); err != nil || it.ID == "" {
				return steps.Result{}, p.refuse("check the Project for "+*li.URL, "gh added %s to the Project but printed no item ID", li.ItemID)
			}
			added++
		}
		if it.Status == "" {
			empty = append(empty, it.ID)
		}
	}
	set := 0
	if len(empty) > 0 {
		if set, err = p.setStatus(ctx, number, c.Owner, proj.ID, status, rec.Binding != nil && rec.Binding.Project != nil, empty); err != nil {
			return steps.Result{}, err
		}
	}
	// What the Output tab and status show of the placement (#190).
	placement := Placement{Owner: c.Owner, Number: c.Number, URL: proj.URL, Status: status, Added: added, StatusSet: set}
	if err := stateio.WriteJSONDurable(p.path(PlacementFile), placement); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"added": strconv.Itoa(added), "status_set": strconv.Itoa(set), "result": "placed"}
	return ok(captures, nil), nil
}

// setStatus sets the Status of each item to the option named status.
// project is the Project's node ID.
func (p *publication) setStatus(ctx context.Context, number, owner, project, status string, chosen bool, items []string) (int, error) {
	out, err := p.gh.Read(ctx, "project", "field-list", number, "--owner", owner, "--format", "json", "--limit", "100")
	if err != nil {
		return 0, err
	}
	var fields struct {
		Fields []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Options []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"options"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(out, &fields); err != nil {
		return 0, p.refuse("check `gh project field-list "+number+" --owner "+owner+"`", "gh printed no list of the Project's fields")
	}
	fieldID, optionID := "", ""
	for _, f := range fields.Fields {
		if f.Name != "Status" {
			continue
		}
		fieldID = f.ID
		for _, o := range f.Options {
			if strings.EqualFold(o.Name, status) {
				optionID = o.ID
			}
		}
	}
	if (fieldID == "" || optionID == "") && chosen {
		// A resume reads the Status the plan was bound with, not the profile's.
		return 0, p.refuse(fmt.Sprintf("restore the Status option %q on Project %s of %s, the one the plan chose", status, number, owner),
			"Project %s of %s has no Status option %q", number, owner, status)
	}
	if fieldID == "" || optionID == "" {
		return 0, p.refuse(fmt.Sprintf("add the Status option %q to the Project, or set github.project.status in %s to one it has", status, p.profile.Path),
			"the Project has no Status option %q", status)
	}
	for _, id := range items {
		if _, err := p.gh.Do(ctx, ghx.Request{Args: []string{"project", "item-edit", "--project-id", project, "--id", id,
			"--field-id", fieldID, "--single-select-option-id", optionID}, Write: true}); err != nil {
			return 0, err
		}
		p.written()
	}
	return len(items), nil
}
