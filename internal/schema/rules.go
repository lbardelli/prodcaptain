package schema

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// kind is a document kind: the rules its schema can't express, and whether it
// has a schema file at all.
type kind struct {
	noSchema bool
	rules    func(*checker, node)
}

// kinds are the documents Validate knows, by schema file name.
var kinds = map[string]kind{
	"approval":            {rules: approval},
	"backlog":             {rules: backlog},
	"challenge":           {rules: challenge},
	"check-result":        {rules: checkResult},
	"contract-manifest":   {rules: contractManifest},
	"criteria-commands":   {rules: criteriaCommands},
	"feature-brief":       {rules: featureBrief},
	"findings":            {rules: findings},
	"handoff":             {rules: handoff},
	"issue-report":        {rules: issueReport},
	"journeys":            {rules: journeys},
	"ledger":              {rules: ledger},
	"onboarding-approval": {rules: onboardingApproval},
	"plan-review":         {rules: planReview},
	"remediation":         {rules: remediation},
	"round-lists":         {rules: roundLists},
	"summary":             {rules: summary},
	"test-audit":          {rules: testAudit},
	"test-audit-review":   {rules: testAuditReview},
	"verification":        {rules: verification},

	"profile":             {noSchema: true, rules: bfProfile},
	"profile-1":           {noSchema: true, rules: profile1},
	"project-shape-setup": {noSchema: true, rules: projectShapeSetup},
	"roles":               {noSchema: true, rules: globalRoles},
	"settings":            {noSchema: true, rules: settings},
}

// Validate checks that doc is exactly one JSON document of the named kind. It
// reads schemas/<name>.json from content, a run's snapshot or the embedded
// Content.
//
// Faults in the document are returned as Errors. Any other error means that the
// document could not be checked, or is not JSON; it is never a pass.
func Validate(content fs.FS, name string, doc []byte) error {
	k, ok := kinds[name]
	if !ok {
		return fmt.Errorf("unknown document kind %q", name)
	}
	var s *Schema
	if !k.noSchema {
		file := "schemas/" + name + ".json"
		data, err := fs.ReadFile(content, file)
		if err != nil {
			return fmt.Errorf("read the %s schema: %w", name, err)
		}
		if s, err = Parse(data); err != nil {
			// %v, not %w: these Errors are the schema's, not the document's.
			return fmt.Errorf("%s: %v", file, err)
		}
	}
	var v any
	if err := json.Unmarshal(doc, &v); err != nil {
		return fmt.Errorf("the %s is not one JSON document: %w", name, err)
	}
	var c checker
	root := node{"$", v}
	if s != nil {
		c.conforms(root, s)
	}
	// The rules of a kind with a schema rely on the shape the schema ensures.
	if len(c.errs) == 0 {
		k.rules(&c, root)
	}
	if len(c.errs) > 0 {
		return c.errs
	}
	return nil
}

// Declares reports whether schemas/<name>.json in content declares each of
// properties at its top level. A run's snapshot can come from an earlier
// build, whose closed schema refuses a property this build added.
func Declares(content fs.FS, name string, properties ...string) (bool, error) {
	file := "schemas/" + name + ".json"
	data, err := fs.ReadFile(content, file)
	if err != nil {
		return false, fmt.Errorf("read the %s schema: %w", name, err)
	}
	s, err := Parse(data)
	if err != nil {
		return false, fmt.Errorf("%s: %v", file, err)
	}
	for _, p := range properties {
		if _, ok := s.properties[p]; !ok {
			return false, nil
		}
	}
	return true, nil
}

var (
	sha256Hex = full("a SHA-256 in lower-case hex", `[0-9a-f]{64}`)
	gitSHA    = full("a full git object ID", `[0-9a-f]{40}|[0-9a-f]{64}`)
	gateName  = full("lower-case letters, digits and hyphens, starting with a letter", `[a-z][a-z0-9-]*`)
	slug      = full("1 to 63 lower-case letters, digits and hyphens, not starting with a hyphen", `[a-z0-9][a-z0-9-]{0,62}`)
	repoName  = full("owner/name", `[A-Za-z0-9._-]+/[A-Za-z0-9._-]+`)
	// The excluded characters are all of Unicode's white space; Go's \s is
	// ASCII only.
	issueRef   = full("owner/name#number", `[^/\s\v\x{85}\p{Z}]+/[^/#\s\v\x{85}\p{Z}]+#[0-9]+`)
	utcTime    = full("a UTC time such as 2030-01-01T00:00:00Z", `[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z`)
	pullURL    = full("a pull request URL", `https://[^/]+/[^/]+/[^/]+/pull/[1-9][0-9]*`)
	absPath    = full("an absolute path", `(?s)/.*`)
	githubSlug = full("1 to 100 letters, digits, dots, underscores and hyphens", `[A-Za-z0-9._-]{1,100}`)
	labelGroup = full("1 to 30 lower-case letters and underscores", `[a-z_]{1,30}`)
	labelColor = full("6 lower-case hex digits", `[0-9a-f]{6}`)
)

func approval(c *checker, n node) {
	c.match(gateName, n.at("gate"))
	c.nonblank(n.at("artifact"), n.at("decided_at"))
	c.match(sha256Hex, n.at("sha256"))
	c.match(gitSHA, n.at("git_blob"), n.at("git_sha"))
	if id := n.at("run_id"); id.value != nil {
		c.nonblank(id)
	}
}

func backlog(c *checker, n node) {
	c.nonblank(n.at("source").at("path"))
	c.match(sha256Hex, n.at("source").at("sha256"))
	for _, item := range n.at("items").items() {
		c.nonblank(item.at("item_id"), item.at("repo"), item.at("title"), item.at("body"))
		if item.at("kind").text() == "docs" && len(item.at("evidence").items()) == 0 {
			c.fail(item.at("evidence"), "must not be empty for a docs item")
		}
		for _, ref := range item.at("contract_refs").items() {
			c.nonblank(ref.at("path"))
			c.match(sha256Hex, ref.at("sha256"))
		}
	}
}

// challenge leaves it to the consuming step to check that the decisions cover
// the findings, which needs both documents.
func challenge(c *checker, n node) {
	decisions := n.at("decisions").items()
	for _, d := range decisions {
		c.nonblank(d.at("finding_id"), d.at("rationale"), d.at("invariant"))
		c.notes(d)
	}
	c.distinct(decisions, "finding_id")
}

