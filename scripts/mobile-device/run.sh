#!/usr/bin/env bash
# Native sign-in device checks: scaffold a fresh mobile-only forge project,
# bring its dev stack up, build a Debug dev client, drive it with Maestro on a
# booted iOS simulator or Android emulator, and tear the stack down.
#
#   scripts/mobile-device/run.sh ios|android
#
# It does what a person did by hand in the device acceptance runs: sign in
# through the login broker's built-in page and consent, relaunch and keep the
# session, sign out and be asked for credentials again, and (Android) force-stop
# with the Custom Tab open and sign in again. The flows are in flows/.
#
# Needs, already on PATH: go, node, pnpm, maestro, and (ios) Xcode with a booted
# simulator or (android) the SDK with a booted emulator. Docker is NOT needed:
# the dev IdP (Zitadel), Postgres and Mailpit run as host processes, and the
# optional ClickStack/alertmanager containers are skipped when Docker is absent.
#
# Environment (all optional):
#   FORGE              a forge binary to use; default: built from this checkout
#   WORK_DIR           where the project is made; default: a fresh temp dir
#   ARTIFACTS_DIR      logs, screenshots and Maestro output; default: $WORK_DIR/artifacts
#   DEVICE             simulator UDID, or emulator serial; default: the booted one
#   KEEP_STACK=1       leave `forge env up dev` running at the end (local debugging)
#   PROJECT            project name; default: devflow
#   EMAIL, PASSWORD    the dev IdP's seeded admin; default admin@<project>.localhost / Password1!
set -euo pipefail

platform="${1:-}"
case "$platform" in
  ios|android) ;;
  *) echo "usage: $0 ios|android" >&2; exit 2 ;;
esac

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
project="${PROJECT:-devflow}"
work="${WORK_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/forge-mobile-device.XXXXXX")}"
mkdir -p "$work"
# macOS's /tmp and /var are symlinks, and KCL resolves paths through them badly.
work="$(cd "$work" && pwd -P)"
artifacts="${ARTIFACTS_DIR:-$work/artifacts}"
mkdir -p "$artifacts"
export LANG="${LANG:-en_US.UTF-8}" LC_ALL="${LC_ALL:-en_US.UTF-8}" # CocoaPods refuses a non-UTF-8 locale
export CI="${CI:-1}" EXPO_NO_TELEMETRY=1 MAESTRO_CLI_NO_ANALYTICS=1 MAESTRO_CLI_ANALYSIS_NOTIFICATION_DISABLED=true

log() { printf '\n==> %s\n' "$*"; }

# The API reaches the device through this host: the simulator shares the Mac's
# loopback; the emulator's alias for its host is 10.0.2.2. The broker advertises
# it as the sign-in page's origin (HANDOFF_BASE_URL), so it must be reachable
# from the device's browser, not just from the app.
case "$platform" in
  ios) device_host=127.0.0.1 ;;
  android) device_host=10.0.2.2 ;;
esac

forge="${FORGE:-}"
if [ -z "$forge" ]; then
  log "build forge from $repo"
  forge="$work/bin/forge"
  (cd "$repo" && go build -o "$forge" ./cmd/forge)
fi

email="${EMAIL:-admin@$project.localhost}"
password="${PASSWORD:-Password1!}"
proj="$work/$project"
stack_up=0

# Stop only what this run started. `env down` is scoped to this project's env.
cleanup() {
  local rc=$?
  set +e
  if [ -d "$proj/.forge/logs" ]; then
    mkdir -p "$artifacts/forge-logs"
    cp -R "$proj/.forge/logs/dev/." "$artifacts/forge-logs/" 2>/dev/null
  fi
  if [ "$stack_up" = 1 ] && [ "${KEEP_STACK:-0}" != 1 ]; then
    log "forge env down dev"
    (cd "$proj" && "$forge" env down dev) >"$artifacts/env-down.log" 2>&1
  fi
  exit "$rc"
}
trap cleanup EXIT

log "scaffold $project (mobile only, dev env)"
(
  cd "$work"
  "$forge" project new "$project" --envs dev --link-forge
  cd "$project"
  "$forge" scaffold frontend mobile --kind mobile
) >"$artifacts/scaffold.log" 2>&1 || { tail -40 "$artifacts/scaffold.log"; exit 1; }

log "forge env up dev --device-host $device_host"
(cd "$proj" && "$forge" env up dev --background --no-seed --device-host "$device_host") >"$artifacts/env-up.log" 2>&1 || {
  stack_up=1
  tail -60 "$artifacts/env-up.log"
  exit 1
}
stack_up=1

# env up picks Metro's port (8081 when free, else an ephemeral one).
metro_port="$(sed -n 's/.*frontend mobile: Metro dev port \([0-9][0-9]*\).*/\1/p; s/.*Metro is on :\([0-9][0-9]*\),.*/\1/p' "$artifacts/env-up.log" | head -1)"
metro_port="${metro_port:-8081}"
echo "Metro on :$metro_port"

