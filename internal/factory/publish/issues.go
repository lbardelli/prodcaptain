package publish

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/contract"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// The statuses of a ledger item, per schemas/ledger.json.
const (
	StatusCreated = "created"
	StatusReused  = "reused"
	StatusFailed  = "failed"
	StatusPending = "pending"
)

// LedgerItem is one item of the ledger.
type LedgerItem struct {
	ItemID  string   `json:"item_id"`
	Marker  string   `json:"marker"`
	Status  string   `json:"status"`
	URL     *string  `json:"url"`
	Missing []string `json:"missing"`
}

// Ledger is the run's publication ledger, LedgerFile, per
// schemas/ledger.json: each item's status and issue. It is a record, not the
// source of truth: publish.issues looks for each item's marker on GitHub
// before it writes.
type Ledger struct {
	Items    []LedgerItem `json:"items"`
	Partial  bool         `json:"partial"`
	Warnings []string     `json:"warnings"`
}

func done(status string) bool { return status == StatusCreated || status == StatusReused }

// ReadLedger reads the ledger of a run folder.
func ReadLedger(runDir string) (Ledger, error) {
	var l Ledger
	err := readJSON(filepath.Join(runDir, Dir, LedgerFile), &l)
	return l, err
}

func (p *publication) saveLedger(l *Ledger) error {
	l.Items, l.Warnings = nonNil(l.Items), nonNil(l.Warnings)
	for i := range l.Items {
		l.Items[i].Missing = nonNil(l.Items[i].Missing)
	}
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := schema.Validate(p.schemas, "ledger", data); err != nil {
		return fmt.Errorf("the ledger: %w", err)
	}
	return stateio.WriteJSONDurable(p.path(LedgerFile), l)
}

// matches says whether a ledger entry is the record's item as it stands
// now: the same ID and marker, and a done entry's issue in the item's
// repository.
func matches(it item, li LedgerItem) bool {
	if li.ItemID != it.ItemID || li.Marker != it.Marker {
		return false
	}
	if li.URL == nil {
		return !done(li.Status)
	}
	return done(li.Status) && strings.Contains(strings.ToLower(*li.URL), "/"+strings.ToLower(it.Repo)+"/issues/")
}

// approved is the publication record a write may follow: the one
// publish.validate wrote, from a source that is still current. For a plan,
// the plan is bound again (bind): one edited, or whose review changed, since
// validation stops the write. For a feature brief, the brief must still be
// at the sha256 it was validated from.
func (p *publication) approved() (record, error) {
	kind, err := p.kind()
	if err != nil {
		return record{}, err
	}
	var rec record
	if err := readJSON(p.path(PublicationFile), &rec); err != nil {
		return record{}, p.again("there is no publication record %s: run publish.validate first", p.path(PublicationFile))
	}
	if rec.Source.Kind != kind {
		return record{}, p.again("the publication record is of a %s, and this run publishes from a %s", rec.Source.Kind, kind)
	}
	if kind == KindPlan {
		b, err := p.bind()
		if err != nil {
			return record{}, err
		}
		if rec.Binding == nil || b.Plan != rec.Binding.Plan || b.SHA256 != rec.Binding.SHA256 {
			return record{}, p.again("the plan is stale: the publication was validated from %s at sha256 %s, and the reviewed plan is now %s at sha256 %s",
				rec.Source.Path, short(rec.Source.SHA256), b.Plan, short(b.SHA256))
		}
	}
	if kind == KindFeatureBrief {
		brief, ok := localPath(rec.Source.Path)
		data, err := os.ReadFile(p.abs(brief)) // #nosec G304 -- a worktree file
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return record{}, err
		}
		if !ok || err != nil || contract.SHA256(data) != rec.Source.SHA256 {
			return record{}, p.again("the feature brief %s changed after the publication was validated from it at sha256 %s", rec.Source.Path, short(rec.Source.SHA256))
		}
	}
	return rec, nil
}

