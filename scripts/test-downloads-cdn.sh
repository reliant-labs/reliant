#!/usr/bin/env bash
# Hermetic self-test of scripts/downloads-cdn.sh, the plan/apply of
# downloads.reliantlabs.io's Cloudflare edge config: a plan writes nothing; an apply
# adds its two cache rules beside the zone's other rules (never replacing the ruleset,
# the catch-all before the versioned rule), updates only a rule that drifted, turns
# Tiered Cache on, and creates the Logpush job through the ownership challenge with no
# IP field; preconditions fail before the first write; the token never reaches argv.
# A fake curl (the Cloudflare API) and a fake gcloud; no network.
set -euo pipefail
src="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/downloads-cdn.sh"
fx="$(mktemp -d)"
trap 'rm -rf "$fx"' EXIT
mkdir -p "$fx/bin"
TOKEN="cf-test-token-$$"
# The fake curl answers from $FX/api/<METHOD> <path>.json (a file name with / as _),
# with the HTTP code in a sibling .code (200 by default). An unknown GET is a 404, an
# unknown write succeeds. It records "METHOD path body" per call, and its argv.
cat > "$fx/bin/curl" << 'CURL'
#!/usr/bin/env bash
cfg="$(cat)"
case "$cfg" in *"Authorization: Bearer $TOKEN"*) ;; *) echo "no token in the curl config" >&2; exit 91 ;; esac
printf '%s\n' "$*" >> "$FX/argv"
m=GET data=""
while [ $# -gt 1 ]; do
  case "$1" in -X) m="$2"; shift 2 ;; --data) data="$2"; shift 2 ;; *) shift ;; esac
done
path="${1#https://cf.test/client/v4}"
printf '%s %s %s\n' "$m" "$path" "$data" >> "$FX/calls"
f="$FX/api/$(printf '%s %s' "$m" "$path" | tr '/' '_')"
if [ -f "$f.json" ]; then
  cat "$f.json"; printf '\n%s' "$(cat "$f.code" 2> /dev/null || echo 200)"
elif [ "$m" = GET ]; then
  printf '{"success":false,"errors":[{"code":10000,"message":"not found"}]}\n404'
else
  printf '{"success":true,"result":{}}\n200'
fi
CURL
cat > "$fx/bin/gcloud" << 'GCLOUD'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$FX/gcloud"
[ "$*" = "storage cat gs://dl-logs/downloads/20261203/ownership-challenge-1.txt" ] || exit 1
echo "challenge-token-xyz"
GCLOUD
chmod +x "$fx/bin/curl" "$fx/bin/gcloud"
export PATH="$fx/bin:$PATH" FX="$fx" TOKEN CLOUDFLARE_API_TOKEN="$TOKEN" CLOUDFLARE_API=https://cf.test/client/v4
fail() { echo "FAIL: $*" >&2; exit 1; }