app_id="$(sed -n 's/.*"scheme": *"\([^"]*\)".*/\1/p' "$proj/frontends/mobile/app.json" | head -1)"
[ -n "$app_id" ] || { echo "no expo.scheme in app.json" >&2; exit 1; }
echo "app id: $app_id"

mobile="$proj/frontends/mobile"
maestro_args=(test -e "APP_ID=$app_id" -e "EMAIL=$email" -e "PASSWORD=$password")

# A runner is slower and busier than a laptop. The first request for the JS
# bundle makes Metro transform everything (~30s on a 2-core runner), which on an
# emulator starves the launcher into an ANR, and the IdP's first authorize
# request can outlast the broker's 15s timeout. Do both once, here, before any
# flow's clock starts. Neither is fatal: a flow reports what actually broke.
warm_metro() {
  local plat="$1" url
  url="$(curl -fsS --max-time 120 -H "expo-platform: $plat" "http://127.0.0.1:$metro_port/" |
    python3 -c 'import json,sys; print(json.load(sys.stdin)["launchAsset"]["url"])')" || { echo "warm-up: no manifest from Metro"; return 0; }
  echo "warm-up: bundling for $plat"
  curl -fsS --max-time 900 -o /dev/null -w 'warm-up: bundle %{http_code} in %{time_total}s\n' "$url" || echo "warm-up: bundle request failed"
}

warm_idp() {
  python3 - "$proj/secrets/dev.yaml" <<'PY' || true
import re, sys, time, urllib.parse, urllib.request, urllib.error

env = {}
for line in open(sys.argv[1]):
    m = re.match(r'^([A-Z_]+):\s*"?([^"\n]*)"?\s*$', line)
    if m:
        env[m.group(1)] = m.group(2)
base, cid, redirect = env.get("IDP_BASE"), env.get("OIDC_CLIENT_ID"), env.get("OIDC_REDIRECT_URI")
if not (base and cid and redirect):
    print("warm-up: no IdP settings in secrets/dev.yaml")
    sys.exit(0)
q = urllib.parse.urlencode({"client_id": cid, "response_type": "code", "redirect_uri": redirect, "scope": "openid",
                            "code_challenge": "warmwarmwarmwarmwarmwarmwarmwarmwarmwarmwar", "code_challenge_method": "S256", "state": "warm"})

class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None

opener = urllib.request.build_opener(NoRedirect)
for attempt in range(1, 13):
    t = time.time()
    try:
        code = opener.open(base + "/oauth/v2/authorize?" + q, timeout=60).status
    except urllib.error.HTTPError as e:
        code = e.code
    except Exception as e:
        code = type(e).__name__
    took = time.time() - t
    print(f"warm-up: IdP authorize #{attempt}: {code} in {took:.1f}s")
    if took < 3 and code in (302, 303):
        break
    time.sleep(5)
PY
}

case "$platform" in
ios)
  device="${DEVICE:-$(xcrun simctl list devices booted | sed -n 's/.*(\([0-9A-F-]\{36\}\)) (Booted).*/\1/p' | head -1)}"
  [ -n "$device" ] || { echo "no booted iOS simulator (set DEVICE)" >&2; exit 1; }
  echo "simulator: $device"

  # A copy from an earlier run keeps its session in the keychain, which this
  # project's fresh IdP no longer knows.
  xcrun simctl uninstall "$device" "$app_id" 2>/dev/null || true
  # Build only. `expo run:ios` would also install the app and then open it
  # with `simctl openurl`, which times out (NSPOSIXErrorDomain 60) on a loaded
  # runner and fails the whole command even though the build is fine. So the
  # build is device-less and this script installs and launches the app itself,
  # with bounded retries.
  log "build the Debug dev client (iOS)"
  rm -rf "$work/ios-app"
  (cd "$mobile" && RCT_METRO_PORT="$metro_port" npx expo run:ios --no-bundler --device generic --output "$work/ios-app") >"$artifacts/ios-build.log" 2>&1 \
    || { tail -60 "$artifacts/ios-build.log"; exit 1; }
  app_path="$(find "$work/ios-app" -maxdepth 2 -name '*.app' -type d | head -1)"
  [ -d "$app_path" ] || { echo "cannot find the built .app under $work/ios-app" >&2; tail -30 "$artifacts/ios-build.log"; exit 1; }
  bundle_id="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$app_path/Info.plist")"
  if [ "$metro_port" != 8081 ]; then
    # The dev client looks for Metro at RCTMetroPort, which the build leaves at
    # 8081 whatever RCT_METRO_PORT said. A free 8081 (CI) never gets here.
    /usr/libexec/PlistBuddy -c "Set :RCTMetroPort $metro_port" "$app_path/Info.plist"
    codesign --force --sign - "$app_path" >/dev/null
  fi

  log "install and launch $bundle_id on the simulator"
  # Each simctl call gets its own deadline and a few tries: a slow runner can
  # stall one for minutes, and a retry usually goes straight through.
  retry() { # retry <tries> <seconds> <description> <command...>
    local tries="$1" secs="$2" what="$3" n
    shift 3
    for n in $(seq 1 "$tries"); do
      if perl -e 'alarm shift; exec @ARGV' "$secs" "$@"; then return 0; fi
      echo "$what: attempt $n/$tries failed"
      sleep 5
    done
    return 1
  }
  retry 3 120 "simctl install" xcrun simctl install "$device" "$app_path" \
    || { echo "could not install $app_path" >&2; exit 1; }
  xcrun simctl get_app_container "$device" "$bundle_id" >/dev/null \
    || { echo "$bundle_id is not installed after simctl install" >&2; exit 1; }
  launched="$work/simctl-launch.out"
  retry 3 60 "simctl launch" sh -c 'xcrun simctl launch "$0" "$1" | tee "$2"' "$device" "$bundle_id" "$launched" \
    || { echo "could not launch $bundle_id" >&2; exit 1; }
  # `launch` prints "<bundle id>: <pid>". Simulator processes are host
  # processes, so the app is running if that pid still exists a few seconds on.
  app_pid="$(sed -n 's/^.*: \([0-9][0-9]*\)$/\1/p' "$launched" | tail -1)"
  sleep 5
  [ -n "$app_pid" ] && kill -0 "$app_pid" 2>/dev/null \
    || { echo "$bundle_id is not running after launch (pid '${app_pid:-?}')" >&2; exit 1; }
  flows=(01-sign-in 02-relaunch-keeps-session 03-sign-out-then-credentials)
  ;;
