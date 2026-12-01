#!/bin/bash

# Phase 2 of a release: tag the commit that ACTUALLY LANDED ON MAIN.
#
# Usage: ./scripts/release-tag.sh [vX.Y.Z] [--commit <sha>] [--dry-run]
#        ./scripts/release-tag.sh vX.Y.Z --commit <RC head> --rc --branch-version   (rc-train)
#
# Run this AFTER the release PR opened by ./scripts/release.sh has merged.
# With no version argument it reads the version from origin/main itself, so
# the common case is a bare `./scripts/release-tag.sh`.
#
# ── WHY THIS IS A SEPARATE COMMAND ──────────────────────────────────────────
#
# release.sh used to cut a `release-*` branch, bump the version there, tag THAT
# commit, and open a PR. main squash-merges (there is not one merge commit in
# its whole history), so the merged commit is a different object than the one
# that was tagged — and the tag stayed behind on the branch forever.
#
# That is not a hypothetical. Every tag from v1.7.8 through v1.7.12 is off
# main; `git describe --tags --abbrev=0 origin/main` still answers v1.7.7.
#
# The consequence that made it urgent: `go get` on main produces a
# pseudo-version derived from the highest tag REACHABLE from the pinned commit
# — v1.7.7 — so pinning main yields `v1.7.8-0.<date>-<sha>`, which sorts BELOW
# the released v1.7.12. Go's minimum-version selection can then silently undo a
# pin that is a content upgrade but a version-number downgrade.
#
# Tagging after the merge is the only option that is correct by construction
# here: tagging the merge commit needs merge commits (main has none), and
# committing straight to main gives up review of the changelog.
#
# ── WHY IT IS NOT A WORKFLOW ON MERGE ───────────────────────────────────────
#
# Because it would not work, and it would fail silently, which is worse than
# not existing. A tag pushed with the automatic GITHUB_TOKEN does NOT trigger
# `on: push: tags` workflows — GitHub suppresses that to prevent recursion. So
# an auto-tagging job would create the tag and neither `Release Electron App`
# nor `Build & Push Image` would ever run: a release with no artifacts, and no
# error anywhere. This repo has no PAT (its secrets are Apple/Azure/R2/GCP
# signing and publishing credentials plus a Homebrew-tap-scoped token), so the
# push has to carry a human credential. That is this script.

set -euo pipefail
# shellcheck source=release-lock.sh
. "$(dirname "${BASH_SOURCE[0]}")/release-lock.sh"
# shellcheck source=rc-shape.sh
. "$(dirname "${BASH_SOURCE[0]}")/rc-shape.sh"

GREEN='\033[0;32m'
YELLOW='\033[0;33m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m'

DRY_RUN=false
REQUESTED_TAG=""
SKIP_RELEASE_GATE=false
REQUESTED_COMMIT=""
# --rc: tag the head of an RC branch (release/vX.Y.Z-rc.N) — main plus the RC train's one
# pin commit — instead of a main commit (control-plane docs/design/gitops-promotion.md).
RC_MODE=false
# --hotfix: with --rc --commit and a version, tag a HOTFIX: control-plane's rc-train hotfix
# lane cut the RC branch from the reliant commit prod runs plus fix PRs and a version bump,
# so its version is the RC head's own, never main's (main declares the next release).
HOTFIX=false
# --branch-version: with --rc --commit and a version, tag the version the RC head carries on
# its own release branch. control-plane's rc-train (cut.reliant_version: branch, the default
# since 2026-12-01) gives each set its own version and commits the version-only bump (the
# version, its notes, the changelog page) onto the set's RC branch, so main never declares
# it first; a bot PR records it on main after the release. The version must be above every
# final tag on origin, so the desktop update feed never goes backwards.
BRANCH_VERSION=false

