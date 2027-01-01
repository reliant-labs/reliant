#!/bin/sh
# scripts/forge.sh — run the forge this project pins (forge.yaml's
# forge_version). Taskfile.yml's FORGE runs every forge command through it.
#
#   sh scripts/forge.sh <forge args>   run the pinned forge, with this process's stdio and exit status
#   sh scripts/forge.sh --path         print the pinned forge's executable, fetching it first
#
# WHICH forge, in order:
#
#   1. $FORGE_BIN, as given.
#   2. A pin that names no published forge (none, `dev`, a +dirty build): the
#      forge on PATH, which hands the command to the pin when it can.
#   3. The pin's executable in forge's own cache of pinned forges,
#      <cache>/<pin>/<os>-<arch>/forge, where <cache> is $FORGE_PINNED_CACHE,
#      else <user cache dir>/forge/pinned. forge keeps the forge a command is
#      handed to in the same place, so either one fills it for the other.
#   4. The pin's signed release binary (forge_<os>_<arch>.tar.gz, about 60 MB),
#      downloaded once, verified (below) and cached there. An entry is never
#      replaced once there: a concurrent run that loses the race uses it.
#   5. When no release serves the pin (a pseudo-version, which names a commit
#      rather than a release, or an OS or CPU releases do not cover) or it
#      cannot be downloaded (no curl or wget, offline): `go install` of the pin
#      into the same place, saying why on stderr. That compiles forge from
#      source, about 1.5 GB of modules and a few minutes, once.
#
# Not `go run`: it reports any non-zero exit of forge as its own exit 1, and
# this execs forge, so its exit status reaches the caller as it is.
#
# VERIFICATION, as @reliantlabs/forge's npm launcher does it. The archive must
# match the checksums pinned in the npm package of the same version
# (lib/release-checksums.txt): forge's release workflow writes them only after
# the release's Sigstore signature verified, and npm's provenance covers the
# package. The release's own checksums.txt cannot detect a tampered release
# (whoever can replace one asset can replace both), so it is used only when
# that package cannot be had, with a warning; FORGE_REQUIRE_SIGNATURE=1 refuses
# that instead. A mismatch always fails, and never falls back to a build.
#
# Environment:
#   FORGE_BIN                the forge to run instead of the pin
#   FORGE_PIN                the version to run instead of forge.yaml's (CI
#                            passes the one go.mod requires)
#   FORGE_PINNED_CACHE       where pinned forges are kept
#   FORGE_REQUIRE_SIGNATURE  1: refuse a release whose signed checksums are unavailable
#   FORGE_RELEASE_BASE_URL   a mirror of https://github.com/reliant-labs/forge/releases
#   FORGE_NPM_REGISTRY       a mirror of https://registry.npmjs.org
set -eu

FORGE_MOD=github.com/reliant-labs/forge

say() { printf 'forge.sh: %s\n' "$*" >&2; }
die() {
  say "error: $*"
  exit 1
}
have() { command -v "$1" >/dev/null 2>&1; }

print_path=0
if [ "${1:-}" = --path ]; then
  print_path=1
  shift
fi

# launch runs (or, with --path, prints) $bin with the remaining arguments.
launch() {
  if [ "$print_path" = 1 ]; then
    printf '%s\n' "$bin"
    exit 0
  fi
  exec "$bin" "$@"
}

if [ -n "${FORGE_BIN:-}" ]; then
  bin=$FORGE_BIN
  launch "$@"
fi

root=$(cd "$(dirname "$0")/.." && pwd)
pin=${FORGE_PIN:-}
if [ -z "$pin" ] && [ -f "$root/forge.yaml" ]; then
  pin=$(sed -n 's/^forge_version:[[:space:]]*//p' "$root/forge.yaml" | head -n 1 | sed 's/[[:space:]]#.*//' | tr -d "\"' \t\r")
fi

case "$pin" in
  "" | dev | *+*)
    have forge || die "forge.yaml pins ${pin:-no forge_version}, which names no published forge, and no forge is on PATH: install one (https://github.com/reliant-labs/forge#install) or set FORGE_BIN"
    bin=forge
    launch "$@"
    ;;
  *[!0-9A-Za-z.-]* | [!v]*) die "forge.yaml's forge_version must look like v1.2.3 (got: $pin)" ;;
