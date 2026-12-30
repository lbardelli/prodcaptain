package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"prodcaptain/internal/factory/testaudit"
	"prodcaptain/internal/ghx/ghtest"
)

// timingReport writes a version 1 timing report whose elapsed time is the sum
// of its scenario times, each scenario given as <id>=<ms> or <id>=FAIL, then
// applies change to it.
func timingReport(t *testing.T, path, ts, image string, complete bool, change func(map[string]any), scenarios ...string) {
	t.Helper()
	var list []map[string]any
	total := 0.0
	for _, s := range scenarios {
		id, v, _ := strings.Cut(s, "=")
		sc := map[string]any{"id": id, "group": "real", "phase": "1", "outcome": "PASS", "note": ""}
		if v == "FAIL" {
			sc["outcome"], sc["duration_ms"], sc["note"] = "FAIL", 10.0, "exit 1"
		} else {
			ms, err := strconv.ParseFloat(v, 64)
			if err != nil {
				t.Fatal(err)
			}
			sc["duration_ms"] = ms
		}
		total += sc["duration_ms"].(float64)
		list = append(list, sc)
	}
	r := map[string]any{"version": 1, "commit": strings.Repeat("c", 40), "dirty": false, "timestamp": ts, "groups": []string{"real"},
		"runner":   map[string]any{"os": "Darwin", "arch": "arm64", "image": image, "ci": true, "name": nil},
		"complete": complete, "elapsed_ms": total, "scenarios": list}
	if change != nil {
		change(r)
	}
	writeJSON(t, path, r)
}

// auditWorld runs prodcaptain audit-tests in a folder of its own.
type auditWorld struct {
	dir  string
	vars map[string]string
}

func newAuditWorld(t *testing.T) auditWorld {
	return auditWorld{dir: t.TempDir(), vars: map[string]string{"HOME": t.TempDir()}}
}

func (w auditWorld) path(name string) string { return filepath.Join(w.dir, name) }

func (w auditWorld) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return invoke(t, "darwin", "arm64", w.vars, w.dir, append([]string{"audit-tests"}, args...)...)
}

// rank ranks and returns the draft, which it also writes as out.
func (w auditWorld) rank(t *testing.T, out string, args ...string) testaudit.Audit {
	t.Helper()
	code, stdout, stderr := w.run(t, append([]string{"rank"}, args...)...)
	if code != 0 {
		t.Fatalf("rank %v: exit %d, %s", args, code, stderr)
	}
	if err := os.WriteFile(w.path(out), []byte(stdout), 0o644); err != nil {
		t.Fatal(err)
	}
	var a testaudit.Audit
	if err := json.Unmarshal([]byte(stdout), &a); err != nil {
		t.Fatalf("rank %v: %v\n%s", args, err, stdout)
	}
	return a
}

