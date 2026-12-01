#!/usr/bin/env bash
# Run the chat image-scroll measurement (chat-image-scroll.measure.ts) in the
# pinned Playwright image, against the existing build in dist/.
#
#   RELEASE_VERSION=0.0.0-visual pnpm exec vite build   # rebuild after any src/ change
#   e2e/visual/run-measure.sh                           # prints one MEASURE_JSON line per chat
#
# Env: MEASURE_STEP (wheel px per step, 240), MEASURE_FRAMES (frames per step, 3).
set -euo pipefail
WEB="$(cd "$(dirname "$0")/../.." && pwd)"
REPO="$(cd "$WEB/../.." && pwd)"
IMAGE="mcr.microsoft.com/playwright:v1.58.0-noble@sha256:35c7d48b4ccaf3aca5018f5f1bf7f50c7da7d61d176c530741f4f2e9ca336c34"
[ -f "$WEB/dist/index.html" ] || { echo "run-measure: no build in $WEB/dist" >&2; exit 2; }
exec docker run --rm -i --init --ipc=host --user "$(id -u):$(id -g)" \
  -e HOME=/tmp -e VISUAL_IN_CONTAINER=1 -e MEASURE_STEP -e MEASURE_FRAMES -e VISUAL_PORT \
  -v "$REPO:$REPO" -w "$WEB" "$IMAGE" \
  npx --no-install playwright test -c playwright.measure.config.ts "$@"
