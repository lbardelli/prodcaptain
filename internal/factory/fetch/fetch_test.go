package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"prodcaptain/internal/ghx/ghtest"
	"prodcaptain/internal/gitx/gittest"
	"prodcaptain/internal/runs"
	"prodcaptain/internal/steps"
)

type fixture struct {
	worktree, remote, runDir string
	gh                       *ghtest.Stub
	f                        Fetcher
}

func setup(t *testing.T) fixture {
	t.Helper()
	worktree, remote := gittest.Clone(t)
	home := filepath.Join(t.TempDir(), ".prodcaptain")
	x := fixture{worktree: worktree, remote: remote, runDir: filepath.Join(home, "runs", "demo", "run-1"), gh: ghtest.New(t)}
	w, _ := json.Marshal(worktree)
	writeFile(t, filepath.Join(home, "projects", "demo.json"), `{"version": 1, "id": "demo", "worktree": `+string(w)+`,
  "context": {"docs": []}, "github": {"repo": "o/r", "base_branch": "main"}}`)
	run, _ := json.Marshal(runs.Run{ID: "run-1", Workflow: "develop-issue", Project: "demo", Worktree: worktree})
	writeFile(t, filepath.Join(x.runDir, runs.RunFile), string(run))
	x.f = Fetcher{Env: append(gittest.Env(os.Environ()), "PRODCAPTAIN_HOME="+home, x.gh.Env())}
	return x
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (x fixture) run(t *testing.T, name string, with ...string) steps.Result {
	t.Helper()
	in := steps.Input{StepID: "fetch", RunDir: x.runDir, ProjectRoot: x.worktree, WorkingDir: x.worktree, With: map[string]string{}}
	for i := 0; i < len(with); i += 2 {
		in.With[with[i]] = with[i+1]
	}
	res, err := x.f.builtins()[name](context.Background(), in)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// fetch.issue keeps the issue as gh gave it, in the run folder and in the
// agents' run folder of the worktree, which git ignores; its meta has the
// sha256, the factory-item marker and the Source: lines.
func TestFetchIssue(t *testing.T) {
	t.Parallel()
	x := setup(t)
	body := "<!-- factory-item: eb2f2e4/stage2 -->\r\nSource: docs/plans/p.md\n\n## Scope\n- Source: docs/plans/q.md"
	issue, _ := json.Marshal(map[string]any{"number": 23, "title": "Port the contract", "body": body, "url": "https://github.com/o/r/issues/23", "labels": []any{}})
	x.gh.On(t, "issue view 23 --repo o/r --json number,title,body,url,labels", ghtest.Reply{Stdout: string(issue)})

	res := x.run(t, IssueName, "issue", "#23")
	if res.Outcome.Status != steps.StatusOK || res.Captures["number"] != "23" || res.Captures["title"] != "Port the contract" {
		t.Fatalf("fetch.issue: %+v; want ok, issue 23", res)
	}
	if got := read(t, filepath.Join(x.runDir, IssueFile)); got != string(issue) {
		t.Errorf("issue.json %q; want gh's answer %q", got, issue)
	}
	if got := read(t, filepath.Join(x.worktree, ".prodcaptain", "runs", "run-1", IssueFile)); got != string(issue) {
		t.Errorf("the worktree copy %q; want gh's answer", got)
	}
	if st := gittest.Git(t, x.worktree, "status", "--porcelain", "--untracked-files=all"); st != "" {
		t.Errorf("git status %q; want the copy ignored", st)
	}
	var meta IssueMeta
	if err := json.Unmarshal([]byte(read(t, filepath.Join(x.runDir, IssueMetaFile))), &meta); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(issue)
	if want := hex.EncodeToString(sum[:]); meta.FactoryItem == nil || *meta.FactoryItem != "eb2f2e4/stage2" ||
		!reflect.DeepEqual(meta.Sources, []string{"docs/plans/p.md", "docs/plans/q.md"}) || meta.SHA256 != want || res.Captures["sha256"] != want {
		t.Errorf("meta %+v, captured sha256 %q; want the marker, both sources and the sha256 %s of gh's answer", meta, res.Captures["sha256"], want)
	}

	// An answer without a body is not an issue: the step fails with a check.
	x.gh.On(t, "issue view 24", ghtest.Reply{Stdout: `{"number": 24}`})
	if res := x.run(t, IssueName, "issue", "24"); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Next, "gh issue view 24 --repo o/r") {
		t.Errorf("no body: %+v; want failed, with the gh command to check", res)
	}
}

// #326: a re-run of a run whose review cycle ended with accepted findings
// unresolved gives its implementer those findings, with the remedy the
// challenge narrowed and the invariant, beside the issue; not the ones the
// last fix round resolved or left as criteria not confirmed. A re-run of that
// re-run, which reached no review, still has them; a run that is no re-run
// has none.
func TestFetchIssueGivesARerunTheUnresolvedFindings(t *testing.T) {
	t.Parallel()
	x := setup(t)
	issue, _ := json.Marshal(map[string]any{"number": 23, "title": "Port the contract", "body": "b", "url": "https://github.com/o/r/issues/23", "labels": []any{}})
	x.gh.On(t, "issue view 23 --repo o/r --json number,title,body,url,labels", ghtest.Reply{Stdout: string(issue)})
	folder := filepath.Dir(x.runDir)

	if res := x.run(t, IssueName, "issue", "23"); res.Captures["file"] != ".prodcaptain/runs/run-1/issue.json" {
		t.Fatalf("a first run's inputs = %q; want the issue alone", res.Captures["file"])
	}

	// run-0 exhausted its budget with F-1, F-3 and F-4 unresolved; F-3 was
	// left as a criterion not confirmed, and F-2 resolved. F-4 is the finding
	// the later review after cycle 2 accepted, with no cycle left (#338).
	parent := filepath.Join(folder, "run-0")
	writeFile(t, filepath.Join(parent, IssueFile), string(issue))
	writeFile(t, filepath.Join(parent, reviewCycleFile), `{"accepted": ["F-1", "F-2", "F-3", "F-4"], "cycles": [{"cycle": 1, "head": "h1", "unresolved_ids": ["F-1", "F-2", "F-3"]},
  {"cycle": 2, "head": "h2", "unresolved_ids": ["F-1", "F-3", "F-4"]}], "outcome": "failed", "unconfirmed": [{"finding_id": "F-3", "criterion": "c", "missing": "m"}],
  "later": [{"cycle": 2, "accepted": ["F-4"]}]}`)
	writeFile(t, filepath.Join(parent, fmt.Sprintf(laterFindingsFile, 2)), `{"findings": [{"id": "F-4", "path": "d.go", "line": 9, "severity": "high", "problem": "criteria can close the issue early", "remedy": "wait for the merge"}]}`)
	writeFile(t, filepath.Join(parent, fmt.Sprintf(laterDecisionsFile, 2)), `{"decisions": [{"finding_id": "F-4", "decision": "accepted", "invariant": "an issue closes only once its change is on the base branch", "narrowed_remedy": null}]}`)
	writeFile(t, filepath.Join(parent, findingsFile), `{"findings": [
  {"id": "F-1", "path": "a.go", "line": 3, "severity": "medium", "problem": "the description lists one of three mismatches", "remedy": "list all three"},
  {"id": "F-2", "path": "b.go", "line": null, "severity": "low", "problem": "p2", "remedy": "r2"},
  {"id": "F-3", "path": "c.go", "line": null, "severity": "low", "problem": "p3", "remedy": "r3"}]}`)
	writeFile(t, filepath.Join(parent, decisionsFile), `{"decisions": [{"finding_id": "F-1", "decision": "accepted", "invariant": "the description lists every mismatch", "narrowed_remedy": "list a, b and c"}]}`)
	rerun := func(id, of string) {
		t.Helper()
		data, _ := json.Marshal(runs.Run{ID: id, Workflow: "develop-issue", Project: "demo", Worktree: x.worktree, Parent: of})
		writeFile(t, filepath.Join(folder, id, runs.RunFile), string(data))
	}
	rerun("run-1", "run-0")
	for _, id := range []string{"run-1", "run-2"} {
		if id == "run-2" {
			// run-1 reached no review: its own re-run is given what it was.
			rerun("run-2", "run-1")
			x.runDir = filepath.Join(folder, "run-2")
		}
		res := x.run(t, IssueName, "issue", "23")
		want := ".prodcaptain/runs/" + id + "/issue.json,.prodcaptain/runs/" + id + "/" + UnresolvedFile
		if res.Outcome.Status != steps.StatusOK || res.Captures["file"] != want {
			t.Fatalf("%s: fetch.issue = %+v, file %q; want ok, with inputs %q", id, res.Outcome, res.Captures["file"], want)
		}
		var given Unresolved
		if err := json.Unmarshal([]byte(read(t, filepath.Join(x.worktree, ".prodcaptain", "runs", id, UnresolvedFile))), &given); err != nil {
			t.Fatal(err)
		}
		if given.Run != "run-0" || len(given.Findings) != 2 || !strings.Contains(given.About, "fix each one") {
			t.Fatalf("%s: the implementer is given %+v; want F-1 and F-4, from run-0", id, given)
		}
		if f := given.Findings[0]; f.ID != "F-1" || f.Problem != "the description lists one of three mismatches" || f.Remedy != "list a, b and c" ||
			f.Invariant != "the description lists every mismatch" || f.Path != "a.go" {
			t.Errorf("%s: F-1 is given as %+v; want its problem, the narrowed remedy and the invariant", id, f)
		}
		if f := given.Findings[1]; f.ID != "F-4" || f.Remedy != "wait for the merge" || f.Invariant != "an issue closes only once its change is on the base branch" || f.Path != "d.go" {
			t.Errorf("%s: the later review's F-4 is given as %+v; want its remedy and invariant from its own records", id, f)
		}
		if st := gittest.Git(t, x.worktree, "status", "--porcelain", "--untracked-files=all"); st != "" {
			t.Errorf("%s: git status %q; want the copy ignored", id, st)
		}
	}
}

// fetch.pr records the open pull request's head, its merge base with
// origin/<base> and origin/<base> itself, its body for the reviewer, and the
// issues it closes, each from its own repository.
func TestFetchPR(t *testing.T) {
	t.Parallel()
	x := setup(t)
	gittest.Git(t, x.worktree, "switch", "-q", "-c", "feat")
	writeFile(t, filepath.Join(x.worktree, "a.txt"), "a\n")
	gittest.Git(t, x.worktree, "add", "a.txt")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "a")
	gittest.Git(t, x.worktree, "push", "-q", "origin", "feat")
	head := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	fork := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD~1"))
	// main moves on after the branch: the merge base is the fork point.
	gittest.Git(t, x.worktree, "switch", "-q", "main")
	writeFile(t, filepath.Join(x.worktree, "b.txt"), "b\n")
	gittest.Git(t, x.worktree, "add", "b.txt")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "b")
	gittest.Git(t, x.worktree, "push", "-q", "origin", "main")
	target := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, x.worktree, "update-ref", "-d", "refs/remotes/origin/main") // so only the fetch brings it

	view := func(state string, cross bool, oid string) string {
		v, _ := json.Marshal(map[string]any{"number": 5, "url": "https://github.com/o/r/pull/5", "baseRefName": "main", "headRefName": "feat",
			"headRefOid": oid, "state": state, "isCrossRepository": cross, "body": "Closes #7 and o/other#8",
			"closingIssuesReferences": []any{map[string]any{"number": 7}, map[string]any{"number": 8, "repository": map[string]any{"name": "other", "owner": map[string]any{"login": "o"}}}}})
		return string(v)
	}
	x.gh.Once(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: view("OPEN", false, head)})
	x.gh.On(t, "issue view 7 --repo o/r", ghtest.Reply{Stdout: `{"number": 7, "title": "t", "body": "b7", "url": "u", "labels": []}`})
	x.gh.On(t, "issue view 8 --repo o/other", ghtest.Reply{Stdout: `{"number": 8, "title": "t", "body": "b8", "url": "u", "labels": []}`})

	res := x.run(t, PRName, "pr", "5")
	want := map[string]string{"number": "5", "url": "https://github.com/o/r/pull/5", "base": "main", "head_branch": "feat", "base_sha": fork, "target_sha": target, "head_sha": head}
	if res.Outcome.Status != steps.StatusOK || !reflect.DeepEqual(res.Captures, want) {
		t.Fatalf("fetch.pr: %+v; want ok with %v", res, want)
	}
	if got := read(t, filepath.Join(x.runDir, PRBodyFile)); got != "Closes #7 and o/other#8" {
		t.Errorf("pr-body.md %q", got)
	}
	var closing []Issue
	if err := json.Unmarshal([]byte(read(t, filepath.Join(x.runDir, ClosingIssuesFile))), &closing); err != nil || len(closing) != 2 || closing[0].Body != "b7" || closing[1].Body != "b8" {
		t.Errorf("closing-issues.json %+v, %v; want issues 7 and 8", closing, err)
	}
	var pr PR
	if err := json.Unmarshal([]byte(read(t, filepath.Join(x.runDir, PRFile))), &pr); err != nil || pr.HeadSHA != head || pr.BaseSHA != fork || pr.TargetSHA != target {
		t.Errorf("pr.json %+v, %v", pr, err)
	}

	// Refused: a closed pull request, one from a fork, a head origin lacks,
	// and a head only cached here, where origin's branch is not.
	for _, c := range []struct{ view, says string }{
		{view("MERGED", false, head), "is merged, not open"},
		{view("OPEN", true, head), "another repository"},
		{view("OPEN", false, strings.Repeat("1", 40)), "origin/feat is not at the head " + strings.Repeat("1", 40)},
		{view("OPEN", false, fork), "origin/feat is not at the head " + fork},
	} {
		x.gh.Once(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: c.view})
		if res := x.run(t, PRName, "pr", "5"); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, c.says) || !strings.Contains(res.Outcome.Next, "prodcaptain resume run-1") {
			t.Errorf("%s: %+v; want failed, saying so, with a resume", c.says, res)
		}
	}
	// The resume, with GitHub's head where origin's branch is, passes.
	x.gh.Once(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: view("OPEN", false, head)})
	if res := x.run(t, PRName, "pr", "5"); res.Outcome.Status != steps.StatusOK || res.Captures["head_sha"] != head {
		t.Errorf("resumed: %+v; want ok at %s", res, head)
	}

	// A branch origin deleted is not the head, though its stale tracking ref
	// here still is; pushed again, the resume passes.
	gittest.Git(t, x.worktree, "push", "-q", "origin", "--delete", "feat")
	gittest.Git(t, x.worktree, "update-ref", "refs/remotes/origin/feat", head)
	x.gh.Once(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: view("OPEN", false, head)})
	if res := x.run(t, PRName, "pr", "5"); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "origin/feat is not at the head "+head) {
		t.Errorf("a branch origin deleted: %+v; want failed", res)
	}
	gittest.Git(t, x.worktree, "push", "-q", "origin", head+":refs/heads/feat")
	x.gh.Once(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: view("OPEN", false, head)})
	if res := x.run(t, PRName, "pr", "5"); res.Outcome.Status != steps.StatusOK || res.Captures["head_sha"] != head {
		t.Errorf("pushed again, resumed: %+v; want ok at %s", res, head)
	}

	// origin's fetch config brings main only, and origin's feat moves on while
	// its tracking ref here, a tag origin/feat, and a local branch origin/main
	// at the fork point stay behind: none of them stands in for origin's
	// branches.
	gittest.Git(t, x.worktree, "config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	gittest.Git(t, x.worktree, "switch", "-q", "-c", "next", head)
	writeFile(t, filepath.Join(x.worktree, "c.txt"), "c\n")
	gittest.Git(t, x.worktree, "add", "c.txt")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "c")
	moved := strings.TrimSpace(gittest.Git(t, x.worktree, "rev-parse", "HEAD"))
	gittest.Git(t, x.worktree, "push", "-q", "origin", "HEAD:refs/heads/feat")
	gittest.Git(t, x.worktree, "switch", "-q", "main")
	gittest.Git(t, x.worktree, "update-ref", "refs/remotes/origin/feat", head)
	gittest.Git(t, x.worktree, "tag", "origin/feat", head)
	gittest.Git(t, x.worktree, "branch", "origin/main", fork)
	x.gh.Once(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: view("OPEN", false, head)})
	if res := x.run(t, PRName, "pr", "5"); res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "origin/feat is not at the head "+head) {
		t.Errorf("origin's feat moved on, shadowed here: %+v; want failed", res)
	}
	x.gh.Once(t, "pr view 5 --repo o/r", ghtest.Reply{Stdout: view("OPEN", false, moved)})
	want = map[string]string{"number": "5", "url": "https://github.com/o/r/pull/5", "base": "main", "head_branch": "feat", "base_sha": fork, "target_sha": target, "head_sha": moved}
	if res := x.run(t, PRName, "pr", "5"); res.Outcome.Status != steps.StatusOK || !reflect.DeepEqual(res.Captures, want) {
		t.Errorf("at origin's head, shadowed here: %+v; want ok with %v, origin's main as the target", res, want)
	}
}