put() { # put <METHOD> <path> <json> [code]
  local f
  f="$fx/api/$(printf '%s %s' "$1" "$2" | tr '/' '_')"
  printf '%s' "$3" > "$f.json"
  [ -z "${4:-}" ] || printf '%s' "$4" > "$f.code"
}
FIELDS='{"success":true,"result":{"ClientIP":"","EdgeStartTimestamp":"","EdgeEndTimestamp":"","RayID":"","ClientRequestHost":"","ClientRequestMethod":"","ClientRequestPath":"","ClientRequestProtocol":"","ClientRequestUserAgent":"","ClientCountry":"","ClientASN":"","ClientTCPRTTMs":"","EdgeColoCode":"","EdgeResponseStatus":"","EdgeResponseBytes":"","EdgeTimeToFirstByteMs":"","CacheCacheStatus":"","CacheResponseBytes":"","CacheTieredFill":"","CacheReserveUsed":"","UpperTierColoID":"","OriginResponseStatus":"","OriginResponseDurationMs":""}}'
RS=/zones/z1/rulesets/phases/http_request_cache_settings/entrypoint
FOREIGN='{"id":"r-foreign","ref":"dash_downloads","enabled":true,"action":"set_cache_settings","description":"old dashboard rule","expression":"(http.host eq \"downloads.reliantlabs.io\" and http.request.uri.path.extension in {\"dmg\" \"yml\"})","action_parameters":{"cache":true,"edge_ttl":{"mode":"override_origin","default":86400}}}'
OTHER='{"id":"r-site","ref":"site","enabled":true,"action":"set_cache_settings","expression":"(http.host eq \"reliantlabs.io\")","action_parameters":{"cache":true}}'
zone() { # zone: a fresh zone with a foreign rule, no Tiered Cache, no Logpush job
  rm -rf "$fx/api"; mkdir -p "$fx/api"; : > "$fx/calls"; : > "$fx/argv"; : > "$fx/gcloud"
  put GET '/zones?name=reliantlabs.io' '{"success":true,"result":[{"id":"z1","name":"reliantlabs.io","plan":{"name":"Pro"}}]}'
  put GET "$RS" "{\"success\":true,\"result\":{\"id\":\"rs1\",\"phase\":\"http_request_cache_settings\",\"rules\":[$OTHER,$FOREIGN]}}"
  put GET /zones/z1/settings/browser_cache_ttl '{"success":true,"result":{"id":"browser_cache_ttl","value":14400}}'
  put GET /zones/z1/argo/tiered_caching '{"success":true,"result":{"value":"off"}}'
  put GET /zones/z1/cache/tiered_cache_smart_topology_enable '{"success":true,"result":{"value":"off"}}'
  put GET /zones/z1/cache/cache_reserve '{"success":true,"result":{"value":"off"}}'
  put GET /zones/z1/logpush/jobs '{"success":true,"result":[{"id":7,"name":"someone-elses-job","dataset":"http_requests","destination_conf":"r2://x"}]}'
  put GET /zones/z1/logpush/datasets/http_requests/fields "$FIELDS"
  put POST /zones/z1/logpush/ownership '{"success":true,"result":{"filename":"downloads/20261203/ownership-challenge-1.txt","valid":true}}'
}
run() { : > "$fx/calls"; bash "$src" "$@" > "$fx/out" 2>&1; }
writes() { grep -v '^GET ' "$fx/calls" || true; }
DEST='gs://dl-logs/downloads/{DATE}'

# 1. A plan reads and prints, and writes nothing.
zone
rc=0; run || rc=$?
[ "$rc" = 3 ] || fail "plan with pending changes exited $rc, want 3: $(cat "$fx/out")"
[ -z "$(writes)" ] || fail "a plan wrote: $(writes)"
for want in "CHANGE   add rule downloads_all_cacheable" "CHANGE   add rule downloads_versioned_immutable" \
            "CHANGE   argo/tiered_caching: off -> on" "CHANGE   cache/tiered_cache_smart_topology_enable: off -> on" \
            "CHANGE   create the job: no destination yet" "WARNING  another rule also matches downloads.reliantlabs.io: dash_downloads" \
            "zone Browser Cache TTL is 14400s"; do
  grep -qF "$want" "$fx/out" || fail "the plan does not say '$want': $(cat "$fx/out")"
done
grep -qF 'dash_downloads "old dashboard rule"' "$fx/out" && grep -qF 'kept: downloads_all_cacheable is not in place as planned yet' "$fx/out" ||
  fail "the other rule's warning does not place it: $(cat "$fx/out")"
! grep -q 'r-site\|ref.*site' "$fx/out" || fail "a rule for another host was reported: $(cat "$fx/out")"
echo "ok: a plan writes nothing, lists every change, and names another rule on the host"

# 2. An apply without a Logpush destination refuses before its first write.
zone
! run --apply || fail "apply without --logpush-dest succeeded: $(cat "$fx/out")"
grep -q 'pass --logpush-dest' "$fx/out" || fail "the refusal does not say why: $(cat "$fx/out")"
[ -z "$(writes)" ] || fail "a refused apply wrote: $(writes)"
echo "ok: a missing Logpush destination is refused before anything is written"

