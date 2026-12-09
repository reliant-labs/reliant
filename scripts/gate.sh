#!/usr/bin/env bash
# The full Linux suite, as one command: what forge main's gate (control-plane's
# main-gate workflow, on our own runners) runs on every push to main, and
# publishes as a note on refs/notes/ci-full.
#
#   scripts/gate.sh [test]   the test stage (`task gate`): every lane below,
#                            concurrently, one table
#   scripts/gate.sh lint     the lint stage (`task gate:lint`): main's Lint job
#                            (ci.yml `lint`), exactly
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
#   e2e        the whole -tags e2e corpus, TestE2E* (task test:e2e, e2e-suite.yml
#              and nightly.yml's select: all)
#   scaffold   forge project new and its own gates (scripts/ci-e2e-scaffold.sh,
#              e2e-scaffold.yml)
#   integration-storage, integration-clickhouse, integration
#              ci.yml's integration selectors, coverage and environment
#              (scripts/ci-test-integration.sh)
#   coverage   after all lanes finish, enforce .github/coverage-floor with
#              complete profiles from this invocation only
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
# not prove anything (UNPROVEN: a tool could not be provisioned, or
# scaffold's explicit missing-tool exit 2).
# Test output can mix host trouble with real assertion failures, so a failed
# command is conservatively FAIL regardless of host-looking text in its log.
# Only the scaffold preflight's explicit exit code proves a host-only failure.
#
#   GATE_LANES=unit,cli   run only those lanes (a lane left out is listed as
#                         NOT RUN, and the stage cannot pass: exit 2); `unit`
#                         and `cli` name all of their shards, cli-2 just one
#   GATE_JOBS=N           lanes at once (default: all of them)
#   GATE_LOG_DIR=dir      the lanes' logs (default: a fresh temp dir, printed)
#   GATE_TOOLS_BIN=dir    where the tools are provisioned (THE TOOLS)
#   GATE_FORGE_LINT=1     the lint stage also runs `forge lint` (forge's own
#                         lint, which main's Lint job does not run)
#
# Run it as one heavy command (`reliant forge slot run -- task gate`, or your
# harness's heavy flag); it takes 25-60 minutes. Never detach it.
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 2

mode=${1:-test}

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
shard_timeout=60m
# shard LANE I N: shard I (0-based) of N of LANE, as ci.yml's matrix runs it.
shard() { GOFLAGS=$ci_goflags CI_TEST_TIMEOUT=$shard_timeout CI_TEST_JSON="$logs/$1-$(($2 + 1)).json" GO_TEST_VET=-vet=off scripts/ci-test-full-shard.sh "$1" "$2" "$3"; }
guards() { mapfile -t p < <(pkgs guards) && ((${#p[@]})) && go test -p 1 -count=1 -timeout 30m "${p[@]}"; }
e2e() { go test -tags e2e -count=1 -timeout 60m -run '^TestE2E' ./internal/cli/; }
scaffold() { scripts/ci-e2e-scaffold.sh; }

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
  export FORGE_TEST_RUN="$logs/runs/$1"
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

# lane NAME: run it with its output in $logs/NAME.log; record "<status> <seconds>".
lane() {
  local name=$1 t0=$SECONDS rc=0 status
  echo "▶ $name"
  (run_lane "$name") >"$logs/$name.log" 2>&1 || rc=$?
  if ((rc == 0)); then
    status=PASS
  elif [[ $name == scaffold && $rc == 2 ]] &&
    [[ $(wc -l <"$logs/$name.log") == 1 ]] &&
    grep -q '^required tool(s) not on PATH: .* (E2E Scaffold needs go, node, pnpm and buf)$' "$logs/$name.log"; then
    status=UNPROVEN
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
  for s in "$@"; do
    read -r status _ 2>/dev/null <"$logs/$s.status" || continue
    [[ $status == PASS ]] && continue
    echo
    echo "── $s ($status): last 60 lines of $logs/$s.log"
    tail -n 60 "$logs/$s.log"
  done
  echo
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
    all=(e2e "${cli_lanes[@]}" "${unit_lanes[@]}" guards scaffold integration-storage integration-clickhouse integration) # longest first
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
    # gate-tools.sh checks the host only for the lanes that run (ptrace: e2e).
    export GATE_SELECTED_LANES="${selected[*]}"
    provision
    if ! unit_path=$(job_path unit "${unit_job_tools[@]}") || ! cli_path=$(job_path cli "${cli_job_tools[@]}"); then
      echo "forge gate (test): UNPROVEN: could not build the lanes' PATH" >&2
      exit 2
    fi
    echo "forge gate (test): $(git rev-parse --short HEAD), ${#selected[@]} lane(s), ${at_once} at once, logs in $logs"
    for s in "${selected[@]}"; do
      while (($(jobs -rp | wc -l) >= at_once)); do wait -n; done
      lane "$s" &
    done
    wait
    # Always judge, even after a failure or a partial selection: missing full
    # lanes must never yield a coverage pass.
    lane coverage
    report "${all[@]}" coverage
    ;;
  lint)
    # main's Lint job (ci.yml `lint`), step for step: golangci-lint over the
    # root, then over pkg/ under pkg/.golangci.yml (both always run, as the
    # job's !cancelled() steps do), at the release CI pin; go vet ./...; go
    # vet -tags e2e,ml_serving_e2e over the e2e-tagged packages. A
    # golangci-lint of another release finds other things, so it cannot
    # judge: that is UNPROVEN (2). `forge lint` is not main's Lint job (forge
    # main does not pass it today): GATE_FORGE_LINT=1 adds it as a lane.
    echo "forge gate (lint): $(git rev-parse --short HEAD), logs in $logs"
    provision
    pin=$(sed -n 's|^ *golangci-lint) set -- golangci/golangci-lint v\([^ ]*\) .*|\1|p' .github/actions/install-release-tool/action.yml)
    if ! command -v golangci-lint >/dev/null 2>&1 || ! golangci-lint version 2>/dev/null | grep -qE "version v?${pin//./\\.} "; then
      echo "forge gate (lint): UNPROVEN: golangci-lint v${pin} (the release CI pins) is not on PATH: forge tools install golangci-lint"
      exit 2
    fi
    golangci() {
      local rc=0
      golangci-lint run || rc=1
      (cd pkg && golangci-lint run) || rc=1
      return "$rc"
    }
    vet() { go vet ./...; }
    vet_e2e() {
      mapfile -t p < <(git grep -lE '^//go:build.*\be2e\b' -- '*.go' ':(exclude,glob)**/testdata/**' | xargs -n1 dirname | sort -u | sed 's|^|./|')
      ((${#p[@]})) || { echo "no file carries the e2e build tag: this check would inspect nothing"; return 1; }
      go vet -tags e2e,ml_serving_e2e "${p[@]}"
    }
    # Built as `task build` builds it (DevForgeRoot names this checkout).
    forge_lint() {
      go build -trimpath -buildvcs=true -ldflags "-X github.com/reliant-labs/forge/internal/buildinfo.DevForgeRoot=$PWD" -o "$logs/forge" ./cmd/forge &&
        "$logs/forge" lint --quiet --no-fix
    }
    lanes=(golangci vet vet_e2e)
    [[ ${GATE_FORGE_LINT:-} != 1 ]] || lanes+=(forge_lint)
    for s in "${lanes[@]}"; do lane "$s" & done
    wait
    report "${lanes[@]}"
    ;;
  *)
    echo "usage: $0 [test|lint]" >&2
    exit 2
    ;;
esac
