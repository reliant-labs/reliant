#!/usr/bin/env bash
# The full Linux suite, as one command: what forge main's gate (control-plane's
# main-gate workflow, on our own runners) runs on every push to main, and
# publishes as a note on refs/notes/ci-full.
#
#   scripts/gate.sh [test]   the test stage (`task gate`): every lane below,
#                            concurrently, one table
#   scripts/gate.sh lint     the lint stage (`task gate:lint`): main's Lint job
#                            (ci.yml `lint`), exactly, plus `forge lint`
#
# THE TOOLS. Before any lane, scripts/gate-tools.sh provisions what the lanes
# need at forge's own pins into GATE_TOOLS_BIN (default .forge/tools/bin,
# gitignored), which goes first on PATH: kcl, pre-commit, golangci-lint, buf,
# task, dlv and migrate (scripts/ci-tools.sh), forge built from this checkout,
# and its codegen tools. The host's own tools (node, pnpm, docker, k3d,
# kubectl, helm, ...) are checked up front. A missing host tool or a failed
# provisioning is UNPROVEN (2), never a FAIL: the commit is not to blame.
#
# THE TEST STAGE. Each lane is the command main's CI runs, with its flags:
#
#   unit-1..unit-2
#              the unit set (scripts/ci-test-packages.sh unit), -race, full mode,
#              in ci.yml `test`'s shards: scripts/ci-test-full-shard.sh unit I 2
#              (the KCL render tests of internal/templates and internal/codegen
#              run here, in full mode, so scripts/ci-render-tests.sh, the merge
#              tier's subset of them, would only run them twice)
#   cli-1..cli-4
#              internal/cli, -race, in ci.yml `test-cli`'s shards:
#              scripts/ci-test-full-shard.sh cli I 4. One unsharded run of it
#              outlasted a 45-minute timeout on one machine; each shard is a
#              lane of its own, so a red names its shard
#   Both with the script's per-test-binary timeout (30m), GO_TEST_VET=-vet=off
#   and GOFLAGS=-trimpath, as ci.yml runs them (the lint stage runs go vet). unit_shards and cli_shards
#   below are ci.yml's matrix sizes (internal/ciguard holds them equal).
#   guards     go test -p 1 -count=1 over the guards, no -race (ci.yml
#              `test-short-warm`'s guards step; it says why not -race)
#   e2e        the -tags e2e corpus, TestE2E* but TestE2ENightly* (e2e-suite.yml's
#              select: pr); the nightly ones and E2E Scaffold (scripts/ci-e2e-scaffold.sh)
#              run in nightly.yml, on Actions: no main-gate red in 30 days was theirs
#   integration-storage, integration-clickhouse, integration
#              ci.yml's integration selectors, coverage and environment
#              (scripts/ci-test-integration.sh)
#   coverage   after all lanes finish, enforce .github/coverage-floor with
#              complete profiles from this invocation only
#
# THE QUARANTINE. No lane runs a test ci/quarantine/ names: a quarantined test
# cannot turn main red. The stage asks scripts/ci-quarantine-skip.sh once
# (this checkout's forge, `forge test quarantine skip-regex go`; overdue
# entries included) and exports the answer as CI_QUARANTINE_SKIP, which every
# lane passes to go test as -skip: the shards and integration lanes through
# their scripts, guards and e2e here (e2e merges it with its own nightly
# -skip). The stage prints it, at the start and above the verdict, as
# `quarantined (go test -skip): ^(TestA|TestB)$`; nothing when the list is
# empty. CI_QUARANTINE_SKIP set by the caller (empty included) is used as is.
#
# The integration lanes start only once e2e has finished (owner, cp#4736):
# they bring up OpenBao, MinIO, ClickStack and PgBouncer containers, and e2e's
# k3d clusters must not share the docker engine with
# them. e2e ends well before the longest cli shard, so the wall time is the
# same.
#
# THE THREAD BUDGET. The lanes share one budget of threads: the Reliant daemon
# runs each command (the main gate's whole run among them) in a cgroup whose
# pids.max counts THREADS (reliant internal/proctree: 1024 + 64 per CPU, 4096
# on the 48-CPU gate host), and a Go process defaults to GOMAXPROCS = the CPU
# count, which is also go test's -p and -parallel. Twelve lanes that wide ran
# it out: in four main-gate runs on 2026-12-09 every lane's forks failed with
# EAGAIN (`fork/exec ...: resource temporarily unavailable`, node's
# uv_thread_create, postgres "could not fork"), and the daemon logged "a
# command was refused threads at a thread limit" with command_limit=4096
# (cp#4765). So before the lanes start, the gate reads its budget and gives
# every lane a GOMAXPROCS that fits its share: a lane at GOMAXPROCS g runs
# about g processes of up to g + K threads each, so lanes·g·(g + K) must fit
# in the budget less a reserve (an eighth, plus 64) for the gate's own bash,
# git and docker. Where that leaves a lane under GATE_MIN_GOMAXPROCS, fewer
# lanes run at once instead. The model and its numbers are control-plane's
# scripts/lib/thread-budget.sh, which sizes its ci:full the same way.
#
#   GATE_THREADS=N|off    the threads the stage may hold at once (default: the
#                         least pids.max - pids.current from the gate's cgroup
#                         to the root; none limited, or off: Go's defaults)
#   GATE_THREADS_PER_PROCESS=K   K above (default 24)
#   GATE_MIN_GOMAXPROCS=N        (default 4)
#   A GOMAXPROCS in the environment lower than the fit is kept. The report
#   says how many forks the kernel refused at the cgroup's limit while the
#   gate ran (pids.events), and the cgroup's peak (pids.peak).
#
# The Windows tier is not here: a Linux machine cannot run it. ci.yml's
# `windows` job runs it on GitHub Actions on every push to main.
#
# CI is set for every lane, as on a runner: a test that needs docker, a tool or
# an image fails rather than skipping green (testdocker.Unavailable,
# requireTool, requireDockerDaemon). The one exception is a missing docker in a
# Reliant gate (RELIANT_GATE=1): a gate has no docker engine, so those tests
# skip as "skip: docker unavailable (gate)" and the gate counts each skip in
# its verdict (RELIANT_GATE_DOCKER_SKIPS). Host-looking test output alone cannot
# establish that the lane failed ONLY on the host (see below).
#
# EXIT. 0 every lane passed; 1 a lane failed; 2 no lane failed but one could
# not prove anything (UNPROVEN: a tool could not be provisioned).
# Test output can mix host trouble with real assertion failures, so a failed
# command is conservatively FAIL regardless of host-looking text in its log.
#
#   GATE_LANES=unit,cli   run only those lanes (a lane left out is listed as
#                         NOT RUN, and the stage cannot pass: exit 2); `unit`
#                         and `cli` name all of their shards, cli-2 just one
#   GATE_JOBS=N           lanes at once (default: all of them, fewer when THE
#                         THREAD BUDGET cannot hold them)
#   GATE_LOG_DIR=dir      the lanes' logs (default: a fresh temp dir, printed)
#   GATE_TOOLS_BIN=dir    where the tools are provisioned (THE TOOLS)
#   GATE_FORGE_LINT=0     the lint stage skips its `forge lint` lane (forge's
#                         own lint over itself, which it asks every project to
#                         gate on; on by default). That lane alone is
#                         scripts/forge-lint.sh (`task lint:forge`)
#
# THE RECORD. Every lane is recorded as a lane of a `forge test` run, which
# control-plane's main gate uploads (`forge test report <run>... --upload`).
# An invocation's logs are $GATE_LOG_DIR/forge-gate.XXXXXX (printed), and its
# runs are each directory under its runs/ that holds a run.json:
#
#   test stage  runs/<lane>, one run per lane. The unit and cli shards and the
#               integration lanes record themselves into it with their test
#               results and coverage, as lane unit-race, cli-race or
#               integration* (scripts/ci-test-full-shard.sh,
#               ci-test-integration.sh), and each shard's work before its
#               tests' clock as lane compile; e2e and guards are recorded
#               into it as lane <lane> with their test results (go_lane), and
#               coverage as lane coverage.
#   lint stage  runs/lint, one run, with one lane per gate lane (golangci,
#               vet, vet_e2e, gofmt_clean, forge_lint).
#
# The test stage cannot be one run: its four cli shards are four lanes of one
# name, cli-race, which the coverage lane counts by name. e2e and guards run
# `go test -json` through `forge test capture`, as the shards do: each test's
# result and time (results.json), the log the text `go test` prints, and the
# quarantined tests skipped, as the shards skip them. The other lanes recorded
# here, not by their own script, are `forge test capture --format none`: the
# duration, CPU and exit status, no test results. The recorder is this
# checkout's forge (scripts/ci-forge.sh); one whose capture has no --format
# none records those lanes nowhere, and they run exactly as unrecorded. A
# record never changes a lane's exit status or the table, but for a
# quarantined test's (ci/quarantine/), as in the shards.
#
# Run it as one heavy command (`reliant forge slot run -- task gate`, or your
# harness's heavy flag); it takes 25-60 minutes. Never detach it.
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 2

