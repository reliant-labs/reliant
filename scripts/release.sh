#!/bin/bash

# PHASE 1 of a release: propose the version bump. Creates NO tag.
# Usage: ./scripts/release.sh [auto|patch|minor|major|prerelease] [--owner-override]
#
# The version is real semver at major 1 (owner, 2026-11-05). `auto`, the default,
# computes it with scripts/semver-next.sh from the PR titles merged since the last
# final tag: any `feat` is a minor, anything else a patch, and a breaking change
# (`feat!:`, a `BREAKING CHANGE:` footer) is refused, naming the PR: within v1,
# deprecate and keep the old path. A breaking change an earlier release candidate
# (rc/ tag) already carried does not refuse again. An explicit patch/minor/major
# that is not the computed bump, or any release over a refusal, is the owner's
# alone: --owner-override.
#
# This script will:
# 1. Validate and regenerate the changelog
# 2. Update the version in electron/package.json (+ lockfile)
# 3. Open a PR against main
#
# rc-train no longer needs this script: by default (control-plane
# cut.reliant_version: branch, since 2026-12-01) its cut gives each set its own
# version and commits the bump on the set's release branch, then tags it there
# (release-tag.sh --branch-version) and records it on main with a bot PR
# (dev-docs/merge-and-release-gates.md, "reliant's version: bumped on the
# release branch"). What follows is the path it takes with
# cut.reliant_version: main, and the hand path.
#
# Then, once that PR has MERGED, phase 2 tags it. That is control-plane's
# rc-train, not a person: it names each release candidate after the version
# electron/package.json declares on main, and when it promotes a candidate it
# runs `./scripts/release-tag.sh <v> --commit <rc sha> --rc`, which creates the
# tag and triggers `Release Electron App` and `Build & Push Image`. Until this
# PR merges, every candidate carries the version already released, so the
# train publishes NO desktop release (the tag is "burned"); the PR carries
# `release:asap` so its merge cuts a candidate at once. `./scripts/release-tag.sh`
# by hand is the hotfix path only (dev-docs/merge-and-release-gates.md).
#
# ── WHY THE TAG MOVED OUT OF THIS SCRIPT ────────────────────────────────────
#
# This script used to cut a `release-*` branch, bump the version there, tag
# THAT commit, and open a PR. main squash-merges — there is not a single merge
# commit in its history — so the commit that landed was a different object than
# the one that got tagged, and the tag stayed behind on the branch forever.
#
# Every tag from v1.7.8 to v1.7.12 is off main because of this. To this day
# `git describe --tags --abbrev=0 origin/main` answers v1.7.7.
#
# Nothing warned. That is the part worth fixing: the tag was created, pushed,
# and built artifacts, so the release looked entirely successful. The damage
# only surfaces when something reads history from tags — `git describe`,
# changelog-from-tags, or `go get`, which derives a pseudo-version from the
# highest tag REACHABLE from the pinned commit. Pinning main therefore yields
# v1.7.8-0.<date>-<sha>, which sorts BELOW the released v1.7.12: a content
# upgrade that is a version-number downgrade, which Go's minimum-version
# selection can silently undo.
#
# The alternatives were considered and rejected. Tagging the merge commit
# requires merge commits, and main has none. Committing the bump straight to
# main removes the review step from the one change whose whole content is
# human-written release notes. Tagging after the merge is the only option that
# is correct BY CONSTRUCTION rather than by everyone remembering.

set -e

# Colors for output
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

RELEASE_TYPE=auto
OWNER_OVERRIDE=false
for arg in "$@"; do
    case "$arg" in
        --owner-override) OWNER_OVERRIDE=true ;;
        *) RELEASE_TYPE="$arg" ;;
    esac
done

# Validate release type
case $RELEASE_TYPE in
    auto|patch|minor|major|prerelease)
        ;;
    *)
        echo -e "${RED}Error: Invalid release type '$RELEASE_TYPE'${NC}"
        echo "Usage: $0 [auto|patch|minor|major|prerelease] [--owner-override]"
        echo "  auto (default): the bump the PR titles since the last tag compute (feat → minor, else patch)"
        echo "  patch: 0.2.3-rc1 → 0.2.3 (stable release from RC)"
        echo "  minor: 0.2.3 → 0.3.0 (new features)"
        echo "  major: 0.2.3 → 1.0.0 (breaking changes)"
        echo "  prerelease: the first RC of the computed version (0.2.3 → 0.3.0-rc1 after a feat) or the next RC of it (0.3.0-rc1 → 0.3.0-rc2)"
        exit 1
        ;;
