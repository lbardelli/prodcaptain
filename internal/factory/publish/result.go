package publish

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// PlacementFile, in Dir of the run folder, records where publish.place put
// the issues: the Project, its link and the Status it gave them (#190).
const PlacementFile = "placement.json"

// Placement is PlacementFile.
type Placement struct {
	Owner  string `json:"owner"`
	Number int    `json:"number"`
	// URL is the Project's link, as gh gives it; "" when gh gave none.
	URL    string `json:"url,omitempty"`
	Status string `json:"status"`
	// Added and StatusSet are how many issues the step added to the Project
	// and gave the Status, in its last attempt.
	Added     int `json:"added"`
	StatusSet int `json:"status_set"`
}

// Result is what a run published, as the files of its run folder record it
// (#190): the Output tab and `prodcaptain status` show it. It is read from the
// publication record, the ledger, StructureFile and PlacementFile, so a run
// completed before PlacementFile existed shows it too, without its Project.
type Result struct {
	// Kind is the kind of source the issues were drafted from: plan,
	// feature-brief or docs; "" before publish.validate wrote its record.
	Kind string `json:"kind,omitempty"`
	// Drafted is true once the run has a publication record or a ledger: it
	// drafted issues to publish. A run that only set up GitHub, as
	// onboard-project's publish.structure does, has neither, and its result
	// is only Setup.
	Drafted bool `json:"drafted"`
	// SetUp is true once a step that sets up GitHub ran: publish.structure,
	// or a New project's inception.apply. Setup is what they created; only
	// with SetUp does an empty Setup mean nothing was missing.
	SetUp bool `json:"set_up"`
	// Issues are the record's items, in its order, each with its status in
	// the ledger: created, reused, failed or pending.
	Issues []ResultIssue `json:"issues"`
	// Created, Reused, Failed and Pending count Issues by status.
	Created int `json:"created"`
	Reused  int `json:"reused"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`
	// Project is where publish.place put the issues; nil before it did, and
	// without a Project.
	Project *Placement `json:"project,omitempty"`
	// Placed is publish.place's result: placed, skipped (no Project), or ""
	// before it ran.
	Placed string `json:"placed,omitempty"`
	// Setup is what publish.structure created on GitHub, by repository or
	// Project, in the order it created them.
	Setup []ResultSetup `json:"setup"`
	// Warnings are the ledger's.
	Warnings []string `json:"warnings"`
}

// ResultIssue is one item of a publication.
type ResultIssue struct {
	ItemID string `json:"item_id"`
	Repo   string `json:"repo"`
	Title  string `json:"title"`
	Status string `json:"status"`
	// URL and Number are the issue's, once it is created or reused.
	URL    string `json:"url,omitempty"`
	Number int    `json:"number,omitempty"`
	// Operator is true for the release-readiness item: only the operator
	// does it.
	Operator bool `json:"operator"`
	// Missing are the dependencies publish.issues couldn't link yet.
	Missing []string `json:"missing"`
}

// Done says whether the issue exists on GitHub.
func (i ResultIssue) Done() bool { return done(i.Status) }

// ResultSetup is what publish.structure created in one repository or
// Project.
type ResultSetup struct {
	// Where is the repository (owner/name), or the Project ("Project 3 of
	// o").
	Where         string   `json:"where"`
	Labels        []string `json:"labels"`
	Milestones    []string `json:"milestones"`
	StatusOptions []string `json:"status_options"`
}

// Missing are the issues that don't exist on GitHub yet.
func (r Result) Missing() []ResultIssue {
	return slices.DeleteFunc(slices.Clone(r.Issues), ResultIssue.Done)
}

// Operator are the issues, published or not, that only the operator does.
func (r Result) Operator() []ResultIssue {
	return slices.DeleteFunc(slices.Clone(r.Issues), func(i ResultIssue) bool { return !i.Operator })
}

// AddCreated adds what a setup step created in where: a "label", a
// "milestone" or a "Status option" named name.
func (r *Result) AddCreated(where, kind, name string) {
	at := slices.IndexFunc(r.Setup, func(s ResultSetup) bool { return s.Where == where })
	if at < 0 {
		r.Setup = append(r.Setup, ResultSetup{Where: where, Labels: []string{}, Milestones: []string{}, StatusOptions: []string{}})
		at = len(r.Setup) - 1
	}
	s := &r.Setup[at]
	switch kind {
	case "label":
		s.Labels = append(s.Labels, name)
	case "milestone":
		s.Milestones = append(s.Milestones, name)
	default:
		s.StatusOptions = append(s.StatusOptions, name)
	}
}

