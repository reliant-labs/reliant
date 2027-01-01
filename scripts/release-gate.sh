#!/usr/bin/env bash
# release-gate.sh — reliant's SLOW tier: everything the merge gate
# (scripts/merge-gate.sh) leaves out, run on a commit of main and recorded per
# sha. scripts/release-tag.sh refuses to tag a commit without a green record.
# dev-docs/merge-and-release-gates.md is the design and the trade-offs.
#
#   release-gate.sh run [--force] [<rev>]
#       Run every step on <rev> (default origin/main, fetched) in a private
#       detached checkout of exactly that commit, so neither your checkout
#       (dirty, behind, on a branch) nor main moving during the run changes
#       what it judges. Holds one host heavy slot for the whole run. A sha with
#       a green full record is not re-run unless --force (a hotfix gate's PASS
#       is not one: `run` runs the whole gate over it). RG_ONLY=<step,...> runs a
#       subset and is never recorded; npm, every other step's dependency, always
#       joins it.
#   release-gate.sh steps [--part <part>]
#       Print the steps `run` would execute (RG_ONLY applied), one per line.
#   release-gate.sh check [<rev>]
#       Is <rev> (default HEAD) release-ready? exit 0 green | 1 red | 3 no
#       record. A green on a first-parent ancestor (at most 50 back) also
#       passes when every change since it is release metadata: the version
#       field of electron/package.json, docs/, dev-docs/,
#       research/, *.md (a release PR's own diff).
#   release-gate.sh latest [<ref>]
#       Print the newest green-recorded sha on <ref>'s first-parent history
#       (default origin/main); exit 3 when there is none in the last 200.
#   release-gate.sh coverage [<ref>]
#       Print the Go coverage percentage of the newest record on <ref>'s
#       first-parent history (default origin/main) that measured one; exit 3
#       when none of the last 200 did. `task coverage:raise-floor` reads it.
#   release-gate.sh show <rev>
#       Print <rev>'s record.
#   release-gate.sh hotfix --base <base> <rev>
#       The HOTFIX gate (control-plane's rc-train hotfix lane): <rev> is <base>,
#       the reliant commit prod runs, plus the fix PRs cherry-picked onto it and
#       their version bump. It runs only what the picks can reach, the release
#       gate's whole rigor on that: the merge gate against <base> with every
#       dependent (MG_REACH=all), then the Go tests of every package with a
#       changed .go file with no -short (every slow test). Recorded
#       and published like a run, as {kind: "hotfix", base}. `check` passes such
#       a record only while <base> is an ancestor of <rev> and is itself green:
#       the whole release gate on prod's commit, a narrow one on the picks.
#       <base> must be green before it runs.
#   release-gate.sh run --part <part> [--shard I/N] <rev>
#       Run one PART of the steps (below) and write a part record,
#       <records>/<sha>.part-<part>[-<I>of<N>].json. Never a release record,
#       never published: CI runs the parts as parallel jobs, then
#   release-gate.sh assemble <sha> <part.json>...
#       composes them into the record and publishes it. Fails closed, writing
#       nothing, unless every step ran on <sha>, each part exactly once (every
#       shard 1..N of a sharded part), and every go shard split the packages
#       on the same timings.
#   release-gate.sh go-timings-source [<rev>]
#       Print the newest first-parent ancestor of <rev> (default HEAD, at most
#       200 back) whose record carries go package seconds, or nothing. CI's
#       Lanes job runs it once per run and hands the sha to every go shard
#       (RG_GO_TIMINGS_FROM), so the shards balance on the latest measured
#       times and all of them split on the same ones.
#   release-gate.sh go-timings [<rev>]
#       Print those seconds as scripts/release-gate-go-timings.json's JSON
#       (the fallback a shard uses with no RG_GO_TIMINGS_FROM, or a record
#       without them): `scripts/release-gate.sh go-timings >
#       scripts/release-gate-go-timings.json` refreshes the file.
#
# Everything the merge gate (scripts/merge-gate.sh) leaves out runs here:
# golangci-lint and buf lint (lint), link errors (build), slow tests and
# every Go package and vitest file the merge tier deferred (test),
# integration and e2e. dev-docs/merge-and-release-gates.md lists the split.
#
# Steps, in order (every step runs even after a failure, and so does every
# independent check inside a step, so one round names every cause; one table
# at the end):
#   npm          pnpm install --frozen-lockfile (npm ci for a pre-pnpm
#                checkout's package-lock.json) wherever node_modules is
#                stale (frontends/web, electron, tools/protoc-gen-es, and
#                frontends/mobile in a run that includes test-mobile); every
#                one, even after one fails. A step that needs a failed one's
#                node_modules (generate, webbuild, test-web, test-electron,
#                test-mobile) does not run: UNJUDGED, "npm install of <dir>
#                failed"
#   generate     task generate:check  (pinned forge generate is a no-op, + conventions)
#   docs         task generate:docs:check
#   lint         forge lint --no-fix --skip-frontends, UNSCOPED: golangci
#                over the module (untagged, then a pass per build tag that
#                gates files: e2e, integration, replayfixtures, ...; forge's
#                golangci lane does both), buf lint, every whole-project lane; then,
#                even when that fails, the static-export and seo lanes by name.
#                The frontends' eslint and typecheck lanes are covered by
#                webbuild's lint and production renderer build. Its lane
#                timings go into the step's `timings`
#   build        go build ./...
#   webbuild     task build:web:verify (lint; production renderer, whose `tsc -b`
#                is the web type-check, tests included, even when the lint
#                fails; artifact verification, skipped after a failed build)
#   vet          the model-serialization vettool over ./... (scripts/vet.sh
#                --model-only): go vet's own analyzers are golangci's govet,
#                which lint runs over the module
#   test-go      task test -- <packages>  (Go -count=1 without -short:
#                every slow test; ./..., or this shard's packages). No -race
#                unless RG_RACE=1, the nightly run's (ci.yml's schedule): in
#                30 days it caught one product race, which a day's delay
#                costs nothing, at several times the CPU of the run. The
#                packages scripts/go-test-budgets.txt gives a budget run
#                together, after the others, under the largest of them. A
#                package that times out is named as a host/budget
#                failure (the step's reason, the record's go_timeouts) and
#                rerun once, alone; the step passes when timeouts were its
#                only failures and every rerun passed (go_reruns). A package
#                that failed otherwise is named with its failed tests (the
#                step's reason, the record's go_failures)
#   test-web     task test:web  (every vitest file)
#   test-electron task test:electron
#   test-mobile  task test:mobile  (the native app's tsc and every Jest file;
#                the merge tier runs only the ones the diff reaches)
#   integration  task test:integration  (packages with integration-tagged
#                tests). A package that only lost the shared test Postgres
#                is rerun once, alone, as in test-go (test_integration)
#   e2e          task test:e2e  (e2e/stories, ephemeral Temporal dev server).
#                A package that only lost the shared test Postgres is rerun
#                once, alone, as in integration (test_e2e)
#   coverage     total Go statement coverage of the run, held to the floor in
#                coverage-floor.txt (scripts/coverage-floor.sh check): the union
#                of every Go lane's cover profile (test-go's unit, integration,
#                e2e), a block covered when any lane hit it, generated code
#                excluded. A parted run computes it at assemble, from the
#                profile each part leaves beside its part record
#                (<sha>.part-<part>[-<I>of<N>].cover.out); a go part without
#                one fails it closed. `task coverage:raise-floor` moves the
#                floor up to the newest record's number. UNJUDGED, never
#                FAIL, when a package timed out (go_timeouts): its profile
#                is missing, so there is no whole run to hold to the floor.
#
# Every step's go test skips the tests the judged commit's flake quarantine
# names (ci/quarantine/, scripts/quarantine.sh, overdue entries included), and
# the record's `quarantined` names that -skip.
#
# Parts (run --part; CI runs each as its own job, so the gate's wall time is
# the slowest part, not the sum: ~70 min serial on one runner, 2026-10-30):
#   static       npm generate docs build webbuild vet
#   lint         npm lint
#   go           npm test-go     (sharded: --shard I/N; packages balanced on
#                                 RG_GO_TIMINGS_FROM's record, else
#                                 scripts/release-gate-go-timings.json)
#   web          npm test-web test-electron test-mobile integration e2e
# CI splits static three ways, so its slow steps (generate ~280s, webbuild
# ~220s) run side by side instead of one after another:
#   generate     npm generate docs
#   webbuild     npm webbuild
#   compile      npm build vet
# A record needs every step, not a fixed set of parts: static, or generate +
# webbuild + compile (the RC train's rl-gate.sh runs the four above).
# npm is in every part: each is a fresh runner that needs node_modules.
# The go part records each package's `go test` seconds (go_seconds); the
# assembled record carries them all, for the next run's shard split.
#
# Every step is also a lane of forge's test record (forge test begin in the
# private checkout, joining the caller's FORGE_TEST_RUN when it set one), so
# each one's duration and CPU reach the control plane's test reporting: the
# test steps as test lanes (unit, frontend, integration, e2e), the hotfix
# gate's merge step as the merge gate's phases, and npm, generate, docs,
# lint, build, webbuild, vet, test-electron and test-mobile as lanes with no
# test results
# (`forge test capture --format none`; a pinned forge without it records only
# the test lanes). Lanes are stable, a fixed set
# (tools/test-affected/gate_record_test.go): a part, a shard or an attempt is
# never a lane of its own; one that finds its lane already in a shared run
# records it into a run beside it (record_step, go_test_run). The record
# never changes a step's result.
#
# Records: <git-common-dir>/release-gate/<sha>.{json,md} (outside every tree,
# shared by every worktree of the clone), and a git note on the commit under
# refs/notes/release-gate, pushed to origin so a release cut from another
# machine finds it (RELEASE_GATE_PUBLISH=0 keeps it local). `check` reads
# both, fetching the notes first.
#
#   RELEASE_GATE_DIR   where the private checkout lives (default
#                      ${XDG_CACHE_HOME:-~/.cache}/reliant-release-gate/<clone>);
#                      node_modules survive between runs, everything else is
#                      cleaned per run
#   FORGE_BIN          a prebuilt forge (must be the pin; check-forge-generate.sh refuses otherwise)
set -uo pipefail