mode=${1:-test}
case ${GATE_THREADS:-} in
  '' | off) ;;
  0 | *[!0-9]*) echo "error: GATE_THREADS must be a positive number of threads, or off" >&2; exit 2 ;;
esac

# Even a caller-supplied log directory may be reused (or shared by concurrent
# candidates). Receipts must belong only to this invocation.
log_root=${GATE_LOG_DIR:-${TMPDIR:-/tmp}}
mkdir -p "$log_root" || exit 2
logs=$(mktemp -d "$log_root/forge-gate.XXXXXX") || exit 2
started=$SECONDS

# provision: THE TOOLS above, for this stage; its exit code is the gate's when
# it fails (2, or 1 when forge itself does not build).
provision() {
  local bin=${GATE_TOOLS_BIN:-$PWD/.forge/tools/bin} rc=0
  mkdir -p "$bin" || exit 2
  scripts/gate-tools.sh "$mode" "$bin" >"$logs/tools.log" 2>&1 || rc=$?
  if ((rc != 0)); then
    cat "$logs/tools.log"
    exit "$rc"
  fi
  bin=$(cd "$bin" && pwd) || exit 2
  export PATH="$bin:$PATH"
  echo "tools: provisioned into $bin ($logs/tools.log)"
  find_recorder
  if [[ -z $recorder ]]; then
    echo "record: this checkout's forge has no \`test capture --format none\`: only the lanes whose scripts record themselves are recorded"
    return 0
  fi
  # The lint stage's lanes share one run: begun before they start, so no two
  # of them race to create it.
  if [[ $mode == lint ]]; then
    CI=true FORGE_TESTS=on FORGE_TEST_RUN=$(run_dir) "$recorder" test begin >>"$logs/tools.log" 2>&1
  fi
  echo "record: every lane is recorded under $logs/runs"
}

