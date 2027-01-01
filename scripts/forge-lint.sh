#!/usr/bin/env bash
# forge-lint.sh — `forge lint` over forge itself, with forge built from this
# checkout: the forge_lint lane of scripts/gate.sh lint (main's gate,
# control-plane's ci:full step lint.forge_lint), runnable on its own. It runs
# every lane forge asks a project to gate (contract, test-waits, golangci per
# build tag, ...), which `task lint` (golangci-lint alone) does not: forge#3840
# turned main red on the contract lane, which only this runs.
#
#   scripts/forge-lint.sh [FORGE LINT ARGS...]
#       task lint:forge                  every lane
#       task lint:forge -- --contract    one lane (ARGS follow --quiet --no-fix)
#
# THE BUILD. As `task build` builds it: -trimpath -buildvcs=true, with
# DevForgeRoot naming this checkout. gate.sh's lane runs this script, so the
# two cannot drift.
#
# THE TOOLS. forge lint's golangci lanes run the golangci-lint PATH resolves,
# and a golangci-lint of another release finds other things. So the pinned one
# (scripts/ci-tools.sh, THE PINS) is linked into GATE_TOOLS_BIN (default
# .forge/tools/bin, gitignored, as gate.sh) and put first on PATH: nothing to
# install by hand. Elsewhere than linux-amd64 ci-tools.sh links a golangci-lint
# already on PATH at the pin, if there is one.
#
#   FORGE_LINT_OUT=path      where forge is built (default: this checkout's git
#                            directory, forge-lint/forge, which a rebuild
#                            relinks only when its inputs changed)
#   FORGE_LINT_PROVISION=0   the caller has put the pinned golangci-lint first
#                            on PATH already (gate.sh lint does, before its
#                            lanes start)
#
# EXIT. forge lint's own: 0 clean, non-zero findings or a failed build. 2 when
# the pinned golangci-lint cannot be provisioned (UNPROVEN: the machine, not
# the commit).
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 2

unproven() {
  echo "forge lint (forge): UNPROVEN: $*" >&2
  exit 2
}

if [[ ${FORGE_LINT_PROVISION:-1} != 0 ]]; then
  bin=${GATE_TOOLS_BIN:-$PWD/.forge/tools/bin}
  mkdir -p "$bin" || exit 2
  bin=$(cd "$bin" && pwd) || exit 2
  scripts/ci-tools.sh --only golangci-lint "$bin" >&2 || unproven "could not provision golangci-lint (scripts/ci-tools.sh above says why)"
  export PATH="$bin:$PATH"
  read -r _ pin < <(scripts/ci-tools.sh --pins | grep '^golangci-lint ')
  pin=${pin#v}
  if [[ -z $pin ]] || ! golangci-lint version 2>/dev/null | grep -qE "version v?${pin//./\\.} "; then
    unproven "golangci-lint v${pin} (the release CI pins) is not on PATH, and scripts/ci-tools.sh does not install it on this platform: forge tools install golangci-lint"
  fi
fi

out=${FORGE_LINT_OUT:-}
if [[ -z $out ]]; then
  dir="$(git rev-parse --absolute-git-dir)/forge-lint"
  mkdir -p "$dir" || exit 2
  out=$dir/forge
  # Concurrent runs in one checkout must not write the binary at once.
  if command -v flock >/dev/null 2>&1; then
    exec 9>"$dir/lock"
    flock 9
  fi
fi
go build -trimpath -buildvcs=true -ldflags "-X github.com/reliant-labs/forge/internal/buildinfo.DevForgeRoot=$PWD" -o "$out" ./cmd/forge || exit
exec 9>&-
exec "$out" lint --quiet --no-fix "$@"
