#!/usr/bin/env bash
# release-prebuild.sh — the decisions behind release.yml's Electron prebuild reuse.
#
# rc-train dispatches release.yml with prebuild_version=vX.Y.Z (and dry_run) on the RC
# commit, so the ~45m Electron build overlaps the rest of the release. With the
# repository variable ELECTRON_REUSE_PREBUILD=true, the tag push of vX.Y.Z on that
# same commit publishes the prebuild's signed artifacts instead of building again.
# Everything that decides WHETHER a prebuild is reused and WHAT is published lives
# here, so scripts/test-release-prebuild.sh can prove it without a runner.
#
#   release-prebuild.sh admit <version> <dry-run> <electron/package.json>
#       Refuse a prebuild dispatch unless <version> is vX.Y.Z, <dry-run> is true (a
#       prebuild publishes nothing) and the package at this commit is that version.
#
#   release-prebuild.sh marker <version> <sha> <web-dist> <out-file>
#       Write the prebuild marker: the version, the commit, and the identity the
#       renderer was built with (<web-dist>/version.json). Fails when the renderer
#       does not report <version>: a prebuild ships unchanged inside the release.
#
#   release-prebuild.sh find <owner/repo> <tag> <sha>
#       Print the id of a successful prebuild run of <tag> on exactly <sha> whose
#       marker matches (version, commit, renderer identity) and whose three platform
#       artifacts and CLI archives (cli-archives, scripts/release-cli.sh) are still
#       there. Prints nothing when there is none: build instead.
#
#   release-prebuild.sh earlier <owner/repo> <run-id> <artifact>
#       Look up the build an earlier attempt of run <run-id> saved as <artifact>
#       (rc-train re-runs a failed platform job). Prints run=<run-id> when it is
#       there (publish it, no rebuild), nothing when it is not (build), and
#       lookup=failed when the GitHub API never answered: 4 attempts, waiting
#       LOOKUP_RETRY_SECONDS between them (default "5 15 45"). A lookup that
#       answers "none" is not retried. Always exits 0: the output is the step's
#       $GITHUB_OUTPUT.
#
#   release-prebuild.sh publish <mac|linux|win> <channel> <version> <dist-dir>
#       Upload a platform's built artifacts to R2 at the keys electron-builder's
#       s3 provider (electron-builder*.js) uses: the bucket root of `downloads`.
#       Every release publishes through here, a prebuild or a fresh build
#       (release.yml packages with --publish never), because electron-builder's
#       s3 publisher cannot set Cache-Control. Every update feed goes LAST so no
#       client reads a feed before its files. Refuses, uploading nothing, unless
#       every feed that platform's clients poll is present and names <version>.
#       A versioned key is WRITE-ONCE: each is stored with its sha256 as object
#       metadata, a key already holding the same bytes is skipped (a re-run that
#       reused the prebuild), and one holding other bytes (a rebuild of a
#       published version) is refused before anything uploads. The edge keeps a
#       versioned key a year and nothing purges it, so new bytes under an old key
#       would be served against a feed whose sha512 names them: cut a new
#       version instead. SAVED_BUILD_LOOKUP=failed (a retry that rebuilt because
#       `earlier` could not look up its saved build) keeps a key holding other
#       bytes when no update feed references it (by name, or the file a
#       blockmap maps), and still refuses one a feed references: a feed must
#       never name bytes other than the ones R2 serves. DRY_RUN=true prints the
#       plan and uploads nothing. Needs R2_ENDPOINT (and aws creds).
#
#       Cache-Control, per object (downloads.reliantlabs.io is Cloudflare in
#       front of this bucket; dev-docs/downloads-cdn.md):
#         Reliant-<version>-*   public, max-age=31536000, immutable
#           (installers, archives, blockmaps: a key names one version's bytes
#           forever, so an edge that has it never needs R2 again)
#         everything else       public, max-age=60
#           (the update feeds, and anything without the version in its name:
#           the edge follows it, so clients read a new release within a minute
#           with no purge)
set -euo pipefail

IMMUTABLE_CACHE_CONTROL="public, max-age=31536000, immutable"
SHORT_CACHE_CONTROL="public, max-age=60"

die() { echo "::error::$*" >&2; exit 1; }

