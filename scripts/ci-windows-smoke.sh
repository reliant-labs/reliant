#!/usr/bin/env bash
# End-to-end smoke for the Windows CI job: scaffold the smallest project and
# render its dev env. `forge env render` is the proof that the purego KCL
# bridge works — it loads KCL's native library (kcl.dll on Windows) that forge
# extracts on first use. Needs `forge` on PATH, and `go` to provision `buf`
# when it is absent. bash is only the CI driver; forge itself does not depend
# on it.
#
# Runs anywhere with a cgo-free forge, so the exact sequence can be dry-run
# locally: CGO_ENABLED=0 go install ./cmd/forge && scripts/ci-windows-smoke.sh
set -euo pipefail

# buf is provisioned HERE, after the job's -short tier has run, rather than as
# a workflow step before it: the tests rely on buf being absent so that the
# ones needing it skip (see the Windows job's header in ci.yml). It lands in
# GOBIN, the directory `go install ./cmd/forge` already put on PATH for forge.
if ! command -v buf >/dev/null 2>&1; then
  go install github.com/bufbuild/buf/cmd/buf@v1.71.0
fi

# A -trimpath binary cannot infer its source checkout after we leave it.
forge_root=$(git rev-parse --show-toplevel)
work=$(mktemp -d)
# `|| true`: a virus scanner still holding kcl.dll must not fail the smoke.
trap 'rm -rf "$work" || true' EXIT
cd "$work"

# NOT --skip-tools: render needs generate's output. deploy/kcl/dev/main.k
# imports config_gen, which `forge generate` writes from the proto/config
# descriptor, so buf and its protoc plugins (installed here by `project new`
# with `go install`) are as much a render prerequisite as kcl. Without them
# generate rolls back and render dies on `CannotFindModule config_gen`.
# --service api avoids frontends (no npm). --link-forge: the forge under test
# is built from this checkout, so the scaffold must compile forge from it.
forge project new smoke --kind service --mod github.com/e2e/smoke --service api --link-forge --forge-root "$forge_root"
cd smoke
# On Windows forge extracts KCL's library under %TEMP%\kcl. This render gets an
# empty %TEMP% of its own, so a library found there is one it extracted, not
# one a test left behind earlier in the job.
mkdir "$work/temp"
TEMP="$work/temp" forge env render dev

# Windows only: render must have extracted the library into forge's own entry
# in the default location, %TEMP%\kcl\libkcl@<version>-... (docs/install.md
# documents it). KCL_LIB_HOME is deliberately unset so this checks the default
# path.
case "$(uname -s)" in
  MINGW* | MSYS* | CYGWIN*)
    if [[ -n "${KCL_LIB_HOME:-}" ]]; then
      echo "::error::KCL_LIB_HOME is set; this smoke must exercise the default %TEMP%\\kcl path"
      exit 1
    fi
    dll=("$work"/temp/kcl/libkcl@*/kcl.dll)
    if [[ ! -f "${dll[0]}" ]]; then
      echo "::error::the render did not extract kcl.dll to %TEMP%\\kcl\\libkcl@<version>-..."
      ls -laR "$work/temp" || true
      exit 1
    fi
    echo "kcl.dll extracted to ${dll[0]}"
    ;;
esac
echo "windows smoke ok"
