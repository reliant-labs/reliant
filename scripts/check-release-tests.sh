#!/usr/bin/env bash
# Fail closed before publishing: SHA is releasable only when its full tests are
# proven green at that exact commit, by either of two records, in this order:
#
#   1. forge main's gate (control-plane's main-gate workflow, on our own
#      runners): a git note on the repository's refs/notes/ci-full, a JSON
#      object (ci-full-note/v1) whose last line is read, with this sha and
#      result pass.
#   2. the newest full ci.yml run on GitHub Actions for this commit, whose
#      full test jobs all succeeded: the record main had before the main gate,
#      kept until that gate is the only one.
#
# A PR green, or a record for any other commit, did not run the full tests.
#
# The note is read through a private bare repository, so the caller's cwd and
# checkout are never touched. FORGE_RELEASE_GIT_URL overrides where it is
# fetched from (default https://github.com/OWNER/REPO.git; forge is public).
# FORGE_RELEASE_GH is the gh the Actions check runs (default gh).
set -euo pipefail
[[ $# == 2 ]] || { echo "usage: $0 OWNER/REPO SHA" >&2; exit 2; }
repo=$1 sha=$2
url=${FORGE_RELEASE_GIT_URL:-https://github.com/$repo.git}
gh=${FORGE_RELEASE_GH:-gh}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# note_verdict: 0 when SHA's note is a passing ci-full-note/v1 verdict for it;
# otherwise 1, with why in $why.
why=""
note_verdict() {
  local note verdict
  command -v jq >/dev/null 2>&1 || { why="jq is required to read the note"; return 1; }
  git init -q --bare "$tmp/notes.git" || { why="cannot create a scratch repository"; return 1; }
  # No notes ref at all (nothing judged yet) is the same as no note for SHA.
  if ! git -C "$tmp/notes.git" fetch -q --no-tags "$url" "+refs/notes/ci-full:refs/notes/ci-full" 2>/dev/null; then
    why="cannot fetch refs/notes/ci-full from $url: none published yet, or the remote is unreachable"
    return 1
  fi
  # `git notes show` needs only the notes ref's history, not SHA itself.
  if ! note=$(git -C "$tmp/notes.git" notes --ref=refs/notes/ci-full show "$sha" 2>/dev/null | tail -n 1) || [[ -z $note ]]; then
    why="no note for $sha on refs/notes/ci-full"
    return 1
  fi
  if ! verdict=$(jq -r --arg sha "$sha" '
    if type == "object" and .schema == "ci-full-note/v1" and .sha == $sha
    then ((.result // "") | tostring | ascii_downcase) else "unrecognised" end' <<<"$note" 2>/dev/null); then
    why="note is not JSON"
    return 1
  fi
  case "$verdict" in
    pass) return 0 ;;
    unrecognised) why="note is not a ci-full-note/v1 verdict for $sha" ;;
    *) why="main gate result: $verdict" ;;
  esac
  return 1
}

# actions_verdict: 0 when the newest full ci.yml run for SHA proves its full
# test jobs green, with the run's id in $run_id; otherwise 1, with why in $why.
run_id=""
actions_verdict() {
  local run conclusion head verdict
  command -v "$gh" >/dev/null 2>&1 || { why="gh is required"; return 1; }
  # gh's jq filter is bundled: no extra jq dependency on this path.
  # A push to reliant-queue/** (the Reliant merge queue's candidates) runs only
  # the Windows job, never the full tests, so its run is never the one to judge.
  run=$("$gh" run list --repo "$repo" --workflow ci.yml --commit "$sha" --limit 100 \
    --json databaseId,event,status,conclusion,headSha,headBranch \
    --jq '[.[] | select((.event == "push" or .event == "workflow_dispatch") and ((.headBranch // "") | startswith("reliant-queue/") | not))] | sort_by(.databaseId) | last | if . == null then "missing" else [.databaseId,.status,.conclusion,.headSha] | map(tostring) | join("|") end') ||
    { why="cannot read CI runs"; return 1; }
  # "|", not tabs: a run still in progress has an EMPTY conclusion, and read
  # collapses adjacent whitespace delimiters, shifting the sha into it.
  IFS='|' read -r run_id _ conclusion head <<<"$run"
  # The run must have finished (not cancelled); its verdict is the three jobs
  # below, so a red lint or Windows job elsewhere in the run does not block it.
  # The run may still be finishing an unrelated job (CI gate, the aggregator,
  # waiting for a runner); the three jobs below are the verdict either way. A
  # cancelled run is refused: its jobs may have been cut short.
  [[ "$conclusion" != cancelled && "$head" == "$sha" ]] || { why="$run"; return 1; }
  # CI gate may waive known main failures; the actual full test jobs cannot be
  # skipped, cancelled, failed, or waived for a release, even if the gate is green.
  #
  # The full lanes are sharded matrices named `Test (unit I/N)` and
  # `Test (internal/cli I/N)`. Every shard 1..N of each lane must be present and
  # green: a shard that dropped out of the matrix is a slice of the suite that
  # ran nowhere, so a lane is judged by the N its own names declare, and each
  # lane needs at least one shard.
  # shellcheck disable=SC2016 # a jq program, not shell
  verdict=$("$gh" run view "$run_id" --repo "$repo" --json jobs \
    --jq '
      def lane($p): [.jobs[] | select(.name | test("^Test \\(" + $p + " [0-9]+/[0-9]+\\)$"))];
      def complete($js):
        [$js[] | .name | capture(" (?<i>[0-9]+)/(?<n>[0-9]+)\\)$") | {i: (.i | tonumber), n: (.n | tonumber)}] as $s
        | (($s | length) > 0)
          and (($s | map(.n) | unique | length) == 1)
          and (($s | map(.i) | sort) == [range(1; $s[0].n + 1)]);
      lane("unit") as $unit | lane("internal/cli") as $cli
      | [.jobs[] | select(.name == "Test (-short whole tier, then guards)")] as $guards
      | ($unit + $cli + $guards) as $all
      | if complete($unit) and complete($cli) and ($guards | length) == 1
           and all($all[]; .status == "completed" and .conclusion == "success")
        then "success" else "failure" end') || { why="cannot read full test jobs"; return 1; }
  [[ "$verdict" == success ]] || { why="full test jobs missing or not successful"; return 1; }
}

if note_verdict; then
  echo "Full release tests passed at $sha (refs/notes/ci-full)."
  exit 0
fi
note_why=$why
if actions_verdict; then
  echo "Full release tests passed at $sha (CI run $run_id)."
  exit 0
fi
echo "error: release blocked: full tests for $sha are not proven green (main gate: $note_why; Actions: $why)" >&2
echo "hint: wait for forge main's gate (control-plane main-gate workflow) to publish $sha's note on refs/notes/ci-full, or for main's CI (dispatch ci.yml at this commit): every shard of Test (unit I/N) and Test (internal/cli I/N), and Test (-short whole tier, then guards), must all succeed." >&2
exit 1
