#!/usr/bin/env bash
# Hermetic self-test of scripts/verify-edge-cache.sh: a release passes only when every
# versioned object (installers, archives, blockmaps, cli/<tag>/*) is served immutable
# for a year with a cf-cache-status the edge caches under, and every feed is short-lived.
# A fake curl answers from fixture headers; no network.
set -euo pipefail
src="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/verify-edge-cache.sh"
fx="$(mktemp -d)"
trap 'rm -rf "$fx"' EXIT
mkdir -p "$fx/bin" "$fx/srv"
# The fake curl serves $FX/srv/<path>.h (response headers, `-D -`) and <path>.b (the
# body, `-f` fetches); a path with neither is a 404. It records each URL it was asked for.
cat > "$fx/bin/curl" << 'CURL'
#!/usr/bin/env bash
url="${*: -1}"
path="${url#https://dl.test/}"
printf '%s %s\n' "$path" "$*" >> "$FX/calls"
f="$FX/srv/$path"
case " $* " in
  *" -D - "*)
    if [ -f "$f.h" ]; then cat "$f.h"; else printf 'HTTP/2 404\r\n\r\n'; fi ;;
  *)
    [ -f "$f.b" ] || exit 22
    cat "$f.b" ;;
esac
CURL
chmod +x "$fx/bin/curl"
export PATH="$fx/bin:$PATH" FX="$fx"
fail() { echo "FAIL: $*" >&2; exit 1; }