func checkResult(c *checker, n node) {
	c.nonblank(n.at("id"), n.at("command"))
	if exit := n.at("exit"); n.at("status").text() == "PASS" && exit.value != 0.0 {
		c.fail(exit, "must be 0 when the status is PASS")
	}
	c.match(gitSHA, n.at("head_sha"), n.at("tree_sha"))
	c.match(sha256Hex, n.at("profile_sha256"))
}

func contractManifest(c *checker, n node) {
	c.match(slug, n.at("feature_slug"))
	c.nonblank(n.at("brief").at("path"), n.at("created_at"))
	c.match(sha256Hex, n.at("brief").at("sha256"))
	c.match(gitSHA, n.at("base_git_sha"))
	for _, doc := range n.at("docs").items() {
		c.nonblank(doc.at("path"))
		c.match(sha256Hex, doc.at("sha256"))
		c.match(gitSHA, doc.at("git_sha"))
	}
}

func featureBrief(c *checker, n node) {
	c.match(slug, n.at("slug"))
	c.nonblank(n.at("goal"), n.at("recommendation").at("rationale"))
	if source := n.at("source"); source.at("kind").text() == "issue" {
		c.match(issueRef, source.at("ref"))
	}
	journeys, acceptance := n.at("journey_changes"), n.at("acceptance")
	for _, change := range journeys.items() {
		c.nonblank(change.at("path"), change.at("step"), change.at("description"))
	}
	c.nonblank(acceptance.items()...)

	path := n.at("recommendation").at("path").text()
	if path == "direct" {
		if len(journeys.items()) > 0 {
			c.fail(journeys, "must be empty on the direct path")
		}
		if len(acceptance.items()) == 0 {
			c.fail(acceptance, "must not be empty on the direct path")
		}
	}
	if path == "direct" || path == "standard_design" {
		for _, area := range n.at("architecture_areas").items() {
			if boundary := area.at("new_boundary"); boundary.isTrue() {
				c.fail(boundary, "must be false on the %s path", path)
			}
		}
	}
	// A brief an earlier snapshot's drafter wrote has no check plan.
	opt(n, "check_plan", func(plan node) { c.checkPlan(n, plan) })
}

var (
	checkPlanID = full("T followed by a number from 1, such as T1", `T[1-9][0-9]*`)
	checkID     = full("a check ID: letters, digits, '.', '_' and '-', starting with a letter or digit", `[A-Za-z0-9][A-Za-z0-9._-]*`)
)

// checkPlan checks a feature brief's check plan (#329): each entry verifies
// one of the brief's acceptance criteria, word for word, with a check, and
// any test plan names its runner, setup and data. Real external data names
// the access it needs, and a testing technology outside the technology set
// goes to the technology approval path: an architecture area with a new
// boundary names it, which no direct or standard design brief has.
func (c *checker) checkPlan(brief, plan node) {
	entries := plan.items()
	c.distinct(entries, "id")
	var acceptance []string
	for _, a := range brief.at("acceptance").items() {
		acceptance = append(acceptance, strings.TrimSpace(a.text()))
	}
	for _, e := range entries {
		c.match(checkPlanID, e.at("id"))
		c.match(checkID, e.at("check"))
		if criterion := e.at("criterion"); !slices.Contains(acceptance, strings.TrimSpace(criterion.text())) || criterion.isBlank() {
			c.fail(criterion, "must be one of the brief's acceptance criteria, word for word")
		}
		c.nonblank(e.at("outstanding").items()...)
		t := e.at("test_plan")
		if t.value == nil {
			continue
		}
		c.nonblank(t.at("runner"), t.at("setup"), t.at("data"))
		if access := t.at("access"); t.at("data_source").text() == "external" && access.isBlank() {
			c.fail(access, "must name the approved source and the connectivity or provisioning real external data needs")
		} else if access.value != nil {
			c.nonblank(access)
		}
		tech := t.at("technology")
		if tech.value == nil {
			continue
		}
		if tech.isBlank() {
			c.fail(tech, "must name the technology, or be null")
			continue
		}
		named := strings.ToLower(strings.TrimSpace(tech.text()))
		if !slices.ContainsFunc(brief.at("architecture_areas").items(), func(a node) bool {
			return a.at("new_boundary").isTrue() && strings.Contains(strings.ToLower(a.at("description").text()), named)
		}) {
			c.fail(tech, "must be named by an architecture area with new_boundary true: a technology outside the technology set goes to the architecture path")
		}
	}
}

// findings accepts an unbound document, as a reviewer writes it, or a fully
// bound one: the factory sets reviewed and every id together.
func findings(c *checker, n node) {
	reviewed, list := n.at("reviewed"), n.at("findings").items()
	c.notes(n)
	for _, f := range list {
		c.nonblank(f.at("path"), f.at("evidence"), f.at("problem"), f.at("remedy"))
		if reviewed.value == nil {
			c.isNull(f.at("id"), "while reviewed is null")
		} else {
			c.nonblank(f.at("id"))
		}
	}
	if reviewed.value != nil {
		c.match(gitSHA, reviewed.at("base_sha"), reviewed.at("head_sha"))
		c.distinct(list, "id")
	}
	// The outcome of each problem a step reported and didn't fix (#289),
	// once each, with its reason.
	reported := n.at("reported_problems").items()
	for _, p := range reported {
		c.nonblank(p.at("id"), p.at("reason"))
	}
	c.distinct(reported, "id")
}

func handoff(c *checker, n node) {
	c.nonblank(n.at("summary"))
	c.notes(n)
	done := n.at("status").text() == "done"
	if done {
		c.isNull(n.at("reason"), "when the status is done")
	} else {
		c.nonblank(n.at("reason"))
	}
	c.evidence(n, done)
}

