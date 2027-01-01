#!/usr/bin/env bash
# release-forge.sh — cut a forge release in ONE command.
#
# forge is ONE Go module, github.com/reliant-labs/forge, tagged vX.Y.Z. That
# is a recent simplification and it is most of why this script is now short.
#
# WHAT USED TO BE HERE. forge shipped a second module, forge/pkg, tagged
# pkg/vX.Y.Z, and the root module REQUIRED it. Releasing therefore meant
# tagging pkg, bumping the require, and tagging root — and that require could
# not resolve until the pkg tag was pushed, so this script carried three
# elaborate mechanisms to close the circle:
#
#   1. a two-tag atomic push, so a pkg tag could never ship without its root
#      release (or vice versa);
#   2. the go.sum trap — an in-repo `go build ./...` passed WITHOUT forge/pkg
#      hashes in go.sum because go.work resolved pkg from disk, so the script
#      made a temporary bare clone, tagged it locally, and resolved the
#      not-yet-public version through GOPROXY=direct to record real hashes;
#   3. a bump of `defaultPublishedForgePkgVersion`, the constant a dev build
#      wrote into scaffolds as the forge/pkg pin.
#
# All three are gone with the submodule. A single module cannot require
# itself, so there is no unpushed version to resolve, no second tag to order,
# and no hand-maintained pin to drift. What remains is what a release
# genuinely needs: validate, sync the version files, tag once, push.
#
# A RELEASE NEVER PUSHES TO THE BRANCH. The tag goes on a commit that is
# already on origin/<branch> and whose full CI is green; the bookkeeping
# (VERSION, NEXT_VERSION, CHANGELOG.md, npm/package.json, npm/server.json,
# gemini-extension.json, the plugins/reliant-forge manifests) is committed on top
# of that commit, pushed to release/vX.Y.Z, and lands through a pull request
# and the merge queue like any other change. main is protected by a ruleset
# that only the merge queue may satisfy, so a direct push would need a bypass
# actor; this script is why none is needed. The tagged tree therefore still
# names the previous version in VERSION: the release binaries are stamped
# from the tag (scripts/build-release-assets.sh), not from that file.
#
# Usage:
#   scripts/release-forge.sh [--dry-run] [--repo <dir>] [--branch <name>]
#                            [--commit <sha>] [--skip-proxy-check] [vX.Y.Z]
#
#   vX.Y.Z        the release to cut. Defaults to the version computed from
#                 the PR titles since the last final tag (scripts/semver-next.sh:
#                 feat → minor, else patch, a breaking change refused); an
#                 explicit one must be that, NEXT_VERSION, or a pre-release of
#                 either (step 2b). A final release at or past NEXT_VERSION
#                 moves NEXT_VERSION to the next minor.
#   --owner-override
#                 the owner's: cut the explicit version even when it is not
#                 the computed one, or over a breaking change.
#   --dry-run     run every validation and every file edit, print the plan,
#                 and create no commit, tag, push or pull request.
#   --repo DIR    operate on DIR instead of the enclosing git repo (tests).
#   --branch NAME the branch whose commits are released, and the base of the
#                 bookkeeping pull request (default: main). Never pushed to.
#   --commit SHA  tag SHA, a commit already on origin/<branch> whose full CI
#                 is green. Default: the newest such commit on the branch's
#                 first-parent history (step 2a), so main keeps merging while
#                 a release is cut and the tag stays reachable from it.
#   --skip-proxy-check
#                 skip the immutable-version gate (step 5). Only for an
#                 offline release where you have verified BY HAND that the
#                 version has never been published. See that step's comment.
#
# BINARIES. The GitHub release carries prebuilt archives for linux, darwin and
# windows on amd64 and arm64, plus checksums.txt (scripts/build-release-assets.sh).
# install.sh, install.ps1, the npm shim (npm/) and the Homebrew formula all
# download those; a release without them leaves every installer failing.
# Each archive ships beside <archive>.cdx.json, a CycloneDX SBOM of its binary
# (step 8d), and the binaries are scanned for known vulnerabilities once, as
# an audit that never fails the release (step 9e).
# Nothing here signs them: the `release: published` event of the GitHub
# release runs .github/workflows/release-attest.yml, which attaches
# forge-release.sigstore.json (docs/releasing.md, "Signed release assets").
# npm/package.json and npm/server.json (the MCP registry listing) are synced to
# the release version too; .github/workflows/release-npm.yml, which the GitHub
# release created here triggers, publishes the npm package and then the
# listing (docs/releasing.md, "Installers"). Like VERSION, the TAGGED tree's
# copies still name the previous version — the sync is in the bookkeeping
# commit — so that workflow sets both from the tag before it publishes.
#
# WEB RUNTIME. @reliantlabs/forge-web-runtime ships with every release: before
# anything is tagged, scripts/release-web-runtime.sh publishes it from the
# released commit when what it ships changed since its last web-runtime/v* tag
# (the version is computed there), or proves npm already serves the current
# one. If it cannot, this release STOPS before its tag: a forge whose runtime
# is not on npm is not released. The bookkeeping then writes that version into
# web-runtime/package.json and forge's scaffold floor (webRuntimePublishedRange),
# and adds it to internal/generator/webruntime_published_versions.txt, so the
# floor only ever names a published version. This is the ONLY place the floor
# rises: a breaking runtime change is released with the previous floor, and the
# bookkeeping raises it once npm serves the new minor.
#
# CHANGELOG.md is written HERE and nowhere else. This script builds the new
# `## [vX.Y.Z] - <date>` section from the squash commits (the merged PR titles)
# since the previous tag, folds the existing `## [Unreleased]` prose in once,
# leaves `[Unreleased]` empty, formats the file with the prettier the pre-commit
# hook pins, commits it with the release, and — after the push — publishes the
# section as the GitHub release notes. Pull requests never edit the file
# (scripts/check-changelog-untouched.sh). See scripts/changelog-release.sh.
#
# Environment (tests and offline runs):
#   FORGE_RELEASE_PRETTIER   command to format CHANGELOG.md with, given the
#                            file as its argument (default: npx prettier@<pin>)
#   FORGE_RELEASE_GH         the gh binary (default: gh)
#   FORGE_RELEASE_TARGETS    GOOS/GOARCH list to build release archives for
#                            (default: the six scripts/build-release-assets.sh ships)
#   FORGE_RELEASE_SBOM_FORGE the forge that generates the archives' SBOMs and
#                            scans them (default: this release's own, for the host)
#   FORGE_RELEASE_VULN_TIMEOUT seconds the vulnerability scan may take (default: 900)
#   FORGE_RELEASE_GREEN_DEPTH how many first-parent commits of origin/<branch>
#                            to search for the newest green one (default: 40)
#
# See docs/releasing.md.
set -euo pipefail
RELEASE_SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release-lock.sh
. "$RELEASE_SCRIPT_DIR/release-lock.sh"

DRY_RUN=0
REPO_ROOT=""
BRANCH="main"
VERSION=""
SKIP_PROXY_CHECK=0
# Overridable so the tests can point the check at a local fixture server
# instead of the public proxy; nothing else should set it.
PROXY_BASE="${FORGE_RELEASE_PROXY_BASE:-https://proxy.golang.org}"

COMMIT=""
OWNER_OVERRIDE=0

usage() {
  echo "usage: $0 [--dry-run] [--repo <dir>] [--branch <name>] [--commit <sha>] [--skip-proxy-check] [--owner-override] [vX.Y.Z]" >&2
  echo "       the version defaults to the one computed from the PR titles since the last release (scripts/semver-next.sh)" >&2
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1; shift ;;
    --owner-override) OWNER_OVERRIDE=1; shift ;;
    --skip-proxy-check) SKIP_PROXY_CHECK=1; shift ;;
    --repo)    [ $# -ge 2 ] || usage; REPO_ROOT="$2"; shift 2 ;;
    --branch)  [ $# -ge 2 ] || usage; BRANCH="$2"; shift 2 ;;
    --commit)  [ $# -ge 2 ] || usage; COMMIT="$2"; shift 2 ;;
    -h|--help) usage ;;
    -*)        echo "error: unknown flag $1" >&2; usage ;;
    *)
      [ -z "$VERSION" ] || usage
      VERSION="$1"; shift ;;
  esac
done

# ── 1. Version shape ────────────────────────────────────────────────
# Canonical semver with optional prerelease. Reject the tag-prefixed forms
# early — maintainers habitually paste `pkg/v1.2.3` or `v1.2.3+meta` back in.
# No version at all means NEXT_VERSION's (step 2b).
if [ -n "$VERSION" ] && ! echo "$VERSION" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
  echo "error: version must look like vX.Y.Z (got: $VERSION)" >&2
  echo "hint: pass the bare version, with the leading v and no build metadata." >&2
  exit 1
fi
RELEASE_TAG="$VERSION"

# ── 2. Repo / module layout ─────────────────────────────────────────
if [ -z "$REPO_ROOT" ]; then
  REPO_ROOT="$(git rev-parse --show-toplevel)"
fi
cd "$REPO_ROOT"

# The GitHub repository behind origin, if it is one: it is asked for the full
# CI verdict of a commit (step 2a, step 6) and receives the bookkeeping pull
# request and the GitHub release. Local fixture remotes have no GitHub CI.
RELEASE_ORIGIN="$(git config --get remote.origin.url 2>/dev/null || true)"
RELEASE_REPO=""
case "$RELEASE_ORIGIN" in
  git@github.com:*) RELEASE_REPO="${RELEASE_ORIGIN#git@github.com:}" ;;
  https://github.com/*) RELEASE_REPO="${RELEASE_ORIGIN#https://github.com/}" ;;
  ssh://git@github.com/*) RELEASE_REPO="${RELEASE_ORIGIN#ssh://git@github.com/}" ;;
esac
RELEASE_REPO="${RELEASE_REPO%.git}"
# check-release-tests.sh reads the main gate's notes (refs/notes/ci-full) from
# origin itself, with this checkout's url.<base>.insteadOf applied: it fetches
# into a scratch repository that does not see this checkout's config.
if [ -n "$RELEASE_REPO" ] && [ -z "${FORGE_RELEASE_GIT_URL:-}" ]; then
  FORGE_RELEASE_GIT_URL="$(git ls-remote --get-url origin)"
  export FORGE_RELEASE_GIT_URL