esac

case "$(uname -s)" in
  Linux) goos=linux ;;
  Darwin) goos=darwin ;;
  MINGW* | MSYS* | CYGWIN*) goos=windows ;;
  *) goos=$(uname -s | tr '[:upper:]' '[:lower:]') ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) goarch=amd64 ;;
  aarch64 | arm64) goarch=arm64 ;;
  *) goarch=$(uname -m) ;;
esac
exe=forge
[ "$goos" != windows ] || exe=forge.exe

cache=${FORGE_PINNED_CACHE:-}
if [ -z "$cache" ]; then
  case "$goos" in
    darwin) cache=$HOME/Library/Caches/forge/pinned ;;
    windows) cache=${LOCALAPPDATA:-$HOME/AppData/Local}/forge/pinned ;;
    *) cache=${XDG_CACHE_HOME:-$HOME/.cache}/forge/pinned ;;
  esac
fi
entry=$cache/$(printf '%s' "$pin" | tr -c 'A-Za-z0-9._-' '_')/$goos-$goarch
bin=$entry/$exe
if [ -f "$bin" ]; then
  launch "$@"
fi

fetch() {
  # fetch URL DEST; a redirect may not downgrade the download to plain http.
  if have curl; then
    # curl 8.14.1 (macOS ships it) exits 0 on a failed download when --retry
    # is set, so the file is the proof, not the exit code.
    curl -fsSL --proto-redir =https --retry 3 -o "$2" "$1" && [ -s "$2" ]
  else
    wget -q -O "$2" "$1"
  fi
}

sha256_of() {
  if have sha256sum; then
    sha256sum "$1" | awk '{print $1}'
  elif have shasum; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  fi
}

# digest_in FILE ASSET prints ASSET's sha256 from a checksums file.
digest_in() {
  awk -v f="$2" '$2 == f || $2 == "*" f { print $1; exit }' "$1" | tr 'A-F' 'a-f'
}

# stage makes a fresh directory beside the cache entry: what is built or
# unpacked there is published from it whole (publish), so a concurrent run
# sees no forge or a whole one, never half of one.
stage() {
  mkdir -p "$entry" || die "cannot create $entry; set FORGE_PINNED_CACHE to a writable directory"
  tmp=$(mktemp -d "$entry/.stage.XXXXXX") || die "cannot create a directory in $entry"
}

# publish FILE puts the staged FILE at $bin without ever replacing one that is
# there: a hard link fails when the target exists, where a rename would swap
# out a binary another process may be running. The first publisher wins, as in
# forge's own hand-off (internal/forgedelegate), and a loser runs the winner's
# forge, which is the same release. The staging directory is removed either way.
publish() {
  if ln "$1" "$bin" 2>/dev/null || [ -f "$bin" ]; then
    rm -rf "$tmp"
    return 0
  fi
  rm -rf "$tmp"
  die "cannot write $bin"
}