// evidence checks a handoff's delivery evidence: the user guide's
// disposition, which only a blocked handoff may leave null, and the
// production evidence and the release checks due, every field written. A
// run's snapshot schema from before #25 has no such fields, and its handoff
// none to check.
func (c *checker) evidence(n node, done bool) {
	if n.has("guide_disposition") {
		guide := n.at("guide_disposition")
		switch {
		case guide.value != nil:
			c.nonblank(guide.at("detail"))
		case done:
			c.fail(guide, "must not be null when the status is done: say whether the user guide was updated, or why it needs no change")
		}
	}
	for _, e := range n.at("production_evidence").items() {
		c.nonblank(e.at("requirement"), e.at("verification"), e.at("result"))
	}
	for _, e := range n.at("release_checks_due").items() {
		c.nonblank(e.at("requirement"), e.at("verification"), e.at("timing"))
	}
	// What the step didn't do (#289): each problem it found and didn't fix,
	// and each acceptance criterion it couldn't confirm, one line each.
	for _, field := range []string{"unfixed_problems", "criteria_not_confirmed"} {
		for _, e := range n.at(field).items() {
			c.nonblank(e)
		}
	}
	// A fix round's answer to the review (#326): the description ProdCaptain
	// writes, the proof it produced, the evidence no step can produce and what
	// only the operator can do, each field written, one finding once in each.
	if review := n.at("review"); review.value != nil {
		if d := review.at("description"); d.value != nil {
			c.nonblank(d)
		}
		for _, field := range []struct {
			name   string
			fields []string
		}{{"proof", []string{"finding_id", "evidence"}}, {"missing_evidence", []string{"finding_id", "criterion", "missing", "why"}},
			{"operator_needed", []string{"finding_id", "action"}}} {
			items := review.at(field.name).items()
			for _, e := range items {
				for _, f := range field.fields {
					c.nonblank(e.at(f))
				}
			}
			c.distinct(items, "finding_id")
		}
		// An exact line of ProdCaptain's block to replace or remove (#344).
		for _, e := range review.at("corrections").items() {
			c.nonblank(e.at("finding_id"), e.at("section"), e.at("line"))
			if r := e.at("replacement"); r.value != nil {
				c.nonblank(r)
			}
		}
	}
}

// The IDs of a journeys draft (J9): a persona's, and a journey's, stable once
// assigned. A converted hand-written document may keep a journey ID with a
// letter, such as J1b.
var (
	personaID = full("P and a number from 1, such as P2", `P[1-9][0-9]*`)
	journeyID = full("J and a number from 1, such as J3, or with a lower-case letter, such as J1b", `J[1-9][0-9]*[a-z]?`)
)

// journeys checks a designer turn of the journey builder (J9): the question,
// suggestions of one line each, none twice, what no journey covers the same
// way (#192), and a draft only from a
// conversion, whose IDs are well formed and distinct, each step's under its
// journey's and each journey's persona one of the draft's.
func journeys(c *checker, n node) {
	c.nonblank(n.at("question"))
	if q := n.at("question"); len(q.text()) > 2000 {
		c.fail(q, "must be at most 2000 bytes")
	}
	suggestions := n.at("suggestions").items()
	for _, s := range suggestions {
		c.oneLine(s, 200)
	}
	c.distinct(suggestions)
	uncovered := n.at("uncovered").items()
	for _, u := range uncovered {
		c.oneLine(u, 200)
	}
	c.distinct(uncovered)
	draft := n.at("draft")
	if draft.value == nil {
		return
	}
	personas := draft.at("personas").items()
	ids := map[string]bool{}
	for _, p := range personas {
		c.match(personaID, p.at("id"))
		c.oneLine(p.at("name"), 200)
		if d := p.at("description"); d.value != nil {
			c.nonblank(d)
		}
		ids[p.at("id").text()] = true
	}
	c.distinct(personas, "id")
	list := draft.at("journeys").items()
	for _, j := range list {
		id := j.at("id")
		c.match(journeyID, id)
		c.oneLine(j.at("title"), 200)
		if p := j.at("persona"); p.value != nil && !ids[p.text()] {
			c.fail(p, "must be the ID of one of the draft's personas")
		}
		for _, field := range []string{"trigger", "success"} {
			if f := j.at(field); f.value != nil {
				c.nonblank(f)
			}
		}
		stepID := full("a step ID of journey "+id.text()+", such as "+id.text()+".1", regexp.QuoteMeta(id.text())+`\.[1-9][0-9]*`)
		journeySteps := j.at("steps").items()
		for _, s := range journeySteps {
			c.match(stepID, s.at("id"))
			c.nonblank(s.at("text"))
		}
		c.distinct(journeySteps, "id")
		c.nonblank(j.at("decisions").items()...)
		c.nonblank(j.at("failures").items()...)
	}
	c.distinct(list, "id")
	c.nonblank(draft.at("open_questions").items()...)
}

// oneLine checks for a non-blank string of one line, of at most most bytes.
func (c *checker) oneLine(n node, most int) {
	if s := n.text(); n.isBlank() || strings.ContainsAny(s, "\r\n") || len(s) > most {
		c.fail(n, "must be one non-blank line of at most %d bytes", most)
	}
}

// planReview checks a plan reviewer's answer (J2.7): blocked names each
// Blocker on one line, and pass names none; the review is never blank.
func planReview(c *checker, n node) {
	c.nonblank(n.at("review"))
	blockers := n.at("blockers").items()
	for _, b := range blockers {
		c.oneLine(b, 1000)
	}
	switch n.at("verdict").text() {
	case "pass":
		if len(blockers) > 0 {
			c.fail(n.at("blockers"), "must be empty when the verdict is pass")
		}
	case "blocked":
		if len(blockers) == 0 {
			c.fail(n.at("blockers"), "must name each Blocker when the verdict is blocked")
		}
	}
}

// issueReport is a milestone run's report on its issues (J3b.5): each issue
// once, each with why, on one line.
func issueReport(c *checker, n node) {
	issues := n.at("issues").items()
	for _, i := range issues {
		c.integer(i.at("issue"), 1)
		c.oneLine(i.at("why"), 1000)
	}
	c.distinct(issues, "issue")
}

// criteriaCommands is the answer of the step that reads, before an issue's
// implementation, which of its acceptance criteria need a command the
// implementer can't execute (#68): each criterion once, on one line, with
// the command and the reason.
func criteriaCommands(c *checker, n node) {
	criteria := n.at("criteria").items()
	for _, x := range criteria {
		c.oneLine(x.at("criterion"), 1000)
		c.oneLine(x.at("reason"), 1000)
		if command := x.at("command"); command.isBlank() || len(command.text()) > 4000 {
			c.fail(command, "must be a non-blank string of at most 4000 bytes")
		}
	}
	c.distinct(criteria, "criterion")
}

