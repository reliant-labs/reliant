#!/usr/bin/env bash
# test-fmt-web.sh — prove scripts/fmt-web.sh (`task fmt:web [-- FILE...]`)
# lints exactly the named files, and the whole app only when none is named.
#
# WHY THIS EXISTS: fmt:web ran `npm run lint -- --fix` and dropped the file
# arguments, so `task fmt:web -- <files>` linted the whole app: 80s to over
# ten minutes, with ~1200 warnings from files nobody touched.
#
# Hermetic: a throwaway copy of the script in a fake repository, with ESLINT
# and NPM pointed at recorders. No node, no network.
#
# USAGE: scripts/test-fmt-web.sh
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

FAILURES=0
pass() { echo "  PASS: $1"; }
fail() { echo "  FAIL: $1" >&2; FAILURES=$((FAILURES + 1)); }

REPO="${TMP_DIR}/repo"
mkdir -p "${REPO}/scripts" "${REPO}/frontends/web/src/components" "${REPO}/internal/a"
cp "${ROOT_DIR}/scripts/fmt-web.sh" "${REPO}/scripts/fmt-web.sh"
: >"${REPO}/frontends/web/src/a.tsx"
: >"${REPO}/frontends/web/src/components/b.ts"
: >"${REPO}/internal/a/a.go"

# Each recorder logs its working directory, then its arguments, one per line.
LOG="${TMP_DIR}/calls.log"
for tool in eslint npm; do
    cat >"${TMP_DIR}/${tool}" <<EOF
#!/usr/bin/env bash
{ echo "${tool} in \${PWD#${REPO}/}"; printf '%s\n' "\$@"; } >>"${LOG}"
EOF
    chmod +x "${TMP_DIR}/${tool}"
done
export ESLINT="${TMP_DIR}/eslint" NPM="${TMP_DIR}/npm"

# run DIR ARG...: the script as task runs it, from the repository root with
# the caller's directory in FMT_WEB_CALLER_DIR.
run() {
    local dir="$1"
    shift
    : >"${LOG}"
    (cd "${REPO}" && FMT_WEB_CALLER_DIR="${dir}" ./scripts/fmt-web.sh "$@") >"${TMP_DIR}/out.txt" 2>&1
}
calls() { cat "${LOG}"; }
expect_calls() { # NAME WANT
    if [ "$(calls)" = "$2" ]; then pass "$1"; else fail "$1: got $(tr '\n' ' ' <"${LOG}") $(cat "${TMP_DIR}/out.txt")"; fi
}

echo "fmt-web: no file lints the whole app, as before"
run "${REPO}" && expect_calls "npm run lint -- --fix in frontends/web" "$(printf '%s\n' 'npm in frontends/web' run lint -- --fix)"

echo "fmt-web: files relative to frontends/web are linted, and nothing else"
run "${REPO}" src/a.tsx src/components/b.ts &&
    expect_calls "eslint saw exactly the two files" "$(printf '%s\n' 'eslint in frontends/web' --fix --no-warn-ignored -- src/a.tsx src/components/b.ts)"

echo "fmt-web: repo-root-relative and absolute paths resolve to the same files"
run "${REPO}" frontends/web/src/a.tsx "${REPO}/frontends/web/src/components/b.ts" &&
    expect_calls "eslint saw them relative to frontends/web" "$(printf '%s\n' 'eslint in frontends/web' --fix --no-warn-ignored -- src/a.tsx src/components/b.ts)"

echo "fmt-web: a path relative to the directory task was run from"
run "${REPO}/frontends/web/src/components" b.ts &&
    expect_calls "resolves against the caller's directory" "$(printf '%s\n' 'eslint in frontends/web' --fix --no-warn-ignored -- src/components/b.ts)"

echo "fmt-web: a directory is passed through"
run "${REPO}" src/components && expect_calls "eslint saw the directory" "$(printf '%s\n' 'eslint in frontends/web' --fix --no-warn-ignored -- src/components)"

echo "fmt-web: a missing file is refused before eslint runs"
if run "${REPO}" src/a.tsx src/missing.tsx; then fail "exit 0 with a missing file"; else pass "exits non-zero"; fi
[ ! -s "${LOG}" ] && pass "eslint not run" || fail "eslint ran: $(calls)"
grep -q 'src/missing.tsx: no such file' "${TMP_DIR}/out.txt" && pass "names the missing file" || fail "output: $(cat "${TMP_DIR}/out.txt")"

echo "fmt-web: a file outside the web app is refused"
if run "${REPO}" internal/a/a.go; then fail "exit 0 with a file outside frontends/web"; else pass "exits non-zero"; fi
[ ! -s "${LOG}" ] && pass "eslint not run" || fail "eslint ran: $(calls)"
grep -q 'internal/a/a.go: not in the web app' "${TMP_DIR}/out.txt" && pass "says why" || fail "output: $(cat "${TMP_DIR}/out.txt")"

echo "fmt-web: a flag is refused rather than taken for a file"
if run "${REPO}" --max-warnings; then fail "exit 0 with a flag"; else pass "exits non-zero"; fi
[ ! -s "${LOG}" ] && pass "eslint not run" || fail "eslint ran: $(calls)"

if [ "${FAILURES}" -gt 0 ]; then
    echo "test-fmt-web: ${FAILURES} failure(s)" >&2
    exit 1
fi
echo "test-fmt-web: all passed"
