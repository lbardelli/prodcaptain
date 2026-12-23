// Package testaudit is the deterministic half of the audit-tests skill, the
// port of its audit.sh and publish.sh: rank, merge, render, time and publish
// (ADR-013). Every entry point, an interactive launch or a scheduled job,
// builds the same report with it (schemas/test-audit.json).
package testaudit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Run is a version 1 timing report, as a test runner or Time writes it. The
// fields a comparison reads keep the report's own values, null included, so
// that two runs compare as their reports do.
type Run struct {
	Version   any        `json:"version"`
	Commit    *string    `json:"commit"`
	Dirty     any        `json:"dirty"`
	Timestamp string     `json:"timestamp"`
	Groups    []string   `json:"groups"`
	Runner    Runner     `json:"runner"`
	Complete  any        `json:"complete"`
	ElapsedMS *float64   `json:"elapsed_ms"`
	Scenarios []Scenario `json:"scenarios"`
	fresh     bool       // from a bounded run
}

// Runner is where a run ran.
type Runner struct {
	OS    string   `json:"os"`
	Arch  string   `json:"arch"`
	Image *string  `json:"image"`
	Jobs  *float64 `json:"jobs"`
	CPUs  *float64 `json:"cpus"`
	CI    any      `json:"ci"`
	Name  any      `json:"name"`
}

// Scenario is one test of a run.
type Scenario struct {
	ID         string   `json:"id"`
	Group      string   `json:"group"`
	Phase      any      `json:"phase"`
	Outcome    string   `json:"outcome"`
	DurationMS *float64 `json:"duration_ms"`
	Note       any      `json:"note"`
}

// passed is a scenario that passed with a measured duration.
func (s Scenario) passed() bool { return s.Outcome == "PASS" && s.DurationMS != nil }

// Audit is the test-audit report (schemas/test-audit.json).
type Audit struct {
	Version     int         `json:"version"`
	GeneratedAt string      `json:"generated_at"`
	Mode        string      `json:"mode"`
	Commit      *string     `json:"commit"`
	Evidence    Evidence    `json:"evidence"`
	Suite       Suite       `json:"suite"`
	Candidates  []Candidate `json:"candidates"`
	Review      Review      `json:"review"`
	Findings    []Finding   `json:"findings"`
}

// Evidence is what the ranking rests on.
type Evidence struct {
	Status         string   `json:"status"`
	ReportsRead    int      `json:"reports_read"`
	ComparableRuns int      `json:"comparable_runs"`
	BoundedRuns    int      `json:"bounded_runs"`
	Baseline       *Where   `json:"baseline"`
	Current        *Where   `json:"current"`
	Gaps           []string `json:"gaps"`
}

// Where is a runner and the revision a run of it tested. Runs is set only for
// the current runner.
type Where struct {
	Groups []string `json:"groups"`
	OS     string   `json:"os"`
	Arch   string   `json:"arch"`
	Image  *string  `json:"image"`
	Commit *string  `json:"commit"`
	Runs   *int     `json:"runs,omitempty"`
}

// Suite is the whole suite's figures.
type Suite struct {
	Runs              int          `json:"runs"`
	MedianMS          *float64     `json:"median_ms"`
	LatestMS          *float64     `json:"latest_ms"`
	BaselineMS        *float64     `json:"baseline_ms"`
	RecentMS          *float64     `json:"recent_ms"`
	ScenariosLatest   int          `json:"scenarios_latest"`
	ScenariosBaseline *int         `json:"scenarios_baseline"`
	GrowthPct         *float64     `json:"growth_pct"`
	Concurrency       *Concurrency `json:"concurrency"`
}

// Concurrency is how busy the newest ranked run kept its jobs.
type Concurrency struct {
	Jobs          float64  `json:"jobs"`
	CPUs          *float64 `json:"cpus"`
	ElapsedMS     float64  `json:"elapsed_ms"`
	BusyMS        float64  `json:"busy_ms"`
	LongestMS     float64  `json:"longest_ms"`
	SerialMS      float64  `json:"serial_ms"`
	Overlap       float64  `json:"overlap"`
	FloorMS       float64  `json:"floor_ms"`
	TargetJobs    *float64 `json:"target_jobs"`
	TargetFloorMS *float64 `json:"target_floor_ms"`
}