# newest_final_on_origin: origin's newest final vX.Y.Z tag (empty when it has none), read
# from origin itself, never this clone's tags. Fails when origin cannot be read.
newest_final_on_origin() {
    local refs
    refs=$(git ls-remote --tags --refs origin 'refs/tags/v*') || return 1
    sed -n 's|^[0-9a-f]*[[:space:]]*refs/tags/\(v[0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)$|\1|p' <<< "$refs" | sort -V | tail -1
}
# version_above <vA> <vB>: A is strictly above B (an empty B is below everything).
version_above() {
    [[ -z "$2" ]] || { [[ "$1" != "$2" ]] && [[ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" == "$1" ]]; }
}

while [[ $# -gt 0 ]]; do
    arg="$1"
    shift
    case "$arg" in
        --commit)
            REQUESTED_COMMIT="${1:?--commit needs a commit}"
            shift
            ;;
        --dry-run)
            DRY_RUN=true
            ;;
        --rc)
            RC_MODE=true
            ;;
        --hotfix)
            HOTFIX=true
            ;;
        --branch-version)
            BRANCH_VERSION=true
            ;;
        --skip-release-gate)
            SKIP_RELEASE_GATE=true
            ;;
        v[0-9]*)
            REQUESTED_TAG="$arg"
            ;;
        -h|--help)
            echo "Usage: $0 [vX.Y.Z] [--commit <sha>] [--dry-run] [--skip-release-gate]"
            echo ""
            echo "  vX.Y.Z               Tag this specific version (default: read from origin/main)"
            echo "  --commit <sha>       Tag this main commit instead of the version bump (it must contain the bump)"
            echo "  --dry-run            Print exactly what would happen, create and push nothing"
            echo "  --skip-release-gate  Tag without a green release-gate record (a hotfix; say so in the notes)"
            echo "  --rc                 With --commit: the commit heads an RC branch (release/vX.Y.Z-rc.N): main,"
            echo "                       the train's pin commit, then any fix commits. The version and notes are"
            echo "                       the RC commit's (main must carry the same version); its gate is its"
            echo "                       green release-gate record, else that commit's 'Release gate' job"
            echo "  --hotfix             With --rc --commit and vX.Y.Z: the RC branch is rc-train's hotfix of the"
            echo "                       commit prod runs. The version is the RC head's (its bump and notes are"
            echo "                       on it), not main's, and must be above every final tag it contains; its"
            echo "                       gate is its hotfix gate record (release-gate.sh hotfix), on a green base"
            echo "  --branch-version     With --rc --commit and vX.Y.Z: the RC head carries its own version, which"
            echo "                       rc-train's cut bumped on the release branch (not main's). The version must"
            echo "                       be above every final tag on origin; the head is judged as with --rc"
            exit 0
            ;;
        *)
            echo -e "${RED}Error: unrecognized argument '$arg'${NC}" >&2
            echo "Usage: $0 [vX.Y.Z] [--commit <sha>] [--dry-run] [--skip-release-gate]" >&2
            exit 1
            ;;
    esac
done

if ! git rev-parse --git-dir > /dev/null 2>&1; then
    echo -e "${RED}Error: Not in a git repository${NC}" >&2
    exit 1
fi

# Tagging is the release train's job (control-plane's scripts/release-train.sh);
# a chat labels its PR release:asap. There is no release lock: the tag push
# decides a race between two taggers (the remote refuses a second push of the
# same tag).

# Everything below reasons about origin/main, never the local checkout. A
# local `main` can be stale, ahead, or someone else's in-flight work; the tag
# has to describe what is actually published.
echo -e "${YELLOW}📡 Fetching origin...${NC}"
git fetch origin main --tags --quiet
if [[ "$RC_MODE" == "true" ]]; then
    git fetch origin '+refs/heads/release/*:refs/remotes/origin/release/*' --quiet
fi

if ! git rev-parse --verify --quiet origin/main >/dev/null; then
    echo -e "${RED}Error: origin/main does not exist${NC}" >&2
    exit 1
fi

# ── Which version are we tagging? ───────────────────────────────────────────
#
# Read from origin/main's electron/package.json, NOT from the working tree.
# The working tree can hold an unmerged bump, and tagging a version that main
# does not carry is precisely the failure this script exists to prevent.
VERSION_ON_MAIN=$(git show origin/main:electron/package.json | node -p "JSON.parse(require('fs').readFileSync(0,'utf8')).version")

if [[ -z "$VERSION_ON_MAIN" ]]; then
    echo -e "${RED}Error: could not read a version from origin/main:electron/package.json${NC}" >&2
    exit 1
fi

