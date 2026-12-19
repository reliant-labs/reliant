#!/usr/bin/env bash
# ci-tools.sh — the pinned kcl, pre-commit and golangci-lint the merge tier
# runs, linked into a checkout-local bin that scripts/ci-premerge.sh (`task ci`)
# and scripts/ci-golangci-changed.sh put first on PATH. A machine needs none of
# them installed: on a host without them the gate's validate-kcl, pre-commit and
# golangci steps used to SKIP, and a SKIP fails the gate. scripts/gate.sh (the
# full Linux suite, forge main's gate) also takes buf, task, dlv and migrate
# from here: the rest of what e2e-suite.yml installs.
#
#   scripts/ci-tools.sh [--only TOOL[,TOOL...]] [BIN]
#       BIN defaults to .forge/tools/bin (gitignored). TOOL is kcl, pre-commit,
#       golangci-lint, buf, task, dlv or migrate; with no --only, the first
#       three. Exit 2 on bad usage.
#   scripts/ci-tools.sh --pins
#       print "TOOL VERSION" for every tool, installing nothing (the guard
#       tests compare it with the workflows).
#
# THE PINS, each read from the one place forge already declares it:
#   kcl            .github/actions/install-release-tool/action.yml's kcl line
#                  (repo, tag, asset, sha256, member), which
#                  TestReleaseToolPinsMatchForge holds to templates.KCLCLIVersion:
#                  the KCL CLI forge resolves a kcl.mod's remote dependencies
#                  with. Nothing renders with it; forge renders through the KCL
#                  runtime it links (templates.KCLRuntimeVersion).
#   golangci-lint  the same file's golangci-lint line, which the same test holds
#                  to templates.GolangciLintVersion: the release ci.yml's golangci
#                  job installs.
#   pre-commit     .pre-commit-config.yaml's minimum_pre_commit_version, which
#                  pre-commit itself enforces on every run, CI's included.
#   buf, task      the install-release-tool action's buf and task lines, the
#                  ones e2e-suite.yml installs.
#   dlv            e2e-suite.yml's `go install github.com/go-delve/delve/cmd/dlv@`
#                  line (its Install delve step).
#   migrate        .github/actions/install-migrate/action.yml's `go install`
#                  line, which tracks go.mod's golang-migrate/migrate/v4.
# dlv and migrate are `go install`ed (GOBIN the entry), so they need go.
# The action pins linux-amd64 assets only. Elsewhere a kcl or golangci-lint
# already on PATH at the pinned version is used, and none means its step SKIPs,
# as before (`forge tools install kcl` and `forge tools install golangci-lint`
# install either at forge's pins).
#
# THE CACHE. Each tool is installed once per machine into a shared,
# content-addressed root, ${XDG_CACHE_HOME:-~/.cache}/reliant-tools-v2
# (FORGE_CI_TOOLS_CACHE moves it), the same root and entry layout as
# control-plane's scripts/lib/tool-cache.sh: an entry <tool>@<version>-<os>-<arch>
# (kcl@0.13.3-linux-amd64/kcl, golangci-lint@v2.16.0-linux-amd64/golangci-lint)
# is ready exactly when its .complete marker exists, and is never written
# again. A cached run only relinks: well under a second.
#
# WHERE IT LOOKS before it downloads, first ready entry wins: the shared root,
# then the machine's other tool roots — $RELIANT_TOOLS_CACHE,
# $WORKSPACE_CACHE_DIR/tools and /var/cache/workspace/tools
# (TOOL_CACHE_WORKSPACE_DEFAULT moves /var/cache/workspace), where control-plane
# and pr-fix keep theirs — then $RELIANT_TOOLS_CACHE_PRIVATE and this checkout's
# .forge/tools/cache. So a kcl or golangci-lint control-plane installed is
# linked, not fetched, and a control-plane python-tools entry at the same
# pre-commit and Python version is reused too. A golangci-lint is linked only
# when it reports the pinned version.
#
# WHERE IT INSTALLS a miss: the shared root, unless writes there do not last.
# Reliant's credentials:none sandbox keeps a command's writes to the user cache
# in a private overlay discarded when it exits (or, in an older sandbox, refuses
# them), so there — a root that is not writable, or whose mount is a
# process-private overlay — it installs into $RELIANT_TOOLS_CACHE_PRIVATE when
# set, else into this checkout's .forge/tools/cache, rather than failing or
# linking an entry that vanishes with the command.
#
# WHO IT TRUSTS. A command the daemon runs with credentials while that sandbox
# is in force carries RELIANT_CREDSANDBOX_VERSION. Such a command reads only
# roots inside the user cache ($XDG_CACHE_HOME, ~/.cache: what a sandboxed
# command cannot write), never a private or checkout-local cache, and installs
# only into the shared root, as control-plane's tool-cache.sh rules.
#
# Installs of one entry hold flock(1) on <root>/.locks/<key>.lock, so concurrent
# gates install it once; a release tool builds in <root>/.staging and is renamed
# into place, and the pre-commit venv (whose scripts embed their absolute path)
# is built at its final path with .complete written last. Without flock the
# install root is .forge/tools/cache, this checkout's own (credentialed commands
# refuse that fallback). A release asset is
# fetched by the action's fetch-release-asset.sh and refused unless it matches
# the pinned sha256: a mismatch installs and links nothing.
#
# Exit 0 when every selected tool this platform pins is linked; 1 when an
# install failed (a download, a checksum, pip), with the reason on stderr.
set -uo pipefail