// Candidate is one ranked candidate for the review.
type Candidate struct {
	Key        string   `json:"key"`
	ID         string   `json:"id"`
	Rank       int      `json:"rank"`
	Signals    []string `json:"signals"`
	MedianMS   *float64 `json:"median_ms"`
	LatestMS   *float64 `json:"latest_ms"`
	BaselineMS *float64 `json:"baseline_ms"`
	RecentMS   *float64 `json:"recent_ms"`
	GrowthPct  *float64 `json:"growth_pct"`
	SharePct   *float64 `json:"share_pct"`
	Runs       int      `json:"runs"`
	Reason     string   `json:"reason"`
}

// Review is the state of the review of the candidates.
type Review struct {
	Status    string   `json:"status"`
	Reason    *string  `json:"reason"`
	Inspected []string `json:"inspected"`
	Limit     int      `json:"limit"`
}

// Finding is the review's finding on one inspected candidate.
type Finding struct {
	Key            string  `json:"key"`
	Actionable     bool    `json:"actionable"`
	Effort         *string `json:"effort"`
	TimingEvidence string  `json:"timing_evidence"`
	Simplification string  `json:"simplification"`
	Preserve       string  `json:"preserve"`
	Verify         string  `json:"verify"`
}

// Options are rank's settings. DefaultOptions has the default of each.
type Options struct {
	Mode        string    // interactive or scheduled
	MinRuns     int       // comparable runs needed for trends
	MaxRuns     int       // newest comparable runs used
	Top         int       // slowest scenarios considered
	ReviewLimit int       // top-ranked candidates a review may inspect
	Bounded     string    // the folder of a bounded run's reports, or ""
	Now         time.Time // the report's time; zero is now
}

// DefaultOptions are rank's defaults, which a caller changes one by one.
func DefaultOptions() Options {
	return Options{Mode: "interactive", MinRuns: 4, MaxRuns: 20, Top: 5, ReviewLimit: 5}
}

// UsageError is a refused argument.
type UsageError struct{ Message string }

func (e *UsageError) Error() string { return e.Message }

// Rank reads the timing reports in paths (files, or folders searched for
// *.json) and returns the draft report: the ranked candidates, no findings and
// a pending review.
//
// It keeps the successful complete runs whose groups and runner (os, arch,
// image, jobs) match the newest retained one (else the newest bounded one),
// the last MaxRuns of them: the comparison behind regressions and suite
// growth. A bounded run on that runner joins it. Bounded runs on another
// runner never displace it: they rank the slow tests on the current runner,
// reported as Evidence.Current.
//
// Signals: slow, a top-Top scenario by median with a median of at least 1 s;
// regression, a recent median at least 25% and 500 ms above the older half's;
// suite-growth, the suite median at least 15% and 2 s above the older half's.
// Runner signals, from the newest ranked run: the floor at k jobs is the
// serial time (every group but real and simulated, which alone run
// concurrently) plus the larger of the longest parallel scenario and the
// parallel scenario time divided by k. idle-jobs: the run took at least 25%
// and 2 s more than the floor at its jobs; more-jobs: the floor at the target
// jobs (the CPU count when above the jobs, else twice the jobs when it is
// unknown) is at least 25% and 2 s below it. The runner candidate ranks first:
// a setting is the cheapest change.
func Rank(paths []string, o Options) (*Audit, error) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	switch {
	case o.Mode != "interactive" && o.Mode != "scheduled":
		return nil, &UsageError{"rank: --mode is interactive or scheduled"}
	case o.Top < 0 || o.ReviewLimit < 0:
		return nil, &UsageError{"rank: --top and --review-limit must not be negative"}
	case o.MaxRuns < 1 || o.MinRuns < 2:
		return nil, &UsageError{"rank: --max-runs must be at least 1 and --min-runs at least 2"}
	}
	var files []string
	for _, p := range paths {
		info, err := os.Stat(p)
		switch {
		case err == nil && info.IsDir():
			found, err := jsonFiles(p)
			if err != nil {
				return nil, err
			}
			files = append(files, found...)
		case err == nil && info.Mode().IsRegular():
			files = append(files, p)
		default:
			return nil, &UsageError{"rank: no such report or directory: " + p}
		}
	}
	var bounded []string
	if o.Bounded != "" {
		info, err := os.Stat(o.Bounded)
		if err != nil || !info.IsDir() {
			return nil, &UsageError{"rank: --bounded needs a directory"}
		}
		if bounded, err = jsonFiles(o.Bounded); err != nil {
			return nil, err
		}
	}
	var all []*Run
	skipped := 0
	for _, set := range []struct {
		files []string
		fresh bool
	}{{files, false}, {bounded, true}} {
		for _, f := range sortedUnique(set.files) {
			if r := readRun(f); r != nil {
				r.fresh = set.fresh
				all = append(all, r)
			} else {
				skipped++
			}
		}
	}
	return rank(all, skipped, o), nil
}

