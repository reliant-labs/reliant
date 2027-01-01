#!/usr/bin/env bash
# gate-tools.sh — every tool scripts/gate.sh's lanes need, provisioned at
# forge's own pins into BIN before a lane starts, so the gate judges the
# commit and never the machine it runs on. A lane that needs a tool the host
# lacks (`required tool(s) not on PATH: kcl`, pre-commit, dlv) used to fail as
# if the commit were red.
#
#   scripts/gate-tools.sh test|lint BIN
#
# The caller puts BIN first on PATH; this script does too, for its own checks.
#
# PROVISIONED (forge pins them):
#   kcl pre-commit golangci-lint buf task dlv migrate
#                    scripts/ci-tools.sh, at the pins it reads (its header says
#                    from where), through its machine-wide tool cache
#   forge            built from this checkout, as e2e-suite.yml's prepare job
#                    builds it (DevForgeRoot names the checkout)
#   protoc-gen-go protoc-gen-connect-go goimports
#                    that forge's `tools install --force`, at the versions
#                    go.mod resolves (GOBIN=BIN)
#   web-runtime      npm ci at its lockfile pins, for the CLI runtime fixture
# THE HOST'S (not pinned by forge): host_tools below, and for the test stage
# a docker daemon that answers. A Reliant gate (RELIANT_GATE=1) has no docker
# engine and counts those tests' skips itself, so docker, k3d, kubectl and
# helm are not required there.
#
# The lint stage needs golangci-lint alone.
#
# EXIT. 0 every tool resolves. 2 a host tool is missing, or provisioning
# failed (a download, a checksum, an install): the gate cannot judge this
# commit here (UNPROVEN). 1 forge does not build at this commit: that is the
# commit's own failure.
set -uo pipefail

mode=${1:-} bin=${2:-}
[[ ($mode == test || $mode == lint) && -n $bin ]] || {
  echo "usage: scripts/gate-tools.sh test|lint BIN" >&2
  exit 2
}
cd "$(git rev-parse --show-toplevel)" || exit 2
mkdir -p "$bin" || exit 2
bin=$(cd "$bin" && pwd) || exit 2
export PATH="$bin:$PATH"

# What the test stage's lanes run. required_tools is e2e-suite.yml's "Verify
# every required tool resolves" list (internal/ciguard holds the two equal).
required_tools=(go node npm npx pnpm golangci-lint buf protoc-gen-go protoc-gen-connect-go goimports pre-commit forge git bash task migrate docker k3d kubectl helm dlv)
host_tools=(go node npm npx pnpm git bash docker k3d kubectl helm)
docker_tools=(docker k3d kubectl helm)

unproven() {
  echo "forge gate ($mode): UNPROVEN: $*" >&2
  exit 2
}

# missing TOOL...: print the ones PATH does not resolve (a docker tool is not
# required in a Reliant gate).
missing() {
  local t out=()
  for t in "$@"; do
    if [[ ${RELIANT_GATE:-} == 1 && " ${docker_tools[*]} " == *" $t "* ]]; then continue; fi
    command -v "$t" >/dev/null 2>&1 || out+=("$t")
  done
  echo "${out[*]}"
}

if [[ $mode == lint ]]; then
  m=$(missing go git bash)
  [[ -z $m ]] || unproven "host tool(s) not on PATH: $m"
  scripts/ci-tools.sh --only golangci-lint "$bin" || unproven "could not provision golangci-lint (scripts/ci-tools.sh above says why)"
  exit 0
fi

m=$(missing "${host_tools[@]}")
[[ -z $m ]] || unproven "host tool(s) not on PATH: $m (the host provides these; forge pins none of them)"
if [[ ${RELIANT_GATE:-} != 1 ]]; then
  # `docker version`, not `docker info --format`: with no daemon the latter
  # exits 0 (e2e-suite.yml says the same).
  server=$(docker version --format '{{.Server.Version}}' 2>/dev/null || true)
  [[ -n $server ]] || unproven "the docker CLI is present but no daemon answers"
fi
# The e2e lane's debugger test (TestE2EDebugEnvUpAttachAndStart) attaches dlv
# to a process it did not start, which Yama's ptrace_scope 1 refuses;
# e2e-suite.yml sets it to 0 on its runner. GATE_SELECTED_LANES (gate.sh's
# lanes) without e2e skips the check.
ptrace=${GATE_PTRACE_SCOPE_FILE:-/proc/sys/kernel/yama/ptrace_scope}
if [[ -z ${GATE_SELECTED_LANES:-} || " $GATE_SELECTED_LANES " == *" e2e "* ]] && [[ -r $ptrace ]]; then
  scope=$(<"$ptrace")
  [[ $scope == 0 ]] || unproven "kernel.yama.ptrace_scope is $scope, and the e2e lane's debugger test needs 0 (as e2e-suite.yml sets): sudo sysctl -w kernel.yama.ptrace_scope=0, and persist it in /etc/sysctl.d/"
fi

scripts/ci-tools.sh --only kcl,pre-commit,golangci-lint,buf,task,dlv,migrate "$bin" ||
  unproven "could not provision the pinned tools (scripts/ci-tools.sh above says why)"

npm ci --prefix web-runtime --no-audit --no-fund ||
  unproven "could not provision the pinned web-runtime dependencies (npm ci above says why)"

tmp=$bin/.forge.$$
if ! go build -ldflags "-X github.com/reliant-labs/forge/internal/buildinfo.DevForgeRoot=$PWD" -o "$tmp" ./cmd/forge; then
  rm -f "$tmp"
  echo "forge gate ($mode): FAILED: forge does not build at $(git rev-parse --short HEAD)" >&2
  exit 1
fi
mv -f "$tmp" "$bin/forge" || unproven "could not place forge in $bin"
log=$(mktemp "${TMPDIR:-/tmp}/gate-tools.XXXXXX") || exit 2
if ! GOBIN=$bin forge tools install --force protoc-gen-go protoc-gen-connect-go goimports >"$log" 2>&1; then
  cat "$log" >&2
  rm -f "$log"
  unproven "forge tools install could not provision the codegen tools (above)"
fi
rm -f "$log"

m=$(missing "${required_tools[@]}")
[[ -z $m ]] || unproven "required tool(s) still not on PATH after provisioning: $m"
echo "gate-tools: every tool the lanes need resolves ($bin first on PATH)"