V=1.2.3
IMM="public, max-age=31536000, immutable"
# serve <path> <cache-control> [cf-cache-status] [size]
serve() {
  mkdir -p "$(dirname "$fx/srv/$1")"
  {
    printf 'HTTP/2 206\r\n'
    printf 'content-range: bytes 0-0/%s\r\n' "${4:-1000}"
    [ -z "$2" ] || printf 'cache-control: %s\r\n' "$2"
    [ -z "${3:-}" ] || printf 'cf-cache-status: %s\r\n' "$3"
    printf '\r\n'
  } > "$fx/srv/$1.h"
}
good() {
  rm -rf "$fx/srv"; mkdir -p "$fx/srv"
  for f in mac-arm64.dmg mac-arm64.zip mac-x64.dmg mac-x64.zip mac-arm64.dmg.blockmap mac-x64.dmg.blockmap \
           win-x64.exe win-arm64.exe win-x64-portable.exe win-x64.exe.blockmap \
           linux-x86_64.AppImage linux-arm64.AppImage linux-amd64.deb linux-arm64.deb; do
    serve "Reliant-$V-$f" "$IMM" MISS
  done
  mkdir -p "$fx/srv/cli/v$V"
  printf 'aaaa  reliant_linux_amd64.tar.gz\nbbbb  reliant_darwin_arm64.tar.gz\n' > "$fx/srv/cli/v$V/checksums.txt.b"
  for f in checksums.txt daemon-channels.json reliant-release.sigstore.json reliant_linux_amd64.tar.gz reliant_darwin_arm64.tar.gz; do
    serve "cli/v$V/$f" "$IMM" HIT
  done
  for f in latest-mac.yml latest.yml latest-linux.yml latest-linux-arm64.yml daemon-channels.json; do
    serve "$f" "public, max-age=60" HIT
  done
}
check() { : > "$fx/calls"; bash "$src" "v$V" --base https://dl.test > "$fx/out" 2>&1; }
want_fail() { # want_fail <what> <expected FAIL text>
  if check; then fail "$1: passed: $(cat "$fx/out")"; fi
  grep -q -- "$2" "$fx/out" || fail "$1: the failure does not say '$2': $(cat "$fx/out")"
  echo "ok: $1"
}

good
check || fail "a cacheable release failed: $(cat "$fx/out")"
grep -q 'every versioned object is immutable and edge-cached' "$fx/out" || fail "no verdict: $(cat "$fx/out")"
[ "$(grep -c -- '-r 0-0' "$fx/calls")" = "$(grep -c '^ok ' "$fx/out")" ] || fail "an object was not fetched as one byte: $(cat "$fx/calls")"
! grep -q -- ' -I' "$fx/calls" || fail "HEAD was used; Cloudflare never caches it: $(cat "$fx/calls")"
grep -q '^cli/v1.2.3/reliant_darwin_arm64.tar.gz ' "$fx/calls" || fail "a CLI archive checksums.txt names was not checked: $(cat "$fx/calls")"
echo "ok: an immutable, edge-cached release with short-lived feeds passes, each object fetched once, one byte"

good; serve "Reliant-$V-mac-arm64.dmg" "max-age=86400" HIT
want_fail "an installer stored without immutable fails" "Reliant-1.2.3-mac-arm64.dmg: Cache-Control 'max-age=86400'"
good; serve "Reliant-$V-linux-amd64.deb" "" DYNAMIC
want_fail "an installer with no Cache-Control fails" "Reliant-1.2.3-linux-amd64.deb: Cache-Control '<none>'"
good; serve "Reliant-$V-mac-x64.dmg" "public, max-age=86400, immutable" HIT
want_fail "immutable for a day is not a year" "Reliant-1.2.3-mac-x64.dmg: Cache-Control"
good; serve "Reliant-$V-linux-arm64.AppImage" "$IMM" DYNAMIC
want_fail "an object the edge does not cache fails" "linux-arm64.AppImage: cf-cache-status 'DYNAMIC'"
good; serve "cli/v$V/reliant_linux_amd64.tar.gz" "$IMM" ""
want_fail "an object with no cf-cache-status (not behind the edge) fails" "reliant_linux_amd64.tar.gz: cf-cache-status '<none>'"
good; serve "Reliant-$V-win-x64.exe.blockmap" "$IMM" BYPASS
want_fail "a bypassed blockmap fails" "win-x64.exe.blockmap: cf-cache-status 'BYPASS'"
good; rm "$fx/srv/Reliant-$V-win-arm64.exe.h"
want_fail "a missing installer fails" "404 https://dl.test/Reliant-1.2.3-win-arm64.exe"
good; rm "$fx/srv/cli/v$V/checksums.txt.b"
want_fail "a release without CLI checksums fails" "names no archive"
good; serve "latest-mac.yml" "max-age=86400" HIT
want_fail "a feed kept a day fails" "latest-mac.yml: Cache-Control 'max-age=86400'"
good; serve "latest.yml" "$IMM" HIT
want_fail "an immutable feed fails" "latest.yml: Cache-Control"
good; serve "latest-linux-arm64.yml" "public, max-age=60, s-maxage=86400" HIT
want_fail "a feed the edge keeps a day (s-maxage) fails" "latest-linux-arm64.yml"

good; serve "Reliant-$V-mac-arm64.dmg" "$IMM" HIT $((600 * 1024 * 1024))
check || fail "an oversized installer failed instead of warning: $(cat "$fx/out")"
grep -q "WARN  Reliant-1.2.3-mac-arm64.dmg is 629145600 bytes" "$fx/out" || fail "no warning for an installer over 512 MiB: $(cat "$fx/out")"
echo "ok: an installer over Cloudflare's 512 MiB cacheable limit is a warning"

good; serve "Reliant-$V-mac-arm64.dmg" "public, s-maxage=31536000, max-age=60, immutable" EXPIRED
check || fail "s-maxage of a year with a short browser max-age failed: $(cat "$fx/out")"
echo "ok: s-maxage is the edge's TTL"

! bash "$src" 1.2.3 > /dev/null 2>&1 || fail "a version without the v was accepted"
! bash "$src" "v$V" --channel beta > /dev/null 2>&1 || fail "an unknown channel was accepted"
echo "ok: bad arguments are usage errors"
echo "PASS: verify-edge-cache.sh"
