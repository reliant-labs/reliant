#!/usr/bin/env bash
# The steps of .github/workflows/release-ml-remediator.yml, which publishes the
# ML remediation executor's image for a forge release. The workflow runs one
# subcommand per step; scripts/test-release-ml-remediator.sh drives every one
# with stub docker, cosign and gh and a throwaway git remote.
#
#   tag <version>                   refuse anything but vX.Y.Z[-pre] (the v is
#                                   optional); print tag= and prerelease=
#   push <tag>                      build and push <image>:<tag> and print built=true;
#                                   when the tag exists, reuse its digest (a published
#                                   digest is never replaced) only once it verifies as
#                                   this workflow's, from a run on the tag at the tag's
#                                   commit, and print built=false, else fail. The
#                                   workflow signs and attests only a digest it built.
#                                   Print digest= and ref=
#   sign <digest>                   sign <image>@<digest> keyless with cosign
#   finish <tag> <ref> <prerelease> verify the signature, the build provenance and
#                                   both platforms as a consumer would, THEN attach
#                                   the digest to the release and, for a stable tag
#                                   whose executor inputs changed since the tag
#                                   kcl/base.k pins, open the pin pull request. A
#                                   failed verification attaches and pins nothing.
#
# Outputs are appended to $GITHUB_OUTPUT (stdout outside Actions). Environment:
#   IMAGE                 the repository (default ghcr.io/reliant-labs/forge-ml-remediator)
#   SIGNER_IDENTITY       the cosign certificate identity regexp finish requires
#   GITHUB_REPOSITORY     owner/repo (default reliant-labs/forge)
#   GH_TOKEN              for gh, and for the pin's push through a credential
#                         helper that reads it from the environment when git
#                         asks: the token is never an argument of any command
#   RUNNER_TEMP           where the digest file is written (default a temp dir)
#   ML_REMEDIATOR_BUILD   the build command (default ./scripts/build-ml-remediator-image.sh,
#                         in the checkout of the tag)
#   ML_REMEDIATOR_REMOTE  the pin's push URL (default https://github.com/$GITHUB_REPOSITORY)
#   ML_REMEDIATOR_INPUTS  the executor's inputs as git pathspecs (default: listed
#                         from the tag's checkout by executor_inputs)
set -euo pipefail

IMAGE="${IMAGE:-ghcr.io/reliant-labs/forge-ml-remediator}"
GITHUB_REPOSITORY="${GITHUB_REPOSITORY:-reliant-labs/forge}"
SIGNER_IDENTITY="${SIGNER_IDENTITY:-^https://github\.com/reliant-labs/forge/\.github/workflows/release-ml-remediator\.yml@refs/(heads/main|tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?)$}"
out="${GITHUB_OUTPUT:-/dev/stdout}"
tag_re='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
digest_re='^sha256:[0-9a-f]{64}$'

usage() { sed -n '2,36p' "$0" >&2; exit 2; }
die() { echo "::error::$*" >&2; exit 1; }
notice() { echo "::notice::$*" >&2; }

# A bash regex match is of the whole value, so a tag with a newline or a
# trailing command cannot pass as a line that does.
check_tag() { [[ "$1" =~ $tag_re ]] || die "version must look like vX.Y.Z (got: '$1')"; }
check_digest() { [[ "$1" =~ $digest_re ]] || die "no digest ($1)"; }

cmd_tag() {
  local tag="v${1#v}"
  check_tag "$tag"
  echo "tag=$tag" >> "$out"
  case "$tag" in *-*) echo "prerelease=true" >> "$out" ;; *) echo "prerelease=false" >> "$out" ;; esac
}

cmd_push() {
  local tag="$1" digest built build="${ML_REMEDIATOR_BUILD:-./scripts/build-ml-remediator-image.sh}"
  check_tag "$tag"
  if docker buildx imagetools inspect "$IMAGE:$tag" > /dev/null 2>&1; then
    digest="$(docker buildx imagetools inspect "$IMAGE:$tag" --format '{{json .Manifest}}' | jq -r .digest)"
    check_digest "$digest"
    notice "$IMAGE:$tag already exists ($digest); a published digest is never replaced"
    verify_reused "$tag" "$digest"
    built=false
  else
    digest="$("$build" --push "$tag" "$IMAGE" | tail -1)"
    check_digest "$digest"
    built=true
  fi
  {
    echo "digest=$digest"
    echo "ref=$IMAGE:$tag@$digest"
    echo "built=$built"
  } >> "$out"
}

