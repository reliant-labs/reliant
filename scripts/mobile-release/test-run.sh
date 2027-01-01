#!/usr/bin/env bash
# Exercise the real entrypoint in an isolated checkout with fake external tools.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
mkdir -p "$t/repo/scripts/mobile-release" "$t/repo/frontends/mobile" "$t/bin" "$t/home"
cp "$root/scripts/mobile-release/run.sh" "$t/repo/scripts/mobile-release/run.sh"
export HOME="$t/home" PATH="$t/bin:$PATH"
commit=$(printf '%040d' 1)
printf '%s' "$commit" > "$HOME/commit"
# Use runtime markers rather than real credentials. They must never reach checks.
export ANDROID_UPLOAD_KEYSTORE_BASE64=signing-marker ANDROID_UPLOAD_STORE_PASSWORD=store-marker
export ANDROID_UPLOAD_KEY_ALIAS=alias-marker ANDROID_UPLOAD_KEY_PASSWORD=password-marker
export GOOGLE_PLAY_SERVICE_ACCOUNT_JSON=play-marker APPLE_API_KEYS_DIR=apple-marker
export EXPO_PUBLIC_MOCK_API=untrusted EXPO_PUBLIC_FORGE_MOCK_API=untrusted
export EXPO_PUBLIC_RELIANT_CLOUD_AUTH=untrusted EXPO_PUBLIC_RELIANT_WORKSPACE_PREVIEW=untrusted EXPO_NO_CLIENT_ENV=1
cat > "$t/bin/git" <<'MOCK'
#!/usr/bin/env bash
set -eu
case "$*" in
  'rev-parse HEAD') cat "$HOME/commit" ;;
  'status --porcelain')
    [[ ! -f $HOME/dirty ]] || echo ' M source'
    if [[ -f $HOME/failure ]] && [[ $(cat "$HOME/failure") == dirty-after ]] && [[ -s $HOME/log ]]; then echo ' M source'; fi ;;
  *) exit 1 ;;
