#!/usr/bin/env bash
# Hermetic self-test of scripts/release-prebuild.sh, the decisions behind release.yml's
# Electron prebuild reuse: the marker carries the renderer's identity and refuses a
# renderer that does not report the version; a tag reuses only a successful prebuild of
# exactly its version on exactly its commit, with all three platforms' artifacts and the
# CLI archives, and builds otherwise; publishing refuses a prebuild missing any update feed its clients
# poll (Windows' <channel>.yml, both Linux architectures), uploads feeds last, stores a
# versioned object immutable for a year and a feed for a minute, a versioned key is
# write-once (same bytes skipped, other bytes refused before any upload), and a dry run
# uploads nothing. A retry's lookup of the build an earlier attempt saved is retried
# with backoff and reports a lookup that never answered apart from "none saved"; the
# rebuild that follows a failed lookup publishes only what R2 lacks, keeps another
# build's bytes only where no update feed references them, and otherwise refuses,
# uploading nothing. A fake gh and a fake aws; no network.
set -euo pipefail
src="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/release-prebuild.sh"
fx="$(mktemp -d)"
trap 'rm -rf "$fx"' EXIT
mkdir -p "$fx/bin" "$fx/runs"
# The fake gh answers from $fx/runs: runs/<id>/artifacts lists the run's artifact
# names, runs/<id>/prebuild.json is its marker; RUNS lists the successful runs.
cat > "$fx/bin/gh" << 'GH'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$GH_CALLS"
case "$*" in
  "run list -R acme/app --workflow release.yml --event workflow_dispatch --commit $SHA "*) printf '%s\n' $RUNS ;;
  "run list "*) ;; # another commit: no runs
  "api repos/acme/app/actions/runs/"*"/artifacts"*)
    id="${2#repos/acme/app/actions/runs/}"; id="${id%%/*}"
    cat "$FX/runs/$id/artifacts" ;;
  "run download "*)
    id="$3"; dir=""; prev=""
    for a in "$@"; do [ "$prev" = -D ] && dir="$a"; prev="$a"; done
    mkdir -p "$dir" && cp "$FX/runs/$id/prebuild.json" "$dir/" ;;
  *) echo "unexpected gh: $*" >&2; exit 90 ;;
esac
GH
# The fake aws answers head-object from $FX/r2/<key> (its sha256 metadata; absent: a
# 404), logged to $HEAD_CALLS; every other call is logged to $AWS_CALLS.
cat > "$fx/bin/aws" << 'AWS'
#!/usr/bin/env bash
if [ "$1 $2" = "s3api head-object" ]; then
  printf '%s\n' "$*" >> "$HEAD_CALLS"
  key=""; prev=""; for a in "$@"; do [ "$prev" = --key ] && key="$a"; prev="$a"; done
  [ -f "$FX/r2/$key" ] || { echo "An error occurred (404) when calling the HeadObject operation: Not Found" >&2; exit 254; }
  cat "$FX/r2/$key"; exit 0
fi
printf '%s\n' "$*" >> "$AWS_CALLS"
AWS
chmod +x "$fx/bin/gh" "$fx/bin/aws"
sha=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
mkdir -p "$fx/r2"
export PATH="$fx/bin:$PATH" FX="$fx" GH_CALLS="$fx/gh-calls" AWS_CALLS="$fx/aws-calls" HEAD_CALLS="$fx/head-calls" SHA="$sha"
fail() { echo "FAIL: $*" >&2; exit 1; }
all='prebuild-v1.2.3
macos-builds
linux-builds
windows-builds
cli-archives'
# run <id> <artifact names> <marker json>
run() { mkdir -p "$fx/runs/$1"; printf '%s\n' "$2" > "$fx/runs/$1/artifacts"; printf '%s\n' "$3" > "$fx/runs/$1/prebuild.json"; }
good="{\"version\":\"v1.2.3\",\"sha\":\"$sha\",\"renderer\":\"1.2.3\"}"
# find <want> <name> <runs> [tag] [sha]
find_is() {
  local got
  got="$(RUNS="$3" bash "$src" find acme/app "${4:-v1.2.3}" "${5:-$sha}" 2> "$fx/err")" || fail "$2: find failed: $(cat "$fx/err")"
  [ "$got" = "$1" ] || fail "$2: find printed '$got', want '$1' ($(cat "$fx/err"))"
  echo "ok: $2"
}

