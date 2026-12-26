// Package doctor checks the setup: one registry of checks, which doctor and
// the preflight.run built-in share, and the leak check.
package doctor

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The statuses of a leak check. Only PASS is a pass: a check that found no
// terms, or could not scan, never passes.
const (
	LeakPass   = "PASS"
	LeakFail   = "FAIL"
	LeakNotRun = "NOT RUN"
	LeakError  = "ERROR"
)

// ProductName is ProdCaptain's own vocabulary. It is left out of the terms,
// because every import path holds it (ADR-012).
const ProductName = "prodcaptain"

// LeakDirs are the folders the leak check scans, relative to the repository
// root: the content ProdCaptain ships or tests with.
var LeakDirs = []string{"skills", "workflows", "schemas", "cmd", "internal", "tools", "vscode", "testdata"}

// leakSkipped is the one file the leak check never reads: the absorbed
// engine's licence notice keeps its authors' names (ADR-012).
const leakSkipped = "internal/engine/NOTICE"

// AcceptanceSpecName is the name of the acceptance spec, which names the
// operator's private repositories and stays outside every repository: a file
// of that name under a scanned folder fails the leak check, whatever its
// content, as a match on its line 0 (D14).
const AcceptanceSpecName = "acceptance.json"

// binarySniff is how much of a file decides whether it is binary, as git does.
const binarySniff = 8000

// The fix for a check that could not scan, by the cause.
const (
	fixTerms    = "make the terms source it names (a projects folder, profile or leak-terms.txt) readable and valid, or remove it"
	fixCheckout = "run it inside a git checkout"
	fixIndex    = "move the damaged git index aside (git rev-parse --git-path index gives its path), rebuild it with git reset, then stage your changes again with git add"
	fixAccess   = "give the user running the check read access to the git file it names: the index, or the object's file under the folder git rev-parse --git-path objects gives"
	fixFile     = "make the file it names readable"
)

// Where a match was found: the content a commit takes, or the file on disk.
const (
	SourceStaged  = "staged"
	SourceWorking = "working copy"
)

// LeakSources says where the leak check looks.
type LeakSources struct {
	// Dir is a folder inside the repository to scan; empty means the working
	// directory.
	Dir string
	// Homes hold the term sources, projects/*.json and leak-terms.txt:
	// $PRODCAPTAIN_HOME, then the earlier factory's ~/.factory.
	Homes []string
}

// LeakMatch is one term found on one line of one source. Line counts in
// that source: the staged content's lines can differ from the working copy's.
type LeakMatch struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Term   string `json:"term"`
	Source string `json:"source"` // SourceStaged or SourceWorking
}

// LeakReport is the leak check's result. Terms is a count, so the report
// names a term only where it was found.
type LeakReport struct {
	Status  string      `json:"status"`
	Terms   int         `json:"terms"`
	Dropped []string    `json:"dropped"` // the product's own vocabulary, left out of the terms
	Matches []LeakMatch `json:"matches"`
	Error   string      `json:"error,omitempty"`
	Fix     string      `json:"fix,omitempty"` // the action that resolves the error
}

// LeakCheck searches the repository's shipped folders, ignoring case, for the
// terms that name the operator's projects (ADR-012, P12).
func LeakCheck(src LeakSources) LeakReport {
	r := LeakReport{Dropped: []string{}, Matches: []LeakMatch{}}
	terms, err := leakTerms(src.Homes)
	if err != nil {
		r.Status, r.Error, r.Fix = LeakError, err.Error(), fixTerms
		return r
	}
	kept := terms[:0]
	for _, t := range terms {
		if strings.EqualFold(t, ProductName) {
			r.Dropped = append(r.Dropped, ProductName)
			continue
		}
		kept = append(kept, t)
	}
	r.Terms = len(kept)
	matches, fix, err := leakScan(src.Dir, kept)
	if err != nil {
		r.Status, r.Error, r.Fix = LeakError, err.Error(), fix
		return r
	}
	r.Matches = matches
	switch {
	case len(matches) > 0:
		r.Status = LeakFail
	case len(kept) == 0:
		r.Status = LeakNotRun
	default:
		r.Status = LeakPass
	}
	return r
}