fi

# ── 2a. The commit to release: green, and already on origin/<branch> ──
# Never the local checkout's HEAD and never a commit this run makes: the tag
# names a commit the merge queue already landed, so nothing here has to push
# to the branch. Without --commit, the newest commit of the branch's
# first-parent history whose main gate passed (check-release-tests.sh reads
# its note on refs/notes/ci-full; the same proof step 6 requires) is released; a local remote has no CI, so its
# tip is.
if ! git fetch -q origin "+refs/heads/$BRANCH:refs/remotes/origin/$BRANCH"; then
  echo "error: cannot fetch $BRANCH from origin; the release names a commit on origin/$BRANCH" >&2
  exit 1
fi
if [ -n "$COMMIT" ]; then
  COMMIT="$(git rev-parse --verify "$COMMIT^{commit}")"
  if ! git merge-base --is-ancestor "$COMMIT" "origin/$BRANCH"; then
    echo "error: --commit $COMMIT is not on origin/$BRANCH" >&2
    exit 1
  fi
elif [ -z "$RELEASE_REPO" ]; then
  COMMIT="$(git rev-parse "origin/$BRANCH")"
  echo "→ local/non-GitHub remote: no hosted CI to ask, so releasing origin/$BRANCH's tip $(git rev-parse --short "$COMMIT")"
else
  GREEN_DEPTH="${FORGE_RELEASE_GREEN_DEPTH:-40}"
  echo "→ finding the newest commit of origin/$BRANCH with green full tests (searching $GREEN_DEPTH)"
  for candidate in $(git rev-list --first-parent --max-count="$GREEN_DEPTH" "origin/$BRANCH"); do
    if bash "$RELEASE_SCRIPT_DIR/check-release-tests.sh" "$RELEASE_REPO" "$candidate" >/dev/null 2>&1; then
      COMMIT="$candidate"
      break
    fi
  done
  if [ -z "$COMMIT" ]; then
    echo "error: none of the newest $GREEN_DEPTH commits of origin/$BRANCH has green full tests, so there is nothing to release" >&2
    echo "hint: wait for forge main's gate to publish a passing note on refs/notes/ci-full (scripts/check-release-tests.sh $RELEASE_REPO <sha> says why a commit is not green)," >&2
    echo "      or pass --commit <sha> for an older green commit." >&2
    exit 1
  fi
  echo "  newest green: $(git log -1 --format='%h %s' "$COMMIT")"
fi

# A private detached worktree at that commit, never `git checkout` here: this
# script is being read by bash as it runs, and checking out another commit
# would swap the file under it mid-run. The caller's checkout is never edited,
# so other agents' work in it cannot be swept into a release; the checkout
# lock below still lives in the caller's git dir, so two runs from one
# checkout (which share its refs/tags/) take turns.
CALLER_ROOT="$REPO_ROOT"
CHECKOUT_LOCK="$(git rev-parse --absolute-git-dir)/release-forge.lock"
RELEASE_WORKTREE_PARENT="$(mktemp -d)"
REPO_ROOT="$RELEASE_WORKTREE_PARENT/forge-$COMMIT"
git worktree add -q --detach "$REPO_ROOT" "$COMMIT"
remove_release_worktree() {
  cd "$CALLER_ROOT" 2>/dev/null || cd /
  git -C "$CALLER_ROOT" worktree remove --force "$REPO_ROOT" >/dev/null 2>&1 || true
  # Step 4b's checkout of origin/<branch>, if a signal cut that step short.
  [ -z "${ROLLOUT_TREE:-}" ] || git -C "$CALLER_ROOT" worktree remove --force "$ROLLOUT_TREE" >/dev/null 2>&1 || true
  rm -rf "$RELEASE_WORKTREE_PARENT"
}
# Replaced by restore_tree (step 7), which ends by calling this.
trap remove_release_worktree EXIT
cd "$REPO_ROOT"
echo "→ releasing $COMMIT in $REPO_ROOT (origin/$BRANCH is $(git rev-parse --short "origin/$BRANCH"))"


if [ ! -f go.mod ]; then
  echo "error: $REPO_ROOT/go.mod not found — not a forge repo checkout?" >&2
  exit 1
fi

# Derive the module path rather than hardcoding it. forge is ONE module: pkg/
# is a directory inside it, so there is no submodule relationship to assert
# and no directory-prefixed tag to derive.
ROOT_MODULE="$(awk '/^module /{print $2; exit}' go.mod)"

VERSION_FILES=("VERSION" "internal/buildinfo/VERSION")
for f in "${VERSION_FILES[@]}"; do
  if [ ! -f "$f" ]; then
    echo "error: expected version file $f not found" >&2
    exit 1
  fi
done

if [ ! -f CHANGELOG.md ]; then
  echo "error: expected CHANGELOG.md not found — the release script writes the new version's section into it" >&2
  exit 1
fi

# ── 2b. The release is computed: real semver, majors locked ─────────
# Owner decision, 2026-11-05: forge follows semver at major 1. The version is
# computed by scripts/semver-next.sh from the squash commits (the merged PR
# titles) since the newest final vX.Y.Z tag: any `feat` makes it a minor
# (vX.Y+1.0), anything else a patch (vX.Y.Z+1), and a breaking change
# (`type!:`, a `BREAKING CHANGE:` footer) refuses the release, naming the PR:
# within a major, deprecate and keep the old path.
#
# NEXT_VERSION names the next FEATURE release (the next minor). The lint
# rollout rows, codemods and migration playbooks on main are keyed to it —
# their tests fail a key that is neither shipped nor NEXT_VERSION — and they
# arrive with `feat` PRs, so a release that carries them is the minor
# NEXT_VERSION names. A fix-only patch release leaves NEXT_VERSION alone; a
# final release at or past NEXT_VERSION moves it to the minor after.
#
# An explicit version is accepted when it is the computed one, NEXT_VERSION, or
# a pre-release of either: the release train passes the version it computed,
# having refused a breaking change at its own cut (or the owner overrode it
# there). With no version, a breaking change refuses here. Any other version
# needs --owner-override: only the owner cuts those.
NEXT_FILE="NEXT_VERSION"
if [ ! -f "$NEXT_FILE" ]; then
  echo "error: expected $NEXT_FILE not found — it names the next feature release" >&2
  exit 1
fi
NEXT="$(tr -d '[:space:]' <"$NEXT_FILE")"
if ! echo "$NEXT" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; then
  echo "error: $NEXT_FILE must hold one vX.Y.Z release (got: $NEXT)" >&2
  exit 1
fi
git fetch -q origin 'refs/tags/v*:refs/tags/v*' 2>/dev/null \
  || echo "  note: could not fetch origin's tags; counting from the local ones" >&2
# COMPUTED refuses a breaking change; BUMPED is the same count with the break
# allowed, which an explicit version (the train's, the owner's) is checked against.
# A break the newest release candidate (rc/ tag) already carried was refused or
# overridden at that cut, so it does not refuse again.
# A commit older than a release (a final tag on a later commit) is refused
# whatever version is asked for: it would publish older source as a newer release.
COMPUTED="" COMPUTE_ERR="" COMPUTE_RC=0 BUMPED=""
git fetch -q origin 'refs/tags/rc/*:refs/tags/rc/*' 2>/dev/null || true
SINCE_RC="$(git tag -l 'rc/v*' --sort=-v:refname | head -1)"
COMPUTED="$(bash "$RELEASE_SCRIPT_DIR/semver-next.sh" --repo . --head "$COMMIT" ${SINCE_RC:+--breaking-since "refs/tags/$SINCE_RC"} 2>"$RELEASE_WORKTREE_PARENT/semver.err")" || COMPUTE_RC=$?
if [ "$COMPUTE_RC" != 0 ]; then
  COMPUTED=""; COMPUTE_ERR="$(cat "$RELEASE_WORKTREE_PARENT/semver.err")"
fi
if [ "$COMPUTE_RC" = 4 ] && [ -n "$VERSION" ] && [ "$OWNER_OVERRIDE" != 1 ]; then
  echo "error: a release of a later commit than $COMMIT already exists; $VERSION would publish older source as a newer release:" >&2
  printf '%s\n' "$COMPUTE_ERR" >&2
  exit 1
fi
BUMPED="$(bash "$RELEASE_SCRIPT_DIR/semver-next.sh" --repo . --head "$COMMIT" --allow-breaking 2>/dev/null || true)"
if [ -z "$VERSION" ]; then
  if [ -z "$COMPUTED" ]; then
    echo "error: cannot compute the release version:" >&2
    printf '%s\n' "$COMPUTE_ERR" >&2
    echo "hint: the owner may cut an explicit version: $0 --owner-override vX.Y.Z" >&2
    exit 1
  fi
  VERSION="$COMPUTED"
  echo "→ releasing $VERSION (computed from the PR titles since $(git tag -l 'v*' --merged "$COMMIT" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -1))"
elif [ "${VERSION%%-*}" = "$BUMPED" ] || [ "${VERSION%%-*}" = "$NEXT" ]; then
  [ -z "$COMPUTE_ERR" ] || { echo "  note: releasing the version the caller chose over a refusal it already judged:" >&2; printf '%s\n' "$COMPUTE_ERR" >&2; }
elif [ "$OWNER_OVERRIDE" = 1 ]; then
  echo "→ releasing $VERSION by the owner's --owner-override (computed: ${COMPUTED:-refused}; $NEXT_FILE: $NEXT)"
else
  echo "error: $VERSION is not the next release: the PR titles compute ${BUMPED:-no version} and $NEXT_FILE names $NEXT." >&2
  [ -z "$COMPUTE_ERR" ] || printf '%s\n' "$COMPUTE_ERR" >&2
  echo "hint: omit the version to cut the computed one; only the owner cuts another (--owner-override)." >&2
  exit 1
fi
# A release past NEXT_VERSION would ship the lint rollout rows, codemods and
# playbooks keyed to NEXT_VERSION under a later version than they name, and a
# rule's grace period (gates_from, the release after NEXT_VERSION) would be
# spent before any consumer could pin it. Move NEXT_VERSION, and those keys, in
# a pull request first.
if [ "$OWNER_OVERRIDE" != 1 ] && [ "$(printf '%s\n%s\n' "${VERSION%%-*}" "$NEXT" | sort -V | tail -1)" != "$NEXT" ]; then
  echo "error: $VERSION is past $NEXT_FILE ($NEXT): the unreleased lint rollout rows, codemods and migration playbooks keyed to $NEXT would ship under $VERSION." >&2
  echo "hint: move $NEXT_FILE (and the keys its tests check) to ${VERSION%%-*} in a pull request first." >&2
  exit 1
