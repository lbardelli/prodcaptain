package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/engine/textfmt"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/steps"
)

// StructureName is the built-in that creates the labels, milestones and
// Project Status option a publication needs (#184).
const StructureName = "publish.structure"

// StructureFile, in Dir of the run folder, records what publish.structure
// created, across its attempts.
const StructureFile = "structure.json"

// The colours ProdCaptain gives a label and a Status option it creates.
const (
	labelColor  = "ededed"
	optionColor = "GRAY"
)

// releaseDescription is the description of the release label ProdCaptain
// creates, as project-shape's setup block gives it.
const releaseDescription = "Release readiness"

// testAuditDescription is the description of the test audit's label.
const testAuditDescription = "Test audit findings"

// NoListError is a gh list that printed no list: a step that went on would
// take a missing label or milestone for one to create.
type NoListError struct{ Path string }

func (e *NoListError) Error() string { return "gh printed no list for " + e.Path }

// List runs gh api --paginate --slurp on path and decodes every page: a list
// of T each. Even an empty list is one page, so anything less, or an item
// without want, is a *NoListError.
func List[T any](ctx context.Context, gh *ghx.Client, path string, want func(T) bool) ([]T, error) {
	out, err := gh.Read(ctx, "api", "--paginate", "--slurp", path)
	if err != nil {
		return nil, err
	}
	var got [][]T
	unreadable := json.Unmarshal(out, &got) != nil || len(got) == 0
	var all []T
	for _, page := range got {
		unreadable = unreadable || page == nil
		for _, x := range page {
			unreadable = unreadable || !want(x)
			all = append(all, x)
		}
	}
	if unreadable {
		return nil, &NoListError{Path: path}
	}
	return all, nil
}

// Metadata is what a repository has: its labels by name in lower case, as
// GitHub compares them, with GitHub's own name; and its milestones' titles.
type Metadata struct {
	Labels     map[string]string
	Milestones map[string]bool
}

// ReadMetadata reads repo's labels and milestones, open and closed, afresh.
func ReadMetadata(ctx context.Context, gh *ghx.Client, repo string) (Metadata, error) {
	labels, err := List(ctx, gh, "repos/"+repo+"/labels?per_page=100", func(n named) bool { return n.Name != "" })
	if err != nil {
		return Metadata{}, err
	}
	milestones, err := List(ctx, gh, "repos/"+repo+"/milestones?state=all&per_page=100", func(n named) bool { return n.Title != "" })
	if err != nil {
		return Metadata{}, err
	}
	m := Metadata{Labels: map[string]string{}, Milestones: map[string]bool{}}
	for _, l := range labels {
		m.Labels[strings.ToLower(l.Name)] = l.Name
	}
	for _, t := range milestones {
		m.Milestones[t.Title] = true
	}
	return m, nil
}

// CreateLabel creates the label name in repo. The name goes after --, so one
// that begins with - is never a flag.
func CreateLabel(ctx context.Context, gh *ghx.Client, repo, name, color, description string) error {
	_, err := gh.Write(ctx, "label", "create", "--repo", repo, "--color", color, "--description", description, "--", name)
	return err
}

// CreateMilestone creates the milestone title in repo.
func CreateMilestone(ctx context.Context, gh *ghx.Client, repo, title, description string) error {
	_, err := gh.Write(ctx, "api", "--method", "POST", "repos/"+repo+"/milestones", "-f", "title="+title, "-f", "description="+description)
	return err
}

// wantLabel is a label a publication needs.
type wantLabel struct{ name, description string }

// needs are the labels and milestones the publication of kind needs in each
// profile repository: the profile's labels, of every family, its docs label
// and its milestones, and for a plan the release label. Nothing a
// drafter names is in it. The test audit's needs only its label.
func (p *publication) needs(kind string) ([]wantLabel, []string) {
	var labels []wantLabel
	add := func(name, description string) {
		name = strings.TrimSpace(name)
		if name != "" && !slices.ContainsFunc(labels, func(l wantLabel) bool { return strings.EqualFold(l.name, name) }) {
			labels = append(labels, wantLabel{name, description})
		}
	}
	if kind == KindTestAudit {
		add(p.in.With["label"], testAuditDescription)
		return labels, nil
	}
	if kind == KindPlan {
		add(ReleaseLabel, releaseDescription)
	}
	families := make([]string, 0, len(p.github.Labels))
	for f := range p.github.Labels {
		families = append(families, f)
	}
	slices.Sort(families)
	for _, f := range families {
		for _, l := range p.github.Labels[f] {
			add(l, "")
		}
	}
	add(p.github.DocsLabel, "")
	var milestones []string
	for _, m := range p.github.Milestones {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(milestones, m) {
			milestones = append(milestones, m)
		}
	}
	return labels, milestones
}

