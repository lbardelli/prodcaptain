package onboarding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"prodcaptain/internal/schema"
)

// Failure is one way an approval does not hold. Kind is "approval" when the
// evidence doesn't hold, and "checkout" when the local checkout must be fixed.
type Failure struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func (f Failure) String() string { return f.Kind + ": " + f.Message }

// Verification is the result of VerifyApproval.
type Verification struct {
	Verified bool      `json:"verified"`
	Docs     int       `json:"docs"`
	Base     string    `json:"base"`
	Failures []Failure `json:"failures,omitempty"`
	// Drift are the commits from the assessed base to base, one line each,
	// when the base moved since the assessment.
	Drift []string `json:"drift,omitempty"`
}

// Lines are the verification as verify-approval.sh printed it on stdout.
func (v *Verification) Lines() []string {
	var out []string
	if len(v.Drift) > 0 {
		out = append(out, "base moved since the assessment; re-run it or record accepted drift:")
		out = append(out, v.Drift...)
	}
	return append(out, fmt.Sprintf("verified: %d documents at base %s", v.Docs, v.Base))
}

type approvalDoc struct {
	Role    string  `json:"role"`
	Path    string  `json:"path"`
	Section *string `json:"section"`
	SHA256  *string `json:"sha256"`
}

type approval struct {
	Repo       string        `json:"repo"`
	BaseBranch string        `json:"base_branch"`
	Assessed   string        `json:"assessed_base_sha"`
	Reviewed   string        `json:"reviewed_sha"`
	PRURL      *string       `json:"pr_url"`
	MergeSHA   *string       `json:"merge_sha"`
	Docs       []approvalDoc `json:"docs"`
}

type bfProfile struct {
	Worktree string `json:"worktree"`
	GitHub   struct {
		Repo       string `json:"repo"`
		BaseBranch string `json:"base_branch"`
	} `json:"github"`
	Context struct {
		Docs []approvalDoc `json:"docs"`
	} `json:"context"`
}

var fullSHA = regexp.MustCompile(`\A([0-9a-f]{40}|[0-9a-f]{64})\z`)

// VerifyApproval verifies a native onboarding approval, from the consumer
// repository that holds dir, after the base (and the PR head) were fetched
// and the PR metadata checked. It checks the record against the profile in
// the earlier format, the approved documents at the reviewed, merge and base commits,
// each mapped section, and the profile's local checkout. content holds the
// schemas.
//
// Each problem is a Failure. A problem with the record, the profile or the
// revisions ends the verification at once; the documents and the checkout
// are all checked, each failure reported.
func VerifyApproval(ctx context.Context, content fs.FS, dir, recordPath, profilePath, base string) *Verification {
	v := &Verification{Base: base}
	data, err := os.ReadFile(recordPath)
	if err == nil {
		err = schema.Validate(content, "onboarding-approval", data)
	}
	var rec approval
	if err == nil {
		err = json.Unmarshal(data, &rec)
	}
	if err != nil {
		return v.stop("invalid approval record %s (schemas/onboarding-approval.json): %v", recordPath, err)
	}
	data, err = os.ReadFile(profilePath)
	if err == nil {
		err = schema.Validate(content, "profile", data)
	}
	var prof bfProfile
	if err == nil {
		err = json.Unmarshal(data, &prof)
	}
	if err != nil {
		return v.stop("invalid profile %s: %v", profilePath, err)
	}
	v.Docs = len(rec.Docs)

	switch {
	case rec.Repo != prof.GitHub.Repo:
		return v.stop("the record's repo differs from the profile's github.repo")
	case rec.BaseBranch != prof.GitHub.BaseBranch:
		return v.stop("the record's base_branch differs from the profile's github.base_branch")
	case !sameMapping(rec.Docs, prof.Context.Docs):
		return v.stop("docs[] does not cover exactly the profile's mapped roles, paths and sections")
	}
	merge := ""
	if rec.MergeSHA != nil {
		merge = *rec.MergeSHA
	}
	if rec.PRURL != nil && *rec.PRURL != "" && merge == "" {
		return v.stop("a PR-backed record has no merge_sha: add it after the merge")
	}
	if !fullSHA.MatchString(base) {
		return v.stop("base must be a full commit ID, got %s", base)
	}
	// Only the merge may be blank. The record's rules already refuse another
	// blank revision; one would be a missing commit here, as in the script.
	for i, c := range []string{rec.Assessed, rec.Reviewed, merge, base} {
		if c == "" && i == 2 {
			continue
		}
		if !isCommit(ctx, dir, c) {
			return v.stop("missing commit %s: fetch it", c)
		}
	}
	if !isAncestor(ctx, dir, rec.Assessed, base) {
		return v.stop("assessed base %s is not an ancestor of base %s (rolled back or rewritten): re-run the assessment", rec.Assessed, base)
	}
	if merge != "" && !isAncestor(ctx, dir, merge, base) {
		return v.stop("merge %s is not reachable from base %s", merge, base)
	}
	wt := prof.Worktree
	if _, err := git(ctx, wt, "rev-parse", "--git-dir"); err != nil || wt == "" {
		return v.stop("the profile's worktree is not a git checkout: %s", wt)
	}

	// A reused baseline, or a merge that is the base, names one commit twice:
	// each is checked once.
	var revisions []string
	for _, r := range []string{rec.Reviewed, merge, base} {
		if r != "" && !slices.Contains(revisions, r) {
			revisions = append(revisions, r)
		}
	}
	for _, d := range rec.Docs {
		v.checkDoc(ctx, dir, wt, base, revisions, d)
	}
	if len(v.Failures) > 0 {
		return v
	}
	if base != rec.Assessed {
		log, err := git(ctx, dir, "log", "--oneline", rec.Assessed+".."+base)
		if err != nil {
			return v.stop("cannot list the commits from %s to %s", rec.Assessed, base)
		}
		v.Drift = splitLines(log)
	}
	v.Verified = true
	return v
}