# 0. Dispatch preconditions: only a dry run of exactly the package's vX.Y.Z is admitted.
mkdir -p "$fx/pkg"
echo '{"name":"reliant","version":"1.2.3"}' > "$fx/pkg/package.json"
bash "$src" admit v1.2.3 true "$fx/pkg/package.json" || fail "admit refused a valid dry-run prebuild"
echo "ok: a dry-run prebuild of the package's version is admitted"
! bash "$src" admit v1.2.3 false "$fx/pkg/package.json" 2> "$fx/err" || fail "admit accepted a prebuild that is not a dry run"
grep -q 'dry_run=true' "$fx/err" || fail "the dry-run refusal does not say why: $(cat "$fx/err")"
! bash "$src" admit v1.2.3 "" "$fx/pkg/package.json" 2> /dev/null || fail "admit accepted a prebuild with dry_run unset"
! bash "$src" admit v1.2.4 true "$fx/pkg/package.json" 2> "$fx/err" || fail "admit accepted a version the package is not"
grep -q 'is v1.2.3, not v1.2.4' "$fx/err" || fail "the version refusal does not say why: $(cat "$fx/err")"
! bash "$src" admit 1.2.3 true "$fx/pkg/package.json" 2> /dev/null || fail "admit accepted a version without the v"
! bash "$src" admit v1.2.3-rc.1 true "$fx/pkg/package.json" 2> /dev/null || fail "admit accepted a prerelease version"
! bash "$src" admit v1.2.3 true "$fx/pkg/missing.json" 2> /dev/null || fail "admit accepted a missing package.json"
echo "ok: a prebuild that is not a dry run, or not the package's version, is refused"

# 1. The marker records the renderer identity, and refuses one that is not the version.
mkdir -p "$fx/dist"
echo '{"version":"1.2.3","commit":"x"}' > "$fx/dist/version.json"
bash "$src" marker v1.2.3 "$sha" "$fx/dist" "$fx/m/prebuild.json"
[ "$(jq -c . "$fx/m/prebuild.json")" = "$good" ] || fail "marker: $(cat "$fx/m/prebuild.json")"
echo "ok: the marker names the version, the commit and the renderer identity"
echo '{"version":"1.2.3-dev+aaaaaaaa"}' > "$fx/dist/version.json"
! bash "$src" marker v1.2.3 "$sha" "$fx/dist" "$fx/m2.json" 2> /dev/null || fail "marker accepted a dev renderer"
rm "$fx/dist/version.json"
! bash "$src" marker v1.2.3 "$sha" "$fx/dist" "$fx/m2.json" 2> /dev/null || fail "marker accepted a renderer with no version.json"
! bash "$src" marker v1.2.3-rc.1 "$sha" "$fx/dist" "$fx/m2.json" 2> /dev/null || fail "marker accepted a prerelease version"
echo "ok: the marker refuses a renderer that does not report the version"

# 2. Selection: exact version, exact commit, matching renderer, every platform.
run 11 "$all" "$good"
find_is 11 "a matching prebuild on the tag's commit is reused" 11
find_is "" "nothing on another commit: build" 11 v1.2.3 bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
find_is "" "no successful prebuild run: build" ""
run 12 "prebuild-v1.2.2
macos-builds
linux-builds
windows-builds" "$good"
find_is "" "a prebuild of another version is not reused" 12
run 13 "$all" "{\"version\":\"v1.2.3\",\"sha\":\"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\",\"renderer\":\"1.2.3\"}"
find_is "" "a marker naming another commit is not reused" 13
run 14 "$all" "{\"version\":\"v1.2.3\",\"sha\":\"$sha\",\"renderer\":\"1.2.3-dev+aaaaaaaa\"}"
find_is "" "a marker whose renderer is not the version is not reused" 14
run 15 "prebuild-v1.2.3
macos-builds
linux-builds" "$good"
find_is "" "a prebuild missing a platform's artifacts is not reused" 15
run 17 "prebuild-v1.2.3
macos-builds
linux-builds
windows-builds" "$good"
find_is "" "a prebuild missing its CLI archives is not reused" 17
find_is 11 "a bad run is skipped for a good one" "15 13 11"
find_is 11 "a dry run (another dispatch) without a marker is skipped" "$(run 16 'macos-builds' '{}'; echo 16 11)"

