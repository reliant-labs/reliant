#!/usr/bin/env bash
# Run from frontends/mobile in the isolated source checkout. Signing must already
# be provisioned on the runner; the App Store Connect API key is upload-only.
set -euo pipefail
umask 077
fail() { echo "iOS release: $*" >&2; exit 1; }
[[ $# == 1 && ( $1 == build || $1 == upload ) ]] || fail 'expected build or upload'
: "${RELEASE_DIR:?}" "${RELEASE_COMMIT:?}" "${RELEASE_BUILD_NUMBER:?}" "${RELEASE_APP_ID:?}" "${RELEASE_VERSION:?}"
[[ $RELEASE_DIR = /* && -d $RELEASE_DIR && ! -L $RELEASE_DIR ]] || fail 'RELEASE_DIR must be an existing absolute directory'
[[ $RELEASE_COMMIT =~ ^[0-9a-f]{40}$ ]] || fail 'invalid commit'
[[ $RELEASE_BUILD_NUMBER =~ ^[1-9][0-9]*$ ]] || fail 'invalid build number'
[[ $RELEASE_APP_ID == com.reliant.mobile ]] || fail 'unexpected app ID'
[[ $RELEASE_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'invalid version'
[[ -f app.json && -f package.json ]] || fail 'run from frontends/mobile'
team=23P64LQTZD
ipa="$RELEASE_DIR/Reliant.ipa"
options="$RELEASE_DIR/ios-export-options.plist"
provenance="$RELEASE_DIR/ios-provenance.txt"
work=$(mktemp -d "$RELEASE_DIR/.ios-work.XXXXXXXX")
trap 'rm -rf "$work"' EXIT

# Validate the actual signed application as well as the profile embedded in it.
validate_app() {
  local app=$1 ent="$work/entitlements.plist" profile="$work/profile.plist" sig="$work/signature.txt"
  [[ -d $app && -f $app/embedded.mobileprovision ]] || fail 'missing app or provisioning profile'
  codesign --verify --deep --strict "$app"
  codesign -d --entitlements - --xml "$app" >"$ent" 2>/dev/null
  codesign -dv --verbose=2 "$app" 2>"$sig"
  grep -qx "TeamIdentifier=$team" "$sig" || fail 'wrong signing team'
  security cms -D -i "$app/embedded.mobileprovision" >"$profile"
  python3 - "$app/Info.plist" "$ent" "$profile" "$RELEASE_APP_ID" "$RELEASE_VERSION" "$RELEASE_BUILD_NUMBER" "$team" <<'PY'
import plistlib, sys
info, ent, profile = (plistlib.load(open(p, 'rb')) for p in sys.argv[1:4])
app_id, version, build, team = sys.argv[4:]
def require(condition, message):
    if not condition:
        raise SystemExit('iOS release: ' + message)
require(info.get('CFBundleIdentifier') == app_id, 'wrong bundle ID')
require(info.get('CFBundleShortVersionString') == version, 'wrong version')
require(info.get('CFBundleVersion') == build, 'wrong build number')
require(info.get('ITSAppUsesNonExemptEncryption') is False, 'missing export compliance declaration')
require(ent.get('application-identifier') == team + '.' + app_id, 'wrong signed application identifier')
require(ent.get('com.apple.developer.team-identifier') == team, 'wrong signed team')
require('Default' in ent.get('com.apple.developer.applesignin', []), 'missing Apple Sign In entitlement')
require('aps-environment' not in ent, 'unexpected APNs entitlement')
require(ent.get('get-task-allow') is False, 'not a distribution signature')
pent = profile.get('Entitlements', {})
require(team in profile.get('TeamIdentifier', []), 'wrong profile team')
require(pent.get('application-identifier') == team + '.' + app_id, 'wrong profile app ID')
require(pent.get('get-task-allow') is False, 'not a distribution profile')
require('Default' in pent.get('com.apple.developer.applesignin', []), 'profile lacks Apple Sign In')
require('aps-environment' not in pent, 'profile permits APNs')
require('ProvisionedDevices' not in profile and not profile.get('ProvisionsAllDevices', False), 'not an App Store profile')
PY
}
validate_ipa() {
  mkdir "$work/unpacked"
  ditto -x -k "$ipa" "$work/unpacked"
  local apps=("$work"/unpacked/Payload/*.app)
  [[ ${#apps[@]} == 1 && -d ${apps[0]} ]] || fail 'expected exactly one app in IPA'
  validate_app "${apps[0]}"
  rm -rf "$work/unpacked"
}
if [[ $1 == build ]]; then
  [[ ! -e $ipa && ! -e $options && ! -e $provenance ]] || fail 'release output already exists'
  [[ -d node_modules ]] || fail 'install frozen dependencies first'
  # The entire checkout is already isolated. Keep the app in place so Expo and
  # Metro see its workspace-linked SDK and app-core at their normal paths.
  [[ ! -e ios && ! -L ios ]] || fail 'expected a fresh checkout with no iOS project'
  pnpm exec expo prebuild --platform ios --no-install
  (cd ios && pod install)
  /usr/libexec/PlistBuddy -c "Set :CFBundleVersion $RELEASE_BUILD_NUMBER" ios/Reliant/Info.plist
  xcodebuild -quiet -workspace ios/Reliant.xcworkspace -scheme Reliant -configuration Release -destination 'generic/platform=iOS' -derivedDataPath "$work/derived" -archivePath "$work/Reliant.xcarchive" DEVELOPMENT_TEAM="$team" CODE_SIGN_STYLE=Automatic CURRENT_PROJECT_VERSION="$RELEASE_BUILD_NUMBER" archive
  # Xcode may sign the archive for development and re-sign during export.
  # Validate the final distribution signature on the IPA, not the archive.
  cat >"$work/export.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>method</key><string>app-store-connect</string>
<key>destination</key><string>export</string>
<key>signingStyle</key><string>automatic</string>
<key>teamID</key><string>23P64LQTZD</string>
<key>testFlightInternalTestingOnly</key><true/>
<key>manageAppVersionAndBuildNumber</key><false/>
</dict></plist>
PLIST
  xcodebuild -exportArchive -archivePath "$work/Reliant.xcarchive" -exportPath "$work/export" -exportOptionsPlist "$work/export.plist"
  [[ -f $work/export/Reliant.ipa ]] || fail 'Xcode did not export Reliant.ipa'
  # Publish without replacing artifacts from another invocation.
  ln "$work/export/Reliant.ipa" "$ipa" || fail 'cannot publish IPA (release directory must share the temporary filesystem)'
  validate_ipa
  ln "$work/export.plist" "$options" || fail 'cannot publish export options'
  { printf 'commit=%s\napp_id=%s\nversion=%s\nbuild=%s\n' "$RELEASE_COMMIT" "$RELEASE_APP_ID" "$RELEASE_VERSION" "$RELEASE_BUILD_NUMBER"; shasum -a 256 "$ipa" "$options" | awk '{print $1}'; } >"$work/provenance"
  ln "$work/provenance" "$provenance" || fail 'cannot publish provenance'
  echo 'Internal-only signed IPA exported and verified.'
else
  [[ -f $ipa && -f $options && -f $provenance && ! -L $ipa && ! -L $options && ! -L $provenance ]] || fail 'missing release artifact or provenance'
  python3 - "$options" "$provenance" "$ipa" "$RELEASE_COMMIT" "$RELEASE_APP_ID" "$RELEASE_VERSION" "$RELEASE_BUILD_NUMBER" <<'PY'
import hashlib, plistlib, sys
options, provenance, ipa, commit, app_id, version, build = sys.argv[1:]
with open(options, 'rb') as f: o = plistlib.load(f)
if o.get('testFlightInternalTestingOnly') is not True or o.get('method') != 'app-store-connect' or o.get('destination') != 'export' or o.get('teamID') != '23P64LQTZD':
    raise SystemExit('iOS release: invalid internal-only export options')
def digest(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b''): h.update(chunk)
    return h.hexdigest()
expected = [f'commit={commit}', f'app_id={app_id}', f'version={version}', f'build={build}', digest(ipa), digest(options)]
with open(provenance) as f: actual = f.read().splitlines()
if actual != expected: raise SystemExit('iOS release: provenance mismatch')
PY
  validate_ipa
  : "${APPLE_API_KEYS_DIR:?}" "${APPLE_API_KEY_ID:?}" "${APPLE_API_ISSUER_ID:?}" "${APPLE_APP_ID:?}"
  [[ $APPLE_API_KEY_ID =~ ^[A-Za-z0-9]+$ && $APPLE_API_ISSUER_ID =~ ^[A-Fa-f0-9-]+$ && $APPLE_APP_ID =~ ^[0-9]+$ ]] || fail 'invalid App Store Connect IDs'
  [[ $APPLE_API_KEYS_DIR = /* && -d $APPLE_API_KEYS_DIR && -f $APPLE_API_KEYS_DIR/AuthKey_${APPLE_API_KEY_ID}.p8 ]] || fail 'expected explicitly provisioned API key directory'
  mkdir "$work/home" "$work/upload"
  # Isolate altool's documented key search paths from the runner's home/cwd.
  # The shell never reads or copies the operator-provisioned private key.
  cd "$work/upload"
  env -u APPLE_API_PRIVATE_KEY HOME="$work/home" API_PRIVATE_KEYS_DIR="$APPLE_API_KEYS_DIR" xcrun altool --upload-package "$ipa" --type ios --apiKey "$APPLE_API_KEY_ID" --apiIssuer "$APPLE_API_ISSUER_ID" --apple-id "$APPLE_APP_ID" --bundle-id "$RELEASE_APP_ID" --bundle-version "$RELEASE_BUILD_NUMBER" --bundle-short-version-string "$RELEASE_VERSION"
fi
