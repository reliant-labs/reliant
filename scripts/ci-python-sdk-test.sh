#!/usr/bin/env bash
# Run the Python SDK's tests (sdk/python, the reliant-forge package).
#
#   scripts/ci-python-sdk-test.sh [BASE]
#
# ci.yml's checks job runs it with no BASE: always, about 15s (a venv, the
# OpenTelemetry API and SDK, pytest). scripts/ci-premerge.sh (`task ci`) passes
# its diff base, and the step is N/A (exit 4) when the diff touches neither
# sdk/python nor pkg/observe/genai, whose testdata/ holds the golden vectors
# and the attribute contract the package is held to.
#
# WHY IN THE MERGE TIER. The tests replay pkg/observe/genai/testdata/
# sdk_vectors.json, which the Go package's tests (TestSDKVectors) and
# web-runtime's (src/genai.test.ts) replay too: a change to the Go helpers that
# updates the vectors fails here until the Python helpers agree, before it
# merges rather than at the next publish.
#
# The venv lives under $PYTHON_SDK_VENV (default: a fresh temp dir), so a run
# never installs into the machine's Python. Needs python3 >= 3.9 with venv.
#
# EXTRAS. $PYTHON_SDK_EXTRAS names the package extras to install (default
# `test`: the core and GenAI tests, ~15s). `task ci`'s python-sdk step (the
# pre-merge gate, which runs this only for a change to sdk/python or
# pkg/observe/genai) and ci.yml's checks job set `test,torch,hf,lightning,ray`,
# so the torch tests, the Hugging Face Trainer and PyTorch Lightning callback
# tests and the Ray Train test run too (CPU torch from PyTorch's CPU wheel
# index: about two minutes and 1.3 GB more; ray[train] about 40s and 0.6 GB
# more, and its two-worker run about 25s). Without an extra those tests skip,
# so a run with no extras stays at ~15s.
set -euo pipefail
root=$(git rev-parse --show-toplevel)
cd "$root"

if [[ -n "${1:-}" ]] && git diff --quiet "$1" HEAD -- sdk/python pkg/observe/genai; then
  echo "N/A: the diff from $1 touches neither sdk/python nor pkg/observe/genai"
  exit 4
fi

command -v python3 >/dev/null 2>&1 || { echo "SKIP: python3 is not on PATH"; exit 3; }
venv=${PYTHON_SDK_VENV:-$(mktemp -d "${TMPDIR:-/tmp}/forge-python-sdk.XXXXXX")/venv}
[[ -x "$venv/bin/python" ]] || python3 -m venv "$venv"
extras=${PYTHON_SDK_EXTRAS:-test}
index=()
[[ $extras == test ]] || index=(--extra-index-url https://download.pytorch.org/whl/cpu)
"$venv/bin/python" -m pip install --quiet --disable-pip-version-check -e "sdk/python[$extras]" ${index[@]+"${index[@]}"}
cd sdk/python
exec "$venv/bin/python" -m pytest -q