esac
MOCK
cat > "$t/bin/uname" <<'MOCK'
#!/usr/bin/env bash
if [[ $(cat "$HOME/platform") == ios ]]; then echo Darwin; else echo Linux; fi
MOCK
cat > "$t/bin/pnpm" <<'MOCK'
#!/usr/bin/env bash
set -eu
[[ -z ${ANDROID_UPLOAD_KEYSTORE_BASE64-}${ANDROID_UPLOAD_STORE_PASSWORD-}${ANDROID_UPLOAD_KEY_ALIAS-}${ANDROID_UPLOAD_KEY_PASSWORD-}${GOOGLE_PLAY_SERVICE_ACCOUNT_JSON-}${APPLE_API_KEYS_DIR-}${EXPO_PUBLIC_MOCK_API-} ]]
[[ $CI == 1 && $EXPO_NO_DOTENV == 1 && $EXPO_NO_TELEMETRY == 1 ]]
case "$1:$2" in install:*) step=install ;; exec:jest) step=jest ;; exec:tsc) step=tsc ;; *) exit 1 ;; esac
printf '%s\n' "$step" >> "$HOME/log"
[[ ! -f $HOME/failure || $(cat "$HOME/failure") != "$step" ]]
MOCK
cat > "$t/bin/node" <<'MOCK'
#!/usr/bin/env bash
set -eu
[[ -z ${ANDROID_UPLOAD_KEYSTORE_BASE64-}${GOOGLE_PLAY_SERVICE_ACCOUNT_JSON-}${APPLE_API_KEYS_DIR-} ]]
echo version >> "$HOME/log"
echo 1.2.3
MOCK
cat > "$t/bin/curl" <<'MOCK'
#!/usr/bin/env bash
set -eu
echo config >> "$HOME/log"
printf 'window.config={"SUPABASE_URL":"https://auth.example.test","SUPABASE_ANON_KEY":"sb_%s_%s"};\n' publishable fixture
MOCK
cat > "$t/repo/scripts/mobile-release/android.sh" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
platform=$(cat "$HOME/platform")
[[ $RELEASE_DIR == "$HOME/.reliant-mobile-releases/$platform/42" ]]
[[ $RELEASE_APP_ID == com.reliant.mobile && $RELEASE_VERSION == 1.2.3 && $RELEASE_BUILD_NUMBER == 42 && $RELEASE_COMMIT == "$(cat "$HOME/commit")" ]]
if [[ $1 == build ]]; then
  [[ $CI == 1 && $EXPO_NO_DOTENV == 1 && $EXPO_NO_TELEMETRY == 1 ]]
  [[ $EXPO_PUBLIC_RELIANT_PERSON_AUTH == true && $EXPO_PUBLIC_API_URL == https://api.reliantapi.com && $EXPO_PUBLIC_RELIANT_WEB_URL == https://app.reliantlabs.io ]]
  [[ $EXPO_PUBLIC_SUPABASE_URL == https://auth.example.test && $EXPO_PUBLIC_SUPABASE_PUBLISHABLE_KEY == "sb_""publishable_fixture" ]]
  [[ -z ${GOOGLE_PLAY_SERVICE_ACCOUNT_JSON-}${EXPO_PUBLIC_MOCK_API-}${EXPO_PUBLIC_FORGE_MOCK_API-}${EXPO_NO_CLIENT_ENV-}${EXPO_PUBLIC_RELIANT_CLOUD_AUTH-}${EXPO_PUBLIC_RELIANT_WORKSPACE_PREVIEW-} ]]
  if [[ $platform == android ]]; then
    [[ $ANDROID_UPLOAD_KEYSTORE_BASE64 == signing-marker && $ANDROID_UPLOAD_STORE_PASSWORD == store-marker && $ANDROID_UPLOAD_KEY_ALIAS == alias-marker && $ANDROID_UPLOAD_KEY_PASSWORD == password-marker ]]
  else
    [[ -z ${ANDROID_UPLOAD_KEYSTORE_BASE64-}${ANDROID_UPLOAD_STORE_PASSWORD-}${ANDROID_UPLOAD_KEY_ALIAS-}${ANDROID_UPLOAD_KEY_PASSWORD-}${APPLE_API_KEYS_DIR-} ]]
  fi
else
  [[ -z ${ANDROID_UPLOAD_KEYSTORE_BASE64-}${ANDROID_UPLOAD_STORE_PASSWORD-}${ANDROID_UPLOAD_KEY_ALIAS-}${ANDROID_UPLOAD_KEY_PASSWORD-} ]]
  if [[ $platform == android ]]; then [[ $GOOGLE_PLAY_SERVICE_ACCOUNT_JSON == play-marker ]]; else [[ $APPLE_API_KEYS_DIR == apple-marker ]]; fi
  [[ -f $RELEASE_DIR/artifact.sha256 && -f $RELEASE_DIR/upload-attempted.txt && ! -e $RELEASE_DIR/upload-accepted.txt ]]
fi
printf '%s\n' "$1" >> "$HOME/log"
[[ ! -f $HOME/failure || $(cat "$HOME/failure") != "$1" ]] || exit 1
if [[ $1 == build ]]; then
  if [[ $platform == android ]]; then artifact=Reliant.aab; else artifact=Reliant.ipa; fi
  printf artifact > "$RELEASE_DIR/$artifact"
fi
MOCK
cp "$t/repo/scripts/mobile-release/android.sh" "$t/repo/scripts/mobile-release/ios.sh"
chmod +x "$t/bin/"*
script="$t/repo/scripts/mobile-release/run.sh"
run() { bash "$script" "$platform" "$1" 42 "$commit" > "$HOME/output" 2>&1; }
expect_log() {
  printf '%s\n' "$@" > "$HOME/expected"
  diff -u "$HOME/expected" "$HOME/log"
}
reject() { if run "$1"; then echo "unexpected success: $platform $1" >&2; exit 1; fi; }
for platform in ios android; do
  printf '%s' "$platform" > "$HOME/platform"
  : > "$HOME/log"
  printf '%040d' 2 > "$HOME/commit"
  reject check
  [[ ! -s $HOME/log ]]
  reject release
  [[ ! -s $HOME/log ]]
  printf '%s' "$commit" > "$HOME/commit"
  touch "$HOME/dirty"
  reject check
  reject release
  [[ ! -s $HOME/log ]]
  rm "$HOME/dirty"
  run check
  expect_log install jest tsc
  [[ ! -e $HOME/.reliant-mobile-releases ]]
  grep -q 'No signing, upload or store credentials were used' "$HOME/output"
  # Check mode must also work on an entirely unprovisioned runner account.
  : > "$HOME/log"
  (unset ANDROID_UPLOAD_KEYSTORE_BASE64 ANDROID_UPLOAD_STORE_PASSWORD ANDROID_UPLOAD_KEY_ALIAS ANDROID_UPLOAD_KEY_PASSWORD GOOGLE_PLAY_SERVICE_ACCOUNT_JSON APPLE_API_KEYS_DIR
   run check)
  expect_log install jest tsc
  [[ ! -e $HOME/.reliant-mobile-releases ]]
  for failure in install jest tsc dirty-after build; do
    : > "$HOME/log"
    printf '%s' "$failure" > "$HOME/failure"
    reject release
    case "$failure" in
      install) expect_log install ;;
      jest) expect_log install jest ;;
      tsc|dirty-after) expect_log install jest tsc ;;
      build) expect_log install jest tsc version config build
        [[ -f $HOME/.reliant-mobile-releases/$platform/42/source.txt ]]
        [[ ! -e $HOME/.reliant-mobile-releases/$platform/42/upload-attempted.txt ]] ;;
    esac
    rm -rf "$HOME/.reliant-mobile-releases"
  done
  rm "$HOME/failure"
  : > "$HOME/log"
  run release
  expect_log install jest tsc version config build upload
  dir="$HOME/.reliant-mobile-releases/$platform/42"
  grep -Fqx "$commit $platform 1.2.3 42" "$dir/source.txt"
  [[ -s $dir/artifact.sha256 && -s $dir/upload-accepted.txt ]]
  # A replay must not rebuild or re-upload an already reserved number.
  : > "$HOME/log"
  reject release
  expect_log install jest tsc version
  rm -rf "$HOME/.reliant-mobile-releases"
done
echo 'mobile release entrypoint tests passed'