esac

echo -e "${BLUE}🚀 Creating $RELEASE_TYPE release...${NC}"
echo -e "${YELLOW}Release type: $RELEASE_TYPE${NC}"

# Check if we're in a git repository
if ! git rev-parse --git-dir > /dev/null 2>&1; then
    echo -e "${RED}Error: Not in a git repository${NC}"
    exit 1
fi

# Releases are the release train's job (control-plane's scripts/release-train.sh);
# a chat labels its PR release:asap instead. There is no release lock: the tag
# push decides a race between two releases.

# Check if there are uncommitted changes
if ! git diff-index --quiet HEAD --; then
    echo -e "${RED}Error: You have uncommitted changes. Please commit or stash them first.${NC}"
    exit 1
fi

# Get current version from package.json
CURRENT_VERSION=$(node -p "require('./electron/package.json').version")
echo -e "${YELLOW}Current version: $CURRENT_VERSION${NC}"

# The computed version: origin's tags, origin/main's PR titles.
git fetch origin main --tags --quiet
# for-each-ref, not a tag command: this script must never touch tags (TestReleaseScriptDoesNotTag).
SINCE_RC=$(git for-each-ref --sort=-v:refname --count=1 --format='%(refname:lstrip=2)' 'refs/tags/rc/v*')
COMPUTE_ERR=$(mktemp)
COMPUTED=$(bash scripts/semver-next.sh --head origin/main ${SINCE_RC:+--breaking-since "refs/tags/$SINCE_RC"} 2>"$COMPUTE_ERR") || COMPUTED=""
# A release candidate is a published release too: the refusal applies to it alike.
if [[ -z "$COMPUTED" && "$OWNER_OVERRIDE" != "true" ]]; then
    echo -e "${RED}Error: cannot compute the release version:${NC}"
    cat "$COMPUTE_ERR"
    echo -e "${YELLOW}  Only the owner releases over this: $0 <patch|minor|major> --owner-override${NC}"
    exit 1
fi