# 3. An apply adds the two rules beside the others, turns Tiered Cache on, creates the job.
zone
run --apply --logpush-dest "$DEST" || fail "apply: $(cat "$fx/out")"
w="$(writes)"
! grep -q "^PUT $RS" <<< "$w" || fail "the zone's ruleset was replaced: $w"
! grep -q '^[A-Z]* /zones/z1/rulesets/rs1/rules/r-' <<< "$w" || fail "another rule was touched: $w"
[ "$(grep -c '^POST /zones/z1/rulesets/rs1/rules ' <<< "$w")" = 2 ] || fail "want two rules added: $w"
grep '^POST /zones/z1/rulesets/rs1/rules ' <<< "$w" | head -1 | grep -q '"ref":"downloads_all_cacheable"' || fail "the catch-all is not added first: $w"
grep '^POST /zones/z1/rulesets/rs1/rules ' <<< "$w" | sed -n 2p | grep -q '"ref":"downloads_versioned_immutable"' || fail "the versioned rule is not added second: $w"
v="$(grep '"ref":"downloads_versioned_immutable"' <<< "$w" | cut -d' ' -f3-)"
[ "$(jq -c '.action_parameters.edge_ttl' <<< "$v")" = '{"mode":"override_origin","default":31536000,"status_code_ttl":[{"status_code_range":{"from":400,"to":599},"value":-1}]}' ] ||
  fail "the versioned rule's edge TTL is not a year (errors never stored): $v"
[ "$(jq -r '.action_parameters.browser_ttl.mode' <<< "$v")" = respect_origin ] || fail "the versioned rule overrides the browser TTL (that drops immutable): $v"
jq -e '.action_parameters | has("cache_reserve") | not' <<< "$v" > /dev/null || fail "Cache Reserve was asked for without --cache-reserve: $v"
jq -r .expression <<< "$v" | grep -qF 'starts_with(http.request.uri.path, "/Reliant-") and not starts_with(http.request.uri.path, "/Reliant-latest")' ||
  fail "the versioned rule does not exclude the Reliant-latest redirects: $v"
a="$(grep '"ref":"downloads_all_cacheable"' <<< "$w" | cut -d' ' -f3-)"
[ "$(jq -c '.action_parameters | {cache, e: .edge_ttl.mode, b: .browser_ttl.mode}' <<< "$a")" = '{"cache":true,"e":"respect_origin","b":"respect_origin"}' ] ||
  fail "the catch-all does not follow origin: $a"
grep -q '^PATCH /zones/z1/argo/tiered_caching {"value":"on"}$' <<< "$w" || fail "Tiered Cache not turned on: $w"
grep -q '^PATCH /zones/z1/cache/tiered_cache_smart_topology_enable {"value":"on"}$' <<< "$w" || fail "Smart Topology not turned on: $w"
! grep -q cache_reserve <<< "$w" || fail "Cache Reserve was turned on without --cache-reserve: $w"
grep -q '^POST /zones/z1/logpush/ownership {"destination_conf":"gs://dl-logs/downloads/{DATE}"}$' <<< "$w" || fail "no ownership challenge: $w"
[ "$(cat "$fx/gcloud")" = "storage cat gs://dl-logs/downloads/20261203/ownership-challenge-1.txt" ] || fail "the challenge was not read from the bucket: $(cat "$fx/gcloud")"
job="$(grep '^POST /zones/z1/logpush/jobs ' <<< "$w" | cut -d' ' -f3-)"
[ -n "$job" ] || fail "no Logpush job created: $w"
[ "$(jq -r '.ownership_challenge, .destination_conf, .dataset, .enabled, .output_options.sample_rate' <<< "$job" | tr '\n' ' ')" = "challenge-token-xyz gs://dl-logs/downloads/{DATE} http_requests true 1 " ] ||
  fail "the job is not the unsampled http_requests job to the bucket, with the challenge: $job"
[ "$(jq -r .filter <<< "$job" | jq -c .)" = '{"where":{"and":[{"key":"ClientRequestHost","operator":"eq","value":"downloads.reliantlabs.io"}]}}' ] ||
  fail "the job is not filtered to the host: $job"
! jq -r '.output_options.field_names[]' <<< "$job" | grep -qi 'IP$\|ClientIP\|Referer\|RequestURI\|Cookie' || fail "the job pushes a personal field: $job"
for f in EdgeColoCode CacheCacheStatus EdgeResponseBytes EdgeStartTimestamp EdgeEndTimestamp ClientCountry ClientASN EdgeResponseStatus ClientRequestPath ClientRequestUserAgent UpperTierColoID; do
  jq -e --arg f "$f" '.output_options.field_names | index($f)' <<< "$job" > /dev/null || fail "the job lacks $f: $job"
done
grep -q 'applied: 5 change(s)' "$fx/out" || fail "the apply does not count its changes: $(cat "$fx/out")"
echo "ok: an apply adds both rules beside the zone's own, turns on Tiered Cache, and creates the IP-free job via the ownership challenge"

