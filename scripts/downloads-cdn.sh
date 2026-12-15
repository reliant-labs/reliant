#!/usr/bin/env bash
# downloads-cdn.sh — plan or apply the Cloudflare edge config of
# downloads.reliantlabs.io: Cloudflare in front of the `downloads` R2 bucket,
# where every installer, update feed and CLI archive is served from.
#
# THE DEFAULT IS A PLAN: it reads the zone and prints what differs, writing
# nothing. --apply writes only what the plan shows. Design, the reasons for
# each setting, costs and the owner's runbook: dev-docs/downloads-cdn.md.
#
# What it manages, and ONLY this, in the zone reliantlabs.io:
#
#   cache-rules    two Cache Rules in the zone's http_request_cache_settings
#                  ruleset, found by their `ref`, both for this host only:
#                    downloads_all_cacheable        every object is cache
#                      eligible; edge and browser TTL follow origin's
#                      Cache-Control (feeds `max-age=60`); 4xx/5xx not stored
#                    downloads_versioned_immutable  Reliant-<version>-* and
#                      cli/v*: edge TTL a year whatever origin says (objects
#                      published before origin carried `immutable` too);
#                      browser TTL from origin. After the first rule, so it wins.
#                  A rule left by hand that the catch-all FULLY overrides is
#                  deleted (an apply; the plan lists it): it runs before the
#                  catch-all, matches only this host (its expression starts
#                  `http.host eq "downloads.reliantlabs.io"`, ANDed, with no
#                  or/xor), and sets nothing but cache, edge_ttl and
#                  browser_ttl, which the catch-all sets for every request of
#                  the host. Every other rule is left exactly as it is; one
#                  that names this host is listed as a warning saying why.
#   tiered-cache   Tiered Cache with Smart Topology: a cold colo fills from an
#                  upper-tier colo, not from R2.
#   cache-reserve  ONLY with --cache-reserve: Cache Reserve on for the zone, and
#                  the versioned rule marks its objects eligible. Paid per GB
#                  stored and per operation; see the doc before enabling.
#   logpush        one Logpush job, `downloads-reliantlabs-io-http-requests`:
#                  the http_requests dataset filtered to this host, the fields
#                  in LOGPUSH_FIELDS (no IP address), unsampled, to the
#                  destination --logpush-dest names (gs://<bucket>/<path>).
#
# SAFETY:
#   * Plan first; --apply checks every precondition before its first write.
#   * It refuses a zone that is not reliantlabs.io.
#   * The token comes from CLOUDFLARE_API_TOKEN and reaches curl through a
#     config on stdin: never printed, never on a command line.
#   * It deletes only a rule the catch-all fully overrides (above), and never
#     replaces the cache ruleset (only creates it when the zone has none).
#
# Usage:
#   CLOUDFLARE_API_TOKEN=... scripts/downloads-cdn.sh                      # plan
#   CLOUDFLARE_API_TOKEN=... scripts/downloads-cdn.sh --apply \
#       --logpush-dest 'gs://<bucket>/downloads/{DATE}'
#   ... --skip logpush           # everything but Logpush (repeatable, or a,b)
#   ... --cache-reserve          # also Cache Reserve (cost: see the doc)
#   ... --whoami                 # only the token block below, then exit 0
#   ... --strict                 # an enabled rule after the catch-all, not provably
#                                # for another host, is a CONFLICT: exit 4
#
# --strict is for the drift check (.github/workflows/downloads-cdn.yml): this
# script never edits or deletes another rule, so --apply cannot fix a conflict;
# without --strict only a rule naming this host is listed, as a WARNING, and the
# plan can still say "in sync". A rule needs not name the host to override
# these (`true` does), so --strict counts every one it cannot prove is for
# another host: `http.host eq "<other>"`, alone or ANDed, with no `or`.
#
# The token needs, on the zone reliantlabs.io: Zone Read, Cache Rules Edit,
# Zone Settings Edit (Tiered Cache, Cache Reserve) and Logs Edit; a plan needs
# only their Read halves. Logpush to GCS also needs `gcloud` signed in as
# someone who can read the bucket (the ownership challenge is a file there).
#
# Every run starts with a token block, before its first read: the token's id
# and status (GET /user/tokens/verify, which needs no permission; neither is a
# secret), then one line per probe, `endpoint → HTTP code`, for the zone, the
# cache ruleset and Tiered Cache. A 403 there names what the token lacks, and
# the id says WHICH token the caller holds (a CI secret cannot be read back).
# Nothing purges this host (every un-versioned object lives at most 60s at the
# edge, and a versioned key is write-once), so the token needs no Cache Purge.
#
# Exit: 0 in sync (plan) or applied · 1 an error · 2 usage · 3 plan: changes pending
#       4 --strict: another rule overrides these (checked before 3)
set -euo pipefail