// structure is publish.structure (J7.4, J1b.7; #184): before the drafter
// runs, it compares each profile repository, and the profile's GitHub
// Project, with what publication needs (needs, and the Project's configured
// Status option), and creates what is missing, one item at a time through
// ghx. It only adds: it never renames, edits or deletes a label, milestone
// or Status option, and passes every existing option back with its ID, so
// the items that use one keep it. Given a plan, it first checks the plan's
// binding and numbering, so a stale plan stops before any write; onboarding
// runs it with none (J1b.7), for the structure every plan needs, and doc
// triage with kind docs (J6), which needs no Status option and refuses a
// profile with no docs label before any write, and the test audit with kind
// test-audit (J10), which needs only its label. When GitHub refuses a
// write, the step fails before any issue is created, naming the item and its
// fix; a resume reads what exists again, so nothing is created twice (P15).
// It records each item it created in StructureFile once GitHub accepts it,
// and shows them in its output, or in its failure when a later write or
// check fails.
// With: kind (plan by default), and plan and review. Captures: created, how
// many items it created in this attempt.
func (p *publication) structure(ctx context.Context) (res steps.Result, err error) {
	kind, err := p.kind()
	if err != nil {
		return steps.Result{}, err
	}
	repos := p.github.repos()
	if kind == KindTestAudit {
		// The test audit publishes to github.repo alone.
		repos = slices.DeleteFunc(repos, func(r string) bool { return r != p.github.Repo })
	}
	if len(repos) == 0 {
		return steps.Result{}, p.refuse("set github.repo in "+p.profile.Path, "the profile names no repository to publish to")
	}
	// A resume runs the step again, which creates the label then.
	if err := p.noDocsLabel(kind, "`prodcaptain resume "+p.in.RunID()+"`"); err != nil {
		return steps.Result{}, err
	}
	var bound *binding
	if kind == KindPlan && p.in.With["plan"] != "" {
		b, err := p.bindNumbered()
		if err != nil {
			return steps.Result{}, err
		}
		bound = &b
	}
	if kind == KindTestAudit {
		if _, err := p.auditLabel(); err != nil {
			return steps.Result{}, err
		}
	}
	labels, milestones := p.needs(kind)
	created := []string{}
	record := func(item string) error {
		created = append(created, item)
		_, err := p.recordCreated([]string{item})
		return err
	}
	// A failure after a write names what this attempt created, which the
	// run folder's publish/structure.json records and a resume finds
	// existing.
	defer func() {
		var park *parked
		if len(created) > 0 && err != nil && !errors.As(err, &park) {
			err = &createdFirst{err: err, note: fmt.Sprintf(" (this attempt created %s first, which %s records)", strings.Join(created, ", "), Dir+"/"+StructureFile)}
		}
	}()
	for _, repo := range repos {
		have, err := p.metadata(ctx, repo)
		if err != nil {
			return steps.Result{}, err
		}
		for _, l := range labels {
			if have.Labels[strings.ToLower(l.name)] != "" {
				continue
			}
			if err := CreateLabel(ctx, &p.gh, repo, l.name, labelColor, l.description); err != nil {
				return steps.Result{}, p.cannot("label "+strconv.Quote(l.name), repo,
					"create it with `gh label create --repo "+repo+" -- "+textfmt.ShellQuote(l.name)+"`", err)
			}
			p.written()
			if err := record(fmt.Sprintf("label %q in %s", l.name, repo)); err != nil {
				return steps.Result{}, err
			}
		}
		for _, m := range milestones {
			if have.Milestones[m] {
				continue
			}
			if err := CreateMilestone(ctx, &p.gh, repo, m, ""); err != nil {
				return steps.Result{}, p.cannot("milestone "+strconv.Quote(m), repo,
					"create it with `gh api --method POST repos/"+repo+"/milestones -f title="+textfmt.ShellQuote(m)+"`", err)
			}
			p.written()
			if err := record(fmt.Sprintf("milestone %q in %s", m, repo)); err != nil {
				return steps.Result{}, err
			}
		}
		// Every item must exist now, so validation never finds one missing.
		if have, err = p.metadata(ctx, repo); err != nil {
			return steps.Result{}, err
		}
		var missing []string
		for _, l := range labels {
			if have.Labels[strings.ToLower(l.name)] == "" {
				missing = append(missing, "label "+strconv.Quote(l.name))
			}
		}
		for _, m := range milestones {
			if !have.Milestones[m] {
				missing = append(missing, "milestone "+strconv.Quote(m))
			}
		}
		if len(missing) > 0 {
			return steps.Result{}, p.refuse("check that gh can create labels and milestones in "+repo,
				"%s still lacks %s after its setup, so no issue was created", repo, strings.Join(missing, ", "))
		}
	}
	// Doc triage and the test audit place no issue on the Project (J6,
	// J10): their publication needs no Status option.
	if kind != KindDocs && kind != KindTestAudit {
		target := p.projectFor(bound)
		if err := p.statusOption(ctx, target, record); err != nil {
			return steps.Result{}, err
		}
		// publish.issues creates issues only on the Project prepared here (#65).
		if err := p.recordPrepared(target, bound != nil && bound.Project != nil); err != nil {
			return steps.Result{}, err
		}
	}
	all, err := p.recordCreated(nil)
	if err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"created": strconv.Itoa(len(created))}
	return ok(captures, map[string]any{"repos": repos, "created": created, "created_by_this_run": all}), nil
}

