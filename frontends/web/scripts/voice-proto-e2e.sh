#!/usr/bin/env bash
# voice-proto-e2e.sh — the DEV-ONLY voice prototype's live E2E
# (src/components/VoiceProto/__live__/*.live.ts, vitest.voice-live.config.ts)
# against a RUNNING control-plane dev stack (`forge env up dev` in the
# control-plane checkout, with this reliant checkout beside it as ../reliant).
#
#   frontends/web/scripts/voice-proto-e2e.sh [control-plane-dir] [--backing-chat-only]
#
# It signs in as the dev owner (a dev HS256 token from control-plane's
# `auth mint-dev-token`, the sign-in dev accepts: docs/runbooks/deploy-e2e.md),
# mints a one-hour LiteLLM key for the test's own Deepgram TTS of the "user's"
# speech (the compose LiteLLM's master key), then runs the tests. The user
# needs a machine and a project (VOICE_RUN.md sets them up once). Nothing it
# reads is printed. The JSON report lands in $VOICE_E2E_REPORT (default: a
# temp file, printed at the end).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cp_dir="$(cd "${1:-$here/../../../control-plane}" && pwd)"
only=${2:-}
sub=${VOICE_E2E_SUB:-27fc6b17-0d71-4684-9643-2c337b91b4a0} # grants.yaml's dev owner: has a machine plan

cfg() { # cfg <workload> <VAR>
  reliant forge env config dev -C "$cp_dir" --workload "$1" 2>/dev/null | awk -v k="$2" '$1 == k {print $2}'
}
api_port=$(cfg reliant-api-server GRPC_PORT)
cp_port=$(cfg admin-server PORT)
litellm_url=$(cfg admin-server LITELLM_URL)
[ -n "$api_port" ] && [ -n "$cp_port" ] && [ -n "$litellm_url" ] || { echo "voice-proto-e2e: could not resolve the stack's ports from $cp_dir" >&2; exit 1; }

token=$(cd "$cp_dir" && go run ./cmd/control-plane auth mint-dev-token --sub "$sub" --ttl 2h 2>/dev/null)
[ -n "$token" ] || { echo "voice-proto-e2e: could not mint a dev token" >&2; exit 1; }
# The page does this at sign-in: the user's "Reliant" provider (their gateway key).
curl -s -o /dev/null -X POST "http://localhost:$api_port/reliant.v1.SettingsService/SyncReliantProvider" \
  -H 'Content-Type: application/json' -H "Authorization: Bearer $token" -d '{}'

files=(src/components/VoiceProto/__live__/delegateLive.live.ts)
key=""
if [ "$only" != "--backing-chat-only" ]; then
  files=(src/components/VoiceProto/__live__/voiceLive.live.ts)
  master=$(docker inspect control-plane-litellm-1 --format '{{range .Config.Env}}{{println .}}{{end}}' | sed -n 's/^LITELLM_MASTER_KEY=//p')
  [ -n "$master" ] || { echo "voice-proto-e2e: no LiteLLM master key on the compose litellm" >&2; exit 1; }
  key=$(curl -s -X POST "$litellm_url/key/generate" -H "Authorization: Bearer $master" -H 'Content-Type: application/json' \
    -d '{"duration":"1h","max_budget":1,"models":["aura-2-thalia-en","deepgram/aura-2-thalia-en"],"metadata":{"purpose":"voice-proto-e2e synthetic user speech"}}' | jq -r '.key // empty')
  [ -n "$key" ] || { echo "voice-proto-e2e: LiteLLM did not mint a key" >&2; exit 1; }
fi

report=${VOICE_E2E_REPORT:-$(mktemp --suffix=.json)}
cd "$here"
VOICE_E2E=1 VOICE_E2E_API_URL="http://localhost:$api_port" VOICE_E2E_WS_URL="ws://localhost:$cp_port/v1/voice/session" \
VOICE_E2E_TOKEN="$token" VOICE_E2E_LITELLM_URL="$litellm_url" VOICE_E2E_LITELLM_KEY="$key" VOICE_E2E_REPORT="$report" \
  npx vitest run -c vitest.voice-live.config.ts "${files[@]}" && rc=0 || rc=$?
if [ -n "$key" ]; then
  curl -s -o /dev/null -X POST "$litellm_url/key/delete" -H "Authorization: Bearer $master" -H 'Content-Type: application/json' -d "{\"keys\":[\"$key\"]}" || true
fi
echo "report: $report"
exit $rc