fi
RELEASE_TAG="$VERSION"
NEXT_AFTER="$NEXT"
case "$VERSION" in
  *-*) ;; # a pre-release: the final release is still next
  *) if [ "$(printf '%s\n%s\n' "$VERSION" "$NEXT" | sort -V | tail -1)" = "$VERSION" ]; then
       IFS=. read -r rel_major rel_minor _ <<<"${VERSION#v}"
       NEXT_AFTER="v$rel_major.$((rel_minor + 1)).0"
     fi ;;
esac

# ── 3. Clean tree ───────────────────────────────────────────────────
# The release worktree step 2a just made, which nothing else writes: a dirty
# one means something is wrong with this run, not with the caller's checkout
# (whose uncommitted work the release never sees).
if [ -n "$(git status --porcelain)" ]; then
  echo "error: working tree is not clean; commit or set aside your changes before releasing" >&2
  git status --short >&2
  exit 1
fi
START_HEAD="$(git rev-parse HEAD)"

# ── 4. The tag may not already exist ────────────────────────────────
if git rev-parse -q --verify "refs/tags/$RELEASE_TAG" >/dev/null; then
  echo "error: tag $RELEASE_TAG already exists (versions are immutable; bump instead)" >&2
  exit 1
fi

# ── 4b. Every lint rollout row names a release that carries its rule ─
# A rule's row (internal/cli/lint/lint_rollout_table.go) names the release
# that ships it; the rule warns through that release and gates from the
# next. A row that says nextRelease cannot name the wrong one: step 7 records
# which release shipped it. A row with a version can, in two ways a tagless
# clone (the merge queue's) cannot see (forge#3156's known gap):
#   - between a release's tag and its bookkeeping PR, NEXT_VERSION still
#     names the release just tagged, so a rule merged then is keyed to it;
#   - this cut tags main's newest GREEN commit (step 2a), so a rule keyed to
#     NEXT_VERSION that merged after that commit misses the tag it names.
# Either way the rule first ships a release later than its row says, with its
# warning window already spent: it gates on arrival. So before anything is
# tagged, TestReleaseCutCarriesItsRolloutRows judges the rows, with the tags
# step 2b fetched: every row naming this release must be carried by $COMMIT,
# every row naming an earlier one by its tag, and (a final release) every
# rule $COMMIT carries that the release before it ($CUT_BASE) does not must
# warn through this one.
#
# It judges TWO tables. origin/<branch>'s, the rows main declares, so a row
# keyed wrong on main is re-keyed before the release it names; and $COMMIT's
# own, the rows this release ships, which its binary enforces. Judging only
# main's let v1.34.0 gate kubernetes-inventory-dead-declaration on arrival:
# #3636 had re-keyed main's row, but the tagged commit predated it and still
# keyed the rule to v1.33.0. A commit with a rollout table and no test to
# judge it with is refused. The owner may cut over a finding
# (--owner-override) and re-key the rows after.
# FORGE_RELEASE_ROLLOUT_CHECK replaces the go test (the script's tests); it
# runs once per table, in that table's checkout.
ROLLOUT_TEST="TestReleaseCutCarriesItsRolloutRows"
ROLLOUT_LOG="$RELEASE_WORKTREE_PARENT/rollout-rows.log"
ROLLOUT_TREE="$RELEASE_WORKTREE_PARENT/rollout-rows"
CUT_BASE="$(git tag -l 'v*' --merged "$COMMIT" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -1 || true)"
# rollout_rows_judge DIR: the check in DIR, a checkout of the table judged,
# its output appended to the log.
rollout_rows_judge() {
  if [ -n "${FORGE_RELEASE_ROLLOUT_CHECK:-}" ]; then
    (cd "$1" && FORGE_RELEASE_CUT="$VERSION" FORGE_RELEASE_CUT_COMMIT="$COMMIT" FORGE_RELEASE_CUT_BASE="$CUT_BASE" \
      bash -c "$FORGE_RELEASE_ROLLOUT_CHECK") >>"$ROLLOUT_LOG" 2>&1
    return
  fi
  local rc=0
  (cd "$1" && FORGE_RELEASE_CUT="$VERSION" FORGE_RELEASE_CUT_COMMIT="$COMMIT" FORGE_RELEASE_CUT_BASE="$CUT_BASE" \
    go test -count=1 -run "^$ROLLOUT_TEST\$" -v ./internal/cli/lint/) >>"$ROLLOUT_LOG" 2>&1 || rc=$?
  # A test that never ran (filtered out, skipped) proves nothing.
  if [ "$rc" = 0 ] && ! grep -q -- "--- PASS: $ROLLOUT_TEST " "$ROLLOUT_LOG"; then
    echo "$ROLLOUT_TEST did not run to a pass" >>"$ROLLOUT_LOG"
    rc=1
  fi
  return "$rc"
}
# rollout_rows_check REV LABEL: judge REV's table; the log holds this run alone.
rollout_rows_check() {
  local rev="$1" label="$2" rc=0
  echo "judging $label ($rev)" >"$ROLLOUT_LOG"
  if [ -z "${FORGE_RELEASE_ROLLOUT_CHECK:-}" ]; then
    if ! git cat-file -e "$rev:internal/cli/lint/lint_rollout_table.go" 2>/dev/null; then
      echo "no lint rollout table on $rev: no row to judge" >>"$ROLLOUT_LOG"
      return 0
    fi
    if ! git grep -q "^func $ROLLOUT_TEST(" "$rev" -- internal/cli/lint >/dev/null 2>&1; then
      echo "$rev has a lint rollout table but no $ROLLOUT_TEST to judge its rows with" >>"$ROLLOUT_LOG"
      return 1
    fi
  fi
  # $COMMIT is this run's own worktree (clean, step 3); any other rev gets a
  # checkout of its own.
  if [ "$(git rev-parse "$rev^{commit}")" = "$COMMIT" ] && [ "$(git rev-parse HEAD)" = "$COMMIT" ]; then
    rollout_rows_judge "$REPO_ROOT" || rc=$?
    return "$rc"
  fi
  git worktree add -q --detach "$ROLLOUT_TREE" "$rev" >>"$ROLLOUT_LOG" 2>&1 || return 1
  rollout_rows_judge "$ROLLOUT_TREE" || rc=$?
  git worktree remove --force "$ROLLOUT_TREE" >/dev/null 2>&1 || true
  return "$rc"
}
# One table when origin/<branch> is the commit cut.
ROLLOUT_SIDES=("$COMMIT:the rows $VERSION ships")
[ "$(git rev-parse "origin/$BRANCH")" = "$COMMIT" ] || ROLLOUT_SIDES=("origin/$BRANCH:the rows origin/$BRANCH declares" "${ROLLOUT_SIDES[@]}")
for rollout_side in "${ROLLOUT_SIDES[@]}"; do
  rollout_rev="${rollout_side%%:*}" rollout_label="${rollout_side#*:}"
  echo "→ checking $rollout_label: every lint rollout row names a release that carries its rule${CUT_BASE:+, and none gates a rule new since $CUT_BASE on arrival}"
  if rollout_rows_check "$rollout_rev" "$rollout_label"; then
    echo "  every row this cut can judge names a release that carries its rule"
    continue
  fi
  if grep -q -- "--- FAIL: $ROLLOUT_TEST " "$ROLLOUT_LOG" && grep -qE "lint_rollout_test\.go:[0-9]+: " "$ROLLOUT_LOG"; then
    echo "error: $rollout_label name a release that does not carry their rule, or gate a rule on arrival; cutting $VERSION at $(git rev-parse --short "$COMMIT") would ship them gated on arrival:" >&2
    grep -E "lint_rollout_test\.go:[0-9]+: " "$ROLLOUT_LOG" | sed 's/^ *lint_rollout_test\.go:[0-9]*: /  /' >&2
  else
    echo "error: cannot prove $rollout_label name a release that carries their rule; the end of $ROLLOUT_TEST's run:" >&2
    tail -n 20 "$ROLLOUT_LOG" >&2
  fi
  if [ "$OWNER_OVERRIDE" = 1 ]; then
    echo "  continuing by the owner's --owner-override: re-key these rows to $NEXT_AFTER once this release's bookkeeping lands" >&2
  else
    echo "hint: cut a commit that carries the rules and their rows (once its full CI is green, or --commit <sha>), or key the rows nextRelease in a pull request first" >&2
    exit 1
  fi
done

