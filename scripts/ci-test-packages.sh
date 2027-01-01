#!/usr/bin/env bash
# Partition the module's packages between ci.yml's three Go test jobs.
#
#   scripts/ci-test-packages.sh unit         every package EXCEPT internal/cli and the guards
#   scripts/ci-test-packages.sh cli          exactly internal/cli
#   scripts/ci-test-packages.sh guards       exactly the guards
#   scripts/ci-test-packages.sh unit cli     the union of the named sets (Windows runs this)
#   scripts/ci-test-packages.sh check        prove the three sets partition `go list ./...`
#   scripts/ci-test-packages.sh walkers      the packages whose tests walk the module's Go
#                                            files, found from their sources, each with the
#                                            -run pattern of its walking tests (walker_set)
#
#   scripts/ci-test-packages.sh short I N    the pull-request tier's package shard I of N (0-based)
#   scripts/ci-test-packages.sh unit-shard I N
#                                            main's full unit lane, shard I of N, balanced
#                                            by .github/full-test-timings.json
#                                            (scripts/ci-test-full-shard.sh runs it)
#
# Taskfile.yml's `task test` runs the same three sets with the same flags, so
# the local full tier and CI cannot disagree about what runs where.
#
# THE PULL-REQUEST TIER IS PARTITIONED DIFFERENTLY. A pull request runs the
# -short tier without -race (ci.yml's `test-short` matrix, driven by
# scripts/ci-test-shard.sh); the three sets above, under -race and in full
# mode, run on every push to main. Under -short the guards skip their whole-
# repo work and take seconds, and internal/cli's ~3,200 tests run in ~50s on a
# CI runner, so the PR tier needs neither set apart: it is every package, dealt
# round-robin in `go list` order onto `short I N`. What a shard spends is
# compile and link time, which a package boundary splits as well as anything
# finer would. internal/ciguard proves ci.yml's matrix names every index of
# its shard count, so no shard can drop out of the matrix with its packages.
# One guard runs whole there too: test-short runs internal/removalguard in full
# mode after the tier (~10s), because its scan was main's most frequent red.
#
# WHY THE GUARDS HAVE THEIR OWN JOB. internal/tierguard renders four whole forge
# projects, internal/removalguard regex-scans every file in the repository, and
# internal/deadcodeguard type-checks the whole program — every dependency
# included — once per target OS. They are the slowest and the largest packages
# in the suite. Run inside `go test -race ./...` they co-resided with a hundred
# other test binaries on one 16 GB runner, and the Test job was OOM-killed ("The
# runner has received a shutdown signal", exit 143): roughly one run in three
# for tierguard and removalguard until #304 moved them here, and most runs for
# deadcodeguard once its scan grew to three OS loads (#469; ~23 GB RSS under
# -race then, ~8 GiB today). In their own job their peak never meets the rest of
# the suite's — bounded by the job boundary, not by the luck of go test's package
# scheduling.
#
# WHY internal/cli HAS ITS OWN JOB. It is the largest test binary in the
# module, and the most-changed package. Under -race it alone took 665-692s of
# the Test job's 1215-1253s `go test` step, sharing the runner's four cores
# with every other package's compile and run. Split, each half gets a runner
# to itself and the two run side by side, so the unit lane's wall time is the
# slower half instead of both halves contending for one machine. Only the
# package itself moves: its subpackages (internal/cli/lint,
# internal/cli/scaffold, ...) are ordinary-sized and stay in `unit`.
#
# WHY THIS SCRIPT. A package list typed into several workflow steps can drift:
# add a guard to one list and forget another, and it runs twice or — worse —
# not at all while every job stays green. So the lists live HERE, once, and
# `check` fails the job unless unit ∪ cli ∪ guards == `go list ./...` and the
# three are pairwise disjoint. A build tag was rejected for the same reason
# e2e-suite.yml documents: tagged tests are invisible to golangci-lint and to
# every plain `go test ./...`, which is how 47 e2e tests once went unexecuted
# while CI stayed green. The guards stay ordinary tests; locally
# `go test ./...` still runs them.
set -euo pipefail

# The guard packages. Import paths, one per line.
guards=(
  github.com/reliant-labs/forge/internal/deadcodeguard
  github.com/reliant-labs/forge/internal/removalguard
  github.com/reliant-labs/forge/internal/tierguard
  github.com/reliant-labs/forge/internal/writeguard
)

