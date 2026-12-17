#!/usr/bin/env bash
# Pin github.com/reliant-labs/forge (both modules) to a sibling COMMIT.
#
# ── Why a commit and not a tag ────────────────────────────────────────────
#
# Pre-launch, prod is the only real environment and every bug we chase has
# only ever appeared there. A tag-per-fix costs three tags, three CI cycles
# and three merges before a one-line forge change reaches prod.
#
# A commit pin costs one `go get`. Measured, not estimated: resolving forge
# at a commit took 2.065s, while a freshly pushed TAG took ~20 MINUTES to
# become usable because proxy.golang.org had not ingested it yet. GOPRIVATE
# (github.com/reliant-labs/*) is what makes the 2s number real — it routes
# our own modules straight at GitHub instead of the proxy.
#
# What lands in go.mod is a Go PSEUDO-VERSION, e.g.
#   v0.1.15-0.20260910160302-c195f15386be
# That is a real, resolvable, checksummed module version — NOT a `replace`.
# The distinction matters: a replace applies in every build mode, GOWORK=off
# does not disable it, and it breaks the container build. See
# internal/buildmode/forge_replace_guard_test.go, which stays untouched and
# passes on a pseudo-version.
#
# This is not novel here either: forge.yaml already carried the pseudo-version
# v0.1.12-0.20260903044854-14d84353e34b in September and the tooling handled it.
#
# ── This is a MODE, and it ends at launch ────────────────────────────────
#
# At launch we go back to tag pins. dev-docs/pinning.md records the mode, why,
# and the exact command to reverse it. Read that before "fixing" a
# pseudo-version you find in go.mod.
#
# Usage:
#   scripts/pin-forge.sh              # pin forge's current origin/main
#   scripts/pin-forge.sh <sha|ref>    # pin an explicit commit, branch or tag

set -euo pipefail

FORGE_REMOTE="https://github.com/reliant-labs/forge"
FORGE_MOD="github.com/reliant-labs/forge"

# GOPRIVATE is the whole performance story (see header). Set it here rather
# than relying on the caller's environment so the script is fast on a fresh
# machine and in CI, not only on a laptop that happens to export it.
export GOPRIVATE="${GOPRIVATE:-github.com/reliant-labs/*}"

cd "$(git rev-parse --show-toplevel)"

# The GOFLAGS go would use here — the environment's, `go env -w`, or
# $GOROOT/go.env — with -trimpath merged in, as the Taskfile's GOFLAGS env block
# does. An exported GOFLAGS replaces every lower layer, so appending to
# "${GOFLAGS:-}" alone dropped the workspace's go.env -trimpath and every
# build below compiled into worktree-private cache entries.
trimmed_goflags="$(go env GOFLAGS 2>/dev/null)"
case " ${trimmed_goflags} " in
  (*" -trimpath"*|*" --trimpath"*) ;;
  (*) trimmed_goflags="${trimmed_goflags:+${trimmed_goflags} }-trimpath" ;;
esac
# `go get` needs -mod=mod to write go.mod; a repo-level -mod=readonly in
# GOFLAGS would otherwise make this fail with a confusing "updates to go.mod
# needed" instead of doing the one thing it exists to do.
export GOFLAGS="${trimmed_goflags} -mod=mod"

require_line() { sed -n "s|^[[:space:]]*$1[[:space:]]\{1,\}\(v[^[:space:]]*\).*|\1|p" go.mod | head -1; }

before_forge="$(require_line "$FORGE_MOD")"

# ── Read the REMOTE, never a local checkout ──────────────────────────────
# A sibling checkout on this machine is routinely on someone else's branch,
# mid-rebase, or simply days stale. `git ls-remote` is authoritative and
# costs well under a second, so there is no reason to trust local state.
target="${1:-}"
if [ -z "${target}" ]; then
  sha="$(git ls-remote "${FORGE_REMOTE}" refs/heads/main | cut -f1)"
  if [ -z "${sha}" ]; then
    echo "error: could not read refs/heads/main from ${FORGE_REMOTE}" >&2
    exit 1
  fi
  source_desc="origin/main"
