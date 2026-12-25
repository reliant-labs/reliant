#!/usr/bin/env bash
# voice-e2e.sh — voice calls' DEV-ONLY live E2E
# (src/components/Voice/__live__/*.live.ts, vitest.voice-live.config.ts)
# against a RUNNING control-plane dev stack (`forge env up dev` in the
# control-plane checkout, with this reliant checkout beside it as ../reliant).
#
#   frontends/web/scripts/voice-e2e.sh [control-plane-dir] [--voice-chat-only | --limits]
#
# --limits runs the server's limits instead (voiceLimitsLive.live.ts): the
# concurrent-call limit, and a live call cut off when its wallet is set to a
# tiny balance in the stack's dev database (restored afterwards). After every
# run the script prints the user's voice_sessions rows and their wallet
# charges, and checks each charge is Deepgram's cost at the recorded rates,
# with no markup (speech is pass-through).
#
# It signs in as the dev owner (a dev HS256 token from control-plane's
# `auth mint-dev-token`, the sign-in dev accepts: docs/runbooks/deploy-e2e.md),
# mints a one-hour LiteLLM key for the test's own Deepgram TTS of the "user's"
# speech (the compose LiteLLM's master key), then runs the tests. The user
# needs a machine, a project and a funded wallet (dev-docs/design/assistant/
# voice.md, "Running it in dev"). Nothing it
# reads is printed. The JSON report lands in $VOICE_E2E_REPORT (default: a
# temp file, printed at the end).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cp_dir="$here/../../../control-plane"
only=""
dir_set=""
for arg in "$@"; do
  case "$arg" in
    --voice-chat-only|--limits)
      [ -z "$only" ] || { echo "voice-e2e: specify only one mode" >&2; exit 1; }
      only=$arg ;;
    -*) echo "voice-e2e: unknown option $arg" >&2; exit 1 ;;
    *)
      [ -z "$dir_set" ] || { echo "voice-e2e: specify only one directory" >&2; exit 1; }
      cp_dir=$arg
      dir_set=1 ;;
  esac
done
cp_dir="$(cd "$cp_dir" && pwd)"
sub=${VOICE_E2E_SUB:-27fc6b17-0d71-4684-9643-2c337b91b4a0} # grants.yaml's dev owner: has a machine plan

cfg() { # cfg <workload> <VAR>
  reliant forge env config dev -C "$cp_dir" --workload "$1" 2>/dev/null | awk -v k="$2" '$1 == k {print $2}'
}
api_port=$(cfg reliant-api-server GRPC_PORT)
cp_port=$(cfg admin-server PORT)
litellm_url=$(cfg admin-server LITELLM_URL)
[ -n "$api_port" ] && [ -n "$cp_port" ] && [ -n "$litellm_url" ] || { echo "voice-e2e: could not resolve the stack's ports from $cp_dir" >&2; exit 1; }

token=$(cd "$cp_dir" && go run ./cmd/control-plane auth mint-dev-token --sub "$sub" --ttl 2h 2>/dev/null)
[ -n "$token" ] || { echo "voice-e2e: could not mint a dev token" >&2; exit 1; }
# The page does this at sign-in: the user's "Reliant" provider (their gateway key).
curl -s -o /dev/null -X POST "http://localhost:$api_port/reliant.v1.SettingsService/SyncReliantProvider" \
  -H 'Content-Type: application/json' -H "Authorization: Bearer $token" -d '{}'

# The stack's control-plane database (dev's compose Postgres), for the
# limits run's wallet and the metering summary.
cp_db=$(reliant forge env config dev -C "$cp_dir" --workload admin-server 2>/dev/null | awk '$1 == "DATABASE_URL" {print $2}' | sed -E 's|.*/([^/?]+)\?.*|\1|')
psqlq() { docker exec -i control-plane-postgres-1 psql -U postgres -d "$cp_db" -v ON_ERROR_STOP=1 -At "$@"; }
org=$(psqlq -c "SELECT m.org_id FROM controlplane.users u JOIN controlplane.org_memberships m ON m.user_id = u.id WHERE u.external_id = '$sub' ORDER BY m.created_at LIMIT 1")
since=$(psqlq -c "SELECT now()")
# Socket closure precedes the final checkpoint. Observe durable teardown,
# not a handshake or an assumed cleanup duration (also used before billing).
wait_sessions() {
  local deadline=$((SECONDS + 60))
  while [ "$(psqlq -c "SELECT count(*) FROM controlplane.voice_sessions WHERE org_id = '$org' AND started_at >= '$since' AND ended_at IS NULL")" != "0" ]; do
    [ "$SECONDS" -lt "$deadline" ] || { echo "voice-e2e: sessions did not finalize" >&2; return 1; }
    sleep 0.1
  done
}
export cp_db org since
export -f psqlq wait_sessions
export VOICE_E2E_WAIT_RELEASE=wait_sessions

