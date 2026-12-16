#!/usr/bin/env bash
# The merge tier, on this machine: what a merge steward runs to gate a
# forge pull request (`task ci`). Target: about five minutes.
#
#   scripts/ci-premerge.sh [BASE]     BASE defaults to $CI_BASE, else the merge
#                                     base of HEAD and origin/main (fetched)
#
# It runs what ci.yml's merge tier and pull request checks run (`test-short`,
# `checks`, `golangci` and `pr-checks`),
# with the same flags, concurrently, and prints one table:
#
#   test-short       go test -short over every package (scripts/ci-test-shard.sh 0 1):
#                    no -race, no -count — an unchanged package replays its cached
#                    result, which the -short tier is held to be sound for
#   flake-gate       the tests this change adds or edits, -short -count=3, no -race
#                    (scripts/ci-changed-tests.sh: only those tests, whose binaries
#                    changed anyway, so the repetition defeats no cache)
#   render-tests     the full-mode KCL render tests, when the change touches the
#                    forge KCL schema (kcl/), the KCL templates or the composition
#                    roots (scripts/ci-render-tests.sh;
#                    N/A otherwise)
#   removalguard     internal/removalguard in full mode, the one guard the merge
#                    tier runs whole (~10s); -count=1, because it lists files with
#                    git, which the test cache cannot see
#   guard-tests      the other guards' whole-repo checks the merge tier affords
#                    (deadcodeguard, vacuousguard, three scans), full mode, when the
#                    change touches Go, the module files or internal/
#                    (scripts/ci-guard-tests.sh; N/A otherwise)
#   changelog        CHANGELOG.md is untouched (scripts/check-changelog-untouched.sh)
#   apigate          an incompatible pkg/ change is declared (internal/apigate; PR=<n>
#                    reads the pull request's labels and body, as CI does)
#   verify-generated forge generate over this checkout changes nothing
#   validate-kcl     the KCL manifests validate, with the pinned kcl
#   pre-commit       the pre-commit hooks over the changed files, in a scratch worktree,
#                    with the pinned pre-commit
#   licenses-go      the Go import graph's licenses (scripts/check-licenses.sh)
#   licenses-npm     web-runtime's, when its package.json or lock changed
#   python-sdk       sdk/python's pytest suite (scripts/ci-python-sdk-test.sh), when the
#                    change touches sdk/python or pkg/observe/genai (N/A otherwise), with
#                    every framework extra (torch, hf, lightning, ray), so their tests
#                    run rather than skip: this is the step that gates a change to them
#   golangci         golangci-lint on the changed packages (scripts/ci-golangci-changed.sh),
#                    with the golangci-lint release CI pins (SKIP under any other)
#
# THE TOOLS. Before any step, ci-tools (scripts/ci-tools.sh) links the kcl,
# pre-commit and golangci-lint releases forge pins into .forge/tools/bin, from
# the machine's shared tool cache (installing them on a miss), and that
# directory goes first on PATH: a host needs none of them installed, and one on
# PATH at another version never stands in for the pin.
#
# What it leaves to main, as ci.yml does: -race, full mode, tierguard's renders
# and the remaining guards, golangci-lint over unchanged packages and go vet,
# govulncheck, Windows, e2e.
#
# RULES. Every step runs whatever the others concluded. A step that could not
# run (a missing tool) is SKIP, and a SKIP fails the gate unless CI_SKIP names
# it (CI_SKIP=pre-commit,licenses-npm); it stays in the table as WAIVED. N/A
# (nothing for the step to look at) passes. Exit status: 0 only when every
# row is PASS, N/A or WAIVED.
#
# THE GATE CHECKOUT. The steps run in this machine's gate checkout of HEAD, not
# in the calling checkout (scripts/ci-gate-checkout.sh): a checkout at a fixed
# path under ~/.cache/forge/gate, synced to HEAD and stamped with
# content-derived mtimes, so every package the branch did not change replays
# its cached result from the last gate, whichever worktree ran it. A fresh
# worktree otherwise replays nothing (the test cache keys on absolute paths and
# mtimes): 0 of 276 packages on 2026-11-29. The caller's checkout is only
# read; the gate judges its committed HEAD, as it always has. CI_GATE_IN_PLACE=1
# runs in the calling checkout instead, as before.
#
# Logs go to $CI_LOG_DIR (default: a fresh temp dir, printed). Run it as one
# heavy command — `reliant forge slot run -- task ci`, or your harness's heavy
# flag — and the forge processes inside reuse that slot (FORGE_SLOT_HELD).
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 2

if [[ -n "${1:-}" ]]; then
  base=$1