HOST="downloads.reliantlabs.io"
ZONE_NAME="reliantlabs.io"
API="${CLOUDFLARE_API:-https://api.cloudflare.com/client/v4}"
YEAR=31536000
RULE_ALL="downloads_all_cacheable"
RULE_VERSIONED="downloads_versioned_immutable"
LOGPUSH_JOB="downloads-reliantlabs-io-http-requests"
# What a request's log line carries: enough to read throughput (bytes over
# EdgeEnd-EdgeStart), the colo and its upper tier, the cache outcome, origin
# time and the client's country and network. No IP address, no query string,
# no referer, no cookie.
LOGPUSH_FIELDS=(
  EdgeStartTimestamp EdgeEndTimestamp RayID
  ClientRequestHost ClientRequestMethod ClientRequestPath ClientRequestProtocol ClientRequestUserAgent
  ClientCountry ClientASN ClientTCPRTTMs
  EdgeColoCode EdgeResponseStatus EdgeResponseBytes EdgeTimeToFirstByteMs
  CacheCacheStatus CacheResponseBytes CacheTieredFill CacheReserveUsed UpperTierColoID
  OriginResponseStatus OriginResponseDurationMs
)

APPLY=0
CACHE_RESERVE=0
STRICT=0
WHOAMI=0
CONFLICTS=0
CONFLICTS_FILE="$(mktemp)"
LEGACY_FILE="$(mktemp)"
trap 'rm -f "$CONFLICTS_FILE" "$LEGACY_FILE"' EXIT
LOGPUSH_DEST=""
SKIP=","
while [ $# -gt 0 ]; do
  case "$1" in
    --apply) APPLY=1; shift ;;
    --cache-reserve) CACHE_RESERVE=1; shift ;;
    --strict) STRICT=1; shift ;;
    --whoami) WHOAMI=1; shift ;;
    --logpush-dest) LOGPUSH_DEST="${2:?--logpush-dest needs a destination}"; shift 2 ;;
    --skip) SKIP="$SKIP${2:?--skip needs a section},"; shift 2 ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed 's/^# \{0,1\}//; /^set -euo/d'; exit 0 ;;
    *) echo "downloads-cdn: unknown argument: $1" >&2; exit 2 ;;
  esac
done
for s in ${SKIP//,/ }; do
  case "$s" in cache-rules|tiered-cache|cache-reserve|logpush) ;; *) echo "downloads-cdn: --skip $s: not a section (cache-rules, tiered-cache, cache-reserve, logpush)" >&2; exit 2 ;; esac
