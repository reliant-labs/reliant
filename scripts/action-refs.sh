#!/usr/bin/env bash
# action-refs.sh — fail when a `uses:` under .github names an action, tag or
# commit that does not exist upstream.
#
#   scripts/action-refs.sh [dir]     default .github
#
# WHY. GitHub resolves an action only when its job starts. A workflow that runs
# on a release alone therefore shows a wrong ref only after the release is out:
# the three component images were never published because their workflows named
# sigstore/cosign-installer@v4, and that action has no v4 tag, only v4.x.y.
#
# It asks GitHub, so it runs in scheduled-red.yml, not in a test. A ref GitHub
# could not be asked about fails too, and is reported as that. Local (./) and
# docker:// references are not looked up. Needs gh with a token.
set -euo pipefail

dir="${1:-.github}"
refs=$(grep -rhoE --include='*.yml' --include='*.yaml' \
  "^[[:space:]]*(-[[:space:]]+)?uses:[[:space:]]*[\"']?[^[:space:]\"'#]+" "$dir" |
  sed -E "s/^.*uses:[[:space:]]*[\"']?//" | grep -vE '^(\./|docker://)' | sort -u) || true
[ -n "$refs" ] || { echo "::error::no action reference found in $dir"; exit 1; }

rc=0
while IFS= read -r use; do
  ref="${use#*@}"
  repo=$(cut -d/ -f1,2 <<<"${use%%@*}")
  if [ "$ref" = "$use" ]; then
    echo "::error::$use names no ref"
    rc=1
  elif err=$(gh api "repos/$repo/commits/$ref" --silent 2>&1); then
    echo "ok $use"
  elif grep -qE 'HTTP (404|422)' <<<"$err"; then
    echo "::error::$use does not exist upstream: every job that uses it fails before its first step"
    rc=1
  else
    echo "::error::$use could not be looked up: $err"
    rc=1
  fi
done <<<"$refs"
exit "$rc"