elif [[ -n "${CI_BASE:-}" ]]; then
  base=$CI_BASE
else
  git fetch -q origin main 2>/dev/null || echo "warning: could not fetch origin/main; using the local ref" >&2
  base=$(git merge-base origin/main HEAD) || { echo "error: no merge base with origin/main; pass BASE" >&2; exit 2; }
fi
git rev-parse -q --verify "$base^{commit}" >/dev/null || { echo "error: cannot resolve base '$base'" >&2; exit 2; }

if [[ -n "$(git status --porcelain --untracked-files=no)" ]]; then
  if [[ -n "${CI_GATE_IN_PLACE:-}" ]]; then
    echo "warning: the tree has uncommitted changes; the diff-driven steps judge $base..HEAD (committed) only" >&2
  else
    echo "warning: the tree has uncommitted changes; the gate judges the committed HEAD ($(git rev-parse --short HEAD)) only, in its gate checkout" >&2
  fi
fi

logs=${CI_LOG_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/forge-premerge.XXXXXX")}
mkdir -p "$logs"
logs=$(cd "$logs" && pwd)

# THE GATE CHECKOUT (above): run this script again, from the commit, in the
# machine's fixed-path checkout of it, with the logs where this caller reads
# them. CI_GATE_CHECKOUT says this already is that run.
if [[ -z "${CI_GATE_IN_PLACE:-}" && -z "${CI_GATE_CHECKOUT:-}" ]]; then
  head=$(git rev-parse HEAD)
  base=$(git rev-parse "$base^{commit}")
  CI_LOG_DIR=$logs exec scripts/ci-gate-checkout.sh "$head" "$base" -- scripts/ci-premerge.sh "$base"
fi

scratch=$(mktemp -d "${TMPDIR:-/tmp}/forge-premerge-scratch.XXXXXX")
cleanup() {
  if [[ -d "$scratch/pre-commit" ]]; then git worktree remove --force "$scratch/pre-commit" >/dev/null 2>&1; fi
  rm -rf "$scratch"
}
trap cleanup EXIT

declare -A waived=()
IFS=',' read -ra skips <<<"${CI_SKIP:-}"
for s in "${skips[@]}"; do [[ -n "$s" ]] && waived[$s]=1; done

order=(test-short flake-gate render-tests removalguard guard-tests changelog apigate verify-generated validate-kcl pre-commit licenses-go licenses-npm python-sdk golangci)
started=$SECONDS
echo "forge pre-merge gate: $(git rev-parse --short HEAD) against $(git rev-parse --short "$base") in $PWD, logs in $logs"

# step NAME CMD... — run CMD with its output in $logs/NAME.log and record
# "<status> <seconds>" in $logs/NAME.status. Exit 3 from CMD means SKIP and 4
# means N/A (see skip/na below).
step() {
  local name=$1
  shift
  local t0=$SECONDS rc=0
  echo "▶ $name"
  # A subshell: skip/na end the step with `exit`, not the gate.
  ("$@") >"$logs/$name.log" 2>&1 || rc=$?
  local status
  case $rc in
    0) status=PASS ;;
    3) status=SKIP ;;
    4) status=N/A ;;
    *) status=FAIL ;;
  esac
  if [[ $status == SKIP && -n "${waived[$name]:-}" ]]; then status=WAIVED; fi
  echo "$status $((SECONDS - t0))" >"$logs/$name.status"
  echo "■ $name: $status ($((SECONDS - t0))s)"
}
skip() { echo "SKIP: $*"; exit 3; }
na() { echo "N/A: $*"; exit 4; }
need() { command -v "$1" >/dev/null 2>&1 || skip "$1 is not on PATH"; }

test_short() { GOMAXPROCS=$test_procs CI_TEST_JSON="$logs/test-short.json" GITHUB_STEP_SUMMARY="$logs/test-short.md" scripts/ci-test-shard.sh 0 1; }
flake_gate() { GITHUB_STEP_SUMMARY="$logs/flake-gate.md" scripts/ci-changed-tests.sh "$base"; }
render_tests() {
  local plan
  plan=$(scripts/ci-render-tests.sh --plan "$base") || return 1
  if [[ $plan == "ci-render-tests: no KCL template"* ]]; then na "$plan"; fi
  scripts/ci-render-tests.sh "$base"
}
removalguard() { go test -count=1 -timeout 10m ./internal/removalguard/; }
guard_tests() {
  local plan
  plan=$(scripts/ci-guard-tests.sh --plan "$base") || return 1
  if [[ $plan == "ci-guard-tests: no Go"* ]]; then na "$plan"; fi
  scripts/ci-guard-tests.sh "$base"
}
changelog() { scripts/check-changelog-untouched.sh "$base"; }
apigate() {
  local args=(-base "$base")
  if [[ -n "${PR:-}" ]]; then args+=(-pr "$PR"); fi
  go run ./internal/apigate "${args[@]}"
}

