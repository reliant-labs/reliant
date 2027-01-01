#!/usr/bin/env bash
# golangci-lint over the Go packages BASE..HEAD changed, reporting only the
# findings in the files that diff changed (--new-from-rev --whole-files: a
# linter that reports a block on its first line, nestif in #1930, is missed
# when only the lines inside it changed; main's Lint job is whole-repo, so a
# changed file carries no backlog). ci.yml's
# `golangci` job runs it in the merge tier, beside test-short and checks, and
# `CI gate` needs it (owner, 2026-11-08: main went red on lint findings only
# the main-only Lint job saw, #1931 and #1930; issue #1947).
#
#   scripts/ci-golangci-changed.sh [--plan | --quick] [BASE]
#       BASE defaults to $CI_BASE, else the merge base of HEAD and origin/main.
#       --plan prints the packages and exits; nothing is loaded or installed.
#       --quick lints the same packages, same configs, with only the enabled
#       linters that need no whole-program analysis (QUICK below): a fail-fast
#       first pass, never the gate. control-plane's PR preflight runs it before
#       the steps that wait for a heavy slot, so a two-line revive finding is
#       reported in a minute instead of after the whole preflight.
#
# THE LINTER is the golangci-lint release CI pins
# (.github/actions/install-release-tool/action.yml's golangci-lint line). When
# PATH has no golangci-lint at that version, the script runs
# `scripts/ci-tools.sh --only golangci-lint .forge/tools/bin` (the machine's
# shared tool cache when an entry is ready there, else a sha256-checked
# download, into the checkout-local .forge/tools/cache where the shared root's
# writes do not last) and puts .forge/tools/bin first on PATH. So a fixer or
# check runner that calls it directly needs no golangci-lint installed.
#
# EXIT STATUS, a contract control-plane's scripts/pr/check.sh relies on (it
# detects this self-install by grepping this file for scripts/ci-tools.sh):
#   0    nothing to lint, or no finding
#   1    golangci-lint reported findings (or could not lint a package)
#   2    bad usage: an unresolvable BASE, go list failing, no pin to read
#   127  the pinned golangci-lint is not on PATH and could not be installed
#        (a failed download or checksum, a platform the action does not pin),
#        with one stderr line saying why: the lint was not judged
#
# Two configs, as the Lint job on main runs them. A changed package outside
# pkg/ is linted from the repo root under .golangci.yml; one under pkg/ (which
# the root config excludes) from pkg/, under pkg/.golangci.yml, which
# golangci-lint finds by walking up from its working directory. Both passes
# run, whatever the first one found.
#
# What it lints: every directory holding a changed .go file that is still a
# package of this module. Deleted directories, testdata (whose fixtures are
# often modules of their own), directories the go tool ignores (_x, .x) and
# any directory inside a nested module are dropped. The untagged runs skip a
# directory whose every file a build tag excludes.
#
# Build-tagged code: then, as the Lint job on main does, each pass
# scripts/golangci-tag-passes.sh lists (golangci-lint --build-tags=e2e,... from
# the root or pkg/) runs over the changed directories it names, so a change
# to an e2e or integration test, or one that breaks one, is linted before it
# merges. A directory two of those passes name (internal/cli: e2e and
# integration) is linted once, under the tags of both, when that finds the same
# (one_pass below); --quick and --plan keep a pass per tag set. No package and no tagged pass: it says so and exits 0 before
# loading anything.
#
# What it leaves to the Lint job on main: packages the diff did not touch,
# findings in files it did not change, go vet and the -tags e2e vet.
#
# On --plan, a package of a build-tagged pass prints as `  DIR (--build-tags=TAGS)`.
set -euo pipefail

plan=0 quick=0
case "${1:-}" in
  --plan) plan=1; shift ;;
  --quick) quick=1; shift ;;
esac