// roundLists are a milestone round's lists (J3b.8, #288): the issues that
// need no contract change, each once. by_hand must stay empty: a round holds
// no issue for a manual step (J3b.8); the field is read only for rounds saved
// by older runs. Its
// explanation (#321) says, each once and on one line, which issue a change
// serves, its journey and step, what the operator sees or does there today
// and after delivery, and why; only a change with no direct effect on the
// operator may name no step.
func roundLists(c *checker, n node) {
	explained := n.at("explanation").items()
	for _, e := range explained {
		c.integer(e.at("issue"), 1)
		for _, k := range []string{"journey", "today", "after", "why"} {
			c.oneLine(e.at(k), 1000)
		}
		if step := e.at("step"); e.at("change").text() != "contract_only" || !step.isBlank() {
			c.oneLine(step, 1000)
		}
	}
	c.distinct(explained)
	none := n.at("no_change").items()
	for _, i := range none {
		c.integer(i, 1)
	}
	c.distinct(none)
	byHand := n.at("by_hand").items()
	for _, b := range byHand {
		c.integer(b.at("issue"), 1)
		c.oneLine(b.at("what"), 1000)
	}
	c.distinct(byHand, "issue", "what")
	for _, b := range byHand {
		c.fail(b, "must be empty: a round asks nothing about an install or a proof by hand (J3b.8)")
	}
}

func ledger(c *checker, n node) {
	for _, item := range n.at("items").items() {
		c.nonblank(item.at("item_id"), item.at("marker"))
		if status := item.at("status").text(); status == "created" || status == "reused" {
			c.nonblank(item.at("url"))
		}
	}
}

func onboardingApproval(c *checker, n node) {
	repo, reviewed, merge := n.at("repo"), n.at("reviewed_sha"), n.at("merge_sha")
	c.match(repoName, repo)
	c.nonblank(n.at("base_branch"), n.at("approver"))
	c.match(gitSHA, n.at("assessed_base_sha"), reviewed)
	c.match(utcTime, n.at("decided_at"))

	// A PR-backed record has no merge SHA until the merge. A reused baseline has
	// neither field, and approves the assessed revision itself.
	if pr := n.at("pr_url"); pr.value == nil {
		c.isNull(merge, "while pr_url is null")
		if reviewed.value != n.at("assessed_base_sha").value {
			c.fail(reviewed, "must equal assessed_base_sha while pr_url is null")
		}
	} else {
		c.match(pullURL, pr)
		if pullURL.re.MatchString(pr.text()) {
			inURL := strings.Join(strings.Split(pr.text(), "/")[3:5], "/")
			if asciiLower(inURL) != asciiLower(repo.text()) {
				c.fail(pr, "must be a pull request of repo")
			}
		}
		if merge.value != nil {
			c.match(gitSHA, merge)
		}
	}

	docs := n.at("docs").items()
	if len(docs) == 0 {
		c.fail(n.at("docs"), "must not be empty")
	}
	for _, doc := range docs {
		c.nonblank(doc.at("path"))
		if doc.at("role").text() == "adr_dir" {
			// A directory is compared as a git tree.
			c.isNull(doc.at("sha256"), "for a directory")
			c.isNull(doc.at("section"), "for a directory")
			continue
		}
		c.match(sha256Hex, doc.at("sha256"))
		if section := doc.at("section"); section.value != nil {
			c.nonblank(section)
		}
	}
	c.distinct(docs, "role", "path", "section")
}

func remediation(c *checker, n node) {
	c.match(gitSHA, n.at("commit"))
	c.nonblank(n.at("checks_ref"))
}

func summary(c *checker, n node) {
	run := n.at("run")
	c.nonblank(run.at("run_id"), run.at("project_id"), run.at("workflow"), n.at("outcome"))
	for _, note := range append(n.at("assumptions").items(), n.at("follow_ups").items()...) {
		c.nonblank(note.at("origin"), note.at("text"))
	}
	if head := n.at("head_sha"); head.value != nil {
		c.match(gitSHA, head)
	}
	if usage := n.at("usage"); !usage.isType("object") && usage.value != "unavailable" {
		c.fail(usage, `must be an object or "unavailable"`)
	}
}

func testAudit(c *checker, n node) {
	c.nonblank(n.at("generated_at"))
	evidence := n.at("evidence")
	for _, key := range []string{"bounded_runs", "comparable_runs"} {
		if runs := evidence.at(key); runs.number() > evidence.at("reports_read").number() {
			c.fail(runs, "must not exceed reports_read")
		}
	}

	candidates := n.at("candidates").items()
	for i, candidate := range candidates {
		if rank := candidate.at("rank"); rank.number() != float64(i+1) {
			c.fail(rank, "must be %d, its place in the list", i+1)
		}
		c.nonblank(candidate.at("reason"))
		c.auditCandidate(candidate)
	}
	c.distinct(candidates, "key")

	review := n.at("review")
	limit, inspected := review.at("limit"), review.at("inspected")
	if limit.number() < 0 || limit.number() > float64(len(candidates)) {
		c.fail(limit, "must be from 0 to the number of candidates")
	}
	within := int(max(0, min(limit.number(), float64(len(candidates)))))
	var open, seen []string // the candidates a review may inspect, and did
	for _, candidate := range candidates[:within] {
		open = append(open, candidate.at("key").text())
	}
	for _, key := range inspected.items() {
		if !slices.Contains(open, key.text()) {
			c.fail(key, "must be the key of a candidate within the limit")
		}
		seen = append(seen, key.text())
	}
	c.distinct(inspected.items())

	list := n.at("findings")
	if review.at("status").text() == "done" {
		c.isNull(review.at("reason"), "when the status is done")
	} else {
		c.nonblank(review.at("reason"))
		for _, empty := range []node{inspected, list} {
			if len(empty.items()) > 0 {
				c.fail(empty, "must be empty unless the review is done")
			}
		}
	}
	c.auditFindings(list, seen)
}