# forge from this checkout, and the codegen tools at go.mod's versions, in a
# bin dir of this run's own, first on PATH: the steps below must judge this
# checkout's forge, and a tool on the machine's PATH at another version must
# not stand in for the pinned one (ci.yml's checks job does the same).
bin="$scratch/bin"
forge_tools() {
  mkdir -p "$bin" &&
    go build -o "$bin/forge" ./cmd/forge &&
    GOBIN="$bin" PATH="$bin:$PATH" "$bin/forge" tools install --force
}
verify_generated() { PATH="$bin:$PATH" "$bin/forge" ci verify-generated; }
validate_kcl() {
  command -v kcl >/dev/null 2>&1 || skip "kcl is not on PATH (ci-tools could not install it: see ci-tools.log)"
  PATH="$bin:$PATH" "$bin/forge" ci validate-kcl
}
pre_commit() {
  local pc=()
  if command -v pre-commit >/dev/null 2>&1; then
    pc=(pre-commit)
  elif command -v uvx >/dev/null 2>&1; then
    pc=(uvx pre-commit)
  else
    skip "neither pre-commit nor uvx is on PATH (ci-tools could not install it: see ci-tools.log)"
  fi
  # A scratch worktree: the hooks include fixers, and this checkout must not
  # change under the tests running beside them.
  git worktree add -q --detach "$scratch/pre-commit" HEAD || return 1
  (cd "$scratch/pre-commit" && SKIP=go-vet-mod,proto-generated "${pc[@]}" run --show-diff-on-failure --from-ref "$base" --to-ref HEAD)
}
licenses_go() { go list -deps ./... >/dev/null && scripts/check-licenses.sh; }
licenses_npm() {
  if git diff --quiet "$base" HEAD -- web-runtime/package.json web-runtime/package-lock.json; then
    na "web-runtime's dependencies did not change"
  fi
  need npm
  (cd web-runtime && npm install --no-audit --no-fund) && scripts/check-npm-licenses.sh web-runtime
}
python_sdk() { PYTHON_SDK_EXTRAS=test,torch,hf,lightning,ray scripts/ci-python-sdk-test.sh "$base"; }
golangci() {
  command -v golangci-lint >/dev/null 2>&1 || skip "golangci-lint is not on PATH (ci-tools could not install it: see ci-tools.log)"
  # The release ci.yml's golangci job installs (install-release-tool's pin):
  # another release's findings are not the queue's.
  local pin
  pin=$(sed -n 's|^ *golangci-lint) set -- golangci/golangci-lint v\([^ ]*\) .*|\1|p' .github/actions/install-release-tool/action.yml)
  golangci-lint version | grep -qE "version v?${pin//./\\.} " || skip "golangci-lint on PATH is not ${pin}, the release CI pins: forge tools install golangci-lint"
  scripts/ci-golangci-changed.sh "$base"
}

# THE CPU SHARE. The steps run at once, and each go command, test binary and
# linter otherwise sizes itself to the whole machine, beside every other heavy
# job on it. So the gate runs on a share of the machine (scripts/ci-cpu-share.sh:
# pkg/hostslot's DefaultShare for the heavy-slot holders now, unless
# FORGE_HEAVY_SHARE or an exported GOMAXPROCS already set it), and each step
# on a part of that: test-short, the longest, half (go test -p defaults to
# GOMAXPROCS), every other step a quarter, never under 2.
#
# TWO WAVES under 8 CPUs. A Reliant heavy command is a 4-CPU cgroup, and a
# dozen steps at GOMAXPROCS=2 in it starved each other until golangci-lint hit
# its 20m run.timeout and deadcodeguard its 15m -timeout (2026-11-29, a 26-min
# gate that failed for the host's sake). So on a budget under 8 the steps run
# in two waves, each on the whole budget: the tests first (test-short on all
# of it, the rest of the wave on half), then the linters and the
# generated-code checks (each on half), and the guards (on all of it) once
# the generated-code checks are done. CI_WAVES=1 or 2 forces either.
test_procs=
wave_procs=
waves=1
read -r gate_cpus gate_cpus_src < <(scripts/ci-cpu-share.sh)
if [[ "${gate_cpus:-0}" =~ ^[0-9]+$ ]] && ((gate_cpus > 0)); then
  ((gate_cpus >= 8)) || waves=2
  case "${CI_WAVES:-}" in 1 | 2) waves=$CI_WAVES ;; esac
  if ((waves == 2)); then
    test_procs=$((gate_cpus > 2 ? gate_cpus : 2))
    wave_procs=$((gate_cpus / 2 > 2 ? gate_cpus / 2 : 2))
    export GOMAXPROCS=$wave_procs
    echo "CPU budget $gate_cpus ($gate_cpus_src): two waves; wave 1 (tests) test-short GOMAXPROCS=$test_procs, the rest $GOMAXPROCS; wave 2 (lint, generated code) $GOMAXPROCS each, then guard-tests $test_procs"
  else
    test_procs=$((gate_cpus / 2 > 2 ? gate_cpus / 2 : 2))
    export GOMAXPROCS=$((gate_cpus / 4 > 2 ? gate_cpus / 4 : 2))
    echo "CPU budget $gate_cpus ($gate_cpus_src): test-short GOMAXPROCS=$test_procs, every other step $GOMAXPROCS"
  fi
