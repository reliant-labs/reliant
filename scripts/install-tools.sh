#!/usr/bin/env bash
# install-tools.sh — put the release tools the merge gate runs, at their pins,
# in this checkout's gitignored .tools/bin. `task tools` runs it; so do
# scripts/merge-gate.sh (`task ci:merge`, once before its phases) and
# scripts/golangci-changed.sh (when its pinned golangci-lint is not ready).
#
#   scripts/install-tools.sh [golangci-lint]   install (the default: every tool)
#   scripts/install-tools.sh --pin golangci-lint
#                                              print the pinned version (v2.14.0)
#   scripts/install-tools.sh --sums v<version> print scripts/tool-versions.env's
#                                              golangci-lint lines for a release
#
# WHY: the PR pipeline's runners (pr-fix, fastlane) run `task ci:merge` on
# machines with no golangci-lint, or another release of it, so its golangci
# phase failed and fixable PRs were parked for a person (Reliant reports
# 9173202e, 2e95f046). A different release reports different findings, so the
# gate never takes one from PATH at another version.
#
# WHICH TOOLS: the ones the merge gate needs that no Go module builds for it.
#   golangci-lint  version: the pinned forge's templates.GolangciLintVersion
#                  (GOLANGCI_LINT_VERSION overrides); sha256s:
#                  scripts/tool-versions.env.
# Not here: forge (scripts/forge.sh resolves the pin), buf (the Taskfile's BUF
# and forge generate/lint run go.mod's buf themselves), jq, git, node and pnpm.
#
# THE CACHE: the content-addressed layout control-plane's scripts/lib/tool-cache.sh
# defines, so this repository, control-plane and the PR pipeline share one copy
# of each release: <root>/<tool>@<version>-<os>-<arch>/<binary>, ready exactly
# when .complete is beside it, built in <root>/.staging/ and renamed into place
# under flock(1) on <root>/.locks/<key>.lock, never written again.
# .tools/bin/<binary> is a symlink into an entry. An entry is used only when its
# binary's sha256 is the pinned one, so an entry is trusted for its contents,
# never for who wrote it.
#
# Where an entry is looked for, in order: the install root (below), then
# $RELIANT_TOOLS_CACHE, ${XDG_CACHE_HOME:-~/.cache}/reliant-tools-v2,
# $WORKSPACE_CACHE_DIR/tools, /var/cache/workspace/tools,
# ~/.cache/reliant-tools-v2 and this checkout's .tools/cache. The link always
# leads into the install root: an entry found only elsewhere is copied there
# (checked again) rather than linked, so nothing can replace what the link
# runs after it was checked. The install root, first that is writable:
#   $RELIANT_TOOLS_CACHE_PRIVATE   a credentials:none caller's own directory
#                                  (pr-fix's tools step), ignored in a
#                                  credentialed command
#   $RELIANT_TOOLS_CACHE, else ${XDG_CACHE_HOME:-~/.cache}/reliant-tools-v2
#                                  the shared root, control-plane's too
#   <checkout>/.tools/cache        when the shared root cannot be written
#                                  (Reliant's credentials:none sandbox)
#
# Re-runs are cheap: a link that already leads to the pinned binary costs one
# sha256 of it. A binary that fails its check is never run: its link is
# removed, and the tool is installed again.
#
# Test seams: TOOLS_FETCH=<cmd> downloads (`<cmd> <url> <dest>`; default curl),
# TOOL_VERSIONS_FILE the sums file, TOOLS_DIR the .tools directory,
# TOOL_CACHE_SYSTEM_ROOTS the machine-wide roots read after the shared one.
# Self-test: scripts/test-install-tools.sh.
set -euo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/.." && pwd)
SUMS=${TOOL_VERSIONS_FILE:-$ROOT_DIR/scripts/tool-versions.env}
TOOLS_DIR=${TOOLS_DIR:-$ROOT_DIR/.tools}
BIN_DIR=$TOOLS_DIR/bin

die() { echo "install-tools: $*" >&2; exit 1; }

# sum_of <key>: a value of scripts/tool-versions.env.
sum_of() { sed -n "s/^$1=\([^[:space:]#]*\).*/\1/p" "$SUMS" | tail -n 1; }

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

platform() {
  local os arch
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$(uname -m)" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) arch=$(uname -m) ;; esac
  echo "$os-$arch"
}

fetch() {
  if [ -n "${TOOLS_FETCH:-}" ]; then $TOOLS_FETCH "$1" "$2"
  else curl -fsSL --retry 3 --retry-delay 2 -o "$2" "$1"; fi
}

# golangci_pin: the pinned forge's templates.GolangciLintVersion, read from the
# forge module's source as the setup action reads it, or GOLANGCI_LINT_VERSION.
golangci_pin() {
  local pin=${GOLANGCI_LINT_VERSION:-} fdir
  if [ -z "$pin" ]; then
    fdir=$(cd "$ROOT_DIR" && go mod download -json github.com/reliant-labs/forge | jq -r .Dir) || fdir=""
    [ -n "$fdir" ] || die "cannot locate the pinned forge module to read its golangci-lint pin"
    pin=$(sed -n 's/^const GolangciLintVersion = "v\([0-9][0-9.]*\)"$/\1/p' "$fdir/internal/templates/toolversions.go" 2>/dev/null)
    [ -n "$pin" ] || die "no GolangciLintVersion in $fdir/internal/templates/toolversions.go (the pinned forge moved it?)"
  fi
  echo "v${pin#v}"
}

