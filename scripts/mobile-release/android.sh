#!/usr/bin/env bash
# Run from the isolated frontends/mobile checkout. Secrets arrive only in the
# environment, and are never passed as command arguments or written to the repo.
set -euo pipefail
umask 077
fail() { echo "android release: $*" >&2; exit 1; }
[[ $# == 1 && ($1 == build || $1 == upload) ]] || fail 'usage: android.sh build|upload'
: "${RELEASE_DIR:?}" "${RELEASE_APP_ID:?}" "${RELEASE_VERSION:?}" "${RELEASE_BUILD_NUMBER:?}"
[[ $RELEASE_DIR == /* && -d $RELEASE_DIR ]] || fail 'RELEASE_DIR must be an existing absolute directory'
[[ $RELEASE_APP_ID == com.reliant.mobile ]] || fail 'unexpected application ID'
[[ $RELEASE_BUILD_NUMBER =~ ^[1-9][0-9]{0,9}$ ]] || fail 'invalid versionCode'
(( 10#$RELEASE_BUILD_NUMBER <= 2100000000 )) || fail 'versionCode exceeds Google Play maximum'
[[ -n $RELEASE_VERSION ]] || fail 'empty version name'
artifact="$RELEASE_DIR/Reliant.aab"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/reliant-android.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT

verify_bundle() {
  local file=$1 value output
  [[ -f $file && ! -L $file ]] || fail 'missing bundle'
  for field in package android:versionCode android:versionName; do
    value=$(bundletool dump manifest --bundle="$file" --xpath="/manifest/@$field") || fail "cannot read $field"
    case "$field" in
      package) [[ $value == "$RELEASE_APP_ID" ]] || fail 'bundle package mismatch' ;;
      android:versionCode) [[ $value == "$RELEASE_BUILD_NUMBER" ]] || fail 'bundle versionCode mismatch' ;;
      android:versionName) [[ $value == "$RELEASE_VERSION" ]] || fail 'bundle version name mismatch' ;;
    esac
  done
  # A missing attribute makes bundletool's XPath lookup fail, just like a tool
  # error. Parse a successful full dump instead: Android defaults absence to false.
  bundletool dump manifest --bundle="$file" > "$tmp/manifest.xml" || fail 'cannot inspect manifest'
  value=$(python3 - "$tmp/manifest.xml" <<'PY'
import sys
import xml.etree.ElementTree as ET
root = ET.parse(sys.argv[1]).getroot()
assert root.tag == "manifest", "unexpected manifest root"
apps = root.findall("application")
assert len(apps) == 1, "expected one application"
print(apps[0].get("{http://schemas.android.com/apk/res/android}debuggable", "false"))
PY
  ) || fail 'cannot inspect debuggable flag'
  [[ $value == false ]] || fail 'debuggable bundle rejected'
  output=$(jarsigner -verify "$file" 2>&1) || fail 'bundle signature verification failed'
  [[ $output == *'jar verified.'* && $output != *'unsigned entries'* && $output != *'not signed'* ]] || fail 'unsigned bundle rejected'
  output=$(keytool -printcert -jarfile "$file" 2>&1) || fail 'cannot inspect bundle signer'
  [[ $output == *'SHA256:'* && $output != *'CN=Android Debug'* ]] || fail 'debug or missing bundle signer rejected'
}

if [[ $1 == build ]]; then
  : "${ANDROID_UPLOAD_KEYSTORE_BASE64:?}" "${ANDROID_UPLOAD_STORE_PASSWORD:?}" "${ANDROID_UPLOAD_KEY_ALIAS:?}" "${ANDROID_UPLOAD_KEY_PASSWORD:?}"
  [[ ! -e $artifact && ! -L $artifact ]] || fail 'artifact already exists'
  [[ -f app.json && -x node_modules/.bin/expo ]] || fail 'run from the installed mobile checkout'
  # Decode without exposing the encoded key in argv. A failed decode must not
  # leave a usable empty keystore; Gradle will fail closed if it cannot sign.
  printf '%s' "$ANDROID_UPLOAD_KEYSTORE_BASE64" | base64 -d > "$tmp/upload.keystore" || fail 'invalid keystore encoding'
  [[ -s $tmp/upload.keystore ]] || fail 'empty keystore'
  export RELIANT_ANDROID_KEYSTORE="$tmp/upload.keystore"
  # Expo's local CLI and the generated Gradle wrapper are pinned by the lockfile
  # and Expo SDK. Inject only at configuration time; never persist secrets in
  # gradle.properties or the generated Android tree.
  cat > "$tmp/signing.gradle" <<'GRADLE'
gradle.beforeProject { project ->
    project.plugins.withId('com.android.application') {
        project.android {
            defaultConfig.versionCode = Integer.parseInt(System.getenv('RELEASE_BUILD_NUMBER'))
            signingConfigs {
                reliantUpload {
                    storeFile = project.file(System.getenv('RELIANT_ANDROID_KEYSTORE'))
                    storePassword = System.getenv('ANDROID_UPLOAD_STORE_PASSWORD')
                    keyAlias = System.getenv('ANDROID_UPLOAD_KEY_ALIAS')
                    keyPassword = System.getenv('ANDROID_UPLOAD_KEY_PASSWORD')
                }
            }
            buildTypes.release.signingConfig = signingConfigs.reliantUpload
        }
        project.afterEvaluate {
            project.android.buildTypes.release.signingConfig = project.android.signingConfigs.reliantUpload
            project.android.defaultConfig.versionCode = Integer.parseInt(System.getenv('RELEASE_BUILD_NUMBER'))
        }
    }
}
GRADLE
  (unset ANDROID_UPLOAD_KEYSTORE_BASE64 ANDROID_UPLOAD_STORE_PASSWORD ANDROID_UPLOAD_KEY_ALIAS ANDROID_UPLOAD_KEY_PASSWORD RELIANT_ANDROID_KEYSTORE
   ./node_modules/.bin/expo prebuild --platform android --no-install --clean)
  unset ANDROID_UPLOAD_KEYSTORE_BASE64
  (cd android && ./gradlew --no-daemon --no-configuration-cache --init-script "$tmp/signing.gradle" bundleRelease)
  bundle=android/app/build/outputs/bundle/release/app-release.aab
  verify_bundle "$bundle"
  keytool -list -v -keystore "$RELIANT_ANDROID_KEYSTORE" -storepass:env ANDROID_UPLOAD_STORE_PASSWORD > "$tmp/certs" || fail 'cannot inspect upload keystore'
  actual=$(keytool -printcert -jarfile "$bundle" | grep 'SHA256:' | sed 's/^[[:space:]]*//') || fail 'cannot inspect bundle key'
  [[ -n $actual ]] && grep -Fqx "${actual}" < <(sed 's/^[[:space:]]*//' "$tmp/certs") || fail 'bundle was not signed by the upload keystore'
  # Stage on the destination filesystem, then link atomically without overwrite.
  stage=$(mktemp "$RELEASE_DIR/.android-aab.XXXXXXXX")
  trap 'rm -f -- "$stage"; rm -rf -- "$tmp"' EXIT
  cp "$bundle" "$stage"
  ln "$stage" "$artifact" || fail 'cannot create artifact without overwriting'
else
  : "${GOOGLE_PLAY_SERVICE_ACCOUNT_JSON:?}"
  verify_bundle "$artifact"
  # Same flags as the pinned forge googleplay.Upload preset. Play must
  # already have an app eligible for a completed internal release.
  export SUPPLY_JSON_KEY_DATA="$GOOGLE_PLAY_SERVICE_ACCOUNT_JSON"
  unset SUPPLY_JSON_KEY
  fastlane supply "--aab=$artifact" "--package_name=$RELEASE_APP_ID" \
    --track=internal --release_status=completed --skip_upload_apk=true \
    --skip_upload_metadata=true --skip_upload_changelogs=true \
    --skip_upload_images=true --skip_upload_screenshots=true
fi
