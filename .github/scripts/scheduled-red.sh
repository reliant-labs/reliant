#!/usr/bin/env bash
# scheduled-red.sh — give every red scheduled GitHub Actions workflow one open
# issue, and close it when that workflow's schedule is green again.
#
#   .github/scripts/scheduled-red.sh               every workflow with a `schedule:`
#   .github/scripts/scheduled-red.sh nightly.yml   that one
#   DRY_RUN=1 .github/scripts/scheduled-red.sh     say what each is; write nothing
#
# WHY. GitHub tells nobody that a scheduled run failed but whoever last edited
# its cron. .github/workflows/scheduled-red.yml runs this twice a day. The same
# file as forge's scripts/scheduled-red.sh.
#
# THE VERDICT is the newest finished run the SCHEDULE started, never a push or
# dispatch run of the same workflow: those can pass what only the nightly runs
# (ci.yml's nightly failed for a week while each morning's first push closed
# the ci:main-red issue it had opened). A cancelled run is red when one of its
# jobs had started, which is how GitHub reports a job past timeout-minutes; one
# cancelled while it queued says nothing and is passed over, as is a skipped one.
#
# THE ISSUE is labelled ci:scheduled-red and titled "Scheduled run is red:
# <workflow name>" (.github/scripts/rolling-issue.sh): a comment when the set of
# failing jobs changes, and one a day while it stays red. A workflow that keeps
# an issue of its own is listed in OWN_ISSUE (`file=label`, space-separated);
# while an issue with that label is open, this adds none.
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

if [ $# -eq 1 ]; then
  judge "$1"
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