# 4. A zone with no cache rules gets a ruleset of exactly the two, in order.
zone
put GET "$RS" '{"success":false,"errors":[{"code":10003}]}' 404
run --apply --skip logpush || fail "apply to a zone with no ruleset: $(cat "$fx/out")"
body="$(grep "^PUT $RS " "$fx/calls" | cut -d' ' -f3-)"
[ "$(jq -r '[.rules[].ref] | join(",")' <<< "$body")" = "downloads_all_cacheable,downloads_versioned_immutable" ] || fail "the new ruleset is not the two rules in order: $body"
! grep -q logpush "$fx/calls" || fail "--skip logpush still read or wrote Logpush: $(cat "$fx/calls")"
echo "ok: a zone without cache rules gets a ruleset of the two; --skip leaves a section alone"

# 5. Applied state (as the API returns it, with its own extra fields) is in sync.
synced() {
  zone
  local a v
  a="$(jq -c '. + {id: "r-all", version: "1", last_updated: "2026-12-03T00:00:00Z"} | .action_parameters.edge_ttl += {extra: 1}' <<< "$(grep '"ref":"downloads_all_cacheable"' <<< "$1" | cut -d' ' -f3-)")"
  v="$(jq -c '. + {id: "r-ver", version: "1"}' <<< "$(grep '"ref":"downloads_versioned_immutable"' <<< "$1" | cut -d' ' -f3-)")"
  put GET "$RS" "{\"success\":true,\"result\":{\"id\":\"rs1\",\"rules\":[$OTHER,$a,$v]}}"
  put GET /zones/z1/argo/tiered_caching '{"success":true,"result":{"value":"on"}}'
  put GET /zones/z1/cache/tiered_cache_smart_topology_enable '{"success":true,"result":{"value":"on"}}'
  put GET /zones/z1/logpush/jobs "{\"success\":true,\"result\":[$(jq -c '. + {id: 42, last_complete: null} | del(.ownership_challenge)' <<< "$job")]}"
}
synced "$w"
run || fail "an applied zone does not plan clean: $(cat "$fx/out")"
grep -q 'plan: in sync' "$fx/out" || fail "no in-sync verdict: $(cat "$fx/out")"
run --apply || fail "apply on an in-sync zone: $(cat "$fx/out")"
[ -z "$(writes)" ] || fail "an in-sync apply wrote: $(writes)"
echo "ok: an applied zone plans in sync and a second apply writes nothing"

# 6. A drifted rule is updated in place; nothing else is.
synced "$w"
put GET "$RS" "$(jq -c '(.result.rules[] | select(.ref == "downloads_versioned_immutable") | .action_parameters.edge_ttl.default) = 86400' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
run --apply || fail "apply of a drifted rule: $(cat "$fx/out")"
[ "$(writes | cut -d' ' -f1-2)" = "PATCH /zones/z1/rulesets/rs1/rules/r-ver" ] || fail "want only the drifted rule patched: $(writes)"
writes | cut -d' ' -f3- | jq -e '.action_parameters.edge_ttl.default == 31536000' > /dev/null || fail "the patch does not restore a year: $(writes)"
echo "ok: a drifted rule is patched in place, and nothing else is written"

# 7. Order: a versioned rule before the catch-all is moved after it; a missing catch-all goes before it.
synced "$w"
put GET "$RS" "$(jq -c '.result.rules |= [.[0], .[2], .[1]]' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
run --apply || fail "apply of a misordered ruleset: $(cat "$fx/out")"
writes | grep -q '^PATCH /zones/z1/rulesets/rs1/rules/r-ver .*"position":{"after":"r-all"}' || fail "the versioned rule was not moved after the catch-all: $(writes)"
synced "$w"
put GET "$RS" "$(jq -c '.result.rules |= map(select(.ref != "downloads_all_cacheable"))' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
run --apply || fail "apply with the catch-all missing: $(cat "$fx/out")"
writes | grep -q '^POST /zones/z1/rulesets/rs1/rules .*"ref":"downloads_all_cacheable".*"position":{"before":"r-ver"}' || fail "the catch-all was not added before the versioned rule: $(writes)"
echo "ok: the versioned rule always ends up after the catch-all"
synced "$w"
put GET "$RS" "$(jq -c --argjson f "$FOREIGN" '.result.rules |= map(select(.ref != "dash_downloads")) + [$f]' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
run || fail "plan with a rule after these: $(cat "$fx/out")"
grep -qF 'dash_downloads "old dashboard rule"' "$fx/out" && grep -qF 'kept: it runs after downloads_all_cacheable, so it overrides it' "$fx/out" ||
  fail "a rule that overrides these is not called out: $(cat "$fx/out")"