// lock takes the project's publish lock, ~/.prodcaptain/locks/<project>-publish.lock,
// for the step: one publication per project at a time. Another one holding
// it fails the step, to be resumed once that one ends. The lock ends with
// the process, however it ends.
func (p *publication) lock() (func(), error) {
	path := filepath.Join(p.home, "locks", p.profile.ID+"-publish.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) // #nosec G304 -- ProdCaptain's own lock file
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { // #nosec G115 -- live file descriptor
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, p.refuse("wait for the other publication to end", "another run is publishing to project %s (%s is held)", p.profile.ID, path)
		}
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) // #nosec G115 -- live file descriptor
		_ = f.Close()
	}, nil
}

// issues is publish.issues (J7.2): under the
// publish lock, it publishes the record's items one at a time. Each item's
// issue is first looked for by its marker, in a fresh list of the
// repository's issues: one found is reused, and only an item with none is
// created, so a crash after a create, a resume or a new run never creates it
// again (P15, P19). The ledger records each item as it goes. Once every
// item has its issue, each issue's "## Dependencies" section lists the
// issues of the items it depends on, written only when it differs. Every
// write goes through ghx, one at a time and at least 1 s apart, and waits
// out a rate limit; a limit that outlasts the wait fails the step with the
// ledger partial, and a resume continues from it.
// With: kind, and plan and review for a plan. Captures: created, reused and
// linked. The test audit's (kind test-audit) publishes its report's findings
// instead (issuesTestAudit).
func (p *publication) issues(ctx context.Context) (steps.Result, error) {
	kind, err := p.kind()
	if err != nil {
		return steps.Result{}, err
	}
	if kind == KindTestAudit {
		return p.issuesTestAudit(ctx)
	}
	unlock, err := p.lock()
	if err != nil {
		return steps.Result{}, err
	}
	defer unlock()
	rec, err := p.approved()
	if err != nil {
		return steps.Result{}, err
	}
	if kind != KindDocs {
		if err := p.preparedMatches(rec); err != nil {
			return steps.Result{}, err
		}
	}
	if rec.Binding != nil && rec.Binding.Project != nil {
		if err := p.chosenProjectWritable(ctx, p.projectFor(rec.Binding)); err != nil {
			return steps.Result{}, err
		}
	}
	var old Ledger
	_ = readJSON(p.path(LedgerFile), &old)
	led := &Ledger{Partial: true, Warnings: old.Warnings}
	for _, it := range rec.Items {
		li := LedgerItem{ItemID: it.ItemID, Marker: it.Marker, Status: StatusPending}
		for _, o := range old.Items {
			if done(o.Status) && matches(it, o) {
				li.Status, li.URL = o.Status, o.URL
			}
		}
		led.Items = append(led.Items, li)
	}
	if err := p.saveLedger(led); err != nil {
		return steps.Result{}, err
	}
	counts := map[string]int{}
	for i, it := range rec.Items {
		li := &led.Items[i]
		if done(li.Status) {
			continue
		}
		// A fresh list for each item: an issue that appeared since the last
		// create, by this run or another, is seen before this one.
		listed, err := p.issuesOf(ctx, it.Repo)
		if err != nil {
			return steps.Result{}, err
		}
		found, err := p.find(listed, it, rec.Source.Path)
		if err != nil {
			return steps.Result{}, err
		}
		if found != nil {
			li.Status, li.URL = StatusReused, &found.URL
		} else {
			if is, other := sameWork(listed, it); is != nil {
				return steps.Result{}, p.again("#%d in %s, published from this plan revision as %s, has the title of %s, %q: publishing %s would duplicate it",
					is.Number, it.Repo, other, it.ItemID, it.Title, it.ItemID)
			}
			url, err := p.create(ctx, it)
			if err != nil {
				li.Status = StatusFailed
				var limited *ghx.RateLimitError
				if errors.As(err, &limited) {
					li.Status = StatusPending
				}
				if serr := p.saveLedger(led); serr != nil {
					return steps.Result{}, serr
				}
				return steps.Result{}, err
			}
			li.Status, li.URL = StatusCreated, &url
		}
		counts[li.Status]++
		if err := p.saveLedger(led); err != nil {
			return steps.Result{}, err
		}
	}
	linked, err := p.link(ctx, rec, led)
	if err != nil {
		return steps.Result{}, err
	}
	led.Partial = false
	if err := p.saveLedger(led); err != nil {
		return steps.Result{}, err
	}
	captures := map[string]string{"created": strconv.Itoa(counts[StatusCreated]), "reused": strconv.Itoa(counts[StatusReused]),
		"linked": strconv.Itoa(linked), "ledger": p.path(LedgerFile)}
	return ok(captures, map[string]any{"created": counts[StatusCreated], "reused": counts[StatusReused], "linked": linked, "items": led.Items}), nil
}