// testAuditReview is the test audit's review (J10): the candidates it
// inspected, each once, and exactly one finding for each of them. The merge
// checks them against the draft's candidates (testAudit).
func testAuditReview(c *checker, n node) {
	inspected, findings := n.at("inspected"), n.at("findings")
	var seen []string
	for _, key := range inspected.items() {
		c.nonblank(key)
		seen = append(seen, key.text())
		if !slices.ContainsFunc(findings.items(), func(f node) bool { return f.at("key").text() == key.text() }) {
			c.fail(key, "must have a finding")
		}
	}
	c.distinct(inspected.items())
	c.auditFindings(findings, seen)
}

// auditFindings checks a test audit's findings: each of an inspected
// candidate, once, and an actionable one with its evidence, how to preserve
// and verify it, and its effort.
func (c *checker) auditFindings(list node, seen []string) {
	for _, f := range list.items() {
		if key := f.at("key"); !slices.Contains(seen, key.text()) {
			c.fail(key, "must be an inspected candidate")
		}
		c.nonblank(f.at("simplification"))
		if f.at("actionable").isTrue() {
			c.nonblank(f.at("timing_evidence"), f.at("preserve"), f.at("verify"))
			if effort := f.at("effort"); effort.value == nil {
				c.fail(effort, "must be set for an actionable finding")
			}
		}
	}
	c.distinct(list.items(), "key")
}

// auditCandidate checks that a candidate's key, id and signals agree.
func (c *checker) auditCandidate(n node) {
	id, signals := n.at("id"), n.at("signals")
	if len(signals.items()) == 0 {
		c.fail(signals, "must not be empty")
	}
	var allowed []string
	switch key := n.at("key").text(); key {
	case "suite", "runner":
		if id.text() != key {
			c.fail(id, "must be %q", key)
		}
		allowed = []string{"idle-jobs", "more-jobs"}
		if key == "suite" {
			allowed = []string{"suite-growth"}
			if len(signals.items()) > 1 {
				c.fail(signals, "must hold suite-growth alone")
			}
		}
	default:
		if key != "scenario:"+id.text() {
			c.fail(n.at("key"), "must be suite, runner or scenario:<id>")
		}
		allowed = []string{"slow", "regression"}
	}
	for _, signal := range signals.items() {
		c.oneOf(signal, allowed...)
	}
}

func verification(c *checker, n node) {
	c.match(gitSHA, n.at("baseline_sha"), n.at("head_sha"))
	c.notes(n)
	results := n.at("results").items()
	for _, r := range results {
		c.nonblank(r.at("finding_id"), r.at("evidence"))
		// A finding left as a criterion not confirmed names the acceptance
		// criterion it leaves unproven (#326); a snapshot from before it has
		// no criterion.
		if r.has("criterion") {
			switch crit := r.at("criterion"); {
			case r.at("verdict").text() == "not_confirmable":
				c.nonblank(crit)
			default:
				c.isNull(crit, "unless the verdict is not_confirmable")
			}
		}
	}
	c.distinct(results, "finding_id")
}

// docRoles are the roles a profile may give a contract document.
var docRoles = []string{
	"brief", "user_journey", "customer_journey", "system_design",
	"architecture", "adr_dir", "roadmap",
}

// opt checks a field that may be absent, but not null.
func opt(parent node, key string, check func(node)) {
	if parent.has(key) {
		check(parent.at(key))
	}
}

// bfProfile checks a project profile in the earlier profile format.
func bfProfile(c *checker, n node) {
	c.profile(n, profileFormat{
		keys:          []string{"agent_runner_profile", "remediation_budget"},
		milestoneKeys: []string{"quota_retries"},
		roles:         bfRoles,
	})
}

// profile1 checks a ProdCaptain profile, format 1: the earlier format with
// every loop budget in budgets and every role in roles. The objects that
// format left open are closed here.
func profile1(c *checker, n node) {
	c.profile(n, profileFormat{
		keys:      []string{"version", "budgets", "models", "doc_triage_max_items", "runtime", "tasks", "devices", "ci", "permissions"},
		checkKeys: []string{"network", "skips", "runtime", "setup", "artifacts", "devices", "runner", "services", "seed"},
		roles:     allRoles,
	})
	c.projectRuntime(n)
	if n.at("version").value != 1.0 {
		c.fail(n.at("version"), "must be 1, the profile format this build reads")
	}
	nonblank := func(v node) { c.nonblank(v) }
	count := func(v node) { c.integer(v, 1) }
	opt(n, "budgets", c.budgets)
	opt(n, "models", c.models)
	opt(n, "ci", c.ci)
	// What the operator allowed (#332; J1.8): downloads into ProdCaptain's
	// folders, the services and infrastructure the checks may use, and
	// where each mobile platform's evidence can come from.
	opt(n, "permissions", c.permissions)
	opt(n, "doc_triage_max_items", count)
	opt(n, "require_contract_approval", c.isBool)
	opt(n, "identity_terms", c.nonblankList)
	opt(n, "db", func(v node) {
		c.only(v, "migration_globs")
		opt(v, "migration_globs", c.nonblankList)
	})
	opt(n, "timeouts", func(v node) {
		c.only(v, "agent_s")
		opt(v, "agent_s", count)
	})
	if github := n.at("github"); github.isType("object") {
		c.only(github, "repo", "base_branch", "repos", "labels", "milestones", "project", "docs_label", "lanes")
		opt(github, "repos", func(v node) {
			c.array(v)
			for _, repo := range v.items() {
				c.only(repo, "repo", "purpose")
				c.match(repoName, repo.at("repo"))
				opt(repo, "purpose", c.isString)
			}
		})
		opt(github, "labels", func(v node) {
			c.object(v)
			for _, family := range v.keys() {
				c.nonblankList(v.at(family))
			}
		})
		opt(github, "milestones", c.nonblankList)
		opt(github, "project", func(v node) {
			c.only(v, "owner", "number", "status")
			c.nonblank(v.at("owner"))
			count(v.at("number"))
			opt(v, "status", nonblank)
		})
		opt(github, "docs_label", nonblank)
		opt(github, "lanes", c.nonblankList)
	}
}

// RuntimeKinds are the runtimes a profile may give its project (ADR-024).
var RuntimeKinds = []string{"lima"}

// SkipsFormats are the output formats a check's "skips" may name, from which
// its skipped tests are read (#289): go-test-json, for `go test -json`.
var SkipsFormats = []string{"go-test-json"}

