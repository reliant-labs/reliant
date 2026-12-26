#!/usr/bin/env bash
# Builds the image of a forge component that runs in a user's cluster, from
# cmd/<component>/Dockerfile: forge-ml-remediator, forge-query or
# forge-dbdrill.
#
#   scripts/build-component-image.sh <component> --check
#       build for this machine's architecture and load it as
#       <component>:check: the local proof that the Dockerfile builds. Pushes
#       nothing.
#   scripts/build-component-image.sh <component> --load <ref>
#       the same, tagged <ref> (the k3d e2es import it).
#   scripts/build-component-image.sh <component> --push <version> [<repository>]
#       build linux/amd64 and linux/arm64, push <repository>:<version>
#       (default ghcr.io/reliant-labs/<component>) and print the pushed
#       index's digest (sha256:...) as the last line of stdout. Only the
#       component's release workflow runs this.
#
# The binary is cross-compiled here with CGO off, as
# scripts/build-release-assets.sh builds forge, and the Dockerfile only copies
# it onto distroless static, so no Go toolchain image is pulled and both
# architectures build natively in seconds.
set -euo pipefail

usage() { sed -n '2,21p' "$0" >&2; exit 2; }
[ $# -ge 2 ] || usage
component="$1"; mode="$2"; shift 2
case "$component" in
forge-ml-remediator | forge-query | forge-dbdrill) ;;
*) echo "unknown component '$component': forge-ml-remediator, forge-query or forge-dbdrill" >&2; exit 2 ;;
esac
root="$(cd "$(dirname "$0")/.." && pwd)"
command -v docker >/dev/null || { echo "docker is not installed: the image is built with docker buildx" >&2; exit 1; }
docker buildx version >/dev/null 2>&1 || { echo "docker buildx is not available: install the buildx plugin" >&2; exit 1; }

version="dev"
case "$mode" in
--check) ref="$component:check" ;;
--load) [ $# -ge 1 ] || usage; ref="$1" ;;
--push)
  [ $# -ge 1 ] || usage
  version="$1"
  repo="${2:-ghcr.io/reliant-labs/$component}"
  echo "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' || { echo "version must look like vX.Y.Z (got '$version')" >&2; exit 2; }
  ref="$repo:$version"
  ;;
*) usage ;;
esac

ctx="$(mktemp -d)"
trap 'rm -rf "$ctx"' EXIT
host_arch="$(go env GOARCH)"
if [ "$mode" = "--push" ]; then archs="amd64 arm64"; else archs="$host_arch"; fi
platforms=""
for arch in $archs; do
  mkdir -p "$ctx/bin/$arch"
  (cd "$root" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.Version=$version" -o "$ctx/bin/$arch/$component" "./cmd/$component")
  platforms="${platforms:+$platforms,}linux/$arch"
done
cp "$root/cmd/$component/Dockerfile" "$ctx/Dockerfile"

if [ "$mode" = "--push" ]; then
  meta="$ctx/metadata.json"
  docker buildx build --platform "$platforms" --provenance=false --sbom=false \
    --label "org.opencontainers.image.source=https://github.com/reliant-labs/forge" \
    --label "org.opencontainers.image.version=$version" \
    --tag "$ref" --metadata-file "$meta" --push "$ctx" >&2
  digest="$(sed -n 's/.*"containerimage.digest": *"\(sha256:[0-9a-f]\{64\}\)".*/\1/p' "$meta" | head -1)"
  [ -n "$digest" ] || { echo "buildx reported no digest for $ref" >&2; exit 1; }
  echo "$digest"
else
  docker buildx build --platform "$platforms" --tag "$ref" --load "$ctx" >&2
  docker run --rm "$ref" --version >/dev/null
  echo "built $ref ($platforms) and ran it" >&2
fi