# verify_reused accepts a digest this invocation did not build only on the
# evidence it already carries: a signature and a build provenance attestation
# from this workflow, run on the release tag, at the commit the tag names in
# this checkout. The workflow then neither signs nor attests it again, so an
# artifact of unknown origin is never certified by this run.
verify_reused() {
  local tag="$1" digest="$2" commit
  local workflow_path=".github/workflows/release-ml-remediator.yml"
  commit="$(git rev-parse --verify -q "refs/tags/$tag^{commit}")" \
    || die "the tag $tag is not in this checkout: cannot tie $IMAGE:$tag to its commit"
  cosign verify "$IMAGE@$digest" \
    --certificate-identity "https://github.com/$GITHUB_REPOSITORY/$workflow_path@refs/tags/$tag" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-github-workflow-sha "$commit" > /dev/null \
    || die "$IMAGE:$tag exists but carries no signature from $workflow_path run on $tag at $commit: it is not published (it was not built by this release)"
  gh attestation verify "oci://$IMAGE@$digest" --repo "$GITHUB_REPOSITORY" \
    --signer-workflow "$GITHUB_REPOSITORY/$workflow_path" \
    --source-ref "refs/tags/$tag" --source-digest "$commit" --deny-self-hosted-runners > /dev/null \
    || die "$IMAGE:$tag exists but carries no build provenance from $workflow_path run on $tag at $commit: it is not published (it was not built by this release)"
}

cmd_sign() {
  check_digest "$1"
  cosign sign --yes "$IMAGE@$1"
}

verify() {
  local ref="$1" manifest arch
  cosign verify "$ref" --certificate-identity-regexp "$SIGNER_IDENTITY" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com > /dev/null \
    || die "$ref carries no signature from release-ml-remediator.yml: nothing is attached or pinned"
  gh attestation verify "oci://$ref" --repo "$GITHUB_REPOSITORY" --deny-self-hosted-runners > /dev/null \
    || die "$ref carries no verifiable build provenance: nothing is attached or pinned"
  manifest="$(docker buildx imagetools inspect "$ref" --format '{{json .Manifest}}')" \
    || die "cannot read the manifest of $ref"
  for arch in amd64 arm64; do
    jq -e --arg p "$arch" 'any(.manifests[]; .platform.architecture == $p)' <<< "$manifest" > /dev/null \
      || die "no linux/$arch image in $ref: nothing is attached or pinned"
  done
}

attach() {
  local tag="$1" ref="$2" dir="${RUNNER_TEMP:-}"
  [ -n "$dir" ] || dir="$(mktemp -d)"
  echo "$ref" > "$dir/forge-ml-remediator.digest"
  # No --clobber: a digest attached before is kept.
  gh release upload "$tag" --repo "$GITHUB_REPOSITORY" "$dir/forge-ml-remediator.digest" \
    || notice "the release already carries forge-ml-remediator.digest"
}

# The token reaches git only through this helper, which the shell git runs
# expands when git asks for a credential: it is in no command's arguments.
# shellcheck disable=SC2016 # expanded by git's shell, from the environment
credential_helper='!f() { test "$1" = get || return 0; echo username=x-access-token; echo "password=$GH_TOKEN"; }; f'

# executor_inputs prints, as git pathspecs, what the executor image is built
# from: the Go sources of every package of this module the binary links
# (go list, run in the tag's checkout), go.mod and go.sum, the Dockerfile and
# the build script. kcl/base.k and internal/buildinfo/VERSION are not inputs:
# the pin and the release's version stamp are what every release changes, so
# counting them would make each pin's own release open the next pin.
executor_inputs() {
  if [ -n "${ML_REMEDIATOR_INPUTS:-}" ]; then
    echo "$ML_REMEDIATOR_INPUTS"
    return 0
  fi
  local dirs dir out="go.mod go.sum cmd/forge-ml-remediator/Dockerfile scripts/build-ml-remediator-image.sh"
  dirs="$(go list -deps -f '{{if and (not .Standard) .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}' ./cmd/forge-ml-remediator)" \
    || die "cannot list the executor's packages"
  [ -n "$dirs" ] || die "go list named no package of the executor"
  for dir in $dirs; do
    out="$out ${dir#"$PWD"/}/*.go"
  done
  echo "$out"
}