else
  # Resolve whatever was handed in (branch, tag or sha) against the remote so
  # the pin is always a concrete commit. A ref that does not resolve remotely
  # is passed through unchanged and `go get` reports it.
  #
  # Ask for exact refnames, in order: a bare `ls-remote <remote> v1.0.3`
  # matches every ref ENDING in /v1.0.3, and forge's release branch
  # refs/heads/release/v1.0.3 sorts before refs/tags/v1.0.3 — which pinned
  # the unmerged release branch instead of the tag. `^{}` peels an annotated
  # tag to its commit.
  refs="$(git ls-remote "${FORGE_REMOTE}" "refs/tags/${target}^{}" "refs/tags/${target}" "refs/heads/${target}")"
  sha=""
  for want in "refs/tags/${target}^{}" "refs/tags/${target}" "refs/heads/${target}"; do
    sha="$(printf '%s\n' "${refs}" | awk -v r="${want}" '$2 == r {print $1; exit}')"
    if [ -n "${sha}" ]; then break; fi
  done
  if [ -z "${sha}" ]; then sha="${target}"; fi
  source_desc="${target}"
fi

# ls-remote cannot expand an abbreviated commit ID. Let Go resolve it (and
# reject ambiguous IDs), so tagged commits are compared by their full identity.
if [[ "${sha}" =~ ^[0-9a-fA-F]{1,39}$ ]]; then
  sha="$(go list -m -f '{{.Origin.Hash}}' "${FORGE_MOD}@${sha}")"
  if [[ ! "${sha}" =~ ^[0-9a-fA-F]{40}$ ]]; then
    echo "error: could not resolve ${source_desc} to a full commit ID" >&2
    exit 1
  fi
fi

echo "==> pinning forge to ${source_desc} (${sha})"

# ── ONE module ───────────────────────────────────────────────────────────
# forge folded pkg/ back into github.com/reliant-labs/forge. Import paths did
# not change (a module at .../forge with a pkg/authn directory still serves
# .../forge/pkg/authn), so only this require line moves. Pinning the retired
# forge/pkg submodule as well made `go mod tidy` drop it and this script fail
# its own verify with "not required in go.mod" — control-plane's
# scripts/pin-sibling.sh made the same change for the same reason.
go get "${FORGE_MOD}@${sha}"
go mod tidy

after_forge="$(require_line "$FORGE_MOD")"

# ── Verify the pin SURVIVED tidy ─────────────────────────────────────────
# This is not ceremony. A pseudo-version derives its numeric prefix from the
# last tag REACHABLE from that commit, so it can sort BELOW a release tag —
# reliant's own main resolves to v1.7.8-0.… while v1.7.12 exists. Go picks
# the maximum required version, so if anything in the graph still requires a
# higher tag, MVS silently restores it and the pin you asked for is not the
# pin you got. Fail loudly instead of shipping the wrong forge.
short="${sha:0:12}"
if [ -z "${after_forge}" ]; then
  echo "error: ${FORGE_MOD} is not required in go.mod after tidy" >&2
  exit 1
