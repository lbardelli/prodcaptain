package deliver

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

	"prodcaptain/internal/engine/stateio"
	"prodcaptain/internal/factory/criteria"
	"prodcaptain/internal/factory/fetch"
	"prodcaptain/internal/factory/handoff"
	"prodcaptain/internal/ghx"
	"prodcaptain/internal/schema"
	"prodcaptain/internal/steps"
)

// ReviewCycleFile is the review cycle's state in the run folder, as the
// review package names it (review.CycleFile): deliver.description reads the
// findings it left as criteria not confirmed there.
const ReviewCycleFile = "review-cycle.json"

// Unconfirmed is an accepted finding the review cycle left as a criterion
// not confirmed (J3.10, #326): the fix step said what evidence is missing for
// an acceptance criterion and why no step of the run can produce it, and the
// verifier agreed, naming the criterion it leaves unproven.
type Unconfirmed struct {
	FindingID string `json:"finding_id"`
	Criterion string `json:"criterion"`
	Missing   string `json:"missing"`
}

// Line is the criterion as the description lists it, with its finding.
func (u Unconfirmed) Line() string {
	return oneLine(u.Criterion) + " (finding " + oneLine(u.FindingID) + ": " + oneLine(u.Missing) + ")"
}

// ReadUnconfirmed reads the findings the review cycle left as criteria not
// confirmed, from its state in the run folder; none when it has no state.
func ReadUnconfirmed(runDir string) ([]Unconfirmed, error) {
	path := filepath.Join(runDir, ReviewCycleFile)
	data, err := os.ReadFile(path) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c struct {
		Unconfirmed []Unconfirmed `json:"unconfirmed"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c.Unconfirmed, nil
}

// description is deliver.description (#326): it brings ProdCaptain's block of
// pull request with.pr's description into agreement with the review cycle's
// fix rounds, so a finding about the description is fixed in the run, and no
// agent writes to GitHub. The review cycle runs it inside deliver.commit of
// each fix round and comment.post (syncDescription). Its inputs: pr; cycle (optional), the fix round
// just made, whose handoff's review.description replaces the block's Summary;
// without it, the end of the cycle, when the findings it left as criteria not
// confirmed are known; and issue (optional; else the run's issue.json).
//
// From the fix rounds' handoffs up to that round, the block gains each
// criterion not confirmed, each production evidence, each proof (as Review
// evidence), each user guide update, database change and operator action it
// lacks; nothing in it is removed, so a correction made by hand stays. With a
// criterion not confirmed, the block names the issue as `Part of #<n>`, and
// no closing keyword of the block closes it. Everything outside the block is
// kept byte for byte; a description with no block gets one appended, only
// when there is something to put in it. When nothing changes, nothing is
// written, so a resumed step never writes twice.
//
// The description as GitHub then has it is recorded in the run folder
// (fetch.PRBodyFile), where the verifier reads it: after a fix round, whether
// or not anything was written, so a correction made on GitHub reaches it too. A closing keyword for the
// issue outside the block, which ProdCaptain never edits, is refused with
// what the operator has to do; a resume checks it again. Captures: result
// (written or unchanged).
func (d *delivery) description(ctx context.Context) (steps.Result, error) {
	number, err := d.number("pr")
	if err != nil {
		return steps.Result{}, err
	}
	if number == 0 {
		return steps.Result{}, errors.New("deliver.description needs with.pr")
	}
	issue, err := d.number("issue")
	if err != nil {
		return steps.Result{}, err
	}
	round, err := d.number("cycle")
	if err != nil {
		return steps.Result{}, err
	}
	result, err := d.syncDescription(ctx, number, issue, round)
	if err != nil {
		return steps.Result{}, err
	}
	return d.done(map[string]string{"result": result})
}

// syncDescription is deliver.description's work on pull request number, for
// fix round round (0 for the cycle's end) of the run that delivers issue (0:
// the run's issue.json, if any). deliver.commit of a fix round and
// comment.post in a run with a review cycle do it too, so the review cycle
// needs no step of its own. It returns written or unchanged.
func (d *delivery) syncDescription(ctx context.Context, number, issue, round int) (string, error) {
	if issue == 0 {
		if x, err := fetch.ReadIssue(d.in.RunDir); err == nil {
			issue = x.Number
		}
	}
	e, err := d.edits(round, issue)
	// After a fix round, the description is read, and recorded below, even
	// when the rounds give nothing for the block: a correction made on GitHub
	// since, such as one an operator_needed action asked for, reaches the
	// verifier (#326). At the cycle's end, no verifier follows.
	if err != nil || (round == 0 && e.empty()) {
		return "unchanged", err
	}
	current, err := d.prBody(ctx, number)
	if err != nil {
		return "", err
	}
	result := "unchanged"
	next, changed := described(current, e)
	// Why a correction was left alone is kept, for the verifier and the
	// operator (#344).
	skippedPath := filepath.Join(d.in.RunDir, SkippedFile)
	if len(*e.skipped) == 0 {
		// The file reflects only this sync.
		if err := os.Remove(skippedPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	} else {
		note := "ProdCaptain left these corrections of the pull request's description alone:\n- " + strings.Join(*e.skipped, "\n- ") + "\n"
		if err := stateio.WriteFileDurable(skippedPath, []byte(note)); err != nil {
			return "", err
		}
	}
	if !e.empty() && changed {
		if _, err := d.gh.Do(ctx, ghx.Request{
			Args:  []string{"pr", "edit", strconv.Itoa(number), "--repo", d.repo, "--body-file", "-"},
			Stdin: []byte(next), Write: true,
		}); err != nil {
			return "", err
		}
		d.written()
		result = "written"
		// The verifier reads the description as GitHub has it now.
		if current, err = d.prBody(ctx, number); err != nil {
			return "", err
		}
	}
	if err := stateio.WriteFileDurable(filepath.Join(d.in.RunDir, fetch.PRBodyFile), []byte(current)); err != nil {
		return "", err
	}
	if issue != 0 && partOf(current, issue) {
		if kw := closingOutside(current, issue); kw != "" {
			return "", d.refuse(fmt.Sprintf("remove %q from pull request #%d's description, outside ProdCaptain's block, which ProdCaptain never edits", kw, number),
				"pull request #%d names #%d as `Part of`, but %q outside ProdCaptain's block of its description would close the issue at the merge, with criteria not confirmed", number, issue, kw)
		}
	}
	return result, nil
}

// inReview tells whether the run has a review cycle: a comment it posts may
// then follow a fix round, or the cycle's end.
func (d *delivery) inReview() bool {
	_, err := os.Stat(filepath.Join(d.in.RunDir, ReviewCycleFile))
	return err == nil
}

// prBody is pull request number's description as GitHub has it.
func (d *delivery) prBody(ctx context.Context, number int) (string, error) {
	out, err := d.gh.Read(ctx, "pr", "view", strconv.Itoa(number), "--repo", d.repo, "--json", "body,state")
	if err != nil {
		return "", err
	}
	var got struct {
		Body  *string `json:"body"`
		State string  `json:"state"`
	}
	if json.Unmarshal(out, &got) != nil || got.Body == nil {
		return "", d.refuse("check `gh pr view "+strconv.Itoa(number)+" --repo "+d.repo+"`", "gh printed no description of pull request #%d, so none is written", number)
	}
	if !strings.EqualFold(got.State, "open") {
		return "", d.refuse("reopen it", "pull request #%d is %s, not open", number, strings.ToLower(got.State))
	}
	return *got.Body, nil
}

// blockEdit is what the fix rounds put in ProdCaptain's block of the
// description. Each list holds whole list items, one line each.
type blockEdit struct {
	issue     int
	summary   *string // the round's description, nil to leave the Summary
	criteria  []string
	guide     []string
	evidence  []string
	proof     []string
	dbChanges []string
	actions   []string
	// corrections are the fix rounds' edits of one exact line, each for an
	// accepted finding (#344); skipped collects why one was left alone.
	corrections []handoff.Correction
	skipped     *[]string
}

func (e blockEdit) empty() bool {
	return e.summary == nil && len(e.corrections)+len(e.criteria)+len(e.guide)+len(e.evidence)+len(e.proof)+len(e.dbChanges)+len(e.actions) == 0
}

// readAccepted is the IDs of the findings the review cycle accepted, from its
// state in the run folder; none when it has no state.
func readAccepted(runDir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(runDir, ReviewCycleFile)) // #nosec G304 -- the run's own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c struct {
		Accepted []string `json:"accepted"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(runDir, ReviewCycleFile), err)
	}
	return c.Accepted, nil
}

// SkippedFile is where deliver.description records why it left a correction
// alone (#344), in the run folder.
const SkippedFile = "description-skipped.txt"

// edits gathers the block's edits from the fix rounds' handoffs up to round
// (every one recorded when round is 0) and the findings left as criteria not
// confirmed.
func (d *delivery) edits(round, issue int) (blockEdit, error) {
	e := blockEdit{issue: issue, skipped: new([]string)}
	// A criterion the run recorded before the implementation is listed once,
	// by the implementation's line the description already has: a fix round
	// or a moved finding that names it again adds no line (#68).
	found, _, err := criteria.ReadCommands(d.in.RunDir)
	if err != nil {
		return e, err
	}
	last := round
	if last == 0 {
		last = schema.Budgets["remediation"].Ceiling
	}
	for n := 1; n <= last; n++ {
		h, ok, err := handoff.ReadRound(d.in.RunDir, n)
		if err != nil {
			return e, err
		}
		if !ok {
			continue
		}
		if n == round && h.Review != nil && h.Review.Description != nil {
			e.summary = h.Review.Description
		}
		// The spaces of a command a criterion names are kept (#68).
		for _, c := range h.CriteriaNotConfirmed {
			if !found.Holds(c) {
				e.criteria = append(e.criteria, criteria.JoinLines(c))
			}
		}
		if h.GuideDisposition != nil && h.GuideDisposition.Status == handoff.GuideUpdated {
			e.guide = append(e.guide, fmt.Sprintf("fix round %d: %s", n, h.GuideDisposition.Line()))
		}
		for _, x := range h.ProductionEvidence {
			e.evidence = append(e.evidence, x.Line())
		}
		if h.Review != nil {
			e.corrections = append(e.corrections, h.Review.Corrections...)
			for _, p := range h.Review.Proof {
				e.proof = append(e.proof, fmt.Sprintf("%s (fix round %d): %s", oneLine(p.FindingID), n, oneLine(p.Evidence)))
			}
		}
		for _, x := range h.DBChanges {
			e.dbChanges = append(e.dbChanges, oneLine(x))
		}
		for _, x := range h.OperatorActions {
			e.actions = append(e.actions, oneLine(x))
		}
	}
	if len(e.corrections) > 0 {
		accepted, err := readAccepted(d.in.RunDir)
		if err != nil {
			return e, err
		}
		var kept []handoff.Correction
		for _, c := range e.corrections {
			if slices.Contains(accepted, c.FindingID) {
				kept = append(kept, c)
			} else {
				*e.skipped = append(*e.skipped, fmt.Sprintf("%q: finding %s is not an accepted finding of the review cycle", oneLine(c.Line), oneLine(c.FindingID)))
			}
		}
		e.corrections = kept
	}
	moved, err := ReadUnconfirmed(d.in.RunDir)
	if err != nil {
		return e, err
	}
	for _, u := range moved {
		if !found.Holds(u.Criterion) {
			e.criteria = append(e.criteria, u.Line())
		}
	}
	return e, nil
}

// mdSection is one `## ` section of the block: its title and the lines under
// it.
type mdSection struct {
	title string
	body  []string
}

// mdBlock is the text of the block between its markers: the lines before its
// first section, such as `Closes #<n>`, and its sections.
type mdBlock struct {
	lead     []string
	sections []mdSection
	// superseded holds the lines a correction replaces or removes: add never
	// writes one again from an earlier round's handoff (#344).
	superseded map[string]bool
}

func parseBlock(text string) mdBlock {
	var b mdBlock
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "## "):
			b.sections = append(b.sections, mdSection{title: strings.TrimSpace(line[3:])})
		case len(b.sections) == 0:
			b.lead = append(b.lead, line)
		default:
			s := &b.sections[len(b.sections)-1]
			s.body = append(s.body, line)
		}
	}
	return b
}

