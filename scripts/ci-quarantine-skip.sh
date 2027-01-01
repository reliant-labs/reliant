#!/usr/bin/env bash
# Print the `go test -skip` value that skips every test ci/quarantine/ names,
# ^(TestA|TestB)$, or nothing when it names none. Every lane that judges forge
# with go test skips it: the -short and full shards (scripts/ci-test-shard.sh,
# ci-test-full-shard.sh), and the main gate's guards, e2e and integration
# lanes (scripts/gate.sh, ci-test-integration.sh). The flake gate
# (scripts/ci-changed-tests.sh) does not ask: a change that edits a
# quarantined test is fixing it.
#
#   scripts/ci-quarantine-skip.sh
#
# ONE ANSWER PER GATE. CI_QUARANTINE_SKIP, when set (empty included), is the
# answer: scripts/gate.sh computes it once and exports it, so every lane skips
# exactly what the gate's summary names. Unset, it is this checkout's forge's
# (`forge test quarantine skip-regex go`, which adds the CI_QUARANTINE_EXTRA
# overlay of "<package>\t<Test>" lines). Where that forge cannot run, the same
# list is read here, as forge reads it: the name of every Test*.yaml under
# ci/quarantine/go, plus the overlay. An overdue entry stays in the list until
# the pull request that deletes or rewrites its test removes it.
#
# Always exits 0: an unreadable list is an empty one, and the lanes then run
# every test, the safe direction.
set -uo pipefail

if [[ -n ${CI_QUARANTINE_SKIP+set} ]]; then
  [[ -z $CI_QUARANTINE_SKIP ]] || echo "$CI_QUARANTINE_SKIP"
  exit 0
fi
here=$(cd "$(dirname "$0")" && pwd) || exit 0
if q=$("$here/ci-forge.sh" test quarantine skip-regex go); then
  [[ -z $q ]] || echo "$q"
  exit 0
fi
echo "ci-quarantine-skip: this checkout's forge could not answer; reading ci/quarantine/go here" >&2
names=$(
  {
    find "$here/../ci/quarantine/go" -type f -name '*.yaml' 2>/dev/null | sed 's|.*/||; s|\.yaml$||'
    if [[ -n ${CI_QUARANTINE_EXTRA:-} && -r $CI_QUARANTINE_EXTRA ]]; then
      tr -d '\r' <"$CI_QUARANTINE_EXTRA" | awk -F'\t' 'NF >= 2 { print $2 }'
    fi
  } | grep -E '^Test[A-Za-z0-9_]*$' | LC_ALL=C sort -u | paste -sd'|' -
)
[[ -z $names ]] || echo "^($names)$"
exit 0