// find is the issue of listed that is the item's, by its marker: for a
// revision-stable item, its issue at any revision of the plan at source. One
// completed since validation is refused: the publication would add new work
// to it, unless it already took this revision's.
func (p *publication) find(listed []issue, it item, source string) (*issue, error) {
	id := stableID(it.Marker)
	for i, is := range listed {
		switch {
		case id == "":
			if strings.Contains(is.Body, it.Marker) {
				return &listed[i], nil
			}
		case isStable(is.Body, id, source):
			if is.closed() && !covers(is.Body, it.Marker) {
				return nil, p.again("#%d, the issue of %s, was closed after validation, so it takes no new work", is.Number, id)
			}
			return &listed[i], nil
		}
	}
	return nil, nil
}

var (
	issueURL = regexp.MustCompile(`https?://\S+/issues/([0-9]+)`)
	// itemMarker reads the item ID up to the marker's end, so the marker of
	// an issue published with another ID format is still read.
	itemMarker = regexp.MustCompile(`<!-- factory-item: ([0-9a-f]+)/([^\n]+?) -->`)
)

// sameWork is the issue of listed, and its item ID, published from the
// same plan revision as it, under another item's marker, with its title:
// the same work, drafted again under another ID. nil when there is none.
func sameWork(listed []issue, it item) (*issue, string) {
	m := itemMarker.FindStringSubmatch(it.Marker)
	if m == nil {
		return nil, ""
	}
	title := normalTitle(it.Title)
	for i, is := range listed {
		if normalTitle(is.Title) != title || strings.Contains(is.Body, it.Marker) {
			continue
		}
		for _, o := range itemMarker.FindAllStringSubmatch(is.Body, -1) {
			if o[1] == m[1] && o[2] != m[2] {
				return &listed[i], o[2]
			}
		}
	}
	return nil, ""
}

// normalTitle is a title as two titles are compared: lowercase, with its
// spaces collapsed.
func normalTitle(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(title), " "))
}

// create creates the item's issue, and returns its URL.
func (p *publication) create(ctx context.Context, it item) (string, error) {
	args := []string{"issue", "create", "--repo", it.Repo, "--title", it.Title, "--body-file", "-"}
	for _, l := range it.Labels {
		args = append(args, "--label", l)
	}
	if it.Milestone != nil {
		args = append(args, "--milestone", *it.Milestone)
	}
	out, err := p.gh.Do(ctx, ghx.Request{Args: args, Stdin: []byte(it.Body), Write: true})
	if err != nil {
		return "", err
	}
	p.written()
	url := issueURL.FindString(string(out))
	if url == "" {
		return "", p.refuse("check the issues of "+it.Repo+" for its marker "+it.Marker,
			"gh created the issue of %s but printed no issue URL", it.ItemID)
	}
	return url, nil
}