// leakTerms reads every home's profiles and terms file, and returns the
// terms with duplicates removed, ignoring case.
func leakTerms(homes []string) ([]string, error) {
	var terms []string
	seen := map[string]bool{}
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || seen[strings.ToLower(t)] {
			return
		}
		seen[strings.ToLower(t)] = true
		terms = append(terms, t)
	}
	for _, home := range homes {
		dir := filepath.Join(home, "projects")
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
				if err := profileTerms(filepath.Join(dir, e.Name()), add); err != nil {
					return nil, err
				}
			}
		}
		data, err := os.ReadFile(filepath.Join(home, "leak-terms.txt"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "#") {
				add(line)
			}
		}
	}
	return terms, nil
}

// profileTerms adds a profile's terms: its id; github.repo and each
// github.repos[].repo, with their owner and name; and identity_terms[]. A
// field of another type is skipped. A file that is not a JSON object fails
// the check, because its terms would go unsearched.
func profileTerms(path string, add func(string)) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var p map[string]any
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("profile %s: %w", path, err)
	}
	if p == nil {
		return fmt.Errorf("profile %s: not a JSON object", path)
	}
	str := func(v any) {
		if s, ok := v.(string); ok {
			add(s)
		}
	}
	repo := func(v any) {
		if s, ok := v.(string); ok {
			add(s)
			for _, part := range strings.Split(s, "/") {
				add(part)
			}
		}
	}
	str(p["id"])
	if gh, ok := p["github"].(map[string]any); ok {
		repo(gh["repo"])
		repos, _ := gh["repos"].([]any)
		for _, r := range repos {
			if m, ok := r.(map[string]any); ok {
				repo(m["repo"])
			}
		}
	}
	ids, _ := p["identity_terms"].([]any)
	for _, t := range ids {
		str(t)
	}
	return nil
}

// leakScan searches every file under LeakDirs that git tracks, or would
// track (untracked and not ignored), so a change is scanned before it is
// committed: the staged content of a tracked file, because a commit takes
// it, and the working copy of every file. An error comes with its fix.
func leakScan(dir string, terms []string) ([]LeakMatch, string, error) {
	top, err := gitOutput(dir, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fixFor(err, fixCheckout), err
	}
	// Only git's newline ends the path: a folder's name can end in a space.
	root := strings.TrimSuffix(top, "\n")
	index, err := gitOutput(root, "", append([]string{"ls-files", "-z", "--stage", "--"}, LeakDirs...)...)
	if err != nil {
		return nil, fixFor(err, fixIndex), err
	}
	untracked, err := gitOutput(root, "", append([]string{"ls-files", "-z", "--others", "--exclude-standard", "--"}, LeakDirs...)...)
	if err != nil {
		return nil, fixFor(err, fixIndex), err
	}
	// Each index entry is "<mode> <object> <stage>\t<path>".
	var paths, staged, objects []string
	for _, entry := range strings.Split(index, "\x00") {
		info, path, ok := strings.Cut(entry, "\t")
		f := strings.Fields(info)
		if !ok || len(f) != 3 || path == leakSkipped {
			continue
		}
		paths = append(paths, path)
		if f[0] != "160000" { // a submodule's content is not in this repository
			staged, objects = append(staged, path), append(objects, f[1])
		}
	}

	lower := make([]string, len(terms))
	for i, t := range terms {
		lower[i] = strings.ToLower(t)
	}
	found := map[LeakMatch]bool{}
	matches := []LeakMatch{}
	search := func(path, source, text string) {
		for n, line := range strings.Split(text, "\n") {
			line = strings.ToLower(line)
			for i, t := range lower {
				m := LeakMatch{Path: path, Line: n + 1, Term: terms[i], Source: source}
				if strings.Contains(line, t) && !found[m] {
					found[m] = true
					matches = append(matches, m)
				}
			}
		}
	}
	err = catBlobs(root, objects, func(i int, blob []byte) {
		if !binary(blob) {
			search(staged[i], SourceStaged, string(blob))
		}
	})
	if err != nil {
		return nil, fixFor(err, fixIndex), err
	}
	read := map[string]bool{}
	for i, path := range append(paths, strings.Split(untracked, "\x00")...) {
		if path == "" || path == leakSkipped || read[path] {
			continue
		}
		read[path] = true
		if filepath.Base(filepath.FromSlash(path)) == AcceptanceSpecName {
			source := SourceWorking
			if i < len(paths) {
				source = SourceStaged
			}
			matches = append(matches, LeakMatch{Path: path, Line: 0, Term: AcceptanceSpecName, Source: source})
		}
		text, err := readText(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return nil, fixFile, err
		}
		search(path, SourceWorking, text)
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Path != matches[j].Path {
			return matches[i].Path < matches[j].Path
		}
		return matches[i].Line < matches[j].Line
	})
	return matches, "", nil
}

