#!/usr/bin/env bash
# Run a command in this machine's gate checkout of a commit: a checkout at a
# FIXED path, synced to the commit and stamped with content-derived mtimes, so
# Go's test cache replays every package the commit did not change, whichever
# worktree asked. `task ci` (scripts/ci-premerge.sh) runs itself through it.
#
#   scripts/ci-gate-checkout.sh SHA BASE -- CMD...
#
# SHA is the commit to judge and BASE the commit it is judged against (both
# must be in the calling repository's object store); CMD runs at the top of
# the gate checkout with CI_GATE_CHECKOUT set to its path. Prints, before CMD
# starts, which checkout it is and what it is synced to.
#
# WHY. A fresh worktree replays nothing from Go's test cache: a test result is
# keyed on the absolute path, size and mtime of every file the test opened, and
# without -trimpath the test binary itself embeds the checkout's path. Measured
# on 2026-11-29 (forge#3143's shape): 0 of 276 packages replayed, and the same
# commit in a second clone, both stamped with scripts/ci-normalize-mtimes.sh,
# still re-ran 5 of 6 sample packages. A checkout whose path never changes,
# reset to each commit and stamped from its content, gives every unchanged file
# the same path and mtime it had in the last gate, so its package replays.
#
# WHERE. $CI_GATE_DIR (default ${XDG_CACHE_HOME:-$HOME/.cache}/forge/gate) /
# <repository>-<root commit> / <slot>, beside <slot>.lock. A checkout is a
# plain repository of its own, filled by `git fetch` from the caller: never a
# worktree of the caller's repository, so nothing about the caller's checkout,
# index, refs or worktree list changes. The caller is only read.
#
# CONCURRENCY. Each slot is one checkout guarded by one lock (flock on
# <slot>.lock, held by CMD and everything it starts, released when the last of
# them exits, a crash included). A caller takes the lowest free slot of
# $CI_GATE_SLOTS (default 3), and waits for slot 0 only when every slot is
# busy. One checkout with one lock would serialize concurrent gates, each
# waiting out the whole run before it; a checkout per caller would be the
# fresh worktree again. Lowest-free keeps slot 0 the warm one, which every
# gate alone on the machine uses, and a second concurrent gate pays only
# slot 1's misses, never a wait.
#
# THE SYNC. git fetch SHA and BASE into refs/gate/{head,base}, checkout
# --detach --force SHA, clean -ffdx (keeping .forge/tools, the pinned tools
# scripts/ci-tools.sh links), then the commit's own scripts/ci-normalize-mtimes.sh.
# A checkout left half-synced by a killed run is reset the same way; one whose
# repository no longer opens is deleted and fetched again.
set -euo pipefail

if [[ $# -lt 4 || "$3" != "--" ]]; then
  echo "usage: $0 SHA BASE -- CMD..." >&2
  exit 2
fi
caller=$(git rev-parse --show-toplevel)
sha=$(git rev-parse --verify "$1^{commit}")
base=$(git rev-parse --verify "$2^{commit}")
shift 3

slots=${CI_GATE_SLOTS:-3}
[[ "$slots" =~ ^[1-9][0-9]*$ ]] || { echo "error: CI_GATE_SLOTS=$slots is not a positive count" >&2; exit 2; }
# The repository's name and first root commit: two clones of one repository
# share their slots, two repositories never do.
root_commit=$(git rev-list --max-parents=0 "$sha" | sort | head -n 1)
origin=$(git remote get-url origin 2>/dev/null || true)
name=$(basename "${origin:-$caller}" .git)
home=${CI_GATE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/forge/gate}/${name}-${root_commit:0:12}
mkdir -p "$home"

# lock FILE [nb]: take an exclusive lock on FILE through fd 9, which every
# process this script starts inherits. flock(1) where util-linux has one,
# else perl's flock(2) on the same inherited descriptor (macOS): the lock
# belongs to the open file, so it outlives the perl that took it.
lock() {
  exec 9>"$1"
  if command -v flock >/dev/null 2>&1; then
    flock ${2:+-n} 9
  else
    perl -MFcntl=:flock -e 'open(my $fh, ">&=", 9) or die "fd 9: $!\n"; flock($fh, LOCK_EX | ($ARGV[0] ? LOCK_NB : 0)) or exit 1' "${2:+1}"
  fi
}
slot=
for ((i = 0; i < slots; i++)); do
  if lock "$home/$i.lock" nb; then
    slot=$i
    break
  fi
  exec 9>&-
done
if [[ -z "$slot" ]]; then
  echo "all $slots gate checkouts in $home are busy; waiting for slot 0 (CI_GATE_SLOTS raises the count)" >&2
  lock "$home/0.lock"
  slot=0
fi
dir="$home/$slot"

if [[ -e "$dir" ]] && ! git -C "$dir" rev-parse --git-dir >/dev/null 2>&1; then
  echo "gate checkout $dir does not open as a repository; recreating it" >&2
  rm -rf "$dir"
fi
if [[ ! -e "$dir" ]]; then
  git init -q "$dir"
fi
cd "$dir"
# A git command killed mid-write leaves its lock; the slot lock says no other
# gate is in here.
rm -f .git/index.lock .git/HEAD.lock
if [[ -n "$origin" ]]; then
  # The caller's origin, never fetched from: a step that reads the remote
  # (gh) finds the same repository the caller's checkout names.
  if git remote get-url origin >/dev/null 2>&1; then
    git remote set-url origin "$origin"
  else
    git remote add origin "$origin"
  fi
fi
git fetch -q --no-tags --no-write-fetch-head "$caller" "+$sha:refs/gate/head" "+$base:refs/gate/base"
git worktree prune
git checkout -q --detach --force "$sha"
git clean -q -ffdx -e /.forge/tools/
scripts/ci-normalize-mtimes.sh >/dev/null

# THE ENVIRONMENT. A test result is keyed on the environment variables the
# test read, too, and Reliant names a new GOTMPDIR for every command
# (/tmp/reliant-gotmp-<uid>/gotmp-<pid>-c<n>), which forge's tests read
# (internal/storage, through every package that imports it): measured on
# 2026-11-30, a warm gate checkout still re-ran 161 of 276 packages for that
# alone. So a GOTMPDIR or TMPDIR the caller set becomes the slot's own, a
# sibling of the caller's (the same temp area: forge's tests tell a temp dir
# by where it is, and cmd/go hands GOTMPDIR to tests as their TMPDIR), emptied
# here: private to this gate as the caller's was, and the same in the next
# gate on this slot.
for v in GOTMPDIR TMPDIR; do
  if [[ -n "${!v:-}" ]]; then
    parent=$(dirname "${!v}")
    [[ "$parent" != / ]] || parent=${!v} # TMPDIR=/tmp: inside it
    t="$parent/forge-gate-${home##*/}-$slot.$(tr '[:upper:]' '[:lower:]' <<<"$v")"
    rm -rf "$t"
    mkdir -m 700 "$t"
    export "$v=$t"
  fi
done

echo "gate checkout: $dir (slot $slot of $slots), at $(git rev-parse --short HEAD) from $caller"
export CI_GATE_CHECKOUT=$dir
exec "$@"