// render is the block's text, as body writes it.
func (b mdBlock) render() string {
	var s strings.Builder
	if lead := strings.Trim(strings.Join(b.lead, "\n"), "\n"); lead != "" {
		s.WriteString(lead + "\n\n")
	}
	for i, x := range b.sections {
		if i > 0 {
			s.WriteString("\n")
		}
		s.WriteString("## " + x.title + "\n" + strings.Trim(strings.Join(x.body, "\n"), "\n") + "\n")
	}
	return s.String()
}

func (b *mdBlock) find(title string) int {
	for i, x := range b.sections {
		if strings.EqualFold(x.title, title) {
			return i
		}
	}
	return -1
}

// section is the index of the section title, added after the section after
// (or at the end) when the block has none.
func (b *mdBlock) section(title, after string) int {
	if i := b.find(title); i >= 0 {
		return i
	}
	at := len(b.sections)
	if j := b.find(after); j >= 0 {
		at = j + 1
	}
	b.sections = append(b.sections[:at], append([]mdSection{{title: title}}, b.sections[at:]...)...)
	return at
}

// add adds each item the section title lacks as a list item, the section
// first when there is none; a section that said None. no longer does. It
// reports whether the block changed.
func (b *mdBlock) add(title, after string, items []string) bool {
	if len(items) == 0 {
		return false
	}
	i := b.section(title, after)
	s := &b.sections[i]
	have := map[string]bool{}
	var kept []string
	for _, line := range s.body {
		if strings.TrimSpace(line) == "None." {
			continue
		}
		kept = append(kept, line)
		have[strings.TrimSpace(line)] = true
	}
	changed := len(kept) != len(s.body)
	for _, item := range items {
		line := "- " + quoteMarkers.Replace(item)
		if b.superseded[line] {
			continue
		}
		if have[line] {
			continue
		}
		have[line] = true
		for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
			kept = kept[:len(kept)-1]
		}
		kept = append(kept, line)
		changed = true
	}
	if strings.TrimSpace(strings.Join(kept, "")) == "" && strings.TrimSpace(strings.Join(s.body, "")) == "None." {
		// Every item was superseded: the section still says None.
		return false
	}
	s.body = kept
	return changed
}