# ── 5. The version must not already be PUBLISHED at another commit ──
# proxy.golang.org is IMMUTABLE. Once it has served a version, that content is
# permanent: deleting the tag and re-cutting it at a different commit does
# NOT change what the proxy serves, and there is no way to correct it. The
# version is burned forever.
#
# This really happened. pkg/v0.1.12 was tagged, published, deleted, and
# re-cut elsewhere; the proxy still serves the first tree, which does not
# compile. The symptom is maddening from inside the repo — `git show <tag>`
# plainly contains your code while every consumer gets the old bytes — so the
# gate belongs HERE, before a tag exists, not in the debugging afterwards.
#
# Step 4 only sees LOCAL tags, and the poisoning case is precisely the one
# where the local tag was deleted. Only the proxy knows.
#
# A network failure must NOT pass this check. "The proxy said 404" and "curl
# could not reach the proxy" are the same empty output and must never be
# conflated, so curl's exit status is inspected before its body: unreachable
# is a hard error, and --skip-proxy-check is the only way past it.
#
# THE QUESTION IS ASKED OF THE PROXY'S CACHE, NOT OF THE PROXY.
# proxy.golang.org caches a 404 for a version nobody has requested yet for up
# to 30 minutes ("if someone requested the version before the tag was pushed, it
# may take up to 30 minutes for the mirror's cache to expire"). This check runs
# BEFORE the tag is pushed, so asking for <version>.info planted exactly that
# negative entry: v1.0.4 was pushed at 17:48Z and `go install ...@v1.0.4` failed
# for everyone while /@v/list already named it. Every release was uninstallable
# for half an hour, by our own hand.
#
# So the .info is requested through /cached-only (proxy.golang.org: "return only
# cached content"): the proxy answers from what it already holds and never
# fetches, so the request plants nothing. And what it holds is exactly the
# question: a version the proxy has ever served is in its cache, immutable, even
# after its tag was deleted upstream — the deleted-and-recut case this gate
# exists for. @v/list is NOT a substitute: it can be stale and need not name a
# version whose tag is gone while its .info is still served, so a version absent
# from it is not proof of anything.
proxy_published_commit() {
  # Echoes the published commit hash, or nothing if the version is unpublished.
  # Exits 1 (with a diagnosis on stderr) if the proxy could not be consulted.
  local module="$1" version="$2" body http_code curl_status hash url
  url="$PROXY_BASE/cached-only/$module/@v/$version.info"
  # -sS keeps the progress meter off but lets curl's own diagnosis reach
  # stderr, which is worth more than the exit code alone when this fails.
  body="$(curl -sS -w '\n%{http_code}' --max-time 30 "$url")" && curl_status=0 || curl_status=$?

  if [ "$curl_status" -ne 0 ]; then
    echo "error: could not reach the Go module proxy to check whether $version is already published" >&2
    echo "       (curl exited $curl_status for $url)" >&2
    echo "hint: this check is NOT optional — publishing over an existing version is" >&2
    echo "      unrecoverable, so a proxy it cannot read is a hard stop. Fix the" >&2
    echo "      network, or pass --skip-proxy-check if you have verified BY HAND" >&2
    echo "      that $version has never been published." >&2
    return 1
  fi

  http_code="$(printf '%s' "$body" | tail -n 1)"
  body="$(printf '%s' "$body" | sed '$d')"

  case "$http_code" in
    404|410)
      # The proxy has never served this version: it is free. (Asked of the
      # cache, so this answer did not plant a 404 for the version.)
      return 0 ;;
    200)
      ;;
    *)
      echo "error: the Go module proxy returned HTTP $http_code for $url" >&2
      echo "       $body" >&2
      echo "hint: this check cannot be answered, and publishing over an existing" >&2
      echo "      version is unrecoverable. Retry, or pass --skip-proxy-check if" >&2
      echo "      you have verified BY HAND that $version has never been published." >&2
      return 1 ;;
  esac

  # Published. Pull Origin.Hash out of the .info JSON without a jq dependency.
  hash="$(printf '%s' "$body" | grep -o '"Hash":"[0-9a-fA-F]*"' | head -n 1 | cut -d'"' -f4)"
  if [ -z "$hash" ]; then
    # Published but the origin commit is unknown, so equality cannot be
    # proven. Refusing is the only safe reading: an unprovable match is a
    # possible overwrite of immutable bytes.
    echo "error: $module@$version is ALREADY PUBLISHED on the module proxy, and the" >&2
    echo "       response carries no origin commit to compare against:" >&2
    echo "       $body" >&2
    echo "hint: proxy.golang.org is immutable — this version can never be corrected." >&2
    echo "      Bump to the next version." >&2
    return 1
  fi
  printf '%s\n' "$hash"
}

if [ "$SKIP_PROXY_CHECK" = "1" ]; then
  echo "→ SKIPPING the immutable-version proxy check (--skip-proxy-check)"
  echo "  you are asserting that $VERSION has NEVER been published. If it has,"
  echo "  this release is permanently broken and cannot be fixed."
else
  echo "→ checking $VERSION is not already published on the module proxy"
  # The commit that will carry the tag: HEAD of the release worktree, the
  # commit step 2a chose. An already-published version can only legitimately
  # match it (a re-run after a successful push); every other match means the
  # tag is about to move, which is the poisoning case.
  TAG_COMMIT="$(git rev-parse HEAD)"
  module="$ROOT_MODULE"
  if ! PUBLISHED_COMMIT="$(proxy_published_commit "$module" "$VERSION")"; then
    exit 1
  fi
  if [ -n "$PUBLISHED_COMMIT" ] && [ "$PUBLISHED_COMMIT" = "$TAG_COMMIT" ]; then
    echo "  $module@$VERSION: already published at $PUBLISHED_COMMIT (this commit) — idempotent"
  elif [ -z "$PUBLISHED_COMMIT" ]; then
    echo "  $module@$VERSION: not published — free to use"
  else
    echo "error: REFUSING TO RELEASE — $VERSION IS ALREADY PUBLISHED AT A DIFFERENT COMMIT." >&2
    echo "" >&2
    echo "  module:            $module" >&2
    echo "  published commit:  $PUBLISHED_COMMIT   (what proxy.golang.org serves today)" >&2
    echo "  commit to be used: $TAG_COMMIT   (what you are about to tag)" >&2
    echo "" >&2
    echo "This is NOT a network problem and NOT a transient error. The proxy answered" >&2
    echo "successfully: $module@$VERSION already exists, built from a different commit." >&2
    echo "" >&2
    echo "proxy.golang.org is IMMUTABLE. The content it has already served for" >&2
    echo "$VERSION is permanent. Deleting the tag and re-cutting it here will NOT" >&2
    echo "change what consumers download — they will keep getting $PUBLISHED_COMMIT" >&2
    echo "forever, and $VERSION can never be corrected by any action you take." >&2
    echo "" >&2
    echo "Release a NEW version instead. Treat $VERSION as burned and skip it." >&2
    exit 1
  fi
fi

# ── 6. Full tests at the exact source commit must be green ──────────
# A fast premerge green is not a release proof. Local fixture remotes have
# no GitHub CI; published GitHub releases fail closed, including dry runs.
# Step 2a already searched with this check; it is asked again here so a
# --commit the caller named is held to the same proof.
if [ -n "$RELEASE_REPO" ]; then
  bash "$RELEASE_SCRIPT_DIR/check-release-tests.sh" "$RELEASE_REPO" "$(git rev-parse HEAD)"
else
  echo "→ local/non-GitHub remote: no hosted full-test proof (not a GitHub publication)"
fi

# ── 7. Edit the release files ───────────────────────────────────────
# Everything below mutates the release worktree, which is removed on exit.
# The files are still backed up and restored on ANY exit that is not a
# completed real release, so the edits never outlive a failed or dry run even
# if the worktree cannot be removed.
#
# Two locks are taken BEFORE anything is backed up or edited, with the cleanup
# that drops them registered first:
#   - the checkout lock (in the caller's git dir, step 2a): one run of this
#     script per checkout at a time, dry runs included. Runs from one checkout
#     share its refs/tags/, where step 9 creates the local tag.
#   - the release lock (release-lock.sh, real runs only): one release of this
#     repository at a time, across machines and pipelines; the release workflow
#     coalesces into a live one.
# Until the backups exist there is nothing to restore: RESTORE_ON_EXIT stays 0,
# so a run refused a lock never touches a file.
BACKUP_DIR="$(mktemp -d)"
RESTORE_ON_EXIT=0
CHANGELOG_FILE="CHANGELOG.md"
NPM_MANIFEST="npm/package.json"
TOUCHED=("${VERSION_FILES[@]}" "$NEXT_FILE" "$CHANGELOG_FILE")
# The lint rules and codemods each release first shipped (internal/releasekey).
KEYS_LEDGER="internal/releasekey/released.txt"
[ -f "$KEYS_LEDGER" ] && TOUCHED+=("$KEYS_LEDGER")
[ -f "$NPM_MANIFEST" ] && TOUCHED+=("$NPM_MANIFEST")
# The MCP registry listing (npm/server.json) names the npm package's version.
MCP_SERVER_JSON="npm/server.json"
[ -f "$MCP_SERVER_JSON" ] && TOUCHED+=("$MCP_SERVER_JSON")
# Gemini's extension metadata follows the same forge/npm release version.
GEMINI_MANIFEST="gemini-extension.json"
[ -f "$GEMINI_MANIFEST" ] && TOUCHED+=("$GEMINI_MANIFEST")
# So do the reliant-forge plugin's manifests (Claude Code, Codex, Cursor): a
# plugin marketplace offers its users a new copy only when the version moves.
PLUGIN_MANIFESTS=(
  "plugins/reliant-forge/.claude-plugin/plugin.json"
  "plugins/reliant-forge/.codex-plugin/plugin.json"
  "plugins/reliant-forge/.cursor-plugin/plugin.json"
)
for f in "${PLUGIN_MANIFESTS[@]}"; do
  [ -f "$f" ] && TOUCHED+=("$f")
done
# The plugin runs the npm package at an exact version (npx
# @reliantlabs/forge@X.Y.Z: Anthropic's directory refuses an unpinned
# launcher), and its skill and README name the same one.
PLUGIN_PINNED=()
if [ -d plugins/reliant-forge ]; then
  while IFS= read -r f; do
    PLUGIN_PINNED+=("$f")
  done < <(grep -rlF '@reliantlabs/forge@' plugins/reliant-forge || true)
fi
TOUCHED+=(${PLUGIN_PINNED[@]+"${PLUGIN_PINNED[@]}"})
# The web runtime's bookkeeping (step 8c): its manifests' versions and the
# scaffold floor that names it.
WR_MANIFEST="web-runtime/package.json"
WR_LOCK="web-runtime/package-lock.json"
WR_FLOOR_FILE="internal/generator/frontend_webruntime.go"
# The versions npm serves, which the floor must name one of
# (TestWebRuntimeFloorIsAPublishedVersion). Staged whenever the floor exists,
# also when it is missing (this run creates it).
WR_PUBLISHED="internal/generator/webruntime_published_versions.txt"
for f in "$WR_MANIFEST" "$WR_LOCK" "$WR_FLOOR_FILE"; do
  [ -f "$f" ] && TOUCHED+=("$f")
done
[ -f "$WR_FLOOR_FILE" ] && TOUCHED+=("$WR_PUBLISHED")

