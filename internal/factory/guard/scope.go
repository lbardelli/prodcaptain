package guard

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"prodcaptain/internal/gitx"
	"prodcaptain/internal/profile"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

// ScopeName is the built-in that checks a step changed only paths in the
// profile's scope.
const ScopeName = "guard.scope"

// DefaultDeny are the globs no step may change, whatever deny_paths says:
// the agents' run folders, and files that commonly hold secrets.
var DefaultDeny = []string{".prodcaptain/", ".factory/", ".env*", "*.pem", "*.key"}

// globRe is a path glob as a regular expression, as profiles have always meant it: `**`
// matches across folders, `*` and `?` within one; a glob without a slash
// matches a file name at any depth; and a trailing slash matches everything
// under that folder.
func globRe(glob string) *regexp.Regexp {
	dir := strings.HasSuffix(glob, "/")
	g := strings.TrimSuffix(glob, "/")
	var b strings.Builder
	if strings.Contains(g, "/") {
		b.WriteString("^")
	} else {
		b.WriteString("(^|.*/)")
	}
	for i := 0; i < len(g); i++ {
		switch {
		case strings.HasPrefix(g[i:], "**/"):
			b.WriteString("(.*/)?")
			i += 2
		case strings.HasPrefix(g[i:], "**"):
			b.WriteString(".*")
			i++
		case g[i] == '*':
			b.WriteString("[^/]*")
		case g[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(g[i : i+1]))
		}
	}
	if dir {
		b.WriteString("/.*$")
	} else {
		b.WriteString("$")
	}
	return regexp.MustCompile(b.String())
}

// Matches reports whether path matches any of globs.
func Matches(path string, globs []string) bool {
	for _, g := range globs {
		if globRe(g).MatchString(path) {
			return true
		}
	}
	return false
}

// InScope reports whether path is inside allowed (every path when nil) and
// outside deny and DefaultDeny.
func InScope(path string, allowed, deny []string) bool {
	if allowed == nil {
		allowed = []string{"**"}
	}
	return Matches(path, allowed) && !Matches(path, append(append([]string{}, deny...), DefaultDeny...))
}

// ChangedPaths are the paths git status reports in the worktree dir, tracked
// and untracked, and both sides of a rename or copy.
func ChangedPaths(ctx context.Context, git gitx.Repo) ([]string, error) {
	out, err := git.Run(ctx, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var paths []string
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		paths = append(paths, e[3:])
		if (e[0] == 'R' || e[0] == 'C') && i+1 < len(entries) {
			i++
			paths = append(paths, entries[i])
		}
	}
	return paths, nil
}

// ScopeOutput is what guard.scope found.
type ScopeOutput struct {
	Changed    []string `json:"changed"`
	OutOfScope []string `json:"out_of_scope"`
}

// scope is guard.scope: every path the worktree changed must be inside the
// profile's allowed_paths and outside its deny_paths and DefaultDeny. A run
// starts in a clean worktree, so these are its own changes. Its input step
// (optional) names the step checked, for the message. A path out of scope
// fails the step, naming each one. Captures: changed and out_of_scope, as
// counts. The profile is read from the ProdCaptain home getenv gives.
func scope(getenv func(string) string) steps.Func {
	return func(ctx context.Context, in steps.Input) (steps.Result, error) {
		return checkScope(ctx, in, getenv)
	}
}

func checkScope(ctx context.Context, in steps.Input, getenv func(string) string) (steps.Result, error) {
	if in.RunDir == "" || in.ProjectRoot == "" {
		return steps.Result{}, errors.New("guard.scope needs a run and its worktree")
	}
	run, err := runs.ReadRun(in.RunDir)
	if err != nil {
		return steps.Result{}, fmt.Errorf("read the run: %w", err)
	}
	home, err := profile.Home(getenv)
	if err != nil {
		return steps.Result{}, err
	}
	p, err := profile.Load(home, run.Project)
	if err != nil {
		return steps.Result{}, err
	}
	pr, err := p.Project()
	if err != nil {
		return steps.Result{}, err
	}
	changed, err := ChangedPaths(ctx, gitx.Repo{Dir: in.ProjectRoot})
	if err != nil {
		return steps.Result{}, err
	}
	out := ScopeOutput{Changed: append([]string{}, changed...), OutOfScope: []string{}}
	for _, path := range changed {
		if !InScope(path, pr.AllowedPaths, pr.DenyPaths) {
			out.OutOfScope = append(out.OutOfScope, path)
		}
	}
	res := steps.Result{Outcome: steps.OK(), Output: out, Captures: map[string]string{
		"changed": strconv.Itoa(len(out.Changed)), "out_of_scope": strconv.Itoa(len(out.OutOfScope)),
	}}
	if len(out.OutOfScope) > 0 {
		step := in.With["step"]
		if step == "" {
			step = "the edit step"
		}
		res.Outcome = steps.Failed(fmt.Sprintf("%s changed paths out of the scope of %s: %s", step, p.Path, strings.Join(out.OutOfScope, ", ")),
			"revert them, then `prodcaptain resume "+in.RunID()+"`")
	}
	return res, nil
}