# pkgs <set>: scripts/ci-test-packages.sh's set, refusing an empty one (a lane
# with no packages would pass having run nothing).
pkgs() {
  local out
  out=$(scripts/ci-test-packages.sh "$1") || return 1
  [[ -n "$out" ]] || { echo "scripts/ci-test-packages.sh $1 is empty" >&2; return 1; }
  printf '%s\n' "$out"
}
# ci.yml's `test` and `test-cli` matrix sizes.
unit_shards=2
cli_shards=4
# ci.yml's workflow-level GOFLAGS, which its test jobs build under. The shards
# take it, not the -trimpath=false the other lanes do (below): internal/cli's
# merge-driver tests (TestEnsureGeneratedMergeDriver_*) expect a -trimpath
# test binary, as on Actions, and fail in one that knows its checkout.
ci_goflags=-trimpath
# The shards' hang detector, per test binary: twice ci.yml's 30m. On Actions
# each shard has a 4-core runner to itself (Test (internal/cli 3/4) took 1650s
# on main 46935703966); here nine lanes share one host with whatever else it
# runs, and cli-3 and cli-4 crossed 30m (1805s) at load ~270 without hanging.
# At 85c0b78c31a2 cli-4 then reached 60m (3611s) at load ~110-140 while cli-2
# took 2774s beside it: the detector fired on a slow shard, so it is 90m.
shard_timeout=90m
# shard LANE I N: shard I (0-based) of N of LANE, as ci.yml's matrix runs it.
shard() { GOFLAGS=$ci_goflags CI_TEST_TIMEOUT=$shard_timeout CI_TEST_JSON="$logs/$1-$(($2 + 1)).json" GO_TEST_VET=-vet=off scripts/ci-test-full-shard.sh "$1" "$2" "$3"; }
guards() { mapfile -t p < <(pkgs guards) && ((${#p[@]})) && go_lane guards '' -p 1 -count=1 -timeout 30m "${p[@]}"; }
# The e2e lane's hang detector. The whole corpus runs in one process here
# (Actions splits it across e2e-suite.yml's shards) beside every other lane,
# and at 41bb6b313ce1 it crossed 60m still making progress (its last
# subtests 1-43s old, none hung), so it gets the shards' headroom. The
# serial k3d ML corpus grew since (the Ray tests, 086c7a0fd and 8f25915f0):
# the lane took ~3700s at the last green, and at a4a87761d5a5 and
# caddad801a1f, with the cli shards near twice their usual time, it crossed
# 90m still making progress (its running subtests 4s-4m old, none hung).
e2e_timeout=120m
e2e() { go_lane e2e '^TestE2ENightly' -tags e2e -count=1 -timeout "$e2e_timeout" -run '^TestE2E' ./internal/cli/; }

# go_lane NAME SKIP ARGS...: `go test -skip SKIP ARGS` (no -skip when SKIP is
# empty) as lane NAME. With a recorder (THE RECORD) the run is a lane of test
# results, as the shards' are: the -json stream through `forge test capture`
# into NAME's run (results.json: each test's result and elapsed time), printed
# back as the text `go test` prints, so the log, its --- FAIL lines and the
# exit status read as unrecorded. go test keeps only its last -skip, so the
# quarantined tests join SKIP. The gate's e2e lane is its pole (25-93 minutes),
# and before this it recorded only its wall time.
go_lane() {
  local name=$1 skip=$2
  shift 2
  if [[ -n ${CI_QUARANTINE_SKIP:-} ]]; then
    skip=${skip:+$skip|}$CI_QUARANTINE_SKIP
  fi
  if [[ -z $recorder ]]; then
    go test ${skip:+-skip "$skip"} "$@"
    return
  fi
  "$recorder" test capture --run "$(run_dir "$name")" --lane "$name" -- \
    "$PWD/scripts/ci-go-test.sh" -json ${skip:+-skip "$skip"} "$@"
}


# cgroup_dirs: the gate's cgroup (v2) and each ancestor up to the root, one
# per line, its own first; nothing without cgroup v2. GATE_CGROUP_ROOT and
# GATE_PROC_CGROUP point it elsewhere (tests).
cgroup_dirs() {
  local root=${GATE_CGROUP_ROOT:-/sys/fs/cgroup} proc=${GATE_PROC_CGROUP:-/proc/self/cgroup} rel="" line d
  [[ -r $proc ]] || return 0
  while IFS= read -r line; do
    case $line in 0::*) rel=${line#0::} ;; esac
  done <"$proc"
  [[ -n $rel ]] || return 0
  d=$root${rel%/}
  while :; do
    echo "$d"
    ((${#d} > ${#root})) || break
    d=${d%/*}
  done
}

# thread_budget: GATE_THREADS, else the least pids.max - pids.current over
# the gate's cgroup and its ancestors; empty when no level is limited or
# GATE_THREADS=off.
thread_budget() {
  local d max cur best=""
  case ${GATE_THREADS:-} in
    off) return 0 ;;
    '') ;;
    *) echo "$GATE_THREADS"; return 0 ;;
  esac
  while IFS= read -r d; do
    { read -r max <"$d/pids.max" && read -r cur <"$d/pids.current"; } 2>/dev/null || continue
    [[ $max =~ ^[0-9]+$ && $cur =~ ^[0-9]+$ ]] || continue
    ((max > cur)) || max=$cur
    if [[ -z $best ]] || ((max - cur < best)); then best=$((max - cur)); fi
  done < <(cgroup_dirs)
  echo "$best"
}

# cpu_count: the CPUs the gate may use: nproc, lowered to the tightest
# cgroup cpu.max quota on its path (a daemon's heavy command, a container).
cpu_count() {
  local n d q p
  n=$(nproc 2>/dev/null) || n=4
  [[ $n =~ ^[1-9][0-9]*$ ]] || n=4
  while IFS= read -r d; do
    { read -r q p <"$d/cpu.max"; } 2>/dev/null || continue
    [[ $q =~ ^[0-9]+$ && $p =~ ^[1-9][0-9]*$ ]] || continue
    ((q / p >= n)) || n=$((q / p > 0 ? q / p : 1))
  done < <(cgroup_dirs)
  echo "$n"
}

# thread_fit PER CPUS: the largest GOMAXPROCS g in [1, CPUS] with
# g·(g + K) <= PER (THE THREAD BUDGET); 1 when even that does not fit.
thread_fit() {
  local per=$1 cpus=$2 k=${GATE_THREADS_PER_PROCESS:-24} g=1
  while ((g < cpus && (g + 1) * (g + 1 + k) <= per)); do g=$((g + 1)); done
  echo "$g"
}

# size_lanes: THE THREAD BUDGET for at_once lanes. Lowers at_once where the
# budget cannot hold that many, exports GOMAXPROCS, and says so.
size_lanes() {
  local budget cpus usable min=${GATE_MIN_GOMAXPROCS:-4} g source="the pids.max headroom of its cgroup"
  [[ -z ${GATE_THREADS:-} ]] || source=GATE_THREADS
  budget=$(thread_budget)
  if [[ -z $budget ]]; then
    echo "threads: no thread limit applies (GATE_THREADS sets one): lanes run at Go's defaults"
    return 0
  fi
  cpus=$(cpu_count)
  usable=$((budget - budget / 8 - 64))
  ((usable >= 1)) || usable=1
  ((min <= cpus)) || min=$cpus
  while ((at_once > 1)) && (($(thread_fit $((usable / at_once)) "$cpus") < min)); do at_once=$((at_once - 1)); done
  g=$(thread_fit $((usable / at_once)) "$cpus")
  if [[ ${GOMAXPROCS:-} =~ ^[1-9][0-9]*$ ]] && ((GOMAXPROCS < g)); then g=$GOMAXPROCS; fi
  export GOMAXPROCS=$g
  echo "threads: a budget of $budget ($source), $cpus CPUs: $at_once lane(s) at once, each at GOMAXPROCS=$g"
}

# thread_refusals: how many forks the kernel has refused in the gate's cgroup
# at a pids.max (pids.events' max); empty when unreadable.
thread_refusals() {
  local d key n
  d=$(cgroup_dirs | head -n 1)
  [[ -n $d && -r $d/pids.events ]] || return 0
  while read -r key n; do
    [[ $key == max ]] && echo "$n" && return 0
  done <"$d/pids.events"
}
refused_at_start=$(thread_refusals)

# THE ACTIONS JOB'S TOOLS. A test that needs a tool skips without it, so a
# lane judges what Actions judges only when it sees the tools that Actions
# job has, and no more: ubuntu-latest plus what the job installs. ci.yml's
# `test` job installs buf and migrate; `test-cli` and `test-short-warm` add
# task. Everything else the gate provisions (for the e2e lane: e2e-suite.yml
# installs it all) and the host tools ubuntu-latest lacks are hidden from
# those lanes (internal/ciguard holds these lists to ci.yml). Shown more, they
# run tests no Actions job runs: kcl, protoc-gen-go and pnpm made the unit and
# cli lanes red where Actions skipped (forge's own latent failures, found by
# running them; they belong to forge, not to this gate's verdict on a commit).
gate_only_tools=(kcl pre-commit golangci-lint buf task dlv migrate forge protoc-gen-go protoc-gen-connect-go goimports k3d pnpm)
unit_job_tools=(buf migrate)
cli_job_tools=(buf migrate task)

# job_path NAME TOOL...: a directory holding every executable on PATH (first
# one wins, as PATH resolves) except the gate_only_tools not named, for a lane
# to use as its whole PATH. Printed.
job_path() {
  local dir=$logs/path-$1 d f name targets
  shift
  local -A skip=() seen=()
  for name in "${gate_only_tools[@]}"; do skip[$name]=1; done
  for name in "$@"; do unset "skip[$name]"; done
  mkdir -p "$dir" || return 1
  IFS=: read -ra dirs <<<"$PATH"
  for d in "${dirs[@]}"; do
    [[ -d $d ]] || continue
    targets=()
    for f in "$d"/*; do
      name=${f##*/}
      [[ -x $f && ! -d $f && -z ${skip[$name]:-} && -z ${seen[$name]:-} ]] || continue
      seen[$name]=1
      targets+=("$f")
    done
    ((${#targets[@]} == 0)) || ln -s "${targets[@]}" "$dir/" || return 1
  done
  echo "$dir"
}

# run_lane NAME: a shard lane (unit-I, cli-I, 1-based) or the function NAME,
# in the environment of the Actions job it stands for: CI=true everywhere,
# that job's tools for unit, cli and guards, FORGE_E2E_REQUIRE_TOOLS=1 only
# where e2e-suite.yml sets it.
run_lane() {
  export CI=true
  # Each shard has a separate run directory; stale or concurrent gate profiles
  # cannot satisfy this invocation's completeness check.
  FORGE_TEST_RUN=$(run_dir "$1")
  export FORGE_TEST_RUN
  export FORGE_TESTS=on
  case $1 in
    unit-[1-9]*) PATH=$unit_path shard unit $((${1#unit-} - 1)) "$unit_shards" ;;
    cli-[1-9]*) PATH=$cli_path shard cli $((${1#cli-} - 1)) "$cli_shards" ;;
    guards) PATH=$cli_path guards ;;
    integration|integration-storage|integration-clickhouse) bash scripts/ci-test-integration.sh "$1" ;;
    coverage) COVERAGE_LANES="unit-race:$unit_shards cli-race:$cli_shards integration-storage:1 integration-clickhouse:1 integration:1" scripts/ci-coverage-floor.sh "$logs/runs" .github/coverage-floor ;;
    e2e) FORGE_E2E_REQUIRE_TOOLS=1 e2e ;;
    *) "$1" ;;
  esac
}

# run_dir NAME: the run lane NAME records into (THE RECORD).
run_dir() {
  if [[ $mode == lint ]]; then echo "$logs/runs/lint"; else echo "$logs/runs/$1"; fi
}

# recorder: the forge that records the lanes their scripts do not (THE
# RECORD), once it can (find_recorder); empty, it records none.
recorder=""
find_recorder() {
  local help
  help=$("$PWD/scripts/ci-forge.sh" test capture --help 2>&1) || return 0
  if grep -q -- '--format.*none' <<<"$help"; then recorder=$PWD/scripts/ci-forge.sh; fi
}

# recorded NAME: run_lane NAME, recorded by `forge test capture --format none`
# when neither its script nor go_lane records it. capture runs a command, not a function,
# so the command is a bash handed this one's functions, and the variables they
# read, as script text in GATE_LANE_SCRIPT (not on its command line, which the
# record keeps; nor left in the lane's environment); in run_lane's
# environment, so it records what run_lane's scripts would.
recorded() {
  case $1 in
    unit-[1-9]* | cli-[1-9]* | integration* | e2e | guards) run_lane "$1"; return ;;
  esac
  [[ -n $recorder ]] || { run_lane "$1"; return; }
  # shellcheck disable=SC2016 # expanded by the lane's bash
  GATE_LANE_SCRIPT="$(declare -p mode logs unit_path cli_path unit_shards cli_shards ci_goflags shard_timeout e2e_timeout 2>/dev/null; declare -f)" \
    CI=true FORGE_TESTS=on "$recorder" test capture --format none --quarantine off --run "$(run_dir "$1")" --lane "$1" -- \
    "$BASH" -u -o pipefail -c 'eval "$GATE_LANE_SCRIPT" && unset GATE_LANE_SCRIPT && run_lane "$1"' gate-lane "$1"
}

# lane NAME: run it with its output in $logs/NAME.log; record "<status> <seconds>".
lane() {
  local name=$1 t0=$SECONDS rc=0 status
  echo "▶ $name"
  (recorded "$name") >"$logs/$name.log" 2>&1 || rc=$?
  if ((rc == 0)); then
    status=PASS
  else
    status=FAIL
  fi
  echo "$status $((SECONDS - t0)) $rc" >"$logs/$name.status"
  echo "■ $name: $status ($((SECONDS - t0))s)"
}

# report LANE...: the table, the tails of what did not pass, and the exit code.
report() {
  local failed=0 unproven=0 s status secs rc
  printf '\n%-10s %-9s %7s  %s\n' LANE RESULT SECONDS LOG
  for s in "$@"; do
    read -r status secs rc 2>/dev/null <"$logs/$s.status" || { status="NOT RUN" secs=0; }
    printf '%-10s %-9s %7s  %s\n' "$s" "$status" "$secs" "$logs/$s.log"
    case $status in
      PASS) ;;
      FAIL) failed=1 ;;
      *) unproven=1 ;;
    esac
  done
  echo
  echo "wall: $((SECONDS - started))s"
  # THE THREAD BUDGET's evidence: a lane that failed on the budget, not on
  # its code, fails with EAGAIN, which this names.
  local refused d peak=""
  refused=$(thread_refusals)
  d=$(cgroup_dirs | head -n 1)
  [[ -z $d ]] || { read -r peak <"$d/pids.peak"; } 2>/dev/null || peak=""
  [[ -z $peak ]] || echo "threads: the gate's cgroup peaked at $peak (pids.peak, its whole life)"
  if [[ $refused =~ ^[0-9]+$ && $refused_at_start =~ ^[0-9]+$ ]] && ((refused > refused_at_start)); then
    echo "threads: the kernel refused $((refused - refused_at_start)) new threads or processes at a thread limit while the gate ran (pids.events): a lane that failed with 'resource temporarily unavailable' failed on that limit, not on its code; lower GATE_THREADS or GATE_JOBS"
  fi
  for s in "$@"; do
    read -r status _ 2>/dev/null <"$logs/$s.status" || continue
    [[ $status == PASS ]] && continue
    echo
    echo "── $s ($status): last 60 lines of $logs/$s.log"
    tail -n 60 "$logs/$s.log"
  done
  echo
  [[ $mode != test || -z ${CI_QUARANTINE_SKIP:-} ]] || echo "quarantined (go test -skip): $CI_QUARANTINE_SKIP"
  if ((failed)); then
    echo "forge gate ($mode): FAILED"
    return 1
  fi
  if ((unproven)); then
    echo "forge gate ($mode): UNPROVEN (a lane could not run, or failed only on the host: no PR is to blame)"
    return 2
  fi
  echo "forge gate ($mode): passed"
}

case $mode in
  test)
    # Not -trimpath, which Taskfile.yml's env block (or `go env`) adds to
    # GOFLAGS: CI's test jobs run without it, because under it a forge test
    # binary cannot show it was built from this checkout and
    # internal/tierguard's renders fail (ci.yml, "NOT -trimpath"). The last
    # -trimpath flag wins, so this one turns any earlier one off.
    export GOFLAGS="${GOFLAGS:-$(go env GOFLAGS)} -trimpath=false"
    cli_lanes=() unit_lanes=()
    for ((i = 1; i <= cli_shards; i++)); do cli_lanes+=("cli-$i"); done
    for ((i = 1; i <= unit_shards; i++)); do unit_lanes+=("unit-$i"); done
    all=(e2e "${cli_lanes[@]}" "${unit_lanes[@]}" guards integration-storage integration-clickhouse integration) # longest first
    selected=("${all[@]}")
    if [[ -n "${GATE_LANES:-}" ]]; then
      IFS=',' read -ra asked <<<"$GATE_LANES"
      selected=()
      for s in "${asked[@]}"; do
        case $s in
          unit) selected+=("${unit_lanes[@]}") ;;
          cli) selected+=("${cli_lanes[@]}") ;;
          *) selected+=("$s") ;;
        esac
      done
      for s in "${selected[@]}"; do
        [[ " ${all[*]} " == *" $s "* ]] || { echo "error: unknown lane '$s' (${all[*]})" >&2; exit 2; }
      done
    fi
    at_once=${GATE_JOBS:-${#selected[@]}}
    [[ "$at_once" =~ ^[1-9][0-9]*$ ]] || { echo "error: GATE_JOBS must be a positive number" >&2; exit 2; }
    ((at_once <= ${#selected[@]})) || at_once=${#selected[@]}
    # gate-tools.sh checks the host only for the lanes that run (ptrace: e2e).
    export GATE_SELECTED_LANES="${selected[*]}"
    provision
    if ! unit_path=$(job_path unit "${unit_job_tools[@]}") || ! cli_path=$(job_path cli "${cli_job_tools[@]}"); then
      echo "forge gate (test): UNPROVEN: could not build the lanes' PATH" >&2
      exit 2
    fi
    size_lanes
    # THE QUARANTINE: asked once, after provision built this checkout's forge.
    CI_QUARANTINE_SKIP=$(scripts/ci-quarantine-skip.sh)
    export CI_QUARANTINE_SKIP
    [[ -z $CI_QUARANTINE_SKIP ]] || echo "quarantined (go test -skip): $CI_QUARANTINE_SKIP"
    echo "forge gate (test): $(git rev-parse --short HEAD), ${#selected[@]} lane(s), ${at_once} at once, logs in $logs"
    e2e_pid=""
    for s in "${selected[@]}"; do
      # The integration lanes wait for e2e (above).
      if [[ $s == integration* && -n $e2e_pid ]]; then
        wait "$e2e_pid" 2>/dev/null
        e2e_pid=""
      fi
      while (($(jobs -rp | wc -l) >= at_once)); do wait -n; done
      lane "$s" &
      [[ $s != e2e ]] || e2e_pid=$!
    done
    wait
    # Always judge, even after a failure or a partial selection: missing full
    # lanes must never yield a coverage pass.
    lane coverage
    report "${all[@]}" coverage
    ;;
  lint)
    # main's Lint job (ci.yml `lint`), step for step: golangci-lint over the
    # root, then over pkg/ under pkg/.golangci.yml, then over the build-tagged
    # code (all always run, as the job's !cancelled() steps do), at the
    # release CI pin; go vet ./...; go
    # vet -tags e2e,ml_serving_e2e over the e2e-tagged packages. A
    # golangci-lint of another release finds other things, so it cannot
    # judge: that is UNPROVEN (2). gofmt_clean is scripts/ci-gofmt.sh: every
    # tracked .go file outside testdata is gofmt-clean (it was fmtguard's
    # unit test, ~160s of a -race shard). forge_lint is `forge lint` over forge
    # itself, built from this checkout: every lane forge asks a project to
    # gate (contract, test-waits, golangci per build tag, ...), which main's
    # Lint job does not run. GATE_FORGE_LINT=0 leaves it out.
    echo "forge gate (lint): $(git rev-parse --short HEAD), logs in $logs"
    provision
    pin=$(sed -n 's|^ *golangci-lint) set -- golangci/golangci-lint v\([^ ]*\) .*|\1|p' .github/actions/install-release-tool/action.yml)
    if ! command -v golangci-lint >/dev/null 2>&1 || ! golangci-lint version 2>/dev/null | grep -qE "version v?${pin//./\\.} "; then
      echo "forge gate (lint): UNPROVEN: golangci-lint v${pin} (the release CI pins) is not on PATH: forge tools install golangci-lint"
      exit 2
    fi
    # Then the code behind a build tag (e2e, integration), which neither
    # untagged run can see: scripts/golangci-tag-passes.sh's passes, each
    # from the root or pkg/ as above. Before them an unused helper in an e2e
    # file sat on main unseen: `go vet -tags e2e`, which has no unused check,
    # was all that read it.
    golangci() {
      local rc=0 passes p
      golangci-lint run || rc=1
      (cd pkg && golangci-lint run) || rc=1
      passes=$(scripts/golangci-tag-passes.sh) || { echo "scripts/golangci-tag-passes.sh failed: the build-tagged code was not linted"; return 1; }
      while read -ra p; do
        ((${#p[@]})) || continue
        echo "── golangci-lint --build-tags=${p[1]} (${p[0]}): ${p[*]:2}"
        (cd "${p[0]}" && golangci-lint run --build-tags="${p[1]}" "${p[@]:2}") || rc=1
      done <<<"$passes"
      return "$rc"
    }
    vet() { go vet ./...; }
    vet_e2e() {
      mapfile -t p < <(git grep -lE '^//go:build.*\be2e\b' -- '*.go' ':(exclude,glob)**/testdata/**' | xargs -n1 dirname | sort -u | sed 's|^|./|')
      ((${#p[@]})) || { echo "no file carries the e2e build tag: this check would inspect nothing"; return 1; }
      go vet -tags e2e,ml_serving_e2e "${p[@]}"
    }
    # scripts/forge-lint.sh (`task lint:forge`, what a contributor runs
    # before a PR): forge built as `task build` builds it (DevForgeRoot names
    # this checkout), then `forge lint --quiet --no-fix`. provision put the
    # pinned golangci-lint first on PATH already.
    forge_lint() { FORGE_LINT_PROVISION=0 FORGE_LINT_OUT="$logs/forge" scripts/forge-lint.sh; }
    gofmt_clean() { scripts/ci-gofmt.sh; }
    lanes=(golangci vet vet_e2e gofmt_clean)
    [[ ${GATE_FORGE_LINT:-1} == 0 ]] || lanes+=(forge_lint)
    at_once=${#lanes[@]}
    size_lanes
    for s in "${lanes[@]}"; do
      while (($(jobs -rp | wc -l) >= at_once)); do wait -n; done
      lane "$s" &
    done
    wait
    report "${lanes[@]}"
    ;;
  *)
    echo "usage: $0 [test|lint]" >&2
    exit 2
    ;;
esac