# The checkout lock is flock(1) on a file in this worktree's git dir: the kernel
# arbitrates it, and drops it when its holder dies, however it dies. There is no
# fallback: a pid-file or mkdir lock must decide when a dead holder's lock may be
# taken over, and two runs that judge the same dead holder can both take it —
# exactly the concurrent edit this lock exists to prevent. So no flock, no
# release (Linux has it in util-linux; macOS: `brew install flock`).
checkout_lock_acquire() {
  if ! command -v flock >/dev/null 2>&1; then
    echo "error: flock(1) is not installed, and this script will not edit a shared checkout without it" >&2
    echo "hint: install it (Linux: util-linux; macOS: brew install flock), then re-run" >&2
    return 1
  fi
  # fd 9 is held for the rest of the run; the lock goes with the process.
  exec 9>>"$CHECKOUT_LOCK"
  flock -n 9 && return 0
  echo "error: another release-forge.sh run is editing this checkout ($CHECKOUT_LOCK); wait for it to finish" >&2
  return 1
}
checkout_lock_release() {
  # Dropped before the EXIT trap ends, not left to the processes this run
  # started that still hold fd 9.
  flock -u 9 2>/dev/null || true
}

restore_tree() {
  if [ "$RESTORE_ON_EXIT" = "1" ]; then
    for f in "${TOUCHED[@]}"; do
      backup="$BACKUP_DIR/$(echo "$f" | tr '/' '_')"
      if [ -f "$backup" ]; then
        cp "$backup" "$f"
      else
        # The file did NOT exist before this run, so restoring means removing
        # it. A repo with no go.sum yet (or a fixture) would otherwise be left
        # with a stray untracked file that the next run's clean-tree gate
        # rejects — a dry run must leave NO trace.
        rm -f "$f"
      fi
    done
  fi
  rm -rf "$BACKUP_DIR" "${CLONE_DIR:-}"
  release_lock_release
  checkout_lock_release
  remove_release_worktree
}
trap restore_tree EXIT

checkout_lock_acquire || exit 1
# Re-judge under the lock what was judged before it: a run that held it until just
# now may have committed (HEAD moved) or tagged.
if [ -n "$(git status --porcelain)" ]; then
  echo "error: working tree is not clean; commit or set aside your changes before releasing" >&2
  git status --short >&2
  exit 1
fi
if [ "$(git rev-parse HEAD)" != "$START_HEAD" ]; then
  echo "error: HEAD moved while this release was validating ($START_HEAD -> $(git rev-parse HEAD)); re-run it" >&2
  exit 1
fi
if git rev-parse -q --verify "refs/tags/$RELEASE_TAG" >/dev/null; then
  echo "error: tag $RELEASE_TAG already exists (another cut made it)" >&2
  exit 1
fi
if [ "$DRY_RUN" != "1" ]; then
  # One release of this repository at a time (see above). Then re-check origin, since
  # a holder that just finished has released the lock and pushed the tag.
  release_lock_acquire "$VERSION" || exit 1
  if git ls-remote --exit-code --tags origin "refs/tags/$RELEASE_TAG" >/dev/null 2>&1; then
    echo "error: $RELEASE_TAG is already on origin (another cut released it)" >&2
    exit 1
  fi
fi

for f in "${TOUCHED[@]}"; do
  [ -f "$f" ] && cp "$f" "$BACKUP_DIR/$(echo "$f" | tr '/' '_')"
done
RESTORE_ON_EXIT=1

echo "→ syncing version files to $VERSION"
for f in "${VERSION_FILES[@]}"; do
  # internal/buildinfo/VERSION is a build-time copy of the root VERSION and
  # must stay BYTE-identical (TestEmbeddedVersionFileMatchesSource enforces
  # it) — an embed directive cannot reach outside its own package directory.
  printf '%s\n' "$VERSION" > "$f"
done
if [ "$NEXT_AFTER" != "$NEXT" ]; then
  echo "→ $NEXT_FILE: $NEXT → $NEXT_AFTER"
  printf '%s\n' "$NEXT_AFTER" > "$NEXT_FILE"
  # This tree is the tagged commit's, so the keys it declares releasekey.Next
  # are the ones $VERSION ships. Recorded here, in the commit that moves
  # NEXT_VERSION (a patch or a pre-release records nothing): a key merged to main after $COMMIT is not in this tree, stays
  # unrecorded, and is the next release's. Before that ledger such a key was
  # stranded on $VERSION, and every later cut was refused (control-plane#2405).
  if [ -f "$KEYS_LEDGER" ]; then
    echo "→ recording the lint rules and codemods $VERSION first ships in $KEYS_LEDGER"
    go run ./internal/tools/releasekeys -version "$VERSION"
  fi
fi

# The npm shim's version IS the forge version it downloads. Only the manifest's
# own top-level "version" line is rewritten (two-space indent), never a
# dependency's.
if [ -f "$NPM_MANIFEST" ]; then
  echo "→ syncing $NPM_MANIFEST to ${VERSION#v}"
  sed -e 's/^  "version": ".*"/  "version": "'"${VERSION#v}"'"/' "$NPM_MANIFEST" >"$BACKUP_DIR/npm-package.json.new"
  if ! grep -q "^  \"version\": \"${VERSION#v}\"" "$BACKUP_DIR/npm-package.json.new"; then
    echo "error: could not set the version in $NPM_MANIFEST (expected a two-space-indented \"version\" line)" >&2
    exit 1
  fi
  cat "$BACKUP_DIR/npm-package.json.new" >"$NPM_MANIFEST"
fi
# The MCP registry listing carries the same version twice: the server's (two
# spaces) and its npm package's (six). Both move with the package.
if [ -f "$MCP_SERVER_JSON" ]; then
  echo "→ syncing $MCP_SERVER_JSON to ${VERSION#v}"
  sed -E 's/^( {2}| {6})"version": ".*"/\1"version": "'"${VERSION#v}"'"/' "$MCP_SERVER_JSON" >"$BACKUP_DIR/mcp-server.json.new"
  if [ "$(grep -c "^ *\"version\": \"${VERSION#v}\"" "$BACKUP_DIR/mcp-server.json.new")" != "2" ]; then
    echo "error: could not set both versions in $MCP_SERVER_JSON (expected a two- and a six-space-indented \"version\" line)" >&2
    exit 1
  fi
  cat "$BACKUP_DIR/mcp-server.json.new" >"$MCP_SERVER_JSON"
fi
# Gemini's top-level version is extension metadata, not an MCP package pin.
if [ -f "$GEMINI_MANIFEST" ]; then
  echo "→ syncing $GEMINI_MANIFEST to ${VERSION#v}"
  sed -e 's/^  "version": ".*"/  "version": "'"${VERSION#v}"'"/' "$GEMINI_MANIFEST" >"$BACKUP_DIR/gemini-extension.json.new"
  if ! grep -q "^  \"version\": \"${VERSION#v}\"" "$BACKUP_DIR/gemini-extension.json.new"; then
    echo "error: could not set the version in $GEMINI_MANIFEST (expected a two-space-indented \"version\" line)" >&2
    exit 1
  fi
  cat "$BACKUP_DIR/gemini-extension.json.new" >"$GEMINI_MANIFEST"
fi
# The plugin manifests' top-level version, the one their marketplaces compare.
for f in "${PLUGIN_MANIFESTS[@]}"; do
  [ -f "$f" ] || continue
  echo "→ syncing $f to ${VERSION#v}"
  sed -e 's/^  "version": ".*"/  "version": "'"${VERSION#v}"'"/' "$f" >"$BACKUP_DIR/plugin.json.new"
  if ! grep -q "^  \"version\": \"${VERSION#v}\"" "$BACKUP_DIR/plugin.json.new"; then
    echo "error: could not set the version in $f (expected a two-space-indented \"version\" line)" >&2
    exit 1
  fi
  cat "$BACKUP_DIR/plugin.json.new" >"$f"
