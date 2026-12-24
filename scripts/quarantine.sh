#!/usr/bin/env bash
# quarantine.sh — the Go tests the flake quarantine (ci/quarantine/) names, as
# the `go test -skip` every gate applies: the release gate (release-gate.sh,
# every step) and the merge gate (merge-gate.sh, every phase) export GOFLAGS
# through `goflags`, so a quarantined test can never turn a gate red.
#
#   quarantine.sh go-skip               the -skip regex, e.g. ^(TestA|TestB)$, or
#                                       nothing when no Go test is quarantined
#   quarantine.sh goflags "<GOFLAGS>"   <GOFLAGS> with any -skip= dropped and the
#                                       quarantine's -skip= added (never stacked;
#                                       unchanged but for that when none)
#
# The list is ci/quarantine/go/<package dir>/<Test>.yaml (ci/quarantine/README.md),
# one file per test, the name from the file NAME. An OVERDUE entry (past its
# expires_at) stays applied: the deadline is enforced by the deletion PR
# control-plane's pr sweep opens, never by letting the flake fail gates again
# (forge's semantics). CI_QUARANTINE_EXTRA names an overlay file of
# "<package>\t<Test>" lines, added to the committed list.
#
# The regex is the pinned forge's (`forge test quarantine skip-regex go`, run
# in the root through scripts/forge.sh, bounded by QUARANTINE_FORGE_TIMEOUT
# seconds, default 60), and the same rule read here when that forge cannot
# answer: not resolvable, failed, timed out, or printed no valid regex.
#
#   QUARANTINE_ROOT           the repository whose list is read (default this
#                             script's checkout); the release gate passes the
#                             private checkout of the commit it judges
#   QUARANTINE_FORGE          the forge executable (default <this dir>/forge.sh;
#                             empty: the local reader only)
#
# Self-test: scripts/test-quarantine.sh. bash 3.2 (macOS) safe: the merge gate
# runs on developer Macs.
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=${QUARANTINE_ROOT:-$(cd "$here/.." && pwd)}
forge_cmd=${QUARANTINE_FORGE-$here/forge.sh}
forge_timeout=${QUARANTINE_FORGE_TIMEOUT:-60}

# local_skip: the regex from the file names (overdue ones included) and the overlay.
local_skip() {
  local names
  names=$({
    [ -d "$root/ci/quarantine/go" ] && find "$root/ci/quarantine/go" -type f -name 'Test*.yaml' 2>/dev/null \
      | sed -e 's|.*/||' -e 's|\.yaml$||'
    if [ -n "${CI_QUARANTINE_EXTRA:-}" ] && [ -r "$CI_QUARANTINE_EXTRA" ]; then
      awk -F'\t' 'NF >= 2 { print $2 }' "$CI_QUARANTINE_EXTRA"
    fi
  } | awk '/^Test[A-Za-z0-9_]*$/' | LC_ALL=C sort -u | paste -sd'|' -)
  [ -z "$names" ] || printf '^(%s)$\n' "$names"
}

# forge_skip: the pinned forge's regex; fails when it cannot give one.
forge_skip() {
  local to out
  [ -n "$forge_cmd" ] || return 1
  to=$(command -v timeout || command -v gtimeout) || return 1
  out=$(cd "$root" && "$to" "$forge_timeout" "$forge_cmd" test quarantine skip-regex go 2>/dev/null) || return 1
  out=$(printf '%s' "$out" | tr -d '[:space:]')
  [ -z "$out" ] || [[ "$out" =~ ^\^\(Test[A-Za-z0-9_]*(\|Test[A-Za-z0-9_]*)*\)\$$ ]] || return 1
  [ -z "$out" ] || printf '%s\n' "$out"
}

go_skip() {
  forge_skip && return 0
  [ -z "$forge_cmd" ] || echo "quarantine: the pinned forge gave no skip-regex; read ci/quarantine/ here" >&2
  local_skip
}

case "${1:-}" in
  go-skip) go_skip ;;
  goflags)
    [ $# -eq 2 ] || { echo 'usage: quarantine.sh goflags "<GOFLAGS>"' >&2; exit 2; }
    out="" toks=()
    read -r -a toks <<<"$2"
    for f in ${toks[@]+"${toks[@]}"}; do
      case "$f" in -skip=* | --skip=*) ;; *) out="${out:+$out }$f" ;; esac
    done
    skip=$(go_skip)
    [ -z "$skip" ] || out="${out:+$out }-skip=$skip"
    printf '%s\n' "$out"
    ;;
  *) echo 'usage: quarantine.sh go-skip | goflags "<GOFLAGS>"' >&2; exit 2 ;;
esac
exit 0