credentialed() { [ -n "${RELIANT_CREDSANDBOX_VERSION:-}" ]; }

shared_root() {
  if [ -n "${RELIANT_TOOLS_CACHE:-}" ]; then echo "$RELIANT_TOOLS_CACHE"; return; fi
  case "${XDG_CACHE_HOME:-}" in
    /*) echo "$XDG_CACHE_HOME/reliant-tools-v2" ;;
    *) echo "$HOME/.cache/reliant-tools-v2" ;;
  esac
}

# writable <root>: can this command make entries there?
writable() {
  mkdir -p "$1/.locks" "$1/.staging" 2>/dev/null && [ -w "$1/.staging" ] && [ -w "$1/.locks" ] || return 1
  local probe
  probe=$(mktemp -d "$1/.staging/probe.XXXXXX" 2>/dev/null) || return 1
  rmdir "$probe"
}

install_root() {
  local r
  if ! credentialed; then
    case "${RELIANT_TOOLS_CACHE_PRIVATE:-}" in /*) writable "$RELIANT_TOOLS_CACHE_PRIVATE" && { echo "$RELIANT_TOOLS_CACHE_PRIVATE"; return; } ;; esac
  fi
  r=$(shared_root)
  writable "$r" && { echo "$r"; return; }
  r=$TOOLS_DIR/cache
  writable "$r" && { echo "$r"; return; }
  return 1
}

# lookup_roots: every root an entry may already be in, in order, once each.
lookup_roots() {
  local sys=${TOOL_CACHE_SYSTEM_ROOTS-${WORKSPACE_CACHE_DIR:+$WORKSPACE_CACHE_DIR/tools} /var/cache/workspace/tools $HOME/.cache/reliant-tools-v2}
  # shellcheck disable=SC2086 # one word per root
  printf '%s\n' "$(shared_root)" $sys "$TOOLS_DIR/cache" | awk 'NF && !seen[$0]++'
}

# good <file> <sha256>: is file an executable with that digest?
good() { [ -f "$1" ] && [ -x "$1" ] && [ "$(sha256 "$1")" = "$2" ]; }

# link <target> <name>: point .tools/bin/<name> at target in one rename.
link() {
  mkdir -p "$BIN_DIR"
  ln -sfn "$1" "$BIN_DIR/$2.link.$$" && mv -f "$BIN_DIR/$2.link.$$" "$BIN_DIR/$2"
}

# build_entry <stage> <key> <seed> <url> <tgz sha> <member> <bin> <bin sha>:
# fill stage with the entry, from seed (a checked binary found elsewhere) or
# the release tarball; every step checked.
build_entry() {
  local stage=$1 key=$2 seed=$3 url=$4 tsum=$5 member=$6 bin=$7 bsum=$8 got
  if [ -n "$seed" ]; then
    cp "$seed" "$stage/$bin" || return 1
  else
    echo "install-tools: downloading $url" >&2
    fetch "$url" "$stage/dl.tgz" || { echo "install-tools: download failed: $url" >&2; return 1; }
    got=$(sha256 "$stage/dl.tgz")
    if [ "$got" != "$tsum" ]; then
      echo "install-tools: $key: checksum mismatch for $url: got sha256 $got, scripts/tool-versions.env pins $tsum; nothing installed" >&2
      return 1
    fi
    tar -xzf "$stage/dl.tgz" -C "$stage" "$member" || return 1
    mv "$stage/$member" "$stage/$bin" || return 1
    rm -rf "${stage:?}/dl.tgz" "${stage:?}/${member%%/*}"
  fi
  chmod 0755 "$stage/$bin" || return 1
  got=$(sha256 "$stage/$bin")
  if [ "$got" != "$bsum" ]; then
    echo "install-tools: $key: $bin has sha256 $got, scripts/tool-versions.env pins $bsum; nothing installed" >&2
    return 1
  fi
}

# locked_install <root> <key> <build_entry args...>: under the key's lock,
# make <root>/<key> ready unless another installer just did.
locked_install() {
  local root=$1 key=$2 dir stage bin=$7 bsum=$8; shift 2
  dir=$root/$key
  if [ -f "$dir/.complete" ] && good "$dir/$bin" "$bsum"; then return 0; fi
  # No marker, or contents that are not the pin: a crashed or bad install.
  if [ -e "$dir" ]; then rm -rf "$dir" || return 1; fi
  stage=$(mktemp -d "$root/.staging/$key.XXXXXX") || return 1
  if ! build_entry "$stage" "$key" "$@"; then rm -rf "$stage"; return 1; fi
  chmod 0755 "$stage" && : >"$stage/.complete" && mv "$stage" "$dir" && return 0
  rm -rf "$stage"
  return 1
}

install_golangci() {
  local v plat P tsum bsum key bin=golangci-lint r root seed="" cur
  v=$(golangci_pin)
  plat=$(platform)
  P=$(echo "$plat" | tr '[:lower:]-' '[:upper:]_')
  key="golangci-lint@$v-$plat"
  [ "$(sum_of GOLANGCI_LINT_SUMS_VERSION)" = "$v" ] ||
    die "golangci-lint $v: scripts/tool-versions.env pins the sha256s of $(sum_of GOLANGCI_LINT_SUMS_VERSION), not $v, so nothing can be checked and nothing is installed; print the lines with \`scripts/install-tools.sh --sums $v\`"
  tsum=$(sum_of "GOLANGCI_LINT_SHA256_$P") bsum=$(sum_of "GOLANGCI_LINT_BIN_SHA256_$P")
  { [ -n "$tsum" ] && [ -n "$bsum" ]; } || die "golangci-lint $v: scripts/tool-versions.env has no sha256 for $plat"

  # Already linked to the pinned binary: done.
  cur=$(readlink "$BIN_DIR/$bin" 2>/dev/null || true)
  if [ -n "$cur" ] && good "$BIN_DIR/$bin" "$bsum"; then echo "golangci-lint $v: ready ($cur)"; return 0; fi
  # Anything else there is never run.
  if [ -e "$BIN_DIR/$bin" ] || [ -L "$BIN_DIR/$bin" ]; then rm -f "$BIN_DIR/$bin"; fi

  root=$(install_root) || die "no writable tool cache: $(shared_root) and $TOOLS_DIR/cache both refused a write"
  if ! { [ -f "$root/$key/.complete" ] && good "$root/$key/$bin" "$bsum"; }; then
    while IFS= read -r r; do
      [ "$r" != "$root" ] && [ -f "$r/$key/.complete" ] && good "$r/$key/$bin" "$bsum" && { seed=$r/$key/$bin; break; }
    done < <(lookup_roots)
    command -v flock >/dev/null 2>&1 ||
      die "flock is required for a safe shared install (util-linux; macOS: brew install flock)"
    echo "golangci-lint $v: installing into $root/$key${seed:+ (from $seed)}" >&2
    (
      flock -x 9 || exit 1
      locked_install "$root" "$key" "$seed" \
        "https://github.com/golangci/golangci-lint/releases/download/$v/golangci-lint-${v#v}-$plat.tar.gz" \
        "$tsum" "golangci-lint-${v#v}-$plat/golangci-lint" "$bin" "$bsum"
    ) 9>"$root/.locks/$key.lock" || die "golangci-lint $v was not installed"
  fi
  link "$root/$key/$bin" "$bin" || die "cannot link $BIN_DIR/$bin"
  echo "golangci-lint $v: ready ($root/$key/$bin)"
}

# print_sums <version>: the scripts/tool-versions.env lines for a release, each
# tarball's digest checked against the release's checksums file.
print_sums() {
  local v="v${1#v}" t p P want got tmp cleanup
  tmp=$(mktemp -d)
  printf -v cleanup 'rm -rf -- %q' "$tmp"
  trap "$cleanup" EXIT
  local base="https://github.com/golangci/golangci-lint/releases/download/$v"
  fetch "$base/golangci-lint-${v#v}-checksums.txt" "$tmp/sums" || die "cannot download $base/golangci-lint-${v#v}-checksums.txt"
  echo "GOLANGCI_LINT_SUMS_VERSION=$v"
  local bins=""
  for p in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
    P=$(echo "$p" | tr '[:lower:]-' '[:upper:]_')
    t="golangci-lint-${v#v}-$p.tar.gz"
    want=$(awk -v f="$t" '$2 == f { print $1 }' "$tmp/sums")
    [ -n "$want" ] || die "$t is not in the release's checksums file"
    fetch "$base/$t" "$tmp/$t" || die "cannot download $base/$t"
    got=$(sha256 "$tmp/$t")
    [ "$got" = "$want" ] || die "$t: got sha256 $got, the release's checksums file says $want"
    tar -xzf "$tmp/$t" -C "$tmp" "golangci-lint-${v#v}-$p/golangci-lint" || die "$t holds no golangci-lint"
    echo "GOLANGCI_LINT_SHA256_$P=$got"
    bins="${bins}GOLANGCI_LINT_BIN_SHA256_$P=$(sha256 "$tmp/golangci-lint-${v#v}-$p/golangci-lint")"$'\n'
  done
  printf '%s' "$bins"
}

case "${1:-}" in
  -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 0 ;;
  --pin)
    [ "${2:-}" = golangci-lint ] || die "--pin takes a tool: golangci-lint"
    golangci_pin; exit 0 ;;
  --sums) [ -n "${2:-}" ] || die "--sums takes a golangci-lint version"; print_sums "$2"; exit 0 ;;
  ""|golangci-lint) install_golangci ;;
  *) die "unknown tool or flag: $1 (tools: golangci-lint)" ;;
esac