// correctable tells whether a correction may name the section: the criteria
// not confirmed are protected, and the Summary changes only through the
// round's description (#344).
func correctable(title string) bool {
	return !strings.EqualFold(title, "Criteria not confirmed") && !strings.EqualFold(title, "Summary")
}

// correct applies each correction of e: the exact line of its section, found
// once, is replaced or removed. A line that has changed by hand, is missing
// or matches more than once is left alone, with the reason in e.skipped. A
// correction already applied (its replacement is there) is no change, so a
// resume never applies one twice.
func (b *mdBlock) correct(e blockEdit) {
	skip := func(c handoff.Correction, why string) {
		if e.skipped != nil {
			*e.skipped = append(*e.skipped, fmt.Sprintf("%q in %s (finding %s): %s", oneLine(c.Line), oneLine(c.Section), oneLine(c.FindingID), why))
		}
	}
	for _, c := range e.corrections {
		old := strings.TrimSpace(c.Line)
		switch {
		case old == "" || strings.ContainsAny(c.Line, "\r\n") || (c.Replacement != nil && (strings.TrimSpace(*c.Replacement) == "" || strings.ContainsAny(*c.Replacement, "\r\n"))):
			skip(c, "the line and its replacement must each be one non-blank line")
			continue
		case !correctable(c.Section):
			skip(c, "that section is protected from corrections")
			continue
		}
		i := b.find(c.Section)
		if i < 0 {
			skip(c, "the block has no such section")
			continue
		}
		body := b.sections[i].body
		var at []int
		replaced := 0
		for j, line := range body {
			if strings.TrimSpace(line) == old {
				at = append(at, j)
			}
			if c.Replacement != nil && strings.TrimSpace(line) == strings.TrimSpace(quoteMarkers.Replace(*c.Replacement)) {
				replaced++
			}
		}
		switch {
		case len(at) > 1:
			skip(c, fmt.Sprintf("the line matches %d times in the section", len(at)))
		case len(at) == 0 && replaced > 0:
			// Already applied.
		case len(at) == 0 && c.Replacement == nil:
			// A removal already applied: the line is gone.
		case len(at) == 0:
			skip(c, "the line is missing from the section: it was changed or removed")
		case c.Replacement == nil:
			b.sections[i].body = slices.Delete(slices.Clone(body), at[0], at[0]+1)
			if strings.TrimSpace(strings.Join(b.sections[i].body, "")) == "" {
				b.sections[i].body = []string{"None."}
			}
		default:
			next := slices.Clone(body)
			next[at[0]] = quoteMarkers.Replace(*c.Replacement)
			b.sections[i].body = next
		}
	}
}