STEPS=(npm generate docs lint build webbuild vet test-go test-web test-electron test-mobile integration e2e coverage)
PARTS=(static lint go web)
declare -A PART_STEPS=(
  [static]="npm generate docs build webbuild vet"
  [lint]="npm lint"
  [go]="npm test-go"
  [web]="npm test-web test-electron test-mobile integration e2e"
  # static, split three ways for CI (header).
  [generate]="npm generate docs"
  [webbuild]="npm webbuild"
  [compile]="npm build vet"
)
# The hotfix gate's steps (release-gate.sh hotfix).
HOTFIX_STEPS=(npm merge test-go)
NOTES_REF=refs/notes/release-gate
die() { printf 'release-gate: %s\n' "$*" >&2; exit 2; }

# This script, by absolute path: a hotfix's `check` runs it again on its base.
self="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
cd "$(git rev-parse --show-toplevel)" || exit 2
# This gate's own forge resolver (FORGE_BIN, a forge on PATH at the pin,
# `reliant forge`, or `go run …@<pin>`), run in the private checkout: the pin
# is that commit's, the resolver this one, which a checkout older than it lacks.
# (RG_FORGE_SH: a step recorded as a forge test lane re-enters this script in
# the private checkout, record_step, and keeps this resolver.)
forge_sh=${RG_FORGE_SH:-$PWD/scripts/forge.sh}
# This gate's own flake-quarantine reader, pointed at the private checkout
# (QUARANTINE_ROOT): the list judged is that commit's, read by its pinned forge.
quarantine_sh=$PWD/scripts/quarantine.sh
common=$(cd "$(git rev-parse --git-common-dir)" && pwd)
records="$common/release-gate"
mkdir -p "$records"
resolve() { git rev-parse --verify --quiet "$1^{commit}" || die "cannot resolve '$1'"; }

fetch_notes() {
  git fetch -q origin "+$NOTES_REF:refs/notes/release-gate-origin" 2>/dev/null || true
}
# record_of <sha>: the newest record (local file, else a note), or nothing.
record_of() {
  local sha=$1
  if [ -f "$records/$sha.json" ]; then cat "$records/$sha.json"; return; fi
  git notes --ref=release-gate show "$sha" 2>/dev/null && return
  git notes --ref=release-gate-origin show "$sha" 2>/dev/null
}
# recorded: every sha with a record anywhere, one per line (one git call per
# source, not one per commit: a walk of 200 commits stays instant).
recorded() {
  { ls "$records" 2>/dev/null | sed -n 's/^\([0-9a-f]\{40\}\)\.json$/\1/p'
    git notes --ref=release-gate list 2>/dev/null | cut -d' ' -f2
    git notes --ref=release-gate-origin list 2>/dev/null | cut -d' ' -f2
  } | sort -u
}
# A record certifies the run that wrote it. A step added to the gate since
# (webbuild, 2026-10-27) runs in the next record; an older green stays green,
# and `check` names what it predates (missing_steps).
result_of() { record_of "$1" | jq -r '.result // empty' 2>/dev/null | tail -1; }
kind_of() { record_of "$1" | jq -r '.kind // empty' 2>/dev/null | tail -1; }
# hotfix_green <sha>: a hotfix record's PASS stands only on top of a green base: its base
# is an ancestor of <sha> and passes `check` itself (a hotfix of a hotfix recurses, at most
# 10 deep). Sets HOTFIX_WHY when it does not stand.
HOTFIX_WHY=""
hotfix_green() {
  local sha=$1 base depth=${RG_HOTFIX_DEPTH:-0}
  base=$(record_of "$sha" | jq -r '.base // empty' 2>/dev/null | tail -1)
  [[ "$base" =~ ^[0-9a-f]{40}$ ]] && git merge-base --is-ancestor "$base" "$sha" 2>/dev/null \
    || { HOTFIX_WHY="its hotfix record names a base that is not its ancestor"; return 1; }
  [ "$depth" -lt 10 ] || { HOTFIX_WHY="hotfixes nest more than 10 deep"; return 1; }
  RG_HOTFIX_DEPTH=$((depth + 1)) "$self" check "$base" >/dev/null 2>&1 \
    || { HOTFIX_WHY="its hotfix base $(git rev-parse --short "$base") is not green"; return 1; }
}
# green <sha>: <sha>'s own record is a standing PASS (a hotfix record: on a green base).
green() {
  [ "$(result_of "$1")" = PASS ] || return 1
  [ "$(kind_of "$1")" != hotfix ] || hotfix_green "$1"
}
missing_steps() {
  local required
  required=$(printf '%s\n' "${STEPS[@]}" | jq -R . | jq -s .)
  record_of "$1" | jq -r --argjson required "$required" '$required - [.steps[]?.name] | join(", ")' 2>/dev/null | tail -1
}

publish() {
  local sha=$1 json=$2 i
  git notes --ref=release-gate add -f -m "$json" "$sha" || return 1
  [ "${RELEASE_GATE_PUBLISH:-1}" = 0 ] && return 0
  for i in 1 2 3; do
    git push -q origin "$NOTES_REF:$NOTES_REF" 2>/dev/null && { echo "release-gate: record published to origin $NOTES_REF"; return 0; }
    fetch_notes
    git notes --ref=release-gate merge -q -s cat_sort_uniq refs/notes/release-gate-origin 2>/dev/null || true
  done
  echo "release-gate: WARNING: could not push $NOTES_REF; the record is local to this clone ($records/$sha.json)" >&2
}

