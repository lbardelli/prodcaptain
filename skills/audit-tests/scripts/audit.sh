#!/bin/sh
# The deterministic half of the audit-tests skill. Every entry point (an
# interactive launch, a scheduled job) builds the same report with it:
#
#   audit.sh rank [options] <report.json|dir>...   > draft.json
#   audit.sh merge <draft.json> --review <review.json> | --not-run <reason> | --failed <reason>
#   audit.sh render <report.json>                  > report.md
#   audit.sh time [--timeout <s>] <out.json> <id>=<command>...
#
# rank reads timing reports in the version 1 format that tests/run.sh writes
# (FACTORY_TEST_REPORT) and `time` writes. It keeps the successful complete
# runs (also from a worktree with uncommitted changes, which it notes) whose
# groups and runner (os, arch, image, jobs) match the newest retained one (else the
# newest bounded one), the last --max-runs of them: the comparison behind
# regressions and suite growth. A bounded run on that runner joins it. Bounded
# runs on another runner never displace it: they rank the slow tests on the
# current runner, reported as evidence.current. It prints a draft report
# (schemas/test-audit.json) with ranked candidates, no findings and a pending
# review. Options:
#   --mode interactive|scheduled   (default interactive)
#   --min-runs N      comparable runs needed for trends (default 4)
#   --max-runs N      newest comparable runs used (default 20)
#   --top N           slowest scenarios considered (default 5)
#   --review-limit N  top-ranked candidates a review may inspect (default 5)
#   --bounded DIR     the reports of a bounded run (fresh runs on the current runner)
# Signals: `slow`, a top-N scenario by median with a median of at least 1s;
# `regression`, recent median at least 25% and 500 ms above the older half;
# `suite-growth`, suite median at least 15% and 2 s above the older half.
# Runner signals, from the newest ranked run (suite.concurrency): the floor at
# k jobs is the serial time (every group but real and simulated, which alone
# run concurrently, so a `time` report is all serial) plus max(longest parallel
# scenario, sum of parallel scenario times / k). `idle-jobs`, the
# elapsed time is at least 25% and 2 s above the floor at the run's jobs;
# `more-jobs`, the floor at the target jobs (runner.cpus when above jobs, else
# twice the jobs when cpus is unknown) is at least 25% and 2 s below it. The
# runner candidate ranks first: a setting is the cheapest change.
#
# merge adds the review's {inspected, findings} and checks the result with
# schemas/validate/test-audit.jq, or records why the review did not run or
# failed. `time` runs each configured command once, timed, and writes a
# version 1 report with one record per command (a bounded run for projects
# without a per-test timing report).
set -eu
here=$(cd "$(dirname "$0")" && pwd -P)
root=${FACTORY_ROOT:-$(cd "$here/../../.." && pwd -P)}
schema="$root/schemas/test-audit.json"
predicate="$root/schemas/validate/test-audit.jq"

die() { echo "audit.sh: $*" >&2; exit 1; }
int() { case $2 in '' | *[!0-9]*) die "$1 needs a whole number, got '$2'" ;; esac; }

# Milliseconds since the epoch, or nothing when no clock gives them.
now_ms() {
  ms=$(date +%s%3N 2>/dev/null)
  case $ms in *[!0-9]* | "") ms=$(perl -MTime::HiRes=time -e 'printf "%d\n", time * 1000' 2>/dev/null) ;; esac
  case $ms in *[!0-9]* | "") ;; *) echo "$ms" ;; esac
}

# The online CPU count, or nothing when unknown.
cpus() { n=$(getconf _NPROCESSORS_ONLN 2>/dev/null) || n=; case $n in '' | *[!0-9]*) ;; *) echo "$n" ;; esac; }

