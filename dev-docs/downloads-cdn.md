# downloads.reliantlabs.io: edge caching and edge logs

`downloads.reliantlabs.io` serves every desktop installer, update feed and CLI
archive. It is Cloudflare (zone `reliantlabs.io`) in front of the R2 bucket
`downloads`, which `release.yml` fills. This page covers the cache headers
each object is stored with, the Cloudflare config that makes the edge keep
them (`scripts/downloads-cdn.sh`), the release check that proves both
(`scripts/verify-edge-cache.sh`), and where the edge's request logs go.

## Why

On 2026-12-02 a new user's `brew install --cask reliant` spent about 20 minutes
downloading a ~330 MB DMG. A warm colo serves that DMG in 5 s, so caching
worked where the object was already cached. The measured state of v1.52.2 from
IAD, one byte per object:

| Objects | Cache-Control the client got | cf-cache-status |
|---|---|---|
| `*.dmg`, `*.zip`, `latest*.yml` | `max-age=86400` (a hand-made dashboard rule) | HIT |
| `*.exe`, `cli/<tag>/*.tar.gz` | `max-age=14400` (Cloudflare's default extension caching) | HIT |
| `*.AppImage`, `*.deb`, `*.blockmap`, `cli/<tag>/*.txt`, `*.json` | none | DYNAMIC (never cached) |

Every object was uploaded without Cache-Control: electron-builder's s3
publisher cannot set one, and `release-prebuild.sh` and `release-cli.sh` did
not. That caused three problems:

- **Versioned, immutable artifacts expired from each colo daily.** A colo's
  first user of the day streamed the whole installer from R2, wherever the
  bucket lives. Linux packages and blockmaps were never cached at all.
- **Nothing in code configured the edge.** The 1-day rule was set by hand in
  the dashboard, with no record of what it did or why.
- **We could not see what the user saw.** Cloudflare's request logs for this
  host reached none of our observability, so the user's colo, cache status and
  throughput were unknowable.

## What each object is stored with

The cache headers are set at upload, so R2 is the source of truth. The edge
and every client read them from there.

| Key | Cache-Control | Set by |
|---|---|---|
| `Reliant-<version>-*` (installers, archives, blockmaps) | `public, max-age=31536000, immutable` | `scripts/release-prebuild.sh publish` |
| `cli/<tag>/*` (archives, `checksums.txt`, the signed manifest and signature) | `public, max-age=31536000, immutable` | `scripts/release-cli.sh store-r2` |
| `latest-mac.yml`, `latest.yml`, `latest-linux*.yml` | `public, max-age=60` | `scripts/release-prebuild.sh publish` |
| `daemon-channels.json` | `public, max-age=60` | `scripts/release-cli.sh publish-root` |
| any other unversioned file | `public, max-age=60` | `scripts/release-prebuild.sh publish` |

A versioned key names one version's bytes for as long as it exists, so the
edge and clients can keep it for a year. A feed changes with every release.
Nothing purges the CDN. The edge follows each object's Cache-Control
(`downloads_all_cacheable`), so a new feed reaches every client within a
minute of its upload. Every un-versioned path is a feed, `daemon-channels.json`
or a `/Reliant-latest-*` redirect (answered by a Worker, never cached), all
at most 60 seconds. Under the old 1-day dashboard TTL a missed purge cost a
day: v1.7.7's clients were served 1.7.5 for about 20 hours. With no purge,
the token needs no Cache Purge permission.

**Every release uploads through `release-prebuild.sh publish`.** That covers
both a fresh build and a reused prebuild. electron-builder now packages with
`--publish never`, because its s3 publisher cannot set Cache-Control. The
script uploads to the same keys electron-builder used, with the update feeds
last. It refuses to upload anything unless every feed names the version.

**A versioned key is write-once.** The edge keeps it a year and nothing
purges it, so new bytes under a published name would be served against a feed
whose sha512 names other bytes. `release-prebuild.sh publish` stores each
versioned object with its sha256 as metadata and checks every key before its
first upload: a key holding the same bytes (a re-run that reused the prebuild)
is skipped, and a key holding other bytes (a rebuild of a published version)
refuses the publish with nothing uploaded. A retry never hits that: each
platform job saves its build as a run artifact before "Upload to R2", and a
later attempt of the run (rc-train re-runs a failed platform job at 75m, 3h
and 8h) publishes that saved build instead of rebuilding, so its keys already
on R2 are the same bytes and the rest of the platform ships. Only a rebuild
outside that path (a new run of a published version) is refused: cut a new
version.

The lookup of the saved build (`release-prebuild.sh earlier`, one GitHub API
call) is retried 4 times, 5s, 15s and 45s apart, so one failed call does not
cost the platform a retry window. A lookup that answers "nothing saved" is not
retried. One that never answers prints `lookup=failed` and the job rebuilds
rather than wait hours for the next retry. Its save is then refused if an
earlier attempt did save a build (artifact names are unique in a run), so the
saved build is never replaced. "Upload to R2" gets `SAVED_BUILD_LOOKUP=failed`
and publishes only what R2 lacks: a key already holding other bytes stays as it
is if no update feed references it (a `.deb`), and refuses the whole publish,
nothing uploaded, if a feed references it or the file its blockmap maps. A feed
must never name bytes other than the ones R2 serves, so that error says the
saved build could not be fetched; the next attempt whose lookup succeeds
publishes it.
`cli/<tag>/*` is already never overwritten (`release-cli.sh`).

## The Cloudflare side: `scripts/downloads-cdn.sh`

By default the script only plans: it reads the zone, prints what differs and
exits 3 when changes are pending. `--apply` writes only those changes. It
refuses any zone other than `reliantlabs.io`. It never deletes anything, and
it never replaces the zone's cache ruleset; it creates the ruleset only when
the zone has none. The token reaches `curl` through a config on stdin.
`scripts/test-downloads-cdn.sh` proves this offline.

### Cache Rules

The script manages two rules, identified by their `ref`, in the zone's
`http_request_cache_settings` phase:

| ref | Matches | Settings |
|---|---|---|
| `downloads_all_cacheable` | `http.host eq "downloads.reliantlabs.io"` | eligible for cache; edge TTL and browser TTL follow origin; 4xx and 5xx responses are never stored |
| `downloads_versioned_immutable` | the same host, and the path starts with `/Reliant-` (but not `/Reliant-latest`) or `/cli/v` | eligible for cache; edge TTL 1 year whatever origin says; browser TTL follows origin; 4xx and 5xx never stored |

When several rules match a request, the later rule wins. The versioned rule
therefore comes after the catch-all, and the script keeps it there.

- The versioned rule overrides the edge TTL so that objects published before
  this change, which carry no Cache-Control, also stay at the edge for a year.
  Homebrew's cask, for example, still points at an old version.
- Browser TTL follows origin, because a Cloudflare browser-TTL override
  rewrites Cache-Control to a bare `max-age` and drops `immutable`.
- Not storing errors matters most for the year-long rule. Without it, a
  request for a not-yet-uploaded object could cache a 404 for a year.
- `/Reliant-latest-*` are 302 redirects to the current version, answered by a
  Cloudflare Worker (`contributing/RELEASE_SETUP.md`). They are left out of the
  versioned rule because what they point to changes.

A rule left by hand that the catch-all fully overrides is deleted by the
apply, and the plan lists it as a `delete rule` change first. Fully means: it
runs before the enabled catch-all, its expression starts
`http.host eq "downloads.reliantlabs.io"` (ANDed, no `or`/`xor`), and it sets
only `cache`, `edge_ttl` and `browser_ttl`, which the catch-all sets for every
request of the host: the hand-made 1-day dashboard rules ("Cache Download
Files", "download manifests") are what this is for. Every other rule that
names the host is kept and listed as a WARNING saying why (it runs after these
rules and overrides them, it sets something else, or it may match another
host). The plan also prints the
zone's Browser Cache TTL. Both rules override it for this host.

### Tiered Cache, Smart Topology

`argo/tiered_caching` and `cache/tiered_cache_smart_topology_enable` are both
set to on. A cold colo then fills from an upper-tier colo instead of from R2,
so the first user in each colo gets an upper tier's bandwidth. It costs
nothing.

### Cache Reserve (optional, `--cache-reserve`; not recommended)

Cache Reserve keeps cached objects in R2 behind the edge, so an object evicted
from every colo still does not go back to origin. Here the origin is already
R2, so Cache Reserve would store every installer a second time without
shortening any path. The script supports it so the decision is one flag if
eviction ever shows up in the logs.

- **What it does:** it sets the zone's `cache/cache_reserve` to on and marks
  the versioned rule's objects as eligible.
- **Cost:** about $0.015 per GB-month stored, plus per-operation charges. A
  release is about 4 GB across platforms, and objects stay for 30 days after
  their last access, so expect roughly $0.10 to $1 a month.
- **Plan requirement:** it needs a paid plan.

### File-size limit

Below Enterprise, Cloudflare does not cache a file larger than 512 MiB. The
DMG is about 330 MB. `verify-edge-cache.sh` warns on any object over the
limit, which would be streamed from R2 on every download.

## Edge logs: Logpush into our observability

The script manages one Logpush job, `downloads-reliantlabs-io-http-requests`:

- **Data:** the `http_requests` dataset, filtered to
  `ClientRequestHost eq "downloads.reliantlabs.io"` and unsampled.
- **Format:** NDJSON, gzip, with `rfc3339ms` timestamps.
- **Fields:** `LOGPUSH_FIELDS` in the script. These cover:
  - time: `EdgeStartTimestamp`, `EdgeEndTimestamp`, `RayID`
  - where the request was served: `EdgeColoCode`, `UpperTierColoID`
  - cache: `CacheCacheStatus`, `CacheTieredFill`, `CacheReserveUsed`
  - bytes: `EdgeResponseBytes`, `CacheResponseBytes`
  - response: `EdgeResponseStatus`, `EdgeTimeToFirstByteMs`
  - origin: `OriginResponseStatus`, `OriginResponseDurationMs`
  - client: `ClientCountry`, `ClientASN`, `ClientTCPRTTMs`
  - request: `ClientRequestPath`, `ClientRequestMethod`,
    `ClientRequestProtocol`, `ClientRequestUserAgent`
- **Left out:** no IP address, no query string, no referer, no cookie.
- **Throughput:** a user's throughput is
  `EdgeResponseBytes / (EdgeEndTimestamp - EdgeStartTimestamp)`. A download
  that was cancelled shows its partial byte count.

**The sink is a GCS bucket in the prod project (`reliant-labs-475814`).** From
there it goes to tenant zero's `edge_requests` table in ClickHouse. That is the
table the static-sites edge already writes, and its columns are the same
questions (`Host`, `Path`, `Status`, `CacheStatus`, `CachePop`, `Bytes`,
`LatencyMs`, `Country`, `ClientNet`, `UserAgent`). Static-sites edge logs
travel Cloud Logging sink → Pub/Sub → control-plane-workers
(`static_edge_telemetry`) → the gateway's OTLP `otlp/env` → `edge_requests`
(control-plane `deploy/kcl/lib/static_edge.k`, `internal/staticedge`).
Cloudflare logs take the matching route:

```
Logpush ──► gs://<bucket>/downloads/{DATE}/*.log.gz ──(OBJECT_FINALIZE)──► Pub/Sub
        ──► control-plane-workers (loader, NOT BUILT YET) ──► OTLP ──► edge_requests
```

Two other routes were considered and rejected:

- **An HTTP destination straight at a control-plane endpoint.** It needs a new
  public endpoint, and Logpush drops what it cannot deliver; it never
  backfills. GCS keeps every batch durably, and a loader can replay it.
- **R2.** It is cheaper to export to, but nothing of ours reads R2. GCS sits
  beside the Pub/Sub, workers and ClickHouse that already do this job.

**What exists after this change.** The logs land in GCS, where they can be read
by hand. The loader is a control-plane follow-up: a worker beside
`static_edge_telemetry` that reads each object and maps
`EdgeColoCode → CachePop`, `CacheCacheStatus → CacheStatus`,
`EdgeResponseBytes → Bytes`, `EdgeEnd - EdgeStart → LatencyMs` and
`ClientASN → ClientNet`. Until it exists, read the raw logs:

```sh
gcloud storage cp 'gs://<bucket>/downloads/20261203/*' /tmp/dl-logs/
zcat /tmp/dl-logs/*.log.gz | jq -c 'select(.ClientRequestPath | endswith(".dmg")) | {
  t: .EdgeStartTimestamp, colo: .EdgeColoCode, tier: .UpperTierColoID, cache: .CacheCacheStatus,
  mb: (.EdgeResponseBytes / 1e6),
  secs: (((.EdgeEndTimestamp | sub("\\.[0-9]+Z$"; "Z") | fromdate) - (.EdgeStartTimestamp | sub("\\.[0-9]+Z$"; "Z") | fromdate))),
  country: .ClientCountry, asn: .ClientASN }'
```

**Cost.** A request record is about 1.5 to 3 kB uncompressed, and 25 GB of
exports a month are included per account. This host's traffic, at thousands of
requests a day, stays far inside that.

## Proving it after every release

`release.yml`'s "Verify published release" job runs `scripts/verify-edge-cache.sh
<tag>`. It fetches each new object once, one byte (`Range: bytes=0-0`). It uses
a GET because HEAD is never cached (Cloudflare answers DYNAMIC). The check
fails unless:

- every versioned object is `immutable`, with a max-age of at least a year;
- every versioned object has a cf-cache-status the edge caches under (HIT,
  MISS, EXPIRED, STALE, REVALIDATED, UPDATING);
- every feed and `daemon-channels.json` has a max-age of at most 300 and is
  not `immutable`.

On a miss, Cloudflare still fills its cache with the whole object, so the check
also warms the runner's colo. A failure fails the run, and release-health.yml
turns that into the `release:failed` issue.

**Until the cache rules are applied**, the first release after this change
fails this step: AppImages, .debs, blockmaps and `cli/<tag>/*.txt|json` answer
DYNAMIC. Nothing else in the release is held back, because the step runs last
in its own job. Apply the Cloudflare side before that release.

## Owner runbook

Nothing in this change writes to Cloudflare or GCP. These steps do, in order.

1. **Create a Cloudflare API token.** Scope it to the zone `reliantlabs.io`,
   with Zone Read, Cache Rules Edit, Zone Settings Edit and Logs Edit. A plan
   needs only the Read permissions. Keep it out of shell history: for example,
   `read -rs CLOUDFLARE_API_TOKEN; export CLOUDFLARE_API_TOKEN`.

   **Before any apply or deletion, save a recovery snapshot.** Keep it in a
   private operator location outside the checkout (Logpush destinations can
   contain credentials). Record the zone ID and timestamp, and export the
   current `http_request_cache_settings` ruleset from the Cloudflare API, or
   record its full configuration in the dashboard: rule IDs/refs, expressions,
   actions/parameters, enabled states and order. Explicitly record if no ruleset
   exists. Include the old 1-day dashboard rule before deleting it, and any
   existing rules with the two managed refs above.

   Record the current values of `argo/tiered_caching`,
   `cache/tiered_cache_smart_topology_enable`, `cache/cache_reserve` and Browser
   Cache TTL. These are zone-wide: coordinate with other zone operators before
   changing or restoring them. Before step 4, export the existing Logpush job
   named `downloads-reliantlabs-io-http-requests` (or record that it is absent),
   including its ID, enabled state, dataset, destination, filter and output
   options. If reusing a bucket, save its IAM policy and lifecycle settings too.
   Do not proceed without enough information to restore these settings.

2. **Plan, then apply the caching.** Run these from a checkout of `main`:

   ```sh
   scripts/downloads-cdn.sh --skip logpush             # plan: read it; exit 3 = changes pending
   scripts/downloads-cdn.sh --skip logpush --apply
   scripts/downloads-cdn.sh --skip logpush             # plan again: "in sync"
   ```

   Without the token in hand, the `Downloads CDN config` workflow
   (`.github/workflows/downloads-cdn.yml`) runs the same three steps with the
   repo's `CLOUDFLARE_API_TOKEN` secret, from main only
   (`scripts/downloads-cdn-ci.sh`): `gh workflow run downloads-cdn.yml` plans,
   and `-f apply=true` applies and re-plans. It also plans daily with
   `--strict` and fails on drift, so a dashboard edit that undoes this config,
   or a rule added after these that overrides them, turns it red.

   The apply also deletes the dashboard rules the catch-all fully overrides
   (the 1-day `edge_ttl 86400` one among them); a WARNING names any it keeps,
   and why.

3. **Create the log bucket and let Cloudflare write to it.**

   ```sh
   B=reliant-cf-downloads-logs
   gcloud storage buckets create gs://$B --project=reliant-labs-475814 --location=us-central1 \
     --uniform-bucket-level-access --public-access-prevention
   gcloud storage buckets update gs://$B --lifecycle-file=<(echo '{"rule":[{"action":{"type":"Delete"},"condition":{"age":90}}]}')
   gcloud storage buckets add-iam-policy-binding gs://$B \
     --member=serviceAccount:logpush@cloudflare-data.iam.gserviceaccount.com --role=roles/storage.objectAdmin
   ```

   Long term, these belong in control-plane `deploy/gcp/provision.sh`, beside
   the static-edge sink, with the loader's Pub/Sub notification.

4. **Plan, then apply the Logpush job.** You need `gcloud` signed in as someone
   who can read the bucket; the ownership challenge is a file Cloudflare writes
   there.

   ```sh
   scripts/downloads-cdn.sh --logpush-dest "gs://$B/downloads/{DATE}"
   scripts/downloads-cdn.sh --logpush-dest "gs://$B/downloads/{DATE}" --apply
   gcloud storage ls "gs://$B/downloads/"              # batches within minutes of traffic
   ```

   In the Cloudflare dashboard, under Notifications, add **Failing Logpush Job
   Disabled** for the zone. Logpush never backfills a gap.

5. **Optional: Cache Reserve.** Only if the logs show evictions. Run
   `scripts/downloads-cdn.sh --cache-reserve --apply`. Cost is covered above.

6. **Prove it.**

   ```sh
   scripts/verify-edge-cache.sh v<the newest release cut after this change>
   curl -s -o /dev/null -D - -r 0-0 https://downloads.reliantlabs.io/Reliant-<v>-linux-amd64.deb | grep -i cf-cache-status
   ```

   Run the `curl` twice. The second run should report HIT.
   For Logpush, generate downloads traffic, then check for new gzip batches
   under today's `gs://$B/downloads/{DATE}/` prefix within minutes. Download a
   batch privately and check that it parses as NDJSON, contains those requests
   with `ClientRequestHost` equal to `downloads.reliantlabs.io`, and includes the
   configured fields. Check the job's delivery/error status in Cloudflare and
   confirm the bucket still has public access prevention enabled and no public
   IAM grants. A bucket listing alone does not prove usable logs arrived.

### Recovery / rollback

Roll back the affected part if step 6's cache verifier fails, repeated range
GETs do not reach HIT for a cacheable object, downloads fail or return incorrect
bytes, or feeds have a long TTL or `immutable`. For Logpush, recover if traffic
produces no new batches within minutes, Cloudflare reports delivery failures,
batches are unreadable or contain the wrong host/fields, or the destination is
not private. Logpush failure alone does not require undoing working caching.

1. **Stop further applies.** `downloads-cdn.sh --apply` only converges toward
   the new configuration; it is not a rollback tool. Reverting this commit
   cannot undo Cloudflare or GCS writes. Preserve the failed checks and current
   configuration privately for diagnosis.
2. **Restore caching in the Cloudflare dashboard.** In the zone's Cache Rules,
   disable `downloads_all_cacheable` and `downloads_versioned_immutable` if they
   were newly created; if either existed before, restore its saved expression,
   parameters, enabled state and position instead. Recreate the deleted 1-day
   rule from the snapshot in its original order and enabled state. Restore any
   other changed rule, not the entire ruleset over unrelated concurrent edits.
   Under Tiered Cache / Smart Topology and Cache Reserve, restore the captured
   values for the zone-wide settings above, after checking for concurrent
   operator changes. Browser Cache TTL is read-only in the script; restore it
   only if it was separately changed during the rollout.
3. **Remove stale edge responses.** After restoring rules, purge the affected
   downloads URLs using Cloudflare's custom URL purge, including update feeds
   and `daemon-channels.json` if stale; avoid a zone-wide purge. Repeat range
   GETs to verify successful downloads, expected bytes and restored header/cache
   behavior. Under the old rules some objects are DYNAMIC, so a rollback need
   not pass the new cache verifier: compare against the saved baseline and
   require feeds to stay fresh. Edge purges cannot revoke an already cached
   browser response. Fix incorrect R2 bytes or upload metadata at the origin
   before purging again; changing edge rules cannot repair them.
4. **Stop or restore Logpush independently.** In Logs → Logpush, disable the
   job named `downloads-reliantlabs-io-http-requests` immediately to stop a faulty
   export. If the job existed before, restore its saved destination, filter,
   dataset and output options before restoring its prior enabled state. If it
   was new, leave it disabled (or delete only that new job). If using the API,
   update the saved job ID at `/zones/<zone-id>/logpush/jobs/<job-id>`; setting
   `enabled` to `false` disables it. Confirm its disabled state and that new
   batches stop after in-flight deliveries finish, or, for a restored enabled
   job, generate traffic and repeat the batch-content and error-status checks.
   Keep the private bucket and existing batches for investigation; do not delete
   logs as rollback. Restore any changed bucket IAM/lifecycle from the snapshot,
   removing only grants added by this rollout and preserving public access
   prevention. Logpush never backfills a gap: record the affected time window.

After recovery, record which settings were restored and rerun the appropriate
checks above. Diagnose and plan a fix before reapplying; require the full step 6
cache and Logpush checks to pass when retrying the new configuration.

The CLI and Electron clients need no change. The `brew` cask pins the version
it downloads, and that versioned object is cached for a year like every other.