# release installs the pin's release binary. It returns non-zero, with the
# reason in $why, when no release can serve it; a download that does not
# verify is fatal.
release() {
  case "$pin" in
    v[0-9]*.[0-9]*.[0-9]*) ;;
    *)
      why="$pin is not a release version"
      return 1
      ;;
  esac
  # A Go pseudo-version (…-20060102150405-abcdefabcdef) names a commit.
  if printf '%s\n' "$pin" | grep -Eq '[0-9]{14}-[0-9a-f]{12}$'; then
    why="$pin is a pseudo-version, which names a commit, not a release"
    return 1
  fi
  case "$goos/$goarch" in
    linux/amd64 | linux/arm64 | darwin/amd64 | darwin/arm64 | windows/amd64 | windows/arm64) ;;
    *)
      why="forge releases ship no binary for $goos/$goarch"
      return 1
      ;;
  esac
  if ! have curl && ! have wget; then
    why="neither curl nor wget is installed to download it"
    return 1
  fi
  for tool in tar gzip awk; do
    if ! have "$tool"; then
      why="$tool is not installed to unpack it"
      return 1
    fi
  done
  if ! have sha256sum && ! have shasum && ! have openssl; then
    why="none of sha256sum, shasum or openssl is installed to verify it"
    return 1
  fi
  case "${FORGE_REQUIRE_SIGNATURE:-}" in
    1 | true | yes) require=1 ;;
    "" | 0 | false | no) require=0 ;;
    *) die "FORGE_REQUIRE_SIGNATURE must be 1 or 0 (got: $FORGE_REQUIRE_SIGNATURE)" ;;
  esac

  base=${FORGE_RELEASE_BASE_URL:-https://github.com/reliant-labs/forge/releases}
  base=${base%/}/download/$pin
  registry=${FORGE_NPM_REGISTRY:-https://registry.npmjs.org}
  registry=${registry%/}
  asset=forge_${goos}_${goarch}.tar.gz
  version=${pin#v}

  stage
  say "downloading forge $pin ($asset, one time; cached in $cache)"
  if ! fetch "$base/$asset" "$tmp/$asset"; then
    rm -rf "$tmp"
    why="could not download $base/$asset"
    return 1
  fi
  if fetch "$registry/@reliantlabs/forge/-/forge-$version.tgz" "$tmp/npm.tgz" 2>/dev/null &&
    tar -xzf "$tmp/npm.tgz" -C "$tmp" package/lib/release-checksums.txt 2>/dev/null; then
    source="the checksums signed for $pin (npm @reliantlabs/forge@$version)"
    want=$(digest_in "$tmp/package/lib/release-checksums.txt" "$asset")
  else
    if [ "$require" = 1 ]; then
      rm -rf "$tmp"
      die "the checksums signed for $pin (npm @reliantlabs/forge@$version) could not be had, and FORGE_REQUIRE_SIGNATURE=1 refuses an unverified forge"
    fi
    if ! fetch "$base/checksums.txt" "$tmp/checksums.txt"; then
      rm -rf "$tmp"
      why="neither the checksums signed for $pin (npm @reliantlabs/forge@$version) nor $base/checksums.txt could be downloaded to verify it"
      return 1
    fi
    say "warning: the checksums signed for $pin (npm @reliantlabs/forge@$version) could not be had; checking $asset against the release's own checksums.txt, which cannot detect a tampered release. FORGE_REQUIRE_SIGNATURE=1 refuses instead."
    source="$base/checksums.txt"
    want=$(digest_in "$tmp/checksums.txt" "$asset")
  fi
  if [ -z "$want" ]; then
    rm -rf "$tmp"
    die "$source has no entry for $asset"
  fi
  got=$(sha256_of "$tmp/$asset" | tr 'A-F' 'a-f')
  if [ "$got" != "$want" ]; then
    rm -rf "$tmp"
    die "sha256 mismatch for $asset ($source expect $want, the download is $got); nothing was installed. The release asset differs from the one that was signed: it may have been tampered with. Report it: https://github.com/reliant-labs/forge/security"
  fi
  mkdir "$tmp/unpacked"
  tar -xzf "$tmp/$asset" -C "$tmp/unpacked" || {
    rm -rf "$tmp"
    die "could not unpack $asset"
  }
  [ -f "$tmp/unpacked/$exe" ] || {
    rm -rf "$tmp"
    die "$asset does not contain $exe"
  }
  chmod 755 "$tmp/unpacked/$exe"
  publish "$tmp/unpacked/$exe"
}

# build compiles the pin with `go install` into the cache entry.
build() {
  have go || die "$why, and go is not installed to build forge $pin from source"
  say "$why; building forge $pin from source instead (go install, one time; cached in $cache)"
  stage
  # GOFLAGS is just -trimpath: `go install pkg@version` refuses a -mod setting
  # a project may keep in its GOFLAGS. Go's output goes to stderr; stdout is
  # forge's (and --path's).
  if ! env GOBIN="$tmp" GOFLAGS=-trimpath GOWORK=off go install "$FORGE_MOD/cmd/forge@$pin" >&2; then
    rm -rf "$tmp"
    die "go install $FORGE_MOD/cmd/forge@$pin failed"
  fi
  publish "$tmp/$exe"
}

why=""
release || build
launch "$@"