android)
  device="${DEVICE:-$(adb devices | awk '$2=="device" && $1 ~ /^emulator-/ {print $1; exit}')}"
  [ -n "$device" ] || { echo "no booted Android emulator (set DEVICE)" >&2; exit 1; }
  echo "emulator: $device"

  adb -s "$device" uninstall "$app_id" >/dev/null 2>&1 || true
  log "build the Debug dev client (Android)"
  (cd "$mobile" && RCT_METRO_PORT="$metro_port" ANDROID_SERIAL="$device" npx expo run:android --no-bundler --device "$device") >"$artifacts/android-build.log" 2>&1 \
    || { tail -60 "$artifacts/android-build.log"; exit 1; }
  # The dev client reads its Metro host from this preference. Setting it here
  # keeps the launch deterministic when Metro is not on 8081, and stops Expo's
  # own auto-open from pointing the app at someone else's Metro.
  # A fresh emulator's Chrome opens a first-run welcome screen over the
  # Custom Tab. Its command-line file is honoured by a debuggable image
  # (google_apis) and skips that screen and the sign-in/data-sharing prompts.
  adb -s "$device" shell "echo 'chrome --disable-fre --no-default-browser-check --no-first-run' > /data/local/tmp/chrome-command-line && chmod 755 /data/local/tmp/chrome-command-line" || true
  # A slow runner can still hit an ANR; its dialog would hide the app.
  adb -s "$device" shell settings put global hide_error_dialogs 1
  adb -s "$device" shell am force-stop "$app_id"
  adb -s "$device" shell "run-as $app_id sh -c 'mkdir -p shared_prefs && cat > shared_prefs/${app_id}_preferences.xml'" <<EOF
<?xml version='1.0' encoding='utf-8' standalone='yes' ?>
<map>
    <string name="debug_http_host">10.0.2.2:$metro_port</string>
</map>
EOF
  flows=(01-sign-in 02-relaunch-keeps-session 03-sign-out-then-credentials 04-android-force-stop-mid-signin)
  ;;
esac

log "warm up Metro and the IdP"
warm_metro "$platform"
warm_idp

log "run the Maestro flows on $device"
rc=0
for flow in "${flows[@]}"; do
  echo "--- $flow"
  mkdir -p "$artifacts/maestro/$flow"
  # Each flow starts from the state the one before left, so stop at the first
  # failure: running on would only bury its cause.
  if ! maestro --device "$device" "${maestro_args[@]}" \
        --format JUNIT --output "$artifacts/maestro/$flow/report.xml" \
        --test-output-dir "$artifacts/maestro/$flow" \
        "$here/flows/$flow.yaml" 2>&1 | tee "$artifacts/maestro/$flow/output.log"; then
    rc=1
    break
  fi
done

case "$platform" in
ios) xcrun simctl io "$device" screenshot --type=png "$artifacts/final-screen.png" >/dev/null 2>&1 || true ;;
android) adb -s "$device" exec-out screencap -p >"$artifacts/final-screen.png" 2>/dev/null || true ;;
esac
# The api's own record of what it saw: one auth_signed_in per sign-in, one
# auth_signed_out per sign-out.
grep -a 'product.auth_' "$proj/.forge/logs/dev/api.log" >"$artifacts/api-auth-events.txt" 2>/dev/null || true
echo "auth events: $(grep -c auth_signed_in "$artifacts/api-auth-events.txt" || true) signed in, $(grep -c auth_signed_out "$artifacts/api-auth-events.txt" || true) signed out"

if [ "$rc" = 0 ]; then log "all $platform flows passed"; else log "a $platform flow FAILED (artifacts: $artifacts)"; fi
exit "$rc"