// edit applies e to the block, and reports whether it changed.
func (b *mdBlock) edit(e blockEdit) bool {
	before := b.render()
	b.superseded = map[string]bool{}
	for _, c := range e.corrections {
		if correctable(c.Section) {
			b.superseded[strings.TrimSpace(c.Line)] = true
		}
	}
	if e.summary != nil {
		i := b.find("Summary")
		if i < 0 {
			// A new Summary goes first, as body writes it.
			b.sections = append([]mdSection{{title: "Summary"}}, b.sections...)
			i = 0
		}
		b.sections[i].body = strings.Split(quoteMarkers.Replace(strings.Trim(*e.summary, "\n")), "\n")
	}
	b.add("Criteria not confirmed", "Summary", e.criteria)
	b.add("User guide", "Criteria not confirmed", e.guide)
	b.add("Production evidence", "User guide", e.evidence)
	b.add("Review evidence", "Production evidence", e.proof)
	b.add("DB changes", "", e.dbChanges)
	b.add("Operator actions", "", e.actions)
	b.correct(e)
	if i := b.find("Criteria not confirmed"); e.issue != 0 && i >= 0 && hasItem(b.sections[i].body) {
		b.partOf(e.issue)
	}
	return b.render() != before
}

func hasItem(lines []string) bool {
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "- ") {
			return true
		}
	}
	return false
}