// jsonFiles lists the regular files named *.json under dir, as find -type f
// does: links are not followed.
func jsonFiles(dir string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && strings.HasSuffix(d.Name(), ".json") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("rank: read %s: %w", dir, err)
	}
	return out, nil
}

func sortedUnique(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}

// readRun reads one version 1 timing report, or returns nil for a file that
// is not one.
func readRun(file string) *Run {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return nil
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil // more than one document
	}
	var r Run
	if err := json.Unmarshal(data, &r); err != nil {
		return nil
	}
	if v, ok := r.Version.(float64); !ok || v != 1 {
		return nil
	}
	if s := bytes.TrimSpace(raw["scenarios"]); len(s) == 0 || s[0] != '[' {
		return nil
	}
	return &r
}

// config is what makes two runs comparable: their groups and runner. A
// missing groups list differs from an empty one, as in the reports.
type config struct {
	groups   []string
	os, arch string
	image    *string
	jobs     float64
}

func (r *Run) config() config {
	jobs := 1.0
	if r.Runner.Jobs != nil {
		jobs = *r.Runner.Jobs
	}
	return config{groups: r.Groups, os: r.Runner.OS, arch: r.Runner.Arch, image: r.Runner.Image, jobs: jobs}
}

func (c config) equal(d config) bool { return reflect.DeepEqual(c, d) }

// where is the runner of c, at the revision run b tested.
func (c config) where(b *Run) *Where {
	return &Where{Groups: c.groups, OS: c.os, Arch: c.arch, Image: c.image, Commit: b.Commit}
}

// good is a complete run that finished and failed no scenario.
func (r *Run) good() bool {
	if r.Complete != true || r.ElapsedMS == nil {
		return false
	}
	for _, s := range r.Scenarios {
		if s.Outcome == "FAIL" {
			return false
		}
	}
	return true
}

func commitOrEmpty(c *string) string {
	if c == nil {
		return ""
	}
	return *c
}

// median is the middle value, or the floor of the mean of the middle two;
// nil for no values.
func median(v []float64) *float64 {
	if len(v) == 0 {
		return nil
	}
	v = slices.Clone(v)
	slices.Sort(v)
	n := len(v)
	if n%2 == 1 {
		return ptr(v[(n-1)/2])
	}
	return ptr(math.Floor((v[n/2-1] + v[n/2]) / 2))
}

// pct is how much a is above b, in percent to one decimal.
func pct(a, b *float64) *float64 {
	if a == nil || b == nil || *b == 0 {
		return nil
	}
	return ptr(math.Round((*a-*b)*1000 / *b) / 10)
}

// secs is a duration in milliseconds as seconds to one decimal.
func secs(ms *float64) string {
	if ms == nil {
		return "-"
	}
	return num(math.Round(*ms/100)/10) + "s"
}

// num prints a number as jq does.
func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// numOrNull prints a number, or null.
func numOrNull(v *float64) string {
	if v == nil {
		return "null"
	}
	return num(*v)
}

func ptr[T any](v T) *T { return &v }

// durations are the durations of the passing runs of scenario id in runs.
func durations(runs []*Run, id string) []float64 {
	var out []float64
	for _, r := range runs {
		for _, s := range r.Scenarios {
			if s.ID == id && s.passed() {
				out = append(out, *s.DurationMS)
			}
		}
	}
	return out
}

// newest are the last MaxRuns of runs with config c.
func newest(runs []*Run, c config, maxRuns int) []*Run {
	var out []*Run
	for _, r := range runs {
		if r.config().equal(c) {
			out = append(out, r)
		}
	}
	if len(out) > maxRuns {
		out = out[len(out)-maxRuns:]
	}
	return out
}

func last(runs []*Run) *Run {
	if len(runs) == 0 {
		return nil
	}
	return runs[len(runs)-1]
}