files=(src/components/Voice/__live__/voiceChatLive.live.ts)
key=""
if [ "$only" = "--limits" ]; then
  files=(src/components/Voice/__live__/voiceLimitsLive.live.ts)
  [ -n "$org" ] || { echo "voice-e2e: no org for $sub in $cp_db" >&2; exit 1; }
  saved=$(psqlq -c "SELECT balance_cents || ' ' || balance_usd_micros || ' ' || balance_usd_nanos FROM controlplane.wallets WHERE org_id = '$org'")
  read -r c0 m0 n0 <<<"$saved"
  # $0.0001: enough to admit the call, drained by its first speech charge.
  export VOICE_E2E_DRAIN="docker exec control-plane-postgres-1 psql -U postgres -d $cp_db -qAtc \"UPDATE controlplane.wallets SET balance_cents = 0, balance_usd_micros = 100, balance_usd_nanos = 100000 WHERE org_id = '$org'\""
  restore() { psqlq -c "UPDATE controlplane.wallets SET balance_cents = $c0, balance_usd_micros = $m0, balance_usd_nanos = $n0 WHERE org_id = '$org'" >/dev/null && echo "wallet restored"; }
  trap restore EXIT
  export VOICE_E2E_MAX_CONCURRENT=$(cfg admin-server VOICE_MAX_CONCURRENT_SESSIONS)
elif [ "$only" != "--voice-chat-only" ]; then
  files=(src/components/Voice/__live__/voiceLive.live.ts)
  master=$(docker inspect control-plane-litellm-1 --format '{{range .Config.Env}}{{println .}}{{end}}' | sed -n 's/^LITELLM_MASTER_KEY=//p')
  [ -n "$master" ] || { echo "voice-e2e: no LiteLLM master key on the compose litellm" >&2; exit 1; }
  key=$(curl -s -X POST "$litellm_url/key/generate" -H "Authorization: Bearer $master" -H 'Content-Type: application/json' \
    -d '{"duration":"1h","max_budget":1,"models":["aura-2-thalia-en","deepgram/aura-2-thalia-en"],"metadata":{"purpose":"voice-e2e synthetic user speech"}}' | jq -r '.key // empty')
  [ -n "$key" ] || { echo "voice-e2e: LiteLLM did not mint a key" >&2; exit 1; }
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

# Chat-only exercises tools and transcripts without opening speech sessions.
if [ "$only" = "--voice-chat-only" ]; then
  exit "$rc"
fi

# Metering: every voice session this run started, and what it charged. The
# cost is recomputed from the row's recorded usage and its own rates
# (internal/db VoiceSpeechCostUSDNanos): ms × per-minute / 60000 + chars ×
# per-1K / 1000, rounded half up to the nano. Speech is pass-through (owner
# ruling 2026-12-22: the card fee is the service fee taken at wallet top-up),
# so the expected bill carries no markup and a session that recorded one fails.
[ -n "$org" ] || { echo "voice-e2e: no billing org" >&2; exit 1; }
wait_sessions
# Preserve integer nanos as strings for exact reconciliation, and distinguish
# an absent ledger sample from a legitimate zero charge.
psqlq -c "
  SELECT coalesce(json_agg(r), '[]'::json) FROM (
    SELECT s.id, s.end_reason, s.ended_at, s.waived,
           round(s.stt_audio_ms::numeric * s.stt_usd_nanos_per_minute / 60000 + s.tts_characters::numeric * s.tts_usd_nanos_per_1k_chars / 1000)::text AS expected,
           s.billed_usd_nanos::text AS billed, s.charged_usd_nanos::text AS charged, s.charges,
           (SELECT (-sum(e.amount_usd_nanos))::text FROM controlplane.wallet_ledger_entries e
             WHERE e.org_id = s.org_id AND e.metadata->>'session_id' = s.id) AS ledger
      FROM controlplane.voice_sessions s
     WHERE s.org_id = '$org' AND s.started_at >= '$since'
     ORDER BY s.started_at
  ) r" | node scripts/voice-reconcile.mjs "$only" || rc=1
exit $rc