// taskID is a task's or a check's ID: one word, as it names a record file and
// is one word on a command line.
var taskID = full("one word of letters, digits, dots, hyphens and underscores, starting with a letter or digit", `[A-Za-z0-9][A-Za-z0-9._-]*`)

// projectRuntime checks a profile's runtime, its tasks and what its checks
// say of them (ADR-024): a task or a check marked runtime needs the runtime,
// a service task runs in it, and a check's setup names the profile's tasks.
func (c *checker) projectRuntime(n node) {
	hasRuntime := n.has("runtime")
	opt(n, "runtime", func(v node) {
		if !c.only(v, "kind", "network", "cpus", "memory_gib", "disk_gib") {
			return
		}
		c.oneOf(v.at("kind"), RuntimeKinds...)
		opt(v, "network", c.isBool)
		for _, key := range []string{"cpus", "memory_gib", "disk_gib"} {
			opt(v, key, func(size node) { c.integer(size, 1) })
		}
	})
	tasks := map[string]bool{}
	opt(n, "tasks", func(v node) {
		c.array(v)
		for _, task := range v.items() {
			if !c.only(task, "id", "command", "timeout_s", "runtime", "service", "ports") {
				continue
			}
			opt(task, "ports", func(v node) {
				c.array(v)
				for _, port := range v.items() {
					c.integer(port, 1)
					if port.isType("integer") && port.number() > 65535 {
						c.fail(port, "is not a port: give a whole number from 1 to 65535")
					}
				}
				c.distinct(v.items())
				if !task.at("service").isTrue() {
					c.fail(v, "is for a service task, whose ports a mobile check reaches: set service and runtime on it too")
				}
			})
			c.match(taskID, task.at("id"))
			c.nonblank(task.at("command"))
			c.integer(task.at("timeout_s"), 1)
			opt(task, "runtime", c.isBool)
			opt(task, "service", c.isBool)
			if task.at("runtime").isTrue() && !hasRuntime {
				c.fail(task.at("runtime"), "needs the profile's runtime: set one with prodcaptain profile runtime lima")
			}
			if task.at("service").isTrue() && !task.at("runtime").isTrue() {
				c.fail(task.at("service"), "is for a task that runs in the project's runtime: set runtime on it too")
			}
			tasks[strings.ToLower(task.at("id").text())] = true
		}
		c.distinct(v.items(), "id")
	})
	for _, check := range n.at("checks").items() {
		opt(check, "skips", func(v node) { c.oneOf(v, SkipsFormats...) })
		opt(check, "runtime", c.isBool)
		opt(check, "runner", func(v node) { c.nonblank(v) })
		opt(check, "services", c.nonblankList)
		opt(check, "seed", c.nonblankList)
		if check.at("runtime").isTrue() && !hasRuntime {
			c.fail(check.at("runtime"), "needs the profile's runtime: set one with prodcaptain profile runtime lima")
		}
		opt(check, "setup", func(v node) {
			c.array(v)
			for _, id := range v.items() {
				if !tasks[strings.ToLower(id.text())] {
					c.fail(id, "must name one of the profile's tasks: add it with prodcaptain profile add-task")
				}
			}
			c.distinct(v.items())
		})
		opt(check, "artifacts", func(v node) {
			c.array(v)
			for _, path := range v.items() {
				c.relPath(path)
			}
			c.distinct(v.items())
		})
		opt(check, "devices", func(v node) {
			c.array(v)
			for _, d := range v.items() {
				c.oneOf(d, Platforms...)
				if d.isType("string") && !n.at("devices").has(d.text()) {
					c.fail(d, "needs the profile's %s device: set it with prodcaptain profile devices %s", d.text(), d.text())
				}
			}
			c.distinct(v.items())
			if check.at("runtime").isTrue() {
				c.fail(v, "is for a check that builds under the seatbelt on the Mac: a mobile check doesn't run in the runtime")
			}
		})
	}
	c.testDevices(n)
}

// Platforms are the test device platforms a mobile check may use (ADR-025).
var Platforms = []string{"ios", "android"}

// deviceWord is a device setting: one word, as it is an argument of a device
// tool.
var deviceWord = full("one identifier of letters, digits, dots, hyphens and underscores, starting with a letter or digit", `[A-Za-z0-9][A-Za-z0-9._-]*`)

// testDevices checks a profile's test devices (ADR-025): the iOS Simulator's
// device type and runtime, and the Android emulator's AVD.
func (c *checker) testDevices(n node) {
	opt(n, "devices", func(v node) {
		if !c.only(v, Platforms...) {
			return
		}
		opt(v, "ios", func(ios node) {
			if c.only(ios, "device_type", "runtime") {
				c.match(deviceWord, ios.at("device_type"), ios.at("runtime"))
			}
		})
		opt(v, "android", func(android node) {
			if c.only(android, "avd") {
				c.match(deviceWord, android.at("avd"))
			}
		})
	})
}

// PermissionUses are the services and infrastructure a profile may allow
// its checks (#332; J1.8): the project's VM, and GitHub-hosted CI.
var PermissionUses = []string{"runtime", "hosted_ci"}

// EvidenceSources are where a platform's evidence can come from (#332; J1.8).
var EvidenceSources = []string{"simulator", "device", "hosted_ci", "person"}

// permissions checks a profile's permissions: each list holds known IDs,
// each once.
func (c *checker) permissions(v node) {
	if !c.only(v, "downloads", "uses", "evidence") {
		return
	}
	opt(v, "downloads", c.isBool)
	known := func(list node, allowed []string) {
		c.array(list)
		for _, item := range list.items() {
			c.oneOf(item, allowed...)
		}
		c.distinct(list.items())
	}
	opt(v, "uses", func(list node) { known(list, PermissionUses) })
	opt(v, "evidence", func(ev node) {
		if !c.only(ev, Platforms...) {
			return
		}
		for _, platform := range Platforms {
			opt(ev, platform, func(list node) { known(list, EvidenceSources) })
		}
	})
}

// settings checks the user settings, which apply to every project: a profile's
// roles and budgets, with no layer below them but the built-in defaults.
func settings(c *checker, n node) {
	c.only(n, "roles", "budgets", "models", "accounts", "ci")
	opt(n, "roles", func(v node) { c.roleLayer(v, allRoles, "claude", "codex") })
	opt(n, "budgets", c.budgets)
	opt(n, "models", c.models)
	opt(n, "accounts", c.accounts)
	opt(n, "ci", c.ci)
}

