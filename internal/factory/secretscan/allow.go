package secretscan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"prodcaptain/internal/gitx"
)

// AllowFile is the allow list, at the top of the repository: the false
// positives the operator accepted (#316). Each line is
// "<sha256> <path>", the SHA-256 of the whole line of the file with its
// newline, so an entry holds only while that line is unchanged. A blank line,
// and one that starts with #, is a comment.
//
// It counts only as committed at a revision: HEAD for the operator's own scan,
// and for a run the base its branch started from, which no agent writes.
const AllowFile = ".secret-scan-allow"

// entry is one accepted line: its hash and its file.
type entry struct{ sum, path string }

var allowLine = regexp.MustCompile(`^([0-9a-f]{64}) (.+)$`)

// lineSum is the SHA-256 of a line, with its newline.
func lineSum(text string) string {
	sum := sha256.Sum256([]byte(text + "\n"))
	return hex.EncodeToString(sum[:])
}

// parseAllow reads the text of an allow list. A line it can't read fails the
// scan, without the line: it could be a value pasted there by mistake.
func parseAllow(text string) (map[entry]bool, error) {
	list := map[entry]bool{}
	for i, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := allowLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("%s line %d is not \"<sha256> <path>\": fix or remove it", AllowFile, i+1)
		}
		list[entry{m[1], m[2]}] = true
	}
	return list, nil
}

// allowText is the allow list at rev, a commit or a tree: "" when rev is
// empty or has none.
func allowText(ctx context.Context, repo gitx.Repo, rev string) (string, error) {
	if rev == "" {
		return "", nil
	}
	out, _, err := git(ctx, repo, "ls-tree", "-z", rev, "--", AllowFile)
	if err != nil || out == "" {
		return "", err
	}
	// "<mode> <type> <oid>\t<path>\0"
	meta, _, _ := strings.Cut(out, "\t")
	f := strings.Fields(meta)
	if len(f) != 3 || f[1] != "blob" || !strings.HasPrefix(f[0], "100") {
		return "", fmt.Errorf("%s is not a regular file at %s", AllowFile, rev)
	}
	text, _, err := git(ctx, repo, "cat-file", "blob", f[2])
	return text, err
}

// readAllowFile is the allow list on disk in top, or "" with none.
func readAllowFile(top string) (string, error) {
	path := filepath.Join(top, AllowFile)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s can't be read", AllowFile)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", AllowFile)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the checkout's own allow list
	if err != nil {
		return "", fmt.Errorf("%s can't be read", AllowFile)
	}
	return string(data), nil
}

// Refusal is a place Allow doesn't accept, with why.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

// Allow adds an entry for place, a hit as the scan prints it (path:line), to
// the allow list on disk in the checkout that holds dir. It changes nothing in
// git: the entry counts once it is committed. It returns the hit, and false
// when the list already had it. A place that is no hit now is a *Refusal.
func Allow(ctx context.Context, dir, place string) (Hit, bool, error) {
	i := strings.LastIndexByte(place, ':')
	line := 0
	if i > 0 {
		line, _ = strconv.Atoi(place[i+1:])
	}
	if line < 1 {
		return Hit{}, false, &Refusal{"name the line to accept as <path>:<line>, as the scan prints it; an env file, which is a hit by its name, can't be accepted"}
	}
	res, err := Worktree(ctx, dir)
	if err != nil {
		return Hit{}, false, err
	}
	for _, h := range res.Accepted {
		if h.Path == place[:i] && h.Line == line {
			return h, false, nil
		}
	}
	for _, h := range res.Hits {
		if h.Path != place[:i] || h.Line != line {
			continue
		}
		if strings.ContainsAny(h.Path, "\n\r") {
			return Hit{}, false, &Refusal{"a path with a line break can't be in " + AllowFile}
		}
		repo, err := root(ctx, dir)
		if err != nil {
			return Hit{}, false, err
		}
		text, err := readAllowFile(repo.Dir)
		if err != nil {
			return Hit{}, false, err
		}
		list, err := parseAllow(text)
		if err != nil {
			return Hit{}, false, err
		}
		if list[entry{h.sum, h.Path}] {
			return h, false, nil
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += h.sum + " " + h.Path + "\n"
		// The list is committed, so it has a source file's mode.
		if err := os.WriteFile(filepath.Join(repo.Dir, AllowFile), []byte(text), 0o644); err != nil { // #nosec G306
			return Hit{}, false, fmt.Errorf("write %s: %w", AllowFile, err)
		}
		return h, true, nil
	}
	return Hit{}, false, &Refusal{"the scan finds nothing at that line now: run `" + Command + "` and name a line it prints"}
}

// Inherited reports whether hits is not empty and each one is also in base:
// the same line, wherever it is in the same file, or the same env file. No
// change made since base put it there.
func Inherited(hits, base []Hit) bool {
	was := map[entry]bool{}
	for _, h := range base {
		was[entry{h.sum, h.Path}] = true
	}
	for _, h := range hits {
		if !was[entry{h.sum, h.Path}] {
			return false
		}
	}
	return len(hits) > 0
}