# release_metadata_only <from> <to>: every change is a release PR's own.
release_metadata_only() {
  local from=$1 to=$2 f
  while IFS= read -r f; do
    [ -z "$f" ] && continue
    case "$f" in
      docs/*|dev-docs/*|research/*|*.md) continue ;;
      electron/package.json)
        # Only the version may differ: a dependency change is not metadata.
        # (electron/pnpm-lock.yaml records no app version, so a release never
        # touches it.)
        node -e '
          const [a, b] = process.argv.slice(1).map(s => JSON.parse(s || "{}"));
          const strip = j => { delete j.version; return JSON.stringify(j); };
          process.exit(strip(a) === strip(b) ? 0 : 1);
        ' "$(git show "$from:$f" 2>/dev/null)" "$(git show "$to:$f" 2>/dev/null)" || return 1 ;;
      *) return 1 ;;
    esac
  done < <(git diff --name-only "$from" "$to")
  return 0
}

cmd_check() {
  local rev sha r a n=0
  rev=${1:-HEAD}; sha=$(resolve "$rev")
  fetch_notes
  r=$(result_of "$sha")
  if [ "$r" = PASS ] && [ "$(kind_of "$sha")" = hotfix ]; then
    if hotfix_green "$sha"; then
      echo "release-gate: $(git rev-parse --short "$sha") is green: its hotfix gate passed ($(record_of "$sha" | jq -r '.finished' | tail -1)) on top of the green $(record_of "$sha" | jq -r '.base[0:9]' | tail -1)"
      return 0
    fi
    echo "release-gate: $(git rev-parse --short "$sha")'s hotfix gate passed, but $HOTFIX_WHY" >&2
    return 3
  fi
  if [ "$r" = PASS ]; then
    echo "release-gate: $(git rev-parse --short "$sha") is green ($(record_of "$sha" | jq -r '.finished'))"
    local missing; missing=$(missing_steps "$sha")
    [ -z "$missing" ] || echo "release-gate: note: that record predates step(s) $missing, which it did not run" >&2
    return 0
  fi
  if [ "$r" = FAIL ]; then echo "release-gate: $(git rev-parse --short "$sha") is RED: $(record_of "$sha" | jq -r '[.steps[] | select(.result != "PASS") | .name] | join(", ")')" >&2; return 1; fi
  local -A have; local x; while read -r x; do have[$x]=1; done < <(recorded)
  for a in $(git rev-list --first-parent -n 50 "$sha^" 2>/dev/null); do
    n=$((n+1))
    [ -n "${have[$a]:-}" ] || continue
    r=$(result_of "$a")
    [ -z "$r" ] && continue
    # A hotfix record carries only while it stands (green).
    [ "$r" != PASS ] || green "$a" || r=UNPROVEN
    if [ "$r" = PASS ] && release_metadata_only "$a" "$sha"; then
      echo "release-gate: $(git rev-parse --short "$sha") carries the green of $(git rev-parse --short "$a"), $n commit(s) back: every change since is release metadata"
      return 0
    fi
    if [ "$r" = UNPROVEN ]; then
      echo "release-gate: no record for $(git rev-parse --short "$sha"); the newest recorded ancestor $(git rev-parse --short "$a") is a hotfix whose $HOTFIX_WHY" >&2
    elif [ "$r" = PASS ]; then
      echo "release-gate: no record for $(git rev-parse --short "$sha"); the newest green ancestor $(git rev-parse --short "$a") is $n commit(s) back and the changes since are not only release metadata" >&2
    else
      echo "release-gate: no record for $(git rev-parse --short "$sha"); the newest recorded ancestor $(git rev-parse --short "$a") is RED" >&2
    fi
    return 3
  done
  echo "release-gate: no record for $(git rev-parse --short "$sha") or its last 50 first-parent ancestors" >&2
  return 3
}

cmd_latest() {
  local ref sha
  ref=${1:-origin/main}
  [ "$ref" = origin/main ] && { git fetch -q origin main 2>/dev/null || true; }
  fetch_notes
  local -A have; local x; while read -r x; do have[$x]=1; done < <(recorded)
  for sha in $(git rev-list --first-parent -n 200 "$(resolve "$ref")"); do
    [ -n "${have[$sha]:-}" ] || continue
    green "$sha" && { echo "$sha"; return 0; }
  done
  echo "release-gate: no green record in the last 200 commits of $ref" >&2
  return 3
}

# cmd_coverage [<ref>]: the newest measured coverage on <ref>'s first parents.
cmd_coverage() {
  local ref sha p
  ref=${1:-origin/main}
  [ "$ref" = origin/main ] && { git fetch -q origin main 2>/dev/null || true; }
  fetch_notes
  local -A have; local x; while read -r x; do have[$x]=1; done < <(recorded)
  for sha in $(git rev-list --first-parent -n 200 "$(resolve "$ref")"); do
    [ -n "${have[$sha]:-}" ] || continue
    p=$(record_of "$sha" | jq -r '.coverage.percent // empty' 2>/dev/null | tail -1)
    [ -n "$p" ] || continue
    echo "release-gate: $(git rev-parse --short "$sha")'s record measured ${p}% Go coverage" >&2
    echo "$p"; return 0
  done
  echo "release-gate: no record in the last 200 commits of $ref measured Go coverage" >&2
  return 3
}

# selected_steps prints, one per line, the steps a run executes: its part's,
# the hotfix gate's, or every step, narrowed to RG_ONLY. npm is the dependency
# of every other step (each part starts with it, PART_STEPS): the private
# checkout has no node_modules of its own, so a step selected without it failed
# as a red ("dependencies are not installed", typecheck rc 127; obs 84bc5326).
# So it joins any RG_ONLY. A name that is no step is refused: it used to run
# nothing and report the run green.
selected_steps() {
  local part=$1 hbase=$2 s
  local -a steps
  if [ -n "$part" ]; then read -r -a steps <<<"${PART_STEPS[$part]}"; else steps=("${STEPS[@]}"); fi
  [ -z "$hbase" ] || steps=("${HOTFIX_STEPS[@]}")
  if [ -z "${RG_ONLY:-}" ]; then
    printf '%s\n' "${steps[@]}"
    return 0
  fi
  for s in ${RG_ONLY//,/ }; do
    [[ " ${steps[*]} " == *" $s "* ]] || die "RG_ONLY names '$s', which is not a step (${steps[*]})"
  done
  for s in "${steps[@]}"; do
    if [ "$s" = npm ] || [[ ",$RG_ONLY," == *",$s,"* ]]; then echo "$s"; fi
  done
}

# release-gate.sh steps [--part <part>]: print what `run` would execute.
cmd_steps() {
  local part=""
  if [ "${1:-}" = --part ]; then
    part=${2:-}
    [ -n "${PART_STEPS[$part]:-}" ] || die "unknown part '$part' (${!PART_STEPS[*]})"
  fi
  selected_steps "$part" ""
}

cmd_run() {
  local force=0 rev sha snap t0 rc fail=0 s e step json steps_json md slot_wait part="" shard="" steps hbase="" res reason timings
  while [ $# -gt 0 ]; do
    case "$1" in
      --force) force=1; shift ;;
      --hotfix-base) hbase=${2:-}; shift 2 || die "--hotfix-base needs a commit" ;;
      --part) part=${2:-}; shift 2 || die "--part needs a name" ;;
      --shard) shard=${2:-}; shift 2 || die "--shard needs I/N" ;;
      *) break ;;
    esac
  done
  if [ -n "$part" ]; then
    [ -n "${PART_STEPS[$part]:-}" ] || die "unknown part '$part' (${!PART_STEPS[*]})"
    [ -n "${RG_ONLY:-}" ] && die "RG_ONLY and --part do not combine"
  fi
  if [ -n "$shard" ]; then
    [[ "$shard" =~ ^([1-9][0-9]*)/([1-9][0-9]*)$ ]] && [ "${BASH_REMATCH[1]}" -le "${BASH_REMATCH[2]}" ] || die "--shard must be I/N with 1 <= I <= N (got '$shard')"
    [ "$part" = go ] || die "only --part go is sharded"
  fi
  local selected
  selected=$(selected_steps "$part" "$hbase") || exit 2
  rev=${1:-}
  if [ -z "$rev" ]; then git fetch -q origin main || die "cannot fetch origin main"; rev=origin/main; fi
  sha=$(resolve "$rev")
  fetch_notes
  if [ -n "$hbase" ]; then
    [ -z "$part" ] && [ -z "${RG_ONLY:-}" ] || die "a hotfix gate is never run in parts or with RG_ONLY"
    hbase=$(resolve "$hbase")
    [ "$hbase" != "$sha" ] && git merge-base --is-ancestor "$hbase" "$sha" \
      || die "hotfix: $(git rev-parse --short "$hbase") is not a strict ancestor of $(git rev-parse --short "$sha"): a hotfix commit is prod's commit plus picks"
    "$self" check "$hbase" >/dev/null 2>&1 \
      || die "hotfix: the base $(git rev-parse --short "$hbase") is not green (release-gate.sh check); a hotfix narrows the gate only on top of a green"
  fi
  # A green record is reused only when it answers the question asked: a full
  # PASS answers both a full and a hotfix run; a hotfix PASS answers only a
  # hotfix run on the same base (whose greenness was checked just above), never
  # a full run, which then runs the whole gate rather than reporting the narrow
  # one as green. Race runs always execute: existing records do not certify
  # race coverage, and main normally already has a non-race PASS by nightfall.
  local rkind
  rkind=$(kind_of "$sha")
  if [ "$force" = 0 ] && [ -z "${RG_RACE:-}" ] && [ -z "${RG_ONLY:-}" ] && [ "$(result_of "$sha")" = PASS ] \
    && { [ "$rkind" != hotfix ] || { [ -n "$hbase" ] && [ "$(record_of "$sha" | jq -r '.base // empty' | tail -1)" = "$hbase" ]; }; }; then
    echo "release-gate: $(git rev-parse --short "$sha") already has a green record (--force re-runs it)"; return 0
  fi
  # One heavy slot for the whole run; every step nests inside it.
  # Any forge will do (scripts/forge.sh --machine): slots are machine-wide.
  local slotforge
  read -r -a slotforge <<<"$("$forge_sh" --machine --which 2>/dev/null || true)"
  if [ "${#slotforge[@]}" -gt 0 ] && [ -z "${FORGE_SLOT_HELD:-}" ] && [ -z "${RG_IN_SLOT:-}" ] && "${slotforge[@]}" machine slot status --class heavy >/dev/null 2>&1; then
    RG_SLOT_T0=$(date +%s) RG_IN_SLOT=1 exec "${slotforge[@]}" machine slot run --class heavy -- "$0" run $([ "$force" = 1 ] && echo --force) ${part:+--part "$part"} ${shard:+--shard "$shard"} ${hbase:+--hotfix-base "$hbase"} "$sha"
  fi
  t0=$(date +%s); slot_wait=$(( t0 - ${RG_SLOT_T0:-$t0} ))
  snap=${RELEASE_GATE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/reliant-release-gate/$(echo "$common" | md5sum | cut -c1-8)}/snap
  mkdir -p "$(dirname "$snap")"
  exec 9>"$(dirname "$snap")/run.lock"
  flock -n 9 || die "another release-gate run holds $(dirname "$snap")/run.lock"
  if [ ! -e "$snap/.git" ]; then
    git worktree add -q --detach "$snap" "$sha" || die "cannot create the private checkout $snap"
  fi
  (cd "$snap" && git checkout -q --detach -f "$sha" && git clean -q -ffdx -e node_modules) || die "cannot check out $sha in $snap"
  # This run's own directory, never another's: the parts of one sha run side
  # by side (rl-gate.sh) and can start in the same second, and a step's
  # markers ($L/npm-failed, $L/go-timeouts) judge only this run's steps.
  local L
  L=$(mktemp -d "$records/run-$(git rev-parse --short=12 "$sha").$(date -u +%Y%m%dT%H%M%SZ)${part:+.$part${shard:+-${shard%/*}of${shard#*/}}}.XXXXXX") \
    || die "cannot create a log directory under $records"
  echo "release-gate: $(git log --oneline -1 "$sha" | cut -c1-100)"
  echo "release-gate: private checkout $snap, logs $L (queued ${slot_wait}s for a heavy slot)"
  # The flake quarantine of the commit judged (ci/quarantine/, scripts/quarantine.sh):
  # every step's go test (test-go, integration, e2e, the hotfix merge gate's
  # test phase) skips the tests it names, through the GOFLAGS each step
  # exports, so a quarantined test cannot turn the record red. The record and
  # its summary name them (quarantined). A reader that fails runs every test.
  local rg_goflags qskip
  rg_goflags=$(QUARANTINE_ROOT="$snap" bash "$quarantine_sh" goflags "${GOFLAGS:+$GOFLAGS }-trimpath") \
    || rg_goflags="${GOFLAGS:+$GOFLAGS }-trimpath"
  qskip=$(sed -n 's/^.*-skip=\([^ ]*\).*$/\1/p' <<<"$rg_goflags")
  [ -z "$qskip" ] || echo "release-gate: quarantined (go test -skip): $qskip"
  steps_json="[]"
  mapfile -t steps <<<"$selected"
  # Every step records into ONE run of forge's test record in the private
  # checkout (.forge/tests/runs/<id>/), or into $FORGE_TEST_RUN when the
  # caller began one (forge test begin joins it): the test steps as test
  # lanes (test-go as unit, test-web as frontend, integration, e2e;
  # scripts/test-capture.sh), the merge step as the merge gate's phases, and
  # the rest as lanes with no test results (record_step). The record never
  # changes a step's result. On main, ci.yml's test-upload job sends the
  # parts' runs to the control plane (forge test report --upload).
  local test_run="" none_lanes=0
  if [ "${FORGE_TESTS:-}" != off ]; then
    test_run=$(cd "$snap" && "$forge_sh" test begin 2>/dev/null) && [ -d "$test_run" ] || test_run=""
    # A lane with no test results needs the private checkout's pinned forge
    # to record one (`forge test capture --format none`); an older pin runs
    # those steps unrecorded, as before.
    # grep -c, not -q: -q stops reading, and under pipefail the help's SIGPIPE
    # would read as "no".
    [ -n "$test_run" ] && (cd "$snap" && "$forge_sh" test capture --help 2>&1) | grep -c -- '--format.*none' >/dev/null && none_lanes=1
    [ -z "$test_run" ] || echo "release-gate: steps record into $test_run$([ "$none_lanes" = 1 ] || echo " (test lanes only: this forge records no lane without test results)")"
  fi
  for step in "${steps[@]}"; do
    s=$(date +%s)
    echo "release-gate: [$(date -u +%H:%M:%SZ)] $step ..."
    (cd "$snap" && export GOFLAGS="$rg_goflags" FORGE_NO_MERGE_DRIVER=1 RG_GO_SHARD="$shard" RG_HOTFIX_BASE="$hbase" RG_STEPS="${steps[*]}" && { [ -z "$test_run" ] || export FORGE_TEST_RUN="$test_run"; } && record_step "$step") >"$L/$step.log" 2>&1
    rc=$?; e=$(date +%s)
    # A step's result: PASS, FAIL, or (exit 3) UNJUDGED: the coverage step
    # when a Go package timed out, so the floor had no whole run to judge, or
    # a step that needs node_modules the npm step failed to install (its
    # $L/<step>.unjudged, npm_unjudged). Not PASS, so the record is red, but
    # the red is test-go's timeout or npm's install, never a coverage drop or
    # the step's code (control-plane's rc.sh names only FAIL steps as causes).
    res=FAIL reason=""
    [ "$rc" = 0 ] && res=PASS
    [ "$step" = coverage ] && [ "$rc" = 3 ] && res=UNJUDGED reason="a Go package timed out: no whole run to judge"
    [ "$rc" = 3 ] && [ -s "$L/$step.unjudged" ] && res=UNJUDGED reason=$(cat "$L/$step.unjudged")
    [ "$step" = test-go ] && [ -s "$L/go-failures" ] && reason="failed: $(go_failures_text <"$L/go-failures")"
    [ "$step" = test-go ] && [ -s "$L/go-timeouts" ] && reason="${reason:+$reason; }timed out (host/budget): $(paste -sd, "$L/go-timeouts")"
    # Still FAIL: a lint cut short proves nothing. The findings it did reach are
    # in the log.
    [ "$step" = lint ] && [ "$res" = FAIL ] && grep 'Timeout exceeded: try increasing it by passing --timeout' "$L/lint.log" >/dev/null && reason="golangci-lint ran out of time (run.timeout in .golangci.yml): not every package was linted"
    [ "$res" = PASS ] || fail=1
    echo "release-gate: $step $([ "$res" = PASS ] && echo PASS || echo "$res (rc $rc; $L/$step.log)")${reason:+: $reason} in $((e - s))s"
    # forge's own lane timings (`⏱  lint took ...`, on stderr even under
    # --quiet), in this output and the record's step, so a slow lint says
    # where its time went without a rerun by hand.
    timings=$(grep -m1 -o '⏱ *lint took .*' "$L/$step.log" 2>/dev/null | sed 's/^⏱ *//' || true)
    [ -z "$timings" ] || echo "release-gate: $step: $timings"
    # What failed, in this log too (a CI job log shows only this output).
    [ "$res" = PASS ] || grep -E '^(--- FAIL|FAIL[[:space:]]|panic: test timed out|test-go: |coverage: )' "$L/$step.log" 2>/dev/null | head -40 | sed 's/^/  /'
    steps_json=$(jq -c --arg n "$step" --arg r "$res" --arg why "$reason" --arg t "$timings" --argjson s $((e - s)) '. + [{name: $n, result: $r, seconds: $s} + (if $why != "" then {reason: $why} else {} end) + (if $t != "" then {timings: $t} else {} end)]' <<<"$steps_json")
  done
  e=$(date +%s)
  # What the next run's go shards balance on (go_shard_packages), and which
  # timings this shard split on, so assemble can refuse shards that disagreed.
  local go_extra='{}'
  if [ -f "$L/test-go.log" ]; then
    go_extra=$(go_package_seconds <"$L/test-go.log" | jq -c --arg split "$(cat "$L/go-split" 2>/dev/null)" '{go_seconds: .} + (if $split != "" then {go_split: $split} else {} end)')
  fi
  # test_go's timeouts (packages still timed out after their one rerun) and
  # reruns: assemble reads go_timeouts to leave the coverage floor unjudged.
  if [ -s "$L/go-timeouts" ]; then
    go_extra=$(jq -c --rawfile t "$L/go-timeouts" '. + {go_timeouts: ($t | split("\n") | map(select(. != "")))}' <<<"$go_extra")
  fi
  if [ -s "$L/go-reruns" ]; then
    go_extra=$(jq -c --slurpfile r "$L/go-reruns" '. + {go_reruns: $r[0]}' <<<"$go_extra")
  fi
  # test_go's failures that were not timeouts, with their failed tests: the
  # step log stays on the gate's host, so without these a red record names
  # nothing a fixer elsewhere can act on (control-plane#4817).
  if [ -s "$L/go-failures" ]; then
    go_extra=$(jq -c --slurpfile f "$L/go-failures" '. + {go_failures: $f[0]}' <<<"$go_extra")
  fi
  # The coverage step's measurement (run_step coverage), for `release-gate.sh coverage`.
  if [ -s "$L/coverage.json" ]; then
    go_extra=$(jq -c --slurpfile c "$L/coverage.json" '. + {coverage: $c[0]}' <<<"$go_extra")
  fi
  json=$(jq -cn --arg sha "$sha" --arg r "$([ "$fail" = 0 ] && echo PASS || echo FAIL)" --argjson steps "$steps_json" --argjson go "$go_extra" \
    --arg started "$(date -u -d "@$t0" +%Y-%m-%dT%H:%M:%SZ)" --arg finished "$(date -u -d "@$e" +%Y-%m-%dT%H:%M:%SZ)" \
    --argjson seconds $((e - t0)) --argjson slot_wait "$slot_wait" --arg forge "$(sed -n 's/^forge_version:[[:space:]]*//p' "$snap/forge.yaml" | head -1)" \
    --arg host "$(hostname)" --arg by "$(git config user.email || whoami)" \
    --arg hbase "$hbase" --arg q "$qskip" \
    '{sha: $sha, result: $r, started: $started, finished: $finished, seconds: $seconds, slot_wait_seconds: $slot_wait, forge: $forge, host: $host, by: $by, steps: $steps} + $go
     + (if $hbase != "" then {kind: "hotfix", base: $hbase} else {} end)
     + (if $q != "" then {quarantined: $q} else {} end)')
  md=$( {
    echo "### release-gate: $(git rev-parse --short "$sha") $([ "$fail" = 0 ] && echo PASSED || echo FAILED)${hbase:+ (the hotfix gate, on top of $(git rev-parse --short "$hbase"))}"
    echo
    echo "| step | result | seconds |"
    echo "|---|---|---|"
    jq -r '.steps[] | "| \(.name) | \(.result)\(if .reason then ": " + .reason else "" end) | \(.seconds) |"' <<<"$json"
    echo
    jq -r 'select(.coverage) | "coverage: \(.coverage.percent)% of Go statements (floor \(.coverage.floor)%)\n"' <<<"$json"
    jq -r 'select(.go_reruns) | "reruns (a timed-out package, once): \(.go_reruns | to_entries | map("\(.key) \(.value)") | join(", "))\n"' <<<"$json"
    jq -r 'select(.quarantined) | "quarantined (go test -skip): \(.quarantined)\n"' <<<"$json"
    echo "wall: $((e - t0))s after ${slot_wait}s queued for a heavy slot; forge $(jq -r .forge <<<"$json")"
  } )
  echo; echo "$md"
  if [ -n "${RG_ONLY:-}" ]; then echo "release-gate: RG_ONLY run: not recorded"; return "$fail"; fi
  if [ -n "$part" ]; then
    local pf="$records/$sha.part-$part${shard:+-${shard%/*}of${shard#*/}}.json"
    jq -c --arg part "$part" --arg shard "$shard" '. + {part: $part, shard: $shard}' <<<"$json" >"$pf"
    echo "release-gate: part record $pf (not a release record: \`$0 assemble\` composes the parts)"
    # The part's Go cover profiles, unioned into one file beside the part
    # record, for assemble's coverage step. Never a stale one: an earlier run
    # of this part's file goes first, so a part that recorded none leaves none.
    rm -f "${pf%.json}.cover.out"
    local -a profiles=()
    [ -z "$test_run" ] || mapfile -t profiles < <(cover_profiles "$test_run")
    if [ "${#profiles[@]}" -gt 0 ]; then
      if (cd "$snap" && bash scripts/coverage-floor.sh merge "${profiles[@]}") >"${pf%.json}.cover.out"; then
        echo "release-gate: Go cover profile ${pf%.json}.cover.out (${#profiles[@]} lane(s))"
      else
        rm -f "${pf%.json}.cover.out"; echo "release-gate: WARNING: could not merge this part's cover profiles" >&2
      fi
    fi
    return "$fail"
  fi
  echo "$json" >"$records/$sha.json"; echo "$md" >"$records/$sha.md"
  publish "$sha" "$json"
  return "$fail"
}

