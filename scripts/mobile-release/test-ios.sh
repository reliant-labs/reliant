#!/usr/bin/env bash
# Fake-tool contract test: no signing identity, Apple account, or network needed.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
t=$(mktemp -d "${TMPDIR:-/tmp}/ios-release-test.XXXXXXXX")
trap 'rm -rf "$t"' EXIT
mkdir -p "$t/bin" "$t/release" "$t/mobile" "$t/fixture/Reliant.app"
touch "$t/mobile/app.json" "$t/mobile/package.json" "$t/fixture/Reliant.app/embedded.mobileprovision"
export RELEASE_DIR="$t/release" RELEASE_COMMIT=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa RELEASE_BUILD_NUMBER=17 RELEASE_APP_ID=com.reliant.mobile RELEASE_VERSION=1.0.0
export APPLE_API_KEY_ID=ABC123 APPLE_API_ISSUER_ID=11111111-1111-1111-1111-111111111111 APPLE_APP_ID=123456 APPLE_API_KEYS_DIR="$t/keys"
mkdir "$APPLE_API_KEYS_DIR"
touch "$APPLE_API_KEYS_DIR/AuthKey_ABC123.p8"
export FIXTURE="$t/fixture" TEST_LOG="$t/uploaded" PATH="$t/bin:$PATH"
python3 - <<'PY'
import hashlib, os, plistlib
r, f = os.environ['RELEASE_DIR'], os.environ['FIXTURE']
team, app = '23P64LQTZD', 'com.reliant.mobile'
def write(p, v):
    with open(p, 'wb') as out: plistlib.dump(v, out)
ent = {'application-identifier': team+'.'+app, 'com.apple.developer.team-identifier':team, 'com.apple.developer.applesignin':['Default'], 'get-task-allow':False}
write(f+'/ent.plist', ent)
write(f+'/profile.plist', {'TeamIdentifier':[team], 'Entitlements':ent})
write(f+'/Reliant.app/Info.plist', {'CFBundleIdentifier':app, 'CFBundleShortVersionString':'1.0.0', 'CFBundleVersion':'17', 'ITSAppUsesNonExemptEncryption':False})
write(r+'/ios-export-options.plist', {'method':'app-store-connect','destination':'export','teamID':team,'testFlightInternalTestingOnly':True})
with open(r+'/Reliant.ipa','wb') as out: out.write(b'fake IPA')
def digest(p):
    with open(p,'rb') as inp: return hashlib.sha256(inp.read()).hexdigest()
with open(r+'/ios-provenance.txt','w') as out:
    out.write('commit='+os.environ['RELEASE_COMMIT']+'\napp_id='+app+'\nversion=1.0.0\nbuild=17\n'+digest(r+'/Reliant.ipa')+'\n'+digest(r+'/ios-export-options.plist')+'\n')
PY
cat >"$t/bin/ditto" <<'SH'
#!/usr/bin/env bash
mkdir -p "$4/Payload"
cp -R "$FIXTURE/Reliant.app" "$4/Payload/"
SH
cat >"$t/bin/codesign" <<'SH'
#!/usr/bin/env bash
case "$1" in
  --verify) exit 0 ;;
  -d) cat "$FIXTURE/ent.plist" ;;
  -dv) echo 'TeamIdentifier=23P64LQTZD' >&2 ;;
  *) exit 1 ;;
esac
SH
cat >"$t/bin/security" <<'SH'
#!/usr/bin/env bash
cat "$FIXTURE/profile.plist"
SH
cat >"$t/bin/xcrun" <<'SH'
#!/usr/bin/env bash
set -eu
[[ $1 == altool && $2 == --upload-package ]]
[[ -z ${APPLE_API_PRIVATE_KEY+x} && -f "$API_PRIVATE_KEYS_DIR/AuthKey_ABC123.p8" ]]
printf '%s\n' "$@" > "$TEST_LOG"
SH
chmod +x "$t/bin/"*
cd "$t/mobile"
bash "$root/scripts/mobile-release/ios.sh" upload
[[ -s $TEST_LOG ]]
[[ -z $(ls -A "$RELEASE_DIR" | grep '^\.ios-work\.' || true) ]]
rm "$TEST_LOG"
# An internally consistent manifest cannot make an unrestricted export acceptable.
cp "$RELEASE_DIR/ios-export-options.plist" "$t/options.original"
cp "$RELEASE_DIR/ios-provenance.txt" "$t/provenance.original"
python3 - <<'PY'
import hashlib, os, plistlib
r = os.environ['RELEASE_DIR']
p = r+'/ios-export-options.plist'
with open(p, 'rb') as f: options = plistlib.load(f)
options['testFlightInternalTestingOnly'] = False
with open(p, 'wb') as f: plistlib.dump(options, f)
with open(p, 'rb') as f: digest = hashlib.sha256(f.read()).hexdigest()
p = r+'/ios-provenance.txt'
with open(p) as f: lines = f.read().splitlines()
lines[-1] = digest
with open(p, 'w') as f: f.write('\n'.join(lines)+'\n')
PY
if bash "$root/scripts/mobile-release/ios.sh" upload 2>/dev/null; then echo 'unrestricted export accepted' >&2; exit 1; fi
[[ ! -e $TEST_LOG ]]
cp "$t/options.original" "$RELEASE_DIR/ios-export-options.plist"
cp "$t/provenance.original" "$RELEASE_DIR/ios-provenance.txt"
printf tampered >>"$RELEASE_DIR/Reliant.ipa"
if bash "$root/scripts/mobile-release/ios.sh" upload 2>/dev/null; then echo 'tampered IPA accepted' >&2; exit 1; fi
[[ ! -e $TEST_LOG ]]
if RELEASE_BUILD_NUMBER=0 bash "$root/scripts/mobile-release/ios.sh" upload 2>/dev/null; then echo 'invalid build accepted' >&2; exit 1; fi
if bash "$root/scripts/mobile-release/ios.sh" build 2>/dev/null; then echo 'existing artifact overwritten' >&2; exit 1; fi
echo 'iOS fake-tool checks passed'