// link writes each issue's "## Dependencies" section, where it differs from
// what the issue has. An open
// revision-stable issue also takes this revision's acceptance criteria and
// contract refs, keeping the ticks of the criteria that are unchanged, even
// when it covered this revision before another one, and a covers line for
// a revision it doesn't cover yet. An
// edit over GitHub's body limit is refused, with nothing written. It returns
// how many issues it changed.
func (p *publication) link(ctx context.Context, rec record, led *Ledger) (int, error) {
	byID := map[string]int{}
	for i, it := range rec.Items {
		byID[it.ItemID] = i
	}
	linked := 0
	for i, it := range rec.Items {
		section := ""
		var deps [][2]string // repository, number
		for _, d := range it.DependsOn {
			j := byID[d]
			n := number(*led.Items[j].URL)
			deps = append(deps, [2]string{rec.Items[j].Repo, n})
			ref := "#" + n
			if rec.Items[j].Repo != it.Repo {
				ref = rec.Items[j].Repo + ref
			}
			section += "- Blocked by " + ref + "\n"
		}
		if section != "" {
			section = "## Dependencies\n" + section
		}
		n := number(*led.Items[i].URL)
		out, err := p.gh.Read(ctx, "issue", "view", n, "--repo", it.Repo, "--json", "body,state")
		if err != nil {
			return linked, err
		}
		var cur issue
		if err := json.Unmarshal(out, &cur); err != nil {
			return linked, p.refuse("check `gh issue view "+n+" --repo "+it.Repo+"`", "gh printed no issue #%s", n)
		}
		next := setDependencies(cur.Body, section)
		id := stableID(it.Marker)
		if id != "" && !cur.closed() {
			for _, heading := range []string{"Acceptance criteria", "Contract refs"} {
				next = setSection(next, heading, ticked(cur.Body, sectionOf(it.Body, heading)))
			}
		}
		if id != "" && !strings.Contains(next, it.Marker) {
			next = addCovers(next, coversLine(it.Marker))
		}
		if strings.TrimRight(next, "\n") == strings.TrimRight(cur.Body, "\n") {
			continue
		}
		// A completed revision-stable issue never takes new work. One that
		// already took this revision's, and whose blockers here are all
		// closed, has none left: it is reused as it is.
		if id != "" && cur.closed() {
			if covers(cur.Body, it.Marker) {
				closed, err := p.allClosed(ctx, deps)
				if err != nil {
					return linked, err
				}
				if closed {
					continue
				}
				return linked, p.refuse("reopen #"+n+" in "+it.Repo, "#%s, the issue of %s, was closed while its blockers are open", n, id)
			}
			return linked, p.again("#%s, the issue of %s, was closed after publication: its dependencies would change", n, id)
		}
		if size := len([]rune(next)); size > maxBody {
			return linked, p.refuse("shorten the body of #"+n+" in "+it.Repo, "#%s, the issue of %s, would be %d characters, over GitHub's %d", n, it.ItemID, size, maxBody)
		}
		if _, err := p.gh.Do(ctx, ghx.Request{Args: []string{"issue", "edit", n, "--repo", it.Repo, "--body-file", "-"}, Stdin: []byte(next), Write: true}); err != nil {
			return linked, err
		}
		p.written()
		linked++
	}
	return linked, nil
}

// allClosed reports whether every issue of deps ({repository, number}) is
// closed.
func (p *publication) allClosed(ctx context.Context, deps [][2]string) (bool, error) {
	for _, d := range deps {
		out, err := p.gh.Read(ctx, "issue", "view", d[1], "--repo", d[0], "--json", "state")
		if err != nil {
			return false, err
		}
		var i issue
		if err := json.Unmarshal(out, &i); err != nil || i.State == "" {
			return false, p.refuse("check `gh issue view "+d[1]+" --repo "+d[0]+"`", "gh printed no state of #%s", d[1])
		}
		if !i.closed() {
			return false, nil
		}
	}
	return true, nil
}

func number(url string) string {
	if m := issueURL.FindStringSubmatch(url); m != nil {
		return m[1]
	}
	return ""
}

var generatedBlocker = regexp.MustCompile(`^- Blocked by (?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#[0-9]+[ \t\r]*$`)

