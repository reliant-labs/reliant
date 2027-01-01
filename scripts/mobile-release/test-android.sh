#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
mkdir -p "$t/bin" "$t/release"
export RELEASE_DIR="$t/release" RELEASE_APP_ID=com.reliant.mobile RELEASE_VERSION=1.0.0 RELEASE_BUILD_NUMBER=42
export GOOGLE_PLAY_SERVICE_ACCOUNT_JSON='{"secret":"test"}' PATH="$t/bin:$PATH" TEST_TMP="$t"
printf aab > "$RELEASE_DIR/Reliant.aab"
cat > "$t/bin/bundletool" <<'MOCK'
#!/usr/bin/env bash
case "$*" in
  *'/manifest/@package'*) echo "${MOCK_PACKAGE:-com.reliant.mobile}" ;;
  *'/manifest/@android:versionCode'*) echo "${MOCK_CODE:-42}" ;;
  *'/manifest/@android:versionName'*) echo "${MOCK_VERSION:-1.0.0}" ;;
  *'/manifest/application/@android:debuggable'*)
    if [[ ${MOCK_DEBUG:-false} == absent ]]; then
      echo 'XPath expression did not match any nodes' >&2
      exit 1
    fi
    printf '%s' "${MOCK_DEBUG:-false}" ;;
  'dump manifest --bundle='*)
    case "${MOCK_DEBUG:-false}" in
      tool-error) exit 1 ;;
      malformed) echo '<manifest'; exit 0 ;;
      no-application) echo '<manifest/>'; exit 0 ;;
      absent) attr= ;;
      *) attr="android:debuggable=\"${MOCK_DEBUG:-false}\"" ;;
    esac
    printf '<manifest xmlns:android="http://schemas.android.com/apk/res/android"><application %s/></manifest>\n' "$attr" ;;
  *) exit 1 ;;
esac
MOCK
cat > "$t/bin/jarsigner" <<'MOCK'
#!/usr/bin/env bash
echo "${MOCK_SIGNATURE:-jar verified.}"
MOCK
cat > "$t/bin/keytool" <<'MOCK'
#!/usr/bin/env bash
echo "${MOCK_SIGNER:-SHA256: AA:BB}"
MOCK
cat > "$t/bin/fastlane" <<'MOCK'
#!/usr/bin/env bash
printf '%s\n' "$@" > "$TEST_TMP/args"
[[ ${SUPPLY_JSON_KEY_DATA:-} == '{"secret":"test"}' && -z ${SUPPLY_JSON_KEY:-} ]]
MOCK
chmod +x "$t/bin/"*
script="$root/scripts/mobile-release/android.sh"
bash "$script" upload
for arg in supply "--aab=$RELEASE_DIR/Reliant.aab" --package_name=com.reliant.mobile --track=internal --release_status=completed --skip_upload_apk=true --skip_upload_metadata=true --skip_upload_changelogs=true --skip_upload_images=true --skip_upload_screenshots=true; do
  grep -Fqx -- "$arg" "$t/args" || { echo "missing $arg" >&2; exit 1; }
done
[[ $(wc -l < "$t/args" | tr -d ' ') == 10 ]]
reject() {
  rm -f "$t/args"
  if env "$@" bash "$script" upload >/dev/null 2>&1; then echo "unexpected success: $*" >&2; exit 1; fi
  [[ ! -e $t/args ]] || { echo 'uploaded invalid bundle' >&2; exit 1; }
}
reject MOCK_PACKAGE=com.other.app
reject MOCK_CODE=43
reject MOCK_VERSION=2.0
reject MOCK_DEBUG=true
reject MOCK_DEBUG=tool-error
reject MOCK_DEBUG=malformed
reject MOCK_DEBUG=no-application
# Reproduce bundletool's missing-node exit, then prove the full-dump path accepts
# that same ordinary release manifest without ignoring actual tool failures.
if MOCK_DEBUG=absent bundletool dump manifest --bundle="$RELEASE_DIR/Reliant.aab" --xpath='/manifest/application/@android:debuggable' > /dev/null 2>&1; then
  echo 'missing attribute must fail XPath lookup' >&2; exit 1
fi
MOCK_DEBUG=absent bash "$script" upload
[[ -s $t/args ]]
reject 'MOCK_SIGNATURE=jar is unsigned.'
reject 'MOCK_SIGNER=CN=Android Debug'
reject RELEASE_BUILD_NUMBER=2100000001
reject RELEASE_BUILD_NUMBER=01
reject GOOGLE_PLAY_SERVICE_ACCOUNT_JSON=
echo 'android release tests passed'