// fetch.issue checks the agents' run folder before it writes its copy, as
// prompt.compose does: a file git tracks there is never overwritten, and a
// folder git doesn't ignore gets no copy. Each refusal clears once its
// recovery is done.
func TestFetchIssueWorkDir(t *testing.T) {
	t.Parallel()
	const copyRel = ".prodcaptain/runs/run-1/issue.json"
	issue := `{"number": 23, "title": "t", "body": "b", "url": "u", "labels": []}`
	x := setup(t)
	x.gh.On(t, "issue view 23 --repo o/r", ghtest.Reply{Stdout: issue})
	copyPath := filepath.Join(x.worktree, filepath.FromSlash(copyRel))

	writeFile(t, copyPath, "tracked\n")
	gittest.Git(t, x.worktree, "add", "-f", copyRel)
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "a tracked run file")
	res := x.run(t, IssueName, "issue", "23")
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "git tracks "+copyRel+",") ||
		!strings.Contains(res.Outcome.Next, "`git rm -r -f --cached -- .prodcaptain/runs/run-1`") || !strings.Contains(res.Outcome.Next, "prodcaptain resume run-1") {
		t.Fatalf("a tracked file in the run folder: %+v; want failed, with git rm --cached and a resume", res)
	}
	if got := read(t, copyPath); got != "tracked\n" {
		t.Errorf("the tracked file is %q; want it untouched", got)
	}
	gittest.Git(t, x.worktree, "rm", "-r", "-f", "-q", "--cached", "--", ".prodcaptain/runs/run-1")
	if res := x.run(t, IssueName, "issue", "23"); res.Outcome.Status != steps.StatusOK || read(t, copyPath) != issue {
		t.Fatalf("untracked, resumed: %+v; want ok, with the copy written", res)
	}

	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(x.worktree, ".gitignore"), "!.prodcaptain/\n")
	res = x.run(t, IssueName, "issue", "23")
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, "git does not ignore .prodcaptain/runs/run-1,") {
		t.Fatalf("a folder git doesn't ignore: %+v; want failed", res)
	}
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Errorf("the copy exists (%v); want none in a folder git doesn't ignore", err)
	}
	writeFile(t, filepath.Join(x.worktree, ".gitignore"), "!.prodcaptain/\n.prodcaptain/\n")
	if res := x.run(t, IssueName, "issue", "23"); res.Outcome.Status != steps.StatusOK || read(t, copyPath) != issue {
		t.Errorf("ignored again, resumed: %+v; want ok, with the copy written", res)
	}

	// A link at the copy's path, to a tracked file, is replaced by the copy,
	// never followed.
	readme := filepath.Join(x.worktree, "README.md")
	was := read(t, readme)
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../README.md", copyPath); err != nil {
		t.Fatal(err)
	}
	if res := x.run(t, IssueName, "issue", "23"); res.Outcome.Status != steps.StatusOK || read(t, copyPath) != issue || read(t, readme) != was {
		t.Errorf("a link at the copy's path: %+v; want ok, the copy in its place and README.md untouched", res)
	}
	if info, err := os.Lstat(copyPath); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Errorf("the copy (%v, %v); want a file, not a link", info, err)
	}

	// A run folder that links to a tracked folder is refused, and its tracked
	// file left untouched; with the link removed, the resume writes the copy.
	writeFile(t, filepath.Join(x.worktree, "docs", IssueFile), "tracked\n")
	gittest.Git(t, x.worktree, "add", "docs")
	gittest.Git(t, x.worktree, "commit", "-q", "-m", "docs")
	runFolder := filepath.Dir(copyPath)
	if err := os.RemoveAll(runFolder); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../docs", runFolder); err != nil {
		t.Fatal(err)
	}
	res = x.run(t, IssueName, "issue", "23")
	if res.Outcome.Status != steps.StatusFailed || !strings.Contains(res.Outcome.Reason, ".prodcaptain/runs/run-1 is a symbolic link") ||
		!strings.Contains(res.Outcome.Next, "`rm .prodcaptain/runs/run-1`") || !strings.Contains(res.Outcome.Next, "prodcaptain resume run-1") {
		t.Fatalf("a linked run folder: %+v; want failed, with the link's removal and a resume", res)
	}
	if got := read(t, filepath.Join(x.worktree, "docs", IssueFile)); got != "tracked\n" {
		t.Errorf("docs/issue.json is %q; want it untouched", got)
	}
	if err := os.Remove(runFolder); err != nil {
		t.Fatal(err)
	}
	if res := x.run(t, IssueName, "issue", "23"); res.Outcome.Status != steps.StatusOK || read(t, copyPath) != issue {
		t.Errorf("the link removed, resumed: %+v; want ok, with the copy written", res)
	}
}
