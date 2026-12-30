#!/usr/bin/env bash
# rolling-issue.sh — keep ONE GitHub issue open for exactly as long as a
# condition holds. The scheduled jobs that report by issue share it
# (scripts/scheduled-red.sh, scripts/expo-versions.sh).
#
#   rolling-issue.sh red   --label L --title T --key K --body-file F [--repeat-hours N]
#   rolling-issue.sh green --label L --title T --note "why it closes"
#
# The issue is the newest one with that label AND exactly that title, in any
# state. red: create it, or reopen it and comment. While it is open, comment
# only when K (what is wrong, in one line) differs from the last report, or,
# with --repeat-hours, when the last report is that old: a repeat a day says
# "still red", a repeat a tick teaches people to mute the issue. green: close
# it if it is open. Needs GH_TOKEN (issues: write) and GH_REPO.
set -euo pipefail

verdict="${1:-}"
[ $# -eq 0 ] || shift
label="" title="" key="" body_file="" note="" repeat_hours=0
while [ $# -gt 0 ]; do
  case "$1" in
    --label) label="$2" ;;
    --title) title="$2" ;;
    --key) key="$2" ;;
    --body-file) body_file="$2" ;;
    --note) note="$2" ;;
    --repeat-hours) repeat_hours="$2" ;;
    *) echo "rolling-issue: unknown argument $1" >&2; exit 2 ;;
  esac
  shift 2
done
case "$verdict" in
  red) if [ -z "$key" ] || [ ! -s "$body_file" ]; then echo "rolling-issue: red needs --key and a non-empty --body-file" >&2; exit 2; fi ;;
  green) ;;
  *) echo "rolling-issue: want red or green, got '$verdict'" >&2; exit 2 ;;
esac
if [ -z "$label" ] || [ -z "$title" ]; then echo "rolling-issue: --label and --title are required" >&2; exit 2; fi

# Newest first. The title is matched here, not by GitHub's search, which is
# indexed late and matches loosely.
latest=$(gh issue list --label "$label" --state all --limit 200 --json number,state,title |
  jq -r --arg t "$title" 'map(select(.title == $t))[0] // empty | "\(.number) \(.state)"')
number="${latest%% *}"
state="${latest#* }"

if [ "$verdict" = green ]; then
  if [ -n "$number" ] && [ "$state" = OPEN ]; then
    gh issue close "$number" --comment "$note"
    echo "$title: closed #$number"
  else
    echo "$title: green, no open issue"
  fi
  exit 0
fi

# The key rides in the report as a hidden marker; `--` would end the comment.
marker="<!-- rolling-issue: ${key//--/__} -->"
report=$(mktemp)
trap 'rm -f "$report"' EXIT
{ cat "$body_file"; printf '\n%s\n' "$marker"; } >"$report"

if [ -z "$number" ]; then
  gh label create "$label" --force --color B60205 --description "Opened and closed by a scheduled job (scripts/rolling-issue.sh)" >/dev/null
  gh issue create --title "$title" --label "$label" --body-file "$report"
elif [ "$state" != OPEN ]; then
  gh issue reopen "$number" >/dev/null
  gh issue comment "$number" --body-file "$report"
  echo "$title: reopened #$number"
else
  # The last report: the body, then the comments, oldest first.
  repeat=$(gh issue view "$number" --json body,createdAt,comments |
    jq -r --arg m "$marker" --argjson h "$repeat_hours" '
      [{body, createdAt}, .comments[]] | map(select(.body | contains("<!-- rolling-issue: "))) | last
      | if . == null then "yes"
        elif (.body | contains($m) | not) then "yes"
        elif $h > 0 and (now - (.createdAt | fromdateiso8601)) >= $h * 3600 then "yes"
        else "no" end')
  if [ "$repeat" = yes ]; then
    gh issue comment "$number" --body-file "$report"
    echo "$title: commented on #$number"
  else
    echo "$title: #$number already says this"
  fi
fi