fi
# Three acceptable outcomes. A commit pin records a pseudo-version CONTAINING
# the sha. An explicit TAG argument records the tag itself — we resolved it
# to a sha above only to have something concrete to report, and the tag
# never contains that sha, so it must be matched separately or the tag path
# (which still has to work after launch) false-fails. And a commit pin of a
# TAGGED commit records that tag: `go get module@<sha>` names a commit by the
# release tag on it, and forge releases tag the newest green main commit, the
# very commit a forge bump targets (reliant#4742: 9953ed11 is v1.37.0). Only a
# tag whose commit IS the sha counts: one MVS kept from the graph is not.
tag_commit() {
  local refs want c
  refs="$(git ls-remote "${FORGE_REMOTE}" "refs/tags/$1^{}" "refs/tags/$1")" || return 0
  for want in "refs/tags/$1^{}" "refs/tags/$1"; do
    c="$(printf '%s\n' "${refs}" | awk -v r="${want}" '$2 == r {print $1; exit}')"
    if [ -n "${c}" ]; then printf '%s' "${c}"; return 0; fi
  done
}
if [ "${after_forge}" != "${target}" ]; then
  case "${after_forge}" in
    *"${short}"*) : ;;
    *)
      if [ "$(tag_commit "${after_forge}")" = "${sha}" ]; then
        echo "==> ${sha} is tagged ${after_forge}: go records the tag"
      else
        echo "error: ${FORGE_MOD} resolved to ${after_forge}, which is neither the requested ref (${source_desc}), a pseudo-version containing ${short}, nor a tag of ${short}." >&2
        echo "       Minimum version selection kept a higher version from the module graph." >&2
        echo "       A pseudo-version can sort BELOW an existing release tag — see dev-docs/pinning.md." >&2
        exit 1
      fi
      ;;
  esac
fi

# ── forge.yaml records the same pin ──────────────────────────────────────
# forge_version is what `forge generate` and friends compare themselves to
# (they refuse to rewrite a project under a different forge). Left behind, it
# names a forge the module no longer builds against, and the next agent runs
# the wrong generator against a tree it did not produce.
sed -i.bak "s|^forge_version:.*|forge_version: ${after_forge}|" forge.yaml && rm -f forge.yaml.bak
if ! grep -qx "forge_version: ${after_forge}" forge.yaml; then
  echo "error: could not set forge_version in forge.yaml to ${after_forge}" >&2
  exit 1
fi

# ── Prove it against the CONSUMER's view ─────────────────────────────────
# GOWORK=off is the only local signal that sees what CI sees. With go.work
# active, forge resolves from ../forge on disk, so code calling an API that
# exists only in an unreleased sibling checkout builds perfectly here and
# fails every CI job. This repo has a go.work; without this line the script
# would "verify" nothing.
# Preserve the full default; authors may name the directly affected packages
# rather than duplicate the merge steward's full-module build.
read -r -a build_packages <<< "${PIN_BUILD_PACKAGES:-./...}"
echo "==> GOWORK=off go build ${build_packages[*]}"
GOWORK=off go build "${build_packages[@]}"

# ── Regenerate what the pin feeds ────────────────────────────────────────
# A forge bump changes generated output: forge's own (descriptor, mocks,
# vendored protos, generated config, and forge.yaml's generate hooks), and
# cli.md embeds forge's whole command tree; MVS can raise
# google.golang.org/protobuf or connect, which are the protoc plugins'
# versions. CI fails a pin bump that does not carry that output, so produce
# it here.
#
# forge generate runs the NEW pin, never whatever `forge` is on PATH nor
# forge.yaml's (still the old one until this generate rewrites it): `go run
# module@version` builds exactly the version go.mod now records. GOFLAGS is
# reset to just -trimpath because -mod is not allowed with module@version
# (and an empty one would drop -trimpath under a switched toolchain);
# FORGE_NO_GIT_HOOKS keeps it from touching git hook activation. Then the docs
# generators, through the same pinned task CI runs.
echo "==> forge generate (${after_forge})"
GOFLAGS=-trimpath FORGE_NO_GIT_HOOKS=1 go run "${FORGE_MOD}/cmd/forge@${after_forge}" generate

echo "==> task generate:docs"
read -r -a task <<<"${TASK:-task}"
"${task[@]}" generate:docs

echo
echo "pinned forge -> ${source_desc} (${sha})"
printf '  %-40s %s -> %s\n' "${FORGE_MOD}" "${before_forge:-<absent>}" "${after_forge}"
echo
echo "Files changed (go.mod, go.sum and any regenerated output):"
git status --short
echo
echo "Review and commit them yourself — this script deliberately does not"
echo "commit (see dev-docs/pinning.md)."
