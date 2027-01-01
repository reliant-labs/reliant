#!/usr/bin/env bash
# scheduled-red.sh — give every red scheduled GitHub Actions workflow one open
# issue, and close it when that workflow's schedule is green again.
#
#   scripts/scheduled-red.sh               every workflow with a `schedule:`
#   scripts/scheduled-red.sh nightly.yml   that one
#   scripts/scheduled-red.sh ci.yml@push   the pushes to main of that one (below)
#   DRY_RUN=1 scripts/scheduled-red.sh     say what each is; write nothing
#
# WHY. GitHub tells nobody that a scheduled run failed but whoever last edited
# its cron. .github/workflows/scheduled-red.yml runs this twice a day.
#
# THE VERDICT is the newest finished run the SCHEDULE started, never a push or
# dispatch run of the same workflow: those can pass what only the nightly runs
# (reliant's nightly failed for a week while each morning's first push closed
# its issue). A cancelled run is red when one of its jobs had started, which is
# how GitHub reports a job past timeout-minutes; one cancelled while it queued
# says nothing and is passed over, as is a skipped one.
#
# THE ISSUE is labelled ci:scheduled-red and titled "Scheduled run is red:
# <workflow name>" (scripts/rolling-issue.sh): a comment when the set of failing
# jobs changes, and one a day while it stays red. A workflow that keeps an issue
# of its own is listed in OWN_ISSUE (`file=label`, space-separated); while an
# issue with that label is open, this adds none.
#
# PUSHES TO MAIN. ci.yml's push run is the Windows job alone, and main's gate
# (control-plane's main-gate) reads no Actions run, so nobody was told while it
# failed at least 108 judged pushes in a row up to 2026-12-25. With no argument
# ci.yml's pushes are judged too. Red is the two newest judged pushes both red: one
# failure is left alone. A cancelled push run was superseded by the next push
# and says nothing. The issue is titled "Pushes to main are red: <workflow
# name>" and closes once a push is green. It holds no merge and no release.
#
# Needs GH_REPO and GH_TOKEN (actions: read, issues: write), gh and jq.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
label="ci:scheduled-red"
workflows_dir="${WORKFLOWS_DIR:-.github/workflows}"