# 3. Publishing: every feed required, feeds last, dry run uploads nothing.
# dist <platform dir> <file...>: files with a version line for the feeds.
dist() { local d="$fx/$1"; shift; rm -rf "$d"; mkdir -p "$d"; for f in "$@"; do
  case "$f" in *.yml) printf 'version: 1.2.3\nfiles: []\n' > "$d/$f" ;; *) : > "$d/$f" ;; esac; done; }
publish() { : > "$AWS_CALLS"; R2_ENDPOINT=https://r2.invalid bash "$src" publish "$@" > "$fx/out" 2>&1; }
dist win Reliant-1.2.3-win-x64.exe Reliant-1.2.3-win-x64.exe.blockmap latest.yml builder-debug.yml
publish win latest v1.2.3 "$fx/win" || fail "win publish: $(cat "$fx/out")"
[ "$(wc -l < "$AWS_CALLS")" = 3 ] || fail "win: want 3 uploads: $(cat "$AWS_CALLS")"
tail -1 "$AWS_CALLS" | grep -q '^s3 cp latest.yml s3://downloads/latest.yml ' || fail "win: the feed is not uploaded last: $(cat "$AWS_CALLS")"
! grep -q builder-debug "$AWS_CALLS" || fail "win: published builder-debug.yml"
echo "ok: Windows publishes its <channel>.yml feed, last"
# Cache-Control per object class: a versioned key is immutable for a year, the
# feed lives a minute (the edge follows it: no purge).
E3B0=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855 # sha256 of an empty file
grep -q "^s3 cp Reliant-1.2.3-win-x64.exe s3://downloads/Reliant-1.2.3-win-x64.exe .*--cache-control public, max-age=31536000, immutable --content-type application/x-msdownload --metadata sha256=$E3B0\$" "$AWS_CALLS" ||
  fail "win: the installer is not stored immutable: $(cat "$AWS_CALLS")"
grep -q "^s3 cp Reliant-1.2.3-win-x64.exe.blockmap .*--cache-control public, max-age=31536000, immutable --content-type application/gzip --metadata sha256=$E3B0\$" "$AWS_CALLS" ||
  fail "win: the blockmap is not stored immutable: $(cat "$AWS_CALLS")"
tail -1 "$AWS_CALLS" | grep -q -- '--cache-control public, max-age=60 --content-type text/yaml$' ||
  fail "win: the feed is not stored with a short max-age: $(cat "$AWS_CALLS")"
[ "$(grep -c 'immutable' "$AWS_CALLS")" = 2 ] || fail "win: a feed was stored immutable: $(cat "$AWS_CALLS")"
echo "ok: installers and blockmaps are stored immutable for a year, the feed for a minute"
dist win Reliant-1.2.3-win-x64.exe __uninstaller-nsis-reliant.exe latest.yml
publish win latest v1.2.3 "$fx/win" || fail "win publish: $(cat "$fx/out")"
grep -q '^s3 cp __uninstaller-nsis-reliant.exe .*--cache-control public, max-age=60 ' "$AWS_CALLS" ||
  fail "win: an object without the version in its name was stored immutable: $(cat "$AWS_CALLS")"
dist win Reliant-1.2.4-win-x64.exe latest.yml
publish win latest v1.2.3 "$fx/win" || fail "win publish: $(cat "$fx/out")"
grep -q '^s3 cp Reliant-1.2.4-win-x64.exe .*--cache-control public, max-age=60 ' "$AWS_CALLS" ||
  fail "win: another version's file was stored immutable as if it were this one: $(cat "$AWS_CALLS")"
echo "ok: only keys naming the published version are immutable"
dist win Reliant-1.2.3-win-x64.exe latest-win.yml
! publish win latest v1.2.3 "$fx/win" || fail "win published without latest.yml"
[ ! -s "$AWS_CALLS" ] || fail "win uploaded files before refusing: $(cat "$AWS_CALLS")"
echo "ok: Windows refuses a prebuild without latest.yml, uploading nothing"
dist linux Reliant-1.2.3-linux-x86_64.AppImage Reliant-1.2.3-linux-arm64.AppImage Reliant-1.2.3-linux-amd64.deb latest-linux.yml latest-linux-arm64.yml
publish linux latest v1.2.3 "$fx/linux" || fail "linux publish: $(cat "$fx/out")"
tail -2 "$AWS_CALLS" | cut -d' ' -f3 | sort | tr '\n' ' ' | grep -qx 'latest-linux-arm64.yml latest-linux.yml ' || fail "linux: feeds not last: $(cat "$AWS_CALLS")"
echo "ok: Linux publishes both architectures' feeds, last"
rm "$fx/linux/latest-linux-arm64.yml"
! publish linux latest v1.2.3 "$fx/linux" || fail "linux published without the arm64 feed"
[ ! -s "$AWS_CALLS" ] || fail "linux uploaded files before refusing"
echo "ok: Linux refuses a prebuild without the arm64 feed"
dist mac Reliant-1.2.3-mac-arm64.dmg Reliant-1.2.3-mac-arm64.zip alpha-mac.yml
! publish mac latest v1.2.3 "$fx/mac" || fail "mac published another channel's feed"
dist mac Reliant-1.2.3-mac-arm64.dmg Reliant-1.2.3-mac-arm64.zip latest-mac.yml
printf 'version: 1.2.2\n' > "$fx/mac/latest-mac.yml"
! publish mac latest v1.2.3 "$fx/mac" || fail "mac published a feed of another version"
grep -q "names version '1.2.2'" "$fx/out" || fail "the version refusal does not say why: $(cat "$fx/out")"
echo "ok: a feed of another channel or version is refused"
dist mac Reliant-1.2.3-mac-arm64.dmg Reliant-1.2.3-mac-arm64.zip latest-mac.yml
: > "$AWS_CALLS"
DRY_RUN=true bash "$src" publish mac latest v1.2.3 "$fx/mac" > "$fx/out" 2>&1 || fail "mac dry run: $(cat "$fx/out")"
[ ! -s "$AWS_CALLS" ] || fail "a dry run uploaded: $(cat "$AWS_CALLS")"
[ "$(grep -c '^publish ' "$fx/out")" = 3 ] || fail "a dry run does not print its plan: $(cat "$fx/out")"
echo "ok: a dry run prints the plan and uploads nothing"

# 3b. Write-once: a versioned key already holding these bytes is skipped, one
# holding other bytes (or no sha256) refuses the publish before any upload.
dist mac Reliant-1.2.3-mac-arm64.dmg Reliant-1.2.3-mac-arm64.zip latest-mac.yml
echo "$E3B0" > "$fx/r2/Reliant-1.2.3-mac-arm64.dmg"
publish mac latest v1.2.3 "$fx/mac" || fail "a re-publish of the same bytes: $(cat "$fx/out")"
! grep -q 'Reliant-1.2.3-mac-arm64.dmg s3://' "$AWS_CALLS" || fail "a key holding these bytes was uploaded again: $(cat "$AWS_CALLS")"
grep -q 'Reliant-1.2.3-mac-arm64.zip s3://' "$AWS_CALLS" && grep -q 'latest-mac.yml s3://' "$AWS_CALLS" || fail "the rest was not published: $(cat "$AWS_CALLS")"
grep -q 'publish Reliant-1.2.3-mac-arm64.dmg: already published with these bytes, skipped' "$fx/out" || fail "the skip is not said: $(cat "$fx/out")"
for other in 0000000000000000000000000000000000000000000000000000000000000000 None; do
  echo "$other" > "$fx/r2/Reliant-1.2.3-mac-arm64.dmg"
  ! publish mac latest v1.2.3 "$fx/mac" || fail "a key holding $other was overwritten"
  [ ! -s "$AWS_CALLS" ] || fail "uploaded before refusing a rebuild: $(cat "$AWS_CALLS")"
  grep -q 'already published with other bytes.*write-once' "$fx/out" || fail "the refusal does not say why: $(cat "$fx/out")"
done
rm "$fx/r2/Reliant-1.2.3-mac-arm64.dmg"
grep -q -- '--bucket downloads --key latest-mac.yml' "$HEAD_CALLS" && fail "a feed was checked as if write-once: $(cat "$HEAD_CALLS")"
echo "ok: a versioned key is write-once: same bytes skipped, other bytes refused before any upload"

# 3c. A rebuild after a failed lookup of the saved build (SAVED_BUILD_LOOKUP=failed):
# what R2 lacks goes up, a key another build published stays when no feed references
# it, and one a feed references (or its blockmap) refuses the publish, nothing uploaded.
dist linux Reliant-1.2.3-linux-x86_64.AppImage Reliant-1.2.3-linux-x86_64.AppImage.blockmap \
  Reliant-1.2.3-linux-arm64.AppImage Reliant-1.2.3-linux-amd64.deb latest-linux.yml latest-linux-arm64.yml
printf 'version: 1.2.3\nfiles:\n  - url: Reliant-1.2.3-linux-x86_64.AppImage\n    sha512: x\npath: Reliant-1.2.3-linux-x86_64.AppImage\n' > "$fx/linux/latest-linux.yml"
printf "version: '1.2.3'\r\nfiles:\r\n  - url: 'Reliant-1.2.3-linux-arm64.AppImage'\r\npath: Reliant-1.2.3-linux-arm64.AppImage\r\n" > "$fx/linux/latest-linux-arm64.yml"
rebuilt() { SAVED_BUILD_LOOKUP=failed publish linux latest v1.2.3 "$fx/linux"; }
echo "$E3B0" > "$fx/r2/Reliant-1.2.3-linux-x86_64.AppImage"
rebuilt || fail "a rebuild meeting its own bytes: $(cat "$fx/out")"
! grep -q 'x86_64.AppImage s3://' "$AWS_CALLS" || fail "a key holding these bytes was uploaded again: $(cat "$AWS_CALLS")"
[ "$(wc -l < "$AWS_CALLS")" = 5 ] || fail "want the 5 missing objects uploaded: $(cat "$AWS_CALLS")"
echo "ok: a rebuild after a failed lookup publishes what R2 lacks"
echo 0000000000000000000000000000000000000000000000000000000000000000 > "$fx/r2/Reliant-1.2.3-linux-amd64.deb"
rebuilt || fail "a rebuild meeting another build's unreferenced .deb: $(cat "$fx/out")"
! grep -q 'amd64.deb s3://' "$AWS_CALLS" || fail "another build's .deb was overwritten: $(cat "$AWS_CALLS")"
grep -q 'publish Reliant-1.2.3-linux-amd64.deb: already published with an earlier build.s bytes, kept' "$fx/out" || fail "the kept key is not said: $(cat "$fx/out")"
tail -2 "$AWS_CALLS" | grep -c 'latest-linux' | grep -qx 2 || fail "the feeds were not published last: $(cat "$AWS_CALLS")"
echo "ok: a key no feed references keeps the earlier build's bytes, and the rest publishes"
for ref in Reliant-1.2.3-linux-x86_64.AppImage Reliant-1.2.3-linux-x86_64.AppImage.blockmap Reliant-1.2.3-linux-arm64.AppImage; do
  echo 0000000000000000000000000000000000000000000000000000000000000000 > "$fx/r2/$ref"
  ! rebuilt || fail "a rebuild published beside another build's $ref, which a feed references"
  [ ! -s "$AWS_CALLS" ] || fail "uploaded before refusing ($ref): $(cat "$AWS_CALLS")"
  grep -q "s3://downloads/$ref is already published with other bytes.*update feeds reference it.*could not be fetched" "$fx/out" ||
    fail "the refusal does not name $ref or say why: $(cat "$fx/out")"
  echo "$E3B0" > "$fx/r2/$ref"
done
! publish linux latest v1.2.3 "$fx/linux" || fail "a publish without a failed lookup kept another build's .deb"
grep -q 'write-once' "$fx/out" || fail "the strict refusal changed: $(cat "$fx/out")"
rm -f "$fx"/r2/Reliant-1.2.3-linux-*
echo "ok: a key a feed references (or its blockmap) refuses the rebuild, nothing uploaded; without a failed lookup every key is write-once"

# 4. R2 refuses aws-cli's default multipart checksums (InvalidPart): uploads run
# with checksums only where required, and a refused upload is retried.
cat > "$fx/bin/aws" << 'AWS'
#!/usr/bin/env bash
if [ "$1 $2" = "s3api head-object" ]; then echo "An error occurred (404) when calling the HeadObject operation: Not Found" >&2; exit 254; fi
printf '%s %s %s\n' "$AWS_REQUEST_CHECKSUM_CALCULATION" "$AWS_RESPONSE_CHECKSUM_VALIDATION" "$*" >> "$AWS_CALLS"
n="$(cat "$FX/aws-fails" 2>/dev/null || echo 0)"
if [ "$n" -gt 0 ]; then
  echo $((n - 1)) > "$FX/aws-fails"
  echo "An error occurred (InvalidPart) when calling the CompleteMultipartUpload operation: One or more of the specified parts could not be found." >&2
  exit 1
fi
AWS
dist mac Reliant-1.2.3-mac-arm64.dmg latest-mac.yml
echo 1 > "$fx/aws-fails"
R2_RETRY_SECONDS=0 publish mac latest v1.2.3 "$fx/mac" || fail "a once-refused upload was not retried: $(cat "$fx/out")"
[ "$(grep -c 'Reliant-1.2.3-mac-arm64.dmg s3://' "$AWS_CALLS")" = 2 ] || fail "want the dmg uploaded twice: $(cat "$AWS_CALLS")"
! grep -qv '^when_required when_required s3 cp ' "$AWS_CALLS" || fail "an upload ran with aws-cli's default checksums: $(cat "$AWS_CALLS")"
grep -q 'upload attempt 1 of 3 failed' "$fx/out" || fail "the retry is not reported: $(cat "$fx/out")"
echo "ok: an upload R2 refuses once is retried, with checksums only where required"
echo 3 > "$fx/aws-fails"
! R2_RETRY_SECONDS=0 publish mac latest v1.2.3 "$fx/mac" || fail "publish succeeded although every attempt failed"
grep -q 'cannot upload Reliant-1.2.3-mac-arm64.dmg .* after 3 attempts' "$fx/out" || fail "the final failure does not say which file: $(cat "$fx/out")"
! grep -q 'latest-mac.yml s3://' "$AWS_CALLS" || fail "the feed was published although its installer never uploaded: $(cat "$AWS_CALLS")"
echo "ok: an upload refused 3 times fails the publish before any feed"

# 5. A retry's lookup of the build an earlier attempt saved: a failed call is
# retried with backoff (5s, 15s, 45s: 4 attempts), a lookup that answers "none
# saved" is not, and one that never answers says lookup=failed (exit 0).
cat > "$fx/bin/gh" << 'GH'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$GH_CALLS"
n="$(cat "$FX/gh-fails" 2>/dev/null || echo 0)"
if [ "$n" -gt 0 ]; then
  echo $((n - 1)) > "$FX/gh-fails"
  echo "HTTP 502: Bad Gateway" >&2
  exit 1
fi
case "$*" in
  "api repos/acme/app/actions/runs/77/artifacts?name=macos-builds -q "*) cat "$FX/saved" ;;
  *) echo "unexpected gh: $*" >&2; exit 90 ;;