// stop records a failure that ends the verification.
func (v *Verification) stop(format string, args ...any) *Verification {
	v.bad("approval", format, args...)
	return v
}

func (v *Verification) bad(kind, format string, args ...any) {
	v.Failures = append(v.Failures, Failure{Kind: kind, Message: fmt.Sprintf(format, args...)})
}

// sameMapping reports whether the record's docs name exactly the profile's
// roles, paths and sections.
func sameMapping(a, b []approvalDoc) bool {
	key := func(docs []approvalDoc) []string {
		out := make([]string, 0, len(docs))
		for _, d := range docs {
			section := "\x00null"
			if d.Section != nil {
				section = *d.Section
			}
			k, _ := json.Marshal([]string{d.Role, d.Path, section})
			out = append(out, string(k))
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(key(a), key(b))
}

func isAncestor(ctx context.Context, dir, a, b string) bool {
	_, err := git(ctx, dir, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// checkDoc checks one approved document at each revision, then in the local
// checkout wt.
func (v *Verification) checkDoc(ctx context.Context, dir, wt, base string, revisions []string, d approvalDoc) {
	object := strings.TrimSuffix(strings.TrimPrefix(d.Path, "./"), "/")
	kind := "blob"
	if d.Role == "adr_dir" {
		kind = "tree"
	}
	want := ""
	if d.SHA256 != nil {
		want = *d.SHA256
	}
	section := ""
	if d.Section != nil {
		section = *d.Section
	}
	if kind == "tree" && len(revisions) > 0 {
		// An ADR folder no revision holds is no ADR yet, as in every other
		// check of the mapped documents (#191): the first ADR creates it.
		// Something else there, or a folder at only some revisions, is
		// still checked below.
		none := true
		for _, rev := range revisions {
			if _, err := git(ctx, dir, "cat-file", "-t", rev+":"+object); err == nil {
				none = false
				break
			}
		}
		if none {
			revisions = nil
		}
	}
	first := ""
	for _, rev := range revisions {
		got, err := git(ctx, dir, "cat-file", "-t", rev+":"+object)
		got = strings.TrimSpace(got)
		if err != nil {
			got = "missing"
		}
		if got != kind {
			v.bad("approval", "%s %s at %s: expected a %s, found %s", d.Role, d.Path, rev, kind, got)
			continue
		}
		if kind == "tree" {
			tree, err := git(ctx, dir, "rev-parse", "--verify", rev+":"+object)
			if err != nil {
				v.bad("approval", "%s %s at %s: cannot read the tree", d.Role, d.Path, rev)
				continue
			}
			if first == "" {
				first = tree
			}
			if tree != first {
				v.bad("approval", "%s %s at %s: the directory differs from the reviewed revision", d.Role, d.Path, rev)
			}
			continue
		}
		blob, err := git(ctx, dir, "cat-file", "blob", rev+":"+object)
		if err != nil {
			v.bad("approval", "%s %s at %s: cannot read the file", d.Role, d.Path, rev)
			continue
		}
		if sha256Hex([]byte(blob)) != want {
			v.bad("approval", "%s %s at %s: hash differs from the approved hash", d.Role, d.Path, rev)
		}
		if section == "" {
			continue
		}
		switch n := AnchorCount(blob, section); n {
		case 1:
		case 0:
			v.bad("approval", "%s %s#%s at %s: no such section, or an unsupported anchor: correct the mapping", d.Role, d.Path, section, rev)
		default:
			v.bad("approval", "%s %s#%s at %s: ambiguous section (%d matches): correct the mapping", d.Role, d.Path, section, rev, n)
		}
	}

	// The profiled local checkout.
	if kind == "tree" {
		verified, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", base+":"+object)
		if err != nil {
			return
		}
		head, _ := git(ctx, wt, "rev-parse", "--verify", "--quiet", "HEAD:"+object)
		if head != verified {
			v.bad("checkout", "%s: HEAD of %s holds a different directory than base %s", d.Path, wt, base)
		}
		// git status hides skip-worktree and assume-unchanged files: check
		// each on disk.
		list, err := git(ctx, dir, "ls-tree", "-r", "-z", "--full-tree", strings.TrimSpace(verified))
		if err != nil {
			v.bad("checkout", "%s: cannot list the directory at base %s", d.Path, base)
			return
		}
		if !v.entriesMatch(ctx, dir, wt, object, list) {
			v.bad("checkout", "%s: the files in %s don't match base %s", d.Path, wt, base)
		}
	} else {
		p := filepath.Join(wt, object)
		if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
			v.bad("checkout", "%s: not a file in %s", d.Path, wt)
		} else if b, err := os.ReadFile(p); err != nil || sha256Hex(b) != want {
			v.bad("checkout", "%s: the bytes in %s differ from the approved hash (local edit, older checkout, EOL conversion or a clean filter): fix the checkout", d.Path, wt)
		}
	}
	if status, err := git(ctx, wt, "status", "--porcelain", "--untracked-files=all", "--", object); err != nil {
		v.bad("checkout", "%s: git status failed in %s", d.Path, wt)
	} else if status != "" {
		v.bad("checkout", "%s: uncommitted changes in %s", d.Path, wt)
	}
}

// entriesMatch reports whether each entry of list, the approved directory
// object as git ls-tree -r -z lists it, is on disk in wt with its approved
// type and bytes. A symlink is compared by its stored target, never followed.
// Each entry that differs is a checkout failure of its own.
func (v *Verification) entriesMatch(ctx context.Context, dir, wt, object, list string) bool {
	ok := true
	for _, entry := range splitZ(list) {
		meta, file, found := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !found || len(fields) != 3 {
			v.bad("checkout", "%s: unreadable tree entry", object)
			ok = false
			continue
		}
		mode, oid, rel := fields[0], fields[2], object+"/"+file
		p := filepath.Join(wt, filepath.FromSlash(rel))
		match := false
		switch mode {
		case "100644", "100755":
			if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
				got, err := git(ctx, wt, "hash-object", "--no-filters", "--", rel)
				match = err == nil && strings.TrimSpace(got) == oid
			}
		case "120000":
			if target, err := os.Readlink(p); err == nil {
				stored, err := git(ctx, dir, "cat-file", "blob", oid)
				match = err == nil && target == stored
			}
		}
		if !match {
			v.bad("checkout", "%s: missing from %s, or its type or bytes differ from the approved entry", rel, wt)
			ok = false
		}
	}
	return ok
}

var (
	fenceOpen  = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	fenceClose = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})\\s*$")
	heading    = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*?)[ \t]*$`)
	closingTag = regexp.MustCompile(`(^|[ \t]+)#+$`)
	link       = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
)

// AnchorCount is how many places of a Markdown document the section anchor
// names. Explicit {#anchor} markers win; otherwise the ATX headings outside
// code fences, by their GitHub-style slug.
func AnchorCount(doc, anchor string) int {
	if n := strings.Count(doc, "{#"+anchor+"}"); n > 0 {
		return n
	}
	fence, n := "", 0
	for _, line := range strings.Split(doc, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if fence != "" {
			if m := fenceClose.FindStringSubmatch(line); m != nil && strings.HasPrefix(m[1], fence) {
				fence = ""
			}
			continue
		}
		if m := fenceOpen.FindStringSubmatch(line); m != nil {
			fence = m[1]
			continue
		}
		m := heading.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if slug(m[1]) == anchor {
			n++
		}
	}
	return n
}

// slug is a heading's GitHub-style anchor: links as their text, lower case,
// only letters, marks, numbers, connector punctuation, hyphens and spaces,
// and each space a hyphen.
func slug(text string) string {
	text = closingTag.ReplaceAllString(text, "")
	text = link.ReplaceAllString(text, "$1")
	text = strings.ToLower(text)
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.Pc), r == ' ', r == '-':
			return r
		}
		return -1
	}, text)
	return strings.ReplaceAll(text, " ", "-")
}
