#!/usr/bin/env bash
# go-test-timeout.sh — the -timeout `task test` gives a run of these `go test`
# arguments: 300s, or the largest budget scripts/go-test-budgets.txt declares
# for a package they name (go test takes one -timeout).
#
#   scripts/go-test-timeout.sh [go test flags and packages...]
#
# A package is named by its path or by a <dir>/... above it, ./relative or by
# import path. A run of the whole module (no package, or ./...) keeps 300s: the
# global budget never moves for one package, and the release gate, which passes
# its own -timeout, runs the budgeted packages apart. The entries are read as
# release-gate.sh's go_budgets reads them.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
module=$(awk '$1 == "module" { print $2; exit }' go.mod)

max=300
for arg in "$@"; do
  case "$arg" in
    ./*) pattern="$module/${arg#./}" ;;
    "$module"/*) pattern=$arg ;;
    *) continue ;;
  esac
  pattern=${pattern%/}
  [ "$pattern" != "$module/..." ] || continue
  while read -r pkg seconds; do
    case "$pattern" in
      */...) [[ "$pkg/" == "${pattern%...}"* ]] || continue ;;
      *) [ "$pkg" = "$pattern" ] || continue ;;
    esac
    [ "$seconds" -le "$max" ] || max=$seconds
  done < <(awk '!/^[[:space:]]*(#|$)/ && NF >= 2 && $2 ~ /^[1-9][0-9]*$/ { print $1, $2 }' scripts/go-test-budgets.txt)
done
echo "${max}s"