// CIModes are where a project's CI may run (ADR-029): hosted, on GitHub, or
// local, on the operator's Mac for the repository's own pull requests.
var CIModes = []string{"hosted", "local"}

// ci checks where CI runs, in the settings or a profile: its mode, when set.
func (c *checker) ci(n node) {
	if c.only(n, "mode") {
		opt(n, "mode", func(v node) { c.oneOf(v, CIModes...) })
	}
}

// accounts checks the account registry (ADR-008): each entry names a sign-in
// folder, never a token. Account 1 is the CLI's default sign-in and has no
// folder of its own; accounts 2 and 3 name theirs.
func (c *checker) accounts(n node) {
	c.array(n)
	for _, a := range n.items() {
		if !c.only(a, "provider", "n", "label", "dir", "billing", "order") {
			continue
		}
		c.oneOf(a.at("provider"), "claude", "codex")
		c.integer(a.at("n"), 1)
		if a.at("n").number() > 3 {
			c.fail(a.at("n"), "must be at most 3: a provider has up to three accounts")
		}
		opt(a, "label", c.isString)
		if a.at("n").number() == 1 {
			if a.has("dir") {
				c.fail(a.at("dir"), "must be absent: account 1 is the CLI's default sign-in")
			}
		} else {
			c.match(absPath, a.at("dir"))
		}
		c.oneOf(a.at("billing"), "subscription", "api")
		c.integer(a.at("order"), 1)
	}
	c.distinct(n.items(), "provider", "n")
}

// Providers are the agent CLIs a model list may name.
var Providers = []string{"claude", "codex"}

// Efforts are the reasoning efforts a role may run at.
var Efforts = []string{"low", "medium", "high", "xhigh"}

// ModelFamilies are the families a listed model may name: review independence
// compares them.
var ModelFamilies = []string{"anthropic", "openai", "google"}

// ModelFields are a listed model's fields that config set addresses as
// models.<provider>.<id>.<field>.
var ModelFields = []string{"label", "efforts", "family"}

// models checks a model list: by provider, each model's ID, its label, the
// efforts it supports and its family. An ID whose last dot-separated segment
// is one of ModelFields is refused: models.<provider>.<id>.<field> could not
// tell it from a field of another model.
func (c *checker) models(n node) {
	if !c.only(n, Providers...) {
		return
	}
	for _, provider := range n.keys() {
		list := n.at(provider)
		c.array(list)
		for _, m := range list.items() {
			if !c.only(m, append([]string{"id"}, ModelFields...)...) {
				continue
			}
			id := m.at("id")
			c.nonblank(id)
			if s, ok := id.value.(string); ok {
				if last := s[strings.LastIndex(s, ".")+1:]; slices.Contains(ModelFields, last) {
					c.fail(id, "must not end in .%s, nor be %s: models.<provider>.<id>.<field> would read it as a field", last, last)
				}
			}
			opt(m, "label", c.isString)
			opt(m, "efforts", func(v node) {
				c.array(v)
				for _, e := range v.items() {
					c.oneOf(e, Efforts...)
				}
				c.distinct(v.items())
			})
			opt(m, "family", func(v node) { c.oneOf(v, ModelFamilies...) })
		}
		c.distinct(list.items(), "id")
	}
}

// Budget is how often a loop may run: by default, and at most.
type Budget struct{ Default, Ceiling int }

// Budgets are the loop budgets a profile, the settings or a run may set (P17).
var Budgets = map[string]Budget{
	"check_repair":     {Default: 2, Ceiling: 5},
	"remediation":      {Default: 2, Ceiling: 20},
	"research":         {Default: 3, Ceiling: 5},
	"journey_turns":    {Default: 200, Ceiling: 200},
	"milestone_issues": {Default: 100, Ceiling: 100},
	"quota_retries":    {Default: 3, Ceiling: 10},
}

func (c *checker) budgets(n node) {
	if !c.only(n, slices.Collect(maps.Keys(Budgets))...) {
		return
	}
	for _, name := range n.keys() {
		budget, known := Budgets[name]
		if !known {
			continue
		}
		v := n.at(name)
		c.integer(v, 0)
		if v.number() > float64(budget.Ceiling) {
			c.fail(v, "must be at most %d, its ceiling", budget.Ceiling)
		}
	}
}

// profileFormat is what sets one profile format apart: the keys only it has,
// and its roles.
type profileFormat struct{ keys, checkKeys, milestoneKeys, roles []string }