// createdFirst is a failure of publish.structure after it created items:
// its note names them, and the step's failure, whatever its cause, shows it.
// It unwraps to the cause, so a rate limit or refusal keeps its next action.
type createdFirst struct {
	err  error
	note string
}

func (e *createdFirst) Error() string { return e.err.Error() + e.note }
func (e *createdFirst) Unwrap() error { return e.err }

// metadata is ReadMetadata of repo, with a gh list that printed no list as a
// refusal.
func (p *publication) metadata(ctx context.Context, repo string) (Metadata, error) {
	m, err := ReadMetadata(ctx, &p.gh, repo)
	var none *NoListError
	if errors.As(err, &none) {
		return m, p.refuse("check `gh api "+none.Path+"`", "gh printed no list for %s, so nothing was set up and no issue was created", none.Path)
	}
	return m, err
}

// cannot is GitHub's refusal to create item in where, as the step's failure:
// it names the item and its fix, which the operator makes before a resume. A
// rate limit is left to the step, which waits it out.
func (p *publication) cannot(item, where, fix string, err error) error {
	var limited *ghx.RateLimitError
	if errors.As(err, &limited) {
		return err
	}
	return p.refuse(fix+", or give gh's account the right to create it in "+where,
		"GitHub refused to create %s in %s, so no issue was created: %v", item, where, err)
}

// structureRecord is StructureFile: what publish.structure created and the
// Project it prepared. Every reader decodes it with this type, so a record
// one refuses, none accepts.
type structureRecord struct {
	Created []string         `json:"created"`
	Project *preparedProject `json:"project,omitempty"`
}

// preparedProject is the Project, and the Status option, publish.structure
// prepared; zero when it prepared none because the run names no Project.
type preparedProject struct {
	Owner  string `json:"owner"`
	Number int    `json:"number"`
	Status string `json:"status"`
	// Chosen is true when the Project came from the plan's github_project,
	// not the profile: a run that never chose one publishes to the
	// profile's current Project, whatever the profile says later.
	Chosen bool `json:"chosen,omitempty"`
}

// preparedOf is the Project a publication targets, as preparedProject.
func preparedOf(c *projectConfig) preparedProject {
	if c == nil || c.Owner == "" || c.Number < 1 {
		return preparedProject{}
	}
	status := c.Status
	if status == "" {
		status = DefaultStatus
	}
	return preparedProject{Owner: c.Owner, Number: c.Number, Status: status}
}

func (c preparedProject) String() string {
	if c.Owner == "" {
		return "no Project"
	}
	return fmt.Sprintf("Project %d of %s (Status %s)", c.Number, c.Owner, c.Status)
}

// recordPrepared records in StructureFile the Project publish.structure
// prepared, keeping what the file already holds.
func (p *publication) recordPrepared(c *projectConfig, chosen bool) error {
	var rec map[string]json.RawMessage
	if err := readJSON(p.path(StructureFile), &rec); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if rec == nil {
		rec = map[string]json.RawMessage{}
	}
	pp := preparedOf(c)
	pp.Chosen = chosen
	prepared, err := json.Marshal(pp)
	if err != nil {
		return err
	}
	rec["project"] = prepared
	if _, ok := rec["created"]; !ok {
		rec["created"] = json.RawMessage("[]")
	}
	return stateio.WriteJSONDurable(p.path(StructureFile), rec)
}

