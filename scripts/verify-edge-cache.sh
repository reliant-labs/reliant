#!/usr/bin/env bash
# verify-edge-cache.sh — prove a release's downloads are cacheable at the edge,
# as Cloudflare serves them, so the next user's ~300 MB installer comes from a
# colo near them and not streamed across the world from R2.
#
# WHY. A new user's `brew install --cask reliant` took ~20 minutes. Installers
# were stored with no Cache-Control and the edge kept them a day, so every colo
# went cold daily and its first user of the day pulled the whole DMG from R2;
# blockmaps, AppImages, .debs and the CLI archives were not cached at all
# (cf-cache-status: DYNAMIC). Origin headers (scripts/release-prebuild.sh,
# scripts/release-cli.sh store-r2) and the zone's cache rule
# (scripts/downloads-cdn.sh) fix that; this reads what a client actually gets:
#
#   1. every versioned object of the release (installers, archives, blockmaps,
#      cli/<tag>/*) answers with Cache-Control `immutable` and a max-age of at
#      least a year, and a cf-cache-status that means "the edge caches this"
#      (HIT, MISS, EXPIRED, STALE, REVALIDATED, UPDATING; never DYNAMIC, BYPASS
#      or none)
#   2. every update feed of the channel and daemon-channels.json answers with
#      a max-age of at most 300 and no `immutable`: a feed the edge or a client
#      keeps longer leaves clients on the previous release
#
# Each object is fetched ONCE, one byte (Range: bytes=0-0): HEAD is never cached
# by Cloudflare (it answers DYNAMIC), and a full GET of eleven installers is
# gigabytes. On a miss Cloudflare still fills its cache with the whole object,
# so the check also warms the colo it runs from. An object larger than 512 MiB
# is a warning: Cloudflare does not cache a file over that size below Enterprise.
#
# Usage: scripts/verify-edge-cache.sh <vX.Y.Z> [--channel latest|alpha] [--base URL]
# Exit:  0 cacheable · 1 an object is missing or not cacheable as it should be ·
#        2 usage error
#
# Run by release.yml's "Verify published release" job. Design and the Cloudflare
# side: dev-docs/downloads-cdn.md. Self-test: scripts/test-verify-edge-cache.sh.
set -uo pipefail

usage() { sed -n '2,/^set -uo/p' "$0" | sed 's/^# \{0,1\}//; /^set -uo/d' >&2; exit 2; }

VERSION="${1:-}"
[ -n "$VERSION" ] || usage
shift
CHANNEL=latest
BASE_URL="https://downloads.reliantlabs.io"
while [ $# -gt 0 ]; do
  case "$1" in
    --channel) CHANNEL="${2:?--channel needs a value}"; shift 2 ;;
    --base) BASE_URL="${2:?--base needs a URL}"; shift 2 ;;
    -h|--help) usage ;;
    *) echo "verify-edge-cache: unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "verify-edge-cache: bad version '$VERSION' (want vX.Y.Z)" >&2; exit 2; }
case "$CHANNEL" in latest|alpha) ;; *) echo "verify-edge-cache: --channel must be latest or alpha" >&2; exit 2 ;; esac
V="${VERSION#v}"
BASE_URL="${BASE_URL%/}"

YEAR=31536000
FEED_MAX=300
# Cloudflare's largest cacheable file below Enterprise.
CACHE_MAX_BYTES=$((512 * 1024 * 1024))

fail=0
bad() { echo "FAIL  $*"; fail=1; }
ok() { echo "ok    $*"; }
warn() { echo "WARN  $*"; echo "::warning::$*"; }

# fetch <url>: one byte of it; sets STATUS, CC (cache-control), CF (cf-cache-status), SIZE.
fetch() {
  local h
  h="$(curl -sS -o /dev/null -D - -r 0-0 --max-time 60 "$1" 2> /dev/null | tr -d '\r')" || true
  STATUS="$(printf '%s\n' "$h" | sed -n 's/^HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | tail -1)"
  CC="$(printf '%s\n' "$h" | sed -n 's/^[Cc]ache-[Cc]ontrol:[[:space:]]*//p' | tail -1)"
  CF="$(printf '%s\n' "$h" | sed -n 's/^[Cc][Ff]-[Cc]ache-[Ss]tatus:[[:space:]]*//p' | tail -1)"
  SIZE="$(printf '%s\n' "$h" | sed -n 's/^[Cc]ontent-[Rr]ange:.*\/\([0-9]*\)$/\1/p' | tail -1)"
  STATUS="${STATUS:-000}"
}

