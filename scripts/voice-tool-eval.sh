#!/usr/bin/env bash
# voice-tool-eval.sh — whether the voice agent's model picks the right light
# tool (internal/handlers/light_tool/tool_choice_eval_test.go).
#
#   scripts/voice-tool-eval.sh [runs]      # default 1; more runs average out luck
#
# It plays testdata/tool_choice_cases.yaml against the real tool list and
# instructions, in the prompt the app sends (app_prompt_test.go), on the
# gateway's first `fast` model, and prints accuracy for the core list, core +
# Reliant Cloud, everything connected, requests for an app that is not
# connected, and calls in an ordinary chat. A stronger model then reads every
# conversation for false claims: something the agent said it did and never
# called a tool for; a tool call written out as text, which would be read aloud,
# is counted too. VOICE_EVAL_OUT=<file> saves the conversations.
# VOICE_EVAL_CASES=<regexp> picks cases by id, and VOICE_EVAL_LISTS=<regexp>
# lists by name. VOICE_EVAL_TEMPERATURE=<n> sets the temperature; without it
# none is sent. VOICE_EVAL_TAG=moderate asks that tag's first gateway model
# instead, and VOICE_EVAL_RULES=<file> gives the calls that file as the project's
# reliant.md. A DEV script: it calls live models, which costs money, and is
# part of no gate.
#
# With VOICE_EVAL_URL and VOICE_EVAL_KEY set it uses that OpenAI-compatible
# gateway. Otherwise it uses control-plane's dev LiteLLM (docker compose), with
# a one-hour key for those two models and a $15 cap, deleted afterwards. The key
# is never printed.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

if [ -z "${VOICE_EVAL_KEY:-}" ]; then
  VOICE_EVAL_URL=${VOICE_EVAL_URL:-http://localhost:4000}
  master=$(docker inspect control-plane-litellm-1 --format '{{range .Config.Env}}{{println .}}{{end}}' | sed -n 's/^LITELLM_MASTER_KEY=//p')
  [ -n "$master" ] || { echo "voice-tool-eval: no dev LiteLLM; set VOICE_EVAL_URL and VOICE_EVAL_KEY" >&2; exit 1; }
  # Keep credentials out of curl's argv: headers and bodies use pipe FDs.
  VOICE_EVAL_KEY=$(curl -sf -X POST "$VOICE_EVAL_URL/key/generate" \
    -H @<(printf 'Authorization: Bearer %s\nContent-Type: application/json\n' "$master") \
    --data-binary @<(printf '%s' '{"duration":"1h","max_budget":15,"models":["claude-haiku-4-5","claude-sonnet-5-5"],"metadata":{"purpose":"voice tool-choice evaluation"}}') | jq -r '.key // empty')
  [ -n "$VOICE_EVAL_KEY" ] || { echo "voice-tool-eval: LiteLLM did not mint a key" >&2; exit 1; }
  drop_key() {
    curl -s -o /dev/null -X POST "$VOICE_EVAL_URL/key/delete" \
      -H @<(printf 'Authorization: Bearer %s\nContent-Type: application/json\n' "$master") \
      --data-binary @<(printf '{"keys":["%s"]}' "$VOICE_EVAL_KEY") || true
  }
  trap drop_key EXIT
fi

VOICE_EVAL_URL="$VOICE_EVAL_URL" VOICE_EVAL_KEY="$VOICE_EVAL_KEY" VOICE_EVAL_RUNS="${1:-1}" \
  go test -tags voiceeval -count=1 -timeout 40m -run '^TestToolChoice$' -v ./internal/handlers/light_tool