func (w auditWorld) mkdir(t *testing.T, name string) string {
	t.Helper()
	p := w.path(name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func f(v float64) *float64 { return &v }

type ranked struct {
	Rank    int
	Key     string
	Signals []string
}

func rankedOf(a testaudit.Audit) []ranked {
	var out []ranked
	for _, c := range a.Candidates {
		out = append(out, ranked{c.Rank, c.Key, c.Signals})
	}
	return out
}

func hasGap(a testaudit.Audit, part string) bool {
	return slices.ContainsFunc(a.Evidence.Gaps, func(g string) bool { return strings.Contains(g, part) })
}

// prodcaptain audit-tests rank keeps only comparable successful runs and ranks
// slow tests, regressions, suite growth and runner settings
// deterministically, reports sparse or missing history as insufficient
// evidence, and ranks bounded runs on another runner without displacing the
// retained comparison, as audit.sh rank does.
func TestAuditRank(t *testing.T) {
	t.Parallel()
	w := newAuditWorld(t)

	// No reports: insufficient evidence, nothing to review.
	empty := w.rank(t, "empty.json", w.mkdir(t, "empty"))
	if empty.Evidence.Status != "insufficient" || len(empty.Candidates) != 0 || empty.Review.Limit != 0 || !hasGap(empty, "no successful complete timing report") {
		t.Errorf("no reports: %+v", empty)
	}

	// Sparse history (2 runs): the slow test is still ranked; trends are not.
	sparse := w.mkdir(t, "sparse")
	timingReport(t, filepath.Join(sparse, "1.json"), "2026-11-01T00:00:00Z", "img1", true, nil, "slow=3000", "fast=100")
	timingReport(t, filepath.Join(sparse, "2.json"), "2026-11-02T00:00:00Z", "img1", true, nil, "slow=5000", "fast=100")
	a := w.rank(t, "sparse.json", sparse)
	if a.Evidence.Status != "insufficient" || a.Evidence.ComparableRuns != 2 || a.Suite.GrowthPct != nil ||
		!reflect.DeepEqual(rankedOf(a), []ranked{{1, "scenario:slow", []string{"slow"}}}) || !hasGap(a, "only 2 comparable run(s), 4 needed") {
		t.Errorf("sparse history: %+v", a)
	}

	// Six comparable runs plus a failed, an incomplete, another runner's and
	// a non-report file, which are all left out of the comparison.
	h := w.mkdir(t, "h")
	for n, ms := range []string{"3000", "3000", "3000", "5000", "5000", "5000"} {
		fourth := "fast2=100"
		if n >= 3 {
			fourth = "added=4000"
		}
		timingReport(t, filepath.Join(h, fmt.Sprintf("%d.json", n+1)), fmt.Sprintf("2026-11-0%dT00:00:00Z", n+1), "img1", true, nil,
			"grow="+ms, "steady=2000", "fast=100", fourth)
	}
	timingReport(t, filepath.Join(h, "failed.json"), "2026-11-07T00:00:00Z", "img1", true, nil, "grow=FAIL", "steady=2000")
	timingReport(t, filepath.Join(h, "partial.json"), "2026-11-08T00:00:00Z", "img1", false, nil, "grow=1", "steady=1")
	timingReport(t, filepath.Join(h, "other.json"), "2026-10-01T00:00:00Z", "img2-older", true, nil, "grow=1", "steady=1")
	writeFiles(t, h, map[string]string{"junk.json": `{"not": "a report"}`})
	a = w.rank(t, "draft.json", "--review-limit", "3", h)
	img1, commit := "img1", strings.Repeat("c", 40)
	wantConc := testaudit.Concurrency{Jobs: 1, ElapsedMS: 11100, BusyMS: 11100, LongestMS: 5000, Overlap: 1, FloorMS: 11100, TargetJobs: f(2), TargetFloorMS: f(5550)}
	if a.Evidence.Status != "sufficient" || a.Evidence.ComparableRuns != 6 || a.Evidence.ReportsRead != 9 ||
		!hasGap(a, "1 file(s) were not version 1") || !hasGap(a, "3 report(s) were failed") ||
		!reflect.DeepEqual(a.Evidence.Baseline, &testaudit.Where{Groups: []string{"real"}, OS: "Darwin", Arch: "arm64", Image: &img1, Commit: &commit}) ||
		a.Evidence.Current != nil || a.Suite.Concurrency == nil || !reflect.DeepEqual(*a.Suite.Concurrency, wantConc) ||
		a.Suite.ScenariosBaseline == nil || *a.Suite.ScenariosBaseline != 4 || a.Suite.ScenariosLatest != 4 ||
		a.Review.Status != "not_run" || *a.Review.Reason != "review pending" || len(a.Review.Inspected) != 0 || a.Review.Limit != 3 {
		t.Errorf("comparable history: evidence %+v, suite %+v, review %+v", a.Evidence, a.Suite, a.Review)
	}
	want := []ranked{
		{1, "runner", []string{"more-jobs"}},
		{2, "suite", []string{"suite-growth"}},
		{3, "scenario:grow", []string{"slow", "regression"}},
		{4, "scenario:added", []string{"slow"}},
		{5, "scenario:steady", []string{"slow"}},
	}
	if got := rankedOf(a); !reflect.DeepEqual(got, want) {
		t.Errorf("comparable history: candidates %v; want %v", got, want)
	} else if g := a.Candidates[2]; *g.BaselineMS != 3000 || *g.RecentMS != 5000 || *g.GrowthPct != 66.7 {
		t.Errorf("the regression: %+v", g)
	}
	again := w.rank(t, "draft2.json", "--review-limit", "3", h)
	again.GeneratedAt = a.GeneratedAt
	if !reflect.DeepEqual(a, again) {
		t.Errorf("ranking is not deterministic")
	}

	// Bounded runs on a newer image: 2 retained runs on img1 plus 3 fresh on
	// img2 rank the slow tests on img2 and keep the trends insufficient on
	// img1.
	old, fresh := w.mkdir(t, "old"), w.mkdir(t, "fresh")
	timingReport(t, filepath.Join(old, "1.json"), "2026-11-01T00:00:00Z", "img1", true, nil, "a=3000", "b=1500")
	timingReport(t, filepath.Join(old, "2.json"), "2026-11-02T00:00:00Z", "img1", true, nil, "a=3000", "b=1500")
	for n := 1; n <= 3; n++ {
		timingReport(t, filepath.Join(fresh, fmt.Sprintf("%d.json", n)), fmt.Sprintf("2026-12-0%dT00:00:00Z", n), "img2", true, nil, "a=500", "b=2500")
	}
	a = w.rank(t, "fresh.json", "--bounded", fresh, old)
	img2, three := "img2", 3
	if a.Evidence.Status != "insufficient" || a.Evidence.ComparableRuns != 2 || a.Evidence.BoundedRuns != 3 || *a.Evidence.Baseline.Image != "img1" ||
		!reflect.DeepEqual(a.Evidence.Current, &testaudit.Where{Groups: []string{"real"}, OS: "Darwin", Arch: "arm64", Image: &img2, Commit: &commit, Runs: &three}) ||
		len(a.Candidates) != 1 || a.Candidates[0].Key != "scenario:b" || *a.Candidates[0].MedianMS != 2500 || a.Candidates[0].Runs != 3 ||
		!hasGap(a, "insufficient comparable history") || !hasGap(a, "current runner (img2") || hasGap(a, "were failed") {
		t.Errorf("fresh runs on a new image: evidence %+v, candidates %+v", a.Evidence, a.Candidates)
	}
	// A sufficient retained comparison survives newer bounded runs on another
	// image.
	a = w.rank(t, "kept.json", "--bounded", fresh, h)
	var regressions []string
	for _, c := range a.Candidates {
		if slices.Contains(c.Signals, "regression") {
			regressions = append(regressions, c.Key)
		}
	}
	if a.Evidence.Status != "sufficient" || a.Evidence.ComparableRuns != 6 || *a.Evidence.Baseline.Image != "img1" ||
		*a.Evidence.Current.Image != "img2" || !slices.Equal(regressions, []string{"scenario:grow"}) {
		t.Errorf("retained comparison: evidence %+v, regressions %v", a.Evidence, regressions)
	}

	// Bounded runs on the retained image join the comparison: the suite's
	// latest figures come from the newest of them, and a test they no longer
	// run is not ranked as slow.
	timingReport(t, filepath.Join(old, "1.json"), "2026-11-01T00:00:00Z", "img1", true, nil, "a=3000", "b=1500", "gone=4000")
	timingReport(t, filepath.Join(old, "2.json"), "2026-11-02T00:00:00Z", "img1", true, nil, "a=3000", "b=1500", "gone=4000")
	join := w.mkdir(t, "join")
	timingReport(t, filepath.Join(join, "4.json"), "2026-12-04T00:00:00Z", "img1", true, nil, "a=3000", "b=1500")
	timingReport(t, filepath.Join(join, "5.json"), "2026-12-05T00:00:00Z", "img1", true, nil, "a=3000", "b=1500")
	a = w.rank(t, "join.json", "--bounded", join, old)
	if a.Evidence.Status != "sufficient" || a.Evidence.ComparableRuns != 4 || a.Evidence.Current != nil ||
		*a.Suite.LatestMS != 4500 || a.Suite.ScenariosLatest != 2 || *a.Suite.ScenariosBaseline != 3 ||
		!reflect.DeepEqual(rankedOf(a), []ranked{{1, "scenario:a", []string{"slow"}}, {2, "scenario:b", []string{"slow"}}}) {
		t.Errorf("same-image bounded runs: evidence %+v, suite %+v, candidates %v", a.Evidence, a.Suite, rankedOf(a))
	}

	// Changing concurrency on the same image starts a separate comparison.
	parallel := w.mkdir(t, "parallel")
	timingReport(t, filepath.Join(parallel, "5.json"), "2026-12-05T00:00:00Z", "img1", true,
		func(r map[string]any) { r["runner"].(map[string]any)["jobs"] = 4 }, "a=3000", "b=1500")
	a = w.rank(t, "parallel.json", "--bounded", parallel, old)
	if a.Evidence.ComparableRuns != 2 || a.Evidence.BoundedRuns != 1 || a.Evidence.Current == nil || *a.Evidence.Current.Image != "img1" {
		t.Errorf("parallel and serial reports were compared: %+v", a.Evidence)
	}

	// Runner signals: 4 jobs on 8 CPUs that ran 20 s of scenarios in 12 s
	// (idle: the floor is 5 s, 2.5 s at 8 jobs) rank idle-jobs and more-jobs
	// first; the same work in 5 s on 4 CPUs raises neither.
	conc := w.mkdir(t, "conc")
	eight := []string{"a=2500", "b=2500", "c=2500", "d=2500", "e=2500", "f=2500", "g=2500", "h=2500"}
	runner := func(jobs, cpus int, elapsed float64) func(map[string]any) {
		return func(r map[string]any) {
			r["runner"].(map[string]any)["jobs"], r["runner"].(map[string]any)["cpus"], r["elapsed_ms"] = jobs, cpus, elapsed
		}
	}
	timingReport(t, filepath.Join(conc, "1.json"), "2026-11-01T00:00:00Z", "img1", true, runner(4, 8, 12000), eight...)
	a = w.rank(t, "conc.json", conc)
	if c := a.Candidates[0]; c.Rank != 1 || c.Key != "runner" || !slices.Equal(c.Signals, []string{"idle-jobs", "more-jobs"}) ||
		a.Suite.Concurrency.Overlap != 1.7 || a.Suite.Concurrency.FloorMS != 5000 || *a.Suite.Concurrency.TargetFloorMS != 2500 ||
		!strings.Contains(c.Reason, "with no idle job the run takes 5s") || !strings.Contains(c.Reason, "at 8 jobs (8 CPUs) the floor drops from 5s to 2.5s") {
		t.Errorf("idle jobs: suite %+v, candidates %+v", a.Suite, a.Candidates)
	}
	timingReport(t, filepath.Join(conc, "1.json"), "2026-11-01T00:00:00Z", "img1", true, runner(4, 4, 5000), eight...)
	if a = w.rank(t, "busy.json", conc); len(a.Candidates) > 0 && a.Candidates[0].Key == "runner" || a.Suite.Concurrency.TargetJobs != nil {
		t.Errorf("a saturated runner: suite %+v, candidates %+v", a.Suite, a.Candidates)
	}
	// Serial work stays in the floor at every job count: two checks (one job,
	// 8 CPUs) raise no more-jobs.
	serial := w.mkdir(t, "serial")
	timingReport(t, filepath.Join(serial, "1.json"), "2026-11-01T00:00:00Z", "img1", true, func(r map[string]any) {
		runner(1, 8, 12000)(r)
		r["groups"] = []string{"checks"}
		for _, s := range r["scenarios"].([]map[string]any) {
			s["group"] = "checks"
		}
	}, "lint=6000", "unit=6000")
	a = w.rank(t, "serial.json", serial)
	if c := a.Suite.Concurrency; len(a.Candidates) != 2 || a.Candidates[0].Key == "runner" || c.SerialMS != 12000 || c.FloorMS != 12000 || *c.TargetFloorMS != 12000 {
		t.Errorf("serial checks: suite %+v, candidates %+v", a.Suite, a.Candidates)
	}
	// Eight 2 s model scenarios run one at a time beside a 1 s real one: 17 s
	// is the floor at any job count, so neither signal is raised.
	timingReport(t, filepath.Join(serial, "1.json"), "2026-11-01T00:00:00Z", "img1", true, func(r map[string]any) {
		runner(4, 8, 17000)(r)
		r["groups"] = []string{"real", "model"}
		for _, s := range r["scenarios"].([]map[string]any)[:8] {
			s["group"] = "model"
		}
	}, "m1=2000", "m2=2000", "m3=2000", "m4=2000", "m5=2000", "m6=2000", "m7=2000", "m8=2000", "r=1000")
	a = w.rank(t, "mixed.json", serial)
	if c := a.Suite.Concurrency; slices.ContainsFunc(a.Candidates, func(c testaudit.Candidate) bool { return c.Key == "runner" }) ||
		c.SerialMS != 16000 || c.FloorMS != 17000 || *c.TargetFloorMS != 17000 {
		t.Errorf("mixed serial and parallel: suite %+v", a.Suite)
	}

	// Refused arguments.
	for _, args := range [][]string{
		{"rank", w.path("absent")},
		{"rank", "--mode", "nightly", h},
		{"rank", "--min-runs", "1", h},
		{"rank", "--top", "x", h},
		{"rank", "--bounded", w.path("absent"), h},
		{"rank", h, "--bounded"},
		{"rank", "--unknown", h},
	} {
		if code, stdout, stderr := w.run(t, args...); code != 1 || stdout != "" || !strings.Contains(stderr, KindTestAuditError) {
			t.Errorf("%v: exit %d, %q, %q; want exit 1 and %s", args, code, stdout, stderr, KindTestAuditError)
		}
	}
}

const growFinding = `{"key": "scenario:grow", "actionable": true, "effort": "code", "timing_evidence": "3s -> 5s (+66.7%) over 6 runs",
  "simplification": "Share the fixture build across both checks.", "preserve": "Both checks stay asserted.",
  "verify": "Time the scenario over 4 runs before and after; all assertions pass."}`

// comparableHistory writes six comparable runs whose grow scenario regressed,
// ranks them with a review limit of 3, and returns the draft's name.
func comparableHistory(t *testing.T, w auditWorld) string {
	t.Helper()
	h := w.mkdir(t, "h")
	for n, ms := range []string{"3000", "3000", "3000", "5000", "5000", "5000"} {
		timingReport(t, filepath.Join(h, fmt.Sprintf("%d.json", n+1)), fmt.Sprintf("2026-11-0%dT00:00:00Z", n+1), "img1", true, nil,
			"grow="+ms, "steady=2000", "fast=100")
	}
	w.rank(t, "draft.json", "--review-limit", "3", h)
	return "draft.json"
}

// prodcaptain audit-tests merge accepts only a review that passes the
// test-audit schema, and render reports the findings, no findings and the
// evidence gaps, as audit.sh merge and render do.
func TestAuditMergeAndRender(t *testing.T) {
	t.Parallel()
	w := newAuditWorld(t)
	draft := comparableHistory(t, w)
	review := func(name, findings string, inspected ...string) string {
		keys, _ := json.Marshal(inspected)
		writeFiles(t, w.dir, map[string]string{name: fmt.Sprintf(`{"inspected": %s, "findings": [%s]}`, keys, findings)})
		return name
	}
	// A review of a candidate beyond the limit, or an actionable finding
	// without its effort or the behavior to preserve, is rejected.
	for name, file := range map[string]string{
		"beyond the limit":       review("beyond.json", "", "suite", "scenario:fast"),
		"no effort":              review("noeffort.json", strings.Replace(growFinding, `"code"`, "null", 1), "runner", "scenario:grow"),
		"a blank preserve":       review("blank.json", strings.Replace(growFinding, "Both checks stay asserted.", "", 1), "runner", "scenario:grow"),
		"an unknown finding key": review("extra.json", strings.Replace(growFinding, `"key"`, `"notes": "x", "key"`, 1), "runner", "scenario:grow"),
	} {
		if code, stdout, stderr := w.run(t, "merge", draft, "--review", file); code != 1 || stdout != "" || !strings.Contains(stderr, "fails schemas/test-audit.json") {
			t.Errorf("%s: exit %d, %q, %q; want exit 1 and the schema's refusal", name, code, stdout, stderr)
		}
	}
	code, stdout, stderr := w.run(t, "merge", draft, "--review", review("review.json", growFinding, "runner", "scenario:grow"))
	if code != 0 {
		t.Fatalf("a valid review: exit %d, %s", code, stderr)
	}
	writeFiles(t, w.dir, map[string]string{"report.json": stdout})
	code, md, _ := w.run(t, "render", "report.json")
	for _, line := range []string{
		"### `scenario:grow`",
		"- Behavior to preserve: Both checks stay asserted.",
		"| 3 | `scenario:grow` | slow, regression | 4s | 5s | 3s -> 5s | 66.7% | 65.6% | 6 |",
		"- Effort: code",
		"- Concurrency: 1 job(s), 1 busy on average; floor 7.1s, 5s at 2 jobs",
		"- Status: **done**",
		"- Inspected (limit 3): `runner`, `scenario:grow`",
	} {
		if code != 0 || !strings.Contains(md, line+"\n") {
			t.Errorf("render: exit %d; no line %q in\n%s", code, line, md)
		}
	}

	// No reports: a report all the same.
	w.rank(t, "empty.json", w.mkdir(t, "empty"))
	if code, stdout, stderr = w.run(t, "merge", "empty.json", "--not-run", "no candidates"); code != 0 {
		t.Fatalf("merge of an empty draft: exit %d, %s", code, stderr)
	}
	writeFiles(t, w.dir, map[string]string{"empty-report.json": stdout})
	code, md, _ = w.run(t, "render", "empty-report.json")
	for _, line := range []string{"No candidates.", "No actionable findings.", "- no successful complete timing report: run a bounded test run, then audit again", "- Status: **not_run**, no candidates"} {
		if code != 0 || !strings.Contains(md, line+"\n") {
			t.Errorf("render of an empty report: exit %d; no line %q in\n%s", code, line, md)
		}
	}
	if code, stdout, _ = w.run(t, "merge", "empty.json", "--failed", "the review timed out", "--json"); code != 0 ||
		!strings.Contains(string(decode(t, stdout).Result), `"status":"failed","reason":"the review timed out"`) {
		t.Errorf("--failed, --json: exit %d, %s", code, stdout)
	}
	for _, args := range [][]string{
		{"merge", draft, "--review"},
		{"merge", draft, "--skip", "x"},
		{"merge", "absent.json", "--not-run", "x"},
		{"render", "absent.json"},
		{"render", "report.json", "extra"},
	} {
		code, _, stderr := w.run(t, args...)
		if code != 1 || !strings.Contains(stderr, KindTestAuditError) {
			t.Errorf("%v: exit %d, %q; want exit 1 and %s", args, code, stderr, KindTestAuditError)
		}
	}
}

// prodcaptain audit-tests publish opens one issue per actionable key, updates
// it on a repeated finding, and writes nothing without findings, as
// publish.sh does.
func TestAuditPublish(t *testing.T) {
	t.Parallel()
	w := newAuditWorld(t)
	draft := comparableHistory(t, w)
	writeFiles(t, w.dir, map[string]string{"review.json": `{"inspected": ["runner", "scenario:grow"], "findings": [` + growFinding + `]}`})
	_, report, _ := w.run(t, "merge", draft, "--review", "review.json")
	writeFiles(t, w.dir, map[string]string{"report.json": report})
	w.rank(t, "empty.json", w.mkdir(t, "empty"))
	_, empty, _ := w.run(t, "merge", "empty.json", "--not-run", "no candidates")
	writeFiles(t, w.dir, map[string]string{"empty-report.json": empty})

	gh := ghtest.New(t)
	w.vars["PRODCAPTAIN_GH"] = gh.Path
	gh.Once(t, "issue list", ghtest.Reply{Stdout: "[]"})
	gh.On(t, "issue create", ghtest.Reply{Stdout: "https://github.example/o/r/issues/7\n"})
	gh.On(t, "issue list", ghtest.Reply{Stdout: `[{"number": 7, "body": "<!-- test-audit-key: scenario:grow -->\nold"}, {"number": 3, "body": "unrelated"}]`})
	publish := func(report string, extra ...string) (int, string, string) {
		return w.run(t, append([]string{"publish", report, "--repo", "o/r", "--label", "tests-audit"}, extra...)...)
	}
	if code, stdout, stderr := publish("report.json", "--run-url", "https://ci.example/run/1"); code != 0 || stdout != "CREATED scenario:grow https://github.example/o/r/issues/7\n" {
		t.Fatalf("first publish: exit %d, %q, %s", code, stdout, stderr)
	}
	calls := gh.Calls(t)
	create := calls[len(calls)-1]
	if want := []string{"issue", "create", "--repo", "o/r", "--label", "tests-audit", "--title", "Test audit: simplify grow", "--body-file", "-"}; !slices.Equal(create.Args, want) {
		t.Errorf("create: %q; want %q", create.Args, want)
	}
	for _, part := range []string{
		"<!-- test-audit-key: scenario:grow -->\n",
		"Test audit finding for `scenario:grow` (slow, regression), from the audit of ",
		" at commit " + strings.Repeat("c", 40) + " ([run](https://ci.example/run/1)).",
		"- **Effort:** code\n",
		"- **Behavior to preserve:** Both checks stay asserted.\n",
		"Evidence: sufficient, 6 comparable run(s). Make the change",
	} {
		if !strings.Contains(create.Stdin, part) {
			t.Errorf("issue body: no %q in\n%s", part, create.Stdin)
		}
	}

	if code, stdout, _ := publish("report.json"); code != 0 || stdout != "UPDATED scenario:grow #7\n" {
		t.Errorf("a repeated finding: exit %d, %q; want UPDATED", code, stdout)
	}
	calls = gh.Calls(t)
	if edit := calls[len(calls)-1].Args; !slices.Equal(edit[:5], []string{"issue", "edit", "7", "--repo", "o/r"}) {
		t.Errorf("a repeated finding: %q; want issue edit 7", edit)
	}
	if code, stdout, _ := publish("report.json", "--dry-run"); code != 0 || stdout != "WOULD-UPDATE scenario:grow #7\n" {
		t.Errorf("--dry-run: exit %d, %q", code, stdout)
	}
	n := len(gh.Calls(t))
	if code, stdout, _ := publish("empty-report.json"); code != 0 || stdout != "NONE no actionable findings\n" || len(gh.Calls(t)) != n {
		t.Errorf("no findings: exit %d, %q, %d new calls; want NONE and no gh call", code, stdout, len(gh.Calls(t))-n)
	}
	for _, args := range [][]string{
		{"publish", "absent.json", "--repo", "o/r", "--label", "l"},
		{"publish", "report.json", "--repo", "o/r"},
		{"publish", "draft.json.missing"},
	} {
		if code, _, stderr := w.run(t, args...); code != 1 || !strings.Contains(stderr, KindTestAuditError) {
			t.Errorf("%v: exit %d, %q; want exit 1", args, code, stderr)
		}
	}
}

// prodcaptain audit-tests publish leaves an open issue alone when it already
// has the title and body the finding gives it: publishing one report again
// writes nothing (P15).
func TestAuditPublishUnchanged(t *testing.T) {
	t.Parallel()
	w := newAuditWorld(t)
	draft := comparableHistory(t, w)
	writeFiles(t, w.dir, map[string]string{"review.json": `{"inspected": ["runner", "scenario:grow"], "findings": [` + growFinding + `]}`})
	_, report, _ := w.run(t, "merge", draft, "--review", "review.json")
	writeFiles(t, w.dir, map[string]string{"report.json": report})
	gh := ghtest.New(t)
	w.vars["PRODCAPTAIN_GH"] = gh.Path
	gh.Once(t, "issue list", ghtest.Reply{Stdout: "[]"})
	gh.Once(t, "issue create", ghtest.Reply{Stdout: "https://github.example/o/r/issues/7\n"})
	publish := func() (int, string) {
		code, stdout, _ := w.run(t, "publish", "report.json", "--repo", "o/r", "--label", "tests-audit")
		return code, stdout
	}
	if code, stdout := publish(); code != 0 || stdout != "CREATED scenario:grow https://github.example/o/r/issues/7\n" {
		t.Fatalf("first publish: exit %d, %q", code, stdout)
	}
	calls := gh.Calls(t)
	created := calls[len(calls)-1]
	open, _ := json.Marshal([]map[string]any{{"number": 7, "title": "Test audit: simplify grow", "body": created.Stdin}})
	gh.On(t, "issue list", ghtest.Reply{Stdout: string(open)})
	if code, stdout := publish(); code != 0 || stdout != "UNCHANGED scenario:grow #7\n" {
		t.Errorf("the same report again: exit %d, %q; want UNCHANGED", code, stdout)
	}
	if calls := gh.Calls(t)[len(calls):]; len(calls) != 1 || calls[0].Args[1] != "list" {
		t.Errorf("the same report again ran gh %+v; want only the list", calls)
	}
}

// prodcaptain audit-tests time writes a bounded-run report that rank reads, in
// which a failing command makes the run non-comparable, and stops a timed-out
// check with every process it started, as audit.sh time does.
func TestAuditTime(t *testing.T) {
	t.Parallel()
	w := newAuditWorld(t)
	bounded := w.mkdir(t, "bounded")
	if code, _, stderr := w.run(t, "time", "bounded/1.json", "unit=true", "lint=exit 0"); code != 0 || !strings.Contains(stderr, "PASS unit ") {
		t.Fatalf("time: exit %d, %s", code, stderr)
	}
	if code, _, stderr := w.run(t, "time", "--timeout", "5", "bounded/2.json", "unit=true", "lint=exit 3"); code != 0 || !strings.Contains(stderr, "FAIL lint ") || !strings.Contains(stderr, "(exit 3)") {
		t.Fatalf("time with a failure: exit %d, %s", code, stderr)
	}
	var r testaudit.Run
	data, err := os.ReadFile(filepath.Join(bounded, "2.json"))
	if err != nil || json.Unmarshal(data, &r) != nil {
		t.Fatalf("time report: %v\n%s", err, data)
	}
	if r.Version != 1.0 || r.Complete != true || !slices.Equal(r.Groups, []string{"checks"}) || len(r.Scenarios) != 2 ||
		r.Scenarios[0].Outcome != "PASS" || r.Scenarios[1].Outcome != "FAIL" || r.Scenarios[1].Note != "exit 3" ||
		*r.Runner.Jobs != 1 || r.Runner.CPUs == nil || r.Runner.OS != "Darwin" {
		t.Errorf("time report: %s", data)
	}
	a := w.rank(t, "bounded-draft.json", "--bounded", bounded)
	if a.Evidence.ComparableRuns != 1 || a.Evidence.BoundedRuns != 2 || a.Evidence.ReportsRead != 2 {
		t.Errorf("bounded rank: %+v", a.Evidence)
	}

	// Without a timeout a check runs in prodcaptain's own process group, so a
	// terminal's interrupt reaches it. Not ps, which a check's sandbox denies.
	pgid := w.path("pgid")
	if code, _, stderr := w.run(t, "time", "pgid.json", "pgid=perl -e 'print getpgrp' >'"+pgid+"'"); code != 0 {
		t.Fatalf("time without a timeout: exit %d, %s", code, stderr)
	}
	if got, err := os.ReadFile(pgid); err != nil || strings.TrimSpace(string(got)) != strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("a check without a timeout ran in group %q (%v); want prodcaptain's, %d", got, err, syscall.Getpgrp())
	}

	// A timed-out check is stopped with every process it started.
	pidFile := w.path("child.pid")
	start := time.Now()
	if code, _, stderr := w.run(t, "time", "--timeout", "1", "hang.json", "hang=sleep 30 & echo $! >'"+pidFile+"'; wait"); code != 0 || !strings.Contains(stderr, "(exit 124)") {
		t.Fatalf("time with a timeout: exit %d, %s", code, stderr)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("time with a timeout took %v; want about 1s", took)
	}
	data, err = os.ReadFile(pidFile)
	child, perr := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || perr != nil {
		t.Fatalf("the check's child pid: %q, %v, %v", data, err, perr)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(child, 0) == nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("a timed-out check's child, pid %d, is still running", child)
		}
	}
	for _, args := range [][]string{
		{"time", "out.json"},
		{"time", "out.json", "no-equals"},
		{"time", "--timeout", "x", "out.json", "a=true"},
	} {
		if code, _, stderr := w.run(t, args...); code != 1 || !strings.Contains(stderr, KindTestAuditError) {
			t.Errorf("%v: exit %d, %q; want exit 1", args, code, stderr)
		}
	}
}