// createdItem is one entry of StructureFile, as publish.structure words it.
var createdItem = regexp.MustCompile(`^(label|milestone|Status option) ("(?:[^"\\]|\\.)*") in (.+)$`)

// ReadResult reads what the run in runDir published. ok is false when it
// has none of a publication's files: it never set up, drafted or published
// anything.
func ReadResult(runDir string) (r Result, ok bool, err error) {
	dir := filepath.Join(runDir, Dir)
	var rec record
	hasRecord, err := optional(filepath.Join(dir, PublicationFile), &rec)
	if err != nil {
		return r, false, err
	}
	var led Ledger
	hasLedger, err := optional(filepath.Join(dir, LedgerFile), &led)
	if err != nil {
		return r, false, err
	}
	var structure struct {
		Created []string `json:"created"`
	}
	hasStructure, err := optional(filepath.Join(dir, StructureFile), &structure)
	if err != nil {
		return r, false, err
	}
	var placement Placement
	hasPlacement, err := optional(filepath.Join(dir, PlacementFile), &placement)
	if err != nil {
		return r, false, err
	}
	if !hasRecord && !hasLedger && !hasStructure && !hasPlacement {
		return r, false, nil
	}
	r = Result{Kind: rec.Source.Kind, Drafted: hasRecord || hasLedger, SetUp: hasStructure, Issues: []ResultIssue{}, Setup: []ResultSetup{}, Warnings: nonNil(led.Warnings)}
	for _, it := range rec.Items {
		ri := ResultIssue{ItemID: it.ItemID, Repo: it.Repo, Title: it.Title, Status: StatusPending, Missing: []string{},
			Operator: slices.Contains(it.Labels, ReleaseLabel)}
		for _, li := range led.Items {
			if !matches(it, li) {
				continue
			}
			ri.Status, ri.Missing = li.Status, nonNil(li.Missing)
			if li.URL != nil {
				ri.URL = *li.URL
				ri.Number, _ = strconv.Atoi(number(*li.URL))
			}
		}
		r.Issues = append(r.Issues, ri)
	}
	for _, i := range r.Issues {
		switch i.Status {
		case StatusCreated:
			r.Created++
		case StatusReused:
			r.Reused++
		case StatusFailed:
			r.Failed++
		default:
			r.Pending++
		}
	}
	for _, c := range structure.Created {
		m := createdItem.FindStringSubmatch(c)
		if m == nil {
			continue
		}
		name, err := strconv.Unquote(m[2])
		if err != nil {
			continue
		}
		r.AddCreated(m[3], m[1], name)
	}
	if hasPlacement {
		r.Project, r.Placed = &placement, "placed"
	} else if rec.Binding != nil && rec.Binding.Project != nil {
		// The Project the plan chose, before publish.place records it (#65).
		r.Project = &Placement{Owner: rec.Binding.Project.Owner, Number: rec.Binding.Project.Number, Status: rec.Binding.Project.Status}
		r.Placed, err = legacyPlaced(runDir)
		if err != nil {
			return r, false, err
		}
	} else {
		r.Placed, err = legacyPlaced(runDir)
		if err != nil {
			return r, false, err
		}
	}
	return r, true, nil
}

// legacyPlaced is the result publish.place captured in a run that has no
// PlacementFile, as runs before #190 have: placed or skipped, from the
// step's output wherever the workflow nests it; "" when it hasn't run.
func legacyPlaced(runDir string) (string, error) {
	result := ""
	err := filepath.WalkDir(filepath.Join(runDir, "steps"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() || d.Name() != "output.json" || filepath.Base(filepath.Dir(path)) != "place" {
			return nil
		}
		var out struct {
			Result string `json:"result"`
		}
		if readJSON(path, &out) == nil && (out.Result == "placed" || out.Result == "skipped") {
			result = out.Result
		}
		return nil
	})
	return result, err
}

// optional reads the JSON document at path into v; ok is false when there
// is no file.
func optional(path string, v any) (bool, error) {
	err := readJSON(path, v)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// IssueRef is "#n" for an issue of the repository repo, "owner/name#n" for
// one of another, or the item's ID when it has no issue.
func IssueRef(i ResultIssue, repo string) string {
	if i.Number == 0 {
		return i.ItemID
	}
	if strings.EqualFold(i.Repo, repo) || repo == "" {
		return "#" + strconv.Itoa(i.Number)
	}
	return i.Repo + "#" + strconv.Itoa(i.Number)
}
