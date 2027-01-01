package deliver

import (
	"strings"
	"testing"

	"prodcaptain/internal/factory/handoff"
)

// J3.7 (#289): when the handoff lists criteria not confirmed, the pull
// request names the issue as `Part of #<n>`, and no line of its body holds a
// closing keyword before #<n>, so the merge doesn't close the issue. Without
// one, it closes the issue.
func TestBodyNamesTheIssueByWhatItConfirmed(t *testing.T) {
	t.Parallel()
	h := handoff.Handoff{Summary: "Done; it Closes #7 once merged, and fixes #8.", GuideDisposition: &handoff.GuideDisposition{Status: "not_needed", Detail: "none"},
		OperatorActions: []string{"Before merging, change Closes #7 to Part of #7"}}
	if got := body(7, h); !strings.Contains(got, "\nCloses #7\n") || strings.Contains(got, "\nPart of #7\n") {
		t.Errorf("with every criterion confirmed, the body = %q; want it to close #7", got)
	}

	h.CriteriaNotConfirmed = []string{"The app launches on a real Mac"}
	got := body(7, h)
	if !strings.Contains(got, "\nPart of #7\n") {
		t.Errorf("the body = %q; want it to name #7 as Part of", got)
	}
	if m := closingRef.FindAllStringSubmatch(got, -1); len(m) != 0 {
		for _, x := range m {
			if x[3] == "7" {
				t.Errorf("the body holds %q, a closing keyword before #7:\n%s", x[0], got)
			}
		}
	}
	for _, want := range []string{"## Criteria not confirmed\n- The app launches on a real Mac\n", "it Closes issue 7 once merged, and fixes #8.", "change Closes issue 7 to Part of #7"} {
		if !strings.Contains(got, want) {
			t.Errorf("the body lacks %q:\n%s", want, got)
		}
	}

	// R1-6 (#68): a criterion's command keeps its spaces; a line break
	// joins onto one line.
	h.CriteriaNotConfirmed = []string{"The DB test passes.: needs `grep -q \"a  b\" out.txt`, which the implementer\n  can't execute: no runtime."}
	if got := body(7, h); !strings.Contains(got, "\n- The DB test passes.: needs `grep -q \"a  b\" out.txt`, which the implementer can't execute: no runtime.\n") {
		t.Errorf("the body doesn't keep the command's spaces on one line:\n%s", got)
	}
}