// catBlobs reads each object with one git cat-file, one at a time, and
// passes its content to each, in order. Only one object is in memory at once.
func catBlobs(root string, objects []string, each func(i int, blob []byte)) error {
	if len(objects) == 0 {
		return nil
	}
	cmd := gitCommand(root, strings.Join(objects, "\n")+"\n", "cat-file", "--batch")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	out := bufio.NewReader(stdout)
	for i, object := range objects {
		// Each object is "<object> blob <size>\n<content>\n", or "<object> missing\n".
		header, _ := out.ReadString('\n')
		f := strings.Fields(header)
		size := -1
		if len(f) == 3 && f[1] == "blob" {
			size, _ = strconv.Atoi(f[2])
		}
		var blob []byte
		if size >= 0 {
			blob = make([]byte, size+1)
			if _, err := io.ReadFull(out, blob); err != nil {
				size = -1
			}
		}
		if size < 0 {
			// git writes why to stderr, which Wait collects once git has stopped.
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return gitError("cat-file", stderr.String(), fmt.Errorf("staged object %s cannot be read: %s", object, strings.TrimSpace(header)))
		}
		each(i, blob[:size])
	}
	if err := cmd.Wait(); err != nil {
		return gitError("cat-file", stderr.String(), err)
	}
	return nil
}

// readText returns a file's text. A binary file, and a file deleted from the
// worktree, have none. A symbolic link's text is its target.
func readText(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return os.Readlink(path)
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if binary(data) {
		return "", nil
	}
	return string(data), nil
}

// binary reports whether content is binary: a NUL byte near its start.
func binary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), binarySniff)], 0) >= 0
}

// gitOutput runs git in dir, with stdin as its input, and returns its
// standard output. A failure carries git's error output (gitError).
func gitOutput(dir, stdin string, args ...string) (string, error) {
	cmd := gitCommand(dir, stdin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", gitError(args[0], stderr.String(), err)
	}
	return string(out), nil
}

// gitCommand is git in dir, with stdin as its input. Its messages are in
// English, so that gitError recognises a file git may not read.
func gitCommand(dir, stdin string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd
}

// gitError is git's failure. When git was refused a file, it is the line that
// says so, and it matches fs.ErrPermission. Otherwise it is git's first line
// of error output, else cause.
func gitError(command, stderr string, cause error) error {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, "Permission denied") {
			return deniedError(fmt.Sprintf("git %s: %s", command, strings.TrimSpace(line)))
		}
	}
	msg, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	if msg == "" {
		msg = cause.Error()
	}
	return fmt.Errorf("git %s: %s", command, msg)
}

// deniedError is a git failure on a file git may not read.
type deniedError string

func (e deniedError) Error() string { return string(e) }

func (deniedError) Is(target error) bool { return target == fs.ErrPermission }

// fixFor is the fix for a git failure: read access when git was refused a
// file, else fix.
func fixFor(err error, fix string) string {
	if errors.Is(err, fs.ErrPermission) {
		return fixAccess
	}
	return fix
}
