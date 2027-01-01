#!/usr/bin/env bash
# expo-versions.sh — say when Expo recommends newer versions than the mobile
# scaffold pins, in one issue that closes once the pins are current.
#
#   scripts/expo-versions.sh             open, update or close the issue
#   DRY_RUN=1 scripts/expo-versions.sh   print the differences; write nothing
#
# WHY IT IS A SCHEDULED JOB. main's gate proves the scaffold is consistent with
# its own pins (TestE2EMobileConsumerConformance, TestReactNativeManifest-
# MatchesVendoredExpoMatrix). What Expo recommends today is a live answer: asked
# in the gate, an Expo patch release turned main red with no change here
# (control-plane#5845). .github/workflows/expo-versions.yml asks it daily.
#
# It reads what `expo-doctor` reads: api.expo.dev's versions for the SDK the
# template pins, against every pin of the template that Expo manages, and
# whether a newer SDK is out of beta. Needs GH_REPO and GH_TOKEN (issues:
# write), curl and jq.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
template="${EXPO_TEMPLATE:-$here/../internal/templates/frontend/react-native/package.json.tmpl}"
api="${EXPO_API:-https://api.expo.dev}"
label="deps:expo-outdated"
title="Expo recommends newer versions than the mobile scaffold pins"

# The template is JSON but for its {{ }} lines; its pins are one to a line.
pins=$(sed -n 's/^ *"\([^"]*\)": "\([~^]\{0,1\}[0-9][^"]*\)",\{0,1\}$/\1 \2/p' "$template" |
  jq -Rn '[inputs | split(" ") | {(.[0]): .[1]}] | add')
expo=$(jq -r '.expo // empty' <<<"$pins")
[ -n "$expo" ] || { echo "::error::no expo pin found in $template"; exit 1; }
sdk="${expo%%.*}.0.0"

fetch() { curl -fsSL --retry 5 --retry-all-errors --max-time 60 "$api$1"; }
versions=$(fetch /v2/versions/latest | jq -c .data.sdkVersions)
modules=$(fetch "/v2/sdks/$sdk/native-modules" | jq -c '.data | map({(.npmPackage): .versionRange}) | add')
jq -e --arg sdk "$sdk" '.[$sdk].expoVersion' <<<"$versions" >/dev/null || { echo "::error::Expo's API lists no version for SDK $sdk"; exit 1; }
jq -e 'length > 0' <<<"$modules" >/dev/null || { echo "::error::Expo's API lists no modules for SDK $sdk"; exit 1; }

# [{name, pinned, wanted}]. expo is pinned exactly, where Expo recommends a range.
newer=$(jq -nc --argjson pins "$pins" --argjson modules "$modules" --argjson v "$versions" --arg sdk "$sdk" '
  ($v[$sdk]) as $s
  | ($modules + {expo: ($s.expoVersion | ltrimstr("~")), "react-native": $s.facebookReactNativeVersion,
                 react: $s.facebookReactVersion, "react-dom": $s.facebookReactVersion}) as $want
  | [$pins | to_entries[] | select($want[.key] and $want[.key] != .value) | {name: .key, pinned: .value, wanted: $want[.key]}]
  + [$v | to_entries[] | select((.key | split(".")[0] | tonumber) > ($sdk | split(".")[0] | tonumber))
     | select(.value.expoVersion and (.value.beta | not)) | {name: "Expo SDK", pinned: $sdk, wanted: .key}]')

if [ "$(jq length <<<"$newer")" -eq 0 ]; then
  echo "the mobile scaffold's pins are what Expo recommends for SDK $sdk (expo $expo)"
  [ -n "${DRY_RUN:-}" ] || "$here/rolling-issue.sh" green --label "$label" --title "$title" \
    --note "The mobile scaffold's pins are what Expo recommends again (expo $expo)."
  exit 0
fi

key=$(jq -r 'map("\(.name)@\(.wanted)") | join(" ")' <<<"$newer")
body=$(mktemp)
trap 'rm -f "$body"' EXIT
{
  echo "Expo recommends newer versions than \`internal/templates/frontend/react-native/package.json.tmpl\` pins:"
  echo
  echo "| package | pinned | Expo recommends |"
  echo "|---|---|---|"
  jq -r '.[] | "| `\(.name)` | `\(.pinned)` | `\(.wanted)` |"' <<<"$newer"
  echo
  echo "Nothing is broken: main's gate checks the scaffold against its own pins. Until they move, \`npx expo-doctor\` in a newly scaffolded app reports these as out of date. How to move them: the comment at the top of \`internal/templates/react_native_expo_matrix_test.go\`."
  echo
  echo "This issue closes itself once the pins are current. Kept by \`.github/workflows/expo-versions.yml\`."
} >"$body"
cat "$body"
[ -n "${DRY_RUN:-}" ] || "$here/rolling-issue.sh" red --label "$label" --title "$title" --key "$key" --body-file "$body"
