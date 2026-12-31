#!/usr/bin/env bash
# ci-gofmt.sh — fail when a git-tracked .go file outside testdata is not in
# gofmt's canonical form. Run from the repository root (or pass it as $1).
#
# WHY A CHECK OF ITS OWN. `forge lint` AUTO-FIXES formatting by default before
# it gates. That is the right default for a user, and it is exactly why an
# unformatted file on main is expensive here: every agent and contributor who
# runs `forge lint` gets the same unrelated files rewritten in their working
# tree, and the churn rides into whatever PR they open next. The linter cannot
# catch it, because the linter is the thing that silently repairs it; this
# reports instead of fixing.
#
# It is part of main's Lint job (ci.yml `lint`) and of `scripts/gate.sh lint`
# (lane gofmt_clean). It was internal/fmtguard's TestTrackedGoFilesAreGofmtClean
# until 2026-12-15: as a unit test it ran under -race in a test shard and took
# ~160s of it on main's gate; `gofmt -l` over the same files takes seconds.
#
# testdata is skipped: fixtures there are inputs to formatters and linters
# under test, and some are deliberately unformatted.
set -euo pipefail
cd "${1:-.}"
gofmt_bin=gofmt
if goroot=$(go env GOROOT 2>/dev/null) && [[ -x $goroot/bin/gofmt ]]; then
  gofmt_bin=$goroot/bin/gofmt
fi
command -v "$gofmt_bin" >/dev/null 2>&1 || { echo "gofmt is not on PATH (it ships with the Go toolchain)" >&2; exit 2; }
mapfile -d '' files < <(git ls-files -z -- '*.go' ':(exclude,glob)**/testdata/**')
# Tracked but deleted in this working tree: not ours to judge.
present=()
for f in "${files[@]}"; do
  [[ -f $f ]] && present+=("$f")
done
((${#present[@]})) || { echo "ci-gofmt: checked no files; a check that inspects nothing certifies everything" >&2; exit 1; }
# gofmt -l prints the files that differ; a file that does not parse is an
# error on stderr and a non-zero exit.
rc=0
bad=$(printf '%s\0' "${present[@]}" | xargs -0 "$gofmt_bin" -l) || rc=$?
if [[ -n $bad || $rc != 0 ]]; then
  [[ -z $bad ]] || {
    echo "not gofmt-clean (an unformatted file on main is rewritten by every \`forge lint\` run, so the diff lands in unrelated PRs):"
    while IFS= read -r f; do echo "  $f"; done <<<"$bad"
    echo "fix: gofmt -w $(tr '\n' ' ' <<<"$bad")"
  }
  exit 1
fi
echo "ci-gofmt: ${#present[@]} tracked Go files are gofmt-clean"
