#!/usr/bin/env bash
# Entrypoint for a dedicated release runner. Run from a snapshot of origin/main.
set -euo pipefail
umask 077
fail() { printf 'mobile release: %s\n' "$*" >&2; exit 1; }
[[ $# == 4 ]] || fail 'usage: run.sh ios|android check|release BUILD_NUMBER COMMIT'
platform=$1 mode=$2 build=$3 commit=$4
case "$platform" in ios|android) ;; *) fail 'invalid platform' ;; esac
case "$mode" in check|release) ;; *) fail 'invalid mode' ;; esac
[[ $build =~ ^[1-9][0-9]{0,9}$ && $commit =~ ^[0-9a-f]{40}$ ]] || fail 'invalid build number or commit'
(( 10#$build <= 2100000000 )) || fail 'build number exceeds the supported range'
root=$(cd "$(dirname "$0")/../.." && pwd -P)
cd "$root/frontends/mobile"
[[ $(git rev-parse HEAD) == "$commit" && -z $(git status --porcelain) ]] || fail 'source checkout is not the requested clean commit'
if [[ $mode == release ]]; then
  case "$platform:$(uname -s)" in ios:Darwin|android:Linux) ;; *) fail 'iOS requires a Mac runner; Android requires a Linux runner' ;; esac
fi

# Run the test/build dependency code without passing push credentials to it.
# The release runner account still has access to its own files; it must not
# run untrusted PRs or interactive agents. See the release runbook.
clean() {
  env -i PATH="$PATH" HOME="$HOME" LANG=en_US.UTF-8 CI=1 EXPO_NO_DOTENV=1 EXPO_NO_TELEMETRY=1 \
    JAVA_HOME="${JAVA_HOME-}" ANDROID_HOME="${ANDROID_HOME-}" ANDROID_SDK_ROOT="${ANDROID_SDK_ROOT-}" \
    "$@"
}
clean pnpm install --frozen-lockfile --reporter=append-only
clean pnpm exec jest --runInBand --no-watchman tests/conversation-work.test.tsx \
  tests/new-chat.test.tsx tests/workspace-acceptance.test.tsx tests/destinations.test.ts \
  tests/forge-recent-test-runs.test.tsx tests/forge-selector-panels.test.tsx \
  tests/descriptor-wire-parity.test.ts tests/alerts.test.ts tests/organization-alerts.test.tsx \
  tests/navigation-contract.test.tsx
clean pnpm exec tsc --noEmit
[[ -z $(git status --porcelain) ]] || fail 'checks changed committed source'
if [[ $mode == check ]]; then
  printf 'Checks passed for %s. No signing, upload or store credentials were used.\n' "$commit"
  exit 0
fi

# One permanent reservation per platform/build on the runner. Never guess
# whether a timed-out store call was accepted, nor overwrite a reserved build.
state="$HOME/.reliant-mobile-releases"
[[ ! -L $state ]] || fail 'release state must not be a symlink'
mkdir -p -m 700 "$state/$platform"
export RELEASE_DIR="$state/$platform/$build" RELEASE_APP_ID=com.reliant.mobile
export RELEASE_BUILD_NUMBER="$build" RELEASE_COMMIT="$commit"
RELEASE_VERSION=$(clean node -p 'require("./app.json").expo.version')
[[ $RELEASE_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'invalid app version'
export RELEASE_VERSION
mkdir -m 700 "$RELEASE_DIR" || fail "build already reserved at $RELEASE_DIR; inspect that run rather than retrying blindly"
printf '%s %s %s %s\n' "$commit" "$platform" "$RELEASE_VERSION" "$build" > "$RELEASE_DIR/source.txt"

# The public publishable key is app configuration, not a store credential.
# Never source or execute the response as JavaScript.
config=$(curl --proto '=https' --fail --silent --show-error --max-time 20 https://app.reliantlabs.io/config.js | python3 -c '
import json,re,sys
from urllib.parse import urlsplit
m=re.fullmatch(r"\s*window\.[A-Za-z0-9_$]+\s*=\s*(\{.*\})\s*;?\s*",sys.stdin.read(),re.S)
assert m, "Unexpected hosted app config"
d=json.loads(m[1]); u=d["SUPABASE_URL"]; k=d["SUPABASE_ANON_KEY"]; p=urlsplit(u)
assert p.scheme=="https" and p.hostname and not (p.username or p.password or p.query or p.fragment) and p.path in ("", "/")
assert re.fullmatch(r"sb_publishable_[A-Za-z0-9_-]+",k)
print(u); print(k)
')
common=("RELEASE_DIR=$RELEASE_DIR" "RELEASE_APP_ID=$RELEASE_APP_ID" "RELEASE_VERSION=$RELEASE_VERSION" "RELEASE_BUILD_NUMBER=$build" "RELEASE_COMMIT=$commit")
public=("EXPO_PUBLIC_RELIANT_PERSON_AUTH=true" "EXPO_PUBLIC_API_URL=https://api.reliantapi.com" "EXPO_PUBLIC_RELIANT_WEB_URL=https://app.reliantlabs.io" "EXPO_PUBLIC_SUPABASE_URL=${config%%$'\n'*}" "EXPO_PUBLIC_SUPABASE_PUBLISHABLE_KEY=${config#*$'\n'}")
unset config
# Pass signing variables via the subprocess environment, never as argv to env.
# The Android helper does not receive Play credentials during the build.
script="$root/scripts/mobile-release/$platform.sh"
case "$platform" in
  ios)
    clean DEVELOPER_DIR="${DEVELOPER_DIR-}" "${common[@]}" "${public[@]}" bash "$script" build
    artifact=Reliant.ipa
    ;;
  android)
    (unset GOOGLE_PLAY_SERVICE_ACCOUNT_JSON; export CI=1 EXPO_NO_DOTENV=1 EXPO_NO_TELEMETRY=1
     unset EXPO_PUBLIC_FORGE_MOCK_API EXPO_PUBLIC_MOCK_API EXPO_NO_CLIENT_ENV EXPO_PUBLIC_RELIANT_CLOUD_AUTH EXPO_PUBLIC_RELIANT_WORKSPACE_PREVIEW
     for item in "${public[@]}"; do export "$item"; done
     bash "$script" build)
    artifact=Reliant.aab
    ;;
esac
(cd "$RELEASE_DIR" && shasum -a 256 "$artifact" > artifact.sha256 && shasum -a 256 -c artifact.sha256)
printf 'Sending %s %s (%s), source %s, to internal distribution only.\n' "$platform" "$RELEASE_VERSION" "$build" "$commit"
printf 'Started store attempt. Check the store before any retry.\n' > "$RELEASE_DIR/upload-attempted.txt"
(unset ANDROID_UPLOAD_KEYSTORE_BASE64 ANDROID_UPLOAD_STORE_PASSWORD ANDROID_UPLOAD_KEY_ALIAS ANDROID_UPLOAD_KEY_PASSWORD
 bash "$script" upload)
printf 'Store upload command accepted the artifact. Tester availability is not verified.\n' > "$RELEASE_DIR/upload-accepted.txt"
printf 'Upload accepted. Processing and tester availability are separate. Release evidence: %s\n' "$RELEASE_DIR"