if [[ "$BRANCH_VERSION" == "true" ]]; then
    if [[ "$RC_MODE" != "true" || -z "$REQUESTED_COMMIT" || -z "$REQUESTED_TAG" ]]; then
        echo -e "${RED}Error: --branch-version needs --rc, --commit <the RC branch head> and the version vX.Y.Z${NC}" >&2
        exit 1
    fi
    # The RC head's own version (checked below), whatever main declares: main records it
    # after the release.
    RELEASE_TAG="$REQUESTED_TAG"
    NEW_VERSION="${RELEASE_TAG#v}"
    # A first look, to refuse early. It can go stale before the tag is pushed (the gate
    # check below takes time, and another tagger may publish a newer release meanwhile), so
    # the same comparison runs again under the release lock, right before the push.
    NEWEST_FINAL=$(git tag -l 'v*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -1 || true)
    if ! version_above "$RELEASE_TAG" "$NEWEST_FINAL"; then
        echo -e "${RED}Error: --branch-version ${RELEASE_TAG} is not above ${NEWEST_FINAL}, the newest release: the update feed never goes backwards${NC}" >&2
        exit 1
    fi
elif [[ "$HOTFIX" == "true" ]]; then
    if [[ "$RC_MODE" != "true" || -z "$REQUESTED_COMMIT" || -z "$REQUESTED_TAG" ]]; then
        echo -e "${RED}Error: --hotfix needs --rc, --commit <the hotfix RC branch head> and the version vX.Y.Z${NC}" >&2
        exit 1
    fi
    # A hotfix's version is the RC head's own (checked below), whatever main declares.
    RELEASE_TAG="$REQUESTED_TAG"
    NEW_VERSION="${RELEASE_TAG#v}"
elif [[ -n "$REQUESTED_TAG" ]]; then
    RELEASE_TAG="$REQUESTED_TAG"
    NEW_VERSION="${RELEASE_TAG#v}"
    if [[ "$NEW_VERSION" != "$VERSION_ON_MAIN" ]]; then
        echo -e "${RED}Error: you asked to tag $RELEASE_TAG, but origin/main carries version $VERSION_ON_MAIN${NC}" >&2
        echo -e "${YELLOW}  The release PR for $RELEASE_TAG has not merged yet, or you meant v${VERSION_ON_MAIN}.${NC}" >&2
        echo -e "${YELLOW}  Tagging a version main does not carry is how a tag ends up describing nothing.${NC}" >&2
        exit 1
    fi
else
    NEW_VERSION="$VERSION_ON_MAIN"
    RELEASE_TAG="v$NEW_VERSION"
fi

echo -e "${BLUE}🏷️  Preparing to tag ${RELEASE_TAG}${NC}"

# ── Has this already been released? ─────────────────────────────────────────
#
# Checked against the REMOTE as well as locally. A tag that exists upstream is
# published — Electron artifacts and the Homebrew cask reference it — and
# moving it is the same class of error as re-cutting a burned Go module
# version. This script will never do that.
if git rev-parse --verify --quiet "refs/tags/$RELEASE_TAG" >/dev/null; then
    EXISTING=$(git rev-parse "refs/tags/$RELEASE_TAG^{commit}")
    echo -e "${RED}Error: tag $RELEASE_TAG already exists locally (at ${EXISTING:0:9})${NC}" >&2
    echo -e "${YELLOW}  Published tags are never moved. If this release needs another build, cut a new version.${NC}" >&2
    exit 1
fi

if git ls-remote --exit-code --tags origin "refs/tags/$RELEASE_TAG" >/dev/null 2>&1; then
    echo -e "${RED}Error: tag $RELEASE_TAG already exists on origin${NC}" >&2
    echo -e "${YELLOW}  Published tags are never moved. If this release needs another build, cut a new version.${NC}" >&2
    exit 1
fi

# ── Which commit gets the tag? ──────────────────────────────────────────────
#
# --rc: the RC branch head the train gated. A set fixed in place carries its own
# version bump and notes as fix commits (the same change reaches main as a PR, which
# is why main must carry the version above), so the head is judged on what IT
# carries: the version, the notes and the RC shape (below). It never contains
# main's bump commit, which squash-merged as a different object.
RC_VERSION_COMMIT=""
if [[ "$RC_MODE" == "true" && -n "$REQUESTED_COMMIT" ]]; then
    RC_VERSION_COMMIT=$(git rev-parse --verify "$REQUESTED_COMMIT^{commit}")
    # A hotfix ships after the release it fixes: above every final tag its commit contains.
    if [[ "$HOTFIX" == "true" ]]; then
        CONTAINED=$(git tag --merged "$RC_VERSION_COMMIT" -l 'v*' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -1 || true)
        if [[ -n "$CONTAINED" && "$(printf '%s\n%s\n' "$CONTAINED" "$RELEASE_TAG" | sort -V | tail -1)" != "$RELEASE_TAG" || "$CONTAINED" == "$RELEASE_TAG" ]]; then
            echo -e "${RED}Error: --hotfix ${RELEASE_TAG} is not above ${CONTAINED}, a release ${RC_VERSION_COMMIT:0:9} already contains${NC}" >&2
            exit 1
        fi
    fi
    if [[ "$(git show "$RC_VERSION_COMMIT:electron/package.json" | node -p "JSON.parse(require('fs').readFileSync(0,'utf8')).version")" != "$NEW_VERSION" ]]; then
        echo -e "${RED}Error: --rc ${RC_VERSION_COMMIT:0:9} does not carry version ${NEW_VERSION} ($([[ "$HOTFIX" == "true" ]] && echo "the hotfix's" || { [[ "$BRANCH_VERSION" == "true" ]] && echo "the one asked for"; } || echo "main's"))${NC}" >&2
        echo -e "${YELLOW}  Put the version bump on the RC branch as a fix commit, as on main.${NC}" >&2
        exit 1
    fi
fi

# Otherwise: the commit on origin/main that INTRODUCED this version, not origin/main's
# tip. Main keeps moving while a release is in flight, and tagging the tip
# would silently sweep whatever merged after the bump into the release.
#
# Walk the commits that touched electron/package.json oldest-first and take
# the first one carrying this version — that is the bump itself.
echo -e "${YELLOW}🔎 Locating the commit on origin/main that set version ${NEW_VERSION}...${NC}"

RELEASE_COMMIT="$RC_VERSION_COMMIT"
[[ -n "$RELEASE_COMMIT" ]] || while read -r candidate; do
    [[ -z "$candidate" ]] && continue
    candidate_version=$(git show "$candidate:electron/package.json" 2>/dev/null \
        | node -p "try{JSON.parse(require('fs').readFileSync(0,'utf8')).version}catch(e){''}" 2>/dev/null || echo "")
    if [[ "$candidate_version" == "$NEW_VERSION" ]]; then
        RELEASE_COMMIT="$candidate"
        break
    fi
done < <(git rev-list --reverse origin/main -- electron/package.json)

if [[ -z "$RELEASE_COMMIT" ]]; then
    echo -e "${RED}Error: no commit on origin/main sets electron/package.json to ${NEW_VERSION}${NC}" >&2
    echo -e "${YELLOW}  Has the release PR merged? Run: gh pr list --state open --search 'release v${NEW_VERSION}'${NC}" >&2
    exit 1
fi

# --commit: tag a later commit of main than the bump (a fix that landed after
# it). It must contain the bump and still carry this version; the guard, the
# release notes and the release gate below then judge it like any other.
if [[ -n "$REQUESTED_COMMIT" && -z "$RC_VERSION_COMMIT" ]]; then
    VERSION_COMMIT="$RELEASE_COMMIT"
    RELEASE_COMMIT=$(git rev-parse --verify "$REQUESTED_COMMIT^{commit}")
    if ! git merge-base --is-ancestor "$VERSION_COMMIT" "$RELEASE_COMMIT"; then
        echo -e "${RED}Error: --commit ${RELEASE_COMMIT:0:9} does not contain the version bump ${VERSION_COMMIT:0:9}${NC}" >&2
        exit 1
    fi
    if [[ "$(git show "$RELEASE_COMMIT:electron/package.json" | node -p "JSON.parse(require('fs').readFileSync(0,'utf8')).version")" != "$NEW_VERSION" ]]; then
        echo -e "${RED}Error: ${RELEASE_COMMIT:0:9} does not carry version ${NEW_VERSION}${NC}" >&2
        exit 1
    fi
fi

# ── THE GUARD ───────────────────────────────────────────────────────────────
#
# The one check that would have caught this five releases ago. It is cheap,
# and it is the difference between a release that can be described by
# `git describe` and one that cannot.
# --rc: the RC train tags the set's reliant commit R' = a main commit plus ONE pin commit
# and any fix commits, pushed or merged from a branch made from the RC branch
# (scripts/rc-shape.sh), kept on origin as the head of
# release/vX.Y.Z-rc.N. It is held to exactly that shape.
RC_BRANCH=""
if [[ "$RC_MODE" == "true" ]]; then
    if [[ -z "$REQUESTED_COMMIT" ]]; then
        echo -e "${RED}Error: --rc needs --commit <the RC branch head>${NC}" >&2
        exit 1
    fi
    RC_BRANCH=$(git ls-remote origin 'refs/heads/release/*' | awk -v s="$RELEASE_COMMIT" '$1 == s {print $2}' \
        | grep -E '^refs/heads/release/v[0-9]+\.[0-9]+\.[0-9]+-rc\.[0-9]+$' | head -1 || true)
fi
if [[ "$HOTFIX" == "true" || "$BRANCH_VERSION" == "true" ]] && [[ -z "$RC_BRANCH" ]]; then
    echo -e "${RED}✖ REFUSING TO TAG: --$([[ "$HOTFIX" == "true" ]] && echo hotfix || echo branch-version) ${RELEASE_COMMIT:0:9} heads no release/vX.Y.Z-rc.N branch on origin${NC}" >&2
    exit 1
fi
if [[ -n "$RC_BRANCH" ]] && ! git merge-base --is-ancestor "$RELEASE_COMMIT" origin/main; then
    if ! rc_shaped "$RELEASE_COMMIT" origin/main; then
        echo -e "${RED}✖ REFUSING TO TAG: ${RELEASE_COMMIT:0:9} heads ${RC_BRANCH#refs/heads/} but is not main + the train's pin commit + fix commits${NC}" >&2
        echo -e "${YELLOW}  ${RC_SHAPE_WHY}${NC}" >&2
        echo -e "${YELLOW}  An RC commit is a main commit, one pin commit (RC-Set: trailer), then fix commits (a merged fix branch must be made from the RC branch).${NC}" >&2
        exit 1
    fi
    echo -e "${YELLOW}ℹ️  ${RELEASE_COMMIT:0:9} heads ${RC_BRANCH#refs/heads/}, cut off origin/main (--rc)${NC}"
elif ! git merge-base --is-ancestor "$RELEASE_COMMIT" origin/main; then
    echo -e "${RED}✖ REFUSING TO TAG: ${RELEASE_COMMIT:0:9} is not an ancestor of origin/main${NC}" >&2
    echo -e "${YELLOW}  A tag off the trunk breaks git describe, changelog-from-tags, and Go pseudo-versions.${NC}" >&2
    exit 1
fi

# main's go.mod replaces the Go SDK with ./sdk/go (reliant#2824), and `go install …@<tag>`
# refuses a module whose go.mod has a replace. The train's pin commit drops it
# (scripts/sdk-release-pin.sh). A tag of a commit that still carries it is a public
# release Go cannot install (docs/cli/scripting.mdx), so it is refused in every mode,
# --skip-release-gate included: an RC head was cut by a train that does not drop it, and
# a main commit always carries it, so the manual path must name (--commit) a release
# commit whose go.mod requires the SDK by version.
if git show "$RELEASE_COMMIT:go.mod" 2>/dev/null \
    | grep -Eq '^[[:space:]]*(replace[[:space:]]+)?github\.com/reliant-labs/reliant/sdk/go([[:space:]]+v[^[:space:]]+)?[[:space:]]+=>'; then
    echo -e "${RED}✖ REFUSING TO TAG: ${RELEASE_COMMIT:0:9}'s go.mod replaces github.com/reliant-labs/reliant/sdk/go${NC}" >&2
    echo -e "${YELLOW}  \`go install github.com/reliant-labs/reliant/...@${RELEASE_TAG}\` refuses a module with a replace. A release commit requires the SDK by version (scripts/sdk-release-pin.sh): the RC train's pin commit drops the replace (control-plane#2926); tag that RC head with --rc --commit <sha>.${NC}" >&2
    exit 1
fi

# The changelog for a stable release must be on main too — the tag and the
# release notes describing it should be the same commit, not two states of the
# repo that happen to both exist.
if [[ ! "$NEW_VERSION" =~ -rc ]]; then
    if ! git cat-file -e "$RELEASE_COMMIT:docs/data/releases/${RELEASE_TAG}.yaml" 2>/dev/null; then
        echo -e "${RED}Error: docs/data/releases/${RELEASE_TAG}.yaml is not present at ${RELEASE_COMMIT:0:9}${NC}" >&2
        echo -e "${YELLOW}  The release notes did not land with the version bump.${NC}" >&2
        exit 1
    fi
fi

# ── THE RELEASE GATE ────────────────────────────────────────────────────────
#
# A merge runs only what its diff can affect (scripts/merge-gate.sh), so main
# is judged in pieces. The other half of that bargain: the WHOLE suite must
# have passed on the commit a release is cut from (scripts/release-gate.sh:
# unscoped lint, the -race suite with every slow test, integration, e2e,
# generate and docs drift). A green on an ancestor carries when everything
# since is release metadata (this release PR's own version bump and notes).
# dev-docs/merge-and-release-gates.md.
if [[ "$SKIP_RELEASE_GATE" == "true" ]]; then
    # The waiver means the same thing for an RC commit as for a main one: the gate's
    # verdict was judged by a person and the reason goes in the release notes. Without
    # this branch --rc silently ignored it (v1.8.14-rc.4, 2026-10-31: test-only reds).
    echo -e "${YELLOW}⚠️  --skip-release-gate: tagging ${RELEASE_COMMIT:0:9} WITHOUT a green release-gate record. Say so in the release notes.${NC}" >&2
elif [[ -n "$RC_BRANCH" ]]; then
    # An RC commit's gate is its release-gate record: the RC train runs the gate on its own
    # machine and publishes the record as the commit's note (control-plane
    # scripts/rc/rl-gate.sh, owner 2026-11-02), the same record a main commit gets. The
    # train's fallback dispatches ci.yml at the RC branch, which publishes a record only
    # on main, so that verdict is the run's "Release gate" job.
    echo -e "${YELLOW}🔎 Checking the release gate for ${RELEASE_COMMIT:0:9} (--rc)...${NC}"
    set +e
    "$(dirname "$0")/release-gate.sh" check "$RELEASE_COMMIT"
    GATE_RC=$?
    set -e
    if [[ "$GATE_RC" != 0 ]]; then
        echo -e "${YELLOW}🔎 No green release-gate record; checking the Release gate job on Actions...${NC}"
        GATE=$(gh run list -R reliant-labs/reliant --workflow ci.yml --commit "$RELEASE_COMMIT" --limit 20 \
            --json databaseId,event --jq '[.[] | select(.event == "workflow_dispatch" or .event == "push")] | sort_by(.databaseId) | last | .databaseId // empty' 2>/dev/null || true)
        JOB=""
        [[ -z "$GATE" ]] || JOB=$(gh run view "$GATE" -R reliant-labs/reliant --json jobs --jq '[.jobs[] | select(.name == "Release gate")][0].conclusion // empty' 2>/dev/null || true)
        if [[ "$JOB" != "success" ]]; then
            echo -e "${RED}✖ REFUSING TO TAG: ${RELEASE_COMMIT:0:9} has no green release-gate record, and its Release gate job is '${JOB:-absent}' (run ${GATE:-none})${NC}" >&2
            exit 1
        fi
    fi
else
    echo -e "${YELLOW}🔎 Checking the release gate for ${RELEASE_COMMIT:0:9}...${NC}"
    set +e
    "$(dirname "$0")/release-gate.sh" check "$RELEASE_COMMIT"
    GATE_RC=$?
    set -e
    if [[ "$GATE_RC" != 0 ]]; then
        echo -e "${RED}✖ REFUSING TO TAG: ${RELEASE_COMMIT:0:9} has no green release-gate record${NC}" >&2
        echo -e "${YELLOW}  Run the slow tier on it (40-70 min; it holds one heavy slot):${NC}" >&2
        echo -e "${BLUE}    ./scripts/release-gate.sh run ${RELEASE_COMMIT}${NC}" >&2
        echo -e "${YELLOW}  then run this again. A hotfix that cannot wait: --skip-release-gate.${NC}" >&2
        exit 1
    fi
fi

SUBJECT=$(git log -1 --format=%s "$RELEASE_COMMIT")

echo ""
echo -e "${GREEN}✅ Verified — this tag will land on main${NC}"
echo -e "${BLUE}  Tag:     ${RELEASE_TAG}${NC}"
echo -e "${BLUE}  Commit:  ${RELEASE_COMMIT:0:9}  ${SUBJECT}${NC}"
echo -e "${BLUE}  Ancestor of origin/main: yes${NC}"
echo ""

if [[ "$DRY_RUN" == "true" ]]; then
    echo -e "${YELLOW}🧪 DRY RUN — nothing was created or pushed.${NC}"
    echo -e "${BLUE}Would run:${NC}"
    echo -e "${BLUE}  git tag $RELEASE_TAG $RELEASE_COMMIT${NC}"
    echo -e "${BLUE}  git push origin $RELEASE_TAG${NC}"
    exit 0
fi

# One release of this repository at a time, across machines and pipelines: a hand cut
# and the release workflow cannot both tag (release-lock.sh; the workflow coalesces into
# a live lock). Then re-check origin: a holder that just finished released the lock
# after pushing the tag.
# The release is registered before the lock is taken, so no exit between the two
# leaves a held lock behind (release_lock_release is a no-op when none is held).
trap release_lock_release EXIT
release_lock_acquire "$RELEASE_TAG" || exit 1
if git ls-remote --exit-code --tags origin "refs/tags/$RELEASE_TAG" >/dev/null 2>&1; then
    echo -e "${RED}Error: tag $RELEASE_TAG reached origin while waiting (another cut released it)${NC}" >&2
    exit 1
fi
# --branch-version: never backwards, decided under the lock. The first check above ran
# before the release gate and before the lock: a tagger of a newer version may have taken
# the lock, published and released it since. Every publisher holds this lock, so origin's
# final tags read now are the ones this push lands beside.
if [[ "$BRANCH_VERSION" == "true" ]]; then
    if ! NEWEST_FINAL=$(newest_final_on_origin); then
        echo -e "${RED}✖ REFUSING TO TAG: cannot read origin's final tags under the release lock, so ${RELEASE_TAG} cannot be proven above them${NC}" >&2
        exit 1
    fi
    if ! version_above "$RELEASE_TAG" "$NEWEST_FINAL"; then
        echo -e "${RED}✖ REFUSING TO TAG: --branch-version ${RELEASE_TAG} is not above ${NEWEST_FINAL}, a release published on origin since this run first checked: the update feed never goes backwards${NC}" >&2
        exit 1
    fi
fi

echo -e "${YELLOW}🏷️  Creating and pushing ${RELEASE_TAG}...${NC}"
# Publish only while this release provably still holds the lock (release-lock.sh).
release_lock_assert || exit 1
git tag "$RELEASE_TAG" "$RELEASE_COMMIT"
# A refused push deletes the local tag this run just made: every worktree of a
# checkout shares refs/tags/, and a loser's leftover tag makes every later
# `git fetch --tags` there fail with "would clobber existing tag" (forge#1524).
if ! git push origin "$RELEASE_TAG"; then
    git tag -d "$RELEASE_TAG" >/dev/null
    echo -e "${RED}Error: the push of $RELEASE_TAG was refused, so nothing was released; deleted the local tag${NC}" >&2
    exit 1
fi

echo ""
echo -e "${GREEN}🎉 ${RELEASE_TAG} published on main at ${RELEASE_COMMIT:0:9}${NC}"
echo -e "${BLUE}📦 GitHub Actions is now building: Release Electron App + Build & Push Image${NC}"
echo -e "${BLUE}Monitor: https://github.com/reliant-labs/reliant/actions${NC}"
echo ""
echo -e "${BLUE}📥 Download URLs (available after the build completes):${NC}"
echo -e "${BLUE}  Latest:    https://downloads.reliantlabs.io/Reliant-latest-mac-arm64.dmg${NC}"
echo -e "${BLUE}  Versioned: https://downloads.reliantlabs.io/Reliant-${NEW_VERSION}-mac-arm64.dmg${NC}"