if [ $# -eq 0 ]; then
  while IFS= read -r f; do set -- "$@" "$(basename "$f")"; done \
    < <(grep -lE '^  schedule:' "$workflows_dir"/*.yml "$workflows_dir"/*.yaml 2>/dev/null | sort)
  [ $# -gt 0 ] || { echo "::error::no scheduled workflow found in $workflows_dir"; exit 1; }
  [ ! -f "$workflows_dir/ci.yml" ] || set -- "$@" ci.yml@push
fi

jobs_of() { gh api "repos/$GH_REPO/actions/runs/$1/jobs?filter=latest&per_page=100"; }

own_issue_open() { # <workflow file>: the numbers of its own open issues, if any
  local entry
  for entry in ${OWN_ISSUE:-}; do
    [ "${entry%%=*}" = "$1" ] || continue
    gh issue list --label "${entry#*=}" --state open --limit 1 --json number | jq -r '.[0].number // empty'
  done
}

judge() { # <workflow file>
  local wf="$1" runs run started id name url verdict="" failed key count since own title body
  # Newest first.
  runs=$(gh api "repos/$GH_REPO/actions/workflows/$wf/runs?event=schedule&status=completed&per_page=50" |
    jq -c '[.workflow_runs[] | {id, name, conclusion, url: .html_url, at: .created_at, sha: .head_sha[0:12]}]')
  while IFS= read -r run; do
    case "$(jq -r .conclusion <<<"$run")" in
      success) verdict=green ;;
      failure | timed_out | startup_failure | action_required) verdict=red ;;
      cancelled)
        started=$(jobs_of "$(jq -r .id <<<"$run")" | jq '[.jobs[] | select((.steps | length) > 0)] | length')
        [ "$started" -eq 0 ] || verdict=red ;;
    esac
    [ -z "$verdict" ] || break
  done < <(jq -c '.[]' <<<"$runs")
  if [ -z "$verdict" ]; then echo "$wf: no scheduled run with a verdict yet"; return 0; fi

  id=$(jq -r .id <<<"$run") name=$(jq -r .name <<<"$run") url=$(jq -r .url <<<"$run")
  title="Scheduled run is red: $name"
  if [ -n "${DRY_RUN:-}" ]; then echo "$wf: $verdict $url"; return 0; fi
  if [ "$verdict" = green ]; then
    "$here/rolling-issue.sh" green --label "$label" --title "$title" --note "The schedule is green again: $url"
    return 0
  fi
  own=$(own_issue_open "$wf")
  if [ -n "$own" ]; then echo "$wf: red, reported by its own issue #${own//$'\n'/ #}"; return 0; fi

  failed=$(jobs_of "$id" | jq -c '[.jobs[] | select(.conclusion | IN("failure", "cancelled", "timed_out")) | {name, conclusion, url: .html_url}] | sort_by(.name)')
  key=$(jq -r 'map("\(.name)=\(.conclusion)") | join(", ") | if . == "" then "no job ran" else . end' <<<"$failed")
  # Red scheduled runs in a row, up to the last green one.
  count=$(jq '(map(.conclusion) | index("success")) as $g | .[0:$g] | map(select(.conclusion | IN("skipped", "neutral") | not)) | length' <<<"$runs")
  since=$(jq -r '(map(.conclusion) | index("success")) as $g | .[0:$g] | last.at[0:10]' <<<"$runs")
  body=$(mktemp)
  {
    echo "The scheduled run of **$name** (\`.github/workflows/$wf\`) is red: $url"
    echo
    jq -r '.[] | "- [\(.name)](\(.url)): \(.conclusion)"' <<<"$failed"
    echo
    echo "$count scheduled run(s) in a row without a green one, since $since. Commit: \`$(jq -r .sha <<<"$run")\`."
    echo
    echo "This issue closes itself when the schedule is green; a green push or dispatch run does not close it. Kept by \`.github/workflows/scheduled-red.yml\`."
  } >"$body"
  "$here/rolling-issue.sh" red --label "$label" --title "$title" --key "$key" --body-file "$body" --repeat-hours 20
  rm -f "$body"
}

judge_push() { # <workflow file>
  local wf="$1" runs red newest name title key count since body
  # Newest first, those with a verdict only.
  runs=$(gh api "repos/$GH_REPO/actions/workflows/$wf/runs?event=push&branch=main&status=completed&per_page=100" |
    jq -c '[.workflow_runs[] | select(.conclusion | IN("success", "failure", "timed_out", "startup_failure", "action_required"))
      | {id, name, conclusion, url: .html_url, at: .created_at, sha: .head_sha[0:12]}]')
  if [ "$(jq length <<<"$runs")" -lt 2 ]; then echo "$wf: fewer than two pushes with a verdict yet"; return 0; fi
  red=$(jq 'all(.[0:2][]; .conclusion != "success")' <<<"$runs")
  newest=$(jq -r '.[0] | "\(.conclusion) \(.url)"' <<<"$runs") name=$(jq -r '.[0].name' <<<"$runs")
  title="Pushes to main are red: $name"
  if [ -n "${DRY_RUN:-}" ]; then echo "$wf@push: two in a row red: $red; newest: $newest"; return 0; fi
  if [ "$red" = false ]; then
    "$here/rolling-issue.sh" green --label "$label" --title "$title" \
      --note "A push to main is green again: $(jq -r 'map(select(.conclusion == "success"))[0].url' <<<"$runs")"
    return 0
  fi

  jobs_of "$(jq -r '.[0].id' <<<"$runs")" >"$tmp/jobs"
  key=$(jq -r '[.jobs[] | select(.conclusion | IN("failure", "timed_out")) | "\(.name)=\(.conclusion)"] | sort | join(", ") | if . == "" then "no job ran" else . end' "$tmp/jobs")
  # Red pushes in a row, up to the last green one (or all that were read).
  count=$(jq '(map(.conclusion) | index("success")) as $g | .[0:$g] | length' <<<"$runs")
  since=$(jq -r '(map(.conclusion) | index("success")) as $g | .[0:$g] | last | "\(.at) (`\(.sha)`)"' <<<"$runs")
  body="$tmp/body"
  {
    echo "The push run of **$name** (\`.github/workflows/$wf\`) on main is red: $(jq -r '.[0].url' <<<"$runs")"
    echo
    jq -r '.jobs[] | select(.conclusion | IN("failure", "timed_out"))
      | "- [\(.name)](\(.html_url)): \(.conclusion)\([.steps[]? | select(.conclusion == "failure") | .name] | if length > 0 then ", in the step " + join(", ") else "" end)"' "$tmp/jobs"
    echo
    echo "$count judged push(es) in a row without a green one, since $since. Commit: \`$(jq -r '.[0].sha' <<<"$runs")\`."
    echo
    echo "main's gate does not read this run, so it holds no merge and no release. This issue closes itself once a push is green. Kept by \`.github/workflows/scheduled-red.yml\`."
  } >"$body"
  "$here/rolling-issue.sh" red --label "$label" --title "$title" --key "$key" --body-file "$body" --repeat-hours 20
}

if [ $# -eq 1 ]; then
  case "$1" in
    *@push)
      tmp=$(mktemp -d)
      trap 'rm -rf "$tmp"' EXIT
      judge_push "${1%@push}" ;;
    *) judge "$1" ;;
  esac
  exit 0
fi

# Each in a process of its own: one workflow that cannot be read must not hide
# the others, and `set -e` holds inside it (a function called under `||` runs
# without it, and a failed read would pass for "no verdict").
rc=0
for wf in "$@"; do
  "$here/scheduled-red.sh" "$wf" || { echo "::error::$wf: could not be judged"; rc=1; }
done
exit "$rc"