esac
GH
cat > "$fx/bin/sleep" << 'SLEEP'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$FX/sleeps"
SLEEP
chmod +x "$fx/bin/gh" "$fx/bin/sleep"
# earlier <want stdout> <want gh calls> <gh failures> <saved count> <name>
earlier_is() {
  local got
  : > "$GH_CALLS"; : > "$fx/sleeps"; echo "$3" > "$fx/gh-fails"; printf '%s\n' "$4" > "$fx/saved"
  got="$(LOOKUP_RETRY_SECONDS="0 0 0" bash "$src" earlier acme/app 77 macos-builds 2> "$fx/err")" || fail "$5: earlier failed: $(cat "$fx/err")"
  [ "$got" = "$1" ] || fail "$5: earlier printed '$got', want '$1' ($(cat "$fx/err"))"
  [ "$(wc -l < "$GH_CALLS")" = "$2" ] || fail "$5: want $2 lookups: $(cat "$GH_CALLS")"
  echo "ok: $5"
}
earlier_is run=77 1 0 1 "a saved build is published, no rebuild"
earlier_is "" 1 0 0 "a lookup that finds no saved build builds, not retried"
earlier_is run=77 3 2 1 "a lookup that fails twice is retried, then publishes the saved build"
earlier_is "" 2 1 0 "a retried lookup that finds no saved build builds"
earlier_is lookup=failed 4 4 1 "a lookup that fails 4 times reports lookup=failed: rebuild"
earlier_is lookup=failed 4 9 1 "a lookup that keeps failing stops after 4 attempts"
earlier_is lookup=failed 4 0 "<html>" "an answer that is not a count is a failed lookup"
grep -q 'looking up macos-builds failed (attempt 3 of 4)' "$fx/err" || fail "the retries are not reported: $(cat "$fx/err")"
: > "$fx/sleeps"; echo 4 > "$fx/gh-fails"
[ "$(bash "$src" earlier acme/app 77 macos-builds 2> /dev/null)" = lookup=failed ] || fail "the default backoff did not end in lookup=failed"
[ "$(tr '\n' ' ' < "$fx/sleeps")" = "5 15 45 " ] || fail "want the default backoff 5s 15s 45s, slept: $(cat "$fx/sleeps")"
echo "ok: the default backoff waits 5s, 15s and 45s"
echo "PASS: release-prebuild.sh"