usage() {
  echo "usage: scripts/ci-tools.sh [--only kcl,pre-commit,golangci-lint,buf,task,dlv,migrate] [BIN] | --pins" >&2
  exit 2
}

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd) || exit 2
tools=(kcl pre-commit golangci-lint buf task dlv migrate)
default_tools=(kcl pre-commit golangci-lint)
action=$repo/.github/actions/install-release-tool

# The pins (THE PINS above). release_pin TOOL prints the action's
# "repo tag asset sha256 member" for TOOL.
release_pin() {
  sed -n "s|^ *$1) *set -- \([^ ]*\) \([^ ]*\) \([^ ]*\) \([^ ]*\) \([^ ;]*\) *;;.*|\1 \2 \3 \4 \5|p" "$action/action.yml"
}
dlv_pin() { sed -n 's|^ *go install github.com/go-delve/delve/cmd/dlv@\(v[0-9][0-9.]*\) *$|\1|p' "$repo/.github/workflows/e2e-suite.yml" | head -1; }
migrate_pin() { sed -n 's|^ *run: go install -tags postgres github.com/golang-migrate/migrate/v4/cmd/migrate@\(v[0-9][0-9.]*\) *$|\1|p' "$repo/.github/actions/install-migrate/action.yml" | head -1; }
pre_commit_pin() { sed -n "s/^minimum_pre_commit_version:[[:space:]]*[\"']\{0,1\}\([0-9][0-9.]*\)[\"']\{0,1\}[[:space:]]*$/\1/p" "$repo/.pre-commit-config.yaml" | head -1; }