# pinned_tag prints the tag of the image kcl/base.k pins ("" when none).
pinned_tag() {
  local ref tag
  ref="$(sed -n -E 's|^ML_REMEDIATOR_IMAGE: str = "(.*)"$|\1|p' kcl/base.k)"
  tag="${ref#"$IMAGE:"}"
  tag="${tag%@*}"
  if [ "$tag" != "$ref" ] && [[ "$tag" =~ $tag_re ]]; then echo "$tag"; fi
}

pin() {
  local tag="$1" ref="$2" inputs="$3" branch="release/ml-remediator-$1" pinned specs
  [ -n "${GH_TOKEN:-}" ] || die "GH_TOKEN is unset: the pin pull request needs it"
  git fetch --depth=1 origin main
  git checkout -B "$branch" FETCH_HEAD
  # A release that changes no executor input (the pin's own release, or any
  # release that touched only other code) builds the same executor as the
  # pinned one: it opens no pin, so merging a pin never causes another.
  pinned="$(pinned_tag)"
  if [ -n "$pinned" ] && [ "$pinned" != "$tag" ] \
    && git fetch --depth=1 origin "refs/tags/$pinned:refs/tags/$pinned" "refs/tags/$tag:refs/tags/$tag"; then
    read -r -a specs <<< "$inputs" # split, never globbed: git matches the pathspecs
    if git diff --quiet "refs/tags/$pinned" "refs/tags/$tag" -- "${specs[@]}"; then
      notice "$tag changes no executor input since $pinned, which kcl/base.k pins: no pin request"
      return 0
    fi
  fi
  sed -i -E "s|^ML_REMEDIATOR_IMAGE: str = \".*\"$|ML_REMEDIATOR_IMAGE: str = \"$ref\"|" kcl/base.k
  if git diff --quiet; then
    notice "kcl/base.k already pins $ref"
    return 0
  fi
  git -c user.name=github-actions -c user.email=github-actions@users.noreply.github.com \
    commit -am "fix(ml): pin the forge-ml-remediator image of $tag"
  git -c credential.helper= -c credential.helper="$credential_helper" \
    push "${ML_REMEDIATOR_REMOTE:-https://github.com/$GITHUB_REPOSITORY}" "HEAD:refs/heads/$branch"
  gh pr create --repo "$GITHUB_REPOSITORY" --base main --head "$branch" \
    --title "fix(ml): pin the forge-ml-remediator image of $tag" \
    --body "Pins ML_REMEDIATOR_IMAGE in kcl/base.k to \`$ref\`, built from $tag, signed with cosign and attested by release-ml-remediator.yml (docs/releasing.md, \"The ML remediation executor image\")."
}

cmd_finish() {
  local tag="$1" ref="$2" prerelease="$3" digest="${2##*@}"
  check_tag "$tag"
  check_digest "$digest"
  [ "$ref" = "$IMAGE:$tag@$digest" ] || die "ref '$ref' is not $IMAGE:$tag@<digest>"
  case "$prerelease" in true | false) ;; *) die "prerelease must be true or false (got: '$prerelease')" ;; esac
  verify "$IMAGE@$digest"
  attach "$tag" "$ref"
  if [ "$prerelease" = true ]; then
    notice "$tag is a prerelease: kcl/base.k pins only a stable release"
    return 0
  fi
  local inputs
  inputs="$(executor_inputs)"
  pin "$tag" "$ref" "$inputs"
}

[ $# -ge 1 ] || usage
sub="$1"
shift
case "$sub" in
tag) [ $# -eq 1 ] || usage; cmd_tag "$1" ;;
push) [ $# -eq 1 ] || usage; cmd_push "$1" ;;
sign) [ $# -eq 1 ] || usage; cmd_sign "$1" ;;
finish) [ $# -eq 3 ] || usage; cmd_finish "$1" "$2" "$3" ;;
*) usage ;;
esac