done
if [ -n "$LOGPUSH_DEST" ] && [[ "$LOGPUSH_DEST" != gs://* ]]; then
  echo "downloads-cdn: --logpush-dest must be gs://<bucket>/<path> (dev-docs/downloads-cdn.md says why GCS)" >&2; exit 2
fi
skipped() { [[ "$SKIP" == *",$1,"* ]]; }
: "${CLOUDFLARE_API_TOKEN:?set CLOUDFLARE_API_TOKEN (see the header for its permissions)}"
command -v jq > /dev/null || { echo "downloads-cdn: jq is not on PATH" >&2; exit 1; }

die() { echo "downloads-cdn: $*" >&2; exit 1; }

# api <method> <path> [json]: the response body; dies on a transport error. The
# caller reads .success. 404s come back as a body too (see get_or_absent).
api() {
  local m="$1" p="$2" d="${3:-}" out
  local -a data=()
  [ -z "$d" ] || data=(-H 'Content-Type: application/json' --data "$d")
  # ${data[@]+...}: bash 3.2 (macOS) calls an empty array unbound under set -u.
  out="$(printf 'header = "Authorization: Bearer %s"\n' "$CLOUDFLARE_API_TOKEN" |
    curl -sS -m 60 -K - -X "$m" ${data[@]+"${data[@]}"} -w '\n%{http_code}' "$API$p")" || die "$m $p: transport error"
  CODE="${out##*$'\n'}"
  BODY="${out%$'\n'*}"
}
# call <method> <path> [json]: like api, and dies unless the API says success.
call() {
  api "$@"
  [ "$(jq -r '.success // false' <<< "$BODY" 2> /dev/null)" = true ] ||
    die "$1 $2: HTTP $CODE: $(jq -c '.errors // .' <<< "$BODY" 2> /dev/null || echo "$BODY")"
}

PENDING=0
ok() { printf '  ok       %s\n' "$*"; }
change() { # change <what>: a difference; returns 0 when this run should write it
  PENDING=$((PENDING + 1))
  if [ "$APPLY" = 1 ]; then printf '  APPLY    %s\n' "$*"; return 0; fi
  printf '  CHANGE   %s\n' "$*"
  return 1
}
warn() { printf '  WARNING  %s\n' "$*"; }

# jq: does every key of $want hold the same value in $have (recursively)? The
# API adds defaults to what it stores, so equality would never hold.
SUBSET='def sub($w; $h): if ($w|type) == "object" then ($h|type) == "object" and all($w|keys[]; . as $k | sub($w[$k]; $h[$k])) else $w == $h end;'

# ---- token: which one, and what it can read (nothing here is secret)
api GET /user/tokens/verify
echo "token id=$(jq -r '.result.id // "?"' <<< "$BODY" 2> /dev/null) status=$(jq -r '.result.status // "?"' <<< "$BODY" 2> /dev/null)$(jq -r '(.result.expires_on // empty | " expires_on=\(.)"), (.result.not_before // empty | " not_before=\(.)")' <<< "$BODY" 2> /dev/null | tr -d '\n')"
probe() { # probe <path>: one line, the path and its HTTP code (and Cloudflare's error codes)
  api GET "$1"
  printf '  probe    GET %s → HTTP %s%s\n' "$1" "$CODE" "$(jq -r 'if .success then "" else " " + ([.errors[]? | "\(.code) \(.message)"] | join("; ")) end' <<< "$BODY" 2> /dev/null)"
}
probe "/user/tokens/verify"
probe "/zones?name=$ZONE_NAME"
pz="$(jq -r '.result[0].id // empty' <<< "$BODY" 2> /dev/null)"
if [ -n "$pz" ]; then
  probe "/zones/$pz/rulesets/phases/http_request_cache_settings/entrypoint"
  probe "/zones/$pz/argo/tiered_caching"
  probe "/zones/$pz/cache/tiered_cache_smart_topology_enable"
else
  echo "  probe    no zone $ZONE_NAME visible: the ruleset and Tiered Cache probes are skipped"
fi
[ "$WHOAMI" = 0 ] || exit 0

# ---- zone
call GET "/zones?name=$ZONE_NAME"
ZONE="$(jq -r '.result[0].id // empty' <<< "$BODY")"
[ -n "$ZONE" ] || die "the token cannot see a zone named $ZONE_NAME"
[ "$(jq -r '.result[0].name' <<< "$BODY")" = "$ZONE_NAME" ] || die "refusing zone $(jq -r '.result[0].name' <<< "$BODY"): this script manages $ZONE_NAME only"
echo "zone $ZONE_NAME ($ZONE) plan=$(jq -r '.result[0].plan.name // "?"' <<< "$BODY") host=$HOST"

# ---- desired cache rules
status_ttl='[{"status_code_range":{"from":400,"to":599},"value":-1}]'
rule_all="$(jq -nc --arg host "$HOST" --arg ref "$RULE_ALL" --argjson st "$status_ttl" '{
  ref: $ref, enabled: true, action: "set_cache_settings",
  description: "downloads: every object cacheable; TTLs follow origin Cache-Control (scripts/downloads-cdn.sh)",
  expression: "(http.host eq \"\($host)\")",
  action_parameters: {cache: true,
    edge_ttl: {mode: "respect_origin", status_code_ttl: $st},
    browser_ttl: {mode: "respect_origin"}}}')"