# R2 refuses the CRC checksums aws-cli >= 2.23 attaches to multipart uploads by
# default: CompleteMultipartUpload fails with "InvalidPart: One or more of the
# specified parts could not be found", on whichever installer happens to be
# split into parts. Cloudflare's documented fix is to send and check checksums
# only where an operation requires them.
export AWS_REQUEST_CHECKSUM_CALCULATION="${AWS_REQUEST_CHECKSUM_CALCULATION:-when_required}"
export AWS_RESPONSE_CHECKSUM_VALIDATION="${AWS_RESPONSE_CHECKSUM_VALIDATION:-when_required}"

# r2_put <aws s3 cp args...> uploads, retrying twice. A refused multipart upload
# stores nothing and every key is written with the same bytes, so a retry is safe.
r2_put() {
  local attempt
  for attempt in 1 2 3; do
    aws s3 cp "$@" && return 0
    [ "$attempt" -eq 3 ] && break
    echo "::warning::upload attempt $attempt of 3 failed: retrying" >&2
    sleep "$((attempt * ${R2_RETRY_SECONDS:-5}))"
  done
  return 1
}

# The update feeds electron-builder writes per platform, which clients poll. The
# Windows feed is `<channel>.yml`, not `<channel>-win.yml`; Linux arm64 has its own
# (.github/scripts/check-release-health.mjs reads the same set).
feeds_for() {
  case "$1" in
    mac) echo "$2-mac.yml" ;;
    linux) echo "$2-linux.yml $2-linux-arm64.yml" ;;
    win) echo "$2.yml" ;;
    *) die "unknown platform '$1' (mac, linux, win)" ;;
  esac
}

files_for() {
  case "$1" in
    mac) echo "*.dmg *.zip *.blockmap" ;;
    linux) echo "*.AppImage *.deb *.blockmap" ;;
    win) echo "*.exe *.blockmap" ;;
    *) die "unknown platform '$1' (mac, linux, win)" ;;
  esac
}

# feed_refs <feed...>: the files the feeds point clients at (each `url:` and
# `path:`), one per line.
feed_refs() {
  sed -nE 's/^[[:space:]-]*(url|path):[[:space:]]*//p' "$@" | tr -d "\"' \r"
}

# cache_control_for <file> <version>: the Cache-Control its object is stored with.
cache_control_for() {
  case "$1" in
    "Reliant-${2#v}-"*) echo "$IMMUTABLE_CACHE_CONTROL" ;;
    *) echo "$SHORT_CACHE_CONTROL" ;;
  esac
}

# sha256_of <file>: its hex sha256 (sha256sum on Linux and Git Bash, shasum on macOS).
sha256_of() {
  if command -v sha256sum > /dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

# r2_sha256 <key>: the sha256 metadata of s3://downloads/<key>, "absent" when there
# is no such object, "None" when it has no sha256; any other failure is fatal
# (never treat "could not tell" as "absent").
r2_sha256() {
  local out
  if out="$(aws s3api head-object --bucket downloads --key "$1" --endpoint-url "$R2_ENDPOINT" \
    --query Metadata.sha256 --output text 2>&1)"; then
    echo "$out"
  elif grep -q '(404)\|Not Found' <<< "$out"; then
    echo absent
  else
    die "cannot tell whether s3://downloads/$1 exists: $out"
  fi
}

# content_type_for <file>: what electron-builder's s3 publisher stored it as
# (electron-publish getS3ContentType), so a published object does not change
# type with the path that uploaded it.
content_type_for() {
  case "$1" in
    *.dmg) echo application/x-apple-diskimage ;;
    *.zip) echo application/zip ;;
    *.exe) echo application/x-msdownload ;;
    *.AppImage) echo application/vnd.appimage ;;
    *.deb) echo application/x-debian-package ;;
    *.blockmap) echo application/gzip ;;
    *.yml) echo text/yaml ;;
    *) echo application/octet-stream ;;
  esac
}