echo "ok: another rule on the host that runs after these is called out as overriding them"
rc=0; run --strict || rc=$?
[ "$rc" = 4 ] || fail "--strict with an overriding rule exited $rc, want 4: $(cat "$fx/out")"
grep -q '^CONFLICT: 1 enabled rule(s) run after downloads_all_cacheable' "$fx/out" && grep -q '^  CONFLICT dash_downloads ' "$fx/out" ||
  fail "--strict does not name the conflict: $(cat "$fx/out")"
[ -z "$(writes)" ] || fail "a --strict plan wrote: $(writes)"
put GET "$RS" "$(jq -c '(.result.rules[] | select(.ref == "dash_downloads") | .enabled) = false' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
run --strict || fail "--strict with only a disabled overriding rule: $(cat "$fx/out")"
synced "$w"
put GET "$RS" "$(jq -c --argjson f "$FOREIGN" '.result.rules |= [$f] + .' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
rc=0; run --strict || rc=$?
[ "$rc" = 3 ] || fail "--strict with a rule BEFORE these (they override it, so it is a pending delete, not a conflict): exit $rc: $(cat "$fx/out")"
# A zone-wide rule after both, and a feed override BETWEEN the two, name no host.
strict_with() { # strict_with <want exit> <jq placing $x in .result.rules> <rule json>
  local rc=0
  synced "$w"
  put GET "$RS" "$(jq -c --argjson x "$3" "$2" "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
  run --strict || rc=$?
  [ "$rc" = "$1" ] || fail "--strict with $3 placed by '$2': exit $rc, want $1: $(cat "$fx/out")"
}
ZONEWIDE='{"id":"r-zw","ref":"zone_wide","enabled":true,"action":"set_cache_settings","expression":"true","action_parameters":{"cache":true,"edge_ttl":{"mode":"override_origin","default":86400}}}'
FEEDS='{"id":"r-feeds","ref":"feeds_day","enabled":true,"action":"set_cache_settings","expression":"(http.request.uri.path.extension eq \"yml\")","action_parameters":{"cache":true,"edge_ttl":{"mode":"override_origin","default":86400}}}'
strict_with 4 '.result.rules += [$x]' "$ZONEWIDE"
grep -q '^  CONFLICT zone_wide .*: true$' "$fx/out" || fail "the zone-wide rule is not named: $(cat "$fx/out")"
strict_with 4 '.result.rules |= (map(select(.ref == "downloads_versioned_immutable" | not)) + [$x] + map(select(.ref == "downloads_versioned_immutable")))' "$FEEDS"
grep -q '^  CONFLICT feeds_day ' "$fx/out" || fail "the rule between the two is not named: $(cat "$fx/out")"
strict_with 0 '.result.rules += [$x]' '{"id":"r-app","ref":"app","enabled":true,"action":"set_cache_settings","expression":"(http.host eq \"app.reliantlabs.io\" and http.request.uri.path.extension eq \"js\")","action_parameters":{"cache":true}}'
strict_with 4 '.result.rules += [$x]' '{"id":"r-or","ref":"app_or","enabled":true,"action":"set_cache_settings","expression":"(http.host eq \"app.reliantlabs.io\") or (http.request.uri.path.extension eq \"dmg\")","action_parameters":{"cache":true}}'
# XOR can match downloads even though the expression starts with another host.
for op in xor '^^'; do
  XOR="$(jq -nc --arg op "$op" '{id:"r-xor",ref:"app_xor",enabled:true,action:"set_cache_settings",expression:("(http.host eq \"app.reliantlabs.io\" and true " + $op + " http.host eq \"downloads.reliantlabs.io\")"),action_parameters:{cache:true,edge_ttl:{mode:"override_origin",default:86400}}}')"
  strict_with 4 '.result.rules += [$x]' "$XOR"
  grep -q '^  CONFLICT app_xor ' "$fx/out" || fail "the XOR rule is not named: $(cat "$fx/out")"
  [ -z "$(writes)" ] || fail "a --strict XOR plan wrote: $(writes)"