// recordCreated adds created to StructureFile, which keeps what every
// attempt of the step created, and returns the whole record.
func (p *publication) recordCreated(created []string) ([]string, error) {
	var rec structureRecord
	if err := readJSON(p.path(StructureFile), &rec); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, c := range created {
		if !slices.Contains(rec.Created, c) {
			rec.Created = append(rec.Created, c)
		}
	}
	rec.Created = nonNil(rec.Created)
	if err := stateio.WriteJSONDurable(p.path(StructureFile), rec); err != nil {
		return nil, err
	}
	return rec.Created, nil
}

// statusField is the Status field of a Project, with its options.
type statusField struct {
	ID      string         `json:"id"`
	Options []statusOption `json:"options"`
}

// statusOption is a Status option, as ProjectV2SingleSelectFieldOptionInput
// takes it.
type statusOption struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

const statusFieldQuery = `query($id: ID!) { node(id: $id) { ... on ProjectV2 { field(name: "Status") { ... on ProjectV2SingleSelectField { id options { id name color description } } } } } }`

const addStatusOption = `mutation($field: ID!, $options: [ProjectV2SingleSelectFieldOptionInput!]) { updateProjectV2Field(input: {fieldId: $field, singleSelectOptions: $options}) { projectV2Field { ... on ProjectV2SingleSelectField { id options { id name color description } } } } }`

// statusOption makes sure the profile's GitHub Project has the Status option
// publish.place sets, github.project.status (Backlog by default), and
// passes record the option once it created it, before it checks the field
// again. It does nothing when the option exists, or there is no Project. It
// adds the option to the field's options, passing each existing
// one back with its ID, name, colour and description, so none changes.
func (p *publication) statusOption(ctx context.Context, c *projectConfig, record func(string) error) error {
	if c == nil || c.Owner == "" || c.Number < 1 {
		return nil
	}
	status := c.Status
	if status == "" {
		status = DefaultStatus
	}
	number := strconv.Itoa(c.Number)
	project := "Project " + number + " of " + c.Owner
	out, err := p.gh.Read(ctx, "project", "view", number, "--owner", c.Owner, "--format", "json")
	if err != nil {
		return err
	}
	var proj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(out, &proj); err != nil || proj.ID == "" {
		return p.refuse("check `gh project view "+number+" --owner "+c.Owner+"`", "gh printed no Project ID, so no issue was created")
	}
	field, err := p.statusField(ctx, proj.ID, project)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(field.Options, func(o statusOption) bool { return strings.EqualFold(o.Name, status) }) {
		return nil
	}
	options := append(slices.Clone(field.Options), statusOption{Name: status, Color: optionColor, Description: ""})
	body, err := json.Marshal(map[string]any{"query": addStatusOption, "variables": map[string]any{"field": field.ID, "options": options}})
	if err != nil {
		return err
	}
	item := fmt.Sprintf("Status option %q", status)
	if _, err := p.gh.Do(ctx, ghx.Request{Args: []string{"api", "graphql", "--input", "-"}, Stdin: body, Write: true}); err != nil {
		return p.cannot(item, project, fmt.Sprintf("add the Status option %q to %s, or set github.project.status in %s to one it has", status, project, p.profile.Path), err)
	}
	p.written()
	if err := record(fmt.Sprintf("%s in %s", item, project)); err != nil {
		return err
	}
	// Read it again: the option must exist, and every earlier one with its ID.
	after, err := p.statusField(ctx, proj.ID, project)
	if err != nil {
		return err
	}
	kept := !slices.ContainsFunc(field.Options, func(o statusOption) bool {
		return !slices.ContainsFunc(after.Options, func(a statusOption) bool { return a.ID == o.ID && a.Name == o.Name })
	})
	if !kept || !slices.ContainsFunc(after.Options, func(o statusOption) bool { return strings.EqualFold(o.Name, status) }) {
		return p.refuse(fmt.Sprintf("check the Status field of %s", project),
			"%s's Status options are not its earlier ones and %q after the setup, so no issue was created", project, status)
	}
	return nil
}

// statusField reads the Status field of the Project with node ID id.
func (p *publication) statusField(ctx context.Context, id, project string) (statusField, error) {
	out, err := p.gh.Read(ctx, "api", "graphql", "-f", "query="+statusFieldQuery, "-f", "id="+id)
	if err != nil {
		return statusField{}, err
	}
	var resp struct {
		Data struct {
			Node struct {
				Field *statusField `json:"field"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return statusField{}, p.refuse("check `gh project field-list` for "+project, "gh printed no Status field of %s, so no issue was created", project)
	}
	f := resp.Data.Node.Field
	if f == nil || f.ID == "" {
		return statusField{}, p.refuse("add a single-select Status field to "+project, "%s has no Status field, so no issue was created", project)
	}
	return *f, nil
}
