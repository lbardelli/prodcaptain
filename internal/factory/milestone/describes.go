package milestone

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// An edit that only describes its issue (ADR-027, #288): with auto-merge on,
// a pull request whose change to the profile's architecture document only
// adds lines, outside the sections that hold the project's decisions,
// security rules, technologies and production requirements, is merged with
// no approval of its own. Go checks the rule, never an agent's word: when it
// can't tell, the pull request waits for Approve and merge (J3b.7).

// protected are the sections of the architecture under which no line is
// added without an approval.
var protected = []string{"Security", "Technology set", "Production requirements"}

var (
	// topHeading is a # or ## ATX heading, with its title.
	topHeading = regexp.MustCompile(`^ {0,3}#{1,2}(?:[ \t]+(.*?))?[ \t#]*$`)
	// anyTopHeading is a line that makes a # or ## heading: an ATX one, or the
	// underline of a setext one, which also takes a thematic break.
	anyTopHeading = regexp.MustCompile(`^ {0,3}(?:#{1,2}(?:[ \t]|$)|=+[ \t]*$|-+[ \t]*$)`)
	fence         = regexp.MustCompile("^ {0,3}(```|~~~)")
	markerLine    = regexp.MustCompile(`<!--[ \t]*prodcaptain:`)
	secRule       = regexp.MustCompile(`(?i)\bSEC-[0-9]+`)
)

// Describes says why text, the architecture document as a merge would leave
// it, is not the approved text base with only lines added that describe an
// issue (ADR-027): nil when it is. Compared line by line with base, no line is
// changed or removed, except inside a part marked to be filled in later,
// whose two markers stay; and no added line is a # or ## heading, a
// prodcaptain: marker line or one that names a SEC-<n>, or falls under the
// Security, Technology set or Production requirements heading.
func Describes(base, text string) error {
	want, err := laterParts(base)
	if err != nil {
		return fmt.Errorf("the approved text's marked parts can't be read: %w", err)
	}
	got, err := laterParts(text)
	if err != nil {
		return fmt.Errorf("its marked parts can't be read: %w", err)
	}
	if len(got) != len(want) {
		return errors.New("it adds or removes a marked part")
	}
	var added []string
	for i := range want {
		if got[i].id != want[i].id {
			return fmt.Errorf("its marked parts are not the approved ones: %q in place of %q", got[i].id, want[i].id)
		}
		old, now := strings.Split(want[i].text, "\n"), strings.Split(got[i].text, "\n")
		if want[i].id != "" {
			// Inside a marked part, any line may change: only the ones it adds
			// are checked.
			added = append(added, missing(old, now)...)
			continue
		}
		more, gone, ok := onlyAdds(old, now)
		if !ok {
			return fmt.Errorf("it changes or removes a line: %q", gone)
		}
		added = append(added, more...)
	}
	for _, line := range added {
		switch {
		case anyTopHeading.MatchString(line):
			return fmt.Errorf("it adds a # or ## heading: %q", line)
		case markerLine.MatchString(line):
			return fmt.Errorf("it adds a prodcaptain: marker: %q", line)
		case secRule.MatchString(line):
			return fmt.Errorf("it adds a line that names a security rule: %q", line)
		}
	}
	for _, title := range protected {
		if section(base, title) != section(text, title) {
			return fmt.Errorf("it adds a line under the ## %s heading", title)
		}
	}
	return nil
}

// onlyAdds tells whether now is old with lines added, and nothing changed or
// removed: old is a subsequence of now. added are the lines it adds, which
// are the same whichever lines of now the lines of old are matched with; gone
// is the first line of old that now lacks, when it isn't.
func onlyAdds(old, now []string) (added []string, gone string, ok bool) {
	j := 0
	for _, line := range old {
		for j < len(now) && now[j] != line {
			added = append(added, now[j])
			j++
		}
		if j == len(now) {
			return nil, line, false
		}
		j++
	}
	return append(added, now[j:]...), "", true
}

// missing are the lines of now that old lacks, each as many times as now
// has it more than old.
func missing(old, now []string) []string {
	count := map[string]int{}
	for _, line := range old {
		count[line]++
	}
	var out []string
	for _, line := range now {
		if count[line] > 0 {
			count[line]--
			continue
		}
		out = append(out, line)
	}
	return out
}

// section is the text under the # or ## heading titled title, up to the next
// # or ## heading outside fenced code, or "" when text has none. A second
// heading of the same title adds its text, so it can't hide one.
func section(text, title string) string {
	var b strings.Builder
	in, fenced := false, false
	for _, line := range strings.Split(text, "\n") {
		if fence.MatchString(line) {
			fenced = !fenced
		}
		if !fenced {
			if m := topHeading.FindStringSubmatch(line); m != nil {
				in = strings.EqualFold(strings.TrimSpace(m[1]), title)
			}
		}
		if in {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