done
strict_with 0 '.result.rules += [($x | .enabled = false)]' "$ZONEWIDE"
echo "ok: --strict fails (4) on any enabled rule after the catch-all not provably for another host, named or zone-wide, between or after"

# 8. --cache-reserve: the zone setting, and the versioned rule's eligibility.
synced "$w"
run --apply --cache-reserve || fail "apply --cache-reserve: $(cat "$fx/out")"
writes | grep -q '^PATCH /zones/z1/cache/cache_reserve {"value":"on"}$' || fail "Cache Reserve not turned on: $(writes)"
writes | grep '^PATCH /zones/z1/rulesets/rs1/rules/r-ver ' | cut -d' ' -f3- | jq -e '.action_parameters.cache_reserve == {eligible: true, minimum_file_size: 0}' > /dev/null ||
  fail "the versioned rule is not made Cache Reserve eligible: $(writes)"
echo "ok: --cache-reserve turns it on and makes versioned objects eligible"

# 9. A moved destination goes through a new ownership challenge.
synced "$w"
run --apply --logpush-dest 'gs://dl-logs/downloads2/{DATE}' 2> /dev/null || true
writes | grep -q '^POST /zones/z1/logpush/ownership {"destination_conf":"gs://dl-logs/downloads2/{DATE}"}$' || fail "a moved destination skipped the challenge: $(writes)"
echo "ok: a new destination is proven before the job moves"

# 10. Refusals and secrets.
zone
put GET '/zones?name=reliantlabs.io' '{"success":true,"result":[{"id":"z9","name":"evil.example"}]}'
! run || fail "another zone was accepted: $(cat "$fx/out")"
grep -q 'refusing zone evil.example' "$fx/out" || fail "the zone refusal does not say why: $(cat "$fx/out")"
zone
put GET /zones/z1/logpush/datasets/http_requests/fields '{"success":true,"result":{"RayID":""}}'
! run --apply --logpush-dest "$DEST" || fail "an apply with unknown Logpush fields succeeded"
grep -q 'has no field(s) EdgeStartTimestamp' "$fx/out" || fail "the field refusal does not name the field: $(cat "$fx/out")"
[ -z "$(writes)" ] || fail "an apply with unknown fields wrote: $(writes)"
! grep -q "$TOKEN" "$fx/argv" "$fx/out" || fail "the token reached argv or the output"
! bash "$src" --skip nope > /dev/null 2>&1 || fail "an unknown --skip was accepted"
! bash "$src" --logpush-dest https://x > /dev/null 2>&1 || fail "a non-GCS destination was accepted"
echo "ok: another zone, unknown fields and bad arguments are refused; the token is never in argv or output"
# 11. The token block: id and status, one probe line per endpoint with its code, no secret.
zone
put GET /user/tokens/verify '{"success":true,"result":{"id":"tok-abc123","status":"active","expires_on":"2027-01-01T00:00:00Z"}}'
put GET "$RS" '{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}' 403
rc=0; run --whoami || rc=$?
[ "$rc" = 0 ] || fail "--whoami exited $rc: $(cat "$fx/out")"
grep -qx 'token id=tok-abc123 status=active expires_on=2027-01-01T00:00:00Z' "$fx/out" || fail "no token line: $(cat "$fx/out")"
for want in "GET /zones?name=reliantlabs.io → HTTP 200" "GET $RS → HTTP 403 10000 Authentication error" \
            "GET /zones/z1/argo/tiered_caching → HTTP 200" "GET /zones/z1/cache/tiered_cache_smart_topology_enable → HTTP 200"; do
  grep -qF "  probe    $want" "$fx/out" || fail "no probe line '$want': $(cat "$fx/out")"
done
! grep -q 'cache rules\|logpush' "$fx/calls" "$fx/out" || fail "--whoami went on past the token block: $(cat "$fx/out")"
[ -z "$(writes)" ] || fail "--whoami wrote: $(writes)"
! grep -q purge "$fx/calls" "$fx/out" || fail "the token block still touches Cache Purge: $(cat "$fx/calls")"
! grep -q "$TOKEN" "$fx/argv" "$fx/out" || fail "the token reached argv or the output"
rc=0; run --skip logpush || rc=$?
[ "$rc" = 1 ] && grep -q 'probe    GET /zones/z1/rulesets/.* → HTTP 403' "$fx/out" && grep -q 'GET cache ruleset: HTTP 403' "$fx/out" ||
  fail "a plan does not print the token block before failing on the 403 (exit $rc): $(cat "$fx/out")"
