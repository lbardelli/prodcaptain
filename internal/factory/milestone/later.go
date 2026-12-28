package milestone

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The markers of a part of a contract document that the round approves to be
// filled in later (J3b.8): text that depends on the work, such as the
// results of a proof an ADR records. The round's approval covers everything
// outside these parts; a pull request that changes only what is between
// them, and keeps both markers, needs no other approval.
const (
	LaterOpen = "<!-- prodcaptain:later <id> -->"
	LaterEnd  = "<!-- prodcaptain:end <id> -->"
)

var laterOpen = regexp.MustCompile(`<!--[ \t]*prodcaptain:later[ \t]+([a-z0-9][a-z0-9-]*)[ \t]*-->`)

// laterEnd matches the end marker of the part id.
func laterEnd(id string) *regexp.Regexp {
	return regexp.MustCompile(`<!--[ \t]*prodcaptain:end[ \t]+` + regexp.QuoteMeta(id) + `[ \t]*-->`)
}

// part is one part of a document: text the round approved as it is, or,
// with id, a part to be filled in later.
type part struct {
	id   string
	text string
}

// laterParts splits text into its parts: the text between a part's markers
// is its own part, and each marker stays with the text around it. A part
// with no end marker, one inside another and two of the same ID are errors.
func laterParts(text string) ([]part, error) {
	var parts []part
	var ids []string
	rest := text
	for {
		at := laterOpen.FindStringSubmatchIndex(rest)
		if at == nil {
			return append(parts, part{text: rest}), nil
		}
		id := rest[at[2]:at[3]]
		if slices.Contains(ids, id) {
			return nil, fmt.Errorf("two parts are marked %q", id)
		}
		ids = append(ids, id)
		after := rest[at[1]:]
		end := laterEnd(id).FindStringIndex(after)
		if end == nil {
			return nil, fmt.Errorf("the part marked %q has no end marker %s", id, strings.ReplaceAll(LaterEnd, "<id>", id))
		}
		inside := after[:end[0]]
		if laterOpen.MatchString(inside) {
			return nil, fmt.Errorf("the part marked %q holds another marked part", id)
		}
		parts = append(parts, part{text: rest[:at[1]]}, part{id: id, text: inside})
		rest = after[end[0]:]
	}
}

// LaterIDs are the IDs of the parts of text marked to be filled in later, in
// order.
func LaterIDs(text string) ([]string, error) {
	parts, err := laterParts(text)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, p := range parts {
		if p.id != "" {
			ids = append(ids, p.id)
		}
	}
	return ids, nil
}

// Fills says why text is not the approved text template with only its
// marked parts filled in: nil when it is. Each marker must stay, in the same
// order, and every byte outside the marked parts must be the template's.
func Fills(template, text string) error {
	want, err := laterParts(template)
	if err != nil {
		return fmt.Errorf("the approved text's marked parts can't be read: %w", err)
	}
	if !slices.ContainsFunc(want, func(p part) bool { return p.id != "" }) {
		return errors.New("the round approved no part of it to be filled in later")
	}
	got, err := laterParts(text)
	if err != nil {
		return fmt.Errorf("its marked parts can't be read: %w", err)
	}
	if len(got) != len(want) {
		return errors.New("it adds or removes a marked part")
	}
	// The IDs first: a renamed part also changes the marker, which is text
	// outside the parts, and the rename is the better reason.
	for i := range want {
		if got[i].id != want[i].id {
			return fmt.Errorf("its marked parts are not the approved ones: %q in place of %q", got[i].id, want[i].id)
		}
	}
	for i := range want {
		if want[i].id == "" && got[i].text != want[i].text {
			return errors.New("it changes text outside the parts marked to be filled in later")
		}
	}
	return nil
}