# cmd_assemble <sha> <part.json>...: the parts CI ran in parallel, as one
# record. Fails closed (exit 2, nothing written) unless every part is present,
# every shard of a sharded part exactly once, and every step ran on <sha>; a
# step's result is FAIL if any part's run of it failed.
cmd_assemble() {
  local sha parts json md p want got
  [ $# -ge 1 ] || die "usage: $0 assemble <sha> <part.json>..."
  sha=$(resolve "$1"); shift
  fetch_notes
  if [ "$(result_of "$sha")" = PASS ]; then
    echo "release-gate: $(git rev-parse --short "$sha") already has a green record"; return 0
  fi
  [ $# -ge 1 ] || die "no part records for $(git rev-parse --short "$sha") (run the parts: ${PARTS[*]})"
  parts=$(jq -cs . "$@") || die "unreadable part record(s)"
  [ "$(jq --arg s "$sha" 'all(.[]; .sha == $s)' <<<"$parts")" = true ] || die "a part record is not of $sha"
  # Every part that ran, exactly once; a sharded part as one complete set
  # 1/N..N/N. Which parts is free (static, or CI's generate + webbuild +
  # compile): the step check below is what requires the whole gate.
  for p in $(jq -r '[.[].part] | unique | .[]' <<<"$parts"); do
    [ -n "${PART_STEPS[$p]:-}" ] || die "unknown part '$p' in the part records; nothing recorded"
    got=$(jq -r --arg p "$p" '[.[] | select(.part == $p) | .shard] | sort_by(split("/") | map(tonumber? // 0)) | join(",")' <<<"$parts")
    want=$(jq -r --arg p "$p" '[.[] | select(.part == $p) | .shard] as $s
      | if ($s | length) == 0 then "(none)"
        elif $s == [""] then ""
        else ($s[0] | split("/")[1] | tonumber) as $n | [range(1; $n + 1) | "\(.)/\($n)"] | join(",") end' <<<"$parts")
    [ "$got" = "$want" ] || die "part $p: ran [${got:-unsharded}], want [${want:-exactly one unsharded run}]; nothing recorded"
  done
  # Shards that balanced on different timings split the packages differently:
  # some package may have run in no shard. Fail closed rather than record it.
  [ "$(jq '[.[] | select(.part == "go") | .go_split // ""] | unique | length <= 1' <<<"$parts")" = true ] \
    || die "the go shards split the packages on different timings ($(jq -r '[.[] | select(.part == "go") | "\(.shard): \(.go_split // "none")"] | join(", ")' <<<"$parts")); nothing recorded"
  # The coverage step (header): the union of the Go cover profiles the parts
  # left beside their records, judged against <sha>'s own floor. Fails closed:
  # a go part or shard with no profile measured nothing for its packages.
  local f c cov_result=FAIL cov_json=null cov_s cov_missing="" cov_tmp
  local -a profiles=()
  cov_s=$(date +%s)
  for f in "$@"; do
    c="${f%.json}.cover.out"
    if [ -s "$c" ]; then
      profiles+=("$c")
    elif [ "$(jq -r .part "$f")" = go ]; then
      cov_missing+=" go$(jq -r 'if .shard != "" then " " + .shard else "" end' "$f")"
    fi
  done
  cov_tmp=$(mktemp -d)
  echo "release-gate: coverage (${#profiles[@]} part profile(s))"
  # A go part whose package timed out (go_timeouts, test_go) left a partial
  # profile: the floor is unjudged, never a drop. The record is red anyway,
  # on test-go, which names the timeout.
  local timeouts
  timeouts=$(jq -r '[.[] | .go_timeouts // [] | .[]] | unique | join(",")' <<<"$parts")
  if [ -n "$timeouts" ]; then
    cov_result=UNJUDGED
    echo "coverage: UNJUDGED: $timeouts timed out in test-go, so the run measured no coverage for it; the floor judges a complete run only (the failure is test-go's timeout, a host/budget failure, not a coverage drop)"
    [ "${#profiles[@]}" -eq 0 ] || echo "coverage: (for reference, the partial union: $(bash scripts/coverage-floor.sh measure "${profiles[@]}" 2>&1))"
  elif [ -n "$cov_missing" ]; then
    echo "coverage: FAIL: no Go cover profile beside the part record of:$cov_missing (a part leaves <part record>.cover.out when its test lanes recorded; FORGE_TESTS=off or a failed \`forge test begin\` records none)"
  elif [ "${#profiles[@]}" -eq 0 ]; then
    echo "coverage: FAIL: no part left a Go cover profile"
  elif ! git show "$sha:coverage-floor.txt" >"$cov_tmp/floor" 2>/dev/null; then
    echo "coverage: FAIL: $(git rev-parse --short "$sha") has no coverage-floor.txt"
  elif COVERAGE_FLOOR_FILE="$cov_tmp/floor" COVERAGE_FLOOR_NAME=coverage-floor.txt \
    bash scripts/coverage-floor.sh check --json-out "$cov_tmp/coverage.json" "${profiles[@]}"; then
    cov_result=PASS
  fi
  [ -s "$cov_tmp/coverage.json" ] && cov_json=$(cat "$cov_tmp/coverage.json")
  rm -rf "$cov_tmp"
  json=$(jq -c --argjson steps "$(printf '%s\n' "${STEPS[@]}" | jq -R . | jq -s .)" \
    --arg forge "$(git show "$sha:forge.yaml" 2>/dev/null | sed -n 's/^forge_version:[[:space:]]*//p' | head -1)" \
    --arg by "$(git config user.email || whoami)" \
    --argjson covstep "$(jq -cn --arg r "$cov_result" --argjson s $(($(date +%s) - cov_s)) '{name: "coverage", result: $r, seconds: $s} + (if $r == "UNJUDGED" then {reason: "a Go package timed out: no whole run to judge"} else {} end)')" \
    --argjson coverage "$cov_json" '
    . as $parts
    | ([$parts[].steps[], $covstep] | group_by(.name) | map({key: .[0].name, value: .}) | from_entries) as $ran
    | ($steps - ($ran | keys)) as $missing
    | if ($missing | length) > 0 then error("steps no part ran: \($missing | join(", "))") else . end
    | ([$parts[].started] | min) as $started | ([$parts[].finished] | max) as $finished
    | {sha: $parts[0].sha,
       result: (if all($parts[].steps[], $covstep; .result == "PASS") then "PASS" else "FAIL" end),
       started: $started, finished: $finished,
       seconds: (($finished | fromdate) - ($started | fromdate)),
       slot_wait_seconds: ([$parts[].slot_wait_seconds] | max),
       forge: $forge, host: ([$parts[].host] | unique | join(",")), by: $by,
       parts: [$parts[] | {part, shard, seconds, result}],
       go_seconds: ([$parts[].go_seconds // {}] | add),
       # A step FAILs when any part failed it; else it is PASS only when
       # every part passed it, and otherwise what they said (UNJUDGED).
       steps: [$steps[] as $n | $ran[$n] | {name: $n,
         result: ([.[].result] | if all(. == "PASS") then "PASS" elif any(. == "FAIL") then "FAIL" else map(select(. != "PASS"))[0] end),
         seconds: ([.[].seconds] | max)}
         + ([.[].reason // empty] | unique | if length > 0 then {reason: join("; ")} else {} end)]}
      + (if $coverage then {coverage: $coverage} else {} end)
      + ([$parts[].go_timeouts // [] | .[]] | unique | if length > 0 then {go_timeouts: .} else {} end)
      + ([$parts[].go_reruns // {}] | add | if length > 0 then {go_reruns: .} else {} end)
      + ([$parts[].go_failures // {}] | add | if length > 0 then {go_failures: .} else {} end)
      + ([$parts[].quarantined // empty] | unique | if length > 0 then {quarantined: join(" ")} else {} end)' <<<"$parts") || die "cannot assemble the parts (above)"
  md=$( {
    echo "### release-gate: $(git rev-parse --short "$sha") $([ "$(jq -r .result <<<"$json")" = PASS ] && echo PASSED || echo FAILED) (assembled from $(jq '.parts | length' <<<"$json") parallel parts)"
    echo
    echo "| part | result | seconds |"
    echo "|---|---|---|"
    jq -r '.parts[] | "| \(.part)\(if .shard != "" then " " + .shard else "" end) | \(.result) | \(.seconds) |"' <<<"$json"
    echo
    echo "| step | result | seconds (slowest part) |"
    echo "|---|---|---|"
    jq -r '.steps[] | "| \(.name) | \(.result)\(if .reason then ": " + .reason else "" end) | \(.seconds) |"' <<<"$json"
    echo
    jq -r 'select(.coverage) | "coverage: \(.coverage.percent)% of Go statements (floor \(.coverage.floor)%)\n"' <<<"$json"
    jq -r 'select(.go_reruns) | "reruns (a timed-out package, once): \(.go_reruns | to_entries | map("\(.key) \(.value)") | join(", "))\n"' <<<"$json"
    jq -r 'select(.quarantined) | "quarantined (go test -skip): \(.quarantined)\n"' <<<"$json"
    echo "wall: $(jq -r .seconds <<<"$json")s from the first part's start to the last's finish; forge $(jq -r .forge <<<"$json")"
  } )
  echo "$md"
  echo "$json" >"$records/$sha.json"; echo "$md" >"$records/$sha.md"
  publish "$sha" "$json"
  [ "$(jq -r .result <<<"$json")" = PASS ]
}

# go_package_seconds: `go test` output on stdin -> {"<import path>": <whole
# seconds, at least 1>} for every package that reported a time (ok or FAIL).
go_package_seconds() {
  awk -F'\t' '$1 ~ /^(ok|FAIL)[[:space:]]*$/ && $3 ~ /^[0-9.]+s/ { s = $3 + 0; print $2 "\t" (s < 1 ? 1 : int(s + 0.5)) }' \
    | jq -Rn '[inputs | split("\t") | {key: .[0], value: (.[1] | tonumber)}] | from_entries'
}

# record_go_seconds <sha>: the go_seconds of <sha>'s record (the newest one
# that has any), or nothing.
record_go_seconds() {
  record_of "$1" | jq -cs '[.[] | .go_seconds // empty | select(type == "object" and length > 0)] | last // empty' 2>/dev/null
}

cmd_go_timings_source() {
  local sha x
  fetch_notes
  local -A have; while read -r x; do have[$x]=1; done < <(recorded)
  for sha in $(git rev-list --first-parent -n 200 "$(resolve "${1:-HEAD}")"); do
    [ -n "${have[$sha]:-}" ] || continue
    [ -n "$(record_go_seconds "$sha")" ] && { echo "$sha"; return 0; }
  done
  return 0
}

cmd_go_timings() {
  local from
  from=$(cmd_go_timings_source "${1:-HEAD}")
  [ -n "$from" ] || die "no record in the last 200 first-parent commits carries go package seconds"
  echo "release-gate: go package seconds of $(git rev-parse --short "$from")'s record" >&2
  record_go_seconds "$from" | jq -S .
}

# go_timings: the package seconds a shard balances on. RG_GO_TIMINGS_FROM's
# record (CI's Lanes job picks one sha for every shard of a run), else the
# committed scripts/release-gate-go-timings.json.
go_timings() {
  local t=""
  [ -n "${RG_GO_TIMINGS_FROM:-}" ] && t=$(record_go_seconds "$RG_GO_TIMINGS_FROM")
  if [ -n "$t" ]; then echo "$t"; return; fi
  [ -z "${RG_GO_TIMINGS_FROM:-}" ] || echo "test-go: ${RG_GO_TIMINGS_FROM:0:12}'s record has no go package seconds; balancing on scripts/release-gate-go-timings.json" >&2
  cat scripts/release-gate-go-timings.json 2>/dev/null || echo '{}'
}

# go_shard_packages: with RG_GO_SHARD=I/N, this shard's packages (1-based I),
# longest-processing-time first on go_timings' `go test -race` package
# seconds (a package with no entry weighs the median); ties break on the path,
# so every shard given the same timings computes the same split. Packages with
# no test files are split too, at weight 1 (their compile): `go test -cover`
# reports them at 0%, as ./... does, so a sharded run's coverage counts the
# same statements as an unsharded one. It writes the timings' digest to $L/go-split
# for assemble to compare across shards. Without RG_GO_SHARD, ./... .
go_shard_packages() {
  [ -n "${RG_GO_SHARD:-}" ] || { echo ./...; return; }
  local i=${RG_GO_SHARD%/*} n=${RG_GO_SHARD#*/} timings
  timings=$(go_timings)
  [ -z "${L:-}" ] || jq -cS . <<<"$timings" | sha256sum | cut -c1-16 >"$L/go-split"
  go list -f '{{.ImportPath}} {{if or .TestGoFiles .XTestGoFiles}}1{{else}}0{{end}}' ./... \
    | jq -rRn --argjson w "$timings" --argjson i "$((i - 1))" --argjson n "$n" '
      [inputs | select(length > 0) | split(" ") | {p: .[0], t: (.[1] == "1")}] as $pkgs
      | ([$w[]] | sort) as $known
      | (if ($known | length) > 0 then $known[($known | length) / 2 | floor] else 1 end) as $median
      | [$pkgs[] | {p: .p, s: (if .t then ($w[.p] // $median) else 1 end)}]
      | sort_by(-.s, .p)
      | reduce .[] as $x ({load: [range($n) | 0], of: {}};
          (.load | to_entries | min_by(.value) | .key) as $k
          | .load[$k] += $x.s
          | .of[$x.p] = $k)
      | .of | to_entries[] | select(.value == $i) | .key'
}

# hotfix_packages: with RG_HOTFIX_BASE, every package (./<dir>) with a .go file the
# hotfix changed since its base, that still exists.
hotfix_packages() {
  git diff --name-only "$RG_HOTFIX_BASE" HEAD -- '*.go' | xargs -r -n1 dirname | sort -u \
    | while read -r d; do [ -d "$d" ] && printf './%s\n' "$d"; done \
    | xargs -r go list -f '{{.Dir}}' 2>/dev/null | sed "s|^$PWD|.|" | sort -u
}

# none_lane <step>: the lane a step with no test results records as, or
# nothing for a step that records itself (the test steps' lanes, the merge
# gate's phases) or reads this run's own state (coverage: $L, the run's
# profiles; seconds). The step's own name: lanes are stable (header).
none_lane() {
  case "$1" in
    npm|generate|docs|lint|build|webbuild|vet|test-electron|test-mobile) echo "$1" ;;
  esac
}

# none_run <lane>: the run a none lane records into: this run, unless the
# lane is already in it, then the run beside it named for this part (and
# shard), <run>-<part>[-<I>of<N>] (all: no part). npm runs in every part,
# and a caller's FORGE_TEST_RUN may hold several parts, at once or one after
# another; a run holds one capture per lane (a second one replaces the
# first). The claim is atomic (scripts/test-capture.sh claim).
none_run() {
  bash scripts/test-capture.sh claim "$test_run" "$1" "${part:-all}${shard:+-${shard%/*}of${shard#*/}}"
}

# record_step <step>: run_step, in the private checkout, recorded as a lane
# with no test results of this run when the forge records one (none_lanes):
# `forge test capture --format none` runs this script again (_step), which
# runs the step with the environment it has unrecorded. Capture passes the
# output through and exits with the step's status, so the step's result,
# log and reason are the same either way. The re-entry is a new process: it
# sees only what is passed here, this resolver (RG_FORGE_SH) and this run's
# log directory (RG_STEP_LOGS, the $L whose markers npm_failed writes and
# npm_unjudged reads; unset, every such step died "L: unbound variable",
# main red #2005).
record_step() {
  local lane=""
  [ "${none_lanes:-0}" = 1 ] && lane=$(none_lane "$1")
  [ -n "$lane" ] || { run_step "$1"; return; }
  RG_FORGE_SH=$forge_sh RG_STEP_LOGS=$L "$forge_sh" test capture --format none --run "$(none_run "$lane")" --lane "$lane" -- bash "$self" _step "$1"
}

run_step() {
  case "$1" in
    npm)
      # Every frontend installs even after one fails: a failed one is named in
      # $L/npm-failed, and each step that needs its node_modules reports itself
      # UNJUDGED naming the install (npm_unjudged) instead of a FAIL of its own,
      # which blamed the code for the install (generate, webbuild, test-web and
      # test-electron, a cascade of misleading reds behind the one cause).
      local d scripts rc=0
      local -a dirs=(frontends/web electron tools/protoc-gen-es)
      # The native app's tree is over a gigabyte and one step reads it, so the
      # other parts (each a fresh runner) do not install it.
      [[ " ${RG_STEPS:-} " != *" test-mobile "* ]] || dirs+=(frontends/mobile)
      for d in "${dirs[@]}"; do
        # The install follows the checkout's own lockfile, not this runner's:
        # a hotfix gates a production commit that may predate the move to
        # pnpm (#3019), whose frontends carry package-lock.json and no
        # pnpm-lock.yaml. A frontend the checkout does not have is skipped;
        # one with a package.json but no lockfile cannot install frozen.
        [ -f "$d/package.json" ] || continue
        scripts=--ignore-scripts; [ "$d" = electron ] && scripts=
        # Current when the install's own stamp is newer than the lockfile
        # (pnpm: node_modules/.modules.yaml, touched after a no-op install,
        # which pnpm 12 leaves alone; npm: its node_modules/.package-lock.json
        # copy) and, for electron, its postinstall also fetched the binary its
        # tests load (node_modules/electron/path.txt). As scripts/merge-gate.sh
        # does: without it every electron test fails "Electron failed to
        # install correctly" (release gate a2783da3, 10 of 315).
        if [ -f "$d/pnpm-lock.yaml" ]; then
          if [ "$d/node_modules/.modules.yaml" -nt "$d/pnpm-lock.yaml" ] \
            && { [ "$d" != electron ] || [ -f "$d/node_modules/electron/path.txt" ]; }; then
            continue
          fi
          pnpm install --dir "$d" --frozen-lockfile $scripts --config.confirmModulesPurge=false --reporter=silent || { npm_failed "$d"; rc=1; continue; }
          touch "$d/node_modules/.modules.yaml"
        elif [ -f "$d/package-lock.json" ]; then
          if [ "$d/node_modules/.package-lock.json" -nt "$d/package-lock.json" ] \
            && { [ "$d" != electron ] || [ -f "$d/node_modules/electron/path.txt" ]; }; then
            continue
          fi
          npm ci --prefix "$d" $scripts --no-audit --no-fund --loglevel=error || { npm_failed "$d"; rc=1; continue; }
        else
          echo "npm: $d has a package.json but neither pnpm-lock.yaml nor package-lock.json"; npm_failed "$d"; rc=1
        fi
      done
      return "$rc" ;;
    generate) npm_unjudged generate tools/protoc-gen-es && return 3; task generate:check ;;
    docs) task generate:docs:check ;;
    lint)
      # Both runs, even after the first fails: chained, a Go lint finding hid
      # every static-export and SEO finding until the next round.
      local rc=0
      "$forge_sh" lint --quiet --no-fix --skip-frontends || rc=1
      "$forge_sh" lint --quiet --no-fix --static-export --seo || rc=1
      return "$rc" ;;
    build) go build ./... ;;
    # The task runs its lint and its production build each even when the
    # other fails, and verify-bundle only over a build that succeeded
    # (Taskfile.yml).
    webbuild) npm_unjudged webbuild frontends/web && return 3; task build:web:verify ;;
    vet) bash scripts/vet.sh --model-only ./... ;;
    merge)
      # The merge gate against the hotfix's base, every dependent of a change included.
      MG_REACH=all bash scripts/merge-gate.sh --base "$RG_HOTFIX_BASE" ;;
    test-go)
      local pkgs
      if [ -n "${RG_HOTFIX_BASE:-}" ]; then
        pkgs=$(hotfix_packages | tr '\n' ' ')
        [ -n "${pkgs// /}" ] || { echo "test-go: the hotfix changes no Go package"; return 0; }
      else
        pkgs=$(go_shard_packages | tr '\n' ' ')
      fi
      [ -n "${pkgs// /}" ] || { echo "test-go: shard $RG_GO_SHARD is empty; lower the shard count"; return 1; }
      echo "test-go${RG_GO_SHARD:+ shard $RG_GO_SHARD}: $(wc -w <<<"$pkgs") package pattern(s)"
      # A FAIL, not UNJUDGED, though no test ran: the pin may be the commit's
      # fault (a forge that does not build), and control-plane names a red's
      # causes by its FAIL steps and reads only their logs as evidence.
      pinned_forge_bin || { echo "test-go: FAILED before any test ran: could not build the pinned forge (go.mod's github.com/reliant-labs/forge/cmd/forge), which the tests that run forge need"; return 1; }
      # shellcheck disable=SC2086 # one word per package
      test_go $pkgs ;;
    test-web) npm_unjudged test-web frontends/web && return 3; task test:web ;;
    test-electron) npm_unjudged test-electron electron && return 3; task test:electron ;;
    test-mobile) npm_unjudged test-mobile frontends/mobile && return 3; task test:mobile ;;
    integration) test_integration ;;
    e2e) test_e2e ;;
    coverage)
      # Every Go lane this run recorded (scripts/test-capture.sh: test-go's
      # unit, integration, e2e), and test-go's runs beside it (go_test_run),
      # unioned and held to the floor (header).
      local -a profiles=()
      # A package that timed out wrote no profile: the union is partial, and
      # the floor judges only a whole run. Unjudged (exit 3), never a drop;
      # the red is test-go's, which names the package (test_go).
      if [ -s "$L/go-timeouts" ]; then
        echo "coverage: UNJUDGED: $(paste -sd, "$L/go-timeouts") timed out in test-go, so this run measured no coverage for it; the floor judges a complete run only (the failure is test-go's timeout, a host/budget failure, not a coverage drop)"
        return 3
      fi
      [ -z "${test_run:-}" ] || mapfile -t profiles < <(cover_profiles "$test_run")
      if [ "${#profiles[@]}" -eq 0 ]; then
        echo "coverage: no Go cover profile in this run's test record${test_run:+ ($test_run)}: the test lanes ran unrecorded (FORGE_TESTS=off, or \`forge test begin\` failed), so nothing was measured"
        return 1
      fi
      bash scripts/coverage-floor.sh check --json-out "$L/coverage.json" "${profiles[@]}" ;;
    *) echo "unknown step $1"; return 2 ;;
  esac
}

# npm_failed <dir>: the npm step could not install <dir> (npm_unjudged).
npm_failed() {
  echo "npm: the install of $1 failed; the steps that need its node_modules report UNJUDGED"
  echo "$1" >>"$L/npm-failed"
}
# npm_unjudged <step> <dir>...: true, having said so and written <step>'s
# reason to $L/<step>.unjudged (cmd_run reads it on exit 3), when the npm
# step could not install one of the <dir>s the step needs. Run anyway, the
# step would fail on the missing node_modules: a red naming the code, not
# the install the npm step already failed on.
npm_unjudged() {
  local step=$1 d bad=""; shift
  for d in "$@"; do
    grep -qxF "$d" "$L/npm-failed" 2>/dev/null && bad="${bad:+$bad, }$d"
  done
  [ -n "$bad" ] || return 1
  echo "npm install of $bad failed" >"$L/$step.unjudged"
  echo "$step: UNJUDGED, not run: the npm install of $bad failed (the npm step's log), and this step needs it"
}

# go_budgets: "<import path> <seconds>" for every package
# scripts/go-test-budgets.txt declares a budget of its own.
go_budgets() {
  [ -f scripts/go-test-budgets.txt ] || return 0
  awk '!/^[[:space:]]*(#|$)/ && NF >= 2 && $2 ~ /^[1-9][0-9]*$/ { print $1, $2 }' scripts/go-test-budgets.txt
}

# lane_packages <jq filter> <lane dir>...: the packages the lanes' raw
# `go test -json` streams (<lane>/results.json, forge test capture) select.
lane_packages() {
  local filter=$1 d; shift
  for d in "$@"; do
    [ -s "$d/results.json" ] || continue
    jq -rR "fromjson? | select(type == \"object\") | $filter | .Package // empty" "$d/results.json" 2>/dev/null
  done | sort -u
}
# A package whose test binary hit -timeout (Go prints this, then the goroutines),
# or that go test killed itself a minute past -timeout because the binary was
# too starved to reach its own panic (main at 5c63cf9db: internal/db,
# handlers/chat and runtime/activities/handlers, read as test failures).
timed_out_packages() { lane_packages 'select(.Action == "output" and ((.Output // "") | startswith("panic: test timed out after") or startswith("*** Test killed with quit: ran too long")))' "$@"; }
# A package whose output shows the shared test Postgres going away under it:
# the server refusing connections as it shuts down (SQLSTATE 57P01
# admin_shutdown, 57P03 "the database system is shutting down"), or
# tools/pgtest-check finding no server that can serve a database. The server
# is forge pgtest's, shared by every test process of the user on the host;
# v1.57.0-rc.1's lane lost it at 02:06 and every DB-backed test still running
# failed on it, in 51 packages, while the 38 of them rerun alone (for a
# timeout) all passed. Once it is gone, pgtest's connects are refused or reset
# and a clone's pool is closed under it: main at 7ca6ee2ed lost it at 21:28 and
# its failed tests named all four, while two packages' binaries panicked in
# pgtest on the server's nil *sql.DB (pg_panicked_packages).
pg_lost_packages() {
  local re='SQLSTATE 57P0[13]|pgtest-check: FAILED|pgtest: .*failed to connect to .*: (connect: connection refused|read: connection reset by peer)|test database \(template [^)]*\): sql: database is closed'
  { attributed_failure_packages "$re" "$@"
    pg_panicked_packages "$re" "$@"; } | sort -u
}
# pg_panicked_packages <loss regex> <lane dir>...: a pgtest nil-DB panic
# explains interrupted tests, not independently completed failures. tRunner
# flushes --- FAIL: for the panic victim and its parents immediately before the
# panic output; other running tests get synthetic fail events without that
# output. Earlier completed failures must carry their own database-loss evidence
# (possibly from a failed descendant). Only the final contiguous FAIL-output
# chain (the victim and its ancestors, in either order) belongs to the panic;
# a preceding sibling failure is independent even if it printed nothing else.
pg_panicked_packages() {
  local re=$1 d; shift
  for d in "$@"; do
    [ -s "$d/results.json" ] || continue
    jq -srR --arg re "$re" '
      [split("\n")[] | fromjson? | select(type == "object")]
      | group_by(.Package)[]
      | . as $events
      | select(any(.[]; .Action == "output" and ((.Output // "") | test("^database/sql\\.\\(\\*DB\\)\\.[A-Za-z]+\\(0x0,"))))
      | select(any(.[]; .Action == "output" and ((.Output // "") | startswith("github.com/reliant-labs/forge/pkg/pgtest."))))
      | [range(0; length) as $i | select(.[$i].Action == "output" and
          ((.[$i].Output // "") | startswith("panic:"))) | $i][0] as $panic
      | select($panic != null)
      | (reduce $events[0:$panic][] as $e ([];
          if $e.Action == "run" then []
          elif $e.Action != "output" then .
          elif (($e.Output // "") | test("^\\s*--- FAIL:")) then
            if length > 0 and all(.[]; . as $t |
                startswith($e.Test + "/") or ($e.Test | startswith($t + "/")))
            then . + [$e.Test]
            else [$e.Test] end
          else [] end)) as $victims
      | [$events[] | select(.Action == "fail" and (.Test // "") != "") | .Test] | unique as $failed
      | [$events[] | select(.Action == "output" and ((.Output // "") | test($re)))
         | .Test as $t | select($failed | index($t)) | $t] as $hit
      | select(all($failed[]; . as $t |
          any($hit[]; . == $t or startswith($t + "/")) or
          (any($events[]; .Action == "run" and .Test == $t) and
           (any($victims[]; . == $t) or
            (any($events[]; .Action == "output" and .Test == $t and
              ((.Output // "") | test("^\\s*--- FAIL:"))) | not)))))
      | $events[0].Package' "$d/results.json" 2>/dev/null
  done | sort -u
}
# A package whose output says a scenario's wall-clock budget ran out with no
# loop spinning: the host's time, not the workflow (the scenario runner's
# HostTimeBudgetMarker, internal/workflow/scenario/runner). Rerun once, alone,
# like a timeout: main went red on 2026-12-15 for one such failure at gate load
# 160-230 while the 10 packages that timed out beside it passed their reruns.
host_budget_packages() { attributed_failure_packages '\[host-time-budget\]' "$@"; }
# attributed_failure_packages <jq regex> <lane dir>...: the packages in which
# EVERY failed test printed output matching the regex. A failed parent may
# inherit the evidence of a failed descendant, but output from a passing test
# or from the package itself explains no failure: a host signature beside an
# unrelated failure in the same package is a mixed failure, retained unrerun.
attributed_failure_packages() {
  local re=$1 d; shift
  for d in "$@"; do
    [ -s "$d/results.json" ] || continue
    jq -srR --arg re "$re" '
      [split("\n")[] | fromjson? | select(type == "object")]
      | group_by(.Package)[]
      | . as $events
      | [ .[] | select(.Action == "fail" and (.Test // "") != "") | .Test ] | unique as $failed
      | [$events[] | select(.Action == "output" and ((.Output // "") | test($re)))
         | .Test as $t | select($failed | index($t)) | $t] as $hit
      | select(($failed | length) > 0)
      | select(all($failed[]; . as $t | any($hit[]; . == $t or startswith($t + "/"))))
      | $events[0].Package' "$d/results.json" 2>/dev/null
  done | sort -u
}
# A package that failed (a test, its binary, its build).
failed_packages() { lane_packages 'select(.Action == "fail" and (.Test // "") == "")' "$@"; }

# go_failures <packages, one per line> <lane dir>...: the record's
# go_failures, {package: [its failed top-level tests]}, for the given
# packages. A package that failed with no failed test (its build, its test
# binary) maps to [].
go_failures() {
  local pkgs=$1 d; shift
  for d in "$@"; do
    [ -s "$d/results.json" ] && cat "$d/results.json"
  done | jq -cnR --arg pkgs "$pkgs" '
    ($pkgs | split("\n") | map(select(. != ""))) as $p
    | [inputs | fromjson? | select(type == "object" and .Action == "fail" and (.Test // "") != "")
       | select(.Test | contains("/") | not) | {Package, Test}] as $failed
    | reduce $p[] as $k ({}; .[$k] = ([$failed[] | select(.Package == $k) | .Test] | unique))'
}
# go_failures_text: a go_failures document (stdin) as one line, for the
# step's reason: "pkg (TestA, TestB); pkg2", at most 10 tests a package.
go_failures_text() {
  jq -r 'to_entries | map(.key + (if (.value | length) > 0 then " (" + (.value[:10] | join(", ")) + (if (.value | length) > 10 then ", …" else "" end) + ")" else "" end)) | join("; ")'
}

# go_test_run <attempt>: the run of forge's test record one `task test` of
# test_go records into, always as lane unit. "" is the step's own run,
# $FORGE_TEST_RUN; budget-1 (the budgeted packages, run together after it)
# and rerun-<n> (the n-th rerun) are runs of their own beside it,
# $FORGE_TEST_RUN-budget-1 and $FORGE_TEST_RUN-rerun-<n> (forge test begin
# makes a run of a directory $FORGE_TEST_RUN names that has none yet). Lanes
# are stable: a budgeted package is a shard of lane unit and a rerun an
# attempt of it, never a lane of their own, since a commit's merged coverage
# grows with its lanes (control-plane#5335: up to 27 lanes a commit
# OOM-killed its workers). A run holds one capture per lane (a second one
# replaces the first), so each extra capture of unit goes into a run of its
# own. The control plane merges a commit's runs by lane, and a rerun that
# passes where the first attempt failed, on the same tree, is a flake signal
# on unit. No $FORGE_TEST_RUN (FORGE_TESTS=off): "", each `task test`
# unrecorded as before.
go_test_run() { [ -z "${FORGE_TEST_RUN:-}" ] || echo "$FORGE_TEST_RUN${1:+-$1}"; }
# cover_profiles <run>: the Go cover profiles of <run>'s lanes and of the
# runs test_go recorded beside it (go_test_run).
cover_profiles() { ls "$1"/*/cover.out "$1"-*/*/cover.out 2>/dev/null; }

# go_test_lane <run> <timeout or ""> <package>...: `task test` into lane unit
# of <run> (go_test_run; "" leaves $FORGE_TEST_RUN as it is). -vet=off
# (GO_TEST_VET, Taskfile.yml): the vet step's `vet.sh ./...` vets every
# root-module package these test, test files included, and a record needs
# every step. A hotfix gate has no vet
# step, but its merge step's vet phase covers every package with a changed
# .go file. Not integration or e2e: their build tags select files ./...
# never vets. A <timeout> after `--` overrides the task's -timeout 300s.
go_test_lane() {
  local run=$1 to=$2; shift 2
  # shellcheck disable=SC2030 # the run of this one `task test`, on purpose
  ( [ -z "$run" ] || export FORGE_TEST_RUN="$run"
    GO_TEST_VET=${GO_TEST_VET--vet=off} task test TEST_LANE=unit GOTESTRACE="${RG_RACE:+-race}" -- ${to:+-timeout "$to"} "$@" )
}

# test_go <package>...: the test-go step.
#   1. The packages scripts/go-test-budgets.txt gives a budget run together,
#      in one go test after the rest, under the largest of their budgets (go
#      test takes one -timeout). One after another they took 637s of a gate's
#      1000s on 2 of its 48 cores (v1.82.0-rc.2, 2026-12-25). The rest run
#      under task test's 300s. The global budget never moves for one package.
#   2. A package that TIMED OUT is a host/budget failure, not a test failure:
#      it is named as one, written to $L/go-timeouts (the record's
#      go_timeouts; the coverage step is then unjudged, never a drop), and
#      rerun ONCE, alone, under its budget. When every failure of the step was
#      a timeout and every rerun passed, the step passes; the record keeps
#      what was rerun (go_reruns). A real failure is never rerun.
#   3. A package whose failed tests all report the shared test Postgres
#      going away (pg_lost_packages) is a host failure too: it is rerun once,
#      alone, like a timeout, on a server that answers. Its rerun must pass.
#      So is one whose binary panicked in pgtest on the lost server's nil
#      *sql.DB. Mixed or unattributable failures are retained without a rerun.
#   4. A package whose output carries the scenario runner's [host-time-budget]
#      marker (a scenario cut off by its wall-clock budget with no loop
#      spinning: host_budget_packages) is rerun once, alone, the same way.
# Without a test record (FORGE_TESTS=off) there is no event stream to tell a
# timeout from a failure, so a failure stays a failure.
test_go() {
  local p s i=0 rc=0 max=0 rest=() resolved
  local -A budget=()
  local -a budgeted=() runs=()
  while read -r p s; do budget[$p]=$s; done < <(go_budgets)
  if [ "${#budget[@]}" -gt 0 ] && resolved=$(go list "$@" 2>/dev/null); then
    for p in $resolved; do
      if [ -n "${budget[$p]:-}" ]; then budgeted+=("$p"); else rest+=("$p"); fi
    done
  fi
  # Nothing budgeted in this shard: the patterns exactly as given (go list
  # failing included: go test reports the error itself).
  [ "${#budgeted[@]}" -gt 0 ] || rest=("$@")
  if [ "${#rest[@]}" -gt 0 ]; then
    go_test_lane "$(go_test_run)" "" "${rest[@]}" || rc=1
    runs+=("")
  fi
  if [ "${#budgeted[@]}" -gt 0 ]; then
    for p in "${budgeted[@]}"; do [ "${budget[$p]}" -le "$max" ] || max=${budget[$p]}; done
    echo "test-go: ${#budgeted[@]} package(s) with a declared budget run together under the largest, ${max}s (scripts/go-test-budgets.txt): ${budgeted[*]}"
    go_test_lane "$(go_test_run budget-1)" "${max}s" "${budgeted[@]}" || rc=1
    runs+=(budget-1)
  fi
  [ "$rc" != 0 ] || return 0
  [ -n "${FORGE_TEST_RUN:-}" ] || return 1
  local -a dirs=() timed=() lost=() budget_hit=() failed=() rerun=() unexplained=()
  for p in "${runs[@]}"; do dirs+=("$(go_test_run "$p")/unit"); done
  mapfile -t timed < <(timed_out_packages "${dirs[@]}")
  mapfile -t failed < <(failed_packages "${dirs[@]}")
  mapfile -t lost < <(comm -12 <(printf '%s\n' "${failed[@]}") <(pg_lost_packages "${dirs[@]}") | comm -23 - <(printf '%s\n' "${timed[@]}") | grep -v '^$')
  mapfile -t budget_hit < <(comm -12 <(printf '%s\n' "${failed[@]}") <(host_budget_packages "${dirs[@]}") | comm -23 - <(printf '%s\n' "${timed[@]}" "${lost[@]}" | sort -u) | grep -v '^$')
  mapfile -t rerun < <(printf '%s\n' "${timed[@]}" "${lost[@]}" "${budget_hit[@]}" | grep -v '^$' | sort -u)
  mapfile -t unexplained < <(comm -23 <(printf '%s\n' "${failed[@]}") <(printf '%s\n' "${rerun[@]}") | grep -v '^$')
  if [ "${#rerun[@]}" -eq 0 ]; then
    test_go_failed "${dirs[@]}"
    return 1
  fi
  [ "${#timed[@]}" -eq 0 ] || echo "test-go: TIMED OUT (host/budget, not a test failure): ${timed[*]}"
  [ "${#lost[@]}" -eq 0 ] || echo "test-go: LOST THE SHARED TEST POSTGRES (host, not a test failure): ${lost[*]}"
  [ "${#budget_hit[@]}" -eq 0 ] || echo "test-go: A SCENARIO RAN OUT OF ITS WALL-CLOCK BUDGET (host time, not a test failure): ${budget_hit[*]}"
  local reruns='{}' r to run left=()
  i=0
  for p in "${rerun[@]}"; do
    i=$((i + 1)); to="${budget[$p]:-300}s"; run=$(go_test_run "rerun-$i")
    echo "test-go: rerunning $p once, alone, under ${to}"
    if go_test_lane "$run" "$to" "$p"; then
      r=PASS; echo "test-go: $p passed its one rerun"
    elif [ -n "$(timed_out_packages "$run/unit")" ]; then
      r=TIMEOUT; left+=("$p"); echo "test-go: $p timed out again on its rerun: give it a budget in scripts/go-test-budgets.txt or make it fast"
    else
      r=FAIL; unexplained+=("$p"); dirs+=("$run/unit"); echo "test-go: $p FAILED on its rerun (a test failure, not only a timeout)"
    fi
    reruns=$(jq -c --arg p "$p" --arg r "$r" '. + {($p): $r}' <<<"$reruns")
  done
  echo "$reruns" >"$L/go-reruns"
  [ "${#left[@]}" -eq 0 ] || printf '%s\n' "${left[@]}" >"$L/go-timeouts"
  if [ "${#unexplained[@]}" -gt 0 ]; then
    test_go_failed "${dirs[@]}"
    return 1
  fi
  [ "${#left[@]}" -eq 0 ]
}

# test_go_failed <lane dir>...: names test_go's $unexplained packages (failed,
# not by a timeout) with their failed tests, in the log and in $L/go-failures
# (the record's go_failures).
test_go_failed() {
  [ "${#unexplained[@]}" -gt 0 ] || return 0
  go_failures "$(printf '%s\n' "${unexplained[@]}")" "$@" >"$L/go-failures"
  echo "test-go: FAILED (not a timeout): $(go_failures_text <"$L/go-failures")"
}

# test_integration: the integration step. A package whose failed tests all
# report the shared test Postgres going away (pg_lost_packages) is a host
# failure here as in test_go: it is rerun once, alone, into a run of its own
# beside the step's (go_test_run rerun-integration-<n>, lane integration), and
# its rerun must pass. Any other failure is the step's and is never rerun
# (main at c45047e12: the server shut down under internal/gtm/assetstore's
# integration tests, 57P03, and only test-go knew to rerun that).
test_integration() { test_rerun_pg_lost integration test:integration; }

# test_e2e: the e2e step, judged as test_integration (main at b6da5bfd4: the
# shared server shut down under e2e/stories, 57P03, as the parallel lint part
# exited, at a commit that changed no code the stories run).
test_e2e() { test_rerun_pg_lost e2e test:e2e; }

# test_rerun_pg_lost <lane> <task>: `task <task>`, recorded as lane <lane>;
# a package whose failed tests all lost the shared test Postgres is rerun
# once, alone (go_test_run rerun-<lane>-<n>), and its rerun must pass.
test_rerun_pg_lost() {
  local lane=$1 tsk=$2
  task "$tsk" && return 0
  [ -n "${FORGE_TEST_RUN:-}" ] || return 1
  local dir="$FORGE_TEST_RUN/$lane" p r i=0 rc=0 reruns='{}'
  local -a failed=() lost=()
  mapfile -t failed < <(failed_packages "$dir")
  mapfile -t lost < <(comm -12 <(printf '%s\n' "${failed[@]}") <(pg_lost_packages "$dir") | grep -v '^$')
  # Nothing failed by name (the task itself), or a failure the server does not explain.
  [ "${#failed[@]}" -gt 0 ] && [ "${#lost[@]}" -eq "${#failed[@]}" ] || return 1
  echo "$lane: LOST THE SHARED TEST POSTGRES (host, not a test failure): ${lost[*]}"
  for p in "${lost[@]}"; do
    i=$((i + 1))
    echo "$lane: rerunning $p once, alone"
    if FORGE_TEST_RUN=$(go_test_run "rerun-$lane-$i") task "$tsk" -- "$p"; then
      r=PASS; echo "$lane: $p passed its one rerun"
    else
      r=FAIL; rc=1; echo "$lane: $p FAILED on its rerun"
    fi
    reruns=$(jq -c --arg p "$p" --arg r "$r" '. + {($p): $r}' <<<"$reruns")
  done
  [ ! -s "$L/go-reruns" ] || reruns=$(jq -c --slurpfile o "$L/go-reruns" '$o[0] + .' <<<"$reruns")
  echo "$reruns" >"$L/go-reruns"
  return "$rc"
}

# pinned_forge_bin builds the forge go.mod pins ONCE, before the Go tests, and
# exports it as FORGE_BIN, unless FORGE_BIN is already given. A test that runs
# forge (cmd/reliant/cmd's pinnedForge) otherwise builds it inside its own
# package's 5m budget: on a cold runner that build took 4m23s on main at
# 922d5ed89, and the package timed out (#2005). Building here spends the
# step's time, never a test's.
pinned_forge_bin() {
  [ -z "${FORGE_BIN:-}" ] || return 0
  local dir
  dir=$(mktemp -d "${TMPDIR:-/tmp}/release-gate-forge.XXXXXXXX") || return 1
  GOFLAGS=-trimpath go build -o "$dir/forge" github.com/reliant-labs/forge/cmd/forge || return 1
  export FORGE_BIN="$dir/forge"
}

sub=${1:-}; [ $# -gt 0 ] && shift
case "$sub" in
  run) cmd_run "$@" ;;
  steps) cmd_steps "$@" ;;
  check) cmd_check "$@" ;;
  latest) cmd_latest "$@" ;;
  coverage) cmd_coverage "$@" ;;
  show) record_of "$(resolve "${1:-HEAD}")" | jq . ;;
  assemble) cmd_assemble "$@" ;;
  hotfix)
    [ "${1:-}" = --base ] && [ -n "${2:-}" ] && [ -n "${3:-}" ] && [ $# -eq 3 ] || die "usage: $0 hotfix --base <base> <rev>"
    cmd_run --hotfix-base "$2" "$3" ;;
  go-timings-source) cmd_go_timings_source "$@" ;;
  go-timings) cmd_go_timings "$@" ;;
  # record_step's re-entry: one step in the private checkout (the working
  # directory), as run unrecorded, without the variables capture adds, and
  # with the run's log directory record_step passed (RG_STEP_LOGS).
  _step)
    [ -d "${RG_STEP_LOGS:-}" ] || die "_step $1: RG_STEP_LOGS names no log directory (record_step passes the run's \$L)"
    L=$RG_STEP_LOGS
    unset FORGE_TEST_LANE FORGE_TEST_LANE_DIR; run_step "$1" ;;
  -h|--help|"") sed -n '2,/^set -uo pipefail$/p' "$0" | sed '$d' ;;
  *) die "unknown command '$sub' (run, steps, check, latest, coverage, show, assemble, go-timings-source, go-timings, hotfix)" ;;
esac