// partOf names the issue as `Part of #<n>` at the block's head, in place of a
// closing keyword there, and writes every other closing keyword for it in the
// block as `issue <n>`: GitHub would close the issue on any (J3.7).
func (b *mdBlock) partOf(issue int) {
	want := fmt.Sprintf("Part of #%d", issue)
	found := false
	for i, line := range b.lead {
		trimmed := strings.TrimSpace(line)
		if m := closingRef.FindStringSubmatch(trimmed); m != nil && m[3] == strconv.Itoa(issue) && strings.TrimSpace(closingRef.ReplaceAllString(trimmed, "")) == "" {
			b.lead[i] = want
		}
		found = found || strings.TrimSpace(b.lead[i]) == want
	}
	for i, line := range b.lead {
		if strings.TrimSpace(line) != want {
			b.lead[i] = unclosing(line, issue)
		}
	}
	for i := range b.sections {
		for j, line := range b.sections[i].body {
			b.sections[i].body[j] = unclosing(line, issue)
		}
	}
	if !found {
		b.lead = append([]string{want, ""}, b.lead...)
	}
}

// described is the description current with e applied to ProdCaptain's block,
// and whether that changes it. A description with no block gets a new one
// appended, holding only what e puts in it.
func described(current string, e blockEdit) (string, bool) {
	i, end, ok := HandoffBlock(current)
	if !ok {
		var b mdBlock
		if !b.edit(e) {
			return current, false
		}
		return reconciled(current, bodyStart+"\n"+b.render()+bodyEnd+"\n")
	}
	b := parseBlock(strings.TrimPrefix(current[i+len(bodyStart):end-len(bodyEnd)], "\n"))
	if !b.edit(e) {
		return current, false
	}
	return current[:i] + bodyStart + "\n" + b.render() + bodyEnd + current[end:], true
}

// partOf tells whether ProdCaptain's block of the description names issue as
// `Part of #<n>`.
func partOf(text string, issue int) bool {
	i, end, ok := HandoffBlock(text)
	if !ok {
		return false
	}
	return regexp.MustCompile(`(?m)^\s*Part of #` + strconv.Itoa(issue) + `\s*$`).MatchString(text[i:end])
}

// closingOutside is a closing keyword for issue in the description outside
// ProdCaptain's block, or "".
func closingOutside(text string, issue int) string {
	if i, end, ok := HandoffBlock(text); ok {
		text = text[:i] + "\n" + text[end:]
	}
	for _, m := range closingRef.FindAllStringSubmatch(text, -1) {
		if m[3] == strconv.Itoa(issue) {
			return m[0]
		}
	}
	return ""
}
