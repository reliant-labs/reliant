#!/usr/bin/env bash
# check-sdk-replace.sh — main's go.mod builds the app against THIS tree's Go SDK:
#
#     replace github.com/reliant-labs/reliant/sdk/go => ./sdk/go
#
# (reliant#2824; go.mod's comment above the line says why). Without it the app
# compiles against the published SDK its require line pins, not the sdk/go
# `forge generate` just rewrote, so any PR that changes a public proto plus the
# app code using it fails `forge generate` and the build.
#
#   scripts/check-sdk-replace.sh               go.mod must carry the replace
#                                              (CI on main and on a PR into it)
#   scripts/check-sdk-replace.sh --base <rev>  only a change that DROPS it fails:
#                                              <rev>'s go.mod carries it and this
#                                              tree's does not (the merge gate,
#                                              which also judges a prod hotfix
#                                              line, whose base is a release
#                                              commit that carries none)
#
# Only a release commit drops the line (scripts/sdk-release-pin.sh, run by the
# RC train on its RC branch, never on main). The release lanes' fixes that
# cherry-pick an RC set's pin commit onto main carried that drop to main three
# times (#4463, #4474, #4485), each found only when the next public-proto PR
# failed. Reads go.mod in the working tree; exits 0 when it passes, 1 when it
# fails, 2 on a usage error.
set -euo pipefail

SDK=github.com/reliant-labs/reliant/sdk/go
# The replace main carries, in either spelling: a replace line or a line of a
# replace block (internal/buildmode's rootGoModSDKProblems accepts the same).
LOCAL_RE='^[[:space:]]*(replace[[:space:]]+)?github\.com/reliant-labs/reliant/sdk/go[[:space:]]+=>[[:space:]]+\./sdk/go[[:space:]]*$'

base=""
case "${1:-}" in
  "") ;;
  --base) base="${2:?usage: scripts/check-sdk-replace.sh [--base <rev>]}" ;;
  *) echo "usage: scripts/check-sdk-replace.sh [--base <rev>]" >&2; exit 2 ;;
esac
cd "$(git rev-parse --show-toplevel)" || exit 2
[ -f go.mod ] || { echo "check-sdk-replace: no go.mod here" >&2; exit 2; }

if grep -Eq "$LOCAL_RE" go.mod; then
  echo "check-sdk-replace: go.mod replaces $SDK with ./sdk/go"
  exit 0
fi
if [ -n "$base" ]; then
  sha="$(git rev-parse --verify -q "$base^{commit}")" || { echo "check-sdk-replace: cannot resolve the base $base" >&2; exit 2; }
  if ! git show "$sha:go.mod" 2>/dev/null | grep -Eq "$LOCAL_RE"; then
    echo "check-sdk-replace: neither go.mod nor the base ${sha:0:12}'s replaces $SDK: a release line, nothing dropped here"
    exit 0
  fi
  dropped=" this change drops the line the base ${sha:0:12} has."
fi
cat >&2 <<EOF
check-sdk-replace: FAILED: go.mod does not replace $SDK with ./sdk/go;${dropped:- main must carry it.}

  replace $SDK => ./sdk/go

Why it matters: with that line the app builds against THIS tree's sdk/go. Without
it the app compiles against the published SDK version the require line pins, so
any PR that changes a public proto plus the app code using it fails
\`forge generate\` (and the build): the regenerated sdk/go/gen is not what the app
compiles against (reliant#2824).

Only a release commit drops it (scripts/sdk-release-pin.sh, on the RC train's RC
branch). A release-lane fix that cherry-picked an RC set's pin commit onto main
carried that drop here before (#4463, #4474, #4485). Restore the line, with the
comment above it, after go.mod's last require block, keep the pin's require
version, and run \`go mod tidy\` (it drops the SDK's go.sum lines).
EOF
exit 1