rule_versioned="$(jq -nc --arg host "$HOST" --arg ref "$RULE_VERSIONED" --argjson st "$status_ttl" \
  --argjson year "$YEAR" --argjson reserve "$CACHE_RESERVE" '{
  ref: $ref, enabled: true, action: "set_cache_settings",
  description: "downloads: versioned objects never change; edge keeps them a year (scripts/downloads-cdn.sh)",
  expression: "(http.host eq \"\($host)\" and ((starts_with(http.request.uri.path, \"/Reliant-\") and not starts_with(http.request.uri.path, \"/Reliant-latest\")) or starts_with(http.request.uri.path, \"/cli/v\")))",
  action_parameters: ({cache: true,
    edge_ttl: {mode: "override_origin", default: $year, status_code_ttl: $st},
    browser_ttl: {mode: "respect_origin"}}
    + (if $reserve == 1 then {cache_reserve: {eligible: true, minimum_file_size: 0}} else {} end))}')"

# ---- read everything first (an apply checks its preconditions before writing)
api GET "/zones/$ZONE/rulesets/phases/http_request_cache_settings/entrypoint"
case "$CODE" in
  200) RULESET="$BODY" ;;
  404) RULESET="" ;;
  *) die "GET cache ruleset: HTTP $CODE: $BODY" ;;
esac
if ! skipped logpush; then
  call GET "/zones/$ZONE/logpush/jobs"
  JOBS="$BODY"
  JOB="$(jq -c --arg n "$LOGPUSH_JOB" '[.result[] | select(.name == $n)][0] // empty' <<< "$JOBS")"
  JOB_DEST="$(jq -r '.destination_conf // empty' <<< "${JOB:-null}")"
  call GET "/zones/$ZONE/logpush/datasets/http_requests/fields"
  missing_fields=""
  for f in "${LOGPUSH_FIELDS[@]}"; do
    jq -e --arg f "$f" '.result | has($f)' <<< "$BODY" > /dev/null || missing_fields="$missing_fields $f"
  done
  [ -z "$missing_fields" ] || die "the http_requests dataset has no field(s)$missing_fields: fix LOGPUSH_FIELDS"
  if [ "$APPLY" = 1 ] && [ -z "$JOB" ] && [ -z "$LOGPUSH_DEST" ]; then
    die "no Logpush job $LOGPUSH_JOB yet: pass --logpush-dest gs://<bucket>/<path> (dev-docs/downloads-cdn.md), or --skip logpush"
  fi
  if [ "$APPLY" = 1 ] && [ -n "$LOGPUSH_DEST" ] && [ "$JOB_DEST" != "$LOGPUSH_DEST" ]; then
    command -v gcloud > /dev/null || die "--logpush-dest is GCS: gcloud must be on PATH to read Cloudflare's ownership challenge"
  fi
fi

