#!/usr/bin/env bash
# test-check-sdk-replace.sh — prove scripts/check-sdk-replace.sh fails a go.mod
# that lost main's `replace github.com/reliant-labs/reliant/sdk/go => ./sdk/go`
# (saying why the line matters), passes main's go.mod in either spelling, and,
# with --base, fails only a change that drops the line (a prod hotfix line's
# base is a release commit, which carries none).
#
# Hermetic: throwaway git repos, no user or system git config, no network.
#
# USAGE: scripts/test-check-sdk-replace.sh
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="${ROOT_DIR}/scripts/check-sdk-replace.sh"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid

FAILURES=0
pass() { echo "  PASS: $1"; }
fail() { echo "  FAIL: $1" >&2; FAILURES=$((FAILURES + 1)); }

HEAD_MOD=$'module github.com/reliant-labs/reliant\n\ngo 1.25\n\nrequire github.com/reliant-labs/reliant/sdk/go v0.0.0-20261214062320-64668b8efb38\n'
LINE=$'\n// The app builds against this tree\'s SDK (reliant#2824).\nreplace github.com/reliant-labs/reliant/sdk/go => ./sdk/go\n'
BLOCK=$'\nreplace (\n\tgithub.com/reliant-labs/reliant/sdk/go => ./sdk/go\n)\n'
ELSEWHERE=$'\nreplace github.com/reliant-labs/reliant/sdk/go => ../sdk/go\n'

# repo <name> <base go.mod> <head go.mod>: a repo whose main commit has <base>,
# with <head> in the working tree (uncommitted, as the merge gate may judge it).
repo() {
    local d="${TMP_DIR}/$1"
    mkdir -p "$d"
    cd "$d"
    git init -q -b main
    printf '%s' "$2" >go.mod
    git add go.mod
    git commit -qm base
    printf '%s' "$3" >go.mod
}

# check [args...]: run the guard; its output in OUT, its exit code in RC.
check() {
    RC=0
    OUT="$("${SCRIPT}" "$@" 2>&1)" || RC=$?
}

expect() { # <want rc> <name> [args...]
    local want=$1 name=$2; shift 2
    check "$@"
    if [ "$RC" = "$want" ]; then pass "$name"; else fail "$name: exit $RC, want $want: $OUT"; fi
}

echo "main's go.mod:"
repo line "$HEAD_MOD$LINE" "$HEAD_MOD$LINE"
expect 0 "a replace line passes"
repo block "$HEAD_MOD$BLOCK" "$HEAD_MOD$BLOCK"
expect 0 "a line of a replace block passes"

echo "go.mod without the replace, no base:"
repo dropped "$HEAD_MOD$LINE" "$HEAD_MOD"
expect 1 "go.mod without the replace fails"
case "$OUT" in
    *"forge generate"*"public proto"* | *"public proto"*"forge generate"*) pass "the failure says why: a public proto change fails forge generate" ;;
    *) fail "the failure does not say why the line matters: $OUT" ;;
esac
case "$OUT" in
    *"replace github.com/reliant-labs/reliant/sdk/go => ./sdk/go"*) pass "the failure names the line to restore" ;;
    *) fail "the failure does not name the line: $OUT" ;;
esac
repo other "$HEAD_MOD$ELSEWHERE" "$HEAD_MOD$ELSEWHERE"
expect 1 "a replace to anything but ./sdk/go fails"

echo "--base:"
repo drop "$HEAD_MOD$LINE" "$HEAD_MOD"
expect 1 "a change that drops main's replace fails" --base main
case "$OUT" in
    *"this change drops"*) pass "the failure says the change drops it" ;;
    *) fail "the failure does not say the change drops it: $OUT" ;;
esac
repo hotfix "$HEAD_MOD" "$HEAD_MOD"
expect 0 "a release line (the base carries none either) passes" --base main
repo keep "$HEAD_MOD$LINE" "$HEAD_MOD$LINE"
expect 0 "a change that keeps it passes" --base main
repo restore "$HEAD_MOD" "$HEAD_MOD$LINE"
expect 0 "a change that restores it passes" --base main
repo badbase "$HEAD_MOD$LINE" "$HEAD_MOD"
expect 2 "an unresolvable base is a usage error, never a pass" --base no-such-rev
expect 2 "an unknown argument is a usage error" --nope

if [ "$FAILURES" -gt 0 ]; then
    echo "test-check-sdk-replace: ${FAILURES} case(s) failed" >&2
    exit 1
fi
echo "test-check-sdk-replace: all cases passed"