func elapsed(runs []*Run) []float64 {
	out := make([]float64, 0, len(runs))
	for _, r := range runs {
		out = append(out, *r.ElapsedMS)
	}
	return out
}

func freshOnly(runs []*Run, fresh bool) []*Run {
	var out []*Run
	for _, r := range runs {
		if r.fresh == fresh {
			out = append(out, r)
		}
	}
	return out
}

// floorAt is the time parallel work b, whose longest scenario takes l, needs
// at k jobs.
func floorAt(b, l, k float64) float64 { return max(l, math.Ceil(b/k)) }

func rank(all []*Run, skipped int, o Options) *Audit {
	var good []*Run
	for _, r := range all {
		if r.good() {
			good = append(good, r)
		}
	}
	slices.SortStableFunc(good, func(a, b *Run) int {
		if c := strings.Compare(a.Timestamp, b.Timestamp); c != 0 {
			return c
		}
		return strings.Compare(commitOrEmpty(a.Commit), commitOrEmpty(b.Commit))
	})
	ref := last(freshOnly(good, false))
	if ref == nil {
		ref = last(good)
	}
	var runs []*Run
	if ref != nil {
		runs = newest(good, ref.config(), o.MaxRuns)
	}
	var cur []*Run
	if fref := last(freshOnly(good, true)); fref != nil && !fref.config().equal(ref.config()) {
		cur = newest(freshOnly(good, true), fref.config(), o.MaxRuns)
	}
	rk := runs
	if cur != nil {
		rk = cur
	}
	rref := last(rk)
	rkSuite := median(elapsed(rk))
	conc := concurrency(rref)

	lastRun := last(runs)
	n := len(runs)
	trend := n >= o.MinRuns
	h := n / 2
	older, recent := runs[:h], runs[n-h:]
	s := Suite{Runs: n, MedianMS: median(elapsed(runs)), ScenariosLatest: ran(lastRun), Concurrency: conc}
	if lastRun != nil {
		s.LatestMS = lastRun.ElapsedMS
	}
	if trend {
		s.BaselineMS, s.RecentMS = median(elapsed(older)), median(elapsed(recent))
	}
	if n > 0 {
		s.ScenariosBaseline = ptr(ran(runs[0]))
	}
	s.GrowthPct = pct(s.RecentMS, s.BaselineMS)

	// The scenarios that passed in the newest ranked run or the reference.
	var ids []string
	for _, r := range []*Run{rref, ref} {
		if r == nil {
			continue
		}
		for _, sc := range r.Scenarios {
			if sc.passed() {
				ids = append(ids, sc.ID)
			}
		}
	}
	ids = sortedUnique(ids)
	stats := make([]Candidate, 0, len(ids))
	for _, id := range ids {
		d := durations(rk, id)
		c := Candidate{ID: id, MedianMS: median(d), Runs: len(d)}
		if rref != nil {
			for _, sc := range rref.Scenarios {
				if sc.ID == id {
					c.LatestMS = sc.DurationMS
					break
				}
			}
		}
		if trend {
			c.BaselineMS, c.RecentMS = median(durations(older, id)), median(durations(recent, id))
		}
		c.GrowthPct = pct(c.RecentMS, c.BaselineMS)
		if rkSuite != nil && *rkSuite > 0 && c.MedianMS != nil {
			c.SharePct = ptr(math.Round(*c.MedianMS*1000 / *rkSuite) / 10)
		}
		stats = append(stats, c)
	}

	// The slowest scenarios that still pass in the newest ranked run.
	var live []string
	if rref != nil {
		for _, sc := range rref.Scenarios {
			if sc.passed() {
				live = append(live, sc.ID)
			}
		}
	}
	var bySpeed []Candidate
	for _, c := range stats {
		if c.MedianMS != nil && slices.Contains(live, c.ID) {
			bySpeed = append(bySpeed, c)
		}
	}
	slices.SortStableFunc(bySpeed, func(a, b Candidate) int {
		if *a.MedianMS != *b.MedianMS {
			if *a.MedianMS > *b.MedianMS {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	var slow []string
	for _, c := range bySpeed[:min(o.Top, len(bySpeed))] {
		if *c.MedianMS >= 1000 {
			slow = append(slow, c.ID)
		}
	}

	var candidates []Candidate
	if rsig := runnerSignals(conc); len(rsig) > 0 {
		candidates = append(candidates, Candidate{Key: "runner", ID: "runner", Signals: rsig, MedianMS: rkSuite,
			LatestMS: ptr(conc.ElapsedMS), SharePct: ptr(100.0), Runs: len(rk), Reason: runnerReason(conc, rsig)})
	}
	if trend && s.GrowthPct != nil && *s.GrowthPct >= 15 && *s.RecentMS-*s.BaselineMS >= 2000 {
		candidates = append(candidates, Candidate{Key: "suite", ID: "suite", Signals: []string{"suite-growth"},
			MedianMS: s.MedianMS, LatestMS: s.LatestMS, BaselineMS: s.BaselineMS, RecentMS: s.RecentMS,
			GrowthPct: s.GrowthPct, SharePct: ptr(100.0), Runs: n,
			Reason: fmt.Sprintf("suite median %s -> %s (+%s%%); executed scenarios %d -> %d",
				secs(s.BaselineMS), secs(s.RecentMS), num(*s.GrowthPct), *s.ScenariosBaseline, s.ScenariosLatest)})
	}
	var scenarios []Candidate
	for _, c := range stats {
		var reasons []string
		if slices.Contains(slow, c.ID) {
			c.Signals = append(c.Signals, "slow")
			reasons = append(reasons, fmt.Sprintf("median %s over %d runs, %s%% of the suite", secs(c.MedianMS), c.Runs, numOrNull(c.SharePct)))
		}
		if c.GrowthPct != nil && *c.GrowthPct >= 25 && *c.RecentMS-*c.BaselineMS >= 500 {
			c.Signals = append(c.Signals, "regression")
			reasons = append(reasons, fmt.Sprintf("%s -> %s (+%s%%)", secs(c.BaselineMS), secs(c.RecentMS), num(*c.GrowthPct)))
		}
		if len(c.Signals) == 0 {
			continue
		}
		c.Key, c.Reason = "scenario:"+c.ID, strings.Join(reasons, "; ")
		scenarios = append(scenarios, c)
	}
	slices.SortStableFunc(scenarios, func(a, b Candidate) int {
		if len(a.Signals) != len(b.Signals) {
			return len(b.Signals) - len(a.Signals)
		}
		am, bm := orZero(a.MedianMS), orZero(b.MedianMS)
		if am != bm {
			if am > bm {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	candidates = append(candidates, scenarios...)
	for i := range candidates {
		candidates[i].Rank = i + 1
	}

	ev := Evidence{Status: "insufficient", ReportsRead: len(all), ComparableRuns: n, BoundedRuns: len(freshOnly(all, true))}
	if trend {
		ev.Status = "sufficient"
	}
	if ref != nil {
		ev.Baseline = ref.config().where(lastRun)
	}
	if cur != nil {
		ev.Current = rref.config().where(rref)
		ev.Current.Runs = ptr(len(cur))
	}
	ev.Gaps = gaps(skipped, all, runs, cur, ref, rref, n, trend, o)

	var commit *string
	if rref != nil {
		commit = rref.Commit
	}
	if candidates == nil {
		candidates = []Candidate{}
	}
	return &Audit{
		Version: 1, GeneratedAt: o.Now.UTC().Format(time.RFC3339), Mode: o.Mode, Commit: commit,
		Evidence: ev, Suite: s, Candidates: candidates,
		Review:   Review{Status: "not_run", Reason: ptr("review pending"), Inspected: []string{}, Limit: min(o.ReviewLimit, len(candidates))},
		Findings: []Finding{},
	}
}

func orZero(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

// ran counts the scenarios run r ran; 0 for no run.
func ran(r *Run) int {
	if r == nil {
		return 0
	}
	n := 0
	for _, s := range r.Scenarios {
		if s.Outcome != "NOT_RUN" {
			n++
		}
	}
	return n
}

// concurrency is how busy run r kept its jobs, or nil without a run or an
// elapsed time.
func concurrency(r *Run) *Concurrency {
	if r == nil || *r.ElapsedMS <= 0 {
		return nil
	}
	var all, parallel, longest float64
	for _, s := range r.Scenarios {
		if s.Outcome == "NOT_RUN" || s.DurationMS == nil {
			continue
		}
		all += *s.DurationMS
		if s.Group == "real" || s.Group == "simulated" {
			parallel += *s.DurationMS
			longest = max(longest, *s.DurationMS)
		}
	}
	jobs := 1.0
	if r.Runner.Jobs != nil {
		jobs = *r.Runner.Jobs
	}
	serial := all - parallel
	c := &Concurrency{Jobs: jobs, CPUs: r.Runner.CPUs, ElapsedMS: *r.ElapsedMS, BusyMS: all, LongestMS: longest, SerialMS: serial,
		Overlap: math.Round(all*10 / *r.ElapsedMS) / 10, FloorMS: serial + floorAt(parallel, longest, jobs)}
	switch {
	case r.Runner.CPUs == nil:
		c.TargetJobs = ptr(2 * jobs)
	case *r.Runner.CPUs > jobs:
		c.TargetJobs = ptr(*r.Runner.CPUs)
	}
	if c.TargetJobs != nil {
		c.TargetFloorMS = ptr(serial + floorAt(parallel, longest, *c.TargetJobs))
	}
	return c
}

// runnerSignals are idle-jobs and more-jobs, as c raises them.
func runnerSignals(c *Concurrency) []string {
	if c == nil {
		return nil
	}
	var out []string
	if c.Jobs > 1 && c.ElapsedMS-c.FloorMS >= max(2000, c.ElapsedMS/4) {
		out = append(out, "idle-jobs")
	}
	if c.TargetJobs != nil && c.FloorMS-*c.TargetFloorMS >= max(2000, c.FloorMS/4) {
		out = append(out, "more-jobs")
	}
	return out
}

func runnerReason(c *Concurrency, signals []string) string {
	first := fmt.Sprintf("average concurrency %s of %s job(s): %s of scenario time in %s, longest parallel scenario %s",
		num(c.Overlap), num(c.Jobs), secs(&c.BusyMS), secs(&c.ElapsedMS), secs(&c.LongestMS))
	if c.SerialMS > 0 {
		first += fmt.Sprintf(", %s serial", secs(&c.SerialMS))
	}
	out := []string{first}
	if slices.Contains(signals, "idle-jobs") {
		out = append(out, "with no idle job the run takes "+secs(&c.FloorMS))
	}
	if slices.Contains(signals, "more-jobs") {
		cpus := "CPU count unknown"
		if c.CPUs != nil {
			cpus = num(*c.CPUs) + " CPUs"
		}
		out = append(out, fmt.Sprintf("at %s jobs (%s) the floor drops from %s to %s", num(*c.TargetJobs), cpus, secs(&c.FloorMS), secs(c.TargetFloorMS)))
	}
	return strings.Join(out, "; ")
}

func imageOr(r *Run) string {
	if r == nil || r.Runner.Image == nil {
		return "unknown image"
	}
	return *r.Runner.Image
}

func gaps(skipped int, all, runs, cur []*Run, ref, rref *Run, n int, trend bool, o Options) []string {
	out := []string{}
	if skipped > 0 {
		out = append(out, fmt.Sprintf("%d file(s) were not version 1 timing reports and were ignored", skipped))
	}
	if cur != nil {
		out = append(out, fmt.Sprintf("slow tests are ranked on the current runner (%s, %d bounded run(s)); regressions and suite growth use the retained history (%s)",
			imageOr(rref), len(cur), imageOr(ref)))
	}
	if x := len(all) - n - len(cur); x > 0 {
		out = append(out, fmt.Sprintf("%d report(s) were failed, incomplete, beyond the newest %d, or from another runner or group selection", x, o.MaxRuns))
	}
	dirty := 0
	for _, r := range runs {
		if r.Dirty == true {
			dirty++
		}
	}
	if dirty > 0 {
		out = append(out, fmt.Sprintf("%d comparable run(s) came from a worktree with uncommitted changes", dirty))
	}
	switch {
	case n == 0:
		out = append(out, "no successful complete timing report: run a bounded test run, then audit again")
	case !trend:
		out = append(out, fmt.Sprintf("insufficient comparable history: only %d comparable run(s), %d needed: regressions and suite growth not assessed; medians may be noisy", n, o.MinRuns))
	}
	if rref != nil {
		unmeasured := 0
		for _, s := range rref.Scenarios {
			if s.Outcome == "PASS" && s.DurationMS == nil {
				unmeasured++
			}
		}
		if unmeasured > 0 {
			out = append(out, fmt.Sprintf("%d scenario(s) have no measured duration", unmeasured))
		}
	}
	return out
}