// setDependencies sets the generated "## Dependencies" section of body to
// section, outside code fences: it replaces the heading and its "Blocked by"
// lines, keeps any prose after them, and keeps Contract refs last. An empty
// section removes the generated lines.
func setDependencies(body, section string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	fenced, open := FencedLines(lines)
	start, end, insertAt := len(lines), len(lines), len(lines)
	// A fence left open runs to the end: nothing goes inside it.
	fenceStart := len(lines)
	for open && fenceStart > 0 && fenced[fenceStart-1] {
		fenceStart--
	}
	for i, line := range lines {
		if fenced[i] {
			continue
		}
		switch strings.TrimRight(line, " \t\r") {
		case "## Contract refs":
			insertAt = i
		case "## Dependencies":
			next := i + 1
			for next < len(lines) && generatedBlocker.MatchString(lines[next]) {
				next++
			}
			if next > i+1 {
				start, end = i, next
			}
		}
	}
	if start == len(lines) {
		if section == "" {
			return body
		}
		insertAt = min(insertAt, fenceStart)
		start, end = insertAt, insertAt
	}
	var parts []string
	for _, part := range []string{strings.Join(lines[:start], "\n"), section, strings.Join(lines[end:], "\n")} {
		if part = strings.Trim(part, "\n"); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// sectionOf is body's "## <heading>" section, heading line included, up to
// the next level-2 heading outside code fences; "" when it has none.
func sectionOf(body, heading string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	start, end := sectionBounds(lines, heading)
	if start < 0 {
		return ""
	}
	return strings.Join(lines[start:end], "\n") + "\n"
}

// sectionBounds are the lines [start, end) of the "## <heading>" section,
// outside code fences; start is -1 when there is none.
func sectionBounds(lines []string, heading string) (start, end int) {
	fenced, _ := FencedLines(lines)
	start, end = -1, len(lines)
	for i, line := range lines {
		if fenced[i] || !strings.HasPrefix(line, "## ") {
			continue
		}
		switch {
		case start < 0 && strings.TrimRight(line, " \t\r") == "## "+heading:
			start = i
		case start >= 0:
			return start, i
		}
	}
	return start, end
}

// setSection sets body's "## <heading>" section to section: it replaces the
// one body has, or, without one, puts it before the sections ProdCaptain
// renders after it (Contract refs stays last); an empty section removes it.
func setSection(body, heading, section string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	start, end := sectionBounds(lines, heading)
	if start < 0 {
		if section == "" {
			return body
		}
		start = len(lines)
		after := []string{"Evidence", "Sources", "Dependencies", "Contract refs"}
		if heading == "Contract refs" {
			after = nil
		}
		for _, h := range after {
			if s, _ := sectionBounds(lines, h); s >= 0 && s < start {
				start = s
			}
		}
		end = start
	}
	var parts []string
	for _, part := range []string{strings.Join(lines[:start], "\n"), section, strings.Join(lines[end:], "\n")} {
		if part = strings.Trim(part, "\n"); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n\n") + "\n"
}

var checked = regexp.MustCompile(`^- \[[xX]\] `)

// ticked is section with each criterion ticked that body's Acceptance
// criteria section ticks with the same text.
func ticked(body, section string) string {
	done := map[string]bool{}
	for _, l := range strings.Split(sectionOf(body, "Acceptance criteria"), "\n") {
		if checked.MatchString(l) {
			done[listText(l)] = true
		}
	}
	lines := strings.Split(section, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "- [ ] ") && done[listText(l)] {
			lines[i] = "- [x] " + strings.TrimPrefix(l, "- [ ] ")
		}
	}
	return strings.Join(lines, "\n")
}

// stableMarker is the marker of a revision-stable item of a plan: a phase
// closeout, closeout-<group>-<docs|tests|overview>, or the release-readiness
// item, release-<slug>, each with -<n> on a follow-up. Its issue is reused
// at any revision of the same plan.
var stableMarker = regexp.MustCompile(`^<!-- factory-item: [0-9a-f]+/((?:closeout-[a-z0-9]+(?:-[a-z0-9]+)*-(?:docs|tests|overview)|release-[a-z0-9]+(?:-[a-z0-9]+)*)(?:-[0-9]+)?) -->$`)

// stableID is the revision-stable item ID the marker names, or "".
func stableID(marker string) string {
	if m := stableMarker.FindStringSubmatch(marker); m != nil {
		return m[1]
	}
	return ""
}

// isStable reports whether body is the revision-stable item id's issue of
// the plan at source: it carries id's marker at any revision, and the plan's
// Source line, so another plan's item of the same ID is never reused.
func isStable(body, id, source string) bool {
	return regexp.MustCompile(`<!-- factory-item: [0-9a-f]{7,64}/`+regexp.QuoteMeta(id)+` -->`).MatchString(body) &&
		regexp.MustCompile(`(?m)^Source: `+regexp.QuoteMeta(source)+`\r?$`).MatchString(body)
}

var coversPattern = regexp.MustCompile(`^<!-- factory-covers: [0-9a-f]+/[a-z0-9-]+ -->\r?$`)

// coversLine records, on a revision-stable issue reused from an earlier
// revision, that it took the work of the revision the marker names.
func coversLine(marker string) string {
	return strings.Replace(marker, "<!-- factory-item: ", "<!-- factory-covers: ", 1)
}

// covers reports whether body already took the work of the marker's
// revision: it was filed from it, or reused and linked for it.
func covers(body, marker string) bool {
	return strings.Contains(body, marker) || strings.Contains(body, coversLine(marker))
}

// addCovers adds line after body's marker, Source and earlier covers lines,
// unless body has it.
func addCovers(body, line string) string {
	lines := strings.Split(body, "\n")
	if slices.ContainsFunc(lines, func(l string) bool { return strings.TrimRight(l, "\r") == line }) {
		return body
	}
	at := 0
	for i, l := range lines {
		switch {
		case at == 0 && strings.HasPrefix(l, "<!-- factory-item: "),
			at == i && (strings.HasPrefix(l, "Source: ") || coversPattern.MatchString(l)):
			at = i + 1
		}
	}
	return strings.Join(slices.Insert(lines, at, line), "\n")
}

// followUp picks, from the prefetched issues, what to publish the
// revision-stable item id as: n is 1 for the id itself, or the first
// follow-up, <id>-<n>, that already covers this revision (sha7) or is not
// closed. A completed issue never takes new work, and one that already took
// this revision's is the item itself, so publishing the revision again never
// files it again. closed is the number of the last completed one.
func followUp(issues []issue, id, source, sha7 string) (n, closed int) {
	for n = 1; ; n++ {
		cur := id
		if n > 1 {
			cur = fmt.Sprintf("%s-%d", id, n)
		}
		marker := "<!-- factory-item: " + sha7 + "/" + cur + " -->"
		for _, i := range issues {
			if isStable(i.Body, cur, source) && covers(i.Body, marker) {
				return n, closed
			}
		}
		found := false
		for _, i := range issues {
			if isStable(i.Body, cur, source) && i.closed() {
				closed, found = i.Number, true
				break
			}
		}
		if !found {
			return n, closed
		}
	}
}

// viewerCanUpdateQuery reads whether the authenticated account can change a
// Project, which adding an item needs.
const viewerCanUpdateQuery = `query($id: ID!) { node(id: $id) { ... on ProjectV2 { viewerCanUpdate } } }`

// chosenProjectWritable stops publication before any issue is created unless
// the Project the plan chose exists and the account can add items to it. It
// never falls back to the profile's Project (#65).
func (p *publication) chosenProjectWritable(ctx context.Context, c *projectConfig) error {
	number := strconv.Itoa(c.Number)
	out, err := p.gh.Read(ctx, "project", "view", number, "--owner", c.Owner, "--format", "json")
	if err != nil {
		return err
	}
	var proj struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(out, &proj) != nil || proj.ID == "" {
		return p.refuse("check `gh project view "+number+" --owner "+c.Owner+"`", "gh printed no Project ID for Project %s of %s, which the plan chose, so no issue was created", number, c.Owner)
	}
	out, err = p.gh.Read(ctx, "api", "graphql", "-f", "query="+viewerCanUpdateQuery, "-f", "id="+proj.ID)
	if err != nil {
		return err
	}
	var resp struct {
		Data struct {
			Node struct {
				CanUpdate *bool `json:"viewerCanUpdate"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil || resp.Data.Node.CanUpdate == nil {
		return p.refuse("check `gh api graphql` access to Project "+number+" of "+c.Owner, "gh printed no write access for Project %s of %s, which the plan chose, so no issue was created", number, c.Owner)
	}
	// Placement also needs the credential's project scope. A classic token
	// lists its scopes; a token that doesn't (fine-grained) is judged by
	// viewerCanUpdate alone.
	out, err = p.gh.Read(ctx, "api", "--include", "user")
	if err != nil {
		return err
	}
	if scopes, listed := oauthScopes(out); listed && !slices.Contains(scopes, "project") {
		return &refusal{
			reason: fmt.Sprintf("gh's token lacks the project scope, which placing issues on Project %s of %s, which the plan chose, needs, so no issue was created", number, c.Owner),
			next:   scopeNext(p.in.RunID()),
		}
	}
	if !*resp.Data.Node.CanUpdate {
		return &refusal{
			reason: fmt.Sprintf("the account can't add items to Project %s of %s, which the plan chose, so no issue was created", number, c.Owner),
			next: "give gh's account write access to Project " + number + " of " + c.Owner + ", then `prodcaptain resume " + p.in.RunID() +
				"`; to use another Project, review the revised plan, then " + p.in.AbandonThenRerun(),
		}
	}
	return nil
}

// preparedMatches refuses to create issues on a Project other than the one
// publish.structure prepared in this run, as when the plan was revised to
// name another Project (or none) after it. A plan that chose a Project needs
// the record of what was prepared: without it, as in a run an earlier build
// started, nothing shows the Project's Status was set up. The setup is a
// write, which resume doesn't go back to, so the way out is a new run.
func (p *publication) preparedMatches(rec record) error {
	var got structureRecord
	chose := rec.Binding != nil && rec.Binding.Project != nil
	err := readJSON(p.path(StructureFile), &got)
	prepChose := got.Project != nil && got.Project.Chosen
	// A record that can't be read whole proves nothing, even when part of
	// it decoded.
	if err != nil && (chose || prepChose) || chose && got.Project == nil {
		why := "publish.structure recorded no prepared Project"
		if err != nil {
			why = fmt.Sprintf("the setup record %s can't be read (%v)", p.path(StructureFile), err)
		}
		return p.again("%s, and the plan chose %s, so no issue was created", why, preparedOf(p.projectFor(rec.Binding)))
	}
	// A run that chose no Project, then or now, publishes to the profile's
	// current Project, as it does without this check.
	if got.Project == nil || (!chose && !prepChose) {
		return nil
	}
	want := preparedOf(p.projectFor(rec.Binding))
	want.Chosen = chose
	if *got.Project == want {
		return nil
	}
	return p.again("publish.structure prepared %s, and the validated plan targets %s, so no issue was created", *got.Project, want)
}

// oauthScopes is the scopes of the X-Oauth-Scopes header of a gh api
// --include answer; listed is false when the answer has none.
func oauthScopes(out []byte) (scopes []string, listed bool) {
	for _, line := range strings.Split(string(out), "\n") {
		name, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !strings.EqualFold(name, "X-Oauth-Scopes") {
			continue
		}
		for _, s := range strings.Split(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				scopes = append(scopes, s)
			}
		}
		return scopes, true
	}
	return nil, false
}

// scopeNext is the way to add the project scope: a stored credential is
// refreshed, but GH_TOKEN and GITHUB_TOKEN override it, so refreshing leaves
// the next resume reading the same token.
func scopeNext(run string) string {
	if os.Getenv("GH_TOKEN") != "" || os.Getenv("GITHUB_TOKEN") != "" {
		return "replace GH_TOKEN or GITHUB_TOKEN with a token that has the project scope, then `prodcaptain resume " + run + "`"
	}
	return "add it with `gh auth refresh -s project`, then `prodcaptain resume " + run + "`"
}