else
  case "${CI_WAVES:-}" in 2) waves=2 ;; esac
  echo "CPU budget: none (${gate_cpus_src:-scripts/ci-cpu-share.sh printed nothing}); the steps run as wide as the machine"
fi

# The pinned kcl, pre-commit and golangci-lint, first on PATH for every step
# (THE TOOLS above).
# A failed install fails this row; the steps that need the tool then SKIP.
tools_bin="$PWD/.forge/tools/bin"
step ci-tools scripts/ci-tools.sh "$tools_bin"
export PATH="$tools_bin:$PATH"

# wave_tests and wave_checks are the two waves; one wave runs both at once.
# forge-tools (go build ./cmd/forge, the codegen tools) runs in the first, so
# the generated-code checks that need it start with the second; in one wave
# they start as soon as it is done.
#
# In two waves guard-tests starts when the generated-code checks are done, on
# the whole budget. It is the memory giant (deadcodeguard loads the module as
# SSA, ~7 GB resident), and a Reliant heavy command's cgroup has a 12 GiB
# memory.high: beside verify-generated's own compile of every package it was
# reclaimed into a 15-minute timeout (2026-11-30). After verify-generated it
# also finds the plain compiles it needs (go list -export -test ./...) cached.
wave_tests() {
  step test-short test_short &
  step flake-gate flake_gate &
  step render-tests render_tests &
  step removalguard removalguard &
  step changelog changelog &
  step apigate apigate &
}
generated_checks() {
  if [[ $(cut -d' ' -f1 "$logs/forge-tools.status" 2>/dev/null) == PASS ]]; then
    step verify-generated verify_generated &
    step validate-kcl validate_kcl &
    wait
  else
    for s in verify-generated validate-kcl; do
      echo "FAIL 0" >"$logs/$s.status"
      echo "could not build forge or install its codegen tools: see forge-tools.log" >"$logs/$s.log"
    done
  fi
}
wave_checks() {
  step pre-commit pre_commit &
  step licenses-go licenses_go &
  step licenses-npm licenses_npm &
  step python-sdk python_sdk &
  step golangci golangci &
}
if ((waves == 2)); then
  wave_tests
  step forge-tools forge_tools &
  wait
  echo "── wave 2 ($((SECONDS - started))s)"
  wave_checks
  {
    generated_checks
    GOMAXPROCS=$test_procs step guard-tests guard_tests
  } &
else
  wave_tests
  wave_checks
  step guard-tests guard_tests &
  {
    step forge-tools forge_tools
    generated_checks
  } &
fi
wait

failed=0
printf '\n%-17s %-7s %6s  %s\n' STEP RESULT SECONDS LOG
for s in ci-tools forge-tools "${order[@]}"; do
  read -r status secs <"$logs/$s.status" 2>/dev/null || { status=FAIL secs=0; }
  printf '%-17s %-7s %6s  %s\n' "$s" "$status" "$secs" "$logs/$s.log"
  case $status in
    PASS | N/A | WAIVED) ;;
    *) failed=1 ;;
  esac
done
echo
echo "wall: $((SECONDS - started))s"
for s in ci-tools forge-tools "${order[@]}"; do
  read -r status _ <"$logs/$s.status" 2>/dev/null || status=FAIL
  case $status in
    FAIL | SKIP)
      echo
      echo "── $s ($status): last 40 lines of $logs/$s.log"
      tail -n 40 "$logs/$s.log"
      ;;
  esac
done
if ((failed)); then
  echo
  echo "pre-merge gate: FAILED (a SKIP fails too; CI_SKIP=<step> waives one on purpose)"
  exit 1
fi
echo "pre-merge gate: passed"