# QUICK: what --quick runs of the linters a config enables — golangci-lint's
# [fast] ones (syntax only), plus these, which read one package's syntax and
# types but run no SSA or whole-program pass. Measured over forge's
# internal/cli (2,139 files) on 2026-12-17: the quick set took 44s of CPU, the
# full config about 730s (staticcheck, unused, gocritic, errcheck, govet).
QUICK_TYPED=" revive misspell ineffassign forbidigo "
quick_set() { # the enabled linters --quick runs from this directory's config, comma-joined
  local list
  list=$(golangci-lint linters 2>&1) || { printf '%s\n' "$list" >&2; return 1; }
  awk -v typed="$QUICK_TYPED" '
    /^Enabled by your configuration linters:/ { on = 1; next }
    on && NF == 0 { exit }
    on { name = $1; sub(/:$/, "", name); if (index($0, "[fast") || index(typed, " " name " ")) print name }' <<<"$list" | paste -sd, -
}
# run_pass [--build-tags=TAGS] PKG...: one golangci-lint pass from the working directory.
run_pass() {
  local only=() set
  if ((quick)); then
    set=$(quick_set) || return 1
    if [[ -z $set ]]; then
      echo "  --quick: this config enables no quick linter; nothing to run"
      return 0
    fi
    echo "  --quick: $set"
    only=(--enable-only "$set")
  fi
  golangci-lint run "${only[@]}" --new-from-rev="$base" --whole-files "$@"
}
cd "$(git rev-parse --show-toplevel)"
if [[ -n "${1:-}" ]]; then
  base=$1
elif [[ -n "${CI_BASE:-}" ]]; then
  base=$CI_BASE
else
  base=$(git merge-base origin/main HEAD) || { echo "ci-golangci-changed: no merge base with origin/main; pass BASE" >&2; exit 2; }
fi
git rev-parse -q --verify "$base^{commit}" >/dev/null || { echo "ci-golangci-changed: cannot resolve base '$base' (fetch it)" >&2; exit 2; }

