#!/usr/bin/env bash
# openapi-generate.sh — write the OpenAPI 3 document of Reliant Engine's API,
# reliant.engine.v1, to openapi/engine.yaml (dev-docs/design/reliant-engine.md
# D5: Connect plus REST, with a published OpenAPI document).
#
# `forge generate` runs it as the `openapi-engine` hook (forge.yaml
# generate.hooks), so `forge ci verify-generated` is its drift gate. The
# document is a projection of proto/reliant/engine/v1: never edit it, edit the
# protos. Paths are the REST URLs the google.api.http annotations declare
# (/engine/v1/...), which the API serves through vanguard.
#
# Why a hook and not forge.yaml's `api.openapi`: forge discovers only
# proto/services/<svc>/ (forge#3239 adds `api.openapi_specs` for any proto
# path). Once reliant's forge pin includes it, this hook becomes
#   api: {openapi: true, openapi_specs: [{name: engine, path: proto/reliant/engine/v1}]}
# and this script goes.
#
# openapi/engine.base.yaml is the document's hand-written part (its title and
# description), merged in by the plugin's base option.
#
# The plugin is protoc-gen-connect-openapi at forge's pin
# (openAPIPluginPinnedVersion), built in its own module graph with `go install
# pkg@version` so it adds nothing to reliant's go.mod; buf is go.mod's pin, run
# the way scripts/proto-generate-atomic.sh runs it. The template is written
# into a scratch directory, so no buf.gen*.yaml at the root names a plugin
# outside go.mod (internal/buildmode/buf_plugin_pins_test.go).
set -euo pipefail

OPENAPI_PLUGIN_VERSION=v0.30.0

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$repo_root"
mkdir -p tmp
staging=$(mktemp -d "$repo_root/tmp/openapi-generate.XXXXXX")
trap 'rm -rf "$staging"' EXIT

GOBIN="$staging/bin" GOWORK=off GOFLAGS=-trimpath \
  go install "connectrpc.com/protoc-gen-connect-openapi@${OPENAPI_PLUGIN_VERSION}"

cat >"$staging/buf.gen.openapi.yaml" <<EOF
version: v2
managed:
  enabled: false
inputs:
  - directory: proto
    paths:
      - proto/reliant/engine/v1
plugins:
  - local: $staging/bin/protoc-gen-connect-openapi
    out: openapi
    strategy: all
    opt:
      - format=yaml
      - path=engine.yaml
      - base=$repo_root/openapi/engine.base.yaml
EOF

if [[ -n "${BUF:-}" ]]; then
  read -r -a buf <<<"$BUF"
else
  buf_version=$(GOWORK=off go list -m -f '{{.Version}}' github.com/bufbuild/buf)
  buf=(env GOWORK=off GOFLAGS=-trimpath go run "github.com/bufbuild/buf/cmd/buf@${buf_version}")
fi
"${buf[@]}" --timeout "${BUF_TIMEOUT:-10m}" generate --template "$staging/buf.gen.openapi.yaml" -o "$staging/out"

spec="$staging/out/openapi/engine.yaml"
if [[ ! -s "$spec" ]]; then
  echo "openapi-generate: buf generate succeeded but wrote no openapi/engine.yaml; leaving the existing spec untouched" >&2
  exit 1
fi
mkdir -p openapi
mv "$spec" openapi/engine.yaml
