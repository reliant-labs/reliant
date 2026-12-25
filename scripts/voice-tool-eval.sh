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
# The dev gateway's Google quota is prod's, so eval_limits_test.go holds a run
# back: 2 conversations at once (VOICE_EVAL_CONCURRENCY), one run at a time on a
# machine, and $10 in 24 hours over all runs (VOICE_EVAL_DAY_BUDGET; a pass over
# every case costs about $7 on Haiku). Five quota refusals (429) end the run.
# What was not asked is reported as not run, in no score, and fails the script.
#
# With VOICE_EVAL_URL and VOICE_EVAL_KEY set it uses that OpenAI-compatible
# gateway. Otherwise it uses control-plane's dev LiteLLM (docker compose), with
# a key for those two models that lasts 3 hours and is deleted afterwards. To
# mint it, it takes LITELLM_MASTER_KEY from your environment, else the dev value
# in control-plane's docker-compose.yml. No key is ever printed.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

prod_project=reliant-labs-475814
project=""
VOICE_EVAL_URL=${VOICE_EVAL_URL:-http://localhost:4000}
if [ "$VOICE_EVAL_URL" = http://localhost:4000 ]; then
  # The one variable asked for: the container's others hold credentials.
  project=$(docker inspect control-plane-litellm-1 --format '{{range .Config.Env}}{{$v := split . "="}}{{if eq (index $v 0) "VERTEX_PROJECT"}}{{index $v 1}}{{end}}{{end}}' 2>/dev/null || true)
fi
echo "voice-tool-eval: Google project: ${project:-unknown}" >&2
if [ "$project" = "$prod_project" ]; then
  echo "voice-tool-eval: WARNING: prod uses this project. Every request here takes from prod's quota, and one refused here may mean one refused there." >&2
elif [ -z "$project" ]; then
  echo "voice-tool-eval: WARNING: cannot tell whether prod shares this gateway's quota." >&2
fi

if [ -z "${VOICE_EVAL_KEY:-}" ]; then
  master=${LITELLM_MASTER_KEY:-sk-control-plane-litellm-dev}
  # Keep credentials out of curl's argv: headers and bodies use pipe FDs.
  VOICE_EVAL_KEY=$(curl -sf -X POST "$VOICE_EVAL_URL/key/generate" \
    -H @<(printf 'Authorization: Bearer %s\nContent-Type: application/json\n' "$master") \
    --data-binary @<(printf '{"duration":"3h","max_budget":%s,"models":["claude-haiku-4-5","claude-sonnet-5-5"],"metadata":{"purpose":"voice tool-choice evaluation"}}' "${VOICE_EVAL_DAY_BUDGET:-10}") | jq -r '.key // empty') || true
  [ -n "$VOICE_EVAL_KEY" ] || { echo "voice-tool-eval: $VOICE_EVAL_URL minted no key: is the dev LiteLLM up, and LITELLM_MASTER_KEY its key? Or set VOICE_EVAL_URL and VOICE_EVAL_KEY" >&2; exit 1; }
  drop_key() {
    curl -s -o /dev/null -X POST "$VOICE_EVAL_URL/key/delete" \
      -H @<(printf 'Authorization: Bearer %s\nContent-Type: application/json\n' "$master") \
      --data-binary @<(printf '{"keys":["%s"]}' "$VOICE_EVAL_KEY") || true
  }
  trap drop_key EXIT
fi

VOICE_EVAL_URL="$VOICE_EVAL_URL" VOICE_EVAL_KEY="$VOICE_EVAL_KEY" VOICE_EVAL_RUNS="${1:-1}" \
  go test -tags voiceeval -count=1 -timeout 170m -run '^TestToolChoice$' -v ./internal/handlers/light_tool