rank() {
  mode=interactive min=4 max=20 top=5 limit=5 bdir=
  while [ $# -gt 0 ]; do
    case $1 in
      --mode) mode=${2:-}; shift 2 ;;
      --min-runs) int "$1" "${2:-}"; min=$2; shift 2 ;;
      --max-runs) int "$1" "${2:-}"; max=$2; shift 2 ;;
      --top) int "$1" "${2:-}"; top=$2; shift 2 ;;
      --review-limit) int "$1" "${2:-}"; limit=$2; shift 2 ;;
      --bounded) [ -d "${2:-}" ] || die "rank: --bounded needs a directory"; bdir=$2; shift 2 ;;
      --) shift; break ;;
      -*) die "rank: unknown option $1" ;;
      *) break ;;
    esac
  done
  case $mode in interactive | scheduled) ;; *) die "rank: --mode is interactive or scheduled" ;; esac
  [ "$max" -ge 1 ] && [ "$min" -ge 2 ] || die "rank: --max-runs must be at least 1 and --min-runs at least 2"
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/audit-rank.XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  : >"$tmp/files"
  for a in "$@"; do
    if [ -d "$a" ]; then find "$a" -type f -name '*.json' >>"$tmp/files"
    elif [ -f "$a" ]; then printf '%s\n' "$a" >>"$tmp/files"
    else die "rank: no such report or directory: $a"
    fi
  done
  : >"$tmp/bfiles"
  [ -z "$bdir" ] || find "$bdir" -type f -name '*.json' >"$tmp/bfiles"
  : >"$tmp/reports"
  skipped=0
  read_reports() { # <file list> <fresh>
    sort -u "$1" >"$tmp/sorted"
    while IFS= read -r f; do
      r=$(jq -c --argjson fresh "$2" 'select(type == "object" and .version == 1 and (.scenarios | type) == "array")
        | ._fresh = $fresh' "$f" 2>/dev/null) &&
        [ -n "$r" ] && printf '%s\n' "$r" >>"$tmp/reports" || skipped=$((skipped + 1))
    done <"$tmp/sorted"
  }
  read_reports "$tmp/files" false
  read_reports "$tmp/bfiles" true
  jq -s --arg mode "$mode" --argjson min "$min" --argjson max "$max" --argjson top "$top" \
    --argjson limit "$limit" --argjson skipped "$skipped" '
    def median: sort | length as $n
      | if $n == 0 then null elif $n % 2 == 1 then .[($n - 1) / 2]
        else (.[$n / 2 - 1] + .[$n / 2]) / 2 | floor end;
    def pct($a; $b): if $a == null or $b == null or $b == 0 then null
      else (($a - $b) * 1000 / $b | round) / 10 end;
    def secs: if . == null then "-" else "\(. / 100 | round / 10)s" end;
    def floor_at($b; $l; $k): [$l, ($b / $k | ceil)] | max;
    def config: {groups, os: .runner.os, arch: .runner.arch, image: .runner.image, jobs: (.runner.jobs // 1)};
    def good: .complete == true and (.elapsed_ms | type) == "number"
      and all(.scenarios[]; .outcome != "FAIL");
    def durs($rs; $id): [$rs[] | .scenarios[]
      | select(.id == $id and .outcome == "PASS" and (.duration_ms | type) == "number") | .duration_ms];

    def where($b): {groups, os, arch, image} + {commit: ($b.commit // null)};
    def newest($rs; $c): $rs | map(select(config == $c)) | .[-$max:];

    . as $all
    | (map(select(good)) | sort_by(.timestamp, .commit // "")) as $good
    | ($good | map(select(._fresh | not)) | last // ($good | last)) as $ref
    | (if $ref == null then [] else newest($good; $ref | config) end) as $runs
    | ($good | map(select(._fresh)) | last) as $fref
    | (if $fref == null or ($fref | config) == ($ref | config) then null
       else newest($good | map(select(._fresh)); $fref | config) end) as $cur
    | ($cur // $runs) as $rk
    | ($rk | last) as $rref
    | ($rk | map(.elapsed_ms) | median) as $rksuite
    | ($rref | if . == null or .elapsed_ms <= 0 then null else
        [.scenarios[] | select(.outcome != "NOT_RUN" and (.duration_ms | type) == "number")] as $ran
        | [$ran[] | select(.group | IN("real", "simulated")) | .duration_ms] as $d
        | ([$ran[].duration_ms] | add // 0) as $all_ms
        | (.runner.jobs // 1) as $j | (.runner.cpus // null) as $c
        | ($d | add // 0) as $b | ($d | max // 0) as $l | ($all_ms - $b) as $s
        | (if $c == null then 2 * $j elif $c > $j then $c else null end) as $t
        | {jobs: $j, cpus: $c, elapsed_ms, busy_ms: $all_ms, longest_ms: $l, serial_ms: $s,
           overlap: (($all_ms * 10 / .elapsed_ms | round) / 10), floor_ms: ($s + floor_at($b; $l; $j)),
           target_jobs: $t, target_floor_ms: (if $t == null then null else $s + floor_at($b; $l; $t) end)} end) as $conc
    | ($runs | last) as $last
    | ($runs | length) as $n
    | ($n >= $min) as $trend
    | ($n / 2 | floor) as $h
    | $runs[:$h] as $older | $runs[$n - $h:] as $recent
    | ($runs | map(.elapsed_ms) | median) as $suite
    | {runs: $n, median_ms: $suite, latest_ms: ($last.elapsed_ms // null),
       baseline_ms: (if $trend then $older | map(.elapsed_ms) | median else null end),
       recent_ms: (if $trend then $recent | map(.elapsed_ms) | median else null end),
       scenarios_latest: ([$last.scenarios[]? | select(.outcome != "NOT_RUN")] | length),
       scenarios_baseline: (if $runs == [] then null
         else [$runs[0].scenarios[] | select(.outcome != "NOT_RUN")] | length end)}
    | .growth_pct = pct(.recent_ms; .baseline_ms)
    | .concurrency = $conc
    | . as $s
    | ([$rref, $ref] | map(.scenarios[]? | select(.outcome == "PASS" and (.duration_ms | type) == "number") | .id) | unique) as $ids
    | [$ids[] as $id
       | {id: $id, d: durs($rk; $id), latest_ms: (first($rref.scenarios[]? | select(.id == $id) | .duration_ms) // null),
          baseline_ms: (if $trend then durs($older; $id) | median else null end),
          recent_ms: (if $trend then durs($recent; $id) | median else null end)}
       | .median_ms = (.d | median) | .runs = (.d | length) | del(.d)
       | .growth_pct = pct(.recent_ms; .baseline_ms)
       | .share_pct = (if ($rksuite // 0) > 0 and .median_ms != null then (.median_ms * 1000 / $rksuite | round) / 10 else null end)]
    | ([$rref.scenarios[]? | select(.outcome == "PASS" and (.duration_ms | type) == "number") | .id]) as $live
    | (map(select(.median_ms != null and (.id | IN($live[])))) | sort_by(-.median_ms, .id) | .[:$top] | map(select(.median_ms >= 1000) | .id)) as $slow
    | ($conc | if . == null then [] else
        [if .jobs > 1 and (.elapsed_ms - .floor_ms) >= ([2000, .elapsed_ms / 4] | max) then "idle-jobs" else empty end,
         if .target_jobs != null and (.floor_ms - .target_floor_ms) >= ([2000, .floor_ms / 4] | max) then "more-jobs" else empty end]
      end) as $rsig
    | [ (if $rsig != [] then
          {key: "runner", id: "runner", signals: $rsig, median_ms: $rksuite, latest_ms: $conc.elapsed_ms,
           baseline_ms: null, recent_ms: null, growth_pct: null, share_pct: 100, runs: ($rk | length),
           reason: ([$conc | "average concurrency \(.overlap) of \(.jobs) job(s): \(.busy_ms | secs) of scenario time in \(.elapsed_ms | secs), longest parallel scenario \(.longest_ms | secs)\(if .serial_ms > 0 then ", \(.serial_ms | secs) serial" else "" end)",
                     if $rsig | index("idle-jobs") then "with no idle job the run takes \(.floor_ms | secs)" else empty end,
                     if $rsig | index("more-jobs") then "at \(.target_jobs) jobs (\(if .cpus == null then "CPU count unknown" else "\(.cpus) CPUs" end)) the floor drops from \(.floor_ms | secs) to \(.target_floor_ms | secs)" else empty end]
                    | join("; "))}
        else empty end) ]
      + [ (if $trend and ($s.growth_pct // 0) >= 15 and ($s.recent_ms - $s.baseline_ms) >= 2000 then
          {key: "suite", id: "suite", signals: ["suite-growth"], median_ms: $s.median_ms,
           latest_ms: $s.latest_ms, baseline_ms: $s.baseline_ms, recent_ms: $s.recent_ms,
           growth_pct: $s.growth_pct, share_pct: 100, runs: $n,
           reason: "suite median \($s.baseline_ms | secs) -> \($s.recent_ms | secs) (+\($s.growth_pct)%); executed scenarios \($s.scenarios_baseline) -> \($s.scenarios_latest)"}
        else empty end) ]
      + ([.[]
          | .signals = ([if (.id | IN($slow[])) then "slow" else empty end]
              + [if .growth_pct != null and .growth_pct >= 25 and (.recent_ms - .baseline_ms) >= 500
                 then "regression" else empty end])
          | select(.signals != [])
          | . + {key: "scenario:\(.id)",
                 reason: ([if (.signals | index("slow")) then "median \(.median_ms | secs) over \(.runs) runs, \(.share_pct)% of the suite" else empty end,
                           if (.signals | index("regression")) then "\(.baseline_ms | secs) -> \(.recent_ms | secs) (+\(.growth_pct)%)" else empty end]
                          | join("; "))}]
         | sort_by(-(.signals | length), -(.median_ms // 0), .id))
    | to_entries | map(.value + {rank: (.key + 1)}
        | {key, id, rank, signals, median_ms, latest_ms, baseline_ms, recent_ms, growth_pct, share_pct, runs, reason}) as $candidates
    | {
        version: 1,
        generated_at: (now | todate),
        mode: $mode,
        commit: ($rref.commit // null),
        evidence: {
          status: (if $trend then "sufficient" else "insufficient" end),
          reports_read: ($all | length),
          comparable_runs: $n,
          bounded_runs: ([$all[] | select(._fresh)] | length),
          baseline: (if $ref == null then null else $ref | config | where($last) end),
          current: (if $cur == null then null else $rref | config | where($rref) + {runs: ($cur | length)} end),
          gaps: ([
            if $skipped > 0 then "\($skipped) file(s) were not version 1 timing reports and were ignored" else empty end,
            if $cur != null then "slow tests are ranked on the current runner (\($rref.runner.image // "unknown image"), \($cur | length) bounded run(s)); regressions and suite growth use the retained history (\($ref.runner.image // "unknown image"))" else empty end,
            (($all | length) - $n - ($cur // [] | length)) as $x
              | if $x > 0 then "\($x) report(s) were failed, incomplete, beyond the newest \($max), or from another runner or group selection" else empty end,
            ([$runs[] | select(.dirty == true)] | length) as $d
              | if $d > 0 then "\($d) comparable run(s) came from a worktree with uncommitted changes" else empty end,
            if $n == 0 then "no successful complete timing report: run a bounded test run, then audit again"
            elif $trend | not then "insufficient comparable history: only \($n) comparable run(s), \($min) needed: regressions and suite growth not assessed; medians may be noisy"
            else empty end,
            ([$rref.scenarios[]? | select(.outcome == "PASS" and .duration_ms == null)] | length) as $u
              | if $u > 0 then "\($u) scenario(s) have no measured duration" else empty end
          ])
        },
        suite: $s,
        candidates: $candidates,
        review: {status: "not_run", reason: "review pending", inspected: [],
                 limit: ([$limit, ($candidates | length)] | min)},
        findings: []
      }' "$tmp/reports"
}

merge() {
  [ $# -eq 3 ] || die "usage: audit.sh merge <draft.json> --review <file> | --not-run <reason> | --failed <reason>"
  draft=$1
  [ -f "$draft" ] || die "merge: no draft $draft"
  case $2 in
    --review)
      [ -f "$3" ] || die "merge: no review $3"
      out=$(jq --slurpfile r "$3" '
        .review += {status: "done", reason: null, inspected: $r[0].inspected}
        | .findings = $r[0].findings' "$draft") || die "merge: unreadable review $3" ;;
    --not-run | --failed)
      st=not_run
      [ "$2" = --failed ] && st=failed
      out=$(jq --arg st "$st" --arg why "$3" '.review += {status: $st, reason: $why, inspected: []} | .findings = []' "$draft") ;;
    *) die "merge: unknown option $2" ;;
  esac
  printf '%s\n' "$out" | jq -e -f "$predicate" >/dev/null ||
    die "merge: the report fails schemas/validate/test-audit.jq"
  printf '%s\n' "$out"
}

render() {
  [ $# -eq 1 ] && [ -f "$1" ] || die "usage: audit.sh render <report.json>"
  jq -e -f "$predicate" "$1" >/dev/null || die "render: $1 fails schemas/validate/test-audit.jq"
  jq -r '
    def secs: if . == null then "-" else "\(. / 100 | round / 10)s" end;
    def or_dash: if . == null then "-" else tostring end;
    def pct: if . == null then "-" else "\(.)%" end;
    def cell: tostring | gsub("\\|"; "\\|") | gsub("\n"; " ");
    def at: "\(.os)/\(.arch)\(if .image then " \(.image)" else "" end) at \(.commit // "unknown" | .[:12]); groups: \(.groups | join(", "))";
    (.evidence.current != null) as $cur
    | "# Test audit, \(.generated_at[:10]) (\(.mode))",
    "",
    "- Commit: \(.commit // "unknown")",
    "- Evidence: **\(.evidence.status)**, \(.evidence.comparable_runs) comparable run(s) of \(.evidence.reports_read) report(s), \(.evidence.bounded_runs) from a bounded run",
    (.evidence.baseline | if . == null then "- Runner: none" else
      "- Runner\(if $cur then " (regressions, suite growth)" else "" end): \(at)" end),
    (.evidence.current | if . == null then empty else
      "- Current runner (slow tests, \(.runs) bounded run(s)): \(at)" end),
    "",
    "## Evidence gaps", "",
    (if .evidence.gaps == [] then "None." else .evidence.gaps[] | "- \(.)" end),
    "",
    "## Suite", "",
    (.suite | "- Median \(.median_ms | secs), latest \(.latest_ms | secs), older half \(.baseline_ms | secs) -> newer half \(.recent_ms | secs) (\(.growth_pct | pct))",
      "- Executed scenarios: \(.scenarios_baseline | or_dash) -> \(.scenarios_latest)",
      (.concurrency | if . == null then empty else
        "- Concurrency: \(.jobs) job(s)\(if .cpus then " on \(.cpus) CPUs" else "" end), \(.overlap) busy on average; floor \(.floor_ms | secs)\(if .target_jobs then ", \(.target_floor_ms | secs) at \(.target_jobs) jobs" else "" end)" end)),
    "",
    "## Candidates", "",
    (if .candidates == [] then "No candidates." else
      "| Rank | Key | Signals | Median | Latest | Older -> newer | Growth | Share | Runs |",
      "|---|---|---|---|---|---|---|---|---|",
      (.candidates[] | "| \(.rank) | `\(.key)` | \(.signals | join(", ")) | \(.median_ms | secs) | \(.latest_ms | secs) | \(.baseline_ms | secs) -> \(.recent_ms | secs) | \(.growth_pct | pct) | \(.share_pct | pct) | \(.runs) |")
    end),
    "",
    "## Review", "",
    "- Status: **\(.review.status)**\(if .review.reason then ", \(.review.reason)" else "" end)",
    "- Inspected (limit \(.review.limit)): \(if .review.inspected == [] then "none" else .review.inspected | map("`\(.)`") | join(", ") end)",
    "",
    "## Findings", "",
    (["config", "code", "refactor"] as $cost
     | [.findings[] | select(.actionable)] | sort_by(.effort as $e | $cost | index($e)) as $a
     | if $a == [] then "No actionable findings." else
         ($a[] | "### `\(.key)`", "",
           "- Effort: \(.effort)",
           "- Timing evidence: \(.timing_evidence | cell)",
           "- Simplification: \(.simplification | cell)",
           "- Behavior to preserve: \(.preserve | cell)",
           "- Verify before and after: \(.verify | cell)", "")
       end),
    ([.findings[] | select(.actionable | not)] | if . == [] then empty else
      "", "Inspected, not actionable:", (.[] | "- `\(.key)`: \(.simplification | cell)") end)
  ' "$1"
}

time_checks() {
  timeout=
  if [ "${1:-}" = --timeout ]; then int "$1" "${2:-}"; timeout=$2; shift 2; fi
  [ $# -ge 2 ] || die "usage: audit.sh time [--timeout <s>] <out.json> <id>=<command>..."
  out=$1; shift
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/audit-time.XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  : >"$tmp/records"
  stamp=$(date -u +%Y-%m-%dT%H:%M:%SZ) started=$(now_ms)
  for spec in "$@"; do
    id=${spec%%=*} cmd=${spec#*=}
    [ -n "$id" ] && [ "$id" != "$spec" ] && [ -n "$cmd" ] || die "time: '$spec' is not <id>=<command>"
    t0=$(now_ms) rc=0
    if [ -n "$timeout" ]; then
      # The check runs in its own process group, all of which a timeout stops.
      perl -e '$t = shift; defined($p = fork) or die "fork: $!\n";
        if (!$p) { setpgrp(0, 0); exec @ARGV or die "exec: $!\n" }
        setpgrp($p, $p);
        $SIG{ALRM} = sub { kill "TERM", -$p; select undef, undef, undef, 0.5; kill "KILL", -$p; exit 124 };
        alarm $t; waitpid $p, 0; exit($? & 127 ? 128 + ($? & 127) : $? >> 8)' \
        "$timeout" sh -c "$cmd" >"$tmp/log" 2>&1 || rc=$?
    else
      sh -c "$cmd" >"$tmp/log" 2>&1 || rc=$?
    fi
    t1=$(now_ms) ms=
    [ -n "$t0" ] && [ -n "$t1" ] && ms=$((t1 - t0))
    outcome=PASS note=
    [ "$rc" -eq 0 ] || { outcome=FAIL note="exit $rc"; }
    printf '%s\t%s\t%s\t%s\n' "$id" "$outcome" "$ms" "$note" >>"$tmp/records"
    echo "$outcome $id ${ms:--} ms${note:+ ($note)}" >&2
  done
  end=$(now_ms) elapsed=
  [ -n "$started" ] && [ -n "$end" ] && elapsed=$((end - started))
  commit=$(git rev-parse HEAD 2>/dev/null) || commit=
  dirty=false
  [ -z "$commit" ] || [ -z "$(git status --porcelain 2>/dev/null)" ] || dirty=true
  jq -R -n --arg commit "$commit" --argjson dirty "$dirty" --arg timestamp "$stamp" \
    --arg elapsed "$elapsed" --arg os "$(uname -s)" --arg arch "$(uname -m)" --arg cpus "$(cpus)" '
    def num: if . == "" then null else tonumber end;
    {version: 1, commit: ($commit | if . == "" then null else . end), dirty: $dirty,
     timestamp: $timestamp, groups: ["checks"],
     runner: {os: $os, arch: $arch, image: null, jobs: 1, cpus: ($cpus | if . == "" then null else tonumber end), ci: false, name: null},
     complete: true, elapsed_ms: ($elapsed | num),
     scenarios: [inputs | split("\t")
       | {id: .[0], group: "checks", phase: "-", outcome: .[1], duration_ms: (.[2] | num), note: .[3]}]}
  ' <"$tmp/records" >"$out.tmp" && mv "$out.tmp" "$out" || die "time: could not write $out"
}

cmd=${1:-}
[ $# -gt 0 ] && shift
case $cmd in
  rank) rank "$@" ;;
  merge) merge "$@" ;;
  render) render "$@" ;;
  time) time_checks "$@" ;;
  *) die "usage: audit.sh rank|merge|render|time ... (see the header)" ;;
esac