// profile checks the rules both profile formats share. A wrongly typed value
// here would weaken a safety control, so it fails.
func (c *checker) profile(n node, format profileFormat) {
	if !c.only(n, append([]string{"id", "worktree", "lifecycle", "allowed_paths", "deny_paths", "context",
		"checks", "roles", "require_contract_approval", "billing", "github", "db",
		"identity_terms", "timeouts", "milestone_runner"}, format.keys...)...) {
		return
	}
	nonblank := func(v node) { c.nonblank(v) }

	c.match(slug, n.at("id"))
	c.match(absPath, n.at("worktree"))
	opt(n, "lifecycle", func(v node) { c.oneOf(v, "active", "inception") })
	opt(n, "allowed_paths", c.nonblankList)
	opt(n, "deny_paths", c.nonblankList)
	opt(n, "agent_runner_profile", nonblank)
	opt(n, "billing", func(v node) {
		c.only(v, "allow_api_billing")
		opt(v, "allow_api_billing", c.isBool)
	})
	opt(n, "checks", func(v node) {
		c.array(v)
		for _, check := range v.items() {
			c.only(check, append([]string{"id", "command", "required", "timeout_s", "not_applicable_reason"}, format.checkKeys...)...)
			c.nonblank(check.at("id"), check.at("command"))
			c.isBool(check.at("required"))
			c.integer(check.at("timeout_s"), 1)
			// A reason leaves the check out of every run, so it must say something.
			if reason := check.at("not_applicable_reason"); reason.value != nil {
				c.nonblank(reason)
			}
			opt(check, "network", c.isBool)
		}
		c.distinct(v.items(), "id")
	})
	// A blank cli falls through to the next layer.
	opt(n, "roles", func(v node) { c.roleLayer(v, format.roles, "claude", "codex", "") })
	opt(n, "milestone_runner", func(v node) {
		c.only(v, append([]string{"ready_statuses", "exclude_labels", "merge_method"}, format.milestoneKeys...)...)
		opt(v, "ready_statuses", c.nonblankList)
		opt(v, "exclude_labels", c.nonblankList)
		opt(v, "merge_method", func(m node) { c.oneOf(m, "merge", "squash", "rebase") })
		opt(v, "quota_retries", func(q node) { c.integer(q, 0) })
	})

	github := n.at("github")
	if github.value != nil {
		c.object(github)
	}
	// The default applies only when the field is absent.
	if !n.has("lifecycle") || n.at("lifecycle").text() == "active" {
		c.match(repoName, github.at("repo"))
		c.nonblank(github.at("base_branch"))
	}

	context := n.at("context")
	if !c.only(context, "docs", "rules", "canonical_docs", "plans_dir", "research_dir",
		"architecture_dir", "skill_notes", "contracts_project") {
		return
	}
	// The project whose profile holds this project's contract documents
	// (#182), by its id.
	opt(context, "contracts_project", func(v node) { c.match(slug, v) })
	docs := context.at("docs")
	c.array(docs)
	// The contracts are that project's, so none is mapped here (ADR-018).
	if context.has("contracts_project") && len(docs.items()) > 0 {
		c.fail(context.at("contracts_project"), "takes the contracts from another project, so context.docs must be empty: empty context.docs, or remove context.contracts_project")
	}
	for _, doc := range docs.items() {
		c.only(doc, "role", "path", "section")
		c.oneOf(doc.at("role"), docRoles...)
		c.relPath(doc.at("path"))
		opt(doc, "section", nonblank)
	}
	c.distinct(docs.items(), "role", "path", "section")
	for _, key := range []string{"rules", "canonical_docs"} {
		if list := context.at(key); list.value != nil {
			c.array(list)
			for _, path := range list.items() {
				c.relPath(path)
			}
		}
	}
	for _, key := range []string{"plans_dir", "research_dir", "architecture_dir"} {
		if dir := context.at(key); dir.value != nil {
			c.relPath(dir)
		}
	}
}

// notes checks the assumptions and follow-ups of a role's output or a
// challenge decision. A null source means the project documents are silent.
func (c *checker) notes(n node) {
	for _, a := range n.at("assumptions").items() {
		c.nonblank(a.at("text"))
		if source := a.at("source"); source.value != nil {
			c.nonblank(source)
		}
	}
	c.nonblank(n.at("follow_ups").items()...)
}

func (c *checker) nonblankList(n node) {
	c.array(n)
	c.nonblank(n.items()...)
}

// parentSegment finds a ".." segment, also before a line break.
var parentSegment = regexp.MustCompile(`(?m)(^|/)\.\.(/|$)`)

// relPath checks for a path relative to the worktree that stays inside it.
func (c *checker) relPath(n node) {
	if n.isBlank() || strings.HasPrefix(n.text(), "/") || parentSegment.MatchString(n.text()) {
		c.fail(n, `must be a relative path with no ".." segment`)
	}
}

// globalRoles checks the global role defaults, which have no layer below them
// for a blank cli to fall through to.
func globalRoles(c *checker, n node) { c.roleLayer(n, bfRoles, "claude", "codex") }

// The roles earlier profiles may set, and those ProdCaptain's may: it
// has no Agent Runner profile set to pick the implementer and the designer.
var (
	bfRoles  = []string{"reviewer", "challenger", "verifier", "drafter"}
	allRoles = append([]string{"implementer", "designer"}, bfRoles...)
)

// roleLayer checks a roles object, a profile's or the global one.
func (c *checker) roleLayer(n node, roles []string, clis ...string) {
	if !c.only(n, roles...) {
		return
	}
	for _, key := range n.keys() {
		role := n.at(key)
		if role.value == nil || !c.only(role, "cli", "model", "effort", "label") {
			continue
		}
		if cli := role.at("cli"); cli.value != nil {
			c.oneOf(cli, clis...)
		}
		for _, field := range []string{"model", "effort", "label"} {
			if v := role.at(field); v.value != nil {
				c.isString(v)
			}
		}
	}
}

// projectShapeSetup checks the setup block the project-shape skill writes.
// Every field is required: each value's check refuses a missing one.
func projectShapeSetup(c *checker, n node) {
	c.only(n, "repo", "labels", "docs_label", "milestones")

	repo := n.at("repo")
	c.only(repo, "owner", "name", "visibility", "base_branch")
	c.match(githubSlug, repo.at("owner"), repo.at("name"), repo.at("base_branch"))
	c.oneOf(repo.at("visibility"), "private", "public")

	labels, docsLabel := n.at("labels"), n.at("docs_label")
	c.array(labels)
	var names []node
	for _, label := range labels.items() {
		name := label.at("name")
		c.only(label, "name", "family", "color", "description")
		c.line(name, 1, 50)
		c.match(labelGroup, label.at("family"))
		c.match(labelColor, label.at("color"))
		c.line(label.at("description"), 0, 100)
		// GitHub compares label names without case.
		names = append(names, node{name.path, asciiLower(name.text())})
	}
	c.distinct(names)
	if !slices.ContainsFunc(labels.items(), func(l node) bool {
		name, ok := l.at("name").value.(string)
		return ok && docsLabel.value == name
	}) {
		c.fail(docsLabel, "must be the name of one of the labels")
	}

	milestones := n.at("milestones")
	c.array(milestones)
	for _, m := range milestones.items() {
		c.only(m, "title", "description")
		c.line(m.at("title"), 0, 100)
		c.nonblank(m.at("title"))
		c.line(m.at("description"), 0, 100)
	}
	c.distinct(milestones.items(), "title")
}

// line checks for one line of least to most characters with no backtick.
func (c *checker) line(n node, least, most int) {
	s, ok := n.value.(string)
	if length := utf8.RuneCountInString(s); !ok || strings.ContainsAny(s, "\r\n`") || length < least || length > most {
		c.fail(n, "must be one line of %d to %d characters with no backtick", least, most)
	}
}