done
# The pin moves only to a version npm will serve: release-npm.yml never
# publishes a prerelease.
case "${VERSION#v}" in
  *-*)
    if [ "${#PLUGIN_PINNED[@]}" -gt 0 ]; then
      echo "→ ${VERSION} is a prerelease, which npm does not get; the plugin keeps its pin"
    fi
    ;;
  *)
    for f in ${PLUGIN_PINNED[@]+"${PLUGIN_PINNED[@]}"}; do
      echo "→ pinning @reliantlabs/forge@${VERSION#v} in $f"
      sed -E 's#@reliantlabs/forge@[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?#@reliantlabs/forge@'"${VERSION#v}"'#g' "$f" >"$BACKUP_DIR/plugin-pin.new"
      if [ "$(grep -oF '@reliantlabs/forge@' "$BACKUP_DIR/plugin-pin.new" | wc -l)" != "$(grep -oF "@reliantlabs/forge@${VERSION#v}" "$BACKUP_DIR/plugin-pin.new" | wc -l)" ]; then
        echo "error: $f runs @reliantlabs/forge at something other than an exact version (e.g. @latest); pin it, the release moves the pin" >&2
        exit 1
      fi
      cat "$BACKUP_DIR/plugin-pin.new" >"$f"
    done
    ;;
esac

# ── 7b. CHANGELOG.md ────────────────────────────────────────────────
# Written only here, from the merged PR titles since the previous tag. The
# previous tag is the nearest v* tag reachable from HEAD (web-runtime/* tags do
# not match); with none, only the Unreleased prose is folded in.
GH_BIN="${FORGE_RELEASE_GH:-gh}"
PREV_TAG="$(git describe --tags --abbrev=0 --match 'v[0-9]*' HEAD 2>/dev/null || true)"
RELEASE_DATE="$(date -u +%Y-%m-%d)"
GITHUB_REPO="$RELEASE_REPO"

# git is the source of truth (it works offline); gh only enriches it with the
# PRs labelled `breaking`, which a conventional-commit title cannot always say.
BREAKING_PRS=""
if [ -n "$PREV_TAG" ] && [ -n "$GITHUB_REPO" ] && command -v "$GH_BIN" >/dev/null 2>&1; then
  prev_date="$(git log -1 --format=%cs "$PREV_TAG")"
  if BREAKING_PRS="$("$GH_BIN" pr list --repo "$GITHUB_REPO" --state merged --label breaking \
      --search "merged:>=$prev_date" --limit 200 --json number --jq '.[].number' 2>/dev/null)"; then
    BREAKING_PRS="$(echo "$BREAKING_PRS" | tr '\n' ' ')"
  else
    BREAKING_PRS=""
    echo "  note: could not ask GitHub for \`breaking\` PRs; only commit titles mark breaking changes"
  fi
fi

echo "→ writing CHANGELOG.md: $VERSION from ${PREV_TAG:-<no previous tag>}"
NOTES_DIR="$BACKUP_DIR/notes"
mkdir -p "$NOTES_DIR"
"$(dirname "$0")/changelog-release.sh" \
  --changelog "$CHANGELOG_FILE" --version "$VERSION" --date "$RELEASE_DATE" \
  --prev-tag "$PREV_TAG" --breaking-prs "$BREAKING_PRS" \
  ${GITHUB_REPO:+--repo-url "https://github.com/$GITHUB_REPO"} \
  --generated-out "$NOTES_DIR/generated.md"

# The same prettier the pre-commit hook runs (pinned in .pre-commit-config.yaml,
# held equal to templates.PrettierVersion by TestPrettierVersionIsPinnedEverywhere).
# This is CHANGELOG.md's ONLY formatter: the pre-commit hooks exclude the file,
# because no pull request may edit it to fix what they would report. The whole
# file is formatted, so drift that reached main any other way is fixed here.
format_changelog() {
  if [ -n "${FORGE_RELEASE_PRETTIER:-}" ]; then
    $FORGE_RELEASE_PRETTIER "$CHANGELOG_FILE"
    return
  fi
  # The pin, not scripts/prettier.sh itself: that script drops CHANGELOG.md,
  # as the hook does, and this is the one place the file is formatted.
  local pin
  pin="$("$(dirname "$0")/prettier.sh" --version-pin)" || {
    echo "error: no prettier pin found in .pre-commit-config.yaml; cannot format CHANGELOG.md" >&2
    return 1
  }
  npx --yes "prettier@$pin" --write --ignore-unknown "$CHANGELOG_FILE" >/dev/null
}
echo "→ formatting CHANGELOG.md with prettier"
format_changelog

# The release notes are the new section, extracted back out of the formatted
# file. GitHub caps a release body at 125000 characters; a section that folds a
# long-lived Unreleased in can exceed it, and then the notes are the generated
# bullets alone with a pointer to the full section.
awk -v ver="$VERSION" '
  /^```/ { fence = !fence }
  !fence && index($0, "## [" ver "]") == 1 { on = 1; next }
  on && !fence && /^## / { exit }
  on { print }
' "$CHANGELOG_FILE" > "$NOTES_DIR/section.md"
NOTES_FILE="$NOTES_DIR/section.md"
if [ "$(wc -c < "$NOTES_FILE")" -gt 120000 ]; then
  {
    cat "$NOTES_DIR/generated.md"
    printf '\nThe full release section, including notes carried over from before this release, is in [CHANGELOG.md](https://github.com/%s/blob/%s/CHANGELOG.md).\n' "${GITHUB_REPO:-reliant-labs/forge}" "$VERSION"
  } > "$NOTES_DIR/short.md"
  NOTES_FILE="$NOTES_DIR/short.md"
  echo "  release notes exceed GitHub's limit; the GitHub release will carry the generated bullets only"
fi

# ── 8. The module still builds ──────────────────────────────────────
# There is no submodule require to resolve any more, and therefore no go.sum
# trap: forge is one module, so a consumer's `go mod download` needs hashes
# for forge's own DEPENDENCIES, which are already in go.sum from ordinary
# development. The elaborate local-bare-clone dance this script used to
# perform existed solely to record hashes for a forge/pkg tag that was not
# pushed yet.
echo "→ building the module"
go build ./...

# ── 8b. Release archives ────────────────────────────────────────────
# Built before the bookkeeping commit exists, so a build failure leaves no
# commit or tag behind. The stamped commit is the tagged one (HEAD here); the
# bookkeeping commit changes only VERSION, NEXT_VERSION, npm/package.json,
# npm/server.json, gemini-extension.json, the plugins/reliant-forge manifests and
# CHANGELOG.md, so the compiled source
# is the tagged source.
ASSETS_DIR="$BACKUP_DIR/assets"
echo "→ building release archives"
FORGE_RELEASE_COMMIT="$(git rev-parse HEAD)" "$RELEASE_SCRIPT_DIR/build-release-assets.sh" "$VERSION" "$ASSETS_DIR"
ASSET_FILES=("$ASSETS_DIR"/forge_*.tar.gz "$ASSETS_DIR/checksums.txt")

# ── 8c. The web runtime ships first ─────────────────────────────────
# After every forge check has passed and before the forge tag exists: a runtime
# that cannot be published stops the release with nothing of forge's pushed.
# The publish itself is the tag web-runtime/vX.Y.Z (its workflow publishes to
# npm); release-web-runtime.sh waits until npm serves it. A dry run validates
# the package and publishes nothing. At a release the train cut, the cut
# already published it and this is a check that npm serves it.
WEB_RUNTIME_VERSION=""
WEB_RUNTIME_SUMMARY="no web-runtime/ package"
if [ -f "$WR_MANIFEST" ]; then
  echo "→ @reliantlabs/forge-web-runtime for $COMMIT"
  WR_ARGS=(--repo "$CALLER_ROOT" --branch "$BRANCH" --commit "$COMMIT")
  [ "$DRY_RUN" = "1" ] && WR_ARGS+=(--dry-run)
  WR_JSON=""
  if ! WR_JSON="$(bash "$RELEASE_SCRIPT_DIR/release-web-runtime.sh" "${WR_ARGS[@]}" | tail -n 1)"; then
    echo "error: forge $VERSION is NOT released: @reliantlabs/forge-web-runtime could not be published for $COMMIT (above)." >&2
    echo "       Nothing of forge's was tagged or pushed. Fix the runtime's publish, then re-run this release." >&2
    echo "       $WR_JSON" >&2
    exit 1
  fi
  wr_field() { printf '%s' "$WR_JSON" | grep -o "\"$1\":\"[^\"]*\"" | head -n 1 | cut -d'"' -f4; }
  WEB_RUNTIME_VERSION="$(wr_field version)"
  if [ -z "$WEB_RUNTIME_VERSION" ]; then
    echo "error: release-web-runtime.sh reported no version: $WR_JSON" >&2
    exit 1
  fi
  WEB_RUNTIME_SUMMARY="@reliantlabs/forge-web-runtime $WEB_RUNTIME_VERSION ($(wr_field state): $(wr_field detail))"
  # The bookkeeping: the manifests name the published version, and the
  # scaffold floor rises to it, so forge never scaffolds a range npm lacks.
  if [ "$(sed -n 's/^  "version": "\([^"]*\)".*/\1/p' "$WR_MANIFEST" | head -n 1)" != "$WEB_RUNTIME_VERSION" ]; then
    echo "→ syncing web-runtime to $WEB_RUNTIME_VERSION"
    # Only the top-level "version" is two-space indented (prettier's layout).
    sed -i.bak -e 's/^  "version": "[^"]*"/  "version": "'"$WEB_RUNTIME_VERSION"'"/' "$WR_MANIFEST" && rm -f "$WR_MANIFEST.bak"
    if [ -f "$WR_LOCK" ]; then
      # The lock's own version and its root package's (the first inside "": {).
      awk -v v="$WEB_RUNTIME_VERSION" '
        !top && /^  "version": "/ { sub(/"version": "[^"]*"/, "\"version\": \"" v "\""); top = 1 }
        /^    "": \{/ { inroot = 1 }
        inroot && !rootv && /^      "version": "/ { sub(/"version": "[^"]*"/, "\"version\": \"" v "\""); rootv = 1 }
        inroot && /^    \}/ { inroot = 0 }
        { print }' "$WR_LOCK" >"$BACKUP_DIR/wr-lock.new" && cat "$BACKUP_DIR/wr-lock.new" >"$WR_LOCK"
    fi
  fi
  # The floor is synced on its own, not only when the manifest moved: a
  # breaking runtime change declares its version in package.json ahead of npm
  # while the floor stays on the newest published version, so when the release
  # publishes exactly that declared version the manifest already matches and
  # only the floor is behind. Idempotent when the floor already names it.
  if [ -f "$WR_FLOOR_FILE" ] && ! grep -q "^const webRuntimePublishedRange = \"^$WEB_RUNTIME_VERSION\"" "$WR_FLOOR_FILE"; then
    echo "→ raising the scaffold floor to ^$WEB_RUNTIME_VERSION"
    sed -i.bak -e 's/^const webRuntimePublishedRange = ".*"/const webRuntimePublishedRange = "^'"$WEB_RUNTIME_VERSION"'"/' "$WR_FLOOR_FILE" && rm -f "$WR_FLOOR_FILE.bak"
    grep -q "^const webRuntimePublishedRange = \"^$WEB_RUNTIME_VERSION\"" "$WR_FLOOR_FILE" || {
      echo "error: could not set webRuntimePublishedRange in $WR_FLOOR_FILE to ^$WEB_RUNTIME_VERSION" >&2
      exit 1
    }
  fi
  # Record the version as published, beside the floor that now names it, on
  # every release (idempotent): the list is how a -short test knows what npm
  # serves. Comments stay on top; the versions are kept `sort -V -u`.
  if [ -f "$WR_FLOOR_FILE" ]; then
    if ! grep -qx "$(printf '%s' "$WEB_RUNTIME_VERSION" | sed 's/\./\\./g')" "$WR_PUBLISHED" 2>/dev/null; then
      echo "→ recording $WEB_RUNTIME_VERSION in $WR_PUBLISHED"
      if ! {
        if [ -f "$WR_PUBLISHED" ]; then
          grep '^#' "$WR_PUBLISHED" || true
        else
          echo "# Every @reliantlabs/forge-web-runtime version npm serves, one per line, in"
          echo "# semver order. WRITTEN BY THE RELEASE, NEVER BY HAND (scripts/release-forge.sh)."
        fi
        { [ -f "$WR_PUBLISHED" ] && grep -v '^#' "$WR_PUBLISHED" | sed '/^[[:space:]]*$/d'; echo "$WEB_RUNTIME_VERSION"; } | sort -V -u
      } >"$BACKUP_DIR/wr-published.new" || ! cat "$BACKUP_DIR/wr-published.new" >"$WR_PUBLISHED"; then
        echo "error: could not record $WEB_RUNTIME_VERSION in $WR_PUBLISHED" >&2
        exit 1
      fi
    fi
    grep -qx "$(printf '%s' "$WEB_RUNTIME_VERSION" | sed 's/\./\\./g')" "$WR_PUBLISHED" || {
      echo "error: $WR_PUBLISHED does not list $WEB_RUNTIME_VERSION after recording it" >&2
      exit 1
    }
  fi
fi

# ── 8d. An SBOM per archive ─────────────────────────────────────────
# Every archive ships beside <archive>.cdx.json: a CycloneDX SBOM of the
# binary inside it, generated by `forge vuln sbom --file`, the generator a
# `forge env build --release` cut uses for a host binary (forge's pinned, sha256-verified
# syft, the pinned CycloneDX version, the archive's name in place of this
# machine's path). The forge that runs it is this release's own, for this host,
# taken from the archives just built, so the command exists whatever forge the
# release machine has installed; FORGE_RELEASE_SBOM_FORGE names another (the
# tests' fake). It runs outside the checkout, so no forge.yaml pin hands it
# off, and with telemetry off.
#
# WARN-FIRST, like an SBOM at any forge cut: an archive with no SBOM is
# published without one, and the run says which and why. checksums.txt keeps
# listing the archives alone, which release-attest.yml and every installer
# check against. A dry run generates nothing: rc-train dry-runs every release
# before it cuts it, and the SBOMs would be thrown away.
SBOM_DIR="$BACKUP_DIR/sbom"
SBOM_FILES=()
SBOM_FORGE="${FORGE_RELEASE_SBOM_FORGE:-}"
SBOM_FAILED=()
# release_forge_tool <args>: the SBOM forge, in $SBOM_DIR, telemetry off.
release_forge_tool() {
  (cd "$SBOM_DIR" && DO_NOT_TRACK=1 FORGE_TELEMETRY=off "$SBOM_FORGE" "$@")
}
# archive_bin <archive>: the binary inside it, extracted under $SBOM_DIR/bin.
archive_bin() {
  local archive="$1" name bin=forge dir
  name="$(basename "$archive" .tar.gz)"
  case "$name" in *_windows_*) bin=forge.exe ;; esac
  dir="$SBOM_DIR/bin/$name"
  mkdir -p "$dir" && tar -xzf "$archive" -C "$dir" "$bin" && echo "$dir/$bin"
}
if [ "$DRY_RUN" != "1" ]; then
  mkdir -p "$SBOM_DIR"
  echo "→ generating an SBOM per archive"
  host_archive="forge_$(go env GOOS)_$(go env GOARCH).tar.gz"
  sbom_assets=()
  sbom_bins=()
  for archive in "$ASSETS_DIR"/forge_*.tar.gz; do
    asset="$(basename "$archive")"
    if ! bin="$(archive_bin "$archive")"; then
      SBOM_FAILED+=("$asset (could not extract its binary)")
      continue
    fi
    sbom_assets+=("$asset")
    sbom_bins+=("$bin")
    if [ "$asset" = "$host_archive" ] && [ -z "$SBOM_FORGE" ]; then
      SBOM_FORGE="$bin"
    fi
  done
  if [ -z "$SBOM_FORGE" ]; then
    SBOM_FAILED+=("any archive (none is $host_archive, a forge this host can run, and FORGE_RELEASE_SBOM_FORGE is unset)")
  elif [ "${#sbom_assets[@]}" -gt 0 ]; then
    for i in "${!sbom_assets[@]}"; do
      asset="${sbom_assets[$i]}"
      if release_forge_tool vuln sbom --file "${sbom_bins[$i]}" --artifact "$asset" --release "$VERSION" \
          >"$SBOM_DIR/$asset.cdx.json" 2>"$SBOM_DIR/$asset.err" && [ -s "$SBOM_DIR/$asset.cdx.json" ]; then
        mv "$SBOM_DIR/$asset.cdx.json" "$ASSETS_DIR/$asset.cdx.json"
        SBOM_FILES+=("$ASSETS_DIR/$asset.cdx.json")
        echo "  $asset.cdx.json"
      else
        SBOM_FAILED+=("$asset: $(tail -n 1 "$SBOM_DIR/$asset.err" 2>/dev/null || true)")
      fi
    done
  fi
  for f in "${SBOM_FAILED[@]+"${SBOM_FAILED[@]}"}"; do
    echo "⚠️  no SBOM for $f; the release ships without it" >&2
  done
  ASSET_FILES+=("${SBOM_FILES[@]+"${SBOM_FILES[@]}"}")
fi

# ── 9. Commit, tag, push (or describe the plan) ─────────────────────
if [ "$DRY_RUN" = "1" ]; then
  echo ""
  echo "DRY RUN: all validations passed."
  echo "DRY RUN: would stage: ${TOUCHED[*]}"
  echo "DRY RUN: would commit: chore: release $VERSION"
  echo "DRY RUN: CHANGELOG.md section that would be written (first 40 lines):"
  head -n 40 "$NOTES_DIR/section.md" | sed 's/^/DRY RUN:   /'
  if [ -n "$GITHUB_REPO" ]; then
    echo "DRY RUN: would run: gh release create $RELEASE_TAG --repo $GITHUB_REPO --notes-file <that section>"
  else
    echo "DRY RUN: origin is not on github.com; would skip the GitHub release"
  fi
  echo "DRY RUN: would attach: $(for f in "${ASSET_FILES[@]}"; do basename "$f"; done | tr '\n' ' ')"
  echo "DRY RUN: would attach an SBOM per archive (<archive>.cdx.json, from \`forge vuln sbom --file\`) and scan them once; a dry run generates none"
  echo "DRY RUN: web runtime: $WEB_RUNTIME_SUMMARY"
  echo "DRY RUN: would tag $RELEASE_TAG at $COMMIT (already on origin/$BRANCH)"
  echo "DRY RUN: would push:   git push --atomic origin refs/tags/$RELEASE_TAG <bookkeeping commit>:refs/heads/release/$VERSION"
  echo "DRY RUN: would open:   a pull request release/$VERSION -> $BRANCH for pr-review (nothing is pushed to $BRANCH)"
  echo ""
  echo "DRY RUN: removing the release worktree; no commit, tag, push or pull request was created."
  exit 0
fi

# Releases are made by the Reliant bot, whichever machine cuts them (owner,
# 2026-11-03): its identity is set per command, never in git config. A machine
# with no user.name could not tag at all ("Committer identity unknown"), and one
# whose git config names a person released as that person.
RELEASE_GIT_NAME='reliant-labs[bot]'
RELEASE_GIT_EMAIL='186876276+reliant-labs[bot]@users.noreply.github.com'
as_release_bot() {
  GIT_AUTHOR_NAME="$RELEASE_GIT_NAME" GIT_AUTHOR_EMAIL="$RELEASE_GIT_EMAIL" \
    GIT_COMMITTER_NAME="$RELEASE_GIT_NAME" GIT_COMMITTER_EMAIL="$RELEASE_GIT_EMAIL" "$@"
}

# Stage ONLY the files this script edited, by explicit path.
git add -- "${TOUCHED[@]}"
as_release_bot git commit -q -m "chore: release $VERSION

Sync VERSION and internal/buildinfo/VERSION; name $NEXT_AFTER in NEXT_VERSION;
write the $VERSION section of CHANGELOG.md from the PR titles merged since ${PREV_TAG:-the start}.
Web runtime: $WEB_RUNTIME_SUMMARY.

Bookkeeping for $RELEASE_TAG, tagged at $COMMIT."

# The tag names the green commit (step 2a), which is already on origin/$BRANCH;
# the bookkeeping commit on top of it reaches $BRANCH only as a pull request.
RELEASE_SHA="$COMMIT"
BOOKKEEPING_BRANCH="release/$VERSION"
as_release_bot git tag -a "$RELEASE_TAG" -m "forge $VERSION" "$COMMIT"
echo ""
echo "✅ committed the bookkeeping as $(git rev-parse --short HEAD) and tagged $RELEASE_TAG at $(git rev-parse --short "$COMMIT")"
echo ""
echo "→ pushing atomically (tag + $BOOKKEEPING_BRANCH, all-or-nothing; nothing goes to $BRANCH)"
# --atomic keeps the tag from landing without its bookkeeping branch, so a
# re-run never finds half a release.
#
# A refused push deletes the local tag this run just made (step 4 proved it did
# not exist before). Otherwise a cutter that lost a race leaves its own tag
# object under refs/tags/, and every git worktree of a checkout shares that
# namespace. On the release machine a losing v1.0.5 cut left a second v1.0.5 tag
# in the shared forge checkout, so every later `git fetch --tags` there failed
# with "would clobber existing tag" and the next release could not start (forge#1524).
# Publish only while this release provably still holds the lock (release-lock.sh).
if ! release_lock_assert; then
  git tag -d "$RELEASE_TAG" >/dev/null
  exit 1
fi
if ! git push --atomic origin "refs/tags/$RELEASE_TAG" "HEAD:refs/heads/$BOOKKEEPING_BRANCH"; then
  git tag -d "$RELEASE_TAG" >/dev/null
  echo "error: origin refused the push (git's reason is above), so nothing was released; deleted the local tag $RELEASE_TAG" >&2
  # Say which refusal it was. Only an origin that already has the tag means
  # another cut won; anything else is about this push, and reading every
  # refusal as a lost race sends the cutter to fetch a tag that is not there.
  if [ -n "$(git ls-remote --tags origin "refs/tags/$RELEASE_TAG" 2>/dev/null)" ]; then
    echo "       origin already has $RELEASE_TAG: another cut released it. Fetch it; do not re-cut." >&2
  elif [ -n "$(git ls-remote --heads origin "refs/heads/$BOOKKEEPING_BRANCH" 2>/dev/null)" ]; then
    echo "       origin has no $RELEASE_TAG, but already has a branch $BOOKKEEPING_BRANCH (an earlier attempt" >&2
    echo "       at this release?). Delete it if nothing uses it (git push origin :refs/heads/$BOOKKEEPING_BRANCH), then re-run." >&2
  else
    echo "       origin has no $RELEASE_TAG, so no other cut won a race: the push itself was refused" >&2
    echo "       (a ruleset or branch protection, missing permission, or the network). Fix that, then re-run." >&2
  fi
  exit 1
fi
# The bookkeeping commit is pushed; the worktree holding it can go on exit.
RESTORE_ON_EXIT=0

# The PR is opened non-draft and left there: the PR pipeline's pr-review reviews
# its exact head and, on a pass, arms auto-merge with --match-head-commit as the
# Reliant bot. Arming it here, as whoever runs this script, put an unreviewed
# head into the merge queue, where the review-marker check failed it (forge#1570).
if [ -z "$GITHUB_REPO" ]; then
  echo "→ origin is not on github.com; merge $BOOKKEEPING_BRANCH into $BRANCH by hand"
elif "$GH_BIN" pr create --repo "$GITHUB_REPO" --base "$BRANCH" --head "$BOOKKEEPING_BRANCH" \
      --title "chore: release $VERSION" --body "Bookkeeping for $RELEASE_TAG, tagged at $COMMIT."; then
  echo "→ opened the $BOOKKEEPING_BRANCH bookkeeping PR; pr-review reviews it and queues it on a pass"
else
  echo "⚠️  open the $BOOKKEEPING_BRANCH bookkeeping PR into $BRANCH by hand; $RELEASE_TAG is pushed" >&2
fi

echo ""
echo "✅ tagged and pushed $VERSION at $RELEASE_SHA"
echo "   web runtime: $WEB_RUNTIME_SUMMARY"

# ── 9b. The GitHub release ──────────────────────────────────────────
# The tag is pushed and immutable by now, so nothing here can un-release it. A
# failure is reported loudly (and fails the script at the end) with the exact
# command to retry, but it must not stop the proxy wait below.
GH_RELEASE_FAILED=0
if [ -z "$GITHUB_REPO" ]; then
  echo "→ origin is not on github.com; skipping the GitHub release"
elif ! command -v "$GH_BIN" >/dev/null 2>&1; then
  GH_RELEASE_FAILED=1
  echo "⚠️  gh is not installed; create the GitHub release by hand:" >&2
  echo "    gh release create $RELEASE_TAG --repo $GITHUB_REPO --title $RELEASE_TAG --notes-file <section of CHANGELOG.md> <archives from: scripts/build-release-assets.sh $VERSION dist/>" >&2
else
  PRERELEASE_FLAG=()
  case "$VERSION" in *-*) PRERELEASE_FLAG=(--prerelease) ;; esac
  echo "→ creating the GitHub release $RELEASE_TAG"
  if ! "$GH_BIN" release create "$RELEASE_TAG" --repo "$GITHUB_REPO" --verify-tag \
      --title "$RELEASE_TAG" --notes-file "$NOTES_FILE" "${PRERELEASE_FLAG[@]}" "${ASSET_FILES[@]}"; then
    GH_RELEASE_FAILED=1
    echo "⚠️  $RELEASE_TAG is tagged and pushed, but the GitHub release was not created. Retry with:" >&2
    echo "    gh release create $RELEASE_TAG --repo $GITHUB_REPO --verify-tag --title $RELEASE_TAG --notes-file <section of CHANGELOG.md> <archives from: scripts/build-release-assets.sh $VERSION dist/>" >&2
  fi
fi

# ── 9c. Homebrew ────────────────────────────────────────────────────
# The tap's update-forge-formula.yml verifies this release's signature,
# regenerates Formula/forge.rb from its checksums.txt and publishes it (a PR
# needing one approval until the tap has its deploy key). Best effort: the
# release is already out, the tap's 30-minute schedule picks up a lost
# dispatch, and it can be run by hand (docs/releasing.md, "Installers").
case "$VERSION" in
  *-*) ;; # a prerelease is not offered through brew
  *)
    if [ "$GH_RELEASE_FAILED" = "0" ] && [ -n "$GITHUB_REPO" ] && command -v "$GH_BIN" >/dev/null 2>&1; then
      echo "→ asking the Homebrew tap to update Formula/forge.rb"
      if ! "$GH_BIN" api repos/reliant-labs/homebrew-reliant/dispatches \
          -f event_type=forge-release-published -f "client_payload[version]=${VERSION#v}" >/dev/null 2>&1; then
        echo "  note: could not dispatch the tap; run its 'Update forge formula' workflow with version ${VERSION#v}" >&2
      fi
    fi
    ;;
esac

# ── 9d. npm shim ────────────────────────────────────────────────────
# @reliantlabs/forge is published by .github/workflows/release-npm.yml, which
# the `release: published` event of the GitHub release above starts: npm
# trusted publishing (OIDC) only exists inside GitHub Actions, so no machine
# running this script holds an npm credential. A prerelease is never published.
case "$VERSION" in
  *-*) echo "→ $VERSION is a prerelease: the npm shim is not published" ;;
  *)
    if [ -f "$NPM_MANIFEST" ] && [ "$GH_RELEASE_FAILED" = "0" ] && [ -n "$GITHUB_REPO" ]; then
      echo "→ npm: release-npm.yml publishes @reliantlabs/forge ${VERSION#v} from the GitHub release (gh run list --repo $GITHUB_REPO --workflow release-npm.yml)"
    fi
    ;;
esac

# ── 9e. One vulnerability scan, audit only ──────────────────────────
# grype, through `forge vuln scan`, over the directory holding every
# published binary: ONE scan, so the grype database (multi-GiB unpacked, shared
# by the machine, refreshed when it is a day old) is loaded once, not once per
# archive. It runs after the GitHub release is out, so a database download
# never delays it. A summary is printed; nothing here fails or holds the
# release, whatever the scan finds or however it fails: a finding is fixed by
# a later release (`forge vuln patch`), not by withholding this one.
# FORGE_RELEASE_VULN_TIMEOUT bounds it (seconds, default 900) where `timeout`
# exists.
if [ -n "$SBOM_FORGE" ] && [ -d "$SBOM_DIR/bin" ]; then
  echo ""
  echo "→ scanning the published binaries for known vulnerabilities (audit only; never fails the release)"
  VULN_TIMEOUT=()
  if command -v timeout >/dev/null 2>&1; then
    VULN_TIMEOUT=(timeout "${FORGE_RELEASE_VULN_TIMEOUT:-900}")
  fi
  vuln_rc=0
  (cd "$SBOM_DIR" && DO_NOT_TRACK=1 FORGE_TELEMETRY=off "${VULN_TIMEOUT[@]+"${VULN_TIMEOUT[@]}"}" "$SBOM_FORGE" vuln scan "$SBOM_DIR/bin") \
    >"$SBOM_DIR/vuln-scan.txt" 2>&1 || vuln_rc=$?
  head -n 60 "$SBOM_DIR/vuln-scan.txt" | sed 's/^/  /'
  scan_lines="$(wc -l <"$SBOM_DIR/vuln-scan.txt" | tr -d ' ')"
  [ "$scan_lines" -le 60 ] || echo "  … $((scan_lines - 60)) more lines"
  case "$vuln_rc" in
    0) echo "  vulnerability scan: nothing the default vuln_gate would block" ;;
    1) echo "⚠️  vulnerability scan: findings the default vuln_gate would block (above); the release is out regardless — fix them in a later release" >&2 ;;
    124) echo "⚠️  vulnerability scan: timed out after ${FORGE_RELEASE_VULN_TIMEOUT:-900}s; the release is out regardless" >&2 ;;
    *) echo "⚠️  vulnerability scan: could not determine (exit $vuln_rc, above); the release is out regardless" >&2 ;;
  esac
fi

# ── 10. Wait for the proxy to ingest the tag ────────────────────────
# The push above returns as soon as GitHub has the tag. proxy.golang.org has
# not heard of it yet — it discovers versions by polling — and sum.golang.org
# records a hash only after the proxy has fetched the tree. For a window
# measured in MINUTES, `go mod download $ROOT_MODULE@$VERSION` 404s for
# everyone, including our own CI.
#
# That window is why E2E Scaffold went red on every release commit for ~6
# minutes: it scaffolds a project requiring the version just tagged and runs
# `go mod tidy` against a proxy that does not have it. The release was always
# correct; the lane was just asking too early. A lane that is red on every
# release is a lane nobody believes, which is how a genuinely broken tag
# ships unnoticed.
#
# Step 5 used to make the window far longer than ingestion alone: it asked the
# proxy for <version>.info before the tag existed, and proxy.golang.org cached
# that 404 for up to 30 minutes. It now asks the proxy's cache (/cached-only),
# which never fetches and so plants no entry for the new version: what is left
# is ingestion itself (about a minute), and wait-for-go-proxy.sh's default
# window is sized for that.
#
# So the release does not report DONE until the version is actually
# resolvable. Everything downstream — the consumer bump in docs/releasing.md
# steps 2-3, and any CI triggered by the pushed commit — depends on it.
#
# A timeout here does NOT mean the release failed: the tag is pushed and
# immutable either way. The script says so explicitly, because the wrong
# reaction (delete the tag, re-cut it) burns the version permanently.
echo ""
# ONE PROXY, ONE OVERRIDE. The immutable-version check (step 1) and this wait
# ask the same proxy about the same version, so they read the same base:
# FORGE_RELEASE_PROXY_BASE, forwarded as the wait script's own seam unless the
# caller already set that. Two independent defaults meant a run pointed at a
# fixture proxy for step 1 still polled proxy.golang.org here — for a version
# that will never appear there — and sat out the full 600s window.
if GOPROXY_WAIT_BASE="${GOPROXY_WAIT_BASE:-$PROXY_BASE}" \
  "$(dirname "$0")/wait-for-go-proxy.sh" --module "$ROOT_MODULE" --version "$VERSION" --tag-pushed; then
  echo ""
  echo "✅ released $VERSION at $RELEASE_SHA"
  echo ""
  echo "Then propagate the bump to consumers — see docs/releasing.md steps 2-3."
  # The tag, the commit and the module are all out; only the GitHub release
  # page is missing, and the retry command was printed above.
  [ "$GH_RELEASE_FAILED" = "0" ] || exit 1
else
  echo ""
  echo "⚠️  $VERSION is TAGGED AND PUSHED — the release itself succeeded."
  echo "    The module proxy has not ingested it yet. Wait and re-check with:"
  echo "      scripts/wait-for-go-proxy.sh --module $ROOT_MODULE --version $VERSION --tag-pushed"
  echo "    Do NOT re-cut the tag. Hold off on the consumer bump until it resolves."
  exit 1
fi