# Directories of changed (added, copied, modified, renamed) .go files, minus
# what the go tool ignores and anything under a nested go.mod. One awk, not a
# dirname per file.
nested=$(git ls-files '*/go.mod' | awk -F/ '{ NF--; print }' OFS=/ | paste -sd' ' -)
mapfile -t dirs < <(git diff --name-only --diff-filter=ACMR "$base" HEAD -- '*.go' |
  awk -F/ -v nested="$nested" '
    BEGIN { OFS = "/"; n = split(nested, mods, " ") }
    {
      if (NF == 1) { print "."; next }
      NF--
      if (("/" $0 "/") ~ /\/(testdata|_[^\/]*|\.[^\/]*)\//) next
      for (i = 1; i <= n; i++) if ($0 == mods[i] || index($0, mods[i] "/") == 1) next
      print
    }' | sort -u | while read -r d; do if [[ -d "$d" ]]; then echo "./$d"; fi; done)

pkgs=()
if ((${#dirs[@]})); then
  # A directory whose every file a build tag excludes is no package to lint.
  # -e reports such a directory as a package with an error and no files, so
  # the template drops it; anything that still fails go list (a toolchain it
  # cannot load, a broken go.mod) fails the gate rather than reading as
  # "nothing to lint". go list prints the physical directory; so does pwd -P.
  top=$(pwd -P)
  listed=$(go list -e -f '{{if or .GoFiles .CgoFiles .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' "${dirs[@]}") ||
    { echo "ci-golangci-changed: go list failed over the changed directories; cannot tell what to lint" >&2; exit 2; }
  mapfile -t pkgs < <(printf '%s\n' "$listed" | sed "s|^${top}\$|.|; s|^${top}/|./|" | awk 'NF' | sort -u)
fi
root=() lib=()
for p in "${pkgs[@]}"; do
  case "$p" in
    ./pkg | ./pkg/*) lib+=(".${p#./pkg}") ;;
    *) root+=("$p") ;;
  esac
done

# The build-tagged passes (scripts/golangci-tag-passes.sh: run directory,
# tags, packages), narrowed to the changed directories. A directory whose
# every file a tag excludes, dropped above, is linted here under its tag.
tagged=()
if ((${#dirs[@]})); then
  declare -A changed=()
  for d in "${dirs[@]}"; do changed[${d%/.}]=1; done
  passes=$(scripts/golangci-tag-passes.sh) ||
    { echo "ci-golangci-changed: scripts/golangci-tag-passes.sh failed; cannot tell what build-tagged code to lint" >&2; exit 2; }
  while read -ra p; do
    ((${#p[@]})) || continue
    keep=()
    for d in "${p[@]:2}"; do
      m=$d
      [[ ${p[0]} != pkg ]] || m=./pkg${d#.}
      [[ -z ${changed[$m]:-} ]] || keep+=("$d")
    done
    ((${#keep[@]} == 0)) || tagged+=("${p[0]} ${p[1]} ${keep[*]}")
  done <<<"$passes"
fi

if ((${#root[@]} + ${#lib[@]} + ${#tagged[@]} == 0)); then
  echo "ci-golangci-changed: no Go package of this module changed since $base; nothing to lint"
  exit 0
fi
echo "ci-golangci-changed: since $base, ${#root[@]} package(s) under .golangci.yml, ${#lib[@]} under pkg/.golangci.yml"
((${#tagged[@]} == 0)) || echo "ci-golangci-changed: and ${#tagged[@]} build-tagged pass(es) (scripts/golangci-tag-passes.sh)"
((${#root[@]} == 0)) || printf '  %s\n' "${root[@]}"
((${#lib[@]} == 0)) || printf '  pkg/%s\n' "${lib[@]#./}"
for t in "${tagged[@]}"; do
  read -ra p <<<"$t"
  for d in "${p[@]:2}"; do
    if [[ ${p[0]} == pkg ]]; then d=pkg/${d#./}; fi
    echo "  $d (--build-tags=${p[1]})"
  done
done
((plan == 0)) || exit 0

# The pinned golangci-lint (THE LINTER above): PATH's when it is the pin, else
# scripts/ci-tools.sh links it into .forge/tools/bin, which goes first on PATH.
pin=$(sed -n 's|^ *golangci-lint) set -- golangci/golangci-lint v\([^ ]*\) .*|\1|p' .github/actions/install-release-tool/action.yml)
[[ -n $pin ]] || { echo "ci-golangci-changed: no golangci-lint pin in .github/actions/install-release-tool/action.yml" >&2; exit 2; }
pin_re="version v?${pin//./\\.}( |$)"
at_pin() {
  local v
  v=$(golangci-lint version 2>/dev/null) || return 1
  [[ $v =~ $pin_re ]]
}
if ! at_pin; then
  tools_bin=$PWD/.forge/tools/bin
  tools_log=$(mktemp "${TMPDIR:-/tmp}/ci-golangci-tools.XXXXXX") || exit 2
  # Its log goes to stdout; stderr gets the one line saying why, if any.
  scripts/ci-tools.sh --only golangci-lint "$tools_bin" >"$tools_log" 2>&1 || true
  sed 's/^/  /' "$tools_log"
  export PATH="$tools_bin:$PATH"
  if ! at_pin; then
    why=$(grep -E 'did NOT match|FAILED|::error::' "$tools_log" | head -1 || true)
    why+=${why:+; }$(grep '^ci-tools:' "$tools_log" | grep -v '^ci-tools: NOT installed' | tail -1 || true)
    rm -f "$tools_log"
    echo "ci-golangci-changed: golangci-lint v$pin is not on PATH and scripts/ci-tools.sh could not install it: ${why:-no reason given} (forge tools install golangci-lint builds it)" >&2
    exit 127
  fi
  rm -f "$tools_log"
fi
golangci-lint version

# one_pass DIR PKG UNION TAGS...: 0 when one pass over PKG under UNION, the tags
# of every TAGS, can stand for a pass per TAGS. Every file a TAGS builds is in
# UNION's build, so none goes unlinted. PKG type-checks under UNION and under
# each TAGS alone, so no file behind one of them uses a name only another
# declares, and `unused` finds what the separate passes find. And what PKG
# depends on is the same source under both (same_deps): a dependency whose
# function returns an error under one TAGS and nothing under UNION would hide an
# errcheck finding. Anything else, a type error included, is left to the
# separate passes to report.
one_pass() (
  cd "$1" || exit 1
  pkg=$2 union=$3
  shift 3
  files() {
    go list -e -tags="$1" -f '{{range .GoFiles}}{{println .}}{{end}}{{range .CgoFiles}}{{println .}}{{end}}{{range .TestGoFiles}}{{println .}}{{end}}{{range .XTestGoFiles}}{{println .}}{{end}}' "$pkg"
  }
  self=$(go list -e -f '{{.Dir}}' "$pkg") || exit 1
  # The Go files of every package PKG and its tests depend on, as IMPORT|FILE.
  # A package rebuilt for PKG's test (IMPORT [PKG.test]) counts as itself.
  deps() {
    # shellcheck disable=SC2016 # a go list template, not shell
    go list -e -deps -test -tags="$1" -f '{{$p := .ImportPath}}{{$d := .Dir}}{{range .GoFiles}}{{$d}}|{{$p}}|{{$d}}/{{.}}{{println}}{{end}}{{range .CgoFiles}}{{$d}}|{{$p}}|{{$d}}/{{.}}{{println}}{{end}}' "$pkg" |
      awk -F'|' -v self="$self" 'NF && $1 != self { sub(/ \[.*/, "", $2); print $2 "|" $3 }' | LC_ALL=C sort -u
  }
  # same_deps ALONE JOINED: every package of ALONE has the same files in JOINED.
  # One difference is let through: a file that holds nothing but an unexported
  # true/false variable (pkg/testkit's lane_*.go). Its type is bool in both, and
  # no other file can make a constant of it, so linters read all other code of the
  # package the same. A constant is not let through: an unchanged file can
  # export it (const Enabled = lane), and a branch on it is folded away.
  same_deps() {
    local f
    while IFS= read -r f; do
      awk '/^[ \t]*(\/\/.*)?$/ { next }
        !pkg && /^package [A-Za-z0-9_]+$/ { pkg = 1; next }
        pkg && !flag && /^var [a-z_][A-Za-z0-9_]* = (true|false)$/ { flag = 1; next }
        { bad = 1; exit }
        END { exit bad || !flag }' "$f" || return 1
    done < <(LC_ALL=C comm -3 <(printf '%s\n' "$1") \
      <(awk -F'|' 'NR == FNR { in_alone[$1] = 1; next } $1 in in_alone' <(printf '%s\n' "$1") <(printf '%s\n' "$2")) | sed 's/^\t//; s/^[^|]*|//')
  }
  linted=$(files "$union") || exit 1
  joined_deps=$(deps "$union") || exit 1
  for t in "$@"; do
    built=$(files "$t") || exit 1
    [[ -z $(comm -13 <(sort -u <<<"$linted") <(sort -u <<<"$built")) ]] || exit 1
    alone_deps=$(deps "$t") || exit 1
    same_deps "$alone_deps" "$joined_deps" || exit 1
  done
  # One analyzer: go vet type-checks the package and its tests before it runs any.
  for t in "$union" "$@"; do go vet -atomic -tags="$t" "$pkg" >/dev/null 2>&1 || exit 1; done
)
# join_passes: moves each directory that more than one tagged pass names, and
# one_pass accepts, out of those passes into one under all their tags.
join_passes() {
  local -A sets=() joined=()
  local t d key union left=() p=()
  for t in "${tagged[@]}"; do
    read -ra p <<<"$t"
    for d in "${p[@]:2}"; do sets["${p[0]} $d"]+="${p[1]} "; done
  done
  for key in "${!sets[@]}"; do
    read -ra p <<<"${sets[$key]}"
    ((${#p[@]} > 1)) || continue
    union=$(printf '%s\n' "${p[@]}" | tr ',' '\n' | LC_ALL=C sort -u | paste -sd, -)
    ! one_pass "${key%% *}" "${key#* }" "$union" "${p[@]}" || joined[$key]=$union
  done
  for t in "${tagged[@]}"; do
    read -ra p <<<"$t"
    local keep=()
    for d in "${p[@]:2}"; do [[ -n ${joined["${p[0]} $d"]:-} ]] || keep+=("$d"); done
    ((${#keep[@]} == 0)) || left+=("${p[0]} ${p[1]} ${keep[*]}")
  done
  for key in "${!joined[@]}"; do left+=("${key%% *} ${joined[$key]} ${key#* }"); done
  tagged=("${left[@]}")
}
# Whether passes can be joined is asked beside the untagged passes, which do not
# depend on it: over internal/cli the answer took 59 to 209 s, and no linter ran
# meanwhile. No answer leaves every pass as it was.
join_pid="" join_out=""
if ((!quick && ${#tagged[@]} > 1)); then
  join_out=$(mktemp "${TMPDIR:-/tmp}/ci-golangci-join.XXXXXX") || exit 2
  (join_passes && printf '%s\n' "${tagged[@]}") >"$join_out" &
  join_pid=$!
fi
rc=0
if ((${#root[@]})); then
  echo "── golangci-lint (root, .golangci.yml)"
  run_pass "${root[@]}" || rc=1
fi
if ((${#lib[@]})); then
  echo "── golangci-lint (pkg/, pkg/.golangci.yml)"
  (cd pkg && run_pass "${lib[@]}") || rc=1
fi
if [[ -n $join_pid ]]; then
  if wait "$join_pid"; then mapfile -t tagged <"$join_out"; fi
  rm -f "$join_out"
fi
for t in "${tagged[@]}"; do
  read -ra p <<<"$t"
  echo "── golangci-lint --build-tags=${p[1]} ($([[ ${p[0]} == pkg ]] && echo pkg/, pkg/.golangci.yml || echo root, .golangci.yml))"
  (cd "${p[0]}" && run_pass --build-tags="${p[1]}" "${p[@]:2}") || rc=1
done
exit "$rc"
