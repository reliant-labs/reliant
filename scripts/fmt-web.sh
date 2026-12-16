#!/usr/bin/env bash
# fmt-web.sh — `task fmt:web [-- FILE...]`: eslint --fix the web app, or only
# the named files.
#
#   no FILE   the whole app: `npm run lint -- --fix` (`eslint . --fix`), as
#             fmt:web always ran
#   FILE...   eslint --fix on exactly those files (or directories), so the
#             run takes seconds and reports only their findings
#
# The task used to run `npm run lint -- --fix` with the file arguments
# dropped: `task fmt:web -- <files>` linted the whole app (80s to over ten
# minutes on a loaded host, ~1200 warnings from files nobody touched).
#
# A FILE may be relative to frontends/web (src/a.tsx, the form the task's
# directory implied), to the directory task was run from
# (FMT_WEB_CALLER_DIR, which the task sets to USER_WORKING_DIR), or to the
# repository root (frontends/web/src/a.tsx), or absolute; the first that
# exists wins. A path that does not exist, or lies outside frontends/web, is
# refused before eslint runs, naming it.
#
# ESLINT and NPM override the binaries (scripts/test-fmt-web.sh points them at
# recorders).
#
# Self-test: scripts/test-fmt-web.sh.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WEB_DIR="${ROOT_DIR}/frontends/web"
CALLER_DIR="${FMT_WEB_CALLER_DIR:-${PWD}}"
NPM="${NPM:-npm}"

if [ "$#" -eq 0 ]; then
    cd "${WEB_DIR}"
    exec "${NPM}" run lint -- --fix
fi

files=()
bad=0
for arg in "$@"; do
    case "${arg}" in
    -*)
        echo "fmt:web: ${arg}: takes file paths only (task fmt:web -- FILE...)" >&2
        bad=1
        continue
        ;;
    esac
    resolved=""
    if [ "${arg#/}" != "${arg}" ]; then
        [ -e "${arg}" ] && resolved="${arg}"
    else
        for base in "${WEB_DIR}" "${CALLER_DIR}" "${ROOT_DIR}"; do
            if [ -e "${base}/${arg}" ]; then
                resolved="${base}/${arg}"
                break
            fi
        done
    fi
    if [ -z "${resolved}" ]; then
        echo "fmt:web: ${arg}: no such file under frontends/web, the directory task ran from or the repository root" >&2
        bad=1
        continue
    fi
    # Physical path, so a symlinked or ../ spelling still compares to WEB_DIR.
    resolved="$(cd "$(dirname "${resolved}")" && pwd -P)/$(basename "${resolved}")"
    web_phys="$(cd "${WEB_DIR}" && pwd -P)"
    case "${resolved}" in
    "${web_phys}") files+=(".") ;;
    "${web_phys}"/*) files+=("${resolved#"${web_phys}"/}") ;;
    *)
        echo "fmt:web: ${arg}: not in the web app (frontends/web)" >&2
        bad=1
        ;;
    esac
done
[ "${bad}" = 0 ] || exit 2

cd "${WEB_DIR}"
ESLINT="${ESLINT:-node_modules/.bin/eslint}"
if [ "${ESLINT}" = node_modules/.bin/eslint ] && [ ! -x "${ESLINT}" ]; then
    echo "fmt:web: frontends/web/node_modules/.bin/eslint is missing: run task deps:web" >&2
    exit 2
fi
# --no-warn-ignored: a named file eslint's config ignores (a .css, a
# generated file) is skipped quietly instead of warned about.
exec "${ESLINT}" --fix --no-warn-ignored -- "${files[@]}"
