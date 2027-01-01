#!/usr/bin/env bash
# Fail closed before publishing: SHA is releasable only when forge main's gate
# (control-plane's main-gate workflow, on our own runners) judged that exact
# commit green. Its verdict is a git note on the repository's
# refs/notes/ci-full, a JSON object (ci-full-note/v1) whose last line is read.
# A PR green or a note for any other commit did not run the full tests.
#
# The note is read through a private bare repository, so the caller's cwd and
# checkout are never touched. FORGE_RELEASE_GIT_URL overrides where it is
# fetched from (default https://github.com/OWNER/REPO.git; forge is public).
set -euo pipefail
[[ $# == 2 ]] || { echo "usage: $0 OWNER/REPO SHA" >&2; exit 2; }
repo=$1 sha=$2
url=${FORGE_RELEASE_GIT_URL:-https://github.com/$repo.git}
refusal() {
  echo "error: release blocked: full tests for $sha are not proven green ($*)" >&2
  echo "hint: wait for forge main's gate (control-plane main-gate workflow) to publish $sha's note on refs/notes/ci-full" >&2
  exit 1
}
command -v jq >/dev/null 2>&1 || refusal "jq is required"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git init -q --bare "$tmp/notes.git" || refusal "cannot create a scratch repository"
# No notes ref at all (nothing judged yet) is the same as no note for SHA.
git -C "$tmp/notes.git" fetch -q --no-tags "$url" "+refs/notes/ci-full:refs/notes/ci-full" 2>/dev/null ||
  refusal "cannot fetch refs/notes/ci-full from $url: none published yet, or the remote is unreachable"
# `git notes show` needs only the notes ref's history, not SHA itself.
note=$(git -C "$tmp/notes.git" notes --ref=refs/notes/ci-full show "$sha" 2>/dev/null | tail -n 1) ||
  refusal "no note for $sha on refs/notes/ci-full"
[[ -n "$note" ]] || refusal "no note for $sha on refs/notes/ci-full"
verdict=$(jq -r --arg sha "$sha" '
  if type == "object" and .schema == "ci-full-note/v1" and .sha == $sha
  then ((.result // "") | tostring | ascii_downcase) else "unrecognised" end' <<<"$note" 2>/dev/null) ||
  refusal "note is not JSON"
case "$verdict" in
  pass) echo "Full release tests passed at $sha (refs/notes/ci-full)." ;;
  unrecognised) refusal "note is not a ci-full-note/v1 verdict for $sha" ;;
  *) refusal "main gate result: $verdict" ;;
esac
