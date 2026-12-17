#!/usr/bin/env bash
# test-quarantine.sh — scripts/quarantine.sh against a throwaway quarantine
# list: every Test*.yaml under ci/quarantine/go names a skipped test, an
# overdue entry included, plus the CI_QUARANTINE_EXTRA overlay; goflags
# replaces any -skip= rather than stacking one; the pinned forge's regex wins
# when it gives one, and a forge that is missing, fails, hangs or prints no
# regex falls back to the local reader.
#
#   scripts/test-quarantine.sh        (seconds; needs only bash, find, awk)
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/quarantine.sh
tmp=$(mktemp -d "${TMPDIR:-/tmp}/test-quarantine.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
check() { # name, want, got
  [ "$3" = "$2" ] || fail "$1: got '$3', want '$2'"
}
q() { QUARANTINE_ROOT="$root" bash "$script" "$@" 2>"$tmp/stderr"; }

# No list at all: nothing to skip, and a stale -skip= is dropped.
root=$tmp/empty; mkdir -p "$root"
export QUARANTINE_FORGE=""
check "empty go-skip" "" "$(q go-skip)"
check "empty goflags" "-trimpath -tags=x" "$(q goflags '-trimpath -skip=^Old$ -tags=x')"
check "empty goflags, empty input" "" "$(q goflags '')"

# A list: one current entry, one OVERDUE one (it stays applied), files that
# name no test, and the overlay.
root=$tmp/repo
entry() { # dir, test, expires_at
  mkdir -p "$root/ci/quarantine/go/$1"
  printf 'lang: go\ntest: %s\nexpires_at: %s\n' "$2" "$3" >"$root/ci/quarantine/go/$1/$2.yaml"
}
entry internal/a TestCurrent 2999-01-01T00:00:00Z
entry _root TestOverdue 2000-01-01T00:00:00Z
entry internal/b TestCurrent 2999-01-01T00:00:00Z
: >"$root/ci/quarantine/go/internal/a/README.md"
: >"$root/ci/quarantine/go/internal/a/helper.yaml"
want='^(TestCurrent|TestOverdue)$'
check "local go-skip" "$want" "$(q go-skip)"
printf 'github.com/x/y\tTestExtra\nnot a line\n' >"$tmp/extra"
check "overlay" '^(TestCurrent|TestExtra|TestOverdue)$' "$(CI_QUARANTINE_EXTRA=$tmp/extra q go-skip)"
check "goflags replaces -skip" "-trimpath -tags=x -skip=$want" "$(q goflags '-trimpath --skip=^Old$ -tags=x')"
check "goflags appends" "-mod=mod -skip=$want" "$(q goflags '-mod=mod')"

# The pinned forge's answer wins when it gives a regex (or none)...
stub() { printf '#!/usr/bin/env bash\n%s\n' "$1" >"$tmp/forge"; chmod +x "$tmp/forge"; }
export QUARANTINE_FORGE=$tmp/forge
stub 'echo "^(TestFromForge)$"'
check "forge regex" '^(TestFromForge)$' "$(q go-skip)"
# shellcheck disable=SC2016 # $PWD and $* are the stub's, expanded when it runs
stub '[ "$PWD" = "'"$root"'" ] && [ "$*" = "test quarantine skip-regex go" ] && echo "^(TestInRoot)$"'
check "forge runs in the root" '^(TestInRoot)$' "$(q go-skip)"
stub 'exit 0'
check "forge: nothing quarantined" "" "$(q go-skip)"
# ...and the local reader answers when it cannot.
stub 'exit 1'
check "forge fails" "$want" "$(q go-skip)"
grep -q 'read ci/quarantine/ here' "$tmp/stderr" || fail "forge fails: no fallback note on stderr"
stub 'echo "Error: unknown command"'
check "forge prints no regex" "$want" "$(q go-skip)"
stub 'sleep 30'
t0=$(date +%s)
check "forge hangs" "$want" "$(QUARANTINE_FORGE_TIMEOUT=1 q go-skip)"
[ $(( $(date +%s) - t0 )) -lt 10 ] || fail "forge hangs: the timeout did not bound it"
QUARANTINE_FORGE=$tmp/missing-forge
check "forge missing" "$want" "$(q go-skip)"

# Usage errors exit 2.
set +e
QUARANTINE_ROOT=$root bash "$script" goflags 2>/dev/null; rc=$?
set -e
check "usage" 2 "$rc"
echo "test-quarantine: ok"