zone
run --whoami || fail "--whoami with no verify answer: $(cat "$fx/out")"
grep -qx 'token id=? status=?' "$fx/out" || fail "an unverifiable token is not shown as ?: $(cat "$fx/out")"
echo "ok: every run starts with the token's id, status and one probe line per endpoint; --whoami stops there"
# 12. A rule left by hand that the catch-all fully overrides is deleted, and only it.
before() { # before <rule json>: the synced zone with the rule first
  synced "$w"
  put GET "$RS" "$(jq -c --argjson f "$1" '.result.rules |= [$f] + .' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
}
MANIFESTS='{"id":"r-man","ref":"dl_manifests","enabled":true,"action":"set_cache_settings","description":"download manifests","expression":"(http.host eq \"downloads.reliantlabs.io\" and http.request.uri.path.extension eq \"yml\")","action_parameters":{"cache":false}}'
before "$MANIFESTS"
rc=0; run || rc=$?
[ "$rc" = 3 ] && grep -qF 'CHANGE   delete rule dl_manifests "download manifests": downloads_all_cacheable fully overrides it ({"cache":false} on (http.host eq' "$fx/out" ||
  fail "the plan does not list the overridden rule's delete (exit $rc): $(cat "$fx/out")"
[ -z "$(writes)" ] || fail "a plan deleted: $(writes)"
run --apply || fail "apply of a delete: $(cat "$fx/out")"
[ "$(writes | cut -d' ' -f1-2)" = "DELETE /zones/z1/rulesets/rs1/rules/r-man" ] || fail "want exactly the overridden rule deleted: $(writes)"
before "$FOREIGN"
run --apply || fail "apply of a delete: $(cat "$fx/out")"
[ "$(writes | cut -d' ' -f1-2)" = "DELETE /zones/z1/rulesets/rs1/rules/r-foreign" ] || fail "the 1-day dashboard rule is not deleted: $(writes)"
echo "ok: a rule the catch-all fully overrides (before it, this host only, cache/TTLs only) is deleted, and nothing else"
# kept <why> <rule json>: before the catch-all, yet not provably overridden.
kept() {
  before "$2"
  run --apply || fail "apply with a kept rule: $(cat "$fx/out")"
  [ -z "$(writes)" ] || fail "a rule that $1 was touched: $(writes)"
  grep -qF "kept: $1" "$fx/out" || fail "the kept rule does not say '$1': $(cat "$fx/out")"
}
kept 'it sets serve_stale, which downloads_all_cacheable does not' "$(jq -c '.action_parameters.serve_stale = {disable_stale_while_updating: true}' <<< "$MANIFESTS")"
kept 'its expression may match other hosts' "$(jq -c '.expression = "(http.host eq \"downloads.reliantlabs.io\") or (http.host eq \"app.reliantlabs.io\")"' <<< "$MANIFESTS")"
kept 'its expression may match other hosts' "$(jq -c '.expression = "(http.request.uri.path contains \"downloads.reliantlabs.io\")"' <<< "$MANIFESTS")"
kept 'its action route is not one downloads_all_cacheable overrides' "$(jq -c '.action = "route"' <<< "$MANIFESTS")"
synced "$w"
put GET "$RS" "$(jq -c --argjson f "$MANIFESTS" '.result.rules |= ([$f] + map(if .ref == "downloads_all_cacheable" then .enabled = false else . end))' "$fx/api/$(printf 'GET %s' "$RS" | tr '/' '_').json")"
run --apply > /dev/null 2>&1 || true
! writes | grep -q '^DELETE' || fail "a rule was deleted while the catch-all is disabled: $(writes)"
grep -qF 'kept: downloads_all_cacheable is not in place as planned yet' "$fx/out" || fail "a disabled catch-all does not keep the rule: $(cat "$fx/out")"
echo "ok: a rule with other settings, other hosts, another action, or no catch-all in place is kept, saying why"
echo "PASS: downloads-cdn.sh"