# max_age <cache-control>: its max-age (s-maxage when present: that is what the edge uses), or empty.
max_age() {
  local cc s m
  cc="$(printf '%s' "$1" | tr 'A-Z' 'a-z')"
  s="$(printf '%s' "$cc" | sed -n 's/.*s-maxage=\([0-9]*\).*/\1/p')"
  m="$(printf '%s' "$cc" | sed 's/s-maxage=[0-9]*//' | sed -n 's/.*max-age=\([0-9]*\).*/\1/p')"
  echo "${s:-$m}"
}

edge_caches() {
  case "$(printf '%s' "$1" | tr 'a-z' 'A-Z')" in
    HIT|MISS|EXPIRED|STALE|REVALIDATED|UPDATING) return 0 ;;
    *) return 1 ;;
  esac
}

immutable() { # immutable <path>
  local url="$BASE_URL/$1" age
  fetch "$url"
  case "$STATUS" in 200|206) ;; *) bad "$STATUS $url"; return ;; esac
  age="$(max_age "$CC")"
  if ! printf '%s' "$CC" | grep -qi 'immutable' || [ -z "$age" ] || [ "$age" -lt "$YEAR" ]; then
    bad "$1: Cache-Control '${CC:-<none>}', want 'public, max-age=$YEAR, immutable' (it was uploaded without it)"
    return
  fi
  if ! edge_caches "$CF"; then
    bad "$1: cf-cache-status '${CF:-<none>}': the edge does not cache it (is the downloads cache rule applied? scripts/downloads-cdn.sh)"
    return
  fi
  if [ -n "$SIZE" ] && [ "$SIZE" -gt "$CACHE_MAX_BYTES" ]; then
    warn "$1 is $SIZE bytes, over Cloudflare's 512 MiB cacheable limit below Enterprise: it is streamed from R2 on every download"
  fi
  ok "$1 ($CF, $CC)"
}

short() { # short <path>
  local url="$BASE_URL/$1" age
  fetch "$url"
  case "$STATUS" in 200|206) ;; *) bad "$STATUS $url"; return ;; esac
  age="$(max_age "$CC")"
  if printf '%s' "$CC" | grep -qi 'immutable' || [ -z "$age" ] || [ "$age" -gt "$FEED_MAX" ]; then
    bad "$1: Cache-Control '${CC:-<none>}', want a max-age of at most ${FEED_MAX}s (public, max-age=60): a feed kept longer holds clients on the previous release"
    return
  fi
  ok "$1 (${CF:-<none>}, $CC)"
}

echo "== desktop installers, archives and blockmaps ($VERSION)"
for f in mac-arm64.dmg mac-arm64.zip mac-x64.dmg mac-x64.zip \
         mac-arm64.dmg.blockmap mac-x64.dmg.blockmap \
         win-x64.exe win-arm64.exe win-x64-portable.exe win-x64.exe.blockmap \
         linux-x86_64.AppImage linux-arm64.AppImage linux-amd64.deb linux-arm64.deb; do
  immutable "Reliant-$V-$f"
done

echo "== CLI (cli/$VERSION/)"
sums="$(curl -fsS --max-time 30 "$BASE_URL/cli/$VERSION/checksums.txt" 2> /dev/null || true)"
archives="$(printf '%s\n' "$sums" | awk 'NF == 2 { sub(/^\*/, "", $2); print $2 }')"
[ -n "$archives" ] || bad "cli/$VERSION/checksums.txt is missing or names no archive"
for f in checksums.txt daemon-channels.json reliant-release.sigstore.json $archives; do
  immutable "cli/$VERSION/$f"
done

echo "== update feeds ($CHANNEL channel) and the CLI channel manifest"
for f in "$CHANNEL-mac.yml" "$CHANNEL.yml" "$CHANNEL-linux.yml" "$CHANNEL-linux-arm64.yml" daemon-channels.json; do
  short "$f"
done

if [ "$fail" -ne 0 ]; then
  echo "verify-edge-cache: $VERSION is NOT cacheable at the edge as it should be (see FAIL lines; dev-docs/downloads-cdn.md)."
  exit 1
fi
echo "verify-edge-cache: $VERSION: every versioned object is immutable and edge-cached, every feed short-lived."