# Handle rc version increment specially
if [[ $RELEASE_TYPE == "prerelease" ]]; then
    # The RC's core version is the computed one: the next RC when the current
    # version is already an RC of it, else the first RC of the computed version (a
    # feature landed since the last RC makes it a minor; a stable current version
    # equal to the computed one is a release still pending, not a reason to bump
    # again). Only an owner override with no computed version falls back to the
    # next patch below.
    CORE=${CURRENT_VERSION%%-*}
    if [[ -n "$COMPUTED" && ( "$CORE" != "${COMPUTED#v}" || "$CURRENT_VERSION" == "$CORE" ) ]]; then
        NEW_VERSION="${COMPUTED#v}-rc1"
        echo -e "${YELLOW}📦 Creating first RC of the computed version: $CURRENT_VERSION → $NEW_VERSION${NC}"
    # Support both -rc.N and -rcN formats
    elif [[ $CURRENT_VERSION =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)-rc\.?([0-9]+)$ ]]; then
        # Already an RC version, increment RC number
        MAJOR=${BASH_REMATCH[1]}
        MINOR=${BASH_REMATCH[2]}
        PATCH=${BASH_REMATCH[3]}
        RC_NUMBER=${BASH_REMATCH[4]}
        NEW_RC_NUMBER=$((RC_NUMBER + 1))
        NEW_VERSION="${MAJOR}.${MINOR}.${PATCH}-rc${NEW_RC_NUMBER}"
        echo -e "${YELLOW}📦 Creating release candidate: $CURRENT_VERSION → $NEW_VERSION${NC}"
    elif [[ $CURRENT_VERSION =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
        # Stable version, create first RC of NEXT patch version
        MAJOR=${BASH_REMATCH[1]}
        MINOR=${BASH_REMATCH[2]}
        PATCH=${BASH_REMATCH[3]}
        NEW_PATCH=$((PATCH + 1))
        NEW_VERSION="${MAJOR}.${MINOR}.${NEW_PATCH}-rc1"
        echo -e "${YELLOW}📦 Creating first RC for next patch: $CURRENT_VERSION → $NEW_VERSION${NC}"
    else
        echo -e "${RED}Error: Cannot create RC from version $CURRENT_VERSION${NC}"
        exit 1
    fi

    # Update package.json directly
    cd electron
    node -e "const pkg = require('./package.json'); pkg.version = '$NEW_VERSION'; require('fs').writeFileSync('./package.json', JSON.stringify(pkg, null, 2) + '\n');"
    cd ..
else
    # npm version takes a bump name or an exact version; `auto` is the computed one.
    # It only rewrites package.json's version here: electron installs with
    # pnpm, and pnpm-lock.yaml records no version of the app itself.
    BUMP="$RELEASE_TYPE"
    [[ "$BUMP" != "auto" ]] || BUMP="${COMPUTED#v}"
    echo -e "${YELLOW}📦 Creating release: $CURRENT_VERSION → ${BUMP}${NC}"
    cd electron
    NEW_VERSION=$(npm version "$BUMP" --no-git-tag-version --allow-same-version)
    cd ..
    # npm version returns with 'v' prefix, strip it
    NEW_VERSION=${NEW_VERSION#v}
    if [[ "v$NEW_VERSION" != "$COMPUTED" && "$OWNER_OVERRIDE" != "true" ]]; then
        git checkout -- electron/package.json 2>/dev/null || true
        echo -e "${RED}Error: $RELEASE_TYPE makes v$NEW_VERSION, but the PR titles since the last tag compute ${COMPUTED}${NC}"
        echo -e "${YELLOW}  Omit the type to propose ${COMPUTED}; only the owner proposes another (--owner-override).${NC}"
        exit 1
    fi
fi

echo -e "${GREEN}✅ New version: $NEW_VERSION${NC}"

RELEASE_TAG="v$NEW_VERSION"
CHANGELOG_FILE="docs/data/releases/${RELEASE_TAG}.yaml"
GENERATED_CHANGELOG="docs/changelog.mdx"
REQUIRES_CHANGELOG=true

if [[ $RELEASE_TYPE == "prerelease" ]]; then
    REQUIRES_CHANGELOG=false
    echo -e "${YELLOW}ℹ️  Skipping changelog validation for RC prerelease ${RELEASE_TAG}${NC}"
fi

if [[ "$REQUIRES_CHANGELOG" == "true" ]]; then
    if [[ ! -f "$CHANGELOG_FILE" ]]; then
        echo -e "${RED}Error: Missing changelog source: $CHANGELOG_FILE${NC}"
        echo -e "${YELLOW}Draft it from the PR titles merged since v${CURRENT_VERSION} (and edit it if you like):${NC}"
        echo -e "${BLUE}  task generate:docs:changelog:draft VERSION=${RELEASE_TAG} SINCE_TAG=v${CURRENT_VERSION}${NC}"
        # npm version already rewrote the version: put it back, so the retry starts clean.
        git checkout -- electron/package.json 2>/dev/null || true
        exit 1
    fi

    if ! command -v yq >/dev/null 2>&1; then
        echo -e "${RED}Error: yq is required to validate changelog YAML. Install with: brew install yq${NC}"
        exit 1
    fi

    VERSION_IN_CHANGELOG=$(yq -r '.version // ""' "$CHANGELOG_FILE")
    TITLE_IN_CHANGELOG=$(yq -r '.title // ""' "$CHANGELOG_FILE")
    SUMMARY_IN_CHANGELOG=$(yq -r '.summary // ""' "$CHANGELOG_FILE")
    # Items at the top level, or grouped under sections (what the draft writes).
    ITEM_COUNT=$(yq -r '((.items // []) | length) + ([.sections[]?.items[]?] | length)' "$CHANGELOG_FILE")

    if [[ "$VERSION_IN_CHANGELOG" != "$RELEASE_TAG" ]]; then
        echo -e "${RED}Error: $CHANGELOG_FILE version is '$VERSION_IN_CHANGELOG', expected '$RELEASE_TAG'${NC}"
        exit 1
    fi

    if [[ -z "$TITLE_IN_CHANGELOG" || "$TITLE_IN_CHANGELOG" == "null" ]]; then
        echo -e "${RED}Error: $CHANGELOG_FILE is missing a release title${NC}"
        exit 1
    fi

    if [[ -z "$SUMMARY_IN_CHANGELOG" || "$SUMMARY_IN_CHANGELOG" == "null" ]]; then
        echo -e "${RED}Error: $CHANGELOG_FILE is missing a release summary${NC}"
        exit 1
    fi

    if [[ "$ITEM_COUNT" == "0" ]]; then
        echo -e "${RED}Error: $CHANGELOG_FILE must contain at least one changelog item${NC}"
        exit 1
    fi

    echo -e "${YELLOW}📝 Regenerating Mintlify changelog from YAML...${NC}"
    task generate:docs:changelog
fi

# Always cut a branch. Even when this is run from a non-main branch, the
# release commit belongs on its own branch so the PR contains the bump and
# nothing else.
CURRENT_BRANCH=$(git branch --show-current)
VERSION_BRANCH="release-$NEW_VERSION"
if [[ $CURRENT_BRANCH != "$VERSION_BRANCH" ]]; then
    echo -e "${YELLOW}📋 Creating release branch...${NC}"
    git checkout -b "$VERSION_BRANCH"
    echo -e "${BLUE}Created branch: $VERSION_BRANCH${NC}"
fi

echo -e "${YELLOW}📝 Creating release commit (no tag — see phase 2)...${NC}"
# The version lives in electron/package.json alone: electron/pnpm-lock.yaml
# records no version of the app (npm's package-lock.json did, and staging only
# package.json left it three releases stale by v1.7.8, and the tree dirty).
git add electron/package.json
if [[ "$REQUIRES_CHANGELOG" == "true" ]]; then
    git add "$CHANGELOG_FILE" "$GENERATED_CHANGELOG"
fi
git commit -m "chore: release v$NEW_VERSION"

# NO `git tag` HERE. The commit just created is not the commit that will land
# on main — main squash-merges, so the merged object is a different one.
# Tagging here is exactly what stranded v1.7.8..v1.7.12 off the trunk.

echo -e "${YELLOW}🚀 Pushing release branch...${NC}"
git push origin HEAD

echo -e "${YELLOW}📋 Creating pull request...${NC}"
PR_BODY="Version bump for v$NEW_VERSION.

**Why it matters.** control-plane's rc-train names every reliant release
candidate after the version \`electron/package.json\` declares on \`main\`. While
\`main\` still declares a version that is already tagged, each candidate it
promotes finds that tag taken (\"burned\") and publishes **no desktop app**: the
backend and web ship, the desktop app does not. Merging this PR is what lets the
next promoted candidate ship v$NEW_VERSION to desktop users.

**This PR does not create the tag, and nobody runs anything after it merges.**
The rc-train cuts a candidate from \`main\`, gates it, and on promotion runs
\`./scripts/release-tag.sh v$NEW_VERSION --commit <rc sha> --rc\`, which tags the
candidate and triggers \`Release Electron App\` and \`Build & Push Image\`. Label
this PR \`release:asap\` so its merge cuts that candidate at once instead of on
the 2h cadence. Tagging this branch by hand would strand the tag off the trunk
once the PR is squash-merged, which is how v1.7.8 through v1.7.12 ended up
unreachable from \`main\`."

if command -v gh >/dev/null 2>&1; then
    gh pr create --title "chore: release v$NEW_VERSION" --body "$PR_BODY" --base main --head "$VERSION_BRANCH"
    echo -e "${GREEN}✅ Pull request created!${NC}"
else
    echo -e "${YELLOW}GitHub CLI not found. Please create a PR manually:${NC}"
    echo -e "${BLUE}Branch: $VERSION_BRANCH${NC}"
    echo -e "${BLUE}Base: main${NC}"
    echo -e "${BLUE}Title: chore: release v$NEW_VERSION${NC}"
fi

echo ""
echo -e "${GREEN}🎉 Release v$NEW_VERSION proposed — phase 1 of 2 complete.${NC}"
echo -e "${BLUE}Branch: ${VERSION_BRANCH}${NC}"
echo -e "${BLUE}Commit: $(git rev-parse --short HEAD)${NC}"
if [[ "$REQUIRES_CHANGELOG" == "true" ]]; then
    echo -e "${BLUE}Changelog source: ${CHANGELOG_FILE}${NC}"
    echo -e "${BLUE}Generated docs page: ${GENERATED_CHANGELOG}${NC}"
else
    echo -e "${BLUE}Changelog: skipped for RC prerelease${NC}"
fi
echo ""
echo -e "${YELLOW}⚠️  NO TAG WAS CREATED, AND NOTHING IS BUILDING YET.${NC}"
echo -e "${YELLOW}   Next steps:${NC}"
echo -e "${BLUE}     1. Label the PR above release:asap; review merges it${NC}"
echo -e "${BLUE}     2. control-plane's rc-train cuts, gates and promotes a candidate,${NC}"
echo -e "${BLUE}        and tags v$NEW_VERSION on it (release-tag.sh --rc). Nothing to run by hand.${NC}"
echo ""
echo -e "${BLUE}   A hotfix that cannot wait for the train: ./scripts/release-tag.sh (preview with --dry-run).${NC}"