if [[ ${1:-} == --pins ]]; then
  (($# == 1)) || usage
  for t in kcl golangci-lint buf task; do
    read -r _ tag _ < <(release_pin "$t")
    echo "$t ${tag:-}"
  done
  echo "pre-commit $(pre_commit_pin)"
  echo "dlv $(dlv_pin)"
  echo "migrate $(migrate_pin)"
  exit 0
fi

only=""
while (($#)); do
  case $1 in
    --only)
      (($# >= 2)) || usage
      only=$2
      shift 2
      ;;
    --only=*)
      only=${1#--only=}
      shift
      ;;
    -h | --help) usage ;;
    --)
      shift
      break
      ;;
    -*) usage ;;
    *) break ;;
  esac
done
(($# <= 1)) || usage
if [[ -n $only ]]; then
  IFS=, read -ra picked <<<"$only"
  for t in "${picked[@]}"; do
    [[ " ${tools[*]} " == *" $t "* ]] || { echo "ci-tools: no tool '$t' (one of: ${tools[*]})" >&2; usage; }
  done
fi
wanted() {
  if [[ -z $only ]]; then
    [[ " ${default_tools[*]} " == *" $1 "* ]]
  else
    [[ ",$only," == *",$1,"* ]]
  fi
}

bin=${1:-$repo/.forge/tools/bin}
mkdir -p "$bin" || exit 1
local_cache=$repo/.forge/tools/cache

if [[ -n "${FORGE_CI_TOOLS_CACHE:-}" ]]; then
  cache=$FORGE_CI_TOOLS_CACHE
elif [[ ${XDG_CACHE_HOME:-} == /* ]]; then
  cache=$XDG_CACHE_HOME/reliant-tools-v2
else
  cache=$HOME/.cache/reliant-tools-v2
fi

credentialed() { [[ -n ${RELIANT_CREDSANDBOX_VERSION:-} ]]; }

# Resolve existing ancestors physically, including for a not-yet-created cache.
resolved_dir() {
  local p=$1 suffix=""
  [[ $p == /* ]] || p=$PWD/$p
  while [[ ! -d $p ]]; do
    [[ ! -e $p && ! -L $p ]] || return 1
    case $(basename "$p") in . | ..) return 1 ;; esac
    suffix=/$(basename "$p")$suffix
    p=$(dirname "$p")
  done
  p=$(cd -P "$p" 2>/dev/null && pwd) || return 1
  (cd -P "$p" && printf '%s\n' "$PWD$suffix")
}

# in_user_cache DIR: DIR, resolved, is inside $XDG_CACHE_HOME or ~/.cache,
# resolved — the directories a sandboxed command cannot write for others.
in_user_cache() {
  local p c
  p=$(resolved_dir "$1") || return 1
  for c in "${XDG_CACHE_HOME:-}" "${HOME:+$HOME/.cache}"; do
    [[ -n $c ]] || continue
    c=$(resolved_dir "$c") || continue
    [[ $p == "$c"/?* ]] && return 0
  done
  return 1
}

# private_overlay DIR: DIR sits on an overlay whose upper layer is a
# process-private /proc/<pid>/fd path — what Reliant's sandbox mounts over the
# user cache, so writes there are gone when the command exits.
private_overlay() {
  [[ -r /proc/self/mountinfo ]] || return 1
  local real
  real=$(cd -P "$1" 2>/dev/null && pwd) || return 1
  awk -v p="$real" '
    {
      mp = $5; gsub(/\\040/, " ", mp)
      if (mp != "/" && p != mp && index(p, mp "/") != 1) next
      if (length(mp) < best) next
      best = length(mp)
      for (i = 7; i <= NF; i++) if ($i == "-") break
      hit = ($(i + 1) == "overlay" && $(i + 3) ~ /(^|,)upperdir=\/proc\//)
    }
    END { exit hit ? 0 : 1 }' /proc/self/mountinfo
}

# lasting_root DIR: an install into DIR is still there after this command.
lasting_root() {
  local probe
  mkdir -p "$1/.locks" "$1/.staging" 2>/dev/null || return 1
  probe=$(mktemp "$1/.staging/.probe.XXXXXX" 2>/dev/null) || return 1
  rm -f "$probe"
  ! private_overlay "$1"
}

# The roots read, in order, and the one a miss installs into (WHERE IT LOOKS,
# WHERE IT INSTALLS, WHO IT TRUSTS above).
if credentialed; then
  if ! in_user_cache "$cache"; then
    echo "ci-tools: refusing primary cache $cache outside the protected user cache in credentialed mode" >&2
    exit 1
  fi
  cache=$(resolved_dir "$cache") || exit 1
fi
roots=("$cache")
for r in "${RELIANT_TOOLS_CACHE:-}" "${WORKSPACE_CACHE_DIR:+$WORKSPACE_CACHE_DIR/tools}" "${TOOL_CACHE_WORKSPACE_DEFAULT:-/var/cache/workspace}/tools"; do
  [[ -n $r && -d $r && $r != "$cache" ]] || continue
  if credentialed && ! in_user_cache "$r"; then continue; fi
  roots+=("$r")
done
private=""
if ! credentialed && [[ ${RELIANT_TOOLS_CACHE_PRIVATE:-} == /* ]]; then private=$RELIANT_TOOLS_CACHE_PRIVATE; fi
if ! credentialed; then
  [[ -z $private ]] || roots+=("$private")
  roots+=("$local_cache")
fi

wroot=$cache wroot_why=""
locking=1
if ! command -v flock >/dev/null 2>&1; then
  if credentialed; then
    echo "ci-tools: no flock(1): refusing checkout-local install in credentialed mode" >&2
    exit 1
  fi
  echo "ci-tools: no flock(1): installing into this checkout's own $local_cache, not the shared $cache" >&2
  wroot=$local_cache
  locking=""
elif credentialed; then
  : # only the shared root (WHO IT TRUSTS)
elif ! lasting_root "$cache"; then
  wroot=${private:-$local_cache}
  wroot_why="writes to $cache do not last in this command (a credentials:none sandbox?), so "
fi

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) arch=$(uname -m) ;;
esac
platform=$os-$arch

# link TARGET NAME: point $bin/NAME at TARGET in one rename, so a step already
# running never finds it missing.
link() {
  ln -sfn "$1" "$bin/$2.link.$$" && mv -f "$bin/$2.link.$$" "$bin/$2"
}

# find_entry KEY FILE [CHECK]: print the first read root's ready KEY entry
# holding an executable FILE (that `CHECK <path>` accepts, when given).
find_entry() {
  local r
  for r in "${roots[@]}"; do
    [[ -f $r/$1/.complete && -x $r/$1/$2 ]] || continue
    if [[ -n ${3:-} ]] && ! "$3" "$r/$1/$2"; then
      echo "ci-tools: ignoring $r/$1/$2: it is not the pinned release" >&2
      continue
    fi
    printf '%s\n' "$r/$1"
    return 0
  done
  return 1
}

# ensure KEY INSTALLER [in-place]: make $wroot/KEY ready, running
# `INSTALLER <dir>` once across every concurrent caller.
ensure() {
  local key=$1 installer=$2 in_place=${3:-}
  [[ -f $wroot/$key/.complete ]] && return 0
  mkdir -p "$wroot/.locks" "$wroot/.staging" || return 1
  if [[ -n $locking ]]; then
    (
      flock -x 9 || exit 1
      install_entry "$key" "$installer" "$in_place"
    ) 9>"$wroot/.locks/$key.lock"
  else
    install_entry "$key" "$installer" "$in_place"
  fi
}

install_entry() {
  local key=$1 installer=$2 in_place=$3 dir=$wroot/$1 stage
  # Another gate installed it while this one waited for the lock.
  [[ -f $dir/.complete ]] && return 0
  # No marker: a crashed install's remnant. We hold the lock; readers wait for
  # the marker.
  if [[ -e $dir ]]; then rm -rf "$dir" || return 1; fi
  echo "ci-tools: ${wroot_why:-}installing $key into $wroot"
  if [[ -n $in_place ]]; then
    mkdir -p "$dir" || return 1
    if ! "$installer" "$dir"; then
      rm -rf "$dir"
      return 1
    fi
    : >"$dir/.complete"
    return
  fi
  stage=$(mktemp -d "$wroot/.staging/$key.XXXXXX") || return 1
  if ! "$installer" "$stage"; then
    rm -rf "$stage"
    return 1
  fi
  # mktemp -d makes 0700; every user of a shared cache reads the entry.
  chmod 0755 "$stage" && : >"$stage/.complete" && mv "$stage" "$dir" && return 0
  rm -rf "$stage"
  return 1
}

failed=""

# ── kcl and golangci-lint: release binaries ─────────────────────────────────
# rel_* is the tool being installed: repo tag asset sha256 member, from the
# action's `<tool>) set -- ...` line.
rel_tool="" rel_repo="" rel_tag="" rel_asset="" rel_sha="" rel_member=""
build_release() {
  local dl strip
  dl=$(mktemp "${TMPDIR:-/tmp}/ci-tools-$rel_tool.XXXXXX") || return 1
  # A member under a directory (golangci-lint's) lands as <dir>/<tool>.
  strip=$(tr -cd / <<<"$rel_member" | wc -c)
  if ! "$action/fetch-release-asset.sh" "$rel_repo" "$rel_tag" "$rel_asset" "$dl" "$rel_sha"; then
    rm -f "$dl"
    return 1
  fi
  # A bare binary (buf's) is the asset itself: member "-", as in the action.
  if [[ $rel_member == - ]]; then
    install -m 0755 "$dl" "$1/$rel_tool" || { rm -f "$dl"; return 1; }
  elif ! tar -xzf "$dl" -C "$1" --strip-components="$strip" "$rel_member"; then
    rm -f "$dl"
    return 1
  fi
  rm -f "$dl"
  [[ -x $1/$rel_tool ]] || { echo "ci-tools: $rel_asset holds no executable $rel_tool" >&2; return 1; }
}

# golangci_at_pin PATH: PATH is the pinned golangci-lint.
golangci_at_pin() { "$1" version 2>/dev/null | grep -qE "version v?${rel_tag#v}( |$)"; }
kcl_at_pin() { "$1" --version 2>/dev/null | grep -q "${rel_tag#v}"; }
version_at_pin() { "$1" --version 2>/dev/null | grep -q "${rel_tag#v}"; }

# release_tool TOOL SPELLING ENTRY_CHECK PATH_CHECK: link the pinned TOOL. Its
# cache key is TOOL@<tag>-<platform>, the tag without its "v" when SPELLING is
# "bare" (control-plane's kcl@0.13.3), as written otherwise
# (golangci-lint@v2.16.0). A cache entry is linked when `ENTRY_CHECK <path>`
# accepts it; on a platform the action does not pin, a TOOL on PATH is used
# when `PATH_CHECK <path>` does.
release_tool() {
  local key entry onpath
  rel_tool=$1
  read -r rel_repo rel_tag rel_asset rel_sha rel_member < <(release_pin "$1")
  if [[ -z ${rel_tag:-} ]]; then
    echo "ci-tools: no $1 pin in $action/action.yml" >&2
    failed+=" $1"
    return
  fi
  # The action pins linux-amd64 assets only.
  if [[ $platform != linux-amd64 ]]; then
    onpath=$(command -v "$1" 2>/dev/null)
    if [[ -n $onpath ]] && "$4" "$onpath"; then
      echo "ci-tools: $1 $rel_tag is pinned for $rel_asset; using the $1 $rel_tag on PATH ($onpath)"
    else
      echo "ci-tools: $1 $rel_tag is pinned for $rel_asset only, and no $1 $rel_tag is on PATH for $platform: its step will SKIP (forge tools install $1 installs it)" >&2
    fi
    return
  fi
  if [[ $2 == bare ]]; then key=$1@${rel_tag#v}-$platform; else key=$1@$rel_tag-$platform; fi
  entry=$(find_entry "$key" "$1" "$3")
  if [[ -z $entry ]] && ensure "$key" build_release; then
    entry=$wroot/$key
  fi
  if [[ -n $entry ]] && "$3" "$entry/$1" && link "$entry/$1" "$1"; then
    echo "ci-tools: $1 $rel_tag -> $entry/$1"
  else
    echo "ci-tools: could not install $1 $rel_tag" >&2
    failed+=" $1"
  fi
}

# A cached kcl is trusted as its key names it (running the native runtime only
# to ask its version is not free); a golangci-lint is asked, as pr-fix asks it.
if wanted kcl; then release_tool kcl bare true kcl_at_pin; fi
if wanted golangci-lint; then release_tool golangci-lint tag golangci_at_pin golangci_at_pin; fi
if wanted buf; then release_tool buf tag true version_at_pin; fi
if wanted task; then release_tool task tag true version_at_pin; fi

# ── dlv and migrate: go install at the pin ──────────────────────────────────
# go_* is the tool being installed: its package, version and build tags.
go_tool_name="" go_pkg="" go_ver="" go_tags=""
build_go_tool() {
  # GOFLAGS and go.work are the caller's module's, not this install's.
  GOFLAGS="" GOWORK=off GOBIN="$1" go install ${go_tags:+-tags "$go_tags"} "$go_pkg@$go_ver" &&
    [[ -x $1/$go_tool_name ]]
}

# go_tool NAME PACKAGE VERSION [TAGS]: link the pinned NAME, `go install`ed
# into its entry, NAME@VERSION[+TAGS]-<platform>, on a miss.
go_tool() {
  local key entry
  go_tool_name=$1 go_pkg=$2 go_ver=$3 go_tags=${4:-}
  if [[ -z $go_ver ]]; then
    echo "ci-tools: no $1 pin (THE PINS in scripts/ci-tools.sh say where it is read from)" >&2
    failed+=" $1"
    return
  fi
  key=$1@$go_ver${go_tags:++$go_tags}-$platform
  entry=$(find_entry "$key" "$1")
  if [[ -z $entry ]]; then
    if ! command -v go >/dev/null 2>&1; then
      echo "ci-tools: no go to install $1 $go_ver with" >&2
      failed+=" $1"
      return
    fi
    ensure "$key" build_go_tool && entry=$wroot/$key
  fi
  if [[ -n $entry ]] && link "$entry/$1" "$1"; then
    echo "ci-tools: $1 $go_ver -> $entry/$1"
  else
    echo "ci-tools: could not install $1 $go_ver" >&2
    failed+=" $1"
  fi
}
if wanted dlv; then go_tool dlv github.com/go-delve/delve/cmd/dlv "$(dlv_pin)"; fi
if wanted migrate; then go_tool migrate github.com/golang-migrate/migrate/v4/cmd/migrate "$(migrate_pin)" postgres; fi

# ── pre-commit ──────────────────────────────────────────────────────────────
pc_version=$(pre_commit_pin)
build_pre_commit() {
  python3 -m venv "$1/venv" &&
    "$1/venv/bin/pip" install --quiet --disable-pip-version-check "pre-commit==$pc_version"
}
if ! wanted pre-commit; then
  :
elif [[ -z $pc_version ]]; then
  echo "ci-tools: .pre-commit-config.yaml declares no minimum_pre_commit_version" >&2
  failed+=" pre-commit"
elif ! py=$(python3 -c 'import sys; print("%d.%d" % sys.version_info[:2])' 2>/dev/null); then
  echo "ci-tools: no python3 to install pre-commit $pc_version into: pre-commit will SKIP unless uvx is on PATH" >&2
else
  # A venv is bound to the interpreter that made it, hence the +py in the key.
  key=pre-commit@$pc_version+py$py-$platform
  entry=$(find_entry "$key" venv/bin/pre-commit)
  if [[ -z $entry ]]; then
    # control-plane's bundle (pre-commit + shellcheck-py) at the same pin.
    for r in "${roots[@]}"; do
      for e in "$r/python-tools@$pc_version+"*"+py$py-$platform"; do
        if [[ -f $e/.complete && -x $e/venv/bin/pre-commit ]]; then
          entry=$e
          break 2
        fi
      done
    done
  fi
  if [[ -z $entry ]] && ensure "$key" build_pre_commit in-place; then
    entry=$wroot/$key
  fi
  if [[ -n $entry && -x $entry/venv/bin/pre-commit ]] && link "$entry/venv/bin/pre-commit" pre-commit; then
    echo "ci-tools: pre-commit $pc_version -> $entry/venv/bin/pre-commit"
  else
    echo "ci-tools: could not install pre-commit $pc_version" >&2
    failed+=" pre-commit"
  fi
fi

if [[ -n $failed ]]; then
  echo "ci-tools: NOT installed:$failed" >&2
  exit 1
fi