# ---- cache rules
if ! skipped cache-rules; then
  echo "cache rules (http_request_cache_settings)"
  if [ -z "$RULESET" ]; then
    if change "create the zone's cache ruleset with $RULE_ALL and $RULE_VERSIONED (the zone has no cache rules)"; then
      call PUT "/zones/$ZONE/rulesets/phases/http_request_cache_settings/entrypoint" \
        "$(jq -nc --argjson a "$rule_all" --argjson v "$rule_versioned" '{rules: [$a, $v]}')"
    fi
  else
    RID="$(jq -r '.result.id' <<< "$RULESET")"
    # A later rule wins, and these are added at the end; a rule already after
    # them overrides them for what it matches.
    # Every other rule naming this host: deleted when the catch-all fully
    # overrides it (LEGACY_FILE, one rule per line), else a warning saying why
    # it is kept. "Fully": it runs before an enabled catch-all of exactly our
    # expression, matches only this host, and sets only what the catch-all sets.
    jq -c --arg host "$HOST" --arg a "$RULE_ALL" --arg v "$RULE_VERSIONED" --argjson want "$rule_all" \
      '(.result.rules // []) as $r | ([$r[].ref] | index($a)) as $ia | ([$r[].ref] | index($v)) as $iv |
       (if $ia == null then null else $r[$ia] end) as $all |
       ($all != null and $all.enabled and $all.expression == $want.expression) as $covering |
       $r | to_entries[] | select((.value.ref // "") != $a and (.value.ref // "") != $v) |
       select(.value.expression // "" | contains($host)) |
       (.value.expression // "" | gsub("^\\s+|\\s+$"; "")) as $e |
       ([$e | capture("^\\(?\\s*http\\.host\\s+(eq|==)\\s+\"(?<h>[^\"]+)\"\\s*(\\)\\s*$|$|\\s+(and|&&)\\s)")] | .[0].h) as $only |
       ((.value.action_parameters // {} | keys) - ["cache", "edge_ttl", "browser_ttl"]) as $extra |
       (if ($covering | not) then "\($a) is not in place as planned yet, so it may not cover it (an apply adds it; the next run judges this rule again)"
        elif .key > $ia then "it runs after \($a), so it overrides it: delete it, or move it before \($a)"
        elif .value.action != "set_cache_settings" then "its action \(.value.action) is not one \($a) overrides"
        elif ($extra | length) > 0 then "it sets \($extra | join(", ")), which \($a) does not"
        elif ($only != $host or ($e | test("\\b(or|xor)\\b|\\|\\||\\^\\^"))) then "its expression may match other hosts"
        else null end) as $why |
       {id: .value.id, label: "\(.value.ref // .value.id) \"\(.value.description // "")\"\(if .value.enabled then "" else " (disabled)" end)",
        params: (.value.action_parameters // {}), expression: $e, why: $why,
        before: ($iv == null or .key < $iv)}' <<< "$RULESET" > "$LEGACY_FILE"
    jq -r 'select(.why != null) | "another rule also matches '"$HOST"': \(.label) \(.params | tojson) on \(.expression); kept: \(.why)"' \
      "$LEGACY_FILE" | while IFS= read -r line; do warn "$line"; done
    # For --strict: every enabled rule that runs after the catch-all (so between
    # the two, overriding the feeds, or after both) and is not PROVABLY for
    # another host. Naming this host is not required: `true`, or a path match,
    # overrides these as surely. Provably another host means the expression is
    # `http.host eq "<other>"`, alone or ANDed with more, with no OR or XOR
    # anywhere (including their symbolic spellings, || and ^^).
    jq -r --arg host "$HOST" --arg a "$RULE_ALL" --arg v "$RULE_VERSIONED" \
      '(.result.rules // []) as $r | ([$r[].ref] | index($a)) as $ia |
       $r | to_entries[] | select($ia != null and .key > $ia and .value.enabled) |
       select((.value.ref // "") != $a and (.value.ref // "") != $v) |
       (.value.expression // "" | gsub("^\\s+|\\s+$"; "")) as $e |
       ([$e | capture("^\\(?\\s*http\\.host\\s+eq\\s+\"(?<h>[^\"]+)\"\\s*(\\)\\s*$|$|\\s+and\\s)")] | .[0].h) as $other |
       select(($other != null and $other != $host and ($e | test("\\b(or|xor)\\b|\\|\\||\\^\\^") | not)) | not) |
       "\(.value.ref // .value.id) \"\(.value.description // "")\" runs after \($a) and may override it for \($host): \($e)"' \
      <<< "$RULESET" > "$CONFLICTS_FILE"
    CONFLICTS="$(wc -l < "$CONFLICTS_FILE" | tr -d ' ')"
    if [ "$STRICT" = 1 ]; then
      while IFS= read -r line; do printf '  CONFLICT %s\n' "$line"; done < "$CONFLICTS_FILE"
    fi
    for want in "$rule_all" "$rule_versioned"; do
      ref="$(jq -r .ref <<< "$want")"
      have="$(jq -c --arg r "$ref" '[.result.rules[]? | select(.ref == $r)][0] // empty' <<< "$RULESET")"
      if [ -z "$have" ]; then
        # The versioned rule must come after the catch-all, so it wins for its
        # paths: add the catch-all before it when it is already there.
        pos='{}'
        if [ "$ref" = "$RULE_ALL" ]; then
          vid="$(jq -r --arg r "$RULE_VERSIONED" '[.result.rules[]? | select(.ref == $r)][0].id // empty' <<< "$RULESET")"
          [ -z "$vid" ] || pos="$(jq -nc --arg id "$vid" '{position: {before: $id}}')"
        fi
        if change "add rule $ref: $(jq -c '.action_parameters' <<< "$want")"; then
          call POST "/zones/$ZONE/rulesets/$RID/rules" "$(jq -c --argjson p "$pos" '. + $p' <<< "$want")"
        fi
      elif jq -e -n --argjson w "$want" --argjson h "$have" "$SUBSET sub(\$w; \$h)" > /dev/null; then
        ok "rule $ref"
      else
        if change "update rule $ref: have $(jq -c '{expression, enabled, action_parameters}' <<< "$have"), want $(jq -c '{expression, enabled, action_parameters}' <<< "$want")"; then
          call PATCH "/zones/$ZONE/rulesets/$RID/rules/$(jq -r .id <<< "$have")" "$want"
        fi
      fi
    done
    # Rules the catch-all fully overrides: deleted (by id; nothing else is).
    while IFS= read -r legacy; do
      if change "delete rule $(jq -r .label <<< "$legacy"): $RULE_ALL fully overrides it ($(jq -c .params <<< "$legacy") on $(jq -r .expression <<< "$legacy"))"; then
        call DELETE "/zones/$ZONE/rulesets/$RID/rules/$(jq -r .id <<< "$legacy")"
      fi
    done < <(jq -c 'select(.why == null)' "$LEGACY_FILE")
    # Order: the versioned rule after the catch-all (a later rule wins).
    ia="$(jq -r --arg r "$RULE_ALL" '[.result.rules[]?.ref] | index($r) // empty' <<< "$RULESET")"
    iv="$(jq -r --arg r "$RULE_VERSIONED" '[.result.rules[]?.ref] | index($r) // empty' <<< "$RULESET")"
    if [ -n "$ia" ] && [ -n "$iv" ] && [ "$ia" -gt "$iv" ]; then
      if change "move rule $RULE_VERSIONED after $RULE_ALL (a later rule wins)"; then
        have="$(jq -c --arg r "$RULE_VERSIONED" '[.result.rules[] | select(.ref == $r)][0]' <<< "$RULESET")"
        aid="$(jq -r --arg r "$RULE_ALL" '[.result.rules[] | select(.ref == $r)][0].id' <<< "$RULESET")"
        call PATCH "/zones/$ZONE/rulesets/$RID/rules/$(jq -r .id <<< "$have")" \
          "$(jq -c --argjson w "$rule_versioned" --arg id "$aid" -n '$w + {position: {after: $id}}')"
      fi
    fi
  fi
  call GET "/zones/$ZONE/settings/browser_cache_ttl"
  echo "  info     zone Browser Cache TTL is $(jq -r '.result.value' <<< "$BODY")s; both rules set browser TTL from origin, so it no longer applies to $HOST"
fi

# ---- tiered cache
if ! skipped tiered-cache; then
  echo "tiered cache"
  for s in "argo/tiered_caching" "cache/tiered_cache_smart_topology_enable"; do
    call GET "/zones/$ZONE/$s"
    v="$(jq -r '.result.value' <<< "$BODY")"
    if [ "$v" = on ]; then
      ok "$s on"
    elif change "$s: $v -> on"; then
      call PATCH "/zones/$ZONE/$s" '{"value":"on"}'
    fi
  done
fi

# ---- cache reserve
if [ "$CACHE_RESERVE" = 1 ] && ! skipped cache-reserve; then
  echo "cache reserve (paid: dev-docs/downloads-cdn.md)"
  call GET "/zones/$ZONE/cache/cache_reserve"
  v="$(jq -r '.result.value' <<< "$BODY")"
  if [ "$v" = on ]; then
    ok "cache_reserve on"
  elif change "cache_reserve: $v -> on"; then
    call PATCH "/zones/$ZONE/cache/cache_reserve" '{"value":"on"}'
  fi
fi

# ---- logpush
if ! skipped logpush; then
  echo "logpush ($LOGPUSH_JOB)"
  filter="$(jq -nc --arg host "$HOST" '{where: {and: [{key: "ClientRequestHost", operator: "eq", value: $host}]}} | tojson')"
  want_job="$(jq -nc --arg name "$LOGPUSH_JOB" --argjson filter "$filter" --args '{
    name: $name, dataset: "http_requests", enabled: true, filter: $filter,
    output_options: {field_names: $ARGS.positional, output_type: "ndjson", timestamp_format: "rfc3339ms",
      sample_rate: 1, "CVE-2021-44228": false}}' "${LOGPUSH_FIELDS[@]}")"
  dest="${LOGPUSH_DEST:-$JOB_DEST}"
  # ownership <dest>: Cloudflare writes a challenge file to the destination;
  # its contents prove we own it.
  ownership() {
    local bucket file
    call POST "/zones/$ZONE/logpush/ownership" "$(jq -nc --arg d "$1" '{destination_conf: $d}')"
    file="$(jq -r '.result.filename' <<< "$BODY")"
    bucket="${1#gs://}"; bucket="${bucket%%/*}"
    gcloud storage cat "gs://$bucket/${file#/}" || die "cannot read the ownership challenge gs://$bucket/${file#/}: is logpush@cloudflare-data.iam.gserviceaccount.com a Storage Object Admin on the bucket?"
  }
  if [ -z "$JOB" ]; then
    if [ -z "$dest" ]; then
      change "create the job: no destination yet (pass --logpush-dest gs://<bucket>/<path>)" || true
    elif change "create the job to $dest: fields ${LOGPUSH_FIELDS[*]}"; then
      token="$(ownership "$dest")"
      call POST "/zones/$ZONE/logpush/jobs" \
        "$(jq -c --arg d "$dest" --arg t "$token" '. + {destination_conf: $d, ownership_challenge: $t}' <<< "$want_job")"
    fi
  else
    jid="$(jq -r .id <<< "$JOB")"
    have_dest="$JOB_DEST"
    same="$(jq -n --argjson w "$want_job" --argjson h "$JOB" "$SUBSET sub(\$w; \$h)")"
    if [ "$same" = true ] && [ "$have_dest" = "$dest" ]; then
      ok "job $jid to $have_dest"
    elif change "update job $jid: destination $have_dest -> $dest, $(jq -c '{enabled, filter, output_options}' <<< "$want_job")"; then
      body="$want_job"
      if [ "$have_dest" != "$dest" ]; then
        token="$(ownership "$dest")"
        body="$(jq -c --arg d "$dest" --arg t "$token" '. + {destination_conf: $d, ownership_challenge: $t}' <<< "$body")"
      fi
      # A PUT replaces output_options whole, so it always carries all of it.
      call PUT "/zones/$ZONE/logpush/jobs/$jid" "$(jq -c 'del(.dataset)' <<< "$body")"
    fi
  fi
fi

if [ "$STRICT" = 1 ] && [ "$CONFLICTS" -gt 0 ]; then
  echo "CONFLICT: $CONFLICTS enabled rule(s) run after $RULE_ALL and may override the rules for $HOST (CONFLICT lines above): delete them, move them before $RULE_ALL, or scope them to another host (http.host eq \"<host>\" ...)"
  exit 4
fi
if [ "$APPLY" = 1 ]; then
  echo "applied: $PENDING change(s). Prove it: scripts/verify-edge-cache.sh <vX.Y.Z> (dev-docs/downloads-cdn.md)"
  exit 0
fi
if [ "$PENDING" -gt 0 ]; then
  echo "plan: $PENDING change(s) pending; nothing written (re-run with --apply)"
  exit 3
fi
echo "plan: in sync; nothing to do"