cmd_admit() {
  [ $# -eq 3 ] || die "usage: admit <version> <dry-run> <electron/package.json>"
  local version="$1" dry="$2" pkg="$3" want
  [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "prebuild_version must be vX.Y.Z, got '$version'"
  [ "$dry" = true ] || die "a prebuild publishes nothing: dispatch it with dry_run=true"
  want="$(jq -r '.version // empty' "$pkg" 2> /dev/null)" || true
  [ "v$want" = "$version" ] || die "$pkg at this commit is v${want:-<none>}, not $version"
}

cmd_marker() {
  [ $# -eq 4 ] || die "usage: marker <version> <sha> <web-dist> <out-file>"
  local version="$1" sha="$2" dist="$3" out="$4" renderer
  [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "prebuild version must be vX.Y.Z, got '$version'"
  renderer="$(jq -r '.version // empty' "$dist/version.json" 2>/dev/null)" || true
  [ "$renderer" = "${version#v}" ] || die "the renderer in $dist reports version '${renderer:-<none>}', not ${version#v}: build it with RELEASE_VERSION=$version"
  mkdir -p "$(dirname "$out")"
  jq -n --arg v "$version" --arg s "$sha" --arg r "$renderer" '{version:$v, sha:$s, renderer:$r}' > "$out"
}

cmd_find() {
  [ $# -eq 3 ] || die "usage: find <owner/repo> <tag> <sha>"
  local repo="$1" tag="$2" sha="$3" ids id names tmp m
  ids="$(gh run list -R "$repo" --workflow release.yml --event workflow_dispatch \
    --commit "$sha" --status success --limit 20 --json databaseId --jq '.[].databaseId')" ||
    { echo "Cannot list prebuild runs of $tag on $sha: building" >&2; return 0; }
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064 # expand now: tmp is local
  trap "rm -rf '$tmp'" RETURN
  for id in $ids; do
    names="$(gh api "repos/$repo/actions/runs/$id/artifacts?per_page=100" \
      --jq '.artifacts[] | select(.expired | not) | .name')" || continue
    grep -qx "prebuild-$tag" <<< "$names" || continue
    local missing=""
    # cli-archives: the tag publishes the prebuild's CLI too, so the CLI and the
    # installers carry the same backend binary (release.yml cli-archives).
    for a in macos-builds linux-builds windows-builds cli-archives; do
      grep -qx "$a" <<< "$names" || missing="$missing $a"
    done
    if [ -n "$missing" ]; then
      echo "Prebuild run $id of $tag lacks${missing}: not reusing it" >&2
      continue
    fi
    if ! gh run download "$id" -R "$repo" -n "prebuild-$tag" -D "$tmp/$id" > /dev/null; then
      echo "Cannot download the marker of prebuild run $id: not reusing it" >&2
      continue
    fi
    m="$tmp/$id/prebuild.json"
    if [ "$(jq -r .version "$m" 2>/dev/null)" != "$tag" ] ||
      [ "$(jq -r .sha "$m" 2>/dev/null)" != "$sha" ] ||
      [ "$(jq -r .renderer "$m" 2>/dev/null)" != "${tag#v}" ]; then
      echo "Prebuild run $id's marker ($(tr -d '\n' < "$m" 2>/dev/null)) is not $tag on $sha: not reusing it" >&2
      continue
    fi
    echo "Publishing prebuild run $id of $tag ($sha) instead of building" >&2
    echo "$id"
    return 0
  done
  echo "No prebuild of $tag on $sha: building" >&2
}

cmd_earlier() {
  [ $# -eq 3 ] || die "usage: earlier <owner/repo> <run-id> <artifact>"
  local repo="$1" run="$2" name="$3" n attempt=1
  local -a delays=()
  read -r -a delays <<< "${LOOKUP_RETRY_SECONDS-5 15 45}"
  while :; do
    # Only a count is an answer: a failed call or anything else is retried.
    if n="$(gh api "repos/$repo/actions/runs/$run/artifacts?name=$name" \
      -q '[.artifacts[] | select(.expired | not)] | length')" && [[ "$n" =~ ^[0-9]+$ ]]; then
      if [ "$n" -gt 0 ]; then
        echo "An earlier attempt saved $name: publishing it, no rebuild" >&2
        echo "run=$run"
      else
        echo "No earlier attempt saved $name: building" >&2
      fi
      return 0
    fi
    [ "$attempt" -le ${#delays[@]} ] || break
    echo "::warning::looking up $name failed (attempt $attempt of $((${#delays[@]} + 1))): retrying in ${delays[attempt - 1]}s" >&2
    sleep "${delays[attempt - 1]}"
    attempt=$((attempt + 1))
  done
  echo "::warning::cannot look up whether an earlier attempt saved $name after $attempt attempts: rebuilding; publish refuses any key a feed references that R2 holds with other bytes" >&2
  echo "lookup=failed"
}

cmd_publish() {
  [ $# -eq 4 ] || die "usage: publish <mac|linux|win> <channel> <version> <dist-dir>"
  local platform="$1" channel="$2" version="$3" dist="$4" f got pat cc
  local -a files=() feeds=() pats=()
  [ -d "$dist" ] || die "no prebuild directory $dist"
  read -r -a pats <<< "$(files_for "$platform")"
  read -r -a feeds <<< "$(feeds_for "$platform" "$channel")"
  cd "$dist"
  shopt -s nullglob
  for pat in "${pats[@]}"; do
    # shellcheck disable=SC2206 # the unquoted glob is the point
    files+=($pat)
  done
  shopt -u nullglob
  [ ${#files[@]} -gt 0 ] || die "the $platform prebuild has no artifacts"
  for f in "${feeds[@]}"; do
    [ -f "$f" ] || die "the $platform prebuild has no update feed $f: its clients would stay on the previous release"
    got="$(sed -n 's/^version:[[:space:]]*//p' "$f" | head -1 | tr -d "\"' \r")"
    [ "$got" = "${version#v}" ] || die "update feed $f names version '${got:-<none>}', not ${version#v}"
  done
  [ "${DRY_RUN:-}" = true ] || [ -n "${R2_ENDPOINT:-}" ] || die "R2_ENDPOINT is not set"
  # Write-once: every versioned key is checked before the first upload. Plain
  # strings, not associative arrays: the mac job's bash may be 3.2.
  local skip=" " keep=" " refs=" " rebuilt="" have sum
  local -a meta
  # A rebuild after a failed lookup of the saved build: the files its feeds
  # reference must be its own bytes on R2, the rest may stay the earlier build's.
  if [ "${SAVED_BUILD_LOOKUP:-}" = failed ]; then
    rebuilt=true
    refs=" $(feed_refs "${feeds[@]}" | tr '\n' ' ')"
  fi
  for f in "${files[@]}"; do
    [ "$(cache_control_for "$f" "$version")" = "$IMMUTABLE_CACHE_CONTROL" ] || continue
    [ "${DRY_RUN:-}" = true ] && continue
    sum="$(sha256_of "$f")"
    have="$(r2_sha256 "$f")"
    if [ "$have" = "$sum" ]; then
      skip="$skip$f "
    elif [ "$have" = absent ]; then
      :
    elif [ -z "$rebuilt" ]; then
      die "s3://downloads/$f is already published with other bytes (sha256 $have, this build $sum): a versioned key is served from the edge for a year and never purged, so it is write-once. Cut a new version, or re-run with the build that published it"
    elif [[ "$refs" == *" $f "* || "$refs" == *" ${f%.blockmap} "* ]]; then
      die "s3://downloads/$f is already published with other bytes (sha256 $have, this rebuild $sum), and this platform's update feeds reference it: the build an earlier attempt saved could not be fetched (its artifact lookup failed), so this attempt rebuilt, and its feeds would name bytes R2 does not serve. Nothing was uploaded. Re-run the job: an attempt whose lookup succeeds publishes the saved build"
    else
      keep="$keep$f "
    fi
  done
  for f in "${files[@]}" "${feeds[@]}"; do
    cc="$(cache_control_for "$f" "$version")"
    if [[ "$skip" == *" $f "* ]]; then
      echo "publish $f: already published with these bytes, skipped"
      continue
    fi
    if [[ "$keep" == *" $f "* ]]; then
      echo "::warning::publish $f: already published with an earlier build's bytes, kept (no update feed references it)"
      continue
    fi
    echo "publish $f ($cc)"
    meta=()
    [ "$cc" != "$IMMUTABLE_CACHE_CONTROL" ] || [ "${DRY_RUN:-}" = true ] || meta=(--metadata "sha256=$(sha256_of "$f")")
    [ "${DRY_RUN:-}" = true ] ||
      r2_put "$f" "s3://downloads/$f" --endpoint-url "$R2_ENDPOINT" --acl public-read --only-show-errors \
        --cache-control "$cc" --content-type "$(content_type_for "$f")" ${meta[@]+"${meta[@]}"} ||
      die "cannot upload $f to s3://downloads/$f after 3 attempts"
  done
}

sub="${1:-}"
[ $# -gt 0 ] && shift
case "$sub" in
  admit) cmd_admit "$@" ;;
  marker) cmd_marker "$@" ;;
  find) cmd_find "$@" ;;
  earlier) cmd_earlier "$@" ;;
  publish) cmd_publish "$@" ;;
  *) die "usage: release-prebuild.sh admit|marker|find|earlier|publish ... (see the header)" ;;
esac