# The package that gets a job of its own.
cli=(
  github.com/reliant-labs/forge/internal/cli
)

# `go list ./...` once per invocation: it is the slow part, and `check` needs
# it four times over.
all_cache=""
all() {
  [[ -n "$all_cache" ]] || all_cache=$(go list ./...)
  printf '%s\n' "$all_cache"
}
guard_set() { printf '%s\n' "${guards[@]}"; }
cli_set() { printf '%s\n' "${cli[@]}"; }
unit_set() { all | grep -vxF -f <(guard_set) -f <(cli_set); }

# walker_set: the packages whose tests walk the module's Go files, found from
# their sources, not listed, one per line: the import path, a tab, and the
# -run pattern of its walking tests (^(TestA|TestB)$; empty when a walking
# file declares no test, a helper the package's other tests call: then the
# whole package). A guard that reads every package (an inventory, a ban on a
# call) breaks from a package that neither is nor imports it, so a
# changed-packages selection never runs it; control-plane's PR check
# (scripts/pr/check.sh, guards-walkers) runs these on any Go change. A
# _test.go file walks when it lists files (filepath.WalkDir or Walk, `git
# ls-files`, or os.ReadDir with parser.ParseFile from "..") and filters on a
# Go suffix literal (".go", "_test.go", ".connect.go"; a fixture's name such
# as "main.go" is no filter): the scan of control-plane's tools/ci-affected
# and reliant's tools/test-affected. A test that walks a tree of its own (a
# fixture, a rendered project) opts out with ci-test-packages:not-a-tree-walker
# in a comment.
walker_set() {
  local list files=()
  list=$(go list -f '{{.ImportPath}}{{range .TestGoFiles}} {{$.Dir}}/{{.}}{{end}}{{range .XTestGoFiles}} {{$.Dir}}/{{.}}{{end}}' ./...) || {
    echo "ci-test-packages: go list failed; cannot find the walkers" >&2
    return 2
  }
  mapfile -t files < <(awk '{ for (i = 2; i <= NF; i++) print $i }' <<<"$list")
  # One awk over every test file, judged at the next file's first line and
  # at the end: "<file> <TestA> <TestB>..." per walking file. Then the second
  # joins them onto their packages.
  awk -v mark='ci-test-packages:not-a-tree-walker' '
    function judge() {
      if (f != "" && !opt && sfx && (walk || ls || (rd && pf && up))) print f tests
    }
    FNR == 1 { judge(); f = FILENAME; walk = ls = rd = pf = up = sfx = opt = 0; tests = "" }
    {
      if (index($0, "WalkDir(") || index($0, "filepath.Walk(")) walk = 1
      if (index($0, "\"ls-files\"")) ls = 1
      if (index($0, "os.ReadDir(")) rd = 1
      if (index($0, "parser.ParseFile(")) pf = 1
      if (index($0, "\"..\"")) up = 1
      if (index($0, mark)) opt = 1
      if ($0 ~ /"([._][A-Za-z0-9_.]*)?\.go"/) sfx = 1
      if ($0 ~ /^func Test[A-Za-z0-9_]*\(/ && $0 !~ /^func TestMain\(/) { n = $2; sub(/\(.*/, "", n); tests = tests " " n }
    }
    END { judge() }
  ' "${files[@]}" </dev/null |
    awk '
      NR == FNR { file[$1] = 1; t[$1] = ""; for (i = 2; i <= NF; i++) t[$1] = t[$1] (t[$1] == "" ? "" : "|") $i; next }
      {
        run = ""; whole = 0; hit = 0
        for (i = 2; i <= NF; i++) if ($i in file) { hit = 1; if (t[$i] == "") whole = 1; else run = run (run == "" ? "" : "|") t[$i] }
        if (hit) print $1 "\t" (whole ? "" : "^(" run ")$")
      }' - <(printf '%s\n' "$list") |
    sort
}

# short_set I N: every package, dealt round-robin.
short_set() {
  local i=$1 n=$2
  if ! [[ "$i" =~ ^[0-9]+$ && "$n" =~ ^[1-9][0-9]*$ ]] || ((i >= n)); then
    echo "usage: $0 short I N   (0 <= I < N)" >&2
    exit 2
  fi
  all | awk -v i="$i" -v n="$n" '(NR - 1) % n == i'
}

# unit_shard_set I N: the unit set split into N shards of about equal
# recorded duration (longest-processing-time first: each package, heaviest
# first, goes to the shard with the least time so far). Durations are the
# `go test -race` package times from a main run, in
# .github/full-test-timings.json; a package with no entry (new since the file
# was recorded) weighs the median. Ties break on the package path, so the
# split is deterministic and every shard computes the same one.
unit_shard_set() {
  local i=$1 n=$2 timings
  if ! [[ "$i" =~ ^[0-9]+$ && "$n" =~ ^[1-9][0-9]*$ ]] || ((i >= n)); then
    echo "usage: $0 unit-shard I N   (0 <= I < N)" >&2
    exit 2
  fi
  timings="$(dirname "$0")/../.github/full-test-timings.json"
  [[ -f "$timings" ]] || timings=/dev/null
  unit_set | jq -rRn --slurpfile t <(cat "$timings" 2>/dev/null || echo '{}') --argjson i "$i" --argjson n "$n" '
    ($t[0] // {}) as $w
    | [inputs | select(length > 0)] as $pkgs
    | ([$w[]] | sort) as $known
    | (if ($known | length) > 0 then $known[($known | length) / 2 | floor] else 1 end) as $median
    | [$pkgs[] | {p: ., s: ($w[.] // $median)}]
    | sort_by(-.s, .p)
    | reduce .[] as $x ({load: [range($n) | 0], of: {}};
        (.load | to_entries | min_by(.value) | .key) as $k
        | .load[$k] += $x.s
        | .of[$x.p] = $k)
    | .of | to_entries[] | select(.value == $i) | .key'
}

usage() {
  echo "usage: $0 unit|cli|guards [unit|cli|guards ...] | check | walkers | short I N | unit-shard I N" >&2
  exit 2
}

set_of() {
  case "$1" in
    unit) unit_set ;;
    cli) cli_set ;;
    guards) guard_set ;;
    *) usage ;;
  esac
}

case "${1:-}" in
  check)
    # Primed here, in this shell: every $(...) below is a subshell, and an
    # assignment inside one does not survive it.
    all_cache=$(go list ./...)
    all_pkgs=$(all | sort)
    status=0
    named=$(printf '%s\n%s\n' "$(guard_set)" "$(cli_set)" | sort)
    # Every named package must be real: a renamed or deleted one would
    # otherwise leave its job testing nothing and passing.
    missing=$(comm -13 <(printf '%s\n' "$all_pkgs") <(printf '%s\n' "$named"))
    if [[ -n "$missing" ]]; then
      echo "::error::package(s) named in scripts/ci-test-packages.sh are not in \`go list ./...\` — renamed or deleted?"
      printf '  %s\n' $missing
      status=1
    fi
    # Pairwise disjoint: a package in two sets runs in two jobs.
    dup=$(printf '%s\n%s\n%s\n' "$(unit_set)" "$(cli_set)" "$(guard_set)" | sort | uniq -d)
    if [[ -n "$dup" ]]; then
      echo "::error::package(s) in more than one job:"
      printf '  %s\n' $dup
      status=1
    fi
    union=$(printf '%s\n%s\n%s\n' "$(unit_set)" "$(cli_set)" "$(guard_set)" | sort -u)
    if [[ "$union" != "$all_pkgs" ]]; then
      echo "::error::the three jobs do not cover \`go list ./...\` exactly:"
      diff <(printf '%s\n' "$all_pkgs") <(printf '%s\n' "$union") || true
      status=1
    fi
    if [[ $status -eq 0 ]]; then
      n() { printf '%s\n' "$1" | grep -c .; }
      echo "partition ok: $(n "$(unit_set)") unit + $(n "$(cli_set)") cli + $(n "$(guard_set)") guard = $(n "$all_pkgs") packages"
    fi
    exit $status
    ;;
  walkers)
    [[ $# -eq 1 ]] || usage
    walker_set
    ;;
  short)
    [[ $# -eq 3 ]] || usage
    short_set "$2" "$3"
    ;;
  unit-shard)
    [[ $# -eq 3 ]] || usage
    unit_shard_set "$2" "$3"
    ;;
  "")
    usage
    ;;
  *)
    for s in "$@"; do set_of "$s"; done
    ;;
esac